package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

// The launch script writes this file atomically under the local user's private directory.
// Browser input never chooses hosts, headers, service credentials or executable commands.
type gateway struct {
	Port    int    `json:"port"`
	Token   string `json:"token"`
	Binding string `json:"binding,omitempty"`
}

var secret = regexp.MustCompile("^[a-f0-9]{64}$")

func (s *Server) gateway() (gateway, error) {
	var g gateway
	fi, err := os.Lstat(s.GatewayFile)
	if err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0077 == 0 && fi.Size() < 1024 {
		b, e := os.ReadFile(s.GatewayFile)
		if e == nil && json.Unmarshal(b, &g) == nil && g.Port > 1023 && g.Port <= 65535 && secret.MatchString(g.Token) && (g.Binding == "" || secret.MatchString(g.Binding)) {
			return g, nil
		}
	}
	return g, errors.New("未连接受信 Spark 提交端")
}

var sparkPath = regexp.MustCompile(`^(workspace|datasets|models|predictions|blocks|previews|live|deliveries|(datasets|models|builds|deliveries)/[A-Za-z0-9_-]{1,150}(/(approval|cancel|preview))?)$`)
var clusterClient = &http.Client{Timeout: 180 * time.Second, Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 4 * time.Second}).DialContext}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (s *Server) spark(w http.ResponseWriter, r *http.Request) {
	g, err := s.gateway()
	if err != nil {
		core.Error(w, 503, "OFFLINE", "未连接 Spark 提交端，请从集群启动器连接。")
		return
	}
	target := r.PathValue("rest")
	if !sparkPath.MatchString(target) || r.Method != "GET" && r.Method != "PUT" && r.Method != "POST" {
		core.Error(w, 404, "ROUTE", "不支持的集群操作。")
		return
	}
	ctx := r.Context()
	p := r.PathValue("project_id")
	var owner string
	ref := digest(g.Token)
	if g.Binding != "" {
		// Reopening a retained workspace rotates the service credential but
		// must not give the first visitor ownership of another project's jobs.
		ref = g.Binding
	}
	if s.Get(ctx, "", "gateway", ref, &owner) != nil {
		if g.Binding != "" {
			core.Error(w, 403, "SCOPE", "原集群连接未在此工作区登记，请打开原工作区。")
			return
		}
		if target != "workspace" || r.Method != "GET" {
			core.Error(w, 409, "GATEWAY", "请先打开集群工作区。")
			return
		}
		_ = s.Create(ctx, "", "gateway", ref, p)
		if s.Get(ctx, "", "gateway", ref, &owner) != nil {
			core.Error(w, 503, "BUSY", "无法登记连接。")
			return
		}
	}
	if owner != p {
		core.Error(w, 403, "SCOPE", "此连接已绑定到另一项目。请切换项目或新建独立集群连接。")
		return
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, fmt.Sprintf("http://127.0.0.1:%d/v2/%s", g.Port, target), r.Body)
	if err != nil {
		core.Error(w, 422, "PATH", "请求无效。")
		return
	}
	req.ContentLength = r.ContentLength
	if r.Method == "GET" {
		req.Body = nil
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	if r.Method != "GET" {
		req.Header.Set("Content-Type", "application/json")
		if r.Method == "POST" {
			req.Header.Set("Idempotency-Key", r.Header.Get("Idempotency-Key"))
		}
	}
	res, err := clusterClient.Do(req)
	if err != nil || res.StatusCode == 401 || res.StatusCode >= 300 && res.StatusCode < 400 {
		if res != nil {
			res.Body.Close()
		}
		core.Error(w, 503, "GATEWAY", "集群会话不可用，请检查 SSH 连接并按原任务号核对。")
		return
	}
	defer res.Body.Close()
	if r.Method != "GET" {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = s.DB.ExecContext(c, "INSERT INTO audit(project,action,status,trace,at_us) VALUES(?,?,?,?,?)", p, r.Method+" /spark/v2/"+target, res.StatusCode, w.Header().Get("X-Trace-ID"), time.Now().UnixMicro())
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "GET" && strings.HasPrefix(target, "deliveries/") && strings.HasSuffix(target, "/preview") && res.StatusCode == http.StatusOK {
		raw, err := s.recordCheck(ctx, p, target, res.Body)
		if err != nil {
			core.Error(w, 503, "CHECKS", "集群回查证据无法核实或保存，请重试回查。")
			return
		}
		_, _ = w.Write(raw)
		return
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 16<<20))
}

// Package sparkrefresh 通过同机 v2 管理接口执行单日刷新。只开放三个创建入口及只读查询。
package sparkrefresh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

type object = map[string]any

func text(v any) string      { s, _ := v.(string); return s }
func nested(v any) object    { o, _ := v.(object); return o }
func canonical(v any) []byte { b, _ := json.Marshal(v); return b }
func hash(v any) string      { return fmt.Sprintf("%x", sha256.Sum256(canonical(v))) }

var (
	idPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	hexDigest   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errResponse = errors.New("工作区响应缺少有效的作业或封存证据")
)

type client struct {
	h           *http.Client
	base, token string
	poll        time.Duration
	beforePost  func(context.Context) error
}

func local(addr, token string) (*client, error) {
	ip, err := netip.ParseAddrPort(addr)
	if err != nil || !ip.Addr().IsLoopback() || ip.Port() == 0 || ip.Addr().Zone() != "" {
		return nil, errors.New("地址仅允许回环 IP 和端口")
	}
	if token == "" || strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n") {
		return nil, errors.New("请设置 RR_ADMIN_TOKEN")
	}
	return &client{
		h:    &http.Client{Transport: &http.Transport{}, Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		base: "http://" + ip.String() + "/v2/", token: token, poll: 2 * time.Second,
	}, nil
}

func sleep(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// 接收前断线时按原键重放同一请求。已取得资源号后只读该号，绝不据最近任务猜测。
func (c *client) request(ctx context.Context, path, key string, body []byte) (object, error) {
	method, expected := http.MethodGet, http.StatusOK
	if key != "" {
		method, expected = http.MethodPost, http.StatusAccepted
	}
	for delay := c.poll; ; delay = min(delay*2, 30*time.Second) {
		if key != "" && c.beforePost != nil {
			if err := c.beforePost(ctx); err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
		if err != nil {
			return nil, errResponse
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		if key != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", key)
		}
		res, err := c.h.Do(req)
		if err == nil {
			const limit = 4 << 20
			raw, readErr := io.ReadAll(io.LimitReader(res.Body, limit+1))
			res.Body.Close()
			if readErr == nil {
				if len(raw) > limit || !json.Valid(raw) {
					return nil, errResponse
				}
				var out object
				d := json.NewDecoder(bytes.NewReader(raw))
				d.UseNumber()
				if d.Decode(&out) != nil || out == nil {
					return nil, errResponse
				}
				if res.StatusCode == expected {
					return out, nil
				}
				if res.StatusCode != 409 || out["code"] != "BUSY" {
					return nil, fmt.Errorf("刷新请求被拒，HTTP %d，请在工作区核实任务、权限和批次", res.StatusCode)
				}
			}
		}
		if err = sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
}

type route struct{ create, read, id string }

var (
	dataRoute  = route{"datasets", "datasets", "dataset_id"}
	modelRoute = route{"models", "models", "model_id"}
	buildRoute = route{"predictions", "builds", "build_id"}
)

func (c *client) job(ctx context.Context, r route, key string, body object) (object, error) {
	job, err := c.request(ctx, r.create, key, canonical(body))
	if err != nil {
		return nil, err
	}
	id := text(job[r.id])
	if !idPattern.MatchString(id) {
		return nil, errResponse
	}
	for {
		if job[r.id] != id {
			return nil, errResponse
		}
		switch job["status"] {
		case "ready":
			return job, nil
		case "running":
			if err = sleep(ctx, c.poll); err != nil {
				return nil, err
			}
			job, err = c.request(ctx, r.read+"/"+id, "", nil)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("%s 任务 %s 未成功，请核对原号", r.read, id)
		}
	}
}

package refresh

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
	"time"
)

type client struct {
	http                 *http.Client
	base, token, version string
	poll                 time.Duration
}

func newClient(addr, token string) (*client, error) {
	ip, err := netip.ParseAddrPort(addr)
	if err != nil || !ip.Addr().IsLoopback() || ip.Port() == 0 || ip.Addr().Zone() != "" {
		return nil, errors.New("地址仅允许回环 IP 和端口")
	}
	if token == "" {
		return nil, errors.New("请设置 RR_ADMIN_TOKEN")
	}
	h := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &client{http: h, base: "http://" + ip.String() + "/v2/", token: token, poll: 2 * time.Second}, nil
}

var validID = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)
var validCode = regexp.MustCompile(`^[A-Z_]{1,64}$`)

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (c *client) request(ctx context.Context, path, stage string, body any) (object, error) {
	method := http.MethodGet
	var key string
	var data []byte
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		data = raw
		method = http.MethodPost
		key = fmt.Sprintf("%x", sha256.Sum256(append([]byte(c.version+"\n"+stage+"\n"), data...)))
	}
	for delay := c.poll; ; delay = min(30*time.Second, 2*delay) {
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(data))
		if err != nil {
			return nil, errors.New("请求路径无效")
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := c.http.Do(req)
		if err != nil {
			return nil, errors.New("未收到服务回应，请用相同任务和阶段恢复")
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		var out object
		if err != nil || json.Unmarshal(raw, &out) != nil || out == nil {
			return nil, fmt.Errorf("HTTP %d，响应格式无效", res.StatusCode)
		}
		if res.StatusCode == 409 && out["code"] == "BUSY" {
			if err = wait(ctx, delay); err != nil {
				return nil, err
			}
			continue
		}
		if (method == http.MethodPost && res.StatusCode != 202) || (method == http.MethodGet && res.StatusCode != 200) {
			code, _ := out["code"].(string)
			if !validCode.MatchString(code) {
				code = "REQUEST_FAILED"
			}
			return nil, fmt.Errorf("HTTP %d %s", res.StatusCode, code)
		}
		return out, nil
	}
}

// 提交一次后只按编号读取。交付结果未决时退出并交由运维核对。
func (c *client) job(ctx context.Context, stage, path, resource, idField string, body any) (object, error) {
	job, err := c.request(ctx, path, stage, body)
	if err != nil {
		return nil, err
	}
	id, _ := job[idField].(string)
	if !validID.MatchString(id) {
		return nil, errors.New("响应缺少合法作业编号")
	}
	for {
		if job[idField] != id {
			return nil, errors.New("作业编号不匹配")
		}
		switch job["status"] {
		case "ready":
			if resource != "deliveries" {
				return job, nil
			}
		case "committed":
			if resource == "deliveries" && job["receipt"] != nil {
				return job, nil
			}
		case "running", "pending", "staging", "committing":
			if err = wait(ctx, c.poll); err != nil {
				return nil, err
			}
			job, err = c.request(ctx, resource+"/"+id, "", nil)
			if err != nil {
				return nil, err
			}
			continue
		case "unknown":
			return nil, fmt.Errorf("交付 %s 未决，须先人工对账", id)
		}
		return nil, fmt.Errorf("%s 阶段未成功，请核对工作区作业 %s", stage, id)
	}
}

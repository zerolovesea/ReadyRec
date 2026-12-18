package source

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"
	"unicode/utf8"

	"readyrec/internal/dataset"
)

func fixedClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    5 * time.Second,
			ResponseHeaderTimeout:  10 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
			DisableKeepAlives:      true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type page struct {
	Snapshot string          `json:"snapshot"`
	Observed time.Time       `json:"observed_at"`
	Total    int             `json:"total"`
	Columns  []string        `json:"columns"`
	Rows     [][]*string     `json:"rows"`
	Next     json.RawMessage `json:"next_cursor"`
}

func (r *Registry) fetch(ctx context.Context, src *definition, rel relation, snapshot, cursor string, remaining int64) (page, int64, error) {
	var p page
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.credentials.Origin+rel.Path, nil)
	if err != nil {
		return p, 0, readFailure()
	}
	if cursor != "" {
		req.URL.RawQuery = url.Values{"cursor": {cursor}, "snapshot": {snapshot}}.Encode()
	}
	if src.credentials.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+src.credentials.Bearer)
	}
	response, err := r.client.Do(req)
	if err != nil {
		return p, 0, readFailure()
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return p, 0, readFailure()
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, remaining+1))
	if int64(len(data)) > remaining {
		return p, 0, dataset.Problem("BUDGET_EXCEEDED", "接口返回超过登记的解码字节上限")
	}
	if err != nil || !utf8.Valid(data) {
		return p, 0, readFailure()
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || len(p.Rows) == 0 || len(p.Rows) > rel.PageSize || len(p.Next) == 0 {
		return p, 0, readFailure()
	}
	return p, int64(len(data)), nil
}

// 只允许固定 HTTPS 端点。逐页复核快照、列顺序和完整水位，尾页显式 next_cursor=null。
func (r *Registry) readHTTP(ctx context.Context, src *definition, in Input) (*dataset.Table, error) {
	rel := src.Relations[in.Relation]
	projected := make([]int, len(in.Columns))
	for i, col := range in.Columns {
		projected[i] = slices.Index(rel.Columns, col)
	}
	t := &dataset.Table{Columns: in.Columns}
	seen := map[string]bool{}
	var snapshot, cursor string
	total := 0
	for i := 0; i < rel.MaxPages; i++ {
		p, size, err := r.fetch(ctx, src, rel, snapshot, cursor, int64(rel.MaxBytes)-t.Bytes)
		if err != nil {
			return nil, err
		}
		t.Bytes += size
		if i == 0 {
			snapshot, total, t.ObservedAt = p.Snapshot, p.Total, p.Observed.UTC()
			if snapshot == "" || len(snapshot) > 1024 || total < 1 || total > 10000 || t.ObservedAt.IsZero() || t.ObservedAt.After(r.now()) {
				return nil, readFailure()
			}
		}
		if p.Snapshot != snapshot || total != p.Total || !t.ObservedAt.Equal(p.Observed) || !slices.Equal(p.Columns, rel.Columns) {
			return nil, dataset.Problem("SCHEMA_CHANGED", "接口分页期间快照、列顺序或完整水位发生变化，请重试同一快照")
		}
		for _, values := range p.Rows {
			if len(values) != len(rel.Columns) || len(t.Rows) >= total {
				return nil, readFailure()
			}
			row := dataset.Row{Number: len(t.Rows) + 2, Values: make([]dataset.Cell, len(projected))}
			for idx, pos := range projected {
				cell := values[pos]
				if cell == nil {
					row.Values[idx].Null = true
				} else {
					row.Values[idx].Value = *cell
				}
			}
			t.Rows = append(t.Rows, row)
		}
		if string(p.Next) == "null" {
			if len(t.Rows) != total {
				return nil, readFailure()
			}
			return t, t.Check()
		}
		if json.Unmarshal(p.Next, &cursor) != nil || cursor == "" || len(cursor) > 1024 || seen[cursor] || len(t.Rows) >= total {
			return nil, readFailure()
		}
		seen[cursor] = true
	}
	return nil, dataset.Problem("BUDGET_EXCEEDED", "接口页数超过登记上限，请缩减来源范围")
}

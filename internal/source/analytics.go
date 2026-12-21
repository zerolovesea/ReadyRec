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
	"strconv"
	"unicode/utf8"

	"readyrec/internal/dataset"
)

// 只对已校验的标识符加引号。多读一行用于拒绝超限结果，避免将截断数据当作完整快照。
func (c PersonalSQL) analyticsQuery(columns []string) string {
	quote := func(id string) string { return quoteSQL(c.Driver, id) }
	view := quote(c.Relation)
	switch c.Driver {
	case "flink":
		view = quote(c.Schema) + "." + quote(c.Database) + "." + view
	case "clickhouse":
		view = quote(c.Database) + "." + view
	case "duckdb":
		view = quote(c.Schema) + "." + view
	}
	if columns == nil {
		if c.Driver == "clickhouse" {
			return "SELECT * FROM " + view + " LIMIT 0"
		}
		return "DESCRIBE " + view
	}
	return selectColumns(c.Driver, view, columns)
}

func readJSON(r io.Reader, remaining *int64, out any) error {
	raw, err := io.ReadAll(io.LimitReader(r, *remaining+1))
	*remaining -= int64(len(raw))
	if *remaining < 0 {
		return dataset.Problem("BUDGET_EXCEEDED", "来源响应超过 10 MiB，请减少行列。")
	}
	if err != nil || !utf8.Valid(raw) {
		return readFailure()
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return readFailure()
	}
	return nil
}

// 解析前保留十进制原文。NULL 不会变成数字零或字符串 "null"。
func appendSQLRow(t *dataset.Table, values []any) error {
	if len(values) != len(t.Columns) {
		return readFailure()
	}
	if len(t.Rows) >= 10000 {
		return dataset.Problem("BUDGET_EXCEEDED", "源端视图超过 10000 行，请按用途裁剪。")
	}
	row := dataset.Row{Number: len(t.Rows) + 2, Values: make([]dataset.Cell, len(values))}
	for i, value := range values {
		switch v := value.(type) {
		case nil:
			row.Values[i].Null = true
		case string:
			row.Values[i].Value = v
		case json.Number:
			row.Values[i].Value = v.String()
		case bool:
			if v {
				row.Values[i].Value = "1"
			} else {
				row.Values[i].Value = "0"
			}
		default:
			return dataset.Problem("INVALID_COLUMN", "只支持标量字段，请在来源视图中展开嵌套值。")
		}
	}
	t.Rows = append(t.Rows, row)
	return nil
}

type sqlEndpoint struct {
	connection PersonalSQL
	client     *http.Client
	base       string
	remaining  int64
}

func (c PersonalSQL) httpSQL(ctx context.Context, sec *tls.Config, columns []string) (*dataset.Table, error) {
	client := fixedClient()
	scheme := "http"
	if sec != nil {
		scheme = "https"
		client.Transport.(*http.Transport).TLSClientConfig = sec
	}
	base := scheme + "://" + net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port)))
	ep := sqlEndpoint{connection: c, client: client, base: base, remaining: dataset.MaxBytes}
	if c.Driver == "flink" {
		return ep.flink(ctx, columns)
	}
	return ep.clickHouse(ctx, columns)
}

// 固定源、禁止跳转。错误不透传对端请求、SQL、账号和路径。
func (e *sqlEndpoint) request(ctx context.Context, method, path string, body, output any) error {
	var payload bytes.Buffer
	if body != nil && json.NewEncoder(&payload).Encode(body) != nil {
		return readFailure()
	}
	r, err := http.NewRequestWithContext(ctx, method, e.base+path, &payload)
	if err != nil {
		return readFailure()
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if e.connection.Username != "" {
		r.SetBasicAuth(e.connection.Username, e.connection.Password)
	}
	resp, err := e.client.Do(r)
	if err != nil {
		return e.connection.connectionError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return dataset.Problem("DATABASE_ACCESS", "请检查数据库账号、密码和只读权限。")
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-ClickHouse-Exception-Code") != "" {
		return dataset.Problem("TABLE_UNAVAILABLE", "请核对服务端口、库表、只读权限与批处理配置。")
	}
	if output == nil {
		return nil
	}
	return readJSON(resp.Body, &e.remaining, output)
}

type resultColumn struct {
	Name string `json:"name"`
}

func matchColumns(meta []resultColumn, expected []string) ([]string, error) {
	names := make([]string, len(meta))
	for i, c := range meta {
		names[i] = c.Name
	}
	if expected != nil && !slices.Equal(expected, names) {
		return nil, dataset.Problem("SCHEMA_CHANGED", "字段名或顺序已变化，请重新测试连接。")
	}
	return names, checkHeader(names)
}

func (e *sqlEndpoint) clickHouse(ctx context.Context, columns []string) (*dataset.Table, error) {
	// GET 是 ClickHouse 的只读请求。JSONCompact 同时返回列名、顺序和有效行数。
	query := e.connection.analyticsQuery(columns) + " FORMAT JSONCompact"
	var result struct {
		Meta []resultColumn `json:"meta"`
		Rows *int           `json:"rows"`
		Data [][]any        `json:"data"`
	}
	if err := e.request(ctx, http.MethodGet, "/?query="+url.QueryEscape(query), nil, &result); err != nil {
		return nil, err
	}
	if result.Rows == nil || *result.Rows != len(result.Data) || (columns == nil && len(result.Data) != 0) {
		return nil, readFailure()
	}
	names, err := matchColumns(result.Meta, columns)
	if err != nil {
		return nil, err
	}
	t := &dataset.Table{Columns: names}
	if columns == nil {
		return t, nil
	}
	for _, values := range result.Data {
		if err := appendSQLRow(t, values); err != nil {
			return nil, err
		}
	}
	return t, t.Check()
}

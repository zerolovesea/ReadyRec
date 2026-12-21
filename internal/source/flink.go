package source

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"readyrec/internal/dataset"
)

var flinkHandle = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type flinkResult struct {
	Type    string `json:"resultType"`
	Next    string `json:"nextResultUri"`
	Results struct {
		Columns []resultColumn `json:"columns"`
		Data    []struct {
			Kind   string `json:"kind"`
			Fields []any  `json:"fields"`
		} `json:"data"`
	} `json:"results"`
}

// 每次预检和读取均使用独立的批处理会话，退出时关闭会话及其操作。
// 只消费完整的有界结果，拒绝对持续变更日志取样作为静态快照。
func (e *sqlEndpoint) flink(ctx context.Context, columns []string) (*dataset.Table, error) {
	var session struct {
		ID string `json:"sessionHandle"`
	}
	input := map[string]any{"sessionName": "ReadyRec", "properties": map[string]string{"execution.runtime-mode": "batch"}}
	if err := e.request(ctx, http.MethodPost, "/v2/sessions", input, &session); err != nil {
		return nil, err
	}
	if !flinkHandle.MatchString(session.ID) {
		return nil, readFailure()
	}
	path := "/v2/sessions/" + session.ID
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = e.request(cleanup, http.MethodDelete, path, nil, nil)
	}()
	var operation struct {
		ID string `json:"operationHandle"`
	}
	stmt := map[string]string{"statement": e.connection.analyticsQuery(columns)}
	if err := e.request(ctx, http.MethodPost, path+"/statements", stmt, &operation); err != nil {
		return nil, err
	}
	if !flinkHandle.MatchString(operation.ID) {
		return nil, readFailure()
	}
	prefix := path + "/operations/" + operation.ID + "/result/"
	page := func(token int) string { return prefix + strconv.Itoa(token) + "?rowFormat=JSON" }
	t := &dataset.Table{Columns: columns}
	for token := 0; token < 512; {
		var result flinkResult
		if err := e.request(ctx, http.MethodGet, page(token), nil, &result); err != nil {
			return nil, err
		}
		switch result.Type {
		case "NOT_READY":
			if result.Next != page(token) || len(result.Results.Data) != 0 {
				return nil, readFailure()
			}
		case "EOS":
			if result.Next != "" || len(result.Results.Data) != 0 {
				return nil, readFailure()
			}
			if columns == nil {
				return t, checkHeader(t.Columns)
			}
			return t, t.Check()
		case "PAYLOAD":
			// 仅核对分页游标，不访问服务端返回的 URL。
			if result.Next != page(token+1) || result.Results.Data == nil {
				return nil, readFailure()
			}
			token++
		default:
			return nil, readFailure()
		}
		// 网关可能在任务就绪后连续返回空页，避免在两次取数之间忙轮询。
		if result.Type == "NOT_READY" || len(result.Results.Data) == 0 {
			select {
			case <-ctx.Done():
				return nil, readFailure()
			case <-time.After(200 * time.Millisecond):
				continue
			}
		}
		if columns != nil {
			if _, err := matchColumns(result.Results.Columns, columns); err != nil {
				return nil, err
			}
		}
		for _, row := range result.Results.Data {
			if row.Kind != "INSERT" {
				return nil, dataset.Problem("INVALID_ROW", "仅支持有界批表，不支持更新或删除事件。")
			}
			if columns == nil {
				if len(row.Fields) == 0 || len(t.Columns) >= 512 {
					return nil, readFailure()
				}
				name, ok := row.Fields[0].(string)
				if !ok {
					return nil, readFailure()
				}
				t.Columns = append(t.Columns, name)
			} else if err := appendSQLRow(t, row.Fields); err != nil {
				return nil, err
			}
		}
	}
	return nil, dataset.Problem("BUDGET_EXCEEDED", "Flink 结果分页过多，请缩小批表。")
}

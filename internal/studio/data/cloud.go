package data

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
)

// Signed links and access tokens are one-use request inputs. They must never
// become part of a snapshot, a saved grant, an error, or an upstream redirect.
var objectHost = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*\.)*(storage\.googleapis\.com|oss-[a-z0-9-]+\.aliyuncs\.com|cos\.[a-z0-9-]+\.myqcloud\.com|s3([.-][a-z0-9-]+)?\.amazonaws\.com(\.cn)?)$`)
var cloudPart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,127}$`)
var scalarField = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,127}$`)

type cloudReader struct{ client *http.Client }

func (c cloudReader) get(ctx context.Context, address, token string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, invalid("请检查云端地址")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, invalid("连接失败，请检查网络、地址和 HTTPS 证书")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, invalid("授权已过期或缺少读取权限，请更新凭据")
		}
		return nil, invalid("云端返回 HTTP %d，请检查资源地址和读取授权", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, invalid("读取中断或超过导入上限，请先在云端缩小数据范围")
	}
	return b, nil
}

func (c cloudReader) object(ctx context.Context, link string) (matrix, error) {
	u, e := url.Parse(link)
	if e != nil || len(link) > 16384 || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Host != u.Hostname() || !objectHost.MatchString(u.Hostname()) || u.Path == "" {
		return matrix{}, invalid("请输入 OSS、COS、GCS 或 S3 的 HTTPS 文件直链，不支持自定义域名或跳转")
	}
	ext := strings.ToLower(path.Ext(u.Path))
	if ext != ".txt" && ext != ".csv" && ext != ".tsv" {
		return matrix{}, invalid("对象文件请使用 CSV、TSV 或制表符分隔的 TXT")
	}
	b, err := c.get(ctx, link, "", dataset.MaxBytes)
	if err != nil {
		return matrix{}, err
	}
	return decodeFile(ctx, b, ext, "")
}

type cloudSchema struct {
	Type   string `json:"type"`
	Etag   string `json:"etag"`
	Schema struct {
		Fields []struct{ Name, Type, Mode string } `json:"fields"`
	} `json:"schema"`
}

func (c cloudReader) schema(ctx context.Context, base, token string) (cloudSchema, error) {
	var schema cloudSchema
	b, err := c.get(ctx, base+"?fields=type,etag,schema", token, 2<<20)
	if err != nil {
		return schema, err
	}
	if json.Unmarshal(b, &schema) != nil || schema.Type != "TABLE" || schema.Etag == "" || len(schema.Schema.Fields) == 0 {
		return schema, invalid("请选择含字段的 BigQuery 原生数据表")
	}
	return schema, nil
}

// tabledata.list reads a bounded, explicitly selected projection. It does not
// submit arbitrary SQL or issue query jobs under the supplied account.
func (c cloudReader) warehouse(ctx context.Context, table, token string, cols []string) (matrix, error) {
	var m matrix
	parts := strings.Split(table, ".")
	if len(parts) != 3 || !cloudPart.MatchString(parts[0]) || !cloudPart.MatchString(parts[1]) || !cloudPart.MatchString(parts[2]) || token == "" || len(token) > 8192 || strings.ContainsAny(token, " \r\n\t") {
		return m, invalid("请填写项目.数据集.表名和访问令牌")
	}
	base := "https://bigquery.googleapis.com/bigquery/v2/projects/" + parts[0] + "/datasets/" + parts[1] + "/tables/" + parts[2]
	schema, err := c.schema(ctx, base, token)
	if err != nil {
		return m, err
	}
	requested := map[string]bool{}
	for _, name := range cols {
		if !scalarField.MatchString(name) || requested[name] {
			return m, invalid("请检查列名并移除重复项")
		}
		requested[name] = true
	}
	for _, f := range schema.Schema.Fields {
		if len(cols) > 0 && !requested[f.Name] {
			continue
		}
		if f.Mode == "REPEATED" || f.Type == "RECORD" || f.Type == "STRUCT" || f.Type == "RANGE" || !scalarField.MatchString(f.Name) {
			return m, invalid("包含嵌套、数组或特殊列名，请仅选择标准标量字段")
		}
		m.Columns = append(m.Columns, f.Name)
	}
	if len(m.Columns) < 1 || len(m.Columns) > 64 || len(cols) > 0 && len(m.Columns) != len(cols) {
		return m, invalid("请选择 1 至 64 个表中已有的字段")
	}
	params := url.Values{"maxResults": {"10000"}, "selectedFields": {strings.Join(m.Columns, ",")}}
	remaining := int64(dataset.MaxBytes)
	expected := -1
	for n := 0; n < 100; n++ {
		var page struct {
			Next  string `json:"pageToken"`
			Total string `json:"totalRows"`
			Rows  []struct {
				Fields []struct {
					Value *string `json:"v"`
				} `json:"f"`
			} `json:"rows"`
		}
		b, err := c.get(ctx, base+"/data?"+params.Encode(), token, remaining)
		if err != nil {
			return m, err
		}
		remaining -= int64(len(b))
		if json.Unmarshal(b, &page) != nil {
			return m, invalid("无法读取标量值，请检查表结构")
		}
		total, err := strconv.Atoi(page.Total)
		if err != nil || total < 1 || total > rowLimit || total*len(m.Columns) > cellLimit {
			return m, invalid("需要非空小表，最多 10 万行、180 万个单元格")
		}
		if expected != -1 && expected != total {
			return m, invalid("读取时表发生变化，请重新导入")
		}
		expected = total
		for _, r := range page.Rows {
			if len(r.Fields) != len(m.Columns) || len(m.Rows) >= expected {
				return m, invalid("行或字段数量不一致，请重试")
			}
			row := make([]string, len(m.Columns))
			for i, v := range r.Fields {
				if v.Value != nil {
					if len(*v.Value) > 16384 || strings.ContainsRune(*v.Value, 0) {
						return m, invalid("单元格含空字符或超过 16 KiB")
					}
					row[i] = *v.Value
				}
			}
			m.Rows = append(m.Rows, row)
		}
		if page.Next == "" {
			after, e := c.schema(ctx, base, token)
			if e != nil || after.Etag != schema.Etag || len(m.Rows) != expected {
				return m, invalid("表版本或行数变化，未导入不完整数据")
			}
			return m, nil
		}
		params.Set("pageToken", page.Next)
	}
	return m, invalid("分页次数超过本机上限，请先缩小数据范围")
}

func cloudPlan(w http.ResponseWriter, r *http.Request, a *service, c cloudReader) {
	r.Body = http.MaxBytesReader(w, r.Body, 48<<10)
	if r.ParseMultipartForm(48<<10) != nil {
		core.Error(w, 422, "INPUT", "请检查云端导入参数")
		return
	}
	defer r.MultipartForm.RemoveAll()
	independent, err := independentForm(r)
	if err != nil {
		fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	table := strings.TrimSpace(r.PostFormValue("table"))
	if !dataset.ValidID(table) || strings.ContainsAny(table, "./\\") {
		fail(w, invalid("请填写有效的本机表名"))
		return
	}
	secret := strings.TrimSpace(r.PostFormValue("credential"))
	var m matrix
	var e error
	kind := r.PostFormValue("kind")
	switch kind {
	case "warehouse":
		m, e = c.warehouse(ctx, strings.TrimSpace(r.PostFormValue("remote")), secret, strings.FieldsFunc(r.PostFormValue("columns"), func(r rune) bool { return strings.ContainsRune(",， \t\n", r) }))
	case "object":
		m, e = c.object(ctx, secret)
	default:
		e = invalid("请选择数据来源")
	}
	if e != nil {
		fail(w, e)
		return
	}
	// Persist only a closed-set vendor key for the source badge. The validated
	// download URL and its query parameters stay in the request.
	origin := "warehouse"
	if kind == "object" {
		u, _ := url.Parse(secret) // c.object has validated both URL and host
		switch h := u.Hostname(); {
		case strings.HasSuffix(h, ".aliyuncs.com"):
			origin = "oss"
		case strings.HasSuffix(h, ".myqcloud.com"):
			origin = "cos"
		case strings.HasSuffix(h, ".googleapis.com"):
			origin = "gcs"
		default:
			origin = "s3"
		}
	}
	a.stage(ctx, w, r.PathValue("project_id"), r.PostFormValue("parent_id"), plan{independent: independent, Origin: origin, Table: table, Mode: "replace", Original: dataset.Digest(m)}, m, kind, nil)
}

func (a *service) cloudPlan(w http.ResponseWriter, r *http.Request) {
	c := cloudReader{client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	cloudPlan(w, r, a, c)
}

package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"readyrec/internal/app"
	"readyrec/internal/dataset"
	"readyrec/internal/fault"
	"readyrec/internal/store"
	"readyrec/web"
)

// Tokens 由部署方分别注入。未配置的非管理端令牌不授予任何权限。
type Tokens struct{ Admin, Service, Ingest string }
type server struct {
	service *app.Service
	tokens  Tokens
	heavy   chan struct{}
}

func (t Tokens) authenticate(r *http.Request, role string) error {
	bearer := r.Header.Get("Authorization")
	var actual string
	if strings.HasPrefix(bearer, "Bearer ") && len(r.Header.Values("Authorization")) == 1 {
		for name, token := range map[string]string{"admin": t.Admin, "service": t.Service, "ingest": t.Ingest} {
			if token != "" && subtle.ConstantTimeCompare([]byte(bearer[7:]), []byte(token)) == 1 {
				actual = name
			}
		}
	}
	if actual == "" {
		return fault.New(401, "UNAUTHORIZED", "请提供有效的访问令牌")
	}
	if actual != role {
		return fault.New(403, "FORBIDDEN", "当前令牌无权执行此操作")
	}
	if origins := r.Header.Values("Origin"); len(origins) > 0 {
		origin := origins[0]
		u, err := url.Parse(origin)
		if len(origins) != 1 || err != nil || u.Host != r.Host || u.Scheme != "https" && u.Scheme != "http" ||
			u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return fault.New(403, "FORBIDDEN", "请通过同源页面访问")
		}
	}
	return nil
}

// New 仅装配当前协议的操作。批处理复用 v1 的逻辑源、模型与目标发现。
func New(s *app.Service, t Tokens) (http.Handler, error) {
	if t.Admin == "" || t.Admin == t.Service || t.Admin == t.Ingest || t.Ingest != "" && t.Ingest == t.Service {
		return nil, errors.New("require distinct tokens and non-empty admin token")
	}
	api := server{service: s, tokens: t, heavy: make(chan struct{}, 2)}
	mux := http.NewServeMux()
	files := []string{"readyrec"}
	if s.Protocol == 2 {
		files = append(files, "batch")
	}
	for _, file := range files {
		ops, err := contract(file)
		if err != nil {
			return nil, err
		}
		for _, op := range ops {
			if s.Protocol == 2 && file == "readyrec" && !strings.HasPrefix(op.name, "list") {
				continue
			}
			mux.HandleFunc(op.pattern, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "HEAD" {
					w.WriteHeader(405)
					return
				}
				trace := store.ID("req")
				w.Header().Set("X-Request-ID", trace)
				started := time.Now()
				if err := api.handle(w, r, op); err != nil {
					failure := app.PublicError(err)
					slog.Warn("请求未完成", "trace", trace, "stage", op.name, "code", failure.Code, "elapsed_ms", time.Since(started).Milliseconds())
					if failure.Status == 401 {
						w.Header().Set("WWW-Authenticate", "Bearer")
					}
					reply(w, failure.Status, failure)
				}
			})
		}
	}
	static := http.FileServerFS(web.FS)
	ui := http.NewServeMux()
	ui.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		info, err := fs.Stat(web.FS, path)
		if err != nil || info.IsDir() || strings.HasPrefix(path, ".") {
			http.NotFound(w, r)
			return
		}
		static.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; object-src 'none'; base-uri 'none'")
		// 将静态页面与 API 彻底分开，避免 GET 兜底把方法错误改写为静态资源 404。
		if strings.HasPrefix(r.URL.Path, "/v1/") || strings.HasPrefix(r.URL.Path, "/v2/") {
			mux.ServeHTTP(w, r)
		} else {
			ui.ServeHTTP(w, r)
		}
	}), nil
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (api *server) handle(w http.ResponseWriter, r *http.Request, op operation) error {
	if err := api.tokens.authenticate(r, op.role); err != nil {
		return err
	}
	key := r.Header.Get("Idempotency-Key")
	if op.keyRequired && key == "" || len(r.Header.Values("Idempotency-Key")) > 1 || !utf8.ValidString(key) || utf8.RuneCountInString(key) > 128 {
		return fault.New(422, "INVALID_KEY", "请提供 1 至 128 个字符的幂等键")
	}
	req := app.Request{Op: op.name, Actor: op.role, Key: key, ID: r.PathValue(op.idParam)}
	if op.idParam != "" && !dataset.ValidID(req.ID) {
		return fault.New(422, "INVALID_ID", "请检查资源编号")
	}
	opts := object{}
	query, err := url.ParseQuery(r.URL.RawQuery)
	badQuery := fault.New(422, "INVALID_QUERY", "请检查查询参数是否正确或重复")
	if err != nil {
		return badQuery
	}
	for k, values := range query {
		if len(values) != 1 {
			return badQuery
		}
		opts[k] = values[0]
		if k == "limit" {
			n, err := strconv.Atoi(values[0])
			if err != nil {
				return badQuery
			}
			opts[k] = n
		}
	}
	if err = op.query.Validate(opts); err != nil {
		return badQuery
	}
	if op.name == "exportLive" {
		return api.download(w, r, query)
	}
	size := int64(1 << 20)
	if op.name == "importCatalog" || op.name == "pushTable" {
		select {
		case api.heavy <- struct{}{}:
			defer func() { <-api.heavy }()
		default:
			return fault.New(409, "BUSY", "请等待当前文件读取完成")
		}
		size = dataset.MaxBytes
		if op.name == "importCatalog" {
			size += 65536
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, size)
	var result any
	if op.name == "importCatalog" {
		result, err = api.upload(r)
	} else {
		raw, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			return bodyError(readErr)
		}
		if op.request != nil {
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				return fault.New(415, "INVALID_CONTENT_TYPE", "请发送 application/json")
			}
			req.Body, err = decode(raw, op.request)
			if err != nil {
				return err
			}
		} else if len(raw) > 0 {
			return errJSON
		} else if len(opts) > 0 {
			req.Body, err = json.Marshal(opts)
			if err != nil {
				return err
			}
		}
		result, err = api.service.Do(r.Context(), req)
	}
	if err != nil {
		return err
	}
	reply(w, op.status, result)
	return nil
}

func bodyError(err error) error {
	var over *http.MaxBytesError
	if errors.As(err, &over) {
		return fault.New(413, "BUDGET_EXCEEDED", "请求过大，请减少行列")
	}
	return fault.New(422, "INVALID_BODY", "请检查文件及请求正文是否完整")
}
func (api *server) upload(r *http.Request) (any, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, bodyError(err)
	}
	kind, format := "catalog", ""
	var data []byte
	seen := map[string]bool{}
	for {
		p, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, bodyError(err)
		}
		name := p.FormName()
		if seen[name] || name != "kind" && name != "file" {
			p.Close()
			return nil, bodyError(nil)
		}
		seen[name] = true
		b, err := io.ReadAll(p)
		p.Close()
		if err != nil {
			return nil, bodyError(err)
		}
		if name == "kind" {
			kind = string(b)
		} else {
			format = strings.TrimPrefix(strings.ToLower(filepath.Ext(p.FileName())), ".")
			data = b
		}
	}
	if format != "csv" && format != "txt" && format != "tsv" && format != "xlsx" {
		return nil, fault.New(422, "INVALID_FORMAT", "请上传 CSV、TXT 或 XLSX 文件")
	}
	return api.service.Upload(r.Context(), "admin", "", kind, format, data)
}

func (api *server) download(w http.ResponseWriter, r *http.Request, q url.Values) error {
	format, by, scene := q.Get("format"), q.Get("by"), q.Get("scene")
	if format == "" {
		format = "xlsx"
	}
	if by == "" {
		by = "item"
	}
	if scene == "" {
		scene = "default"
	}
	sent := false
	err := api.service.Download(r.Context(), "admin", format, by, scene, func(reader io.Reader) error {
		media := "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		if format == "csv" {
			media = "text/csv; charset=utf-8"
		}
		w.Header().Set("Content-Type", media)
		w.Header().Set("Content-Disposition", "attachment; filename=readyrec."+format)
		sent = true
		_, err := io.Copy(w, reader)
		return err
	})
	if sent {
		return nil
	}
	return err
}

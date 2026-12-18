package data

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/source"
	"readyrec/internal/studio/core"
)

// The proof binds the caller, project, credentials, target and available
// fields. Only the signing key lives in memory between test and import.
type sqlProbe struct {
	Columns []string `json:"columns"`
	Expires int64    `json:"expires"`
	Proof   string   `json:"proof"`
}
type sqlRequest struct {
	Connection  source.PersonalSQL `json:"connection"`
	Probe       sqlProbe           `json:"probe"`
	Columns     []string           `json:"columns"`
	Parent      string             `json:"parent_id"`
	Independent bool               `json:"independent,omitempty"`
	Name        string             `json:"table"`
	Authorized  bool               `json:"authorized"`
}

func (req sqlRequest) proof(key []byte, project, session string) string {
	h := hmac.New(sha256.New, key)
	_ = json.NewEncoder(h).Encode([]any{project, session, req.Connection, req.Probe.Columns, req.Probe.Expires})
	return hex.EncodeToString(h.Sum(nil))
}

// FormData bypasses the Studio frontend's persistent pending JSON map. Stream
// only this small part; never spool files, accept paths or return credentials.
func readSQLRequest(w http.ResponseWriter, r *http.Request, req *sqlRequest) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	parts, err := r.MultipartReader()
	if err != nil {
		return false
	}
	part, err := parts.NextPart()
	if err != nil || part.FormName() != "input" || part.FileName() != "" {
		return false
	}
	d := json.NewDecoder(part)
	d.DisallowUnknownFields()
	if d.Decode(req) != nil || d.Decode(new(any)) != io.EOF {
		return false
	}
	_, err = parts.NextPart()
	return err == io.EOF
}

type personalQuery func(source.PersonalSQL, context.Context, []string) (*dataset.Table, error)

func (a *service) registerPersonalSQL(m *http.ServeMux, root string) {
	key := []byte(core.ID("sql"))
	m.HandleFunc("POST "+root+"connections/test", a.personal(key, false, source.PersonalSQL.Query))
	m.HandleFunc("POST "+root+"connections/read", a.personal(key, true, source.PersonalSQL.Query))
}

func (a *service) personal(key []byte, read bool, query personalQuery) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req sqlRequest
		if !readSQLRequest(w, r, &req) {
			fail(w, invalid("请检查数据库参数，证书大小不能超过 64 KiB。"))
			return
		}
		ctx, p, session := r.Context(), r.PathValue("project_id"), r.Header.Get("X-Studio-CSRF")
		if !read {
			tab, e := query(req.Connection, ctx, nil)
			if e != nil {
				fail(w, e)
				return
			}
			req.Probe = sqlProbe{Columns: tab.Columns, Expires: time.Now().Add(10 * time.Minute).Unix()}
			req.Probe.Proof = req.proof(key, p, session)
			core.JSON(w, 200, req.Probe)
			return
		}
		if !req.Authorized || req.Probe.Expires <= time.Now().Unix() || !hmac.Equal([]byte(req.Probe.Proof), []byte(req.proof(key, p, session))) {
			fail(w, invalid("请重新测试连接并授权本次读取。"))
			return
		}
		if err := checkLocalTable(req.Name); err != nil {
			fail(w, err)
			return
		}
		if len(req.Columns) < 1 || len(req.Columns) > 64 {
			fail(w, invalid("请选择 1 至 64 个字段。"))
			return
		}
		for i, c := range req.Columns {
			if !slices.Contains(req.Probe.Columns, c) || slices.Contains(req.Columns[:i], c) {
				fail(w, invalid("授权字段已变化，请重新测试连接。"))
				return
			}
		}
		tab, e := query(req.Connection, ctx, req.Columns)
		if e != nil {
			fail(w, e)
			return
		}
		// An explicit personal import is a local copy like a file upload, not
		// a revocable operator grant or a new entry in RR_STUDIO_SOURCES.
		data := sqlMatrix(tab)
		origin := req.Connection.Provider
		if origin == "" {
			origin = req.Connection.Driver
		}
		a.stage(ctx, w, p, req.Parent, plan{independent: req.Independent, Origin: origin, Table: req.Name, Mode: "replace", Original: dataset.Digest(data)}, data, "personal_sql", nil)
	}
}

package graph

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

type hiveAPI struct {
	*service
	call func(context.Context, any, any, bool) error
}

func (s *service) registerHive(m *http.ServeMux) func() {
	const root = "/v3/projects/{project_id}/hive"
	gw := &hiveGateway{ctx: s.ctx, site: s.g.site}
	api := &hiveAPI{s, gw.call}
	release := data.RegisterHiveAuthorizer(s.st, s.verifyGrant)
	m.HandleFunc("GET "+root, api.access)
	m.HandleFunc("POST "+root+"/catalog", api.catalog)
	m.HandleFunc("POST "+root+"/preview", api.preview)
	m.HandleFunc("POST "+root+"/import", api.materialize)
	return func() { gw.close(); release() }
}
func (h *hiveAPI) policy(project string) (hivePolicy, error) {
	if h.reason != "" {
		return hivePolicy{}, errors.New(h.reason)
	}
	policy, err := readPolicy()
	if err != nil {
		return hivePolicy{}, err
	}
	if h.st.HistoryOnly || len(policy.rules(project, "")) == 0 {
		return hivePolicy{}, denied
	}
	return policy, nil
}
func (h *hiveAPI) access(w http.ResponseWriter, r *http.Request) {
	_, err := h.policy(r.PathValue("project_id"))
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	core.JSON(w, 200, map[string]any{"enabled": err == nil, "reason": reason, "cluster": h.g.Alias, "queue": "default", "max_rows": 100000, "max_bytes": 32 << 20})
}
func failHive(w http.ResponseWriter, err error) {
	code := 422
	if errors.Is(err, denied) {
		code = 403
	}
	if errors.Is(err, data.ErrStaleSnapshot) {
		code = 409
	}
	core.Error(w, code, "HIVE", err.Error())
}

type catalogList struct {
	Items     []string `json:"items"`
	Truncated bool     `json:"truncated"`
}
type columnInfo struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Partition  bool   `json:"partition"`
	Selectable bool   `json:"selectable"`
}
type hiveSchema struct {
	Columns    []columnInfo        `json:"columns"`
	Partitions []map[string]string `json:"partitions"`
	Truncated  bool                `json:"truncated"`
}

func (h *hiveAPI) catalog(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Database string `json:"database"`
		Table    string `json:"table"`
		Search   string `json:"search"`
	}
	if !core.Read(w, r, &in) {
		return
	}
	project := r.PathValue("project_id")
	p, err := h.policy(project)
	if err != nil {
		failHive(w, err)
		return
	}
	db := in.Database
	if in.Table != "" {
		rule, err := p.rule(project, db, in.Table)
		if err != nil {
			failHive(w, err)
			return
		}
		var schema hiveSchema
		q := map[string]any{"op": "describe", "database": db, "table": in.Table, "allowed": rule.Columns}
		if err := h.call(r.Context(), q, &schema, false); err != nil {
			failHive(w, err)
			return
		}
		for _, c := range schema.Columns {
			if rule.Columns[0] != "*" && !slices.Contains(rule.Columns, c.Name) {
				failHive(w, denied)
				return
			}
		}
		core.JSON(w, 200, schema)
		return
	}
	patterns := []string{}
	for _, rule := range p.rules(project, db) {
		prefix := rule.Prefix
		if db == "" {
			prefix = rule.Database
		}
		if !slices.Contains(patterns, prefix) {
			patterns = append(patterns, prefix)
		}
	}
	if len(patterns) == 0 || len(in.Search) > 128 {
		failHive(w, denied)
		return
	}
	var out catalogList
	q := map[string]any{"op": "list", "database": db, "patterns": patterns, "search": strings.ToLower(strings.TrimSpace(in.Search))}
	if err := h.call(r.Context(), q, &out, false); err != nil {
		failHive(w, err)
		return
	}
	for _, name := range out.Items {
		if db == "" {
			if !slices.Contains(patterns, name) {
				failHive(w, denied)
				return
			}
		} else if _, err := p.rule(project, db, name); err != nil {
			failHive(w, err)
			return
		}
	}
	core.JSON(w, 200, out)
}
func (h *hiveAPI) preview(w http.ResponseWriter, r *http.Request) {
	var in sourceSelection
	if !core.Read(w, r, &in) {
		return
	}
	project := r.PathValue("project_id")
	p, err := h.policy(project)
	if err != nil {
		failHive(w, err)
		return
	}
	if _, err := p.authorize(project, in, false); err != nil {
		failHive(w, err)
		return
	}
	var out struct {
		Columns   []string   `json:"columns"`
		Rows      [][]string `json:"rows"`
		Truncated bool       `json:"truncated"`
		Bytes     int        `json:"bytes"`
	}
	q := struct {
		sourceSelection
		Op string `json:"op"`
	}{in, "preview"}
	if err := h.call(r.Context(), q, &out, false); err != nil {
		failHive(w, err)
		return
	}
	if !slices.Equal(out.Columns, in.Columns) || len(out.Rows) > 50 {
		failHive(w, denied)
		return
	}
	size := 0
	for _, row := range out.Rows {
		if len(row) != len(in.Columns) {
			failHive(w, denied)
			return
		}
		for _, v := range row {
			if len(v) > 4096 {
				failHive(w, denied)
				return
			}
			size += len(v)
		}
	}
	after, err := h.policy(project)
	if err != nil || digest(p) != digest(after) || size != out.Bytes {
		failHive(w, denied)
		return
	}
	core.JSON(w, 200, out)
}

type hiveBatch struct {
	Tables []struct {
		Rows   [][]string `json:"rows"`
		Digest string     `json:"digest"`
	} `json:"tables"`
}

func (h *hiveAPI) materialize(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Parent string       `json:"parent_id"`
		Tables []hiveSource `json:"tables"`
	}
	if !core.Read(w, r, &in) {
		return
	}
	project := r.PathValue("project_id")
	p, err := h.policy(project)
	if err != nil {
		failHive(w, err)
		return
	}
	if len(in.Tables) < 1 || len(in.Tables) > 8 {
		failHive(w, errors.New("一次导入 1–8 张表"))
		return
	}
	names := []string{}
	sources := []sourceSelection{}
	for _, t := range in.Tables {
		if _, err := p.authorize(project, t.sourceSelection, true); err != nil {
			failHive(w, err)
			return
		}
		names = append(names, t.Name)
		sources = append(sources, t.sourceSelection)
	}
	if !validColumns(names, 8) {
		failHive(w, errors.New("请检查表别名，不能重复或使用保留字"))
		return
	}
	batch := core.ID("s")
	var out hiveBatch
	q := map[string]any{"op": "freeze", "tables": sources, "batch": batch}
	if err := h.call(r.Context(), q, &out, true); err != nil {
		failHive(w, err)
		return
	}
	after, err := h.policy(project)
	if err != nil || digest(p) != digest(after) || len(out.Tables) != len(in.Tables) {
		failHive(w, denied)
		return
	}
	tables := make([]data.HiveProjection, len(in.Tables))
	for i, t := range in.Tables {
		ref := data.HiveTable{Database: t.Database, Table: t.Table, Partition: t.Partition, Path: fmt.Sprintf("readyrec-hive/%s/%d", batch, i), Digest: out.Tables[i].Digest}
		ref.Grant, err = h.binding(project, ref, t.Columns)
		if err != nil {
			failHive(w, err)
			return
		}
		tables[i] = data.HiveProjection{Name: t.Name, Columns: t.Columns, Rows: out.Tables[i].Rows, Hive: ref}
	}
	snap, err := data.PublishHive(r.Context(), h.st, project, in.Parent, tables)
	if err != nil {
		failHive(w, err)
		return
	}
	core.JSON(w, 201, snap)
}

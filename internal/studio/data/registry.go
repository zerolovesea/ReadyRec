package data

import (
	"context"
	"net/http"
	"os"
	"readyrec/internal/dataset"
	"readyrec/internal/source"
	"readyrec/internal/studio/core"
)

// RR_STUDIO_SOURCES is a separate, explicitly granted local-materialization
// allowlist. Never inherit v1 access from RR_SOURCES implicitly.
type projection struct {
	Source   string `json:"source_id"`
	Relation string `json:"relation"`
	Batch    string `json:"batch_id"`
	Digest   string `json:"grant_digest"`
}

func registry(ctx context.Context) (*source.Registry, error) {
	reg, e := source.OpenRegistry(ctx, os.Getenv("RR_STUDIO_SOURCES"), nil)
	if e != nil {
		return nil, invalid("数据源登记或凭据文件无效，请检查 RR_STUDIO_SOURCES")
	}
	return reg, nil
}
func (g *projection) resolve(ctx context.Context, cols []string) (*source.Registry, source.Input, error) {
	input := source.Input{Name: "input", SourceID: g.Source, Relation: g.Relation, BatchID: g.Batch, Columns: cols}
	reg, e := registry(ctx)
	if e != nil || !reg.Allowed(g.Source, g.Relation, cols) {
		return nil, input, invalid("来源或指定列未获本机物化授权")
	}
	sum, e := reg.GrantDigest(input)
	if e != nil || g.Digest != "" && g.Digest != sum {
		return nil, input, invalid("当前授权、版本或分区与原投影不一致，请重新选择来源")
	}
	g.Digest = sum
	return reg, input, nil
}
func (a *service) catalog(w http.ResponseWriter, r *http.Request) {
	reg, e := registry(r.Context())
	if e != nil {
		fail(w, e)
		return
	}
	core.JSON(w, 200, map[string]any{"items": reg.List()})
}
func (a *service) importRelation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		projection
		Parent      string   `json:"parent_id"`
		Independent bool     `json:"independent,omitempty"`
		Name        string   `json:"table"`
		Columns     []string `json:"columns"`
	}
	if !core.Read(w, r, &req) {
		return
	}
	reg, input, e := req.resolve(r.Context(), req.Columns)
	if e != nil {
		fail(w, e)
		return
	}
	data, e := reg.Read(r.Context(), []source.Input{input})
	if e != nil {
		fail(w, e)
		return
	}
	m := sqlMatrix(data["input"])
	var origin string
	for _, entry := range reg.List() {
		if entry["source_id"] == req.Source && entry["relation"] == req.Relation {
			if d, ok := entry["driver"].(string); ok && (d == "mysql" || d == "postgres") {
				origin = d
			}
			break
		}
	}
	a.stage(r.Context(), w, r.PathValue("project_id"), req.Parent, plan{independent: req.Independent, Origin: origin, Table: req.Name, Mode: "replace", Original: dataset.Digest(m)}, m, "projection", &req.projection)
}

func sqlMatrix(t *dataset.Table) matrix {
	m := matrix{Columns: t.Columns}
	for _, v := range t.Rows {
		row := make([]string, len(v.Values))
		for j, c := range v.Values {
			row[j] = c.Value
		}
		m.Rows = append(m.Rows, row)
	}
	return m
}

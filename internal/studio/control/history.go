package control

import (
	"encoding/json"
	"net/http"

	"readyrec/internal/studio/archive"
	"readyrec/internal/studio/core"
)

// Only expose selected evidence fields. No historical credential, data row,
// queued intent, model approval or service route can be used to execute work.
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	k := r.PathValue("kind")
	if k == "spark_graph" && s.HistoryOnly {
		items, err := archive.SparkEvidence(r.Context(), s.DB, r.PathValue("project_id"))
		if err != nil {
			core.Error(w, 503, "READ", "无法载入 Spark 历史记录。")
			return
		}
		core.JSON(w, 200, map[string]any{"items": items})
		return
	}
	fields := map[string][]string{
		"run":             {"name", "version_name", "algorithm", "feature_name", "state", "digest", "metrics", "approval"},
		"release":         {"name", "scene", "state", "generation", "rows", "subjects", "digest", "created_at"},
		"delivery":        {"filename", "release_id", "state", "rows", "digest", "created_at"},
		"feature_version": {"name", "snapshot_id", "rows", "signature", "columns"},
		"hive_check":      {"delivery_id", "row_count", "verified_at", "sql"},
	}
	names, ok := fields[k]
	if !ok || !s.HistoryOnly {
		core.Error(w, 404, "NOT_FOUND", "无此类记录。")
		return
	}
	var items []map[string]json.RawMessage
	if err := s.List(r.Context(), r.PathValue("project_id"), k, &items); err != nil {
		core.Error(w, 503, "READ", "无法载入历史记录。")
		return
	}
	out := make([]map[string]json.RawMessage, 0, len(items))
	for _, obj := range items {
		kept := map[string]json.RawMessage{"id": obj["id"]}
		for _, name := range names {
			if val, ok := obj[name]; ok {
				kept[name] = val
			}
		}
		out = append(out, kept)
	}
	core.JSON(w, 200, map[string]any{"items": out})
}

package graph

import (
	"net/http"
	"time"

	"readyrec/internal/studio/core"
)

const draftKind = "spark_draft"

// A draft captures editable parameters. It carries neither the executable
// plan ID nor any receipt, reservation or authority to submit a job.
type draft struct {
	Request
	ID          string    `json:"id"`
	Created     time.Time `json:"created_at"`
	Hive        bool      `json:"hive,omitempty"`
	FeatureName string    `json:"feature_name"`
	Signature   string    `json:"signature"`
}

func (s *service) registerDrafts(m *http.ServeMux) {
	if s.st.HistoryOnly {
		return
	}
	m.HandleFunc("GET "+route+"/drafts", s.listDrafts)
	m.HandleFunc("POST "+route+"/drafts", s.saveDraft)
}

func (s *service) listDrafts(w http.ResponseWriter, r *http.Request) {
	var items []draft
	if err := s.st.List(r.Context(), r.PathValue("project_id"), draftKind, &items); err != nil {
		core.Error(w, 503, "READ", "无法读取 Spark 草稿")
		return
	}
	core.JSON(w, 200, map[string]any{"items": items})
}

func (s *service) saveDraft(w http.ResponseWriter, r *http.Request) {
	plan := s.inspectPlan(w, r)
	if plan == nil {
		return
	}
	d := draft{
		Request: plan.Request, ID: core.ID("draft"), Created: time.Now().UTC(),
		Hive: plan.Hive, FeatureName: plan.FeatureName, Signature: plan.Signature,
	}
	if err := s.st.Create(r.Context(), r.PathValue("project_id"), draftKind, d.ID, d); err != nil {
		core.Error(w, 503, "DRAFT", "无法保存 Spark 草稿")
		return
	}
	core.JSON(w, 201, d)
}

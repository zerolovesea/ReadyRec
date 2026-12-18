package graph

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"readyrec/internal/studio/core"
)

// Resolve one lineage from the newest input. A project-wide count of runs or
// releases is insufficient: those outputs may belong to a previous snapshot.
type workflowItem struct {
	Unlinked  int    `json:"unlinked,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state,omitempty"`
	Engine    string `json:"engine,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Rows      int    `json:"rows,omitempty"`
	Size      int    `json:"size,omitempty"`
	Hive      bool   `json:"hive,omitempty"`
	Approved  bool   `json:"approved,omitempty"`
	Online    bool   `json:"online,omitempty"`
	Delivered bool   `json:"delivered,omitempty"`
}
type workflow struct {
	Data     *workflowItem `json:"data,omitempty"`
	Features *workflowItem `json:"features,omitempty"`
	Model    *workflowItem `json:"model,omitempty"`
	Release  *workflowItem `json:"release,omitempty"`
}

func (s *service) workflow(w http.ResponseWriter, r *http.Request) {
	var result workflow
	p := r.PathValue("project_id")
	ctx := r.Context()
	tx, err := s.st.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err == nil {
		defer tx.Rollback()
		err = result.resolve(func(stmt string, args ...any) *sql.Row {
			return tx.QueryRowContext(ctx, stmt, append([]any{p}, args...)...)
		})
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		core.Error(w, 503, "READ", "暂时无法确认当前流程，请刷新重试")
		return
	}
	core.JSON(w, 200, result)
}

func (w *workflow) resolve(query func(string, ...any) *sql.Row) error {
	const head = `WITH item AS (SELECT id, CAST(body AS TEXT) AS doc, kind, created_us FROM resources WHERE project=? AND kind IN `
	const latest = ` ORDER BY created_us DESC,id DESC LIMIT 1`
	var input, feature, model, release workflowItem
	err := query(head+`('snapshot')`+latest+`)
 SELECT id, json_extract(doc,'$.base'),json_array_length(doc,'$.tables'),
 coalesce((SELECT json_extract(value,'$.rows') FROM json_each(doc,'$.tables') WHERE json_extract(value,'$.name')=json_extract(doc,'$.base')),0),
 coalesce(json_extract(doc,'$.tables[0].source'),''),
 max(0,json_array_length(doc,'$.tables')-1-coalesce(json_array_length(doc,'$.joins'),0)) FROM item`).Scan(&input.ID, &input.Name, &input.Size, &input.Rows, &input.Kind, &input.Unlinked)
	if err != nil {
		return err
	}
	w.Data = &input
	err = query(head+`('feature_version')) SELECT id,json_extract(doc,'$.name'),json_array_length(doc,'$.columns'),json_extract(doc,'$.rows'),coalesce(json_extract(doc,'$.hive'),0)
 FROM item WHERE json_extract(doc,'$.snapshot_id')=?`+latest, input.ID).Scan(&feature.ID, &feature.Name, &feature.Size, &feature.Rows, &feature.Hive)
	if err != nil {
		return err
	}
	w.Features = &feature
	err = query(head+`('run','spark_graph')) SELECT id, coalesce(json_extract(doc,'$.name'),json_extract(doc,'$.plan.config.name'),''),
 json_extract(doc,'$.state'), CASE WHEN kind='run' THEN 'local' ELSE 'spark' END,
 coalesce(json_extract(doc,'$.task'),json_extract(doc,'$.plan.config.algorithm'),''), coalesce(json_extract(doc,'$.approved'),0)
 FROM item WHERE coalesce(json_extract(doc,'$.feature_version'),json_extract(doc,'$.plan.config.feature_version'))=?`+latest, feature.ID).Scan(&model.ID, &model.Name, &model.State, &model.Engine, &model.Kind, &model.Approved)
	if err != nil {
		return err
	}
	w.Model = &model
	if model.Engine != "local" || !model.Approved {
		return nil
	}
	// Publishing another model in the same scene retires earlier releases
	// without rewriting their stored state. Resolve routing before filtering
	// by model, in the same project transaction as the delivery lookup.
	var generation, routed int
	var until, revision string
	err = query(head+`('release')), routed AS (
 SELECT id,doc,created_us,max(coalesce(json_extract(doc,'$.generation'),0)) OVER (PARTITION BY json_extract(doc,'$.scene')) AS current_generation
 FROM item)
 SELECT id,json_extract(doc,'$.name'),json_extract(doc,'$.state'),coalesce(json_extract(doc,'$.online'),0),coalesce(json_extract(doc,'$.rows'),0),
 coalesce(json_extract(doc,'$.generation'),0),current_generation,coalesce(json_extract(doc,'$.valid_until'),''),coalesce(json_extract(doc,'$.block_digest'),'')
 FROM routed WHERE EXISTS(SELECT 1 FROM json_each(doc,'$.run_ids') WHERE value=?)`+latest, model.ID).
		Scan(&release.ID, &release.Name, &release.State, &release.Online, &release.Rows, &generation, &routed, &until, &revision)
	if err != nil {
		return err
	}
	w.Release = &release
	if generation > 0 && generation != routed {
		release.State = "retired"
		return nil
	}
	if release.State == "draft" || release.State == "rejected" {
		return nil
	}
	if expiry, e := time.Parse(time.RFC3339Nano, until); until != "" && (e != nil || !expiry.After(time.Now())) {
		release.State = "invalidated"
		return nil
	}
	if revision != "" {
		current, err := workflowBlockDigest(query)
		if err != nil {
			return err
		}
		if current != revision {
			release.State = "invalidated"
			return nil
		}
	}
	if release.State != "active" || generation <= 0 {
		return nil
	}
	return query(head+`('delivery')) SELECT EXISTS (
 SELECT 1 FROM item WHERE json_extract(doc,'$.release_id')=? AND json_extract(doc,'$.generation')=?
 AND json_extract(doc,'$.state')='committed' AND json_extract(doc,'$.void') IS NULL)`, release.ID, generation).
		Scan(&release.Delivered)
}

// Match the delivery service's blocked set using only project metadata.
// A withdrawal invalidates prior batches and receipts even if the stored
// release still says active. No result file or subject data is read.
func workflowBlockDigest(query func(string, ...any) *sql.Row) (string, error) {
	var raw string
	if err := query(`SELECT json_group_array(json_array(json_extract(CAST(body AS TEXT),'$.kind'),
 json_extract(CAST(body AS TEXT),'$.fingerprint'))) FROM resources WHERE project=? AND kind='block'`).Scan(&raw); err != nil {
		return "", err
	}
	var blocks [][2]string
	if err := json.Unmarshal([]byte(raw), &blocks); err != nil {
		return "", err
	}
	set := struct{ Subjects, Items map[string]bool }{map[string]bool{}, map[string]bool{}}
	for _, b := range blocks {
		if b[0] == "subject" {
			set.Subjects[b[1]] = true
		} else {
			set.Items[b[1]] = true
		}
	}
	return digest(set), nil
}

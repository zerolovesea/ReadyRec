package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/fault"
	"readyrec/internal/source"
	"readyrec/internal/store"
)

// Upload 验证完整输入后保存原件。只有整表推送以受信写入身份绑定幂等键。
func (s *Service) Upload(ctx context.Context, actor, key, kind, format string, body []byte) (any, error) {
	if s.Protocol != 1 || !slices.Contains([]string{"catalog", "events", "table"}, kind) || kind == "events" && format != "csv" {
		return nil, invalid("INVALID_FORMAT", "请核对用途和文件格式，行为只接受 CSV")
	}
	if format == "txt" {
		format = "tsv"
	}
	table, err := source.Read(ctx, format, body)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	if table.ObservedAt.After(now) {
		return nil, invalid("FUTURE_INPUT", "采集时点不能晚于当前时间")
	}
	expires := now.Add(24 * time.Hour).UTC()
	id := store.ID("imp")
	summary := fields{"kind": kind, "import_id": id, "expires_at": expires, "rows": len(table.Rows), "columns": table.Profile(kind)}
	if !table.ObservedAt.IsZero() {
		summary["observed_at"] = table.ObservedAt.UTC()
	}
	profile, err := json.Marshal(summary)
	if err != nil {
		return nil, err
	}
	hash := digest(body)
	err = s.db.Write(ctx, func(c *sql.Conn) error {
		if key != "" {
			if _, err := c.ExecContext(ctx, "DELETE FROM uploads WHERE actor=? AND idem_key=? AND expires_us<=?", actor, key, now.UnixMicro()); err != nil {
				return err
			}
			var saved, old string
			err := c.QueryRowContext(ctx, "SELECT sha256,profile FROM uploads WHERE actor=? AND idem_key=?", actor, key).Scan(&saved, &old)
			if err == nil {
				if hash != saved {
					return fault.New(409, "IDEMPOTENCY_CONFLICT", "推送内容与已登记快照不同")
				}
				profile = []byte(old)
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		_, err := c.ExecContext(ctx, `INSERT INTO uploads(import_id,kind,format,sha256,body,profile,observed_us,created_us,expires_us,actor,idem_key)
 VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, kind, format, hash, body, string(profile), micros(table.ObservedAt), now.UnixMicro(), expires.UnixMicro(), actor, nullable(key))
		return err
	})
	return json.RawMessage(profile), err
}

func (s *Service) readUpload(ctx context.Context, id, kind string) (*dataset.Table, error) {
	var format, hash, actual string
	var body []byte
	err := s.db.Read.QueryRowContext(ctx, `SELECT kind,format,sha256,body FROM uploads WHERE import_id=? AND expires_us>?`, id, s.Now().UnixMicro()).Scan(&actual, &format, &hash, &body)
	if err != nil {
		return nil, err
	}
	if actual != kind || hash != digest(body) {
		return nil, invalid("INVALID_IMPORT", "请核对原件用途与完整性")
	}
	return source.Read(ctx, format, body)
}

type input struct {
	BatchID  string `json:"batch_id"`
	Name     string
	ImportID string `json:"import_id"`
	SourceID string `json:"source_id"`
	Relation string
	Columns  []string
}
type output struct {
	From     string
	ParentID string `json:"from_dataset_id"`
	Mapping  json.RawMessage
}
type spec struct {
	Mode     string
	Inputs   []input
	Outputs  map[string]output
	Observed time.Time `json:"observed_at"`
	Until    time.Time `json:"valid_until"`
}
type evidence struct {
	Grant      string          `json:"grant_digest,omitempty"`
	Role       string          `json:"role"`
	ParentID   string          `json:"parent_dataset_id,omitempty"`
	Names      []string        `json:"input_names"`
	Mapping    json.RawMessage `json:"mapping,omitempty"`
	Schema     string          `json:"schema_digest"`
	Projection string          `json:"projection_digest"`
	Source     string          `json:"source_digest"`
	Observed   int64           `json:"observed_us"`
	Until      int64           `json:"valid_until_us"`
	Purpose    string          `json:"purpose"`
	Complete   bool            `json:"complete"`
}
type subjectProjection struct {
	Terms []string `json:"terms"`
	Ref   []byte   `json:"ref,omitempty"`
}

func (in input) external() source.Input {
	return source.Input{Name: in.Name, SourceID: in.SourceID, Relation: in.Relation, Columns: in.Columns, BatchID: in.BatchID}
}

func (s *Service) prepare(ctx context.Context, r Request) (any, error) {
	var plan spec
	if json.Unmarshal(r.Body, &plan) != nil {
		return nil, invalid("INVALID_RECIPE", "配方无效")
	}
	for _, in := range plan.Inputs {
		if in.SourceID == "" {
			continue
		}
		if !s.sourceAllowed(in) {
			return nil, denied()
		}
		if in.SourceID != "local_feedback" {
			if err := s.Sources.CheckBatch(in.external()); err != nil {
				return nil, err
			}
			if limit := s.Sources.ValidUntil(in.external()); !limit.IsZero() && plan.Until.After(limit) {
				return nil, invalid("EXPIRED", "不得超出批次授权截止")
			}
		} else if in.BatchID != "" {
			return nil, invalid("INVALID_BATCH", "反馈使用固定观察窗")
		}
	}
	if plan.Mode == "materialize" && (plan.Observed.After(s.Now()) || !plan.Until.After(s.Now()) || plan.Until.UnixMicro() <= plan.Observed.UnixMicro()) {
		return nil, invalid("EXPIRED", "请检查采集时间和有效期")
	}
	return s.submit(ctx, r, "dataset", func(ctx context.Context, c *sql.Conn, id string) error {
		return s.registerData(ctx, c, id, r, plan, false)
	}, func(ctx context.Context, id string) error { return s.materialize(ctx, id, plan, r.Body, false) })
}

func (s *Service) registerData(ctx context.Context, c *sql.Conn, id string, r Request, p spec, shortcut bool) error {
	for _, in := range p.Inputs {
		if in.ImportID != "" {
			var kind string
			if err := c.QueryRowContext(ctx, "SELECT kind FROM uploads WHERE import_id=? AND expires_us>?", in.ImportID, s.Now().UnixMicro()).Scan(&kind); err != nil {
				return err
			}
			if !shortcut && kind != "table" || shortcut && kind != in.Name {
				return invalid("INVALID_IMPORT", "请选择与当前用途一致的原件")
			}
			if err := link(ctx, c, "upload/"+in.ImportID, "dataset/"+id); err != nil {
				return err
			}
		} else if !s.sourceAllowed(in) {
			return denied()
		}
	}
	for _, out := range p.Outputs {
		if out.ParentID == "" {
			continue
		}
		var until, observed int64
		err := c.QueryRowContext(ctx, `SELECT observed_us,valid_until_us FROM datasets WHERE dataset_id=? AND protocol=1 AND mode='materialize' AND status='ready'
 AND NOT EXISTS (SELECT 1 FROM invalidations WHERE resource='dataset/'||dataset_id)`, out.ParentID).Scan(&observed, &until)
		if err != nil {
			return err
		}
		if until <= s.Now().UnixMicro() || p.Until.UnixMicro() > until || p.Observed.UnixMicro() > observed {
			return invalid("STALE_INPUT", "复用父版本不能延长有效期或推进水位")
		}
		if err = link(ctx, c, "dataset/"+out.ParentID, "dataset/"+id); err != nil {
			return err
		}
	}
	_, err := c.ExecContext(ctx, `INSERT INTO datasets(dataset_id,mode,spec,status,stage,observed_us,valid_until_us,created_us,actor,idem_key,request_hash)
 VALUES(?,?,?,'running','describe',?,?,?,?,?,?)`, id, p.Mode, string(r.Body), micros(p.Observed), micros(p.Until), s.Now().UnixMicro(), r.Actor, nullable(r.Key), digest(r.Body))
	return err
}

func (s *Service) materialize(ctx context.Context, id string, p spec, body json.RawMessage, shortcut bool) error {
	if err := s.progress(ctx, "dataset", id, "read", 10); err != nil {
		return err
	}
	tables := map[string]*dataset.Table{}
	external := []source.Input{}
	for _, in := range p.Inputs {
		if in.SourceID != "" && in.SourceID != "local_feedback" {
			external = append(external, in.external())
		}
	}
	if len(external) > 0 {
		var err error
		tables, err = s.Sources.Read(ctx, external)
		if err != nil {
			return err
		}
	}
	names := []string{}
	var total int64
	for _, in := range p.Inputs {
		var table *dataset.Table
		var err error
		if in.ImportID != "" {
			kind := "table"
			if shortcut {
				kind = in.Name
			}
			table, err = s.readUpload(ctx, in.ImportID, kind)
		} else if in.SourceID == "local_feedback" {
			table, err = s.readSource(ctx, in, p.Observed)
		} else {
			table = tables[in.Name]
			if table == nil {
				return denied()
			}
		}
		if err != nil {
			return err
		}
		total += table.Bytes
		if total > 4*dataset.MaxBytes {
			return invalid("BUDGET_EXCEEDED", "所有输入合计不能超过 40 MiB")
		}
		tables[in.Name] = table
		names = append(names, in.Name)
	}
	parents := map[string]*dataset.Snapshot{}
	refs := map[string][]byte{}
	for role, out := range p.Outputs {
		if out.ParentID == "" {
			continue
		}
		data, originals, err := s.snapshot(ctx, out.ParentID)
		if err != nil {
			return err
		}
		parents[out.ParentID] = data
		if role == "subjects" {
			refs = originals
		}
	}
	if err := s.progress(ctx, "dataset", id, "transform", 40); err != nil {
		return err
	}
	d, err := dataset.Materialize(ctx, body, tables, parents)
	if err != nil {
		return err
	}
	grant, err := s.grants(p.Inputs)
	if err != nil {
		return err
	}
	var proofs []evidence
	if p.Mode == "materialize" {
		if p.Outputs["subjects"].From != "" {
			protected := make(map[string][]string, len(d.Subjects))
			for raw, terms := range d.Subjects {
				key := s.subjectKey(raw)
				protected[key] = terms
				if s.SubjectExport {
					refs[key] = s.cipher.Seal(nil, nil, []byte(raw), []byte(key))
				}
			}
			d.Subjects = protected
		}
		if p.Outputs["events"].From != "" {
			for k, event := range d.Events {
				event.SessionID = s.hash("session", event.SessionID)
				d.Events[k] = event
			}
		}
		if err = s.saveRows(ctx, id, d, refs); err != nil {
			return err
		}
		for _, role := range []string{"catalog", "subjects", "events"} {
			out, ok := p.Outputs[role]
			if !ok {
				continue
			}
			projection := dataset.Digest(d.Subjects)
			if role == "events" {
				projection = dataset.Digest(d.Events)
			}
			if role == "catalog" {
				projection = d.CatalogDigest
				out.Mapping = d.Mapping
			}
			proofs = append(proofs, evidence{Grant: grant, Role: role, ParentID: out.ParentID, Names: names, Mapping: out.Mapping, Schema: dataset.Digest(out), Projection: projection, Source: dataset.Digest(d.Report["inputs"]), Observed: p.Observed.UnixMicro(), Until: p.Until.UnixMicro(), Purpose: "recommendation", Complete: true})
		}
	}
	if proofs == nil {
		proofs = []evidence{}
	}
	stored, err := json.Marshal(proofs)
	if err != nil {
		return err
	}
	report, err := json.Marshal(d.Report)
	if err != nil {
		return err
	}
	return s.db.Write(ctx, func(c *sql.Conn) error {
		if p.Mode == "materialize" {
			if err := verifySubjects(ctx, c, id, p.Observed.UnixMicro()); err != nil {
				return err
			}
		}
		return store.One(c.ExecContext(ctx, `UPDATE datasets SET status='ready',stage='seal',progress=100,parents=?,digest=?,report=?
 WHERE dataset_id=? AND status='running' AND (valid_until_us IS NULL OR valid_until_us>?)
 AND NOT EXISTS (SELECT 1 FROM invalidations WHERE resource='dataset/'||dataset_id)`, string(stored), d.Report["digest"], string(report), id, s.Now().UnixMicro()))
	})
}

func verifySubjects(ctx context.Context, c *sql.Conn, id string, observed int64) error {
	var deniedSubject bool
	err := c.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM blocks b JOIN dataset_rows r ON r.row_key=b.entity_id
 WHERE r.dataset_id=? AND r.role='subjects' AND b.scope='subject' AND (b.blocked_us IS NOT NULL OR b.allow_from_us>?))`, id, observed).Scan(&deniedSubject)
	if err != nil {
		return err
	}
	if deniedSubject {
		return denied()
	}
	return nil
}

func (s *Service) saveRows(ctx context.Context, id string, d *dataset.Snapshot, refs map[string][]byte) error {
	rows := [][]any{}
	add := func(role, key string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		rows = append(rows, []any{id, role, key, string(raw)})
		return nil
	}
	for k, v := range d.Items {
		if err := add("catalog", k, v); err != nil {
			return err
		}
	}
	for k, v := range d.Subjects {
		if err := add("subjects", k, subjectProjection{v, refs[k]}); err != nil {
			return err
		}
	}
	for k, v := range d.Events {
		if err := add("events", k, v); err != nil {
			return err
		}
	}
	return s.writeRows(ctx, "INSERT INTO dataset_rows(dataset_id,role,row_key,payload) VALUES(?,?,?,?)", rows)
}

func (s *Service) snapshot(ctx context.Context, id string) (*dataset.Snapshot, map[string][]byte, error) {
	var observed int64
	var parents string
	err := s.db.Read.QueryRowContext(ctx, `SELECT observed_us,parents FROM datasets WHERE dataset_id=? AND protocol=1 AND mode='materialize' AND status='ready' AND valid_until_us>?
 AND NOT EXISTS(SELECT 1 FROM invalidations WHERE resource='dataset/'||dataset_id)`, id, s.Now().UnixMicro()).Scan(&observed, &parents)
	if err != nil {
		return nil, nil, err
	}
	d := &dataset.Snapshot{ObservedAt: time.UnixMicro(observed).UTC()}
	var evidenceList []evidence
	if err = json.Unmarshal([]byte(parents), &evidenceList); err != nil {
		return nil, nil, err
	}
	for _, item := range evidenceList {
		if !item.Complete {
			return nil, nil, denied()
		}
		switch item.Role {
		case "catalog":
			d.Mapping = item.Mapping
			d.CatalogDigest = item.Projection
			d.Items = map[string]dataset.Item{}
		case "subjects":
			d.Subjects = map[string][]string{}
		case "events":
			d.Events = map[string]dataset.Event{}
		}
	}
	refs := map[string][]byte{}
	rows, err := s.db.Read.QueryContext(ctx, "SELECT role,row_key,payload FROM dataset_rows WHERE dataset_id=?", id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var role, key string
		var raw []byte
		if err = rows.Scan(&role, &key, &raw); err != nil {
			return nil, nil, err
		}
		switch role {
		case "catalog":
			var item dataset.Item
			err = json.Unmarshal(raw, &item)
			if d.Items == nil {
				return nil, nil, denied()
			}
			d.Items[key] = item
		case "events":
			var event dataset.Event
			err = json.Unmarshal(raw, &event)
			if d.Events == nil {
				return nil, nil, denied()
			}
			d.Events[key] = event
		case "subjects":
			var projection subjectProjection
			err = json.Unmarshal(raw, &projection)
			if d.Subjects == nil {
				return nil, nil, denied()
			}
			d.Subjects[key] = projection.Terms
			refs[key] = projection.Ref
		}
		if err != nil {
			return nil, nil, err
		}
	}
	return d, refs, rows.Err()
}

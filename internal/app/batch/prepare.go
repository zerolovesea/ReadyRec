package batch

import (
	"cmp"
	"context"
	"crypto/sha256"
	"maps"
	"slices"
	"strconv"

	"readyrec/internal/dataset/history"
	"readyrec/internal/store/batchdb"
	"readyrec/internal/store/parts"
)

type versions map[string][]history.Version
type entities map[string]history.Version

type dimensions struct {
	subjects, catalog, bindings versions
	signals                     map[[2]string][]history.Version
}

func (v versions) at(at int64) (entities, error) {
	rows := entities{}
	for key, versions := range v {
		value, ok, err := history.Select(versions, at, at, "state", 0)
		if err != nil {
			return nil, err
		}
		if ok {
			rows[key] = value
		}
	}
	return rows, nil
}

func version(row map[string]string, role string, p history.Prepare) (history.Version, error) {
	v := history.Version{Key: row["id"], Tags: row["tags"], Group: row["group"], Active: row["state"] == p.Source.Roles["catalog"]["active"]}
	var err error
	switch role {
	case "subject_history":
		v.Key = row["subject"]
	case "catalog_history":
		v.Key = row["item"]
	case "bindings":
		v.Key = row["number"]
		v.Value = row["subject"]
		if p.Source.Entity == "number_instance" {
			v.Value = row["instance"]
		}
		if v.Value == "" {
			return v, problem("MISSING_BINDING")
		}
	case "signals":
		v.Key, v.Feature, v.Value = row["entity"], row["feature"], row["value"]
	case "catalog", "subjects":
		if v.Key == "" {
			return v, problem("INVALID_ROW")
		}
		return v, nil
	}
	if v.Key == "" {
		return v, problem("INVALID_ROW")
	}
	if v.Start, err = micros(row["start"]); err != nil {
		return v, err
	}
	if row["stop"] != "" {
		if v.Stop, err = micros(row["stop"]); err != nil || v.Stop <= v.Start {
			return v, problem("INVALID_WINDOW")
		}
	}
	if v.Known, err = micros(row["known"]); err != nil {
		return v, err
	}
	if v.Revision, err = strconv.ParseInt(row["revision"], 10, 64); err != nil || v.Revision < 0 {
		return v, problem("INVALID_ROW")
	}
	return v, nil
}

func (t *task) dimensions(ctx context.Context, inputs map[string]string) (dimensions, error) {
	d := dimensions{versions{}, versions{}, versions{}, map[[2]string][]history.Version{}}
	current := map[string]entities{"subjects": {}, "catalog": {}}
	historical := t.p.Source.Evidence == "historical"
	for _, role := range []string{"subjects", "catalog", "subject_history", "catalog_history", "bindings", "signals"} {
		if t.p.Source.Roles[role] == nil {
			continue
		}
		type revision struct {
			key, feature    string
			start, revision int64
		}
		seen := map[revision]history.Version{}
		digest, err := t.source.Scan(ctx, role, func(row map[string]string) error {
			v, err := version(row, role, t.p)
			if err != nil {
				return err
			}
			key := revision{v.Key, v.Feature, v.Start, v.Revision}
			if old, ok := seen[key]; ok {
				if role == "subjects" || role == "catalog" {
					return problem("DUPLICATE_ID")
				}
				if old != v {
					return problem("DUPLICATE_REVISION")
				}
				return nil
			}
			seen[key] = v
			switch role {
			case "subjects", "catalog":
				current[role][v.Key] = v
			case "subject_history":
				d.subjects[v.Key] = append(d.subjects[v.Key], v)
			case "catalog_history":
				d.catalog[v.Key] = append(d.catalog[v.Key], v)
			case "bindings":
				d.bindings[v.Key] = append(d.bindings[v.Key], v)
			case "signals":
				key := [2]string{v.Key, v.Feature}
				d.signals[key] = append(d.signals[key], v)
			}
			return nil
		})
		if err != nil {
			return d, err
		}
		inputs[role] = digest
	}
	for _, role := range []string{"subjects", "catalog"} {
		rows := current[role]
		dst := d.subjects
		if role == "catalog" {
			dst = d.catalog
		}
		if len(rows) == 0 {
			return d, problem("MISSING_PART")
		}
		if !historical {
			clear(dst)
		}
		for key, want := range rows {
			if !historical {
				dst[key] = []history.Version{want}
				continue
			}
			got, ok, err := history.Select(dst[key], t.At, t.At, "state", 0)
			if err != nil {
				return d, err
			}
			if !ok || got.Tags != want.Tags || got.Group != want.Group || got.Active != want.Active {
				return d, problem("HISTORY_UNPROVEN")
			}
		}
		for key := range dst {
			if _, ok := rows[key]; !ok {
				if role == "subjects" {
					delete(dst, key)
					continue
				}
				if _, active, err := history.Select(dst[key], t.At, t.At, "state", 0); err != nil || active {
					return d, problem("HISTORY_UNPROVEN")
				}
			}
		}
	}
	if t.p.Source.Entity == "number_instance" {
		resolved, err := d.bindings.at(t.At)
		if err != nil {
			return d, err
		}
		active := map[string]int{}
		for _, v := range resolved {
			active[v.Value]++
		}
		for id := range d.subjects {
			if active[id] != 1 {
				return d, problem("MISSING_BINDING")
			}
		}
	}
	return d, nil
}

func (s *Service) manifest(ctx context.Context, t *task, role string, n int) (*parts.Manifest, error) {
	m, err := parts.New(ctx, s.Store.Dir, t.Attempt, role, n)
	if err == nil {
		t.files = append(t.files, m)
	}
	return m, err
}

func versionKey(v history.Version) string { return v.Key }
func eventKey(v history.Event) string     { return v.Subject }

func (s *Service) prepare(ctx context.Context, t *task) error {
	inputs := map[string]string{}
	d, err := t.dimensions(ctx, inputs)
	if err != nil {
		return err
	}
	_, blocks, err := batchdb.Blocks(ctx, s.Store.Read)
	if err != nil {
		return err
	}
	n := t.p.Execution.Buckets
	counts := map[string]int{"targets": len(d.subjects), "events": 0, "unmatched": 0, "ambiguous": 0, "duplicates": 0, "cold": 0, "missing_parts": 0, "catalog": len(d.catalog)}
	cat, err := s.manifest(ctx, t, "catalog", 1)
	if err != nil {
		return err
	}
	users, err := s.manifest(ctx, t, "subjects", n)
	if err != nil {
		return err
	}
	events, err := s.manifest(ctx, t, "interactions", n)
	if err != nil {
		return err
	}
	var items []history.Version
	for _, key := range slices.Sorted(maps.Keys(d.catalog)) {
		items = append(items, d.catalog[key]...)
	}
	if err := parts.Append(ctx, cat, 0, items, versionKey); err != nil {
		return err
	}
	targets := make([][]history.Version, n)
	for _, id := range slices.Sorted(maps.Keys(d.subjects)) {
		if allowed, blocked := blocks[s.SubjectKey(id)]; blocked {
			if allowed == 0 || t.p.Source.Evidence != "historical" || t.source.Files["interactions"].Start.UnixMicro() < allowed {
				return problem("SUBJECT_REVOKED")
			}
			for _, v := range d.subjects[id] {
				if v.Known < allowed {
					return problem("SUBJECT_REVOKED")
				}
			}
		}
		bucket := t.p.Bucket(id)
		targets[bucket] = append(targets[bucket], d.subjects[id]...)

	}
	for i, rows := range targets {
		if err := parts.Append(ctx, users, i, rows, versionKey); err != nil {
			return err
		}
	}
	// 全批事件号摘要独立于主体分桶，阻止跨桶同号冲突。每桶只保留一个待写块。
	seen := map[[32]byte][32]byte{}
	warm := map[string]bool{}
	aggregate := history.NewCounts(t.p, t.At)
	chunks := make([][]history.Event, n)
	totals := make([]int, n)
	flush := func(i int) error {
		rows := chunks[i]
		slices.SortFunc(rows, func(a, b history.Event) int {
			if d := cmp.Compare(a.Subject, b.Subject); d != 0 {
				return d
			}
			if d := cmp.Compare(a.At, b.At); d != 0 {
				return d
			}
			return cmp.Compare(a.ID, b.ID)
		})
		if err := parts.Append(ctx, events, i, rows, eventKey); err != nil {
			return err
		}
		chunks[i] = nil
		return nil
	}
	digest, err := t.source.Scan(ctx, "interactions", func(row map[string]string) error {
		id := sha256.Sum256([]byte(row["id"]))
		sig := sha256.Sum256([]byte(encode(row)))
		if prev, ok := seen[id]; ok {
			if prev != sig {
				return problem("DUPLICATE_ID")
			}
			counts["duplicates"]++
			return nil
		}
		seen[id] = sig
		event, err := parseEvent(row)
		if err != nil {
			return err
		}
		if event.Known > t.At || event.At >= t.At || !slices.Contains(t.p.Samples.History, event.Scene) && !slices.Contains(t.p.Samples.Exclude, event.Scene) {
			counts["outside"]++
			return nil
		}
		// 去重针对原始事件。归属修订可产生多条互不重叠的可知区间，
		// 当前快照只统计截止时仍有效的那条，回放时再按相应切点选择。
		versions := []history.Event{event}
		if t.p.Source.Key == "number" {
			versions, err = history.Assign(event, d.bindings[event.Subject], t.At)
			if err != nil {
				return err
			}
		}
		matched := false
		for _, resolved := range versions {
			if d.subjects[resolved.Subject] == nil {
				continue
			}
			if allowed, blocked := blocks[s.SubjectKey(resolved.Subject)]; blocked && (allowed == 0 || resolved.At < allowed) {
				return problem("SUBJECT_REVOKED")
			}
			if resolved.Replaced == 0 {
				matched = true
				counts["events"]++
				if d.catalog[resolved.Item] == nil {
					counts["unknown_items"]++
				}
				if resolved.At >= t.p.Source.At.AddDate(0, 0, -t.p.Source.Days).UnixMicro() && slices.Contains(t.p.Samples.Positive, resolved.Action) && slices.Contains(t.p.Samples.History, resolved.Scene) {
					warm[resolved.Subject] = true
				}
				if err := aggregate.Add(resolved); err != nil {
					return err
				}
			}
			bucket := t.p.Bucket(resolved.Subject)
			totals[bucket]++
			if totals[bucket] > 250_000 {
				return problem("BUDGET_EXCEEDED")
			}
			chunks[bucket] = append(chunks[bucket], resolved)
			if len(chunks[bucket]) >= 1024 {
				if err := flush(bucket); err != nil {
					return err
				}
			}
		}
		if !matched {
			counts["unmatched"]++
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := range chunks {
		if err := flush(i); err != nil {
			return err
		}
	}
	if err := s.measures(ctx, t, d, counts, aggregate); err != nil {
		return err
	}
	counts["cold"] = len(d.subjects) - len(warm)
	inputs["interactions"] = digest
	t.Input = hash(t.source, inputs)
	t.Report = encode(counts)
	t.Digest = hash(t.Input, t.Feature, t.Grant, t.Report)
	return nil
}

func parseEvent(row map[string]string) (history.Event, error) {
	e := history.Event{ID: row["id"], Subject: row["subject"], Item: row["item"], Action: row["action"], Scene: row["scene"], Session: row["session"]}
	if e.ID == "" || e.Subject == "" || e.Item == "" || e.Scene == "" || e.Action == "" {
		return e, problem("INVALID_ROW")
	}
	var err error
	e.At, err = micros(row["time"])
	if err != nil {
		return e, err
	}
	e.Known = e.At
	if _, ok := row["available_at"]; ok {
		if e.Known, err = micros(row["available_at"]); err != nil || e.Known < e.At {
			return e, problem("INVALID_ROW")
		}
	}
	return e, nil
}

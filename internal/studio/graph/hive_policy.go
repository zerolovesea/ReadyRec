package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"readyrec/internal/studio/data"
)

type sourceRule struct {
	Database    string   `json:"database"`
	Prefix      string   `json:"prefix"`
	Columns     []string `json:"columns"`
	Preview     bool     `json:"preview"`
	Materialize bool     `json:"materialize"`
	Train       bool     `json:"train"`
	Projects    []string `json:"projects,omitempty"`
}
type hivePolicy struct {
	Sources []sourceRule `json:"sources"`
}
type sourceSelection struct {
	Database  string            `json:"database"`
	Table     string            `json:"table"`
	Partition map[string]string `json:"partition"`
	Columns   []string          `json:"columns"`
}
type hiveSource struct {
	Name string `json:"name"`
	sourceSelection
}

var hiveID = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]{0,63}$")
var hiveValue = regexp.MustCompile("^[a-zA-Z0-9_.:+ -]{1,128}$")
var denied = errors.New("当前项目未登记该 Hive 来源、字段或所需操作的授权")

func validColumns(names []string, max int) bool {
	if len(names) == 0 || len(names) > max {
		return false
	}
	seen := map[string]bool{"__rr_id": true}
	for _, c := range names {
		key := strings.ToLower(c)
		if !hiveID.MatchString(c) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func readPolicy() (hivePolicy, error) {
	var empty, p hivePolicy
	const path = ".rr-private/hive-sources.json"
	invalid := errors.New("请检查私有 Hive 来源登记文件及权限")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 256<<10 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return empty, invalid
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return empty, invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(&struct{}{}) != io.EOF || len(p.Sources) == 0 || len(p.Sources) > 128 {
		return empty, invalid
	}
	for i, r := range p.Sources {
		if !hiveID.MatchString(r.Database) || r.Database != strings.ToLower(r.Database) || r.Prefix == "" || r.Prefix != "*" && (!hiveID.MatchString(r.Prefix) || r.Prefix != strings.ToLower(r.Prefix)) || !slices.Equal(r.Columns, []string{"*"}) && !validColumns(r.Columns, 2048) {
			return empty, invalid
		}
		if r.Prefix == "*" {
			p.Sources[i].Prefix = ""
		}
	}
	return p, nil
}
func (p hivePolicy) rules(project, db string) []sourceRule {
	var out []sourceRule
	for _, r := range p.Sources {
		if (db == "" || r.Database == db) && (len(r.Projects) == 0 || slices.Contains(r.Projects, project)) {
			out = append(out, r)
		}
	}
	return out
}
func (p hivePolicy) rule(project, db, table string) (sourceRule, error) {
	var best sourceRule
	if db == "" || !hiveID.MatchString(table) || strings.ToLower(table) != table {
		return best, denied
	}
	for _, r := range p.rules(project, db) {
		if strings.HasPrefix(table, r.Prefix) && (best.Database == "" || len(r.Prefix) >= len(best.Prefix)) {
			if best.Database != "" && r.Prefix == best.Prefix {
				return sourceRule{}, denied
			}
			best = r
		}
	}
	if best.Database == "" {
		return best, denied
	}
	return best, nil
}

func (p hivePolicy) authorize(project string, q sourceSelection, materialize bool) (sourceRule, error) {
	r, err := p.rule(project, q.Database, q.Table)
	if err != nil || !validColumns(q.Columns, 64) || q.Partition == nil || len(q.Partition) > 64 ||
		materialize && !(r.Train && r.Materialize) || !materialize && !r.Preview {
		return sourceRule{}, denied
	}
	allowed := func(name string) bool { return r.Columns[0] == "*" || slices.Contains(r.Columns, name) }
	for _, name := range q.Columns {
		if !allowed(name) {
			return sourceRule{}, denied
		}
	}
	for k, v := range q.Partition {
		if !hiveID.MatchString(k) || !hiveValue.MatchString(v) || !allowed(k) {
			return sourceRule{}, denied
		}
	}
	return r, nil
}

func (s *service) binding(project string, h data.HiveTable, cols []string) (string, error) {
	if s.reason != "" || s.st.HistoryOnly {
		return "", denied
	}
	p, err := readPolicy()
	if err != nil {
		return "", err
	}
	r, err := p.authorize(project, sourceSelection{h.Database, h.Table, h.Partition, cols}, true)
	if err != nil {
		return "", err
	}
	h.Grant = ""
	return digest([]any{"hive-source-v1", s.g.site, project, r, h, cols}), nil
}
func (s *service) verifyGrant(ctx context.Context, project string, h data.HiveTable, cols []string) error {
	sum, err := s.binding(project, h, cols)
	if err != nil || sum != h.Grant {
		return denied
	}
	return ctx.Err()
}

// Historical metadata can remain visible after revocation, but predictions
// and the partition receipt must not be served without current grants.
func (s *service) visible(ctx context.Context, project string, job Job) Job {
	if job.Plan.Snapshot != nil {
		return job.snapshotView()
	}
	if !job.Plan.Hive || len(job.Preview) == 0 && job.Receipt == nil {
		return job
	}
	var version data.FeatureVersion
	var snap data.Snapshot
	allowed := s.st.Get(ctx, project, "feature_version", job.Plan.Config.FeatureVersion, &version) == nil && version.Hive &&
		s.st.Get(ctx, project, "snapshot", version.SnapshotID, &snap) == nil && len(snap.Tables) > 0
	for _, table := range snap.Tables {
		if table.Hive == nil || s.verifyGrant(ctx, project, *table.Hive, table.Columns) != nil {
			allowed = false
			break
		}
	}
	if !allowed {
		job.Preview = nil
		job.Receipt = nil
		job.Error = "Hive 来源授权已变化，已隐藏预览和回执"
	}
	return job
}

func (job Job) snapshotView() Job {
	// Older records allocated delivery targets for all training jobs.
	// The site snapshot grant never authorizes a row-level result.
	job.Targets = []Target{}
	job.Preview, job.Receipt, job.Benchmarks = nil, nil, nil
	job.OutputDigest, job.Generation, job.Decision, job.ApprovalTime = "", 0, "", nil
	if !snapshotMetrics(job.Metrics, false) {
		job.Metrics = metrics{}
	}
	if job.Torch != nil {
		for _, epoch := range job.Torch.Epochs {
			if !snapshotMetrics(epoch, true) {
				job.Torch = nil
				break
			}
		}
	}
	return job
}

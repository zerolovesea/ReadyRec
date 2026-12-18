// Package warehouse 校验 Spark 作业及其域内证据，持久化提交和对账状态。该包没有发布权限。
package warehouse

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"readyrec/docs/reference"
)

var (
	invalidJob      = errors.New("INVALID_SPARK_JOB")
	invalidResult   = errors.New("INVALID_SPARK_RESULT")
	invalidEvidence = errors.New("INVALID_SPARK_EVIDENCE")
	invalidConfig   = errors.New("INVALID_SPARK_CONFIG")
	validID         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	tooPrecise      = regexp.MustCompile(`[.,][0-9]{7}`)
)

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

type validators struct {
	job, result, role *jsonschema.Schema
}

var contracts = sync.OnceValues(func() (validators, error) {
	var v validators
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	for _, name := range []string{"job", "result"} {
		data, err := reference.Assets.ReadFile("api/spark-" + name + ".schema.json")
		if err != nil {
			return v, err
		}
		var schema any
		if err := json.Unmarshal(data, &schema); err != nil {
			return v, err
		}
		if err := compiler.AddResource("urn:readyrec:spark:"+name, schema); err != nil {
			return v, err
		}
	}
	var err error
	if v.job, err = compiler.Compile("urn:readyrec:spark:job"); err != nil {
		return v, err
	}
	if v.result, err = compiler.Compile("urn:readyrec:spark:result"); err != nil {
		return v, err
	}
	v.role, err = compiler.Compile("urn:readyrec:spark:result#/properties/roles/items")
	return v, err
})

// value 在 JSON 转成 map 之前拒绝重名字段，避免两种运行时取到不同的摘要输入。
func value(d *json.Decoder, depth int) (any, error) {
	if depth > 16 {
		return nil, invalidEvidence
	}
	tok, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		fields := map[string]any{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, invalidEvidence
			}
			if _, dup := fields[name]; dup {
				return nil, invalidEvidence
			}
			item, err := value(d, depth+1)
			if err != nil {
				return nil, err
			}
			fields[name] = item
		}
		if end, err := d.Token(); err != nil || end != json.Delim('}') {
			return nil, invalidEvidence
		}
		return fields, nil
	case json.Delim('['):
		var list []any
		for d.More() {
			item, err := value(d, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		if end, err := d.Token(); err != nil || end != json.Delim(']') {
			return nil, invalidEvidence
		}
		return list, nil
	}
	return tok, nil
}

func decode(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, invalidEvidence
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	obj, err := value(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, invalidEvidence
	}
	return obj, nil
}

// Job 为已校验的 format=1 任务。指纹可跨桶重试，EnvelopeDigest 只对应一次提交。
type Job struct {
	AttemptID      string    `json:"attempt_id"`
	Owner          string    `json:"owner"`
	OwnerID        string    `json:"owner_id"`
	Phase          string    `json:"phase"`
	Mode           string    `json:"mode"`
	AsOf           time.Time `json:"as_of"`
	BucketCount    int       `json:"bucket_count"`
	Output         string    `json:"output_ref"`
	Buckets        []int     `json:"-"`
	Fingerprint    string    `json:"-"`
	EnvelopeDigest string    `json:"-"`
	refs           map[string]string
	hashes         map[string]string
}

// ParseJob 复核角色、隔离、桶序和 UTC 微秒精度。拒绝隐式舍入或字段覆盖。
func ParseJob(raw []byte) (Job, error) {
	var j Job
	if len(raw) > 2<<20 {
		return j, invalidJob
	}
	v, err := contracts()
	if err != nil {
		return j, err
	}
	obj, err := decode(raw)
	if err != nil || v.job.Validate(obj) != nil || json.Unmarshal(raw, &j) != nil {
		return j, invalidJob
	}
	fields := obj.(map[string]any)
	if tooPrecise.MatchString(fields["as_of"].(string)) {
		return j, invalidJob
	}
	switch list := fields["buckets"].(type) {
	case string:
		for i := 0; i < j.BucketCount; i++ {
			j.Buckets = append(j.Buckets, i)
		}
	case []any:
		for _, token := range list {
			n, err := token.(json.Number).Int64()
			if err != nil || n >= int64(j.BucketCount) || len(j.Buckets) > 0 && n <= int64(j.Buckets[len(j.Buckets)-1]) {
				return j, invalidJob
			}
			j.Buckets = append(j.Buckets, int(n))
		}
	default:
		return j, invalidJob
	}
	frozen := map[string]any{"as_of_us": j.AsOf.UnixMicro()}
	j.refs, j.hashes = map[string]string{}, map[string]string{}
	for key, val := range fields {
		if strings.HasSuffix(key, "_ref") {
			j.refs[strings.TrimSuffix(key, "_ref")] = val.(string)
		}
		if strings.HasSuffix(key, "_digest") {
			frozen[key] = val
			j.hashes[strings.TrimSuffix(key, "_digest")] = val.(string)
		}
	}
	for _, key := range []string{"format", "owner", "owner_id", "phase", "goal", "mode", "scope", "bucket_count"} {
		frozen[key] = fields[key]
	}
	encoded, err := json.Marshal(frozen)
	if err != nil {
		return j, err
	}
	j.Fingerprint = digest(encoded)
	j.EnvelopeDigest = digest(raw)
	return j, nil
}

// Part 是结果清单中一个逻辑桶的元数据，路径相对本次 output_ref。
type Part struct {
	Role   string `json:"role"`
	Bucket int    `json:"bucket"`
	Path   string `json:"relative_path"`
	Rows   int64  `json:"rows"`
	Bytes  int64  `json:"bytes"`
	Digest string `json:"digest"`
}

// Result 只携带分片和聚合指标的引用，不持有推荐明细。
type Result struct {
	AttemptID                   string           `json:"attempt_id"`
	Phase                       string           `json:"phase"`
	Fingerprint                 string           `json:"fingerprint"`
	Metrics                     string           `json:"metrics_ref"`
	Counts                      map[string]int64 `json:"counts"`
	Parts                       []Part           `json:"-"`
	resultDigest, metricsDigest string
}

type key struct {
	role   string
	bucket int
}

// ParseResult 逐项校验 roles，限制内存开销，拒绝重复路径、漏桶、错阶段或错误角色。
func ParseResult(job Job, roles []string, input io.Reader) (Result, error) {
	var out Result
	schemas, err := contracts()
	if err != nil {
		return out, err
	}
	if len(roles) == 0 || len(roles) > 16 {
		return out, invalidConfig
	}
	wanted := map[string]bool{}
	for _, role := range roles {
		if !validID.MatchString(role) || wanted[role] {
			return out, invalidConfig
		}
		wanted[role] = true
	}
	reader := io.LimitedReader{R: input, N: 256 << 20}
	d := json.NewDecoder(&reader)
	d.UseNumber()
	if open, err := d.Token(); err != nil || open != json.Delim('{') {
		return out, invalidResult
	}
	header := map[string]any{}
	seen := map[key]bool{}
	paths := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return out, invalidResult
		}
		if _, dup := header[name]; dup {
			return out, invalidResult
		}
		if name != "roles" {
			if header[name], err = value(d, 1); err != nil {
				return out, invalidResult
			}
			continue
		}
		if open, err := d.Token(); err != nil || open != json.Delim('[') {
			return out, invalidResult
		}
		for d.More() {
			entry, err := value(d, 1)
			if err != nil || schemas.role.Validate(entry) != nil {
				return out, invalidResult
			}
			raw, err := json.Marshal(entry)
			var p Part
			if err != nil || json.Unmarshal(raw, &p) != nil {
				return out, invalidResult
			}
			k := key{p.Role, p.Bucket}
			_, found := slices.BinarySearch(job.Buckets, p.Bucket)
			if !found || !wanted[p.Role] || seen[k] || paths[p.Path] || p.Path == "result.json" || (p.Rows == 0) != (p.Bytes == 0) {
				return out, invalidResult
			}
			seen[k], paths[p.Path] = true, true
			out.Parts = append(out.Parts, p)
			// 已逐条验证全部元素，顶层只需保留第一项以复核数组的非空约束。
			if len(out.Parts) == 1 {
				header[name] = []any{entry}
			}
		}
		if end, err := d.Token(); err != nil || end != json.Delim(']') || len(out.Parts) == 0 {
			return out, invalidResult
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return out, invalidResult
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) || reader.N <= 0 || schemas.result.Validate(header) != nil {
		return out, invalidResult
	}
	raw, err := json.Marshal(header)
	if err != nil || json.Unmarshal(raw, &out) != nil || out.AttemptID != job.AttemptID || out.Phase != job.Phase || out.Fingerprint != job.Fingerprint || len(seen) != len(wanted)*len(job.Buckets) || paths[out.Metrics] || out.Metrics == "result.json" {
		return out, invalidResult
	}
	return out, nil
}

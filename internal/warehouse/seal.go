package warehouse

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// ErrCoverage 表示输入尝试缺桶、重叠或无法绑定到同一个资源和执行计划。
var ErrCoverage = errors.New("INVALID_SPARK_COVERAGE")

// SealReport 只返回账本内的相对引用和汇总。清单不改变工作区代次或线上指针。
type SealReport struct {
	Manifest    string           `json:"manifest_ref"`
	Digest      string           `json:"manifest_digest"`
	Fingerprint string           `json:"fingerprint"`
	Phase       string           `json:"phase"`
	Attempts    int              `json:"attempt_count"`
	Buckets     int              `json:"bucket_count"`
	Rows        map[string]int64 `json:"rows"`
}

type provenance struct {
	ID             string `json:"attempt_id"`
	RemoteID       string `json:"remote_id"`
	EnvelopeDigest string `json:"envelope_digest"`
	Output         string `json:"output_ref"`
	ResultDigest   string `json:"result_digest"`
	Metrics        string `json:"metrics_ref"`
	MetricsDigest  string `json:"metrics_digest"`
}

func proof(j Job, remoteID string, r Result) provenance {
	return provenance{j.AttemptID, remoteID, j.EnvelopeDigest, j.Output, r.resultDigest, r.Metrics, r.metricsDigest}
}

func proofPath(id string) string { return filepath.Join("spark-proofs", id+".sha256") }

func proofDigest(j Job, remoteID string, r Result) string {
	data, _ := json.Marshal(proof(j, remoteID, r))
	return digest(data)
}

func (c *Coordinator) pin(ctx context.Context, j Job, remoteID string, r Result) error {
	_, err := immutable(ctx, filepath.Join(c.Store.Dir, proofPath(j.AttemptID)), func(w io.Writer) error {
		_, err := io.WriteString(w, proofDigest(j, remoteID, r))
		return err
	})
	return err
}

// immutable 只在本机账本中使用。临时文件落盘后原子创建目标，重放仅核对、不覆盖。
func immutable(ctx context.Context, target string, write func(io.Writer) error) (string, error) {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	w := bufio.NewWriterSize(io.MultiWriter(f, h), 64<<10)
	err = write(w)
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return "", err
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if err := os.Link(f.Name(), target); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if err := verifyFile(ctx, dir, filepath.Base(target), hash, -1, -1); err != nil {
			return "", err
		}
	}
	d, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	return hash, errors.Join(d.Sync(), d.Close())
}

type manifestHeader struct {
	Format      int              `json:"format"`
	Owner       string           `json:"owner"`
	OwnerID     string           `json:"owner_id"`
	Phase       string           `json:"phase"`
	Mode        string           `json:"mode"`
	Buckets     int              `json:"bucket_count"`
	Fingerprint string           `json:"fingerprint"`
	Attempts    []provenance     `json:"attempts"`
	Rows        map[string]int64 `json:"rows"`
}

type bucketPart struct {
	AttemptID string `json:"attempt_id"`
	Part
}

// Seal 从至多三次已对账的成功尝试中按桶序生成独立清单。每次调用逐项回读原文件。
// 每个桶只属于一次尝试，fit 必须是单次全量。拒绝合并未核实或部分失败的结果。
func (c *Coordinator) Seal(ctx context.Context, ids []string) (SealReport, error) {
	return c.seal(ctx, ids, nil)
}

func (c *Coordinator) seal(ctx context.Context, ids []string, trusted *Publication) (SealReport, error) {
	if len(ids) < 1 || len(ids) > 3 {
		return SealReport{}, ErrCoverage
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	var header manifestHeader
	var refs map[string]string
	var sources []string
	var parts [][]Part
	outputs, applications := map[string]bool{}, map[string]bool{}
	for i, id := range ids {
		if !validID.MatchString(id) || i > 0 && ids[i-1] == id {
			return SealReport{}, ErrCoverage
		}
		a, j, result, err := c.verified(ctx, id)
		if err != nil {
			return SealReport{}, err
		}
		if trusted != nil {
			trusted.Job, trusted.Result = j, result
		}
		frozen := maps.Clone(j.refs)
		delete(frozen, "output")
		if i == 0 {
			header = manifestHeader{Format: 1, Owner: j.Owner, OwnerID: j.OwnerID, Phase: j.Phase,
				Mode: j.Mode, Buckets: j.BucketCount, Fingerprint: j.Fingerprint, Rows: map[string]int64{}}
			refs = frozen
			sources = make([]string, j.BucketCount)
			parts = make([][]Part, j.BucketCount)
		}
		if header.Fingerprint != j.Fingerprint || header.Owner != j.Owner || header.OwnerID != j.OwnerID ||
			header.Phase != j.Phase || header.Buckets != j.BucketCount || !maps.Equal(refs, frozen) ||
			outputs[j.Output] || applications[a.RemoteID] || j.Phase == "fit" && len(ids) != 1 {
			return SealReport{}, ErrCoverage
		}
		outputs[j.Output], applications[a.RemoteID] = true, true
		header.Attempts = append(header.Attempts, proof(j, a.RemoteID, result))
		for _, b := range j.Buckets {
			if sources[b] != "" {
				return SealReport{}, ErrCoverage
			}
			sources[b] = id
			parts[b] = make([]Part, 0, len(c.Config.roles(j.Phase)))
		}
		for _, part := range result.Parts {
			if part.Rows > 1<<62-header.Rows[part.Role] {
				return SealReport{}, invalidEvidence
			}
			header.Rows[part.Role] += part.Rows
			parts[part.Bucket] = append(parts[part.Bucket], part)
		}
	}
	if slices.Contains(sources, "") {
		return SealReport{}, ErrCoverage
	}
	ref := filepath.Join("spark-manifests", header.Owner+"-"+header.OwnerID+".jsonl")
	emit := func(w io.Writer) error {
		enc := json.NewEncoder(w)
		if err := enc.Encode(header); err != nil {
			return err
		}
		for i, bucket := range parts {
			if err := ctx.Err(); err != nil {
				return err
			}
			slices.SortFunc(bucket, func(a, b Part) int { return cmp.Compare(a.Role, b.Role) })
			for _, part := range bucket {
				if err := enc.Encode(bucketPart{sources[i], part}); err != nil {
					return err
				}
			}
		}
		if !c.Config.Expires.After(c.Now()) {
			return invalidConfig
		}
		return nil
	}
	var hash string
	if trusted != nil {
		h := sha256.New()
		if err := emit(h); err != nil {
			return SealReport{}, err
		}
		hash = hex.EncodeToString(h.Sum(nil))
		if err := verifyFile(ctx, c.Store.Dir, ref, hash, -1, -1); err != nil {
			return SealReport{}, err
		}
	} else {
		var err error
		hash, err = immutable(ctx, filepath.Join(c.Store.Dir, ref), emit)
		if err != nil {
			return SealReport{}, err
		}
	}
	return SealReport{ref, hash, header.Fingerprint, header.Phase, len(ids), header.Buckets, header.Rows}, nil
}

// Package compute registers local capability snapshots and evaluates hypothetical
// GPU requests. There is no transport, terminal, queue client or training runner.
package compute

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

type device struct {
	Model  string `json:"model"`
	Count  int    `json:"count"`
	Memory int    `json:"memory_mib"`
	Driver string `json:"driver"`
}

type snapshot struct {
	Name          string    `json:"name"`
	Provider      string    `json:"provider"`
	Observed      time.Time `json:"observed_at"`
	Devices       []device  `json:"devices"`
	Frameworks    []string  `json:"frameworks"`
	ExclusiveOnly bool      `json:"exclusive_only"`
	MaxQueue      int       `json:"max_queue_seconds"`
	MaxRun        int       `json:"max_run_seconds"`
}

type registration struct {
	Digest       string    `json:"digest"`
	RegisteredAt time.Time `json:"registered_at"`
}
type status struct {
	Resource     *snapshot  `json:"resource,omitempty"`
	Digest       string     `json:"digest,omitempty"`
	Registered   bool       `json:"registered"`
	RegisteredAt *time.Time `json:"registered_at,omitempty"`
	Message      string     `json:"message"`
	Training     bool       `json:"training_enabled"`
}

type request struct {
	Digest    string `json:"digest"`
	Device    int    `json:"device"`
	Count     int    `json:"count"`
	Memory    int    `json:"memory_mib"`
	MinDriver string `json:"min_driver"`
	Framework string `json:"framework"`
	Exclusive bool   `json:"exclusive"`
	Queue     int    `json:"queue_seconds"`
	Run       int    `json:"run_seconds"`
	Wait      int    `json:"simulated_wait_seconds"`
}
type result struct {
	State    string   `json:"state"`
	Reasons  []string `json:"reasons"`
	Training bool     `json:"training_enabled"`
}

var (
	display    = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9][\p{Han}a-zA-Z0-9 .()_+-]{0,63}$`)
	version    = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6}){0,3}$`)
	frameworks = []string{"pytorch", "tensorflow", "jax"}
)

func valid(d snapshot) bool {
	if !display.MatchString(d.Name) || !slices.Contains([]string{"nvidia", "amd", "intel"}, d.Provider) || d.Observed.IsZero() || d.Observed.After(time.Now().Add(time.Minute)) ||
		len(d.Devices) == 0 || len(d.Devices) > 32 || d.MaxQueue < 1 || d.MaxQueue > 604800 || d.MaxRun < 1 || d.MaxRun > 604800 || len(d.Frameworks) > len(frameworks) {
		return false
	}
	for i, f := range d.Frameworks {
		if !slices.Contains(frameworks, f) || slices.Contains(d.Frameworks[:i], f) {
			return false
		}
	}
	for _, g := range d.Devices {
		if !display.MatchString(g.Model) || !version.MatchString(g.Driver) || g.Count < 1 || g.Count > 1024 || g.Memory < 1 || g.Memory > 1<<22 {
			return false
		}
	}
	return true
}

// Only a locally managed private file, never a path or host from a request.
// Reading a new snapshot invalidates registrations for the previous digest.
func load(file string) (*snapshot, string) {
	dir, err := os.Lstat(filepath.Dir(file))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
		return nil, ""
	}
	fi, err := os.Lstat(file)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 16<<10 {
		return nil, ""
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !os.SameFile(fi, now) || now.Mode().Perm()&0077 != 0 {
		return nil, ""
	}
	raw, err := io.ReadAll(io.LimitReader(f, (16<<10)+1))
	if err != nil || len(raw) > 16<<10 {
		return nil, ""
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var d snapshot
	if decoder.Decode(&d) != nil || decoder.Decode(new(any)) != io.EOF || !valid(d) {
		return nil, ""
	}
	if d.Frameworks == nil {
		d.Frameworks = []string{}
	}
	sum := sha256.Sum256(raw)
	return &d, hex.EncodeToString(sum[:])
}

func driverParts(raw string) [4]int {
	var parts [4]int
	for i, part := range strings.Split(raw, ".") {
		parts[i], _ = strconv.Atoi(part)
	}
	return parts
}

func simulate(d snapshot, in request) (result, bool) {
	if in.Device < 0 || in.Device >= len(d.Devices) || in.Count < 1 || in.Count > 1024 || in.Memory < 1 || in.Memory > 1<<22 ||
		in.MinDriver != "" && !version.MatchString(in.MinDriver) || in.Framework != "hardware" && !slices.Contains(frameworks, in.Framework) ||
		in.Queue < 1 || in.Queue > 604800 || in.Run < 1 || in.Run > 604800 || in.Wait < 0 || in.Wait > 604800 {
		return result{}, false
	}
	g := d.Devices[in.Device]
	reasons := []string{}
	if in.Count > g.Count {
		reasons = append(reasons, "卡数超过同型号设备总数")
	}
	if in.Memory > g.Memory {
		reasons = append(reasons, "单卡显存不足")
	}
	if in.MinDriver != "" {
		actual, minimum := driverParts(g.Driver), driverParts(in.MinDriver)
		if slices.Compare(actual[:], minimum[:]) < 0 {
			reasons = append(reasons, "驱动低于最低版本")
		}
	}
	if in.Framework != "hardware" && !slices.Contains(d.Frameworks, in.Framework) {
		reasons = append(reasons, "快照未验证所选框架")
	}
	if !in.Exclusive && d.ExclusiveOnly {
		reasons = append(reasons, "该资源只接受独占策略")
	}
	if in.Queue > d.MaxQueue {
		reasons = append(reasons, "排队上限超过资源策略")
	}
	if in.Run > d.MaxRun {
		reasons = append(reasons, "运行上限超过资源策略")
	}
	if len(reasons) > 0 {
		return result{State: "rejected", Reasons: reasons}, true
	}
	if in.Wait >= in.Queue {
		return result{State: "timed_out", Reasons: []string{"模拟等待已达到排队上限"}}, true
	}
	if in.Framework == "hardware" {
		reasons = append(reasons, "仅核对硬件与资源策略，未验证框架")
	}
	return result{State: "matched", Reasons: reasons}, true
}

// Register serves capability metadata only. All operations run within project middleware.
func Register(m *http.ServeMux, s *core.Store) {
	register(m, s, filepath.Join(".rr-private", "studio-gpu.json"))
}

func register(m *http.ServeMux, s *core.Store, file string) {
	const base = "/v3/projects/{project_id}/compute/gpu"
	handler := func(w http.ResponseWriter, r *http.Request) {
		p, ctx := r.PathValue("project_id"), r.Context()
		d, digest := load(file)
		if d == nil {
			if r.Method == "GET" {
				core.JSON(w, 200, status{Message: "尚无有效的本机设备描述，请检查现场快照和文件权限。"})
				return
			}
			core.Error(w, 409, "NO_DEVICE", "设备描述不可用，请重新读取。")
			return
		}
		var saved registration
		err := s.Get(ctx, p, "gpu_registration", "current", &saved)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			core.Error(w, 503, "STORAGE", "无法读取登记。")
			return
		}
		out := status{Resource: d, Digest: digest, Message: "尚未验收 GPU 训练，只能模拟资源匹配。"}
		if saved.Digest == digest {
			out.Registered = true
			out.RegisteredAt = &saved.RegisteredAt
		}
		if r.Method == "GET" {
			core.JSON(w, 200, out)
			return
		}
		if strings.HasSuffix(r.Pattern, "/register") {
			var req struct {
				Digest string `json:"digest"`
			}
			if !core.Read(w, r, &req) {
				return
			}
			if req.Digest != digest {
				core.Error(w, 409, "STALE", "设备描述已变更，请重新读取后核对。")
				return
			}
			if !out.Registered {
				saved = registration{digest, time.Now().UTC()}
				if s.Put(ctx, p, "gpu_registration", "current", saved) != nil {
					core.Error(w, 503, "STORAGE", "无法写入登记。")
					return
				}
			}
			out.Registered = true
			out.RegisteredAt = &saved.RegisteredAt
			core.JSON(w, 200, out)
			return
		}
		var in request
		if !core.Read(w, r, &in) {
			return
		}
		if !out.Registered || in.Digest != digest {
			core.Error(w, 409, "STALE", "请先登记当前设备描述。")
			return
		}
		res, ok := simulate(*d, in)
		if !ok {
			core.Error(w, 422, "INVALID_REQUEST", "请检查设备、卡数、显存、驱动、框架和超时范围。")
			return
		}
		core.JSON(w, 200, res)
	}
	m.HandleFunc("GET "+base, handler)
	m.HandleFunc("POST "+base+"/register", handler)
	m.HandleFunc("POST "+base+"/simulate", handler)
}

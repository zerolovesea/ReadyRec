package compute

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readyrec/internal/studio/core"
)

func example() snapshot {
	return snapshot{Name: "模拟节点", Provider: "nvidia", Observed: time.Now().UTC(),
		Devices: []device{{"Sample GPU", 2, 24576, "550.10.1"}}, ExclusiveOnly: true,
		MaxQueue: 120, MaxRun: 1800}
}

func job() request {
	return request{Count: 2, Memory: 24576, MinDriver: "550.9", Framework: "hardware", Exclusive: true, Queue: 120, Run: 1800}
}

func TestCapacityAndTimeout(t *testing.T) {
	d := example()
	in := job()
	got, ok := simulate(d, in)
	if !ok || got.Training || got.State != "matched" || len(got.Reasons) == 0 {
		t.Fatal(got)
	}
	in.Wait = 120
	if got, ok = simulate(d, in); !ok || got.State != "timed_out" {
		t.Fatal(got)
	}
	in.Framework = "pytorch"
	in.Count++
	in.Memory++
	in.Exclusive = false
	in.Queue++
	in.Run++
	in.MinDriver = "550.10.2"
	if got, ok = simulate(d, in); !ok || got.State != "rejected" || len(got.Reasons) != 7 {
		t.Fatal(got)
	}
	in.MinDriver = "1.2.3.4.5"
	if _, ok = simulate(d, in); ok {
		t.Fatal("invalid version")
	}
	d.Frameworks = []string{"pytorch"}
	in = job()
	in.Framework = "pytorch"
	if got, ok = simulate(d, in); !ok || got.State != "matched" || got.Training || len(got.Reasons) != 0 {
		t.Fatal(got)
	}
	in.Device = -1
	if _, ok = simulate(d, in); ok {
		t.Fatal("invalid index")
	}
}

func private(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "gpu.json")
}
func write(t *testing.T, file string, d snapshot) {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestPrivateFile(t *testing.T) {
	file := private(t)
	write(t, file, example())
	if s, sum := load(file); s == nil || len(sum) != 64 {
		t.Fatal("missing valid descriptor")
	}
	link := file + ".link"
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if s, _ := load(link); s != nil {
		t.Fatal("symlink")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if s, _ := load(file); s != nil {
		t.Fatal("broad permissions")
	}
}
func TestRegistrationIsProjectScopedAndNoSubmit(t *testing.T) {
	file := private(t)
	store, err := core.Open(filepath.Join(t.TempDir(), "work"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mux := http.NewServeMux()
	register(mux, store, file)
	call := func(p, op string, body any, want int) string {
		t.Helper()
		b, _ := json.Marshal(body)
		method := "POST"
		if body == nil {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/v3/projects/"+p+"/compute/gpu"+op, bytes.NewReader(b))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		out := w.Body.String()
		if w.Code != want || strings.Contains(out, "secret") || strings.Contains(out, `"training_enabled":true`) {
			t.Fatalf("%s %s: status %d, %s", p, op, w.Code, out)
		}
		return out
	}
	call("a", "", nil, 200)
	d := example()
	write(t, file, d)
	var snap status
	if err := json.Unmarshal([]byte(call("a", "", nil, 200)), &snap); err != nil || snap.Registered || snap.Resource == nil {
		t.Fatal(snap)
	}
	in := job()
	in.Digest = snap.Digest
	call("a", "/simulate", in, 409)
	call("a", "/register", map[string]string{"digest": in.Digest, "command": "secret"}, 422)
	call("a", "/register", map[string]string{"digest": in.Digest}, 200)
	call("b", "/simulate", in, 409)
	if !strings.Contains(call("a", "/simulate", in, 200), `"state":"matched"`) {
		t.Fatal("match")
	}
	call("a", "/submit", in, 404)
	d.Devices[0].Count = 1
	write(t, file, d)
	call("a", "/simulate", in, 409)
	call("a", "/register", map[string]string{"digest": in.Digest}, 409)
	raw, _ := os.ReadFile(file)
	if err := os.WriteFile(file, append([]byte(`{"host":"secret",`), raw[1:]...), 0600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(call("a", "", nil, 200), "resource") {
		t.Fatal("unknown descriptor key")
	}
}

func TestSiteSnapshot(t *testing.T) {
	file := filepath.Join("..", "..", "..", ".rr-private", "studio-gpu.json")
	if _, err := os.Stat(file); os.IsNotExist(err) {
		t.Skip("site snapshot not installed")
	}
	d, digest := load(file)
	if d == nil || digest == "" {
		t.Fatal("invalid site descriptor")
	}
	in := job()
	in.MinDriver = ""
	in.Count = 1
	in.Memory = 1
	in.Queue = 1
	in.Run = 1
	got, ok := simulate(*d, in)
	if !ok || got.State != "matched" || got.Training {
		t.Fatal(got)
	}
}

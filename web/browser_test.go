//go:build browser

package web_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"readyrec/internal/app"
	"readyrec/internal/dataset/history"
	"readyrec/internal/httpapi"
	"readyrec/internal/store"
	"readyrec/internal/testutil/coursefixture"
)

// TestConsole 只启动临时回环服务。两个协议各自拥有独立的控制库和数据目录。
func TestConsole(t *testing.T) {
	token, serviceToken, ingestToken := rand.Text(), rand.Text(), rand.Text()
	serve := func(config app.Config) string {
		t.Helper()
		db, err := store.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		service, err := app.New(t.Context(), db, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(service.Close)
		h, err := httpapi.New(service, httpapi.Tokens{Admin: token, Service: serviceToken, Ingest: ingestToken})
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(h)
		t.Cleanup(server.Close)
		return server.URL
	}
	const path = "../docs/reference/examples/course_home"
	raw, err := os.ReadFile(filepath.Join(path, "task.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p history.Prepare
	if err = json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p.Source.Driver = "local"
	p.Execution.Features = "go"
	cfg := coursefixture.Register(t, path, &p)
	var task map[string]any
	if err = json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	task["source"] = p.Source
	task["execution"] = p.Execution
	template, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "course-test.json")
	if err = os.WriteFile(input, template, 0600); err != nil {
		t.Fatal(err)
	}
	small := serve(app.Config{Protocol: 1, SubjectExport: true, FeedbackScenes: []string{"default"}})
	batch := serve(app.Config{Protocol: 2, Now: func() time.Time { return p.Source.At.Add(time.Hour) }, BatchConfig: cfg, SubjectExport: true})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "browser.mjs", small, batch, input)
	cmd.Env = append(os.Environ(), "RR_BROWSER_TOKEN="+token, "RR_BROWSER_SERVICE="+serviceToken, "RR_BROWSER_INGEST="+ingestToken)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v\n%s", err, output)
	}
}

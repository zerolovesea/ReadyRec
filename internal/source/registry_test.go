package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRegistry(t *testing.T) {
	dir := t.TempDir()
	dbFile, apiFile := filepath.Join(dir, "db.json"), filepath.Join(dir, "api.json")
	if err := os.WriteFile(dbFile, []byte(`{"dsn":"unused"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(apiFile, []byte(`{"origin":"https://example.invalid","bearer":"unused"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_SOURCE_OPS_READONLY_FILE", dbFile)
	t.Setenv("RR_SOURCE_AUDIO_READONLY_FILE", apiFile)
	registry, err := OpenRegistry(t.Context(), "../../docs/reference/examples/api/sources.yaml", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if len(registry.List()) != 2 || strings.Contains(fmt.Sprint(registry.List()), "unused") {
		t.Fatal("invalid source projection")
	}
	in := Input{Name: "topics", SourceID: "ops_ro", Relation: "topic_map", Columns: []string{"名称", "代码"}}
	if !registry.Allowed(in.SourceID, in.Relation, in.Columns) {
		t.Fatal("approved columns missing")
	}
	if q := projection(registry.sources[in.SourceID], in); q != `SELECT "名称", "代码" FROM "reporting"."topic_map" LIMIT 10001` {
		t.Fatal(q)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = registry.Read(ctx, []Input{in}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	in.Columns = []string{"未授权列"}
	if _, err = registry.Read(t.Context(), []Input{in}); err == nil {
		t.Fatal("unapproved projection accepted")
	}
	if err := os.WriteFile(apiFile, []byte(`{"origin":"http://example.invalid"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = OpenRegistry(t.Context(), "../../docs/reference/examples/api/sources.yaml", time.Now); err == nil {
		t.Fatal("plaintext HTTP accepted")
	}
}

func TestHTTPSnapshot(t *testing.T) {
	const pageOne = `{"snapshot":"v 1","observed_at":"2026-12-15T00:00:00Z","total":2,"columns":["id","tag"],"rows":[["001",null]],"next_cursor":"a?b=1"}`
	const pageTwo = `{"snapshot":"v 1","observed_at":"2026-12-15T00:00:00Z","total":2,"columns":["id","tag"],"rows":[["1",""]],"next_cursor":null}`
	for _, tc := range []struct {
		name, tail string
		ok         bool
	}{
		{"exact", pageTwo, true},
		{"cursor-loop", pageOne, false},
		{"snapshot-changed", strings.Replace(pageTwo, "v 1", "v 2", 1), false},
		{"header-drift", strings.Replace(pageTwo, "tag", "topic", 1), false},
		{"truncated", pageTwo[:len(pageTwo)-1], false},
		{"redirect", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/data" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("unexpected endpoint")
					w.WriteHeader(400)
					return
				}
				if r.URL.RawQuery == "" {
					fmt.Fprint(w, pageOne)
					return
				}
				if r.URL.Query().Get("snapshot") != "v 1" || r.URL.Query().Get("cursor") != "a?b=1" {
					t.Error("cursor or snapshot not escaped")
				}
				if tc.tail == "" {
					http.Redirect(w, r, "/other", 302)
					return
				}
				fmt.Fprint(w, tc.tail)
			}))
			defer server.Close()
			client := fixedClient()
			client.Transport = server.Client().Transport
			src := &definition{Driver: "http_json", Relations: map[string]relation{"tracks": {Path: "/data", PageSize: 1, MaxPages: 2, MaxBytes: 1024, Columns: []string{"id", "tag"}}}, credentials: connection{Origin: server.URL, Bearer: "test"}, slot: make(chan struct{}, 1)}
			registry := Registry{sources: map[string]*definition{"test": src}, client: client, now: func() time.Time { return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) }}
			result, err := registry.Read(t.Context(), []Input{{Name: "catalog", SourceID: "test", Relation: "tracks", Columns: []string{"tag", "id"}}})
			if !tc.ok {
				if err == nil || result != nil {
					t.Fatal("invalid snapshot accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			table := result["catalog"]
			if !table.Rows[0].Values[0].Null || table.Rows[1].Values[0].Null || table.Rows[0].Values[1].Value != "001" {
				t.Fatal(table)
			}
		})
	}
}

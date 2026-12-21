package source

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"readyrec/internal/dataset"
)

func httpFixture(t *testing.T, driver string, handler http.HandlerFunc) PersonalSQL {
	t.Helper()
	s := httptest.NewTLSServer(handler)
	t.Cleanup(s.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	c := PersonalSQL{Driver: driver, Host: "127.0.0.1", Port: uint16(s.Listener.Addr().(*net.TCPAddr).Port),
		Database: "demo", Relation: "ratings", TLS: true, CA: string(ca)}
	if driver == "flink" {
		c.Schema = "analytics"
	} else {
		c.Username, c.Password = "reader", "demo-password"
	}
	return c
}

func TestClickHouseReadOnly(t *testing.T) {
	c := httpFixture(t, "clickhouse", func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "reader" || password != "demo-password" || r.Method != "GET" || r.URL.Path != "/" {
			t.Error("unexpected HTTP request")
		}
		switch r.URL.Query().Get("query") {
		case "SELECT * FROM \"demo\".\"ratings\" LIMIT 0 FORMAT JSONCompact":
			io.WriteString(w, `{"meta":[{"name":"id"},{"name":"score"},{"name":"private"}],"rows":0,"data":[]}`)
		case "SELECT \"score\", \"id\" FROM \"demo\".\"ratings\" LIMIT 10001 FORMAT JSONCompact":
			io.WriteString(w, `{"meta":[{"name":"score"},{"name":"id"}],"rows":2,"data":[[null,"0009"],[0.125,18446744073709551615]]}`)
		default:
			t.Error("unexpected statement")
			http.Error(w, "bad request", 400)
		}
	})
	probe, err := c.Query(t.Context(), nil)
	if err != nil || !slices.Equal(probe.Columns, []string{"id", "score", "private"}) || len(probe.Rows) != 0 {
		t.Fatal(probe, err)
	}
	table, err := c.Query(t.Context(), []string{"score", "id"})
	if err != nil || len(table.Rows) != 2 || !table.Rows[0].Values[0].Null || table.Rows[0].Values[1].Value != "0009" ||
		table.Rows[1].Values[0].Value != "0.125" || table.Rows[1].Values[1].Value != "18446744073709551615" {
		t.Fatal(table, err)
	}
}

func TestAnalyticsHTTPFailures(t *testing.T) {
	for _, tc := range []struct{ response, code string }{
		{`{"meta":[{"name":"other"}],"rows":1,"data":[[2]]}`, "SCHEMA_CHANGED"},
		{`{"meta":[{"name":"id"}],"rows":2,"data":[[2]]}`, "SOURCE_UNAVAILABLE"},
		{`{"meta":[{"name":"id"}],"rows":1,"data":[[[2]]]}`, "INVALID_COLUMN"},
		{`{"meta":[{"name":"id"}],"rows":1,"data":[[2]]} exception`, "SOURCE_UNAVAILABLE"},
		{`{"meta":[{"name":"id"}],"rows":10001,"data":[` + strings.Repeat("[2],", 10000) + "[2]]}", "BUDGET_EXCEEDED"},
	} {
		c := httpFixture(t, "clickhouse", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.response) })
		if _, err := c.Query(t.Context(), []string{"id"}); err == nil || !strings.Contains(err.Error(), tc.code) {
			t.Fatal(err)
		}
	}
	for _, driver := range []string{"clickhouse", "flink"} {
		c := httpFixture(t, driver, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/other" {
				t.Error("followed a redirect")
			}
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		})
		if _, err := c.Query(t.Context(), nil); err == nil {
			t.Error("accepted redirect")
		}
		c = httpFixture(t, driver, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		})
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_, err := c.Query(ctx, nil)
		cancel()
		if err == nil || strings.Contains(err.Error(), "demo-password") {
			t.Error("request cancellation", err)
		}
	}
	remaining := int64(4)
	var decoded int
	if err := readJSON(strings.NewReader("123"), &remaining, &decoded); err != nil || remaining != 1 {
		t.Fatal(err)
	}
	if err := readJSON(strings.NewReader("99"), &remaining, &decoded); err == nil || !strings.Contains(err.Error(), "BUDGET_EXCEEDED") {
		t.Fatal(err)
	}
}

func TestFlinkGateway(t *testing.T) {
	const session = "9b6e725a-a36b-470d-a7c0-f0ee04c84870"
	const operation = "693988db-3f53-4b30-8842-7a4ace40d5fa"
	const path = "/v2/sessions/" + session
	const prefix = path + "/operations/" + operation + "/result/"
	for _, mode := range []string{"probe", "read", "foreign", "update"} {
		t.Run(mode, func(t *testing.T) {
			var polls, closed atomic.Int32
			columns := []string{"id", "score"}
			sql := "SELECT \x60id\x60, \x60score\x60 FROM \x60analytics\x60.\x60demo\x60.\x60ratings\x60 LIMIT 10001"
			if mode == "probe" {
				columns = nil
				sql = "DESCRIBE \x60analytics\x60.\x60demo\x60.\x60ratings\x60"
			}
			c := httpFixture(t, "flink", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("unexpected credentials")
				}
				switch r.Method + " " + r.RequestURI {
				case "POST /v2/sessions":
					var req struct{ Properties map[string]string }
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Properties["execution.runtime-mode"] != "batch" {
						t.Error("expected batch mode")
					}
					fmt.Fprintf(w, `{"sessionHandle":"%s"}`, session)
				case "POST " + path + "/statements":
					var req struct{ Statement string }
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Statement != sql {
						t.Error("unexpected statement", req.Statement)
					}
					fmt.Fprintf(w, `{"operationHandle":"%s"}`, operation)
				case "GET " + prefix + "0?rowFormat=JSON", "GET " + prefix + "1?rowFormat=JSON":
					n := polls.Add(1)
					if mode == "read" && n == 1 {
						fmt.Fprintf(w, `{"resultType":"NOT_READY","nextResultUri":"%s"}`, r.RequestURI)
						return
					}
					next, kind, fields := "1", "INSERT", `["0009",true]`
					if mode == "probe" {
						fields = `["id","STRING"]`
					}
					if r.URL.Path == prefix+"1" {
						next, fields = "2", `["0010",null]`
						if mode == "probe" {
							fields = `["score","BOOLEAN"]`
						}
					}
					target := prefix + next + "?rowFormat=JSON"
					if mode == "foreign" {
						target = "https://example.invalid/other"
					}
					if mode == "update" {
						kind = "UPDATE_BEFORE"
					}
					fmt.Fprintf(w, `{"resultType":"PAYLOAD","nextResultUri":%q,"results":{"columns":[{"name":"id"},{"name":"score"}],"data":[{"kind":%q,"fields":%s}]}}`, target, kind, fields)
				case "GET " + prefix + "2?rowFormat=JSON":
					if mode == "probe" {
						io.WriteString(w, `{"resultType":"EOS"}`)
					} else {
						io.WriteString(w, `{"resultType":"EOS","results":{"data":[]}}`)
					}
				case "DELETE " + path:
					closed.Add(1)
				default:
					t.Error("unexpected request", r.Method, r.RequestURI)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			table, err := c.Query(t.Context(), columns)
			if closed.Load() != 1 {
				t.Error("session not closed")
			}
			if mode == "foreign" || mode == "update" {
				if err == nil || table != nil || polls.Load() != 1 {
					t.Fatal("accepted invalid page", err)
				}
				return
			}
			if err != nil || !slices.Equal(table.Columns, []string{"id", "score"}) {
				t.Fatal(err)
			}
			if mode == "probe" {
				if len(table.Rows) > 0 {
					t.Error("metadata only")
				}
			} else if len(table.Rows) != 2 || table.Rows[0].Values[0].Value != "0009" || table.Rows[0].Values[1].Value != "1" || !table.Rows[1].Values[1].Null {
				t.Fatal(table)
			}
		})
	}
}

func TestAnalyticsParameters(t *testing.T) {
	for _, c := range []PersonalSQL{
		{Driver: "duckdb", Database: "demo", Schema: "main", Relation: "ratings"},
		{Driver: "flink", Host: "localhost", Port: 8083, Database: "demo", Schema: "default_catalog", Relation: "ratings"},
		{Driver: "clickhouse", Host: "localhost", Port: 8123, Database: "demo", Username: "default", Relation: "ratings"},
	} {
		if _, err := c.validate(); err != nil {
			t.Fatal(err)
		}
		for _, mutate := range []func(*PersonalSQL){
			func(v *PersonalSQL) { v.Database = "../demo" },
			func(v *PersonalSQL) { v.Host = "db.example.com" },
			func(v *PersonalSQL) { v.Schema = "bad;SELECT 1" },
			func(v *PersonalSQL) { v.Provider = "google" },
			func(v *PersonalSQL) { v.SSH = "alias" },
			func(v *PersonalSQL) { v.Username = "reader" },
		} {
			bad := c
			mutate(&bad)
			if _, err := bad.validate(); err == nil {
				t.Fatal("accepted invalid", c.Driver)
			}
		}
		if _, err := c.Query(t.Context(), []string{"id;SELECT 1"}); err == nil || !strings.Contains(err.Error(), "INVALID_COLUMNS") {
			t.Fatal(err)
		}
	}
}

func TestDuckDBDirectory(t *testing.T) {
	c := PersonalSQL{Driver: "duckdb", Database: "demo", Schema: "main", Relation: "ratings"}
	dir := t.TempDir()
	t.Setenv("RR_STUDIO_DUCKDB_DIR", "")
	if _, err := c.Query(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "DUCKDB_DIRECTORY") {
		t.Fatal(err)
	}
	t.Setenv("RR_STUDIO_DUCKDB_DIR", dir)
	link := filepath.Join(dir, "demo.duckdb")
	if err := os.Symlink(filepath.Join(dir, "other"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "DUCKDB_FILE") {
		t.Fatal(err)
	}
}

func TestDuckDBCLI(t *testing.T) {
	bin, err := exec.LookPath("duckdb")
	if err != nil {
		t.Skip("optional DuckDB CLI not installed")
	}
	dir := t.TempDir()
	t.Setenv("RR_STUDIO_DUCKDB_DIR", dir)
	c := PersonalSQL{Driver: "duckdb", Database: "demo", Schema: "main", Relation: "ratings"}
	sql := "CREATE TABLE ratings AS SELECT '0009' AS id, NULL::DOUBLE AS score, 9 AS private"
	cmd := exec.CommandContext(t.Context(), bin, filepath.Join(dir, "demo.duckdb"), "-init", os.DevNull, "-batch", "-c", sql)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v %s", err, output)
	}
	probe, err := c.Query(t.Context(), nil)
	if err != nil || !slices.Equal(probe.Columns, []string{"id", "score", "private"}) {
		t.Fatal(probe, err)
	}
	table, err := c.Query(t.Context(), []string{"score", "id"})
	if err != nil || len(table.Rows) != 1 || !slices.Equal(table.Rows[0].Values, []dataset.Cell{{Null: true}, {Value: "0009"}}) {
		t.Fatal(table, err)
	}
}

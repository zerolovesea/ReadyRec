package data

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type cloudTransport func(*http.Request) (*http.Response, error)

func (f cloudTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func sampleCloud(payload string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}
}

func TestSignedObject(t *testing.T) {
	calls := 0
	c := cloudReader{&http.Client{Transport: cloudTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "" || r.Method != "GET" {
			t.Fatal("unexpected request")
		}
		return sampleCloud("id,amount\n1,4\n"), nil
	})}}
	for _, host := range []string{"bucket.oss-cn-shanghai.aliyuncs.com", "bucket-123.cos.ap-shanghai.myqcloud.com", "storage.googleapis.com", "demo.s3.us-east-1.amazonaws.com"} {
		m, e := c.object(t.Context(), "https://"+host+"/bucket/data.csv?signature=private")
		if e != nil || m.Rows[0][1] != "4" {
			t.Fatal(m, e)
		}
	}
	for _, bad := range []string{"https://127.0.0.1/file.csv", "https://cos.ap-beijing.myqcloud.com.proxy.local/file.csv", "https://s3.amazonaws.com@localhost/file.csv", "http://storage.googleapis.com/file.csv", "https://storage.googleapis.com:8080/data.csv"} {
		if _, e := c.object(t.Context(), bad); e == nil {
			t.Fatal(bad)
		}
	}
	if calls != 4 {
		t.Fatal("unexpected host reached")
	}
}
func TestBigQueryPages(t *testing.T) {
	calls := 0
	c := cloudReader{&http.Client{Transport: cloudTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "bigquery.googleapis.com" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Fatal("credential domain")
		}
		if !strings.HasSuffix(r.URL.Path, "/data") {
			return sampleCloud(`{"type":"TABLE","etag":"v1","schema":{"fields":[{"name":"id","type":"STRING"},{"name":"meta","type":"RECORD"}]}}`), nil
		}
		if r.URL.Query().Get("selectedFields") != "id" {
			t.Fatal("unexpected projection")
		}
		if r.URL.Query().Get("pageToken") == "" {
			return sampleCloud(`{"totalRows":"2","pageToken":"next","rows":[{"f":[{"v":"01"}]}]}`), nil
		}
		return sampleCloud(`{"totalRows":"2","rows":[{"f":[{"v":"02"}]}]}`), nil
	})}}
	m, e := c.warehouse(t.Context(), "example.demo.events", "test-secret", []string{"id"})
	if e != nil || calls != 4 || len(m.Rows) != 2 || m.Rows[1][0] != "02" {
		t.Fatal(m, e)
	}
	if _, e = c.warehouse(t.Context(), "example.demo.events", "test-secret", nil); e == nil {
		t.Fatal("nested schema")
	}
}

func TestCloudPlanSourceBadgeAndSecrets(t *testing.T) {
	db, mux := testService(t, "")
	parent := ""
	c := cloudReader{&http.Client{Transport: cloudTransport(func(r *http.Request) (*http.Response, error) {
		return sampleCloud("id,value\n0007,23\n"), nil
	})}}
	for origin, host := range map[string]string{"cos": "events.cos.ap-shanghai.myqcloud.com", "oss": "events.oss-cn-shanghai.aliyuncs.com", "gcs": "storage.googleapis.com", "s3": "demo.s3.us-east-1.amazonaws.com"} {
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		form.WriteField("kind", "object")
		form.WriteField("table", "events")
		form.WriteField("parent_id", parent)
		form.WriteField("independent", "true")
		form.WriteField("credential", "https://"+host+"/bucket/secretname.csv?signature=secretlink")
		form.Close()
		r := httptest.NewRequest("POST", "/", &buf)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.SetPathValue("project_id", "p")
		w := httptest.NewRecorder()
		cloudPlan(w, r, &service{store: db}, c)
		var result plan
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Origin != origin || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), host) {
			t.Fatalf("invalid or sensitive %s import plan (status %d)", origin, w.Code)
		}
		if result.Snapshot.ParentID != parent || result.Delta.Removed != 0 || result.Delta.Inserted != 1 {
			t.Fatal("independent cloud import treated as a replacement")
		}
		var snap Snapshot
		post(t, mux, "snapshots", map[string]string{"plan_id": result.ID, "digest": result.Digest}, 201, &snap)
		parent = snap.ID
		if len(snap.Tables) != 1 || snap.Tables[0].Origin != origin || snap.Tables[0].Source != "object" {
			t.Fatal("missing origin")
		}
	}
}

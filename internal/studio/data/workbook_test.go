package data

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/xuri/excelize/v2"
)

func inputWorkbook(t *testing.T, customize func(*excelize.File)) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	for _, sheet := range []string{"Sheet1", "二期", "隐藏"} {
		if sheet != "Sheet1" {
			if _, err := f.NewSheet(sheet); err != nil {
				t.Fatal(err)
			}
		}
		for cell, value := range map[string]string{"A1": "user_id", "B1": "value", "A2": "001", "B2": "from " + sheet} {
			if err := f.SetCellStr(sheet, cell, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.SetSheetVisible("隐藏", false, true); err != nil {
		t.Fatal(err)
	}
	if customize != nil {
		customize(f)
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func workbookUpload(t *testing.T, h http.Handler, b []byte, sheet, parent, mode string, want int, dst any) {
	t.Helper()
	fileUpload(t, h, b, "users.xlsx", sheet, parent, mode, want, dst)
}

func fileUpload(t *testing.T, h http.Handler, b []byte, name, sheet, parent, mode string, want int, dst any) {
	t.Helper()
	uploadForm(t, h, b, name, map[string]string{"sha256": digest(b), "sheet": sheet, "table": "users", "mode": mode, "key": "user_id", "parent_id": parent}, want, dst)
}

func uploadForm(t *testing.T, h http.Handler, b []byte, name string, fields map[string]string, want int, dst any) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	f, _ := form.CreateFormFile("file", name)
	f.Write(b)
	for k, v := range fields {
		form.WriteField(k, v)
	}
	form.Close()
	req := httptest.NewRequest("POST", "/v3/projects/p/uploads", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%d: %s", w.Code, w.Body.String())
	}
	if dst != nil {
		if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIndependentImportHistoryAndConfirmation(t *testing.T) {
	st, h := testService(t, "")
	ctx := t.Context()
	parent := ""
	content := []byte("user_id,amount\n001,4\n")
	confirm := func(p plan, want int) {
		t.Helper()
		post(t, h, "snapshots", map[string]string{"plan_id": p.ID, "digest": p.Digest}, want, nil)
	}
	fields := map[string]string{"mode": "replace"}
	for i := range 12 {
		fields["table"], fields["parent_id"] = "table_"+strconv.Itoa(i), parent
		var candidate plan
		uploadForm(t, h, content, "data.csv", fields, 201, &candidate)
		if len(candidate.Snapshot.Tables) != i+1 {
			t.Fatal("default behavior stopped appending to the existing snapshot")
		}
		confirm(candidate, 201)
		parent = candidate.Snapshot.ID
	}
	if err := st.Create(ctx, "p", "feature_version", "v", FeatureVersion{ID: "v", SnapshotID: parent, Name: "原特征"}); err != nil {
		t.Fatal(err)
	}
	fields["table"], fields["parent_id"] = "new", parent
	for _, value := range []string{"false", "invalid"} {
		fields["independent"] = value
		uploadForm(t, h, content, "data.csv", fields, 422, nil)
	}
	fields["independent"] = "true"
	var candidate, stale plan
	uploadForm(t, h, content, "data.csv", fields, 201, &candidate)
	if s := candidate.Snapshot; s.Base != "new" || s.ParentID != parent || len(s.Tables) != 1 || len(s.Joins) != 0 || len(candidate.Affected) != 0 {
		t.Fatal("history should not constrain or be affected by an independent source")
	}
	fields["table"] = "stale"
	uploadForm(t, h, content, "data.csv", fields, 201, &stale)
	confirm(candidate, 201)
	confirm(stale, 409)
	var history []Snapshot
	if err := st.List(ctx, "p", "snapshot", &history); err != nil || len(history) != 13 || history[0].ID != candidate.Snapshot.ID || len(history[1].Tables) != 12 {
		t.Fatal("historical data was changed or a stale plan was published", err)
	}
	fields["mode"], fields["key"] = "merge", "user_id"
	uploadForm(t, h, []byte("user_id,amount\n001,1\n001,2\n"), "data.csv", fields, 422, nil)
}

func TestWorkbookChoiceAndUpdate(t *testing.T) {
	db, h := testService(t, "")
	b := inputWorkbook(t, nil)
	var listing workbookChoice
	workbookUpload(t, h, b, "", "", "replace", 200, &listing)
	if listing.SHA != digest(b) || !slices.Equal(listing.Sheets, []string{"Sheet1", "二期"}) {
		t.Fatal(listing)
	}
	var plans []plan
	if err := db.List(t.Context(), "p", "update_plan", &plans); err != nil || len(plans) != 0 {
		t.Fatal(err, plans)
	}
	workbookUpload(t, h, b, "隐藏", "", "replace", 422, nil)
	workbookUpload(t, h, b, "unknown", "", "replace", 422, nil)
	var first, next plan
	workbookUpload(t, h, b, "二期", "", "replace", 201, &first)
	if first.Sheet != "二期" || first.Snapshot.Tables[0].Sheet != "二期" || first.Original != digest(b) {
		t.Fatal(first)
	}
	post(t, h, "snapshots", map[string]string{"plan_id": first.ID, "digest": first.Digest}, 201, nil)
	workbookUpload(t, h, b, "Sheet1", first.Snapshot.ID, "merge", 201, &next)
	if next.Delta.Changed != 1 || next.Delta.Inserted != 0 {
		t.Fatal(next)
	}
	post(t, h, "snapshots", map[string]string{"plan_id": next.ID, "digest": next.Digest}, 201, nil)
	for id, sheet := range map[string]string{first.Snapshot.ID: "二期", next.Snapshot.ID: "Sheet1"} {
		_, rows, err := Relation(t.Context(), db, "p", id, "users")
		if err != nil || len(rows) != 1 || !slices.Equal(rows[0], []string{"001", "from " + sheet}) {
			t.Fatal(rows, err)
		}
	}
}
func TestWorkbookSecurity(t *testing.T) {
	_, h := testService(t, "")
	bad := inputWorkbook(t, func(f *excelize.File) { f.SetCellFormula("隐藏", "C2", "=1+1") })
	workbookUpload(t, h, bad, "二期", "", "replace", 422, nil)
	numeric := inputWorkbook(t, func(f *excelize.File) { f.SetCellInt("二期", "A2", 100) })
	workbookUpload(t, h, numeric, "二期", "", "replace", 422, nil)
	workbookUpload(t, h, numeric, "Sheet1", "", "replace", 201, nil)
}
func TestInspectProjection(t *testing.T) {
	b := inputWorkbook(t, nil)
	idx, e := inspectWorkbook(t.Context(), b)
	if e != nil {
		t.Fatal(e)
	}
	b, e = idx.project("Sheet1")
	if e != nil {
		t.Fatal(e)
	}
	z, e := excelize.OpenReader(bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	defer z.Close()
	if len(z.GetSheetList()) != 1 {
		t.Fatal("non-selected sheet in projection")
	}
	rows, e := z.GetRows("Sheet1")
	if e != nil || len(rows) != 2 || !slices.Equal(rows[1], []string{"001", "from Sheet1"}) {
		t.Fatal(rows, e)
	}
}

// Exercise the actual XLSX bytes crossing a part boundary. Reselecting the
// file after the sheet listing must reuse the already verified upload.
func TestResumeWorkbookAndChooseSheet(t *testing.T) {
	db, h := testService(t, "")
	b := inputWorkbook(t, func(f *excelize.File) {
		random := rand.New(rand.NewSource(52))
		raw := make([]byte, 1300)
		for i := 3; i < 903; i++ {
			random.Read(raw)
			suffix := strconv.Itoa(i)
			if e := f.SetCellStr("二期", "A"+suffix, "00"+suffix); e != nil {
				t.Fatal(e)
			}
			if e := f.SetCellStr("二期", "B"+suffix, base64.StdEncoding.EncodeToString(raw)); e != nil {
				t.Fatal(e)
			}
		}
	})
	if len(b) <= partSize || len(b) > partSize*2 {
		t.Fatal("expected two parts", len(b))
	}
	decl := declaration{Table: "users", Mode: "replace", Extension: ".xlsx", SHA: digest(b), Length: len(b), Parts: []string{digest(b[:partSize]), digest(b[partSize:])}}
	declare := func(expected ...int) {
		raw, _ := json.Marshal(decl)
		req := httptest.NewRequest("POST", "/v3/projects/p/uploads", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var state struct {
			ID      string `json:"upload_id"`
			Missing []int  `json:"missing"`
		}
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.ID != decl.id() || !slices.Equal(state.Missing, expected) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	end := "uploads/" + decl.id() + "/complete"
	declare(0, 1)
	for n, part := range [][]byte{b[:partSize], b[partSize:]} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		f, _ := form.CreateFormFile("part", "part")
		f.Write(part)
		form.Close()
		r := httptest.NewRequest("PUT", "/v3/projects/p/uploads/"+decl.id()+"/parts/"+strconv.Itoa(n), &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if n == 0 {
			post(t, h, end, map[string]string{}, 422, nil)
			declare(1)
		}
	}
	var choices workbookChoice
	post(t, h, end, map[string]string{}, 200, &choices)
	if !slices.Equal(choices.Sheets, []string{"Sheet1", "二期"}) || choices.SHA != decl.SHA {
		t.Fatal(choices)
	}
	declare()
	var confirmed plan
	post(t, h, end, map[string]string{"sheet": "二期"}, 201, &confirmed)
	for i := range decl.Parts {
		if _, err := os.Stat(decl.path(db.Dir("p"), i)); !os.IsNotExist(err) {
			t.Fatal("workbook part retained", err)
		}
	}
	if confirmed.Delta.Inserted != 901 || confirmed.Sheet != "二期" || confirmed.Original != decl.SHA {
		t.Fatal(confirmed)
	}
	post(t, h, "snapshots", map[string]string{"plan_id": confirmed.ID, "digest": confirmed.Digest}, 201, nil)
	_, rows, err := Relation(t.Context(), db, "p", confirmed.Snapshot.ID, "users")
	if err != nil || len(rows) != 901 || rows[0][0] != "001" || rows[900][0] != "00902" {
		t.Fatal(err, len(rows))
	}
}

func TestFileUpdateLifecycle(t *testing.T) {
	db, h := testService(t, "")
	var base, appended, merged, retry plan
	confirm := func(v plan, want int) Snapshot {
		var s Snapshot
		post(t, h, "snapshots", map[string]string{"plan_id": v.ID, "digest": v.Digest}, want, &s)
		return s
	}
	fileUpload(t, h, []byte("user_id,value\n001,one\n002,two"), "users.csv", "", "", "replace", 201, &base)
	a := confirm(base, 201)
	fileUpload(t, h, []byte("user_id\tvalue\n001\tone\n003\tthree"), "users.txt", "", a.ID, "append", 201, &appended)
	if appended.Delta.Inserted != 1 || appended.Delta.Kept != 2 {
		t.Fatal(appended)
	}
	b := confirm(appended, 201)
	fileUpload(t, h, []byte("user_id,value\n003,changed"), "users.csv", "", b.ID, "append", 422, nil)
	fileUpload(t, h, []byte("user_id,extra\n003,changed"), "users.csv", "", b.ID, "merge", 422, nil)
	x := inputWorkbook(t, nil)
	workbookUpload(t, h, x, "二期", b.ID, "merge", 201, &merged)
	c := confirm(merged, 201)
	workbookUpload(t, h, x, "二期", c.ID, "merge", 201, &retry)
	if d := confirm(retry, 200); d.ID != c.ID {
		t.Fatal("duplicate snapshot")
	}
	var history []Snapshot
	if e := db.List(t.Context(), "p", "snapshot", &history); e != nil || len(history) != 3 {
		t.Fatal(e, len(history))
	}
	_, old, err := Relation(t.Context(), db, "p", a.ID, "users")
	if err != nil || len(old) != 2 || old[0][1] != "one" {
		t.Fatal(err, old)
	}
	_, now, err := Relation(t.Context(), db, "p", c.ID, "users")
	if err != nil || len(now) != 3 || now[0][0] != "001" || now[0][1] != "from 二期" || now[2][1] != "three" {
		t.Fatal(err, now)
	}
}

func TestSingleSheetDirectPlanAndWorkbookGuards(t *testing.T) {
	_, h := testService(t, "")
	f := excelize.NewFile()
	defer f.Close()
	if err := f.SetCellStr("Sheet1", "A1", "user_id"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellStr("Sheet1", "A2", "001"); err != nil {
		t.Fatal(err)
	}
	b, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	var choice plan
	workbookUpload(t, h, b.Bytes(), "", "", "replace", 201, &choice)
	if choice.Sheet != "Sheet1" || choice.Delta.Inserted != 1 {
		t.Fatal(choice)
	}
	linked := inputWorkbook(t, func(f *excelize.File) {
		if err := f.SetCellHyperLink("隐藏", "A2", "https://example.invalid", "External"); err != nil {
			t.Fatal(err)
		}
	})
	workbookUpload(t, h, linked, "二期", "", "replace", 422, nil)
	if checkWorkbookXML(t.Context(), []byte(`<Override ContentType="application/vnd.ms-excel.sheet.macroEnabled.main+xml"/>`)) == nil {
		t.Fatal("macro-enabled workbook")
	}
	fileUpload(t, h, []byte("user_id,value\n001,test"), "book.csv", "fake", "", "replace", 422, nil)
}

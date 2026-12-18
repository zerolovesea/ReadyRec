package source

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"readyrec/internal/dataset"
)

func TestDelimited(t *testing.T) {
	ctx := t.Context()
	table, err := Read(ctx, "csv", []byte("\ufeff编号,标题\n001,\"多行\n标题\"\n1,普通内容\n"))
	if err != nil {
		t.Fatal(err)
	}
	if table.Rows[0].Values[0].Value != "001" || table.Rows[1].Number != 4 {
		t.Fatal(table)
	}
	for _, invalid := range []string{"列,列\na,b\n", ",列\na,b\n", "列1,列2\na\n", "id\n", "id\n\xff\n"} {
		if _, err = Read(ctx, "csv", []byte(invalid)); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	input := "id\tlabel\n" + strings.Repeat("001\t名\n", 10000)
	if _, err = Read(ctx, "tsv", []byte(input)); err != nil {
		t.Fatal(err)
	}
	if _, err = Read(ctx, "tsv", []byte(input+"1\t名\n")); err == nil {
		t.Fatal("accepted excess row")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = Read(cancelled, "csv", []byte(input)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPush(t *testing.T) {
	ctx := t.Context()
	data := `{"columns":["A","B"],"rows":[[null,""]],"observed_at":"2026-12-15T09:00:00+08:00"}`
	table, err := Read(ctx, "json", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if !table.Rows[0].Values[0].Null || table.Rows[0].Values[1].Null || table.ObservedAt.Hour() != 1 {
		t.Fatal(table)
	}
	for _, bad := range []string{"1", `"test","too_many"`} {
		if _, err := Read(ctx, "json", []byte(strings.Replace(data, "null", bad, 1))); err == nil {
			t.Fatal("invalid push accepted")
		}
	}
}

func TestWorkbook(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	write := func(cell string, v any) {
		t.Helper()
		if err := f.SetCellValue("Sheet1", cell, v); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (*dataset.Table, error) {
		t.Helper()
		buf, err := f.WriteToBuffer()
		if err != nil {
			t.Fatal(err)
		}
		return Read(t.Context(), "xlsx", buf.Bytes())
	}
	write("A1", "编号")
	write("B1", "名称")
	write("A2", "001")
	write("B2", "茶")
	spec := []byte(`{"mode":"materialize","inputs":[{"name":"table"}],"outputs":{"catalog":{"from":"table","mapping":{"item_id":"编号","title":"名称","availability":{"all_public":true}}}}}`)
	table, err := read()
	if err != nil {
		t.Fatal(err)
	}
	data, err := dataset.Materialize(t.Context(), spec, map[string]*dataset.Table{"table": table}, nil)
	if err != nil || data.Items["001"].Title != "茶" {
		t.Fatal(err)
	}
	write("A2", 1)
	table, err = read()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dataset.Materialize(t.Context(), spec, map[string]*dataset.Table{"table": table}, nil); err == nil {
		t.Fatal("Excel numeric ID accepted")
	}
	if err = f.SetCellFormula("Sheet1", "B2", "1+1"); err != nil {
		t.Fatal(err)
	}
	if _, err = read(); err == nil {
		t.Fatal("formula accepted")
	}
}

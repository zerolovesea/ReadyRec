// Package source 只读取授权输入。失败或取消时不返回部分表，调用方持有结果直至物化完成。
package source

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"

	"readyrec/internal/dataset"
)

// Read 按原始格式重新读取小表。JSON 仅用于已验证的整表推送。
func Read(ctx context.Context, format string, body []byte) (*dataset.Table, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(body) > dataset.MaxBytes {
		return nil, dataset.Problem("BUDGET_EXCEEDED", "每份上传内容最多 10 MiB")
	}
	t := &dataset.Table{Bytes: int64(len(body))}
	var err error
	if format != "xlsx" && !utf8.Valid(body) {
		return nil, dataset.Problem("INVALID_ENCODING", "请使用 UTF-8 编码的文本文件")
	}
	switch format {
	case "json":
		err = push(ctx, t, body)
	case "csv", "tsv", "txt":
		err = delimited(ctx, t, body, format != "csv")
	case "xlsx":
		err = workbook(ctx, t, body)
	default:
		return nil, dataset.Problem("INVALID_FORMAT", "请上传 CSV、制表符 TXT 或单表 XLSX")
	}
	if err != nil {
		return nil, err
	}
	if err = t.Check(); err != nil {
		return nil, err
	}
	return t, ctx.Err()
}

func delimited(ctx context.Context, t *dataset.Table, body []byte, tab bool) error {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))))
	if tab {
		r.Comma = '\t'
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		record, err := r.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			var parse *csv.ParseError
			var at dataset.Issue
			if errors.As(err, &parse) {
				at.Row = parse.Line
			}
			return dataset.Problem("INVALID_ROW", "请检查引号、分隔符和列数", at)
		}
		if len(record) > 64 || len(t.Rows) >= 10000 {
			return dataset.Problem("BUDGET_EXCEEDED", "每表最多 64 列、10000 行")
		}
		if t.Columns == nil {
			t.Columns = record
			continue
		}
		line, _ := r.FieldPos(0)
		row := dataset.Row{Number: line, Values: make([]dataset.Cell, len(record))}
		for i, s := range record {
			row.Values[i].Value = s
		}
		t.Rows = append(t.Rows, row)
	}
}

type pushedTable struct {
	Columns    []string    `json:"columns"`
	Rows       [][]*string `json:"rows"`
	ObservedAt time.Time   `json:"observed_at"`
}

func push(ctx context.Context, t *dataset.Table, body []byte) error {
	var p pushedTable
	if json.Unmarshal(body, &p) != nil || p.ObservedAt.IsZero() {
		return dataset.Problem("INVALID_TABLE", "请检查列名、带时区的水位和文本或 null 单元格")
	}
	t.Columns = p.Columns
	t.ObservedAt = p.ObservedAt.UTC().Truncate(time.Microsecond)
	for i, record := range p.Rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i >= 10000 || len(record) > 64 {
			return dataset.Problem("BUDGET_EXCEEDED", "每表最多 64 列、10000 行")
		}
		row := dataset.Row{Number: i + 2, Values: make([]dataset.Cell, len(record))}
		for j, s := range record {
			if s == nil {
				row.Values[j].Null = true
			} else {
				row.Values[j].Value = *s
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return nil
}

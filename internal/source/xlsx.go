package source

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"

	"github.com/xuri/excelize/v2"
	"readyrec/internal/dataset"
)

const unzipLimit = 64 << 20

func badSheet() error {
	return dataset.Problem("INVALID_XLSX", "请保留一个无公式、无宏且无外部链接的工作表，编号列使用文本格式")
}

func workbook(ctx context.Context, t *dataset.Table, body []byte) error {
	masks, err := inspectArchive(ctx, body)
	if err != nil {
		return err
	}
	file, err := excelize.OpenReader(bytes.NewReader(body), excelize.Options{RawCellValue: true, UnzipSizeLimit: unzipLimit, UnzipXMLSizeLimit: unzipLimit})
	if err != nil {
		return badSheet()
	}
	defer file.Close()
	sheets := file.GetSheetList()
	if len(sheets) != 1 {
		return badSheet()
	}
	rows, err := file.Rows(sheets[0])
	if err != nil {
		return badSheet()
	}
	defer rows.Close()
	for line := 1; rows.Next(); line++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		values, err := rows.Columns(excelize.Options{RawCellValue: true})
		if err != nil {
			return badSheet()
		}
		if line > 10001 || len(values) > 64 {
			return dataset.Problem("BUDGET_EXCEEDED", "请缩减工作表至 64 列和 10000 条记录以内")
		}
		if line == 1 {
			t.Columns = values
			continue
		}
		if len(values) > len(t.Columns) {
			return dataset.Problem("INVALID_ROW", "存在没有表头的数据列", dataset.Issue{Row: line})
		}
		row := dataset.Row{Number: line, Values: make([]dataset.Cell, len(t.Columns))}
		for i, val := range values {
			row.Values[i] = dataset.Cell{Value: val, Numeric: masks[line]&(1<<i) != 0}
		}
		t.Rows = append(t.Rows, row)
	}
	if rows.Error() != nil {
		return badSheet()
	}
	return nil
}

// Excelize 流式 API 返回纯文本，无法据此判断 001 是否曾被转成数字。
// 预检时按行记录非文本列位图，并实际解压计量，不只依赖 ZIP 声明。
func inspectArchive(ctx context.Context, body []byte) (map[int]uint64, error) {
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(z.File) > 2048 {
		return nil, badSheet()
	}
	masks := map[int]uint64{}
	seen := map[string]bool{}
	left := int64(unzipLimit)
	sheets := 0
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := strings.ToLower(f.Name)
		if f.FileInfo().IsDir() {
			continue
		}
		if seen[name] || path.Clean(name) != name || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") || strings.HasSuffix(name, ".bin") || strings.Contains(name, "externallinks/") {
			return nil, badSheet()
		}
		seen[name] = true
		if f.UncompressedSize64 > uint64(left) {
			return nil, dataset.Problem("BUDGET_EXCEEDED", "XLSX 展开后最多 64 MiB")
		}
		r, err := f.Open()
		if err != nil {
			return nil, badSheet()
		}
		data, err := io.ReadAll(io.LimitReader(r, left+1))
		r.Close()
		left -= int64(len(data))
		if left < 0 || err != nil {
			return nil, badSheet()
		}
		worksheet := path.Dir(name) == "xl/worksheets" && strings.HasSuffix(name, ".xml")
		if worksheet {
			sheets++
		}
		if worksheet || strings.HasSuffix(name, ".rels") || name == "[content_types].xml" {
			if err := inspectXML(ctx, data, masks); err != nil {
				return nil, err
			}
		}
	}
	if sheets != 1 {
		return nil, badSheet()
	}
	return masks, nil
}

func inspectXML(ctx context.Context, data []byte, masks map[int]uint64) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return badSheet()
		}
		node, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if node.Name.Local == "f" {
			return badSheet()
		}
		var coordinate, kind string
		for _, a := range node.Attr {
			switch a.Name.Local {
			case "ContentType":
				if strings.Contains(strings.ToLower(a.Value), "macro") {
					return badSheet()
				}
			case "TargetMode":
				if strings.EqualFold(a.Value, "external") {
					return badSheet()
				}
			case "r":
				coordinate = a.Value
			case "t":
				kind = a.Value
			}
		}
		if node.Name.Local != "c" {
			continue
		}
		col, line, err := excelize.CellNameToCoordinates(coordinate)
		if err != nil || col > 64 || line > 10001 {
			return badSheet()
		}
		if kind != "s" && kind != "inlineStr" {
			masks[line] |= 1 << (col - 1)
		}
	}
}

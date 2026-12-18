package data

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
	"readyrec/internal/dataset"
)

// The first pass exposes names of visible sheets only. It never emits rows,
// column names, hidden names or a plan for a sheet the user did not select.
type workbookChoice struct {
	SHA    string   `json:"sha256"`
	Sheets []string `json:"sheets"`
}

type sheetRef struct {
	ID    string `xml:"id,attr"`
	Name  string `xml:"name,attr"`
	State string `xml:"state,attr"`
}

type workbookIndex struct {
	Sheets []sheetRef `xml:"sheets>sheet"`
}
type workbookRels struct {
	Links []struct {
		ID     string `xml:"Id,attr"`
		Kind   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

func badWorkbook() error {
	return invalid("请检查 XLSX 文件结构，仅支持可见工作表，整个工作簿不可含公式、宏或外部链接")
}

// The single-sheet parser checks its own input again. Inspect the original
// package too, including sheets that won't enter the projected workbook.
func checkWorkbookXML(ctx context.Context, b []byte) error {
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return badWorkbook()
		}
		tag, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch strings.ToLower(tag.Name.Local) {
		case "f", "formula", "formula1", "formula2", "externalreference", "externalbook", "oleobject", "ddelink":
			return badWorkbook()
		}
		for _, attr := range tag.Attr {
			switch strings.ToLower(attr.Name.Local) {
			case "contenttype", "type":
				kind := strings.ToLower(attr.Value)
				if strings.Contains(kind, "macro") || strings.Contains(kind, "vba") || strings.Contains(kind, "externallink") {
					return badWorkbook()
				}
			case "target":
				// Invalid packages may omit TargetMode on external links.
				target := strings.TrimSpace(attr.Value)
				if strings.Contains(target, ":") || strings.Contains(target, "\\") || strings.HasPrefix(target, "//") {
					return badWorkbook()
				}
			case "targetmode":
				if !strings.EqualFold(attr.Value, "internal") {
					return badWorkbook()
				}
			}
		}
	}
}

const workbookFile = "xl/workbook.xml"
const workbookRelationships = "xl/_rels/workbook.xml.rels"

type xlsxIndex struct {
	files   map[string]*zip.File
	visible []string
	byName  map[string]string
	single  bool
}

func inspectWorkbook(ctx context.Context, body []byte) (xlsxIndex, error) {
	var book xlsxIndex
	if len(body) > dataset.MaxBytes {
		return book, invalid("文件不能超过 10 MiB")
	}
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(z.File) > 2048 {
		return book, badWorkbook()
	}
	book.files = map[string]*zip.File{}
	remaining := int64(64 << 20)
	var index workbookIndex
	var rels workbookRels
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return book, err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.ToLower(f.Name)
		if book.files[name] != nil || strings.HasPrefix(name, "/") || path.Clean(name) != name || strings.Contains(name, "\\") || strings.HasPrefix(name, "../") || strings.HasSuffix(name, ".bin") || strings.Contains(name, "externallinks/") || strings.Contains(name, "macrosheets/") {
			return book, badWorkbook()
		}
		book.files[name] = f
		if f.UncompressedSize64 > uint64(remaining) {
			return book, invalid("XLSX 展开后最多 64 MiB")
		}
		r, err := f.Open()
		if err != nil {
			return book, badWorkbook()
		}
		data, err := io.ReadAll(io.LimitReader(r, remaining+1))
		r.Close()
		remaining -= int64(len(data))
		if err != nil || remaining < 0 {
			return book, badWorkbook()
		}
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			if err := checkWorkbookXML(ctx, data); err != nil {
				return book, err
			}
		}
		switch name {
		case workbookFile:
			if len(data) > 2<<20 || xml.Unmarshal(data, &index) != nil {
				return book, badWorkbook()
			}
		case workbookRelationships:
			if len(data) > 2<<20 || xml.Unmarshal(data, &rels) != nil {
				return book, badWorkbook()
			}
		}
	}
	targets := map[string]string{}
	for _, link := range rels.Links {
		if link.ID == "" || targets[link.ID] != "" {
			return book, badWorkbook()
		}
		target := strings.ToLower(link.Target)
		if !strings.HasPrefix(target, "/") {
			target = "xl/" + target
		}
		target = strings.TrimPrefix(target, "/")
		if strings.HasSuffix(link.Kind, "/worksheet") {
			if path.Dir(target) != "xl/worksheets" || !strings.HasSuffix(target, ".xml") || book.files[target] == nil {
				return book, badWorkbook()
			}
			targets[link.ID] = target
		} else {
			targets[link.ID] = "-"
		}
	}
	seenNames, seenTargets := map[string]bool{}, map[string]bool{}
	book.byName = map[string]string{}
	for _, sheet := range index.Sheets {
		target := targets[sheet.ID]
		alias := strings.ToLower(sheet.Name)
		if sheet.Name == "" || utf8.RuneCountInString(sheet.Name) > 31 || strings.IndexFunc(sheet.Name, unicode.IsControl) >= 0 || seenNames[alias] || target == "" || target == "-" || seenTargets[target] {
			return book, badWorkbook()
		}
		seenNames[alias], seenTargets[target] = true, true
		if sheet.State == "hidden" || sheet.State == "veryHidden" {
			continue
		}
		if sheet.State != "" && sheet.State != "visible" {
			return book, badWorkbook()
		}
		book.visible = append(book.visible, sheet.Name)
		book.byName[sheet.Name] = target
	}
	if len(book.visible) == 0 {
		return book, badWorkbook()
	}
	book.single = len(index.Sheets) == 1
	return book, nil
}

// Build a minimal single-sheet archive without resolving user-controlled
// relationship targets at read time. Retain raw cell types and shared strings
// for the original numeric-ID checks. Copy compressed streams already bounded
// and verified above; there is no extraction to disk.
func (book xlsxIndex) project(name string) ([]byte, error) {
	// Start with the library's canonical container. Replace only the cell
	// data, shared-string pool and format definitions. Sheet relationships,
	// workbook metadata and names cannot redirect the parser to a second tab.
	template := excelize.NewFile()
	defer template.Close()
	if book.files["xl/sharedstrings.xml"] != nil {
		if err := template.SetCellStr("Sheet1", "A1", ""); err != nil {
			return nil, err
		}
	}
	skeleton, err := template.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(skeleton.Bytes()), int64(skeleton.Len()))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, entry := range z.File {
		var source *zip.File
		switch strings.ToLower(entry.Name) {
		case "xl/worksheets/sheet1.xml":
			source = book.files[book.byName[name]]
		case "xl/sharedstrings.xml", "xl/styles.xml":
			source = book.files[strings.ToLower(entry.Name)]
		}
		if source != nil {
			copied := *source
			copied.Name = entry.Name
			entry = &copied
		}
		if err := w.Copy(entry); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

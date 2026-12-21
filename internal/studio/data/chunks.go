package data

import (
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
)

const partSize = 1 << 20

// A declaration binds both the exact byte stream and merge semantics. A retry
// against the same parent reuses only parts matching their declared hashes.
type declaration struct {
	Table       string   `json:"table"`
	Parent      string   `json:"parent_id"`
	Independent bool     `json:"independent,omitempty"`
	Key         string   `json:"key"`
	SecondKey   string   `json:"second_key,omitempty"`
	Mode        string   `json:"mode"`
	Extension   string   `json:"extension"`
	Delimiter   string   `json:"delimiter"`
	Length      int      `json:"length"`
	SHA         string   `json:"sha256"`
	Parts       []string `json:"parts"`
}

func (d declaration) id() string     { return "upload_" + dataset.Digest(d) }
func (d declaration) size(i int) int { return min(partSize, d.Length-i*partSize) }
func (d declaration) path(root string, i int) string {
	return filepath.Join(root, d.id()+"_"+strconv.Itoa(i)+".part")
}
func (d declaration) read(root string, i int) ([]byte, bool) {
	b, e := os.ReadFile(d.path(root, i))
	return b, e == nil && len(b) == d.size(i) && digest(b) == d.Parts[i]
}
func (a *service) declare(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), r.PathValue("project_id")
	var d declaration
	if !core.Read(w, r, &d) {
		return
	}
	validExtension := slices.Contains([]string{".csv", ".txt", ".tsv", ".xlsx"}, d.Extension)
	if !dataset.ValidID(d.Table) || len(d.Parent) > 128 || len(d.Key) > 512 || len(d.SecondKey) > 512 || len(d.Delimiter) > 16 || !slices.Contains([]string{"replace", "append", "merge", "patch"}, d.Mode) || !validExtension || d.Length < 1 || d.Length > dataset.MaxBytes || len(d.Parts) != (d.Length+partSize-1)/partSize {
		fail(w, invalid("请检查文件类型、大小、上传配置和分片数"))
		return
	}
	for _, sum := range append(slices.Clone(d.Parts), d.SHA) {
		if _, e := hex.DecodeString(sum); e != nil || len(sum) != 64 || strings.ToLower(sum) != sum {
			fail(w, invalid("请提供每个分片及整份文件的小写 SHA-256 摘要"))
			return
		}
	}
	if !d.Independent && d.Parent != "" {
		var snap Snapshot
		if e := a.store.Get(ctx, p, "snapshot", d.Parent, &snap); e != nil {
			fail(w, e)
			return
		}
	}
	id := d.id()
	if e := a.store.Put(ctx, p, "upload_session", id, d); e != nil {
		fail(w, e)
		return
	}
	missing := []int{}
	for i := range d.Parts {
		if _, ok := d.read(a.store.Dir(p), i); !ok {
			missing = append(missing, i)
		}
	}
	core.JSON(w, 201, map[string]any{"upload_id": id, "missing": missing})
}
func (a *service) part(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), r.PathValue("project_id")
	var d declaration
	if e := a.store.Get(ctx, p, "upload_session", r.PathValue("upload_id"), &d); e != nil {
		fail(w, e)
		return
	}
	n, e := strconv.Atoi(r.PathValue("part"))
	if e != nil || n < 0 || n >= len(d.Parts) {
		fail(w, invalid("分片编号无效"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, partSize+8192)
	if e = r.ParseMultipartForm(partSize + 8192); e != nil {
		fail(w, invalid("分片超过传输预算"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	input, _, e := r.FormFile("part")
	if e != nil {
		fail(w, invalid("上传缺少分片"))
		return
	}
	defer input.Close()
	b, e := io.ReadAll(io.LimitReader(input, partSize+1))
	if e != nil || len(b) != d.size(n) || digest(b) != d.Parts[n] {
		fail(w, invalid("第 %d 片的长度或摘要与声明不符", n+1))
		return
	}
	root := a.store.Dir(p)
	f, e := os.CreateTemp(root, ".upload-*")
	if e != nil {
		fail(w, e)
		return
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e == nil {
		e = os.Rename(f.Name(), d.path(root, n))
	}
	if e != nil {
		fail(w, e)
		return
	}
	core.JSON(w, 200, map[string]any{"part": n, "bytes": len(b)})
}
func (a *service) complete(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), r.PathValue("project_id")
	var d declaration
	if e := a.store.Get(ctx, p, "upload_session", r.PathValue("upload_id"), &d); e != nil {
		fail(w, e)
		return
	}
	var choice struct {
		Sheet string `json:"sheet"`
	}
	if r.ContentLength != 0 && !core.Read(w, r, &choice) {
		return
	}
	root := a.store.Dir(p)
	body := make([]byte, 0, d.Length)
	for i := range d.Parts {
		if ctx.Err() != nil {
			fail(w, ctx.Err())
			return
		}
		b, ok := d.read(root, i)
		if !ok {
			fail(w, invalid("第 %d 片缺失或损坏，请重新选择同一文件续传", i+1))
			return
		}
		body = append(body, b...)
	}
	if len(body) != d.Length || digest(body) != d.SHA {
		fail(w, invalid("上传摘要不一致，原快照未更改"))
		return
	}
	awaitingChoice := a.ingest(w, r, body, d.Extension, d.Delimiter, d.Parent, plan{independent: d.Independent, Table: d.Table, Mode: d.Mode, Key: d.Key, SecondKey: d.SecondKey, Original: d.SHA, Sheet: choice.Sheet})
	// A workbook can contain tabs the user never selected for the project.
	// Keep only the approved matrix after selection, not the raw workbook.
	if d.Extension == ".xlsx" && !awaitingChoice {
		for i := range d.Parts {
			_ = os.Remove(d.path(root, i))
		}
	}
}

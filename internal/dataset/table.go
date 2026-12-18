// Package dataset 校验小表配方，生成独立于存储和传输协议的规范行。
package dataset

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxBytes 与行数、列数限制同时生效，步骤输出也必须遵守。
const MaxBytes = 10 << 20

// Table 在完整读取后才交给编译器。零水位表示由上传者在配方里声明。
type Table struct {
	Columns    []string
	Rows       []Row
	ObservedAt time.Time
	Bytes      int64
}

// Row 保存原物理行号。新合并列使用左表行号定位。
type Row struct {
	Number int
	Values []Cell
}

// Cell 区分 null 和空文本。Numeric 标记表格软件保存为非文本的值，不能映射为编号。
type Cell struct {
	Value   string
	Null    bool
	Numeric bool
}

// Issue 只提供问题位置与修复建议，禁止包含原始单元格。
type Issue struct {
	Input  string `json:"input,omitempty"`
	Step   string `json:"step,omitempty"`
	Scene  string `json:"scene,omitempty"`
	Row    int    `json:"row,omitempty"`
	Column string `json:"column,omitempty"`
	Fix    string `json:"fix"`
}

// Error 是可公开的领域错误，最多保留二十处定位。
type Error struct {
	Code       string  `json:"code"`
	Message    string  `json:"message"`
	Issues     []Issue `json:"issues"`
	IssueCount int     `json:"issue_count"`
}

// Error 返回不含源数据的摘要。
func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Problem 创建单一问题。无定位信息时仅返回修复建议。
func Problem(code, message string, at ...Issue) *Error {
	if len(at) == 0 {
		at = []Issue{{Fix: message}}
	}
	for i := range at {
		if at[i].Fix == "" {
			at[i].Fix = message
		}
	}
	return &Error{Code: code, Message: message, Issues: at[:min(len(at), 20)], IssueCount: len(at)}
}

// Digest 仅接受已规范化、可 JSON 表示的有限值。数组的顺序参与计算。
func Digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	hash := sha256.Sum256(b)
	return hex.EncodeToString(hash[:])
}

// ValidID 只对文本做校验，从不把编号转整数或剥离前导零。
func ValidID(s string) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 128 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

var decimal = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func number(s string) (float64, bool) {
	if !decimal.MatchString(s) {
		return 0, false
	}
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// Check 先检查表头及原始列数，再按字节计量，避免通过中间表绕过单表上限。
func (t *Table) Check() error {
	if t == nil || len(t.Columns) == 0 || len(t.Rows) == 0 {
		return Problem("EMPTY_TABLE", "请提供表头和至少一行数据")
	}
	if len(t.Columns) > 64 || len(t.Rows) > 10000 || t.Bytes > MaxBytes {
		return Problem("BUDGET_EXCEEDED", "每表最多 64 列、10000 行、10 MiB")
	}
	names := map[string]bool{}
	size := 0
	for _, c := range t.Columns {
		if strings.TrimSpace(c) == "" || utf8.RuneCountInString(c) > 256 || !utf8.ValidString(c) || names[c] {
			return Problem("INVALID_HEADER", "请检查表头，列名应非空、互不重复且最多 256 个字符", Issue{Row: 1})
		}
		names[c] = true
		size += len(c)
	}
	for _, r := range t.Rows {
		if len(r.Values) != len(t.Columns) {
			return Problem("INVALID_ROW", "请将各行列数与表头对齐", Issue{Row: r.Number})
		}
		for _, cell := range r.Values {
			size += len(cell.Value)
			if size > MaxBytes {
				return Problem("BUDGET_EXCEEDED", "解码后的单表内容超过 10 MiB，请减少行列")
			}
		}
	}
	if t.Bytes == 0 {
		t.Bytes = int64(size)
	}
	return nil
}

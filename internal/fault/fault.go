// Package fault 定义可安全向调用方展示的应用错误。
package fault

// Error 在 HTTP 层按 Status 映射，Issues 不得包含原始输入值。
type Error struct {
	Status     int    `json:"-"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	Issues     any    `json:"issues"`
	IssueCount int    `json:"issue_count,omitempty"`
}

// Error 返回稳定的分类，避免日志泄露业务字段。
func (e *Error) Error() string { return e.Code }

// New 构造没有行级详情的错误。
func New(status int, code, message string) error {
	return &Error{Status: status, Code: code, Message: message, Issues: []any{}}
}

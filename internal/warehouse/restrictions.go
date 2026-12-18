package warehouse

import (
	"context"
	"errors"

	"readyrec/internal/store"
)

var errRestricted = errors.New("SUBJECT_REVOKED")

// 尝试登记、远端完成与消费时都检查撤回，禁止用迟到的成功回报复活历史版本。
func eligible(ctx context.Context, q store.Reader, resource string) error {
	var revoked bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM invalidations WHERE resource=?)", resource).Scan(&revoked); err != nil {
		return err
	}
	if revoked {
		return errRestricted
	}
	return nil
}

// ContainsSubject 仅限管理员确认撤回时使用。命中后仍读完整张来源表并校验
// 行数和摘要，不能用部分读取、错误摘要或过期文件认定用户存在。
func (c *Coordinator) ContainsSubject(ctx context.Context, ref, digest, subject string) bool {
	j := Job{Phase: "prepare", refs: map[string]string{"input": ref}, hashes: map[string]string{"input": digest}}
	var files map[string]inputFile
	if subject == "" || c.document(ctx, j, "input", &files) != nil {
		return false
	}
	for _, role := range []string{"subjects", "subject_history", "interactions"} {
		if !validID.MatchString(files[role].Ref) {
			return false
		}
		found := false
		err := c.dimension(ctx, j, role, func(columns map[string]int, row []string) error {
			found = found || row[columns["user_id"]] == subject
			return nil
		})
		if err != nil {
			return false
		}
		if found {
			return true
		}
	}
	return false
}

// CheckSubjects 逐行核对已登记投影的授权。不能只检查目标用户，已离开目标
// 范围的用户仍可能通过历史画像和行为进入模型。拒绝结果不包含行号或主体号。
func (c *Coordinator) CheckSubjects(ctx context.Context, ref, digest string, lookup func(string) (int64, bool)) error {
	j := Job{Phase: "prepare", refs: map[string]string{"input": ref}, hashes: map[string]string{"input": digest}}
	var files map[string]inputFile
	if err := c.document(ctx, j, "input", &files); err != nil {
		return errRestricted
	}
	for _, role := range []string{"subjects", "subject_history", "interactions"} {
		if !validID.MatchString(files[role].Ref) {
			return errRestricted
		}
		err := c.dimension(ctx, j, role, func(columns map[string]int, row []string) error {
			from, found := lookup(row[columns["user_id"]])
			if !found {
				return nil
			}
			if from <= 0 || files[role].From.UnixMicro() < from {
				return errRestricted
			}
			// 重新授权只对新采集数据生效。不能通过补报旧记录或移动
			// 清单起点来恢复授权前的事件、历史修订。
			var times []string
			switch role {
			case "subject_history":
				times = []string{"effective", "published"}
			case "interactions":
				times = []string{"event_time", "arrived_at"}
			}
			for _, field := range times {
				value, ok := parseTime(row[columns[field]])
				if !ok || value.UnixMicro() < from {
					return errRestricted
				}
			}
			return nil
		})
		if err != nil {
			return errRestricted
		}
	}
	return nil
}

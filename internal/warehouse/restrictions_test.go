package warehouse

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestrictedInputs(t *testing.T) {
	c, _, base := harness(t)
	spec := productionSpec(t, c, base)
	ref := spec["input_ref"].(string)
	path := filepath.Join(c.Config.Root, ref)
	var files map[string]inputFile
	if err := json.Unmarshal(readBytes(t, path), &files); err != nil {
		t.Fatal(err)
	}
	allowed := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name, subject, role, field, old string
		from                            int64
		want                            bool
	}{
		{name: "其他主体不受影响", subject: "absent", want: true},
		{name: "撤回", subject: "u1"},
		{name: "恰好在重授权边界", subject: "u1", from: allowed.UnixMicro(), want: true},
		{name: "来源起点早于重授权", subject: "u1", from: allowed.UnixMicro() + 1},
		{name: "画像生效过早", subject: "u1", from: allowed.UnixMicro(), role: "subject_history", field: "effective", old: "2024-12-31T23:59:59Z"},
		{name: "画像发布过早", subject: "u1", from: allowed.UnixMicro(), role: "subject_history", field: "published", old: "2024-12-31T23:59:59Z"},
		{name: "行为发生过早", subject: "u1", from: allowed.UnixMicro(), role: "interactions", field: "event_time", old: "2024-12-31T23:59:59Z"},
		{name: "行为入库过早", subject: "u1", from: allowed.UnixMicro(), role: "interactions", field: "arrived_at", old: "2024-12-31T23:59:59Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.role != "" {
				original := files[test.role]
				name := filepath.Join(c.Config.Root, original.Ref)
				raw := readBytes(t, name)
				lines := strings.Split(string(raw), "\n")
				values := strings.Split(lines[1], ",")
				for i, header := range strings.Split(lines[0], ",") {
					if header == test.field {
						values[i] = test.old
					}
				}
				lines[1] = strings.Join(values, ",")
				changed := []byte(strings.Join(lines, "\n"))
				f := original
				f.Digest = digest(changed)
				files[test.role] = f
				write(t, name, changed)
				defer func() { files[test.role] = original; write(t, name, raw) }()
			}
			doc := encoded(t, files)
			write(t, path, doc)
			err := c.CheckSubjects(t.Context(), ref, digest(doc), func(id string) (int64, bool) { return test.from, id == test.subject })
			if test.want && err != nil || !test.want && !errors.Is(err, errRestricted) {
				t.Fatal(err)
			}
		})
	}
	// 当前投影之外的训练记录也允许管理员登记撤回。假冒的主体表即使
	// 首行命中，未通过整表摘要校验也不能触发全量停服。
	for _, role := range []string{"subjects", "subject_history", "interactions"} {
		f := files[role]
		name := filepath.Join(c.Config.Root, f.Ref)
		data := []byte(strings.ReplaceAll(string(readBytes(t, name)), "u1", "only_"+role))
		f.Digest = digest(data)
		files[role] = f
		write(t, name, data)
	}
	doc := encoded(t, files)
	write(t, path, doc)
	for _, id := range []string{"only_subjects", "only_subject_history", "only_interactions"} {
		if !c.ContainsSubject(t.Context(), ref, digest(doc), id) {
			t.Fatal("遗漏受影响来源", id)
		}
	}
	write(t, filepath.Join(c.Config.Root, files["subjects"].Ref), []byte("user_id,interest_tags\nunknown,x\nu2,y\n"))
	if c.ContainsSubject(t.Context(), ref, digest(doc), "unknown") {
		t.Fatal("接受了伪造的投影")
	}
}

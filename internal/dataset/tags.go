package dataset

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

type tagStats struct {
	Key                 string `json:"key"`
	WithTags            int    `json:"rows_with_tags"`
	Empty               int    `json:"empty_rows"`
	Review              int    `json:"review_rows"`
	dropped, duplicates int
}

func (f Feature) rule() (TagRule, error) {
	r := f.Extract
	if f.Separator != "" {
		r = TagRule{Mode: "split", Separators: []string{f.Separator}, OnUnmapped: "keep"}
	}
	if !slices.Contains([]string{"single", "split", "json_array"}, r.Mode) || (r.Mode == "split") != (len(r.Separators) > 0) || slices.Contains(r.Separators, r.LeafAfter) || (r.OnUnmapped != "keep" && r.OnUnmapped != "review") {
		return r, Problem("INVALID_MAPPING", "请核对标签提取方式，层级符不能作为分隔符", Issue{Column: f.Column})
	}
	return r, nil
}

// parse 将整行作为复核单位。任一无法解释的词使整行隔离，不能保留部分词。
func (s *tagStats) parse(raw string, r TagRule) ([]string, bool) {
	terms := []string{}
	review := func() ([]string, bool) { s.Review++; return []string{}, true }
	parts := []string{}
	if strings.TrimSpace(raw) != "" {
		switch r.Mode {
		case "split":
			separators := strings.Join(r.Separators, "")
			parts = strings.FieldsFunc(raw, func(c rune) bool { return strings.ContainsRune(separators, c) })
		case "json_array":
			var a []*string
			if json.Unmarshal([]byte(raw), &a) != nil || a == nil {
				return review()
			}
			for _, v := range a {
				if v == nil {
					return review()
				}
				parts = append(parts, *v)
			}
		case "single":
			parts = []string{raw}
		}
	}
	for _, v := range parts {
		term := strings.TrimSpace(v)
		if term == "" {
			continue
		}
		if r.LeafAfter != "" {
			for _, part := range strings.Split(term, r.LeafAfter) {
				term = strings.TrimSpace(part)
				if term == "" {
					return review()
				}
			}
		}
		if mapped, exists := r.Dictionary[term]; exists {
			if mapped == nil {
				s.dropped++
				continue
			}
			term = strings.TrimSpace(*mapped)
		} else if r.OnUnmapped == "review" {
			return review()
		}
		if term == "" || utf8.RuneCountInString(term) > 128 {
			return review()
		}
		if slices.Contains(terms, term) {
			s.duplicates++
			continue
		}
		terms = append(terms, term)
		if len(terms) > 64 {
			return review()
		}
	}
	slices.Sort(terms)
	if len(terms) == 0 {
		s.Empty++
	} else {
		s.WithTags++
	}
	return terms, false
}

// PreviewTags 仅供已授权的快捷目录列调用。优先展示需复核行，统计覆盖整列。
func PreviewTags(t *Table, tag json.RawMessage) (map[string]any, error) {
	var f Feature
	if json.Unmarshal(tag, &f) != nil || f.Kind != "tags" {
		return nil, Problem("INVALID_MAPPING", "请选择一个标签列")
	}
	if sensitive.MatchString(f.Column) || !publicTags.MatchString(f.Column) {
		return nil, Problem("PREVIEW_FORBIDDEN", "该列不能展示样例，请使用配方预演查看统计")
	}
	ids, err := t.indexes(f.Column)
	if err != nil {
		return nil, err
	}
	rule, err := f.rule()
	if err != nil {
		return nil, err
	}
	stats := tagStats{}
	distinct := map[string]bool{}
	examples := [3][]map[string]any{}
	for _, row := range t.Rows {
		v := row.Values[ids[0]].Value
		terms, review := stats.parse(v, rule)
		for _, term := range terms {
			distinct[term] = true
		}
		group := 2
		var issue any
		if review {
			group = 0
			issue = "请确认词典外取值、层级与数组格式"
		} else if len(terms) != 1 || terms[0] != v {
			group = 1
		}
		if len(examples[group]) >= 20 {
			continue
		}
		before := []rune(v)
		examples[group] = append(examples[group], map[string]any{"row": row.Number, "before": string(before[:min(128, len(before))]), "after": terms, "issue": issue})
	}
	all := slices.Concat(examples[:]...)
	return map[string]any{"view": "tags", "rows_with_tags": stats.WithTags, "empty_rows": stats.Empty, "review_rows": stats.Review, "distinct_tags": len(distinct), "dropped_values": stats.dropped, "duplicates_removed": stats.duplicates, "examples": all[:min(20, len(all))]}, nil
}

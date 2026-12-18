package warehouse

import (
	"slices"
	"testing"
)

func TestCandidateProof(t *testing.T) {
	strategy := Strategy{Algorithm: "hybrid", TopK: 3, MaxSessions: 1, MaxItems: 2, MaxPerGroup: 1,
		PoolSize: 3, CFLimit: 2, ContentLimit: 2, FallbackLimit: 2}
	candidates := []candidateRow{
		{"u", "a", "cf", 1}, {"u", "b", "cf", 2},
		{"u", "c", "interest", 1}, {"u", "a", "interest", 2},
		{"u", "d", "popular", 1}, {"u", "a", "popular", 2},
	}
	active := map[string]string{"a": "1", "b": "1", "c": "2", "d": "3"}
	results := &subjectRows{covered: true, items: []string{"a", "c", "d"}, reasons: []string{"ITEM_CF", "INTEREST_MATCH", "POPULAR"}}
	for _, bad := range []string{"", "gap", "outside", "wrong-channel", "repeated", "missing-key", "disabled", "reason", "tie", "ordering", "excluded", "off-shelf", "missing-all", "group", "unexpected"} {
		t.Run(bad, func(t *testing.T) {
			s := strategy
			v := slices.Clone(candidates)
			result := &subjectRows{covered: true, items: slices.Clone(results.items), reasons: slices.Clone(results.reasons)}
			rows := map[string]*subjectRows{"u": result}
			excluded := map[exclusionRow]bool{}
			switch bad {
			case "gap":
				v[1].Pos = 3
			case "outside":
				s.CFLimit = 1
			case "wrong-channel":
				v[2].Route = "item_cf"
			case "repeated":
				v[1].Item = "a"
			case "missing-key":
				v[3].ID = "unknown"
			case "disabled":
				s.Algorithm = "content"
				s.CFLimit = 0
			case "reason":
				result.reasons[1] = "POPULAR"
			case "tie":
				v[2].Item, v[3].Item = "a", "c"
				result.reasons[0] = "INTEREST_MATCH"
			case "ordering":
				result.items[1], result.items[2] = "d", "c"
			case "excluded":
				excluded[exclusionRow{"u", "b"}] = true
			case "off-shelf":
				v[1].Item = "x"
			case "missing-all":
				v = nil
			case "group":
				s.MaxPerGroup = 2
			case "unexpected":
				result.items = result.items[:2]
				result.reasons = result.reasons[:2]
			}
			root := t.TempDir()
			part := fixturePart(t, root, "candidates", v)
			if err := verifyRoutes(t.Context(), root, part, s, active, rows, excluded); (err == nil) != (bad == "") {
				t.Fatal(bad, err)
			}
		})
	}
}

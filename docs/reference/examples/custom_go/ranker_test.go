package custom

import (
	"encoding/json"
	"math"
	"testing"
)

func TestFitReloadRank(t *testing.T) {
	m, err := Fit([]Sample{{[]float64{-1}, 0}, {[]float64{1}, 1}}, "v1", 40)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Model
	if err = json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	out, err := loaded.Rank([]Pair{{9, []float64{1}}, {2, []float64{-1}}}, "v1")
	if err != nil || len(out) != 2 || out[0].Index != 9 || out[1].Index != 2 || out[0].Logits[0] <= 0 || out[1].Logits[0] >= 0 {
		t.Fatal(out, err)
	}
}
func TestRejectBadBatch(t *testing.T) {
	m := Model{"v1", []float64{1}, 0}
	for _, b := range [][]Pair{{{1, nil}}, {{1, []float64{math.NaN()}}}, {{1, []float64{1}}, {1, []float64{2}}}} {
		if _, err := m.Rank(b, "v1"); err == nil {
			t.Fatal(b)
		}
	}
	if _, err := m.Rank(nil, "v2"); err == nil {
		t.Fatal("wrong signature")
	}
	if _, err := Fit([]Sample{{[]float64{0}, 0}}, "v1", 1); err == nil {
		t.Fatal("single label")
	}
}

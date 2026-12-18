package httpapi

import "testing"

func TestContracts(t *testing.T) {
	for name, count := range map[string]int{"readyrec": 20, "batch": 17} {
		ops, err := contract(name)
		if err != nil || len(ops) != count {
			t.Fatalf("%s: %d %v", name, len(ops), err)
		}
		for _, op := range ops {
			if op.name == "recommend" {
				for _, bad := range []string{`{"seed_item_id":"1","seed_item_id":"2"}`, `{"seed_item_id":"1"}true`, `{"seed_item_id":"1","subject_id":"2"}`, `{"seed_item_id":"1","x":1}`} {
					if _, err := decode([]byte(bad), op.request); err == nil {
						t.Fatal(bad)
					}
				}
				if _, err := decode([]byte(`{"seed_item_id":"001","top_k":3}`), op.request); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

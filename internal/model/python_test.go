package model

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"readyrec/internal/engine"
)

func TestTraining(t *testing.T) {
	path := os.Getenv("RR_PYTHON")
	if path == "" {
		t.Skip("配置 RR_PYTHON 后运行进程测试")
	}
	p, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = p.Resolve([]byte(`{"name":"next_dot","version":1,"params":{"dim":129}}`)); err == nil {
		t.Fatal("accepted excessive dimension")
	}
	for _, raw := range []json.RawMessage{nil, []byte(`{"name":"next_dot","version":1,"params":{"dim":8}}`)} {
		spec, _, err := p.Resolve(raw)
		if err != nil {
			t.Fatal(err)
		}
		input := engine.TrainingInput{Format: 1, Model: "next_item_v1", Implementation: spec, Count: 3, Digest: strings.Repeat("e", 64), Train: [][2]int{{0, 1}, {1, 2}, {0, 2}}, Valid: [][2]int{{1, 2}}}
		out, err := p.Fit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Weights) == 0 || len(out.Neighbors) != 2 || len(out.Neighbors[1]) != 1 || out.Neighbors[1][0] != 2 {
			t.Fatal("invalid pools")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err = p.Fit(ctx, input); err == nil {
			t.Fatal("cancelled training accepted")
		}
	}
}

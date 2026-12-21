package handoff

import (
	"errors"
	"io"
	"testing"

	"readyrec/internal/app/handoff"
	"readyrec/internal/cli"
)

func TestInvalidTopK(t *testing.T) {
	t.Setenv("RR_SUBJECT_EXPORT", "true")
	for _, args := range [][]string{
		{"-top-k", "0"}, {"-top-k", "-1"}, {"-top-k", "21"},
		{"-lookup", "receipt", "-top-k", "2"},
	} {
		base := []string{"-data", t.TempDir(), "-config", "missing"}
		if args[0] != "-lookup" {
			base = append(base, "-generation", "1", "-attempt", "batch", "-sink", "target", "-date", "2026-12-17")
		}
		if err := execute(t.Context(), cli.New("handoff", io.Discard, io.Discard), append(base, args...)); !errors.Is(err, handoff.ErrDenied) {
			t.Fatalf("无效范围未拒绝 %v", args)
		}
	}
}

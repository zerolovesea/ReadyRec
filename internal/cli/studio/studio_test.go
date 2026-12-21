package studio

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestStudioAddresses(t *testing.T) {
	for opt, want := range map[options]string{
		{}:                            "127.0.0.1:0",
		{port: 8765}:                  "127.0.0.1:8765",
		{container: true, port: 9876}: "0.0.0.0:9876",
	} {
		if addr, err := opt.listenAddress(); err != nil || addr != want {
			t.Fatalf("listenAddress() = %q, %v, want %q", addr, err, want)
		}
	}
	if got := browserAddress(9876); got != "127.0.0.1:9876" {
		t.Fatalf("unexpected browser host %q", got)
	}
	for _, p := range []int{0, -1, 65536} {
		if _, err := (options{container: true, port: p}).listenAddress(); err == nil {
			t.Fatalf("accepted invalid container port %d", p)
		}
	}
}

func TestURLOnlyNeverCreatesWorkspace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "new")
	if run(t.Context(), options{root: root, urlOnly: true}, io.Discard) == nil {
		t.Fatal("issued a link without a server")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("created a new workspace")
	}
}

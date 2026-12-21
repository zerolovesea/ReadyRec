package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"readyrec/internal/studio/core"
)

func invoke(t *testing.T, want int, args ...string) (string, string) {
	t.Helper()
	var out, diagnostics bytes.Buffer
	if got := run(t.Context(), args, &out, &diagnostics); got != want {
		t.Fatalf("readyrec %q: exit %d, want %d; %s %s", args, got, want, out.String(), diagnostics.String())
	}
	return out.String(), diagnostics.String()
}

func TestVersionAndHelp(t *testing.T) {
	for _, arg := range []string{"version", "-v", "--version"} {
		out, diagnostics := invoke(t, 0, arg)
		if out != "readyrec "+version+"\n" || diagnostics != "" {
			t.Fatalf("%s: %q, %q", arg, out, diagnostics)
		}
	}
	help, _ := invoke(t, 0, "--help")
	for _, name := range []string{"studio", "serve", "backup", "restore", "server-backup", "refresh", "spark", "spark-refresh", "handoff", "version"} {
		if !strings.Contains(help, name) {
			t.Errorf("missing %s in help", name)
		}
		for _, args := range [][]string{{name, "-h"}, {name, "--help"}, {"help", name}} {
			out, diagnostics := invoke(t, 0, args...)
			if !strings.Contains(out, "readyrec "+name) || diagnostics != "" {
				t.Errorf("%s: %q, %q", args, out, diagnostics)
			}
		}
	}
}

func TestRoutingAndUsageErrors(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("RR_ADMIN_TOKEN", "")
	for _, args := range [][]string{{"-url"}, {"studio", "-url"}} {
		_, diagnostics := invoke(t, 1, args...)
		if !strings.Contains(diagnostics, "请先启动指定工作区") {
			t.Errorf("%s: %q", args, diagnostics)
		}
	}
	if _, diagnostics := invoke(t, 1, "serve"); !strings.Contains(diagnostics, "RR_ADMIN_TOKEN") {
		t.Errorf("serve: %q", diagnostics)
	}
	for _, args := range [][]string{{"unknown"}, {"help", "unknown"}, {"-invalid"}, {"version", "extra"}, {"restore"}, {"backup"}, {"server-backup"}, {"spark"}} {
		if _, diagnostics := invoke(t, 2, args...); diagnostics == "" {
			t.Errorf("%s: missing error message", args)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("unexpected workspace changes: %v, %v", files, err)
	}
}

func TestStudioBackupRestore(t *testing.T) {
	t.Chdir(t.TempDir())
	const root = ".readyrec-studio"
	db, err := core.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "instance.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	out, _ := invoke(t, 0, "backup", "-to", "archive")
	_, digest, ok := strings.Cut(strings.TrimSpace(out), "\n")
	if !ok || len(digest) != 64 {
		t.Fatalf("missing manifest SHA-256: %q", out)
	}
	invoke(t, 1, "restore", "-from", "archive", "-to", "broken", "-sha256", strings.Repeat("0", 64))
	invoke(t, 0, "restore", "-from", "archive", "-to", "history", "-sha256", digest)
	db, err = core.Open("history")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if !db.HistoryOnly {
		t.Error("restored workspace should be read-only")
	}
}

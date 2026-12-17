package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestBatchReadAndAtomicEdit(t *testing.T) {
	projDir := t.TempDir()
	samplePath := filepath.Join(projDir, "hello.txt")
	if err := os.WriteFile(samplePath, []byte("line1\nhello world\nline3\n"), 0o644); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}

	svc := NewService(cfg)
	res := svc.BatchRead(context.Background(), ReadRequest{
		Project: "test",
		Ops: []ReadOp{
			{Op: "glob", Pattern: "*.txt"},
			{Op: "read", Path: "hello.txt", StartLine: 1, EndLine: 3},
			{Op: "read", Path: "../../etc/passwd"},
		},
	})
	items := res["results"].([]ReadResultItem)
	if !items[0].OK || !items[1].OK {
		t.Fatalf("expected glob and read ok: %+v", items)
	}
	if items[2].OK {
		t.Fatalf("expected path escape read to fail")
	}
	readData := items[1].Data.(map[string]any)
	origSHA := readData["sha256"].(string)

	// Anti-case: wrong sha256 rejected
	if _, err := svc.ApplyEdits(EditRequest{
		Project: "test",
		Edits: []EditOp{{
			Op:             "replace",
			Path:           "hello.txt",
			OldText:        "hello world",
			NewText:        "hello agentmesh",
			ExpectedSHA256: "deadbeef",
		}},
	}); err == nil {
		t.Fatalf("expected sha256 mismatch to fail")
	}

	// Valid edit
	if _, err := svc.ApplyEdits(EditRequest{
		Project: "test",
		Edits: []EditOp{{
			Op:             "replace",
			Path:           "hello.txt",
			OldText:        "hello world",
			NewText:        "hello agentmesh",
			ExpectedSHA256: origSHA,
		}},
	}); err != nil {
		t.Fatalf("valid ApplyEdits failed: %v", err)
	}
	updated, _ := os.ReadFile(samplePath)
	if !strings.Contains(string(updated), "hello agentmesh") {
		t.Fatalf("unexpected updated content: %q", string(updated))
	}
}

func TestGlobDoublestarAndRepoMap(t *testing.T) {
	projDir := t.TempDir()
	files := map[string]string{
		"README.md":                     "# demo\n",
		"cmd/app/main.go":               "package main\ntype App struct{}\nfunc (a *App) Run() {}\nfunc main() {}\n",
		"internal/pkg/util.go":          "package pkg\ntype Helper interface{ Do() }\nfunc Compute() int { return 1 }\n",
		"scripts/tool.py":               "class Runner:\n    pass\ndef start_job():\n    return True\n",
		"node_modules/skip/ignored.js":  "function nope() {}\n",
		".build/cache/ignored.go":       "package cache\nfunc Ignored() {}\n",
	}
	for rel, body := range files {
		full := filepath.Join(projDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.DefaultConfig()
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	svc := NewService(cfg)

	res := svc.BatchRead(context.Background(), ReadRequest{
		Project: "test",
		Ops: []ReadOp{
			{Op: "glob", Pattern: "**/*"},
			{Op: "glob", Pattern: "**/*.go"},
			{Op: "glob", Pattern: "internal/**/*.go"},
			{Op: "glob", Pattern: "*.md"},
			{Op: "repo_map"},
			{Op: "repo_map", Limit: 2},
		},
	})
	items := res["results"].([]ReadResultItem)
	for i, it := range items {
		if !it.OK {
			t.Fatalf("op[%d] (%s) failed: %s", i, it.Op, it.Error)
		}
	}

	allFiles := items[0].Data.(map[string]any)["files"].([]string)
	if len(allFiles) != 4 {
		t.Fatalf("expected 4 files for **/* (excluding node_modules/.build), got %v", allFiles)
	}
	goFiles := items[1].Data.(map[string]any)["files"].([]string)
	if len(goFiles) != 2 {
		t.Fatalf("expected 2 go files for **/*.go, got %v", goFiles)
	}
	internalGo := items[2].Data.(map[string]any)["files"].([]string)
	if len(internalGo) != 1 || internalGo[0] != "internal/pkg/util.go" {
		t.Fatalf("unexpected internal/**/*.go matches: %v", internalGo)
	}
	mdFiles := items[3].Data.(map[string]any)["files"].([]string)
	if len(mdFiles) != 1 || mdFiles[0] != "README.md" {
		t.Fatalf("unexpected *.md matches: %v", mdFiles)
	}

	rm := items[4].Data.(map[string]any)
	syms := rm["symbols"].(map[string][]string)
	if !strings.Contains(strings.Join(syms["cmd/app/main.go"], ","), "func (*App) Run") {
		t.Fatalf("missing Go method symbol: %v", syms["cmd/app/main.go"])
	}
	if !strings.Contains(strings.Join(syms["scripts/tool.py"], ","), "def start_job") {
		t.Fatalf("missing Python symbol: %v", syms["scripts/tool.py"])
	}
	if rm["git_status"].(string) != "" {
		t.Fatalf("expected empty git_status for non-git dir, got %q", rm["git_status"])
	}

	rmLimited := items[5].Data.(map[string]any)
	if !rmLimited["truncated"].(bool) || len(rmLimited["files"].([]string)) != 2 {
		t.Fatalf("expected truncated repo_map with limit=2, got %+v", rmLimited)
	}
}

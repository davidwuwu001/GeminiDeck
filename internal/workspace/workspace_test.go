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

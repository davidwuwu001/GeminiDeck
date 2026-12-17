package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestWorktreeLifecycleMergeDryRunConflictAndCleanup(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	repoDir := t.TempDir()
	initGitRepo(t, repoDir)

	wtPath, branch, err := createWorktree(ctx, cfg, repoDir, "run_wt_test1")
	if err != nil {
		t.Fatalf("createWorktree: %v", err)
	}
	defer func() { _ = cleanupWorktree(ctx, cfg, repoDir, wtPath, branch) }()

	// Write a new file inside worktree without committing (verify auto-snapshot)
	if err := os.WriteFile(filepath.Join(wtPath, "feature.txt"), []byte("v3 feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Dry-run should succeed cleanly
	dry, err := mergeWorktree(ctx, cfg, repoDir, wtPath, branch, MergeWorktreeOptions{DryRun: true})
	if err != nil || len(dry.Conflicts) != 0 || !dry.DryRun {
		t.Fatalf("expected clean dry-run, got %+v err=%v", dry, err)
	}

	// 2. Dirty main repo must refuse merge
	dirtyPath := filepath.Join(repoDir, "dirty.tmp")
	if err := os.WriteFile(dirtyPath, []byte("uncommitted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mergeWorktree(ctx, cfg, repoDir, wtPath, branch, MergeWorktreeOptions{}); err == nil {
		t.Fatal("expected merge to fail when main repo is dirty")
	}
	_ = os.Remove(dirtyPath)

	// 3. Real merge with squash + cleanup
	res, err := mergeWorktree(ctx, cfg, repoDir, wtPath, branch, MergeWorktreeOptions{Squash: true, Cleanup: true})
	if err != nil || !res.Merged || !res.Cleaned || res.Commit == "" {
		t.Fatalf("expected merged+cleaned result, got %+v err=%v", res, err)
	}
	got, err := os.ReadFile(filepath.Join(repoDir, "feature.txt"))
	if err != nil || strings.TrimSpace(string(got)) != "v3 feature" {
		t.Fatalf("merged file missing or wrong: %q err=%v", string(got), err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree path removed, stat err=%v", err)
	}
	// Idempotent remove
	if err := removeWorktree(ctx, cfg, repoDir, wtPath, branch); err != nil {
		t.Fatalf("idempotent removeWorktree failed: %v", err)
	}

	// 4. Conflict detection in dry-run
	wt2, br2, err := createWorktree(ctx, cfg, repoDir, "run_wt_test2")
	if err != nil {
		t.Fatalf("createWorktree 2: %v", err)
	}
	defer func() { _ = cleanupWorktree(ctx, cfg, repoDir, wt2, br2) }()
	if err := os.WriteFile(filepath.Join(wt2, "a.txt"), []byte("branch change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("main change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "a.txt"}, {"commit", "-q", "-m", "main edit"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	conflictDry, err := mergeWorktree(ctx, cfg, repoDir, wt2, br2, MergeWorktreeOptions{DryRun: true})
	if err != nil {
		t.Fatalf("conflict dry-run err: %v", err)
	}
	if len(conflictDry.Conflicts) == 0 || conflictDry.Conflicts[0] != "a.txt" {
		t.Fatalf("expected conflict on a.txt, got %+v", conflictDry)
	}
}

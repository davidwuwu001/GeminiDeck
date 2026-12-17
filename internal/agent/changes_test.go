package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func newGitFixture(t *testing.T) (string, *config.Config) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{PathEnv: os.Getenv("PATH")}
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(cfg.SubprocessEnv(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("init", "-q")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "keep.txt")
	run("commit", "-q", "-m", "init")
	return dir, cfg
}

func gitFixtureRun(t *testing.T, cfg *config.Config, dir string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(cfg),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestCollectRunChangesIncludesNewModifiedDeleted(t *testing.T) {
	dir, cfg := newGitFixture(t)
	// 任务开始前已有的未跟踪文件，属于基线，不算本次改动。
	if err := os.WriteFile(filepath.Join(dir, "preexisting.txt"), []byte("pre\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base, err := captureBaseline(context.Background(), cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	if base.Head == "" || len(base.files) != 1 {
		t.Fatalf("unexpected baseline: head=%q files=%v", base.Head, base.files)
	}
	if _, ok := base.files["keep.txt"]; ok {
		t.Fatalf("clean tracked file must not be copied into baseline: %v", base.files)
	}

	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep\nchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "preexisting.txt"), []byte("pre\nmore\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stats, diffText, err := collectRunChanges(context.Background(), cfg, dir, base)
	if err != nil {
		t.Fatalf("expected no uncertainty for plain changes, got %v", err)
	}
	if strings.Contains(diffText, "warning") || strings.Contains(diffText, "uncertain") {
		t.Fatalf("expected clean diff, got %q", diffText)
	}
	if len(stats) != 3 {
		t.Fatalf("expected 3 changed files, got %+v", stats)
	}
	byPath := map[string]FileStat{}
	for _, stat := range stats {
		byPath[stat.Path] = stat
	}
	if byPath["new.txt"].Added != 1 || byPath["new.txt"].Removed != 0 {
		t.Errorf("new file stat = %+v", byPath["new.txt"])
	}
	if byPath["keep.txt"].Added != 1 || byPath["keep.txt"].Removed != 0 {
		t.Errorf("modified file stat = %+v", byPath["keep.txt"])
	}
	if byPath["preexisting.txt"].Added != 1 {
		t.Errorf("preexisting untracked change stat = %+v", byPath["preexisting.txt"])
	}
	for _, want := range []string{"+++ b/new.txt", "+++ b/keep.txt"} {
		if !strings.Contains(diffText, want) {
			t.Errorf("diff missing %s:\n%s", want, diffText)
		}
	}

	// 删除基线时已存在的脏文件：应记为全删。
	if err := os.Remove(filepath.Join(dir, "preexisting.txt")); err != nil {
		t.Fatal(err)
	}
	stats, _, err = collectRunChanges(context.Background(), cfg, dir, base)
	if err != nil {
		t.Fatal(err)
	}
	byPath = map[string]FileStat{}
	for _, stat := range stats {
		byPath[stat.Path] = stat
	}
	if byPath["preexisting.txt"].Removed != 1 || byPath["preexisting.txt"].Added != 0 {
		t.Errorf("deleted file stat = %+v", byPath["preexisting.txt"])
	}
	assertNoBaselineLeak(t, base)
}

func TestCollectRunChangesHeadMovedAndTruncation(t *testing.T) {
	dir, cfg := newGitFixture(t)
	base, err := captureBaseline(context.Background(), cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	gitFixtureRun(t, cfg, dir, "commit", "-q", "--allow-empty", "-m", "move HEAD")
	stats, diffText, err := collectRunChanges(context.Background(), cfg, dir, base)
	if len(stats) != 0 {
		t.Fatalf("expected no file changes, stats=%+v", stats)
	}
	if diffText != "" {
		t.Fatalf("expected empty diff, got %q", diffText)
	}
	if err == nil || !strings.Contains(err.Error(), "warning: HEAD changed during run") {
		t.Fatalf("expected HEAD warning via error, got %v", err)
	}
}

func TestCollectRunChangesDiffTruncated(t *testing.T) {
	dir, cfg := newGitFixture(t)
	base, err := captureBaseline(context.Background(), cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	var big strings.Builder
	for i := 0; i < 3000; i++ {
		big.WriteString("line with enough padding to make the diff large\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	_, diffText, err := collectRunChanges(context.Background(), cfg, dir, base)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diffText, "...[diff truncated]...") {
		t.Fatalf("expected truncated diff, length=%d", len(diffText))
	}
	if len(diffText) > maxChangeDiffChars+200 {
		t.Fatalf("diff too large: %d", len(diffText))
	}
}

func TestCollectRunChangesIsolatedParallelFixtures(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			dir, cfg := newGitFixture(t)
			base, err := captureBaseline(context.Background(), cfg, dir)
			if err != nil {
				t.Error(err)
				return
			}
			defer base.Close()
			name := filepath.Join(dir, fmt.Sprintf("parallel-%d.txt", n))
			if err := os.WriteFile(name, []byte(fmt.Sprintf("content %d\n", n)), 0o644); err != nil {
				t.Error(err)
				return
			}
			stats, diffText, err := collectRunChanges(context.Background(), cfg, dir, base)
			if err != nil {
				t.Error(err)
				return
			}
			if len(stats) != 1 || stats[0].Path != fmt.Sprintf("parallel-%d.txt", n) {
				t.Errorf("fixture %d leaked changes: %+v", n, stats)
			}
			if strings.Contains(diffText, "parallel-") && strings.Contains(diffText, fmt.Sprintf("parallel-%d", (n+1)%6)) {
				t.Errorf("fixture %d diff leaked other fixture: %q", n, diffText)
			}
		}(i)
	}
	wg.Wait()
}

// assertNoBaselineLeak 确认基线比较没有在用户仓库内留下任何临时文件。
func assertNoBaselineLeak(t *testing.T, base *Baseline) {
	t.Helper()
	if base.storeDir == "" {
		return
	}
	entries, err := os.ReadDir(base.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "agentmesh-baseline") {
			t.Errorf("baseline temp leaked: %s", entry.Name())
		}
	}
}

func TestCollectRunChangesSensitiveAndLargeFiles(t *testing.T) {
	dir, cfg := newGitFixture(t)
	base, err := captureBaseline(context.Background(), cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("x"), maxBaselineFileBytes+1)
	if err := os.WriteFile(filepath.Join(dir, "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	stats, diffText, err := collectRunChanges(context.Background(), cfg, dir, base)
	if err == nil || !strings.Contains(err.Error(), "sensitive path content omitted: .env") {
		t.Fatalf("expected sensitive warning via error, got %v", err)
	}
	if len(stats) != 2 {
		t.Fatalf("expected 2 changed files, got %+v", stats)
	}
	if strings.Contains(diffText, "SECRET=") {
		t.Fatalf("sensitive content leaked into diff:\n%s", diffText)
	}
	if !strings.Contains(diffText, "+++ b/big.bin") {
		t.Errorf("missing big file in diff: %q", diffText)
	}
}

func TestCollectRunChangesRestoredDirtyFileIsNotDeletion(t *testing.T) {
	dir, cfg := newGitFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base, err := captureBaseline(context.Background(), cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	// 任务把原有改动还原成 HEAD 内容：文件仍存在，不应被当成删除。
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stats, diffText, err := collectRunChanges(context.Background(), cfg, dir, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats) != 1 || stats[0].Path != "keep.txt" {
		t.Fatalf("expected keep.txt reported, got %+v", stats)
	}
	if stats[0].Removed != 1 || stats[0].Added != 1 {
		t.Errorf("restored file stat = %+v", stats[0])
	}
	if !strings.Contains(diffText, "-dirty") || !strings.Contains(diffText, "+keep") {
		t.Errorf("unexpected diff for restored file: %q", diffText)
	}
}

func TestCollectRunChangesDetectsSameSizeLargeFileChange(t *testing.T) {
	dir, cfg := newGitFixture(t)
	big := bytes.Repeat([]byte("a"), maxBaselineFileBytes+1)
	path := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	base, err := captureBaseline(context.Background(), cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	// 同尺寸改一个字节，不能因为"未保留副本"而静默丢失。
	changed := append([]byte(nil), big...)
	changed[10] = 'b'
	if err := os.WriteFile(path, changed, 0o644); err != nil {
		t.Fatal(err)
	}
	stats, _, err := collectRunChanges(context.Background(), cfg, dir, base)
	if err == nil || !strings.Contains(err.Error(), "baseline content unavailable for big.bin") {
		t.Fatalf("expected uncertain warning for unsnapshotted large file, got %v", err)
	}
	if len(stats) != 1 || stats[0].Path != "big.bin" {
		t.Fatalf("expected big.bin still reported in stats, got %+v", stats)
	}
}

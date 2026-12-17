package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

type FileStat struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

func createWorktree(ctx context.Context, cfg *config.Config, repoDir, runID string) (string, string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	check := exec.CommandContext(runCtx, "git", "rev-parse", "--show-toplevel")
	check.Dir = repoDir
	check.Env = cfg.SubprocessEnv()
	topOut, err := check.Output()
	if err != nil {
		return "", "", fmt.Errorf("not a git repository: %w", err)
	}
	topDir := strings.TrimSpace(string(topOut))
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	wtBase := filepath.Join(home, ".codex", "worktrees", runID)
	if err := os.MkdirAll(wtBase, 0o700); err != nil {
		return "", "", err
	}
	wtPath := filepath.Join(wtBase, filepath.Base(topDir))
	branch := "agentmesh/" + runID
	cmd := exec.CommandContext(runCtx, "git", "worktree", "add", "-b", branch, wtPath, "HEAD")
	cmd.Dir = topDir
	cmd.Env = cfg.SubprocessEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("git worktree add failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return wtPath, branch, nil
}

func collectGitChanges(ctx context.Context, cfg *config.Config, dir string) ([]FileStat, string) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	numCmd := exec.CommandContext(runCtx, "git", "diff", "--numstat", "HEAD")
	numCmd.Dir = dir
	numCmd.Env = cfg.SubprocessEnv()
	numOut, err := numCmd.Output()
	stats := make([]FileStat, 0)
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(numOut)), "\n") {
			parts := strings.Split(line, "\t")
			if len(parts) < 3 {
				continue
			}
			added, _ := strconv.Atoi(parts[0])
			removed, _ := strconv.Atoi(parts[1])
			stats = append(stats, FileStat{Path: parts[2], Added: added, Removed: removed})
		}
	}
	diffCmd := exec.CommandContext(runCtx, "git", "diff", "HEAD")
	diffCmd.Dir = dir
	diffCmd.Env = cfg.SubprocessEnv()
	diffOut, _ := diffCmd.Output()
	return stats, string(diffOut)
}

// collectGitChangesFromBaseline 使用任务基线计算差异；基线不可用时回退到旧的 HEAD 比较。
// 基线比较的不确定状态不丢弃结果，仍返回已取得的 stats 与 diff。
func collectGitChangesFromBaseline(ctx context.Context, cfg *config.Config, dir string, base *Baseline) ([]FileStat, string) {
	if base == nil {
		return collectGitChanges(ctx, cfg, dir)
	}
	stats, diffText, err := collectRunChanges(ctx, cfg, dir, base)
	if err != nil && stats == nil && diffText == "" {
		return collectGitChanges(ctx, cfg, dir)
	}
	return stats, diffText
}

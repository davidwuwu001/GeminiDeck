package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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


// MergeWorktreeOptions 控制将 worktree 分支合入主仓库的行为。
type MergeWorktreeOptions struct {
	DryRun  bool
	Squash  bool
	Cleanup bool
}

// MergeWorktreeResult 描述一次 worktree 合入（或 dry-run 预检）的结果。
type MergeWorktreeResult struct {
	Merged    bool     `json:"merged"`
	DryRun    bool     `json:"dry_run"`
	Conflicts []string `json:"conflicts,omitempty"`
	Summary   string   `json:"summary"`
	Cleaned   bool     `json:"cleaned,omitempty"`
	Commit    string   `json:"commit,omitempty"`
}

func runWorktreeGit(ctx context.Context, cfg *config.Config, dir string, extraEnv []string, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(cfg.SubprocessEnv(), extraEnv...)
	return cmd.CombinedOutput()
}

func worktreeBranchExists(ctx context.Context, cfg *config.Config, repoDir, branch string) (bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = repoDir
	cmd.Env = cfg.SubprocessEnv()
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("check branch %q: %w", branch, err)
	}
	return true, nil
}

func removeWorktree(ctx context.Context, cfg *config.Config, repoDir, wtPath, branch string) error {
	if strings.TrimSpace(wtPath) != "" {
		_, statErr := os.Stat(wtPath)
		out, err := runWorktreeGit(ctx, cfg, repoDir, nil, "worktree", "remove", "--force", wtPath)
		if err != nil && !os.IsNotExist(statErr) {
			return fmt.Errorf("git worktree remove %q: %w (%s)", wtPath, err, strings.TrimSpace(string(out)))
		}
		parent := filepath.Dir(filepath.Clean(wtPath))
		if entries, readErr := os.ReadDir(parent); readErr == nil && len(entries) == 0 {
			_ = os.Remove(parent)
		}
	}
	if strings.TrimSpace(branch) == "" {
		return nil
	}
	exists, err := worktreeBranchExists(ctx, cfg, repoDir, branch)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if out, err := runWorktreeGit(ctx, cfg, repoDir, nil, "branch", "-D", branch); err != nil {
		return fmt.Errorf("git branch -D %q: %w (%s)", branch, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func cleanupWorktree(ctx context.Context, cfg *config.Config, repoDir, wtPath, branch string) error {
	if err := removeWorktree(ctx, cfg, repoDir, wtPath, branch); err != nil {
		return err
	}
	if out, err := runWorktreeGit(ctx, cfg, repoDir, nil, "worktree", "prune"); err != nil {
		return fmt.Errorf("git worktree prune: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func mergeWorktree(ctx context.Context, cfg *config.Config, repoDir, wtPath, branch string, opts MergeWorktreeOptions) (*MergeWorktreeResult, error) {
	if strings.TrimSpace(branch) == "" {
		return nil, fmt.Errorf("worktree branch is empty")
	}
	result := &MergeWorktreeResult{DryRun: opts.DryRun}

	if !opts.DryRun {
		status, err := runWorktreeGit(ctx, cfg, repoDir, nil, "status", "--porcelain")
		if err != nil {
			return nil, fmt.Errorf("check main repo status: %w", err)
		}
		if strings.TrimSpace(string(status)) != "" {
			return nil, fmt.Errorf("main repository has uncommitted changes; commit or stash before merging")
		}
	}

	if strings.TrimSpace(wtPath) != "" {
		if _, err := os.Stat(wtPath); err == nil {
			wtStatus, stErr := runWorktreeGit(ctx, cfg, wtPath, nil, "status", "--porcelain", "--untracked-files=all")
			if stErr != nil {
				return nil, fmt.Errorf("check worktree status: %w", stErr)
			}
			if strings.TrimSpace(string(wtStatus)) != "" {
				if out, addErr := runWorktreeGit(ctx, cfg, wtPath, nil, "add", "-A"); addErr != nil {
					return nil, fmt.Errorf("snapshot worktree git add: %w (%s)", addErr, strings.TrimSpace(string(out)))
				}
				snapEnv := []string{
					"GIT_AUTHOR_NAME=AgentMesh",
					"GIT_AUTHOR_EMAIL=agentmesh@localhost",
					"GIT_COMMITTER_NAME=AgentMesh",
					"GIT_COMMITTER_EMAIL=agentmesh@localhost",
				}
				if out, cErr := runWorktreeGit(ctx, cfg, wtPath, snapEnv, "commit", "-m", "agentmesh: snapshot "+branch); cErr != nil {
					return nil, fmt.Errorf("snapshot worktree commit: %w (%s)", cErr, strings.TrimSpace(string(out)))
				}
			}
		}
	}

	if opts.DryRun {
		out, mergeErr := runWorktreeGit(ctx, cfg, repoDir, nil, "merge-tree", "--write-tree", "HEAD", branch)
		conflicts := parseMergeConflicts(string(out))
		if len(conflicts) > 0 {
			result.Conflicts = conflicts
			result.Summary = fmt.Sprintf("dry-run detected conflicts in %s", strings.Join(conflicts, ", "))
			return result, nil
		}
		if mergeErr != nil {
			return nil, fmt.Errorf("dry-run merge-tree failed: %w (%s)", mergeErr, strings.TrimSpace(string(out)))
		}
		result.Summary = "dry-run merge clean (no conflicts)"
		return result, nil
	}

	mergeEnv := []string{
		"GIT_AUTHOR_NAME=AgentMesh",
		"GIT_AUTHOR_EMAIL=agentmesh@localhost",
		"GIT_COMMITTER_NAME=AgentMesh",
		"GIT_COMMITTER_EMAIL=agentmesh@localhost",
	}
	mergeArgs := []string{"merge", "--no-ff", "-m", "Merge " + branch, branch}
	if opts.Squash {
		mergeArgs = []string{"merge", "--squash", branch}
	}
	out, mergeErr := runWorktreeGit(ctx, cfg, repoDir, mergeEnv, mergeArgs...)
	if mergeErr != nil {
		conflicts := listUnmergedPaths(ctx, cfg, repoDir)
		if len(conflicts) == 0 {
			conflicts = parseMergeConflicts(string(out))
		}
		if len(conflicts) > 0 {
			_, _ = runWorktreeGit(ctx, cfg, repoDir, nil, "merge", "--abort")
			result.Conflicts = conflicts
			result.Summary = fmt.Sprintf("merge aborted due to conflicts in %s", strings.Join(conflicts, ", "))
			return result, nil
		}
		return nil, fmt.Errorf("merge %q failed: %w (%s)", branch, mergeErr, strings.TrimSpace(string(out)))
	}

	if opts.Squash {
		if out, err := runWorktreeGit(ctx, cfg, repoDir, mergeEnv, "commit", "-m", "Squash merge "+branch); err != nil {
			return nil, fmt.Errorf("commit squash merge: %w (%s)", err, strings.TrimSpace(string(out)))
		}
	}

	headOut, err := runWorktreeGit(ctx, cfg, repoDir, nil, "rev-parse", "--short", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("read HEAD after merge: %w", err)
	}
	result.Merged = true
	result.Commit = strings.TrimSpace(string(headOut))
	result.Summary = fmt.Sprintf("merged %s into HEAD (%s)", branch, result.Commit)
	if opts.Cleanup {
		if err := cleanupWorktree(ctx, cfg, repoDir, wtPath, branch); err != nil {
			return result, err
		}
		result.Cleaned = true
	}
	return result, nil
}

func listUnmergedPaths(ctx context.Context, cfg *config.Config, repoDir string) []string {
	out, err := runWorktreeGit(ctx, cfg, repoDir, nil, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	return dedupSorted(strings.Split(strings.TrimSpace(string(out)), "\n"))
}

func parseMergeConflicts(output string) []string {
	const marker = "Merge conflict in "
	var paths []string
	for _, line := range strings.Split(output, "\n") {
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}
		p := strings.Trim(strings.TrimSpace(line[idx+len(marker):]), "\"'")
		if p != "" {
			paths = append(paths, p)
		}
	}
	return dedupSorted(paths)
}

func dedupSorted(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it == "" || seen[it] {
			continue
		}
		seen[it] = true
		out = append(out, it)
	}
	sort.Strings(out)
	return out
}

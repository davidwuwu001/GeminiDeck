package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

const (
	maxChangeDiffChars    = 20000
	maxChangeFiles        = 500
	maxBaselineFileBytes  = 4 << 20
	maxBaselineStoreBytes = 64 << 20
	baselineStorePrefix   = "agentmesh-baseline-"
)

var sensitivePathMarkers = []string{".env", ".pem", ".key", "id_rsa", "id_ed25519", "credential", "secret", "token", ".netrc", ".npmrc", ".pypirc"}

type baselineFile struct {
	hash     string
	regular  bool
	sens     bool
	copyPath string
}

// Baseline 记录任务开始时的 HEAD 与脏文件（已修改/未跟踪）；干净文件以 HEAD 为基线，不复制。
type Baseline struct {
	Dir      string
	Head     string
	StoredAt time.Time

	files      map[string]baselineFile
	storeDir   string
	storeBytes int64
}

// Close 释放基线临时副本，不触碰用户仓库。
func (b *Baseline) Close() {
	if b == nil || b.storeDir == "" {
		return
	}
	_ = os.RemoveAll(b.storeDir)
	b.storeDir = ""
}

func gitEnv(cfg *config.Config) []string {
	return append(cfg.SubprocessEnv(), "GIT_OPTIONAL_LOCKS=0")
}

func gitOutput(ctx context.Context, cfg *config.Config, dir string, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(cfg)
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s failed: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// dirtyFiles 返回已修改、已删除和未跟踪文件；干净文件不读取。
func dirtyFiles(ctx context.Context, cfg *config.Config, dir string) (map[string]string, error) {
	out, err := gitOutput(ctx, cfg, dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	files := make(map[string]string)
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); i++ {
		field := fields[i]
		if len(field) < 3 {
			continue
		}
		code, path := field[:2], field[3:]
		if code[0] == 'R' || code[0] == 'C' {
			if i+1 < len(fields) {
				i++
			}
		}
		files[path] = code
	}
	return files, nil
}

func headCommit(ctx context.Context, cfg *config.Config, dir string) (string, error) {
	out, err := gitOutput(ctx, cfg, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("not a git repository with commits: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func isSensitivePath(path string) bool {
	lower := strings.ToLower(filepath.ToSlash(path))
	base := strings.ToLower(filepath.Base(lower))
	for _, marker := range sensitivePathMarkers {
		if strings.Contains(base, marker) || strings.Contains(lower, "/"+marker) {
			return true
		}
	}
	return false
}

// fileHash 流式计算内容哈希，避免整块读入超大文件。
func fileHash(path string) (hash string, regular bool, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "mode:" + info.Mode().String(), false, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return "", true, err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", true, err
	}
	return hex.EncodeToString(sum.Sum(nil)), true, nil
}

// captureBaseline 只快照脏文件，避免复制整个项目；敏感路径不保留内容副本。
func captureBaseline(ctx context.Context, cfg *config.Config, dir string) (*Baseline, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	head, err := headCommit(ctx, cfg, dir)
	if err != nil {
		return nil, err
	}
	dirty, err := dirtyFiles(ctx, cfg, dir)
	if err != nil {
		return nil, err
	}
	storeDir, err := os.MkdirTemp("", baselineStorePrefix)
	if err != nil {
		return nil, err
	}
	base := &Baseline{Dir: dir, Head: head, StoredAt: time.Now().UTC(), files: make(map[string]baselineFile, len(dirty)), storeDir: storeDir}
	for path := range dirty {
		absPath := filepath.Join(dir, filepath.FromSlash(path))
		hash, regular, err := fileHash(absPath)
		entry := baselineFile{regular: regular, sens: isSensitivePath(path)}
		if err != nil {
			entry.hash = "error:" + err.Error()
			base.files[path] = entry
			continue
		}
		entry.hash = hash
		if regular && !entry.sens && base.storeBytes < maxBaselineStoreBytes {
			if copyPath, size := copyBaselineFile(storeDir, path, absPath); copyPath != "" {
				entry.copyPath = copyPath
				base.storeBytes += size
			}
		}
		base.files[path] = entry
	}
	return base, nil
}

func copyBaselineFile(storeDir, relPath, absPath string) (string, int64) {
	info, err := os.Stat(absPath)
	if err != nil || info.Size() > maxBaselineFileBytes {
		return "", 0
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return "", 0
	}
	name := sha256.Sum256([]byte(relPath))
	target := filepath.Join(storeDir, hex.EncodeToString(name[:]))
	if err := os.WriteFile(target, data, 0o600); err != nil {
		return "", 0
	}
	return target, int64(len(data))
}

// collectRunChanges 比较完成态与基线，返回本次任务的文件差异（含新文件）。
// 第三个返回值非空表示存在不确定状态（仍保留可用的 stats 与 diff）。
func collectRunChanges(ctx context.Context, cfg *config.Config, dir string, base *Baseline) ([]FileStat, string, error) {
	if base == nil {
		return nil, "", errors.New("uncertain: no baseline")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", fmt.Errorf("uncertain: invalid directory: %w", err)
	}
	dirty, err := dirtyFiles(ctx, cfg, dir)
	if err != nil {
		return nil, "", fmt.Errorf("uncertain: git unavailable: %w", err)
	}
	var warnings []error
	if head, err := headCommit(ctx, cfg, dir); err != nil {
		warnings = append(warnings, errors.New("uncertain: HEAD unreadable"))
	} else if head != base.Head {
		warnings = append(warnings, errors.New("warning: HEAD changed during run"))
	}

	changed := make([]string, 0)
	for path := range dirty {
		if _, ok := base.files[path]; !ok {
			changed = append(changed, path) // 基线时干净，本次任务改动
		}
	}
	for path, entry := range base.files {
		if _, stillDirty := dirty[path]; !stillDirty {
			changed = append(changed, path) // 原有脏文件被还原或删除
			continue
		}
		hash, _, err := fileHash(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil || hash != entry.hash {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	if len(changed) > maxChangeFiles {
		warnings = append(warnings, fmt.Errorf("warning: %d changed files, only first %d reported", len(changed), maxChangeFiles))
		changed = changed[:maxChangeFiles]
	}

	stats := make([]FileStat, 0, len(changed))
	var diffText strings.Builder
	for _, path := range changed {
		entry, wasDirty := base.files[path]
		absPath := filepath.Join(dir, filepath.FromSlash(path))
		_, statErr := os.Lstat(absPath)
		existsNow := statErr == nil
		if isSensitivePath(path) || entry.sens {
			warnings = append(warnings, fmt.Errorf("warning: sensitive path content omitted: %s", path))
			stats = append(stats, FileStat{Path: path})
			continue
		}
		if strings.HasPrefix(entry.hash, "error:") {
			warnings = append(warnings, fmt.Errorf("uncertain: baseline unreadable for %s", path))
			stats = append(stats, FileStat{Path: path})
			continue
		}
		var added, removed int
		var diff string
		switch {
		case entry.copyPath != "":
			after := absPath
			if !existsNow {
				after = os.DevNull
			}
			added, removed, diff = diffAgainst(ctx, cfg, entry.copyPath, after, path)
		case !wasDirty:
			// 基线时干净：已跟踪文件与 HEAD 比较；新未跟踪文件与空文件比较。
			added, removed, diff = diffAgainstHead(ctx, cfg, dir, path)
			if diff == "" && existsNow {
				added, removed, diff = diffAgainst(ctx, cfg, os.DevNull, absPath, path)
			}
		case !existsNow:
			stats = append(stats, FileStat{Path: path})
			continue
		default:
			// 基线时为脏文件但未保留副本（超大文件）：无法精确比较，明确告警。
			warnings = append(warnings, fmt.Errorf("uncertain: baseline content unavailable for %s", path))
			stats = append(stats, FileStat{Path: path})
			continue
		}
		stats = append(stats, FileStat{Path: path, Added: added, Removed: removed})
		if diff != "" {
			diffText.WriteString(diff)
			diffText.WriteString("\n")
		}
	}
	result := diffText.String()
	if len(result) > maxChangeDiffChars {
		result = result[:maxChangeDiffChars] + "\n...[diff truncated]...\n"
	}
	return stats, result, errors.Join(warnings...)
}

func noIndexEnv(cfg *config.Config) []string {
	return append(gitEnv(cfg), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
}

func diffAgainst(ctx context.Context, cfg *config.Config, before, after, relPath string) (int, int, string) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	numCmd := exec.CommandContext(runCtx, "git", "diff", "--no-index", "--numstat", "--", before, after)
	numCmd.Env = noIndexEnv(cfg)
	numOut, _ := numCmd.Output()
	added, removed := parseNumStat(numOut)
	diffCmd := exec.CommandContext(runCtx, "git", "diff", "--no-index", "--no-color", "--unified=1", "--", before, after)
	diffCmd.Env = noIndexEnv(cfg)
	diffOut, _ := diffCmd.Output()
	return added, removed, unifiedDiff(string(diffOut), relPath)
}

func diffAgainstHead(ctx context.Context, cfg *config.Config, dir, relPath string) (int, int, string) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	numCmd := exec.CommandContext(runCtx, "git", "diff", "HEAD", "--numstat", "--", relPath)
	numCmd.Dir = dir
	numCmd.Env = gitEnv(cfg)
	numOut, _ := numCmd.Output()
	added, removed := parseNumStat(numOut)
	diffCmd := exec.CommandContext(runCtx, "git", "diff", "HEAD", "--no-color", "--unified=1", "--", relPath)
	diffCmd.Dir = dir
	diffCmd.Env = gitEnv(cfg)
	diffOut, _ := diffCmd.Output()
	return added, removed, string(diffOut)
}

func parseNumStat(out []byte) (int, int) {
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		added, _ := strconv.Atoi(parts[0])
		removed, _ := strconv.Atoi(parts[1])
		return added, removed
	}
	return 0, 0
}

// unifiedDiff 去掉 git 输出中的临时路径头，改为仓库相对路径。
func unifiedDiff(raw, relPath string) string {
	idx := strings.Index(raw, "@@")
	if idx < 0 {
		return ""
	}
	return fmt.Sprintf("--- a/%s\n+++ b/%s\n%s", relPath, relPath, raw[idx:])
}

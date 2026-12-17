package workspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

const (
	maxReadBytesDefault = 24000
	maxDiffBytesDefault = 24000
	maxRGMatches        = 80
	maxGlobMatches      = 200
)

type ReadOp struct {
	Op        string `json:"op"`
	Path      string `json:"path,omitempty"`
	Pattern   string `json:"pattern,omitempty"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	MaxBytes  int    `json:"max_bytes,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Staged    bool   `json:"staged,omitempty"`
	Ref       string `json:"ref,omitempty"`
}

type ReadRequest struct {
	Project string   `json:"project,omitempty"`
	Ops     []ReadOp `json:"ops"`
}

type ReadResultItem struct {
	Op    string `json:"op"`
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

type EditOp struct {
	Op             string `json:"op"`
	Path           string `json:"path"`
	OldText        string `json:"old_text,omitempty"`
	NewText        string `json:"new_text,omitempty"`
	Content        string `json:"content,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	ReplaceAll     bool   `json:"replace_all,omitempty"`
}

type EditRequest struct {
	Project string   `json:"project"`
	Edits   []EditOp `json:"edits"`
}

type EditApplied struct {
	Path         string `json:"path"`
	Op           string `json:"op"`
	SHA256       string `json:"sha256,omitempty"`
	BytesWritten int    `json:"bytes_written,omitempty"`
	Replacements int    `json:"replacements,omitempty"`
}

type Service struct {
	writes sync.Mutex
	cfg    *config.Config
}

func NewService(cfg *config.Config) *Service {
	return &Service{cfg: cfg}
}

func (svc *Service) BatchRead(ctx context.Context, req ReadRequest) map[string]any {
	if len(req.Ops) == 0 {
		req.Ops = []ReadOp{{Op: "projects"}}
	}
	if len(req.Ops) > 64 {
		return map[string]any{"error": "batch exceeds 64 operations"}
	}
	slots := make(chan struct{}, 4)
	results := make([]ReadResultItem, len(req.Ops))
	var wg sync.WaitGroup
	for idx, op := range req.Ops {
		slots <- struct{}{}
		wg.Add(1)
		go func(i int, item ReadOp) {
			defer wg.Done()
			defer func() { <-slots }()
			results[i] = svc.execReadOp(ctx, req.Project, item)
		}(idx, op)
	}
	wg.Wait()
	return map[string]any{
		"project": req.Project,
		"results": results,
	}
}

func (svc *Service) execReadOp(ctx context.Context, project string, op ReadOp) ReadResultItem {
	switch op.Op {
	case "projects":
		return ReadResultItem{
			Op: op.Op,
			OK: true,
			Data: map[string]any{
				"default_project": svc.cfg.DefaultProject,
				"projects":        svc.cfg.Projects,
				"ssh_hosts":       svc.cfg.SSHHosts,
			},
		}
	case "read":
		resolved, err := svc.cfg.ResolveProjectPath(project, op.Path)
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		data, err := readFileSlice(resolved, op.StartLine, op.EndLine, op.MaxBytes)
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		return ReadResultItem{Op: op.Op, OK: true, Data: data}
	case "glob":
		baseDir, err := svc.cfg.ResolveProjectPath(project, op.Path)
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		matches, truncated, err := globFiles(baseDir, op.Pattern, op.Limit)
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		return ReadResultItem{
			Op: op.Op,
			OK: true,
			Data: map[string]any{
				"files":     matches,
				"count":     len(matches),
				"truncated": truncated,
			},
		}
	case "rg":
		baseDir, err := svc.cfg.ResolveProjectPath(project, op.Path)
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		if strings.TrimSpace(op.Pattern) == "" {
			return ReadResultItem{Op: op.Op, OK: false, Error: "rg requires pattern"}
		}
		data, err := svc.runRG(ctx, baseDir, op.Pattern, op.Limit)
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		return ReadResultItem{Op: op.Op, OK: true, Data: data}
	case "git_status":
		projDir, err := svc.cfg.ResolveProjectPath(project, "")
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		out, err := svc.runGit(ctx, projDir, "status", "--porcelain=v1", "-b")
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		return ReadResultItem{Op: op.Op, OK: true, Data: map[string]any{"status": strings.TrimSpace(out)}}
	case "git_diff":
		projDir, err := svc.cfg.ResolveProjectPath(project, "")
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		args := []string{"diff"}
		if op.Staged {
			args = append(args, "--cached")
		}
		if op.Ref != "" {
			if strings.HasPrefix(op.Ref, "-") {
				return ReadResultItem{Op: op.Op, Error: "invalid git ref"}
			}
			args = append(args, op.Ref)
		}
		if op.Path != "" {
			if _, err := svc.cfg.ResolveProjectPath(project, op.Path); err != nil {
				return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
			}
			args = append(args, "--", op.Path)
		}
		out, err := svc.runGit(ctx, projDir, args...)
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		limit := op.MaxBytes
		if limit <= 0 {
			limit = maxDiffBytesDefault
		}
		truncated := false
		if len(out) > limit {
			out = out[:limit]
			truncated = true
		}
		return ReadResultItem{Op: op.Op, OK: true, Data: map[string]any{"diff": out, "truncated": truncated}}
	case "git_log":
		projDir, err := svc.cfg.ResolveProjectPath(project, "")
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		limit := op.Limit
		if limit <= 0 || limit > 50 {
			limit = 10
		}
		out, err := svc.runGit(ctx, projDir, "log", fmt.Sprintf("-n%d", limit), "--oneline", "--decorate")
		if err != nil {
			return ReadResultItem{Op: op.Op, OK: false, Error: err.Error()}
		}
		return ReadResultItem{Op: op.Op, OK: true, Data: map[string]any{"log": strings.TrimSpace(out)}}
	default:
		return ReadResultItem{Op: op.Op, OK: false, Error: fmt.Sprintf("unsupported op %q", op.Op)}
	}
}

func (svc *Service) ApplyEdits(req EditRequest) (map[string]any, error) {
	svc.writes.Lock()
	defer svc.writes.Unlock()
	if len(req.Edits) == 0 {
		return nil, errors.New("edits must be non-empty")
	}
	applied := make([]EditApplied, 0, len(req.Edits))
	for idx, edit := range req.Edits {
		resolved, err := svc.cfg.ResolveProjectPath(req.Project, edit.Path)
		if err != nil {
			return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: %w", idx, edit.Path, err)
		}
		switch edit.Op {
		case "replace":
			if edit.OldText == "" {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: old_text required", idx, edit.Path)
			}
			raw, err := readRegular(resolved)
			if err != nil {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] read %s: %w", idx, edit.Path, err)
			}
			if edit.ExpectedSHA256 != "" && sha256Hex(raw) != edit.ExpectedSHA256 {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: sha256 mismatch (file changed)", idx, edit.Path)
			}
			text := string(raw)
			count := strings.Count(text, edit.OldText)
			if count == 0 {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: old_text not found", idx, edit.Path)
			}
			if count > 1 && !edit.ReplaceAll {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: old_text matched %d times; narrow context or set replace_all=true", idx, edit.Path, count)
			}
			var updated string
			replacements := 1
			if edit.ReplaceAll {
				updated = strings.ReplaceAll(text, edit.OldText, edit.NewText)
				replacements = count
			} else {
				updated = strings.Replace(text, edit.OldText, edit.NewText, 1)
			}
			info, _ := os.Stat(resolved)
			perm := fs.FileMode(0o644)
			if info != nil {
				perm = info.Mode().Perm()
			}
			if err := atomicWriteFile(resolved, []byte(updated), perm); err != nil {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] write %s: %w", idx, edit.Path, err)
			}
			applied = append(applied, EditApplied{
				Path:         edit.Path,
				Op:           "replace",
				SHA256:       sha256Hex([]byte(updated)),
				BytesWritten: len(updated),
				Replacements: replacements,
			})
		case "write":
			if edit.ExpectedSHA256 != "" {
				raw, err := readRegular(resolved)
				if err != nil {
					return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: expected existing file for sha256 guard", idx, edit.Path)
				}
				if sha256Hex(raw) != edit.ExpectedSHA256 {
					return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: sha256 mismatch", idx, edit.Path)
				}
			}
			if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] mkdir %s: %w", idx, edit.Path, err)
			}
			data := []byte(edit.Content)
			perm := fs.FileMode(0644)
			if info, err := os.Stat(resolved); err == nil {
				perm = info.Mode().Perm()
			}
			if err := atomicWriteFile(resolved, data, perm); err != nil {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] write %s: %w", idx, edit.Path, err)
			}
			applied = append(applied, EditApplied{
				Path:         edit.Path,
				Op:           "write",
				SHA256:       sha256Hex(data),
				BytesWritten: len(data),
			})
		case "delete":
			if edit.ExpectedSHA256 != "" {
				raw, err := readRegular(resolved)
				if err != nil {
					return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: %w", idx, edit.Path, err)
				}
				if sha256Hex(raw) != edit.ExpectedSHA256 {
					return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] %s: sha256 mismatch", idx, edit.Path)
				}
			}
			if err := os.Remove(resolved); err != nil {
				return map[string]any{"applied": applied}, fmt.Errorf("edit[%d] delete %s: %w", idx, edit.Path, err)
			}
			applied = append(applied, EditApplied{Path: edit.Path, Op: "delete"})
		default:
			return map[string]any{"applied": applied}, fmt.Errorf("edit[%d]: unsupported op %q", idx, edit.Op)
		}
	}
	return map[string]any{"applied": applied}, nil
}

func readRegular(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 16<<20 {
		return nil, errors.New("expected regular file up to 16 MiB")
	}
	return os.ReadFile(path)
}
func readFileSlice(path string, startLine, endLine, maxBytes int) (map[string]any, error) {
	raw, err := readRegular(path)
	if err != nil {
		return nil, err
	}
	digest := sha256Hex(raw)
	if maxBytes <= 0 {
		maxBytes = maxReadBytesDefault
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lines := make([]string, 0, 128)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	totalLines := len(lines)
	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine > totalLines {
		endLine = totalLines
	}
	if startLine > totalLines {
		return map[string]any{
			"sha256":      digest,
			"total_lines": totalLines,
			"content":     "",
			"truncated":   false,
		}, nil
	}
	var out strings.Builder
	truncated := false
	actualEnd := startLine - 1
	for lineNo := startLine; lineNo <= endLine; lineNo++ {
		formatted := fmt.Sprintf("%d: %s\n", lineNo, lines[lineNo-1])
		if out.Len()+len(formatted) > maxBytes {
			truncated = true
			break
		}
		out.WriteString(formatted)
		actualEnd = lineNo
	}
	return map[string]any{
		"sha256":      digest,
		"total_lines": totalLines,
		"start_line":  startLine,
		"end_line":    actualEnd,
		"truncated":   truncated,
		"content":     out.String(),
	}, nil
}

func globFiles(baseDir, pattern string, limit int) ([]string, bool, error) {
	if limit <= 0 || limit > maxGlobMatches {
		limit = maxGlobMatches
	}
	matches := make([]string, 0, 32)
	truncated := false
	skipDirs := map[string]bool{".git": true, "node_modules": true, ".venv": true, "target": true, ".next": true, "dist": true}
	err := filepath.WalkDir(baseDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if path != baseDir && skipDirs[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(baseDir, path)
		if err != nil {
			return nil
		}
		if pattern != "" {
			ok, _ := filepath.Match(pattern, entry.Name())
			if !ok {
				ok, _ = filepath.Match(pattern, rel)
			}
			if !ok {
				return nil
			}
		}
		if len(matches) >= limit {
			truncated = true
			return fs.SkipAll
		}
		matches = append(matches, rel)
		return nil
	})
	return matches, truncated, err
}

func (svc *Service) runRG(ctx context.Context, baseDir, pattern string, limit int) (map[string]any, error) {
	if limit <= 0 || limit > maxRGMatches {
		limit = maxRGMatches
	}
	runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "rg", "-n", "--no-heading", "--color=never", "--max-count=10", "--", pattern, baseDir)
	cmd.Env = svc.cfg.SubprocessEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return map[string]any{"matches": []string{}, "count": 0, "truncated": false}, nil
		}
		return nil, fmt.Errorf("rg failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	results := make([]string, 0, min(len(lines), limit))
	truncated := false
	for _, line := range lines {
		if line == "" {
			continue
		}
		trimmed := strings.TrimPrefix(line, baseDir+string(filepath.Separator))
		if len(trimmed) > 260 {
			trimmed = trimmed[:260] + "..."
		}
		if len(results) >= limit {
			truncated = true
			break
		}
		results = append(results, trimmed)
	}
	return map[string]any{"matches": results, "count": len(results), "truncated": truncated}, nil
}

func (svc *Service) runGit(ctx context.Context, dir string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = dir
	cmd.Env = svc.cfg.SubprocessEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func atomicWriteFile(path string, data []byte, perm fs.FileMode) error {
	tmp := fmt.Sprintf("%s.amtmp.%d", path, time.Now().UnixNano())
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

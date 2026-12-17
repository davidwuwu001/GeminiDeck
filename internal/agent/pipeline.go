package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

const (
	maxVerifyRetries     = 2
	maxVerifyOutputChars = 4000
	defaultVerifyTimeout = 120 * time.Second
)

// VerifyResult 记录任务完成后的自动验收命令执行结果。
type VerifyResult struct {
	Command    string `json:"command"`
	Passed     bool   `json:"passed"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Output     string `json:"output,omitempty"`
	Attempts   int    `json:"attempts"`
}

// RunTimings 记录单个子代理任务各阶段耗时（毫秒），便于定位瓶颈。
type RunTimings struct {
	QueueMS      int64 `json:"queue_ms,omitempty"`
	WorktreeMS   int64 `json:"worktree_ms,omitempty"`
	ACPAcquireMS int64 `json:"acp_acquire_ms,omitempty"`
	TTFTMS       int64 `json:"ttft_ms,omitempty"`
	ExecMS       int64 `json:"exec_ms,omitempty"`
	VerifyMS     int64 `json:"verify_ms,omitempty"`
	DiffMS       int64 `json:"diff_ms,omitempty"`
}

func (t RunTimings) hasAny() bool {
	return t.QueueMS > 0 || t.WorktreeMS > 0 || t.ACPAcquireMS > 0 || t.TTFTMS > 0 || t.ExecMS > 0 || t.VerifyMS > 0 || t.DiffMS > 0
}

// validateDAG 校验同批次任务的 id 与 depends_on 是否合法且无环。
func validateDAG(tasks []TaskSpec) error {
	idToIdx := make(map[string]int, len(tasks))
	for i, spec := range tasks {
		id := strings.TrimSpace(spec.ID)
		if id == "" {
			continue
		}
		if _, dup := idToIdx[id]; dup {
			return fmt.Errorf("duplicate task id %q", id)
		}
		idToIdx[id] = i
	}
	adj := make(map[int][]int, len(tasks))
	for i, spec := range tasks {
		for _, dep := range spec.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" {
				continue
			}
			depIdx, ok := idToIdx[dep]
			if !ok {
				return fmt.Errorf("task[%d] depends on unknown task id %q", i, dep)
			}
			if depIdx == i {
				return fmt.Errorf("task %q cannot depend on itself", dep)
			}
			adj[i] = append(adj[i], depIdx)
		}
	}
	// 0 = unvisited, 1 = visiting, 2 = visited
	state := make([]int, len(tasks))
	var dfs func(u int) error
	dfs = func(u int) error {
		state[u] = 1
		for _, v := range adj[u] {
			if state[v] == 1 {
				return fmt.Errorf("dependency cycle detected involving task[%d]", u)
			}
			if state[v] == 0 {
				if err := dfs(v); err != nil {
					return err
				}
			}
		}
		state[u] = 2
		return nil
	}
	for i := range tasks {
		if state[i] == 0 {
			if err := dfs(i); err != nil {
				return err
			}
		}
	}
	return nil
}

func runVerifyCommand(ctx context.Context, cfg *config.Config, cwd, command string) *VerifyResult {
	start := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, defaultVerifyTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command)
	cmd.Dir = cwd
	cmd.Env = cfg.SubprocessEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	err := cmd.Run()
	dur := time.Since(start).Milliseconds()
	out := strings.TrimSpace(buf.String())
	if len(out) > maxVerifyOutputChars {
		head := maxVerifyOutputChars / 3
		tail := maxVerifyOutputChars - head
		out = out[:head] + "\n...[truncated]...\n" + out[len(out)-tail:]
	}

	res := &VerifyResult{
		Command:    command,
		DurationMS: dur,
		Output:     out,
		Attempts:   1,
	}
	if err == nil {
		res.Passed = true
		res.ExitCode = 0
		return res
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
	} else {
		res.ExitCode = -1
		if res.Output == "" {
			res.Output = err.Error()
		}
	}
	return res
}

func buildRetryPrompt(verifyCmd string, res *VerifyResult, attempt int) string {
	return fmt.Sprintf(
		"Automatic verification failed (attempt %d).\nCommand: %s\nExit code: %d\nOutput:\n%s\n\nPlease fix the root cause in the workspace so this verification command passes, then briefly explain the fix.",
		attempt, verifyCmd, res.ExitCode, res.Output,
	)
}

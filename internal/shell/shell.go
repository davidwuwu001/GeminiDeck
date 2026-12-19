package shell

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/david0077/agentmesh/internal/config"
)

const (
	defaultTimeoutSecs = 30
	maxTimeoutSecs     = 600
	maxOutputChars     = 12000
	// maxStreamBytes 限制单个输出流在内存中的保留量，超出部分只保留首尾。
	maxStreamBytes = 2 << 20
	// maxRunningJobs 限制同时运行的作业数，防止积压拖垮本机。
	maxRunningJobs = 16
	// maxStoredJobs 限制内存中保留的作业数。
	maxStoredJobs = 64
	jobTTL        = 30 * time.Minute
)

var ansiRegexp = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

type Request struct {
	Action      string `json:"action,omitempty"`
	Project     string `json:"project,omitempty"`
	Command     string `json:"command,omitempty"`
	Host        string `json:"host,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	TimeoutSecs int    `json:"timeout_secs,omitempty"`
	WaitSecs    int    `json:"wait_secs,omitempty"`
	JobID       string `json:"job_id,omitempty"`
}

type jobState struct {
	ID        string
	Host      string
	Command   string
	StartedAt time.Time
	DoneAt    time.Time
	Status    string
	ExitCode  int
	Stdout    cappedWriter
	Stderr    cappedWriter
	Cancel    context.CancelFunc
	DoneCh    chan struct{}
	mu        sync.Mutex
}

type Runner struct {
	cfg        *config.Config
	sshCtrlDir string
	mu         sync.Mutex
	jobs       map[string]*jobState
	approver   CommandApprover
	audits     []AuditEntry
}

func NewRunner(cfg *config.Config) *Runner {
	ctrlDir := filepath.Join(cfg.StateDir, "ssh-mux")
	_ = os.MkdirAll(ctrlDir, 0o700)
	return &Runner{
		cfg:        cfg,
		sshCtrlDir: ctrlDir,
		jobs:       make(map[string]*jobState),
	}
}

func (r *Runner) Execute(ctx context.Context, req Request) (map[string]any, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		if req.JobID != "" {
			action = "poll"
		} else {
			action = "run"
		}
	}

	switch action {
	case "poll":
		return r.pollJob(ctx, req.JobID, req.WaitSecs)
	case "cancel":
		return r.cancelJob(req.JobID)
	case "run":
		return r.startAndWait(ctx, req)
	default:
		return nil, fmt.Errorf("unsupported shell action %q", action)
	}
}

func (r *Runner) startAndWait(ctx context.Context, req Request) (map[string]any, error) {
	if strings.TrimSpace(req.Command) == "" {
		return nil, errors.New("command is required")
	}
	if err := checkCommandSafety(req.Command); err != nil {
		r.recordAudit(AuditEntry{
			Source:   "shell_exec",
			Command:  req.Command,
			Cwd:      req.Cwd,
			Decision: "deny",
			Rule:     "safety_guard",
			Status:   "blocked",
			ExitCode: -1,
		})
		return nil, err
	}
	decision, ruleName := r.EvaluatePolicy(req.Command)
	switch decision {
	case "deny":
		r.recordAudit(AuditEntry{
			Source:   "shell_exec",
			Command:  req.Command,
			Cwd:      req.Cwd,
			Decision: "deny",
			Rule:     ruleName,
			Status:   "blocked",
			ExitCode: -1,
		})
		return nil, fmt.Errorf("command blocked by host policy (%s)", ruleName)
	case "ask":
		r.mu.Lock()
		approver := r.approver
		r.mu.Unlock()
		if approver == nil {
			r.recordAudit(AuditEntry{
				Source:   "shell_exec",
				Command:  req.Command,
				Cwd:      req.Cwd,
				Decision: "ask",
				Rule:     ruleName,
				Status:   "approval_unavailable",
				ExitCode: -1,
			})
			return nil, fmt.Errorf("command requires interactive approval (%s), open AgentMesh app to approve", ruleName)
		}
		allowed, reason := approver(ctx, req.Command, req.Cwd, ruleName)
		if !allowed {
			r.recordAudit(AuditEntry{
				Source:   "shell_exec",
				Command:  req.Command,
				Cwd:      req.Cwd,
				Decision: "ask",
				Rule:     ruleName,
				Status:   "denied:" + reason,
				ExitCode: -1,
			})
			return nil, fmt.Errorf("command approval denied (%s: %s)", ruleName, reason)
		}
	}
	r.recordAudit(AuditEntry{
		Source:   "shell_exec",
		Command:  req.Command,
		Cwd:      req.Cwd,
		Decision: decision,
		Rule:     ruleName,
		Status:   "executed",
		ExitCode: 0,
	})
	timeoutSecs := req.TimeoutSecs
	if timeoutSecs <= 0 {
		timeoutSecs = defaultTimeoutSecs
	}
	if timeoutSecs > maxTimeoutSecs {
		timeoutSecs = maxTimeoutSecs
	}
	waitSecs := req.WaitSecs
	if waitSecs <= 0 {
		waitSecs = min(timeoutSecs, 30)
	}

	var cmd *exec.Cmd
	runCtx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSecs)*time.Second)

	if strings.TrimSpace(req.Host) != "" {
		if !r.cfg.IsAllowedSSHHost(req.Host) {
			cancel()
			return nil, fmt.Errorf("ssh host %q is not in allowlist %v", req.Host, r.cfg.SSHHosts)
		}
		remoteCmd := req.Command
		if req.Cwd != "" {
			remoteCmd = fmt.Sprintf("cd %s && %s", shellQuote(req.Cwd), req.Command)
		}
		ctrlPath := filepath.Join(r.sshCtrlDir, "%C")
		cmd = exec.CommandContext(runCtx, "/usr/bin/ssh",
			"-o", "BatchMode=yes",
			"-o", "ConnectTimeout=8",
			"-o", "ControlMaster=auto",
			"-o", "ControlPersist=600",
			"-o", "ControlPath="+ctrlPath,
			req.Host,
			remoteCmd,
		)
		cmd.Env = r.cfg.SubprocessEnv()
		// SSH 复用：只终止本地 ssh 客户端进程，不按进程组杀，避免误杀 ControlMaster 常驻进程。
		cmd.WaitDelay = time.Second
	} else {
		workDir, err := r.cfg.ResolveProjectPath(req.Project, req.Cwd)
		if err != nil {
			cancel()
			return nil, err
		}
		cmd = exec.CommandContext(runCtx, "/bin/sh", "-c", req.Command)
		cmd.Dir = workDir
		cmd.Env = r.cfg.SubprocessEnv()
		// 本地命令放入独立进程组，超时或取消时整组清理，避免后台子进程残留。
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error {
			err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			if err == syscall.ESRCH {
				return os.ErrProcessDone
			}
			return err
		}
		// 子进程的后代若仍持有管道，Wait 最多再等 1 秒，不阻塞作业收尾。
		cmd.WaitDelay = time.Second
	}

	job := &jobState{
		ID:        "job_" + randomID(),
		Host:      req.Host,
		Command:   req.Command,
		StartedAt: time.Now(),
		Status:    "running",
		Cancel:    cancel,
		DoneCh:    make(chan struct{}),
	}
	job.Stdout.limit = maxStreamBytes
	job.Stderr.limit = maxStreamBytes / 2
	cmd.Stdout = &job.Stdout
	cmd.Stderr = &job.Stderr

	// 先登记再启动，保证并发提交时运行上限判断准确。
	r.mu.Lock()
	if r.runningJobsLocked() >= maxRunningJobs {
		r.mu.Unlock()
		cancel()
		return nil, fmt.Errorf("too many running jobs (max %d), poll or cancel existing jobs first", maxRunningJobs)
	}
	r.jobs[job.ID] = job
	r.mu.Unlock()

	if err := cmd.Start(); err != nil {
		r.removeJob(job.ID)
		cancel()
		return nil, fmt.Errorf("start command: %w", err)
	}

	go func() {
		err := cmd.Wait()
		defer cancel()
		job.mu.Lock()
		job.DoneAt = time.Now()
		if err == nil {
			job.Status = "completed"
			job.ExitCode = 0
		} else {
			var exitErr *exec.ExitError
			if runCtx.Err() == nil && errors.As(err, &exitErr) {
				job.ExitCode = exitErr.ExitCode()
				job.Status = "failed"
			} else if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				job.ExitCode = -1
				job.Status = "timed_out"
			} else {
				job.ExitCode = -1
				job.Status = "cancelled"
			}
		}
		job.mu.Unlock()
		r.pruneOldJobs()
		close(job.DoneCh)
	}()

	timer := time.NewTimer(time.Duration(waitSecs) * time.Second)
	defer timer.Stop()
	select {
	case <-job.DoneCh:
	case <-timer.C:
	case <-ctx.Done():
	}
	return formatJobResult(job), nil
}

func (r *Runner) pollJob(ctx context.Context, jobID string, waitSecs int) (map[string]any, error) {
	r.mu.Lock()
	job, ok := r.jobs[jobID]
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown job_id %q", jobID)
	}
	if waitSecs > 0 {
		if waitSecs > 45 {
			waitSecs = 45
		}
		timer := time.NewTimer(time.Duration(waitSecs) * time.Second)
		defer timer.Stop()
		select {
		case <-job.DoneCh:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	return formatJobResult(job), nil
}

func (r *Runner) cancelJob(jobID string) (map[string]any, error) {
	r.mu.Lock()
	job, ok := r.jobs[jobID]
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown job_id %q", jobID)
	}
	job.Cancel()
	select {
	case <-job.DoneCh:
	case <-time.After(2 * time.Second):
	}
	return formatJobResult(job), nil
}

func (r *Runner) pruneOldJobsLocked() {
	cutoff := time.Now().Add(-jobTTL)
	var oldestID string
	var oldestAt time.Time
	for id, job := range r.jobs {
		job.mu.Lock()
		done := job.Status != "running" && !job.DoneAt.IsZero()
		expired := done && job.DoneAt.Before(cutoff)
		if done && (oldestID == "" || job.DoneAt.Before(oldestAt)) {
			oldestID, oldestAt = id, job.DoneAt
		}
		job.mu.Unlock()
		if expired {
			delete(r.jobs, id)
			oldestID = ""
		}
	}
	if len(r.jobs) <= maxStoredJobs {
		return
	}
	// 超过上限时淘汰最早结束的作业，正在运行的作业不会被淘汰。
	if oldestID != "" {
		delete(r.jobs, oldestID)
	}
}

func (r *Runner) runningJobsLocked() int {
	running := 0
	for _, job := range r.jobs {
		job.mu.Lock()
		if job.Status == "running" {
			running++
		}
		job.mu.Unlock()
	}
	return running
}

func (r *Runner) removeJob(id string) {
	r.mu.Lock()
	delete(r.jobs, id)
	r.mu.Unlock()
}

func (r *Runner) pruneOldJobs() {
	r.mu.Lock()
	r.pruneOldJobsLocked()
	r.mu.Unlock()
}

func formatJobResult(job *jobState) map[string]any {
	job.mu.Lock()
	defer job.mu.Unlock()
	end := job.DoneAt
	if end.IsZero() {
		end = time.Now()
	}
	stdout, outTrunc := cleanAndClip(job.Stdout.String(), maxOutputChars)
	stderr, errTrunc := cleanAndClip(job.Stderr.String(), maxOutputChars/2)
	outCapped, errCapped := job.Stdout.capped(), job.Stderr.capped()
	resp := map[string]any{
		"status":      job.Status,
		"exit_code":   job.ExitCode,
		"duration_ms": end.Sub(job.StartedAt).Milliseconds(),
		"stdout":      stdout,
		"truncated":   outTrunc || errTrunc || outCapped || errCapped,
	}
	if stderr != "" {
		resp["stderr"] = stderr
	}
	if job.Host != "" {
		resp["host"] = job.Host
	}
	if job.Status == "running" {
		resp["job_id"] = job.ID
	}
	return resp
}

func cleanAndClip(raw string, maxChars int) (string, bool) {
	cleaned := ansiRegexp.ReplaceAllString(raw, "")
	if len(cleaned) <= maxChars {
		return strings.TrimRight(cleaned, "\n"), false
	}
	const marker = "\n...[truncated]...\n"
	headLen := maxChars / 4
	tailLen := maxChars - headLen - len(marker)
	if tailLen < 0 {
		tailLen = 0
	}
	// 按字符边界截断，避免切坏 UTF-8 多字节字符。
	clipped := clipStart(cleaned, headLen) + marker + clipEnd(cleaned, tailLen)
	return strings.TrimRight(clipped, "\n"), true
}

func clipStart(s string, maxBytes int) string {
	if maxBytes >= len(s) {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func clipEnd(s string, maxBytes int) string {
	if maxBytes >= len(s) {
		return s
	}
	cut := len(s) - maxBytes
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func randomID() string {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// cappedWriter 限制单个输出流的内存占用：前半保留开头，后半滚动保留末尾，中间丢弃并计数。
type cappedWriter struct {
	mu      sync.Mutex
	limit   int
	head    bytes.Buffer
	tail    bytes.Buffer
	dropped int64
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	total := len(p)
	if w.limit <= 0 {
		w.dropped += int64(total)
		return total, nil
	}
	half := w.limit / 2
	if w.head.Len() < half {
		n := min(len(p), half-w.head.Len())
		w.head.Write(p[:n])
		p = p[n:]
	}
	if len(p) == 0 {
		return total, nil
	}
	keep := min(len(p), half)
	over := w.tail.Len() + keep - half
	droppedChunk := int64(len(p) - keep)
	if over > 0 {
		w.dropped += int64(over) + droppedChunk
		w.tail.Reset()
		w.tail.Write(p[len(p)-keep:])
		return total, nil
	}
	w.dropped += droppedChunk
	w.tail.Write(p[len(p)-keep:])
	return total, nil
}

func (w *cappedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	head := trimInvalidUTF8End(w.head.String())
	tail := trimInvalidUTF8Start(w.tail.String())
	if w.dropped == 0 {
		return head + tail
	}
	return head + "\n...[output capped, " + strconv.FormatInt(w.dropped, 10) + " bytes dropped]...\n" + tail
}

func (w *cappedWriter) capped() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dropped > 0
}

// trimInvalidUTF8End 去掉末尾被截断的多字节字符残留。
func trimInvalidUTF8End(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			return s
		}
		s = s[:len(s)-1]
	}
	return s
}

// trimInvalidUTF8Start 去掉开头缺失首字节的多字节字符残留。
func trimInvalidUTF8Start(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			return s
		}
		s = s[1:]
	}
	return s
}

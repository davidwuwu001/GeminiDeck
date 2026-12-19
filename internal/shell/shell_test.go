package shell

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/david0077/agentmesh/internal/config"
)

func TestLocalShellSpeedAndSSHAllowlist(t *testing.T) {
	projDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.StateDir = t.TempDir()

	runner := NewRunner(cfg)
	res, err := runner.Execute(context.Background(), Request{
		Project: "test",
		Command: "echo agentmesh_ok",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res["status"] != "completed" || res["stdout"] != "agentmesh_ok" {
		t.Fatalf("unexpected shell result: %+v", res)
	}
	if ms := res["duration_ms"].(int64); ms > 200 {
		t.Fatalf("expected fast local execution, got %dms", ms)
	}

	// Anti-case: disallowed SSH host rejected
	if _, err := runner.Execute(context.Background(), Request{
		Host:    "untrusted-host",
		Command: "hostname",
	}); err == nil {
		t.Fatalf("expected disallowed ssh host to fail")
	}
}

func newTestRunner(t *testing.T) *Runner {
	t.Helper()
	projDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.StateDir = t.TempDir()
	return NewRunner(cfg)
}

func TestTimeoutKillsProcessGroup(t *testing.T) {
	runner := newTestRunner(t)
	marker := filepath.Join(t.TempDir(), "orphan")
	res, err := runner.Execute(context.Background(), Request{
		Command:     "sleep 30 & echo $! > " + marker + "; wait",
		Project:     "test",
		TimeoutSecs: 1,
		WaitSecs:    5,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res["status"] != "timed_out" {
		t.Fatalf("expected timed_out, got %+v", res)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("marker not written: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("bad pid %q", data)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("background process %d survived timeout", pid)
}

func TestRunningJobsLimit(t *testing.T) {
	runner := newTestRunner(t)
	var wg sync.WaitGroup
	for i := 0; i < maxRunningJobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = runner.Execute(context.Background(), Request{Command: "sleep 3", Project: "test", WaitSecs: 1})
		}()
	}
	// 等待全部作业登记后，第 17 个作业必须被拒绝。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		n := len(runner.jobs)
		runner.mu.Unlock()
		if n >= maxRunningJobs {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, err := runner.Execute(context.Background(), Request{Command: "echo x", Project: "test"})
	if err == nil || !strings.Contains(err.Error(), "too many running jobs") {
		t.Fatalf("expected running job limit error, got %v", err)
	}
	wg.Wait()
}

func TestRunningJobsLimitWaitsForSlots(t *testing.T) {
	runner := newTestRunner(t)
	_, err := runner.Execute(context.Background(), Request{Command: "echo ok", Project: "test"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if n := runner.runningJobsLocked(); n != 0 {
		t.Fatalf("expected no running jobs, got %d", n)
	}
}

func TestOutputCapAndTruncationMarker(t *testing.T) {
	runner := newTestRunner(t)
	res, err := runner.Execute(context.Background(), Request{
		Command: `awk 'BEGIN{for(i=0;i<200000;i++)printf "0123456789abcdef"}'`,
		Project: "test",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res["truncated"] != true {
		t.Fatalf("expected truncated=true, got %+v", res)
	}
	if out := res["stdout"].(string); !strings.Contains(out, "...[truncated]...") || len(out) > maxOutputChars+64 {
		t.Fatalf("unexpected clipped output len=%d", len(out))
	}
}

func TestCappedWriterKeepsHeadAndTail(t *testing.T) {
	writer := &cappedWriter{limit: 16}
	_, _ = writer.Write([]byte("abcdefgh"))
	_, _ = writer.Write([]byte("IJKLMNOP"))
	_, _ = writer.Write([]byte("QRSTUVWXYZ"))
	got := writer.String()
	if !strings.HasPrefix(got, "abcdefgh") || !strings.HasSuffix(got, "STUVWXYZ") {
		t.Fatalf("expected head and tail preserved, got %q", got)
	}
	if !strings.Contains(got, "bytes dropped") || !writer.capped() {
		t.Fatalf("expected dropped marker, got %q", got)
	}
}

func TestCappedWriterUTF8Boundary(t *testing.T) {
	writer := &cappedWriter{limit: 16}
	_, _ = writer.Write([]byte("中文输出测试数据样例"))
	got := writer.String()
	if !utf8.ValidString(got) {
		t.Fatalf("clipped output broke UTF-8: %q", got)
	}
}

func TestConcurrentExecuteAndPoll(t *testing.T) {
	runner := newTestRunner(t)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				_, _ = runner.Execute(context.Background(), Request{Command: "echo ok", Project: "test"})
				return
			}
			_, _ = runner.Execute(context.Background(), Request{Action: "poll", JobID: "job_missing"})
		}(i)
	}
	wg.Wait()
}

func TestStoredJobsPruned(t *testing.T) {
	runner := newTestRunner(t)
	for i := 0; i < maxStoredJobs+3; i++ {
		_, err := runner.Execute(context.Background(), Request{Command: "echo ok", Project: "test"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}
	runner.mu.Lock()
	n := len(runner.jobs)
	runner.mu.Unlock()
	if n > maxStoredJobs {
		t.Fatalf("expected at most %d stored jobs, got %d", maxStoredJobs, n)
	}
}

func TestShellSafetyGuard(t *testing.T) {
	blocked := []string{
		"rm -rf /",
		"rm -rf /*",
		"rm -r -f /",
		"rm --recursive --force ~",
		"rm -rf ~",
		"rm -fr $HOME",
		"cat ~/.local/state/agentmesh/auth-secret.json",
		"cat ~/.config/agentmesh/cloudflared.yml",
		"cat ~/.ssh/id_ed25519",
		"security find-generic-password -s agentmesh",
		"git push --force origin main",
		"git push --force-with-lease origin main",
		"git push origin +main",
		"git push -f origin master",
		"dd if=/dev/zero of=/dev/disk0",
		":(){ :|:& };:",
	}
	for _, cmd := range blocked {
		if err := checkCommandSafety(cmd); err == nil {
			t.Fatalf("expected safety guard to block %q", cmd)
		}
	}

	allowed := []string{
		"go test -race ./...",
		"rm -rf ./tmp/build-cache",
		"git status --short",
		"git push --force-with-lease origin feat/v3-p0-p1",
		"echo hello",
	}
	for _, cmd := range allowed {
		if err := checkCommandSafety(cmd); err != nil {
			t.Fatalf("expected safety guard to allow %q, got %v", cmd, err)
		}
	}
}

package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func TestIdleLease(t *testing.T) {
	pool := NewACPPool(config.DefaultConfig())
	defer pool.CloseAll()
	pool.idleAfter = 40 * time.Millisecond
	provider := config.AgentProvider{ID: "test"}
	sink := exec.Command("cat")
	pipe, err := sink.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	pool.procs["test"] = &acpProcess{stdin: pipe}
	first, release, err := pool.Acquire(provider)
	if err != nil {
		t.Fatal(err)
	}
	second, finish, err := pool.Acquire(provider)
	if err != nil || first != second {
		t.Fatal("lease didn't reuse process")
	}
	release()
	release()
	time.Sleep(80 * time.Millisecond)
	if !pool.Status()["test"] {
		t.Fatal("active process evicted")
	}
	finish()
	deadline := time.Now().Add(time.Second)
	for pool.Status()["test"] && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if first.Alive() || len(pool.Status()) != 0 {
		t.Fatal("idle process retained")
	}
}

func TestStderrRingAndExitError(t *testing.T) {
	ring := &stderrRing{}
	if _, err := ring.Write([]byte(strings.Repeat("a", stderrRingSize))); err != nil {
		t.Fatal(err)
	}
	if _, err := ring.Write([]byte("TAIL_MARK")); err != nil {
		t.Fatal(err)
	}
	got := string(ring.Bytes())
	if len(got) != stderrRingSize || !strings.HasSuffix(got, "TAIL_MARK") {
		t.Fatalf("unexpected ring buffer state: len=%d suffix=%q", len(got), got[len(got)-9:])
	}

	dir := t.TempDir()
	script := filepath.Join(dir, "fail-acp.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'boom auth failed' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := startACPProcess(config.DefaultConfig(), config.AgentProvider{
		ID:         "fail-test",
		ACPCommand: "sh",
		ACPArgs:    []string{script},
	})
	if err == nil || !strings.Contains(err.Error(), "boom auth failed") {
		t.Fatalf("expected stderr in init error, got %v", err)
	}
}

func TestWarmupAsyncIdempotentAndAcquireReuses(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "warm-acp.sh")
	startsFile := filepath.Join(dir, "starts.log")
	body := `#!/bin/sh
echo "$$" >> "$1"
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{}}' ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	pool := NewACPPool(config.DefaultConfig())
	pool.idleAfter = 2 * time.Second
	defer pool.CloseAll()

	prov := config.AgentProvider{ID: "warm-test", ACPCommand: "sh", ACPArgs: []string{script, startsFile}}
	t0 := time.Now()
	for i := 0; i < 6; i++ {
		pool.Warmup(prov)
	}
	if time.Since(t0) > 100*time.Millisecond {
		t.Fatalf("Warmup should be non-blocking, took %v", time.Since(t0))
	}
	deadline := time.Now().Add(2 * time.Second)
	for !pool.Status()["warm-test"] && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !pool.Status()["warm-test"] {
		t.Fatal("warmed process did not become ready")
	}
	proc, release, err := pool.Acquire(prov)
	if err != nil {
		t.Fatalf("Acquire after Warmup: %v", err)
	}
	defer release()
	if proc != pool.procs["warm-test"] {
		t.Fatal("Acquire did not reuse warmed process")
	}
	raw, err := os.ReadFile(startsFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(strings.Fields(string(raw))); n != 1 {
		t.Fatalf("expected exactly 1 process start across 6 Warmup + Acquire, got %d", n)
	}
}

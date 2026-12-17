package agent

import (
	"github.com/david0077/agentmesh/internal/config"
	"os/exec"
	"testing"
	"time"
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

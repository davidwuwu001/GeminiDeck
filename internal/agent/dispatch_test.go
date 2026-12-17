package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func dispatchTestManager(t *testing.T, projDir string) *Manager {
	t.Helper()
	stateDir := t.TempDir()
	fakeACP := filepath.Join(stateDir, "fake-acp.py")
	script := `#!/usr/bin/env python3
import sys, json
for line in sys.stdin:
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1}}), flush=True)
    elif method in ("session/new", "session/set_config_option"):
        result = {"sessionId": "sess_1"} if method == "session/new" else {}
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":result}), flush=True)
    elif method == "session/prompt":
        sid = msg["params"]["sessionId"]
        text = msg["params"]["prompt"][0]["text"]
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":f"ECHO:{text}"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}}), flush=True)
`
	if err := os.WriteFile(fakeACP, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake acp: %v", err)
	}
	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.SmartWaitSecs = 10
	cfg.MinWaitSecs = 1
	cfg.Agents = []config.AgentProvider{{
		ID:         "codex",
		Name:       "Fake Codex",
		Engine:     "acp",
		ACPCommand: "python3",
		ACPArgs:    []string{fakeACP},
	}}
	return NewManager(cfg)
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, strings.TrimSpace(string(out)))
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
}

func TestRunTasksBatchPrevalidationStartsNothing(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()

	_, err := mgr.RunTasks(context.Background(), RunRequest{Tasks: []TaskSpec{
		{Agent: "codex", Project: "test", Instruction: "valid"},
		{Agent: "codex", Project: "missing", Instruction: "invalid"},
	}})
	if err == nil {
		t.Fatal("expected batch validation error")
	}
	if got := len(mgr.ListSnapshots(0)); got != 0 {
		t.Fatalf("expected no runs started, got %d", got)
	}
}

func TestRunTasksRequestIDIdempotentAndConflict(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()
	tasks := []TaskSpec{{Agent: "codex", Project: "test", Instruction: "idem"}}

	first, err := mgr.RunTasks(context.Background(), RunRequest{Tasks: tasks, RequestID: "req-1", WaitSecs: 5})
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	firstID := first["runs"].([]map[string]any)[0]["run_id"].(string)
	second, err := mgr.RunTasks(context.Background(), RunRequest{Tasks: tasks, RequestID: "req-1", WaitSecs: 5})
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if got := second["runs"].([]map[string]any)[0]["run_id"].(string); got != firstID {
		t.Fatalf("expected same run %s, got %s", firstID, got)
	}
	_, err = mgr.RunTasks(context.Background(), RunRequest{Tasks: []TaskSpec{{Agent: "codex", Project: "test", Instruction: "other"}}, RequestID: "req-1"})
	if err == nil || !strings.Contains(err.Error(), "different payload") {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestRunTasksConcurrentSameRequestID(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()
	tasks := []TaskSpec{{Agent: "codex", Project: "test", Instruction: "concurrent"}}

	const callers = 6
	ids := make([]string, callers)
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := mgr.RunTasks(context.Background(), RunRequest{Tasks: tasks, RequestID: "req-conc", WaitSecs: 5})
			errs[i] = err
			if err == nil {
				ids[i] = res["runs"].([]map[string]any)[0]["run_id"].(string)
			}
		}(i)
	}
	wg.Wait()
	uniq := map[string]bool{}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: %v", i, err)
		}
		uniq[ids[i]] = true
	}
	if len(uniq) != 1 {
		t.Fatalf("expected one run for same request_id, got %v", uniq)
	}
	if got := len(mgr.ListSnapshots(0)); got != 1 {
		t.Fatalf("expected 1 run total, got %d", got)
	}
}

func TestRunTasksAsyncReturnsImmediatelyAndDiffCache(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()

	start := time.Now()
	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks:     []TaskSpec{{Agent: "codex", Project: "test", Instruction: "async"}},
		RequestID: "req-async",
		Async:     true,
	})
	if err != nil {
		t.Fatalf("async: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("async dispatch blocked for %v", time.Since(start))
	}
	runID := res["runs"].([]map[string]any)[0]["run_id"].(string)
	rec, ok := mgr.getRun(runID)
	if !ok {
		t.Fatal("run not registered")
	}
	select {
	case <-rec.doneCh:
	case <-time.After(15 * time.Second):
		t.Fatal("run did not finish")
	}
	diff, err := mgr.Manage(context.Background(), ManageRequest{Action: "diff", RunID: runID})
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if diff["change_scope"] == "" {
		t.Fatalf("expected change_scope, got %+v", diff)
	}
	summary := mgr.summarizeRun(rec)
	if _, ok := summary["change_scope"]; !ok {
		t.Fatalf("summary missing change_scope: %+v", summary)
	}
	if _, ok := summary["request_id"]; !ok {
		t.Fatalf("summary missing request_id: %+v", summary)
	}
}

func TestRecoverPersistedRunsMarksInterruptedWithoutReplay(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	stateDir := t.TempDir()
	runsDir := filepath.Join(stateDir, "runs")
	if err := os.MkdirAll(runsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	persist := func(v any, name string) {
		t.Helper()
		raw, _ := json.Marshal(v)
		if err := os.WriteFile(filepath.Join(runsDir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	persist(map[string]any{"run_id": "run_old", "agent": "codex", "project": "test", "cwd": projDir, "instruction": "x", "status": "running", "started_at": time.Now().Add(-time.Hour).UTC()}, "run-run_old.json")
	persist(map[string]any{"run_id": "run_done", "agent": "codex", "project": "test", "cwd": projDir, "instruction": "y", "status": "completed", "started_at": time.Now().Add(-time.Hour).UTC()}, "run-run_done.json")
	persist(requestRecord{RequestID: "req-old", Payload: requestPayload(RunRequest{Tasks: []TaskSpec{{Agent: "codex", Project: "test", Instruction: "old"}}}), RunIDs: []string{"run_done"}, CreatedAt: time.Now()}, "req-"+strings.Repeat("0", 64)+".json")

	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()
	// dispatchTestManager 使用独立 StateDir；直接把持久化目录接入以验证恢复逻辑。
	mgr.runsDir = runsDir
	mgr.recoverPersistedRuns()
	old, ok := mgr.getRun("run_old")
	if !ok || old.Status != "interrupted" {
		t.Fatalf("expected interrupted, got %+v", old)
	}
	if old.ChangeScope != "uncertain" {
		t.Fatalf("expected uncertain scope, got %q", old.ChangeScope)
	}
	done, _ := mgr.getRun("run_done")
	if done.Status != "completed" {
		t.Fatalf("completed run altered: %s", done.Status)
	}
	raw, err := os.ReadFile(filepath.Join(runsDir, "run-run_old.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "interrupted") {
		t.Fatalf("interrupted state not persisted: %s", raw)
	}
	// 重启后相同 request_id 不得重放：返回原 run 而非新建。
	res, err := mgr.RunTasks(context.Background(), RunRequest{Tasks: []TaskSpec{{Agent: "codex", Project: "test", Instruction: "old"}}, RequestID: "req-old", WaitSecs: 1})
	if err != nil {
		t.Fatalf("replay after restart: %v", err)
	}
	if got := res["runs"].([]map[string]any)[0]["run_id"].(string); got != "run_done" {
		t.Fatalf("expected original run_done, got %s", got)
	}
	if got := len(mgr.ListSnapshots(0)); got != 2 {
		t.Fatalf("expected 2 runs after replay, got %d", got)
	}
}

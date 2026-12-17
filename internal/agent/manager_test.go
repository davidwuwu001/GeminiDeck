package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func TestManagerSmartSyncAndFakeACP(t *testing.T) {
	projDir := t.TempDir()
	stateDir := t.TempDir()

	// Build a minimal fake ACP script in python3 to verify Warm ACP Pool reuse & Smart-Sync deterministically
	fakeACP := filepath.Join(stateDir, "fake-acp.py")
	script := `#!/usr/bin/env python3
import sys, json, time
counter = 0
for line in sys.stdin:
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        counter += 1
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":f"sess_{counter}"}}), flush=True)
    elif method == "session/set_config_option":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{}}), flush=True)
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
		ID:            "codex",
		Name:          "Fake Codex",
		Engine:        "acp",
		ACPCommand:    "python3",
		ACPArgs:       []string{fakeACP},
		AllowFallback: false,
	}}

	mgr := NewManager(cfg)
	defer mgr.Close()

	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks: []TaskSpec{
			{Agent: "codex", Project: "test", Instruction: "task_one"},
			{Agent: "codex", Project: "test", Instruction: "task_two"},
		},
		WaitSecs: 5,
	})
	if err != nil {
		t.Fatalf("RunTasks: %v", err)
	}
	runs := res["runs"].([]map[string]any)
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs, got %d", len(runs))
	}
	for _, r := range runs {
		if r["status"] != "completed" {
			t.Fatalf("expected completed run, got %+v", r)
		}
	}
	// Verify resume reuses session_id without creating a new session
	firstRunID := runs[0]["run_id"].(string)
	firstSessionID := runs[0]["session_id"].(string)
	res2, err := mgr.Manage(context.Background(), ManageRequest{
		Action:   "resume",
		RunID:    firstRunID,
		Message:  "followup",
		WaitSecs: 5,
	})
	if err != nil {
		t.Fatalf("Manage resume: %v", err)
	}
	runs2 := res2["runs"].([]map[string]any)
	if runs2[0]["session_id"] != firstSessionID {
		t.Fatalf("expected reused session_id %s, got %v", firstSessionID, runs2[0]["session_id"])
	}
	if runs2[0]["summary"] != "ECHO:followup" {
		t.Fatalf("unexpected followup summary: %v", runs2[0]["summary"])
	}
	if _, err := mgr.Manage(context.Background(), ManageRequest{Action: "resume", RunID: firstRunID, Message: "duplicate"}); err == nil {
		t.Fatal("duplicate resume")
	}
	for _, task := range []TaskSpec{{SessionID: "unbound"}, {Mode: "agent-full-access"}} {
		task.Agent = "codex"
		task.Instruction = "test"
		if _, err := mgr.startSingle(task); err == nil {
			t.Fatal("invalid session or mode accepted")
		}
	}
	_ = time.Now()
}

type writer struct{ bytes.Buffer }

func (*writer) Close() error { return nil }
func TestDenyPermissionAndNoReplay(t *testing.T) {
	w := new(writer)
	p := &acpProcess{stdin: w, sinks: map[string]EventSink{"s": func(k, v string) { t.Fatal("private notification emitted") }}}
	p.handleServerRequest(acpRPCMessage{ID: json.RawMessage("1"), Method: "session/request_permission", Params: json.RawMessage(`{"options":[{"optionId":"yes","kind":"allow_always"}]}`)})
	if !bytes.Contains(w.Bytes(), []byte("cancelled")) {
		t.Fatal("permission granted")
	}
	p.handleNotification(acpRPCMessage{Method: "session/update", Params: json.RawMessage(`{"sessionId":"s","update":{"sessionUpdate":"agent_thought_chunk","content":{"text":"test"}}}`)})
	if shouldFallbackToCLI(&acpTestError{}) {
		t.Fatal("unsafe replay")
	}
}

type acpTestError struct{}

func (*acpTestError) Error() string { return "acp process exited while waiting for response" }

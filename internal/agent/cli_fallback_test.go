package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestRunNativeCLICodexAndClaude(t *testing.T) {
	tmp := t.TempDir()
	cfg := &config.Config{StateDir: tmp}

	codexScript := filepath.Join(tmp, "fake-codex.sh")
	codexBody := `#!/bin/sh
printf '{"thread_id":"thr_123"}\n'
printf '{"item":{"type":"agent_message","text":"CODEX_ARGS:%s"}}\n' "$*"
`
	if err := os.WriteFile(codexScript, []byte(codexBody), 0o700); err != nil {
		t.Fatal(err)
	}

	var codexEvents []string
	sid, reply, err := runNativeCLI(
		context.Background(),
		cfg,
		config.AgentProvider{ID: "codex", CLICommand: codexScript},
		tmp,
		"hello world",
		"thr_prev",
		"gpt-5",
		"read-only",
		func(kind, text string) { codexEvents = append(codexEvents, kind+":"+text) },
	)
	if err != nil {
		t.Fatalf("codex cli fallback failed: %v", err)
	}
	if sid != "thr_123" {
		t.Fatalf("expected session thr_123, got %q", sid)
	}
	for _, want := range []string{"exec resume thr_prev", "--json", "-m gpt-5", "-s read-only", "-- hello world"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("expected codex args to contain %q, got %q", want, reply)
		}
	}
	if len(codexEvents) != 1 {
		t.Fatalf("expected 1 sink event, got %d", len(codexEvents))
	}

	claudeScript := filepath.Join(tmp, "fake-claude.sh")
	claudeBody := `#!/bin/sh
printf '{"session_id":"cls_999"}\n'
printf '{"type":"result","result":"CLAUDE_ARGS:%s"}\n' "$*"
`
	if err := os.WriteFile(claudeScript, []byte(claudeBody), 0o700); err != nil {
		t.Fatal(err)
	}

	csid, creply, err := runNativeCLI(
		context.Background(),
		cfg,
		config.AgentProvider{ID: "claude", CLICommand: claudeScript},
		tmp,
		"check repo",
		"cls_old",
		"mmodel",
		"plan",
		nil,
	)
	if err != nil {
		t.Fatalf("claude cli fallback failed: %v", err)
	}
	if csid != "cls_999" {
		t.Fatalf("expected session cls_999, got %q", csid)
	}
	for _, want := range []string{"-p --verbose --output-format stream-json", "--resume cls_old", "--model mmodel", "--permission-mode plan", "-- check repo"} {
		if !strings.Contains(creply, want) {
			t.Fatalf("expected claude args to contain %q, got %q", want, creply)
		}
	}

	// Unsupported agent
	if _, _, err := runNativeCLI(context.Background(), cfg, config.AgentProvider{ID: "unknown"}, tmp, "hi", "", "", "", nil); err == nil {
		t.Fatal("expected error for unsupported agent")
	}

	// Failing CLI command propagates error
	failScript := filepath.Join(tmp, "fail-cli.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runNativeCLI(context.Background(), cfg, config.AgentProvider{ID: "codex", CLICommand: failScript}, tmp, "hi", "", "", "", nil); err == nil {
		t.Fatal("expected error on non-zero exit")
	}
}

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/shell"
	"github.com/david0077/agentmesh/internal/verify"
	"github.com/david0077/agentmesh/internal/workspace"
)

func TestStdioBridgeJSONAndAnnotations(t *testing.T) {
	stateDir := t.TempDir()
	projDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.DefaultProject = "test"
	cfg.AllowedRoots = []string{projDir}

	mgr := agent.NewManager(cfg)
	defer mgr.Close()
	srv := NewServer(
		cfg,
		nil,
		mgr,
		workspace.NewService(cfg),
		shell.NewRunner(cfg),
		verify.NewBrowserService(cfg),
		verify.NewDesktopService(cfg),
		verify.NewSkillsService(cfg),
	)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","clientInfo":{"name":"gemini-mac","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		"",
	}, "\n")

	var out, stderr bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(input), &out, &stderr); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC response lines (notification must not emit), got %d:\n%s", len(lines), out.String())
	}

	byID := make(map[int]map[string]any, 3)
	for _, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("invalid NDJSON line %q: %v", line, err)
		}
		idFloat, ok := msg["id"].(float64)
		if !ok {
			t.Fatalf("expected numeric id in %s", line)
		}
		byID[int(idFloat)] = msg
	}

	initRes := byID[1]["result"].(map[string]any)
	if initRes["protocolVersion"] != "2026-07-28" {
		t.Fatalf("expected negotiated protocolVersion 2026-07-28, got %v", initRes["protocolVersion"])
	}

	toolsRes := byID[2]["result"].(map[string]any)
	tools := toolsRes["tools"].([]any)
	if len(tools) < 8 {
		t.Fatalf("expected >=8 tools, got %d", len(tools))
	}
	foundReadOnly := false
	for _, rawTool := range tools {
		tool := rawTool.(map[string]any)
		if tool["name"] == "workspace_read" {
			ann, ok := tool["annotations"].(map[string]any)
			if !ok || ann["readOnlyHint"] != true {
				t.Fatalf("expected workspace_read readOnlyHint=true, got %#v", tool["annotations"])
			}
			foundReadOnly = true
		}
	}
	if !foundReadOnly {
		t.Fatal("workspace_read tool missing from tools/list")
	}
}

func TestStdioBridgeRelaysSSEProgressAndErrors(t *testing.T) {
	var sawBearer atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer test_local_token" {
			sawBearer.Store(true)
		} else {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method == "slow_stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":\"tok1\",\"progress\":5,\"message\":\"working\"}}\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"ok\":true}}\n\n", string(req.ID))
			flusher.Flush()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}`, string(req.ID))
	})

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":10,"method":"slow_stream"}`,
		`{"jsonrpc":"2.0","id":11,"method":"unknown_method"}`,
		"",
	}, "\n")

	var out, stderr bytes.Buffer
	err := RunStdioBridge(context.Background(), StdioBridgeConfig{
		Endpoint:    "http://in-memory.local/mcp",
		BearerToken: "test_local_token",
		HTTPClient:  &http.Client{Transport: &inMemoryRoundTripper{handler: handler}},
		Stderr:      &stderr,
	}, strings.NewReader(input), &out)
	if err != nil {
		t.Fatalf("RunStdioBridge failed: %v", err)
	}
	if !sawBearer.Load() {
		t.Fatal("expected Authorization bearer header")
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 frames (progress + result + error), got %d:\n%s", len(lines), out.String())
	}

	sawProgress := false
	sawResult := false
	sawErrCode := false
	for _, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		if msg["method"] == "notifications/progress" {
			sawProgress = true
		}
		if id, ok := msg["id"].(float64); ok && int(id) == 10 {
			res := msg["result"].(map[string]any)
			if res["ok"] == true {
				sawResult = true
			}
		}
		if id, ok := msg["id"].(float64); ok && int(id) == 11 {
			errObj := msg["error"].(map[string]any)
			if int(errObj["code"].(float64)) == -32601 {
				sawErrCode = true
			}
		}
	}
	if !sawProgress || !sawResult || !sawErrCode {
		t.Fatalf("missing expected frames: progress=%v result=%v errCode=%v\noutput:\n%s", sawProgress, sawResult, sawErrCode, out.String())
	}
}

func TestStdioBridgeUnauthorizedReturnsRPCError(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})

	var out, stderr bytes.Buffer
	err := RunStdioBridge(context.Background(), StdioBridgeConfig{
		Endpoint:    "http://in-memory.local/mcp",
		BearerToken: "wrong",
		HTTPClient:  &http.Client{Transport: &inMemoryRoundTripper{handler: handler}},
		Stderr:      &stderr,
	}, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var msg map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &msg); err != nil {
		t.Fatalf("invalid error JSON %q: %v", out.String(), err)
	}
	errObj := msg["error"].(map[string]any)
	if int(errObj["code"].(float64)) != -32001 {
		t.Fatalf("expected -32001 auth error, got %v", errObj["code"])
	}
}

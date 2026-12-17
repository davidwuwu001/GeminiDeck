package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/oauth"
	"github.com/david0077/agentmesh/internal/shell"
	"github.com/david0077/agentmesh/internal/verify"
	"github.com/david0077/agentmesh/internal/workspace"
)

func TestToolsListSchemaSizeBudgetAndAuthGuard(t *testing.T) {
	stateDir := t.TempDir()
	projDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.DefaultProject = "test"
	cfg.AllowedRoots = []string{projDir}

	authSrv, secrets, err := oauth.NewServer("https://agent.omji.top", stateDir, true)
	if err != nil {
		t.Fatalf("oauth.NewServer: %v", err)
	}
	mgr := agent.NewManager(cfg)
	defer mgr.Close()
	mcpSrv := NewServer(
		cfg,
		authSrv,
		mgr,
		workspace.NewService(cfg),
		shell.NewRunner(cfg),
		verify.NewBrowserService(cfg),
		verify.NewDesktopService(cfg),
		verify.NewSkillsService(cfg),
	)

	mux := http.NewServeMux()
	mcpSrv.RegisterRoutes(mux)

	// Anti-case: unauthenticated request gets 401 with WWW-Authenticate
	unauthReq := httptest.NewRequest("POST", "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", unauthRec.Code)
	}

	// Authenticated tools/list must stay strictly under 6,500 bytes (vs WebCodex 66,215 bytes)
	listReq := httptest.NewRequest("POST", "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	listReq.Host = "127.0.0.1:57100"
	listReq.RemoteAddr = "127.0.0.1:12345"
	listReq.Header.Set("Authorization", "Bearer "+secrets.LocalBearer)
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", listRec.Code, listRec.Body.String())
	}
	schemaBytes := len(listRec.Body.Bytes())
	t.Logf("AgentMesh tools/list total bytes: %d B (budget <= 6500 B; WebCodex baseline 66,215 B)", schemaBytes)
	if schemaBytes > 6500 {
		t.Fatalf("tools/list exceeded 6500 B budget: got %d B", schemaBytes)
	}

	// Verify text_only single payload (no structuredContent duplication)
	probeReq := httptest.NewRequest("POST", "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"host_probe","arguments":{"mode":"text_only","marker":"M1"}}}`))
	probeReq.Host = "127.0.0.1:57100"
	probeReq.RemoteAddr = "127.0.0.1:12345"
	probeReq.Header.Set("Authorization", "Bearer "+secrets.LocalBearer)
	probeRec := httptest.NewRecorder()
	mux.ServeHTTP(probeRec, probeReq)
	var rpcResp map[string]any
	if err := json.Unmarshal(probeRec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	res := rpcResp["result"].(map[string]any)
	if _, hasSC := res["structuredContent"]; hasSC {
		t.Fatalf("expected text_only mode to omit structuredContent")
	}
	for _, accept := range []string{"text/event-stream", "text/event-stream;q=0", "application/json"} {
		request := httptest.NewRequest("POST", "http://127.0.0.1:57100/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"host_probe","_meta":{"progressToken":0},"arguments":{"marker":"TEST_DONE"}}}`))
		request.RemoteAddr = "127.0.0.1:2345"
		request.Header.Set("Authorization", "Bearer "+secrets.LocalBearer)
		request.Header.Set("Accept", accept)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, request)
		stream := accept == "text/event-stream"
		if rec.Flushed != stream || bytes.Contains(rec.Body.Bytes(), []byte("notifications/progress")) != stream || !bytes.Contains(rec.Body.Bytes(), []byte("TEST_DONE")) {
			t.Fatal("invalid progress negotiation", accept)
		}
	}
}

func TestToolErrorWithTypedNilMapDoesNotPanic(t *testing.T) {
	var empty map[string]any
	res := formatToolResult(empty, nil, errors.New("tool failed"), "text_only")
	if res["isError"] != true {
		t.Fatalf("expected isError, got %#v", res)
	}
	content := res["content"].([]map[string]any)
	var body map[string]any
	if err := json.Unmarshal([]byte(content[0]["text"].(string)), &body); err != nil {
		t.Fatalf("decode error payload: %v", err)
	}
	if body["error"] != "tool failed" {
		t.Fatalf("unexpected payload: %#v", body)
	}
}

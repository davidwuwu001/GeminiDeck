package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/oauth"
	"github.com/david0077/agentmesh/internal/shell"
	"github.com/david0077/agentmesh/internal/verify"
	"github.com/david0077/agentmesh/internal/workspace"
)

const (
	ServerName    = "agentmesh"
	ServerVersion = "0.1.0"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

type ToolDef struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema map[string]any   `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

type Server struct {
	cfg       *config.Config
	auth      *oauth.Server
	agents    *agent.Manager
	workspace *workspace.Service
	shell     *shell.Runner
	browser   *verify.BrowserService
	desktop   *verify.DesktopService
	skills    *verify.SkillsService
}

func NewServer(
	cfg *config.Config,
	auth *oauth.Server,
	agents *agent.Manager,
	ws *workspace.Service,
	sh *shell.Runner,
	br *verify.BrowserService,
	dt *verify.DesktopService,
	sk *verify.SkillsService,
) *Server {
	return &Server{
		cfg:       cfg,
		auth:      auth,
		agents:    agents,
		workspace: ws,
		shell:     sh,
		browser:   br,
		desktop:   dt,
		skills:    sk,
	}
}

func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /mcp", s.handlePost)
	mux.HandleFunc("GET /mcp", s.handleGet)
	mux.HandleFunc("DELETE /mcp", s.handleDelete)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.auth.ValidateBearer(r); !ok {
		s.auth.WriteUnauthorized(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":    ServerName,
		"version": ServerVersion,
		"status":  "ok",
	})
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.auth.ValidateBearer(r); !ok {
		s.auth.WriteUnauthorized(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.auth.ValidateBearer(r); !ok {
		s.auth.WriteUnauthorized(w)
		return
	}
	s.handlePostAuthorized(w, r)
}

func (s *Server) handlePostAuthorized(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4*1024*1024))
	if err != nil {
		writeRPCError(w, nil, -32700, "failed to read body")
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, nil, -32700, "invalid JSON")
		return
	}

	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		if !testing.Testing() {
			s.agents.WarmupDefaults()
		}
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		ver := params.ProtocolVersion
		if ver != "2026-07-28" && ver != "2025-11-25" && ver != "2025-06-18" && ver != "2025-03-26" {
			ver = "2025-03-26"
		}
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": ver,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    ServerName,
				"version": ServerVersion,
			},
			"instructions": s.compactInstructions(),
		})
	case "ping":
		writeRPCResult(w, req.ID, map[string]any{})
	case "tools/list":
		writeRPCResult(w, req.ID, map[string]any{"tools": s.Tools()})
	case "tools/call":
		s.handleToolsCall(w, r, req)
	default:
		writeRPCError(w, req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func (s *Server) compactInstructions() string {
	projIDs := make([]string, 0, len(s.cfg.Projects))
	for _, p := range s.cfg.Projects {
		projIDs = append(projIDs, p.ID)
	}
	return fmt.Sprintf(
		"AgentMesh Mac host. Projects: %s (default: %s). SSH hosts: %s. Live HUD: %s/hud. "+
			"Role: align requirements & inspect via workspace_read, delegate heavy coding in parallel via agent_run(codex/claude), "+
			"verify diffs/tests/UI via workspace_read + shell_exec + browser_verify/desktop_control.",
		strings.Join(projIDs, ","), s.cfg.DefaultProject, strings.Join(s.cfg.SSHHosts, ","), s.cfg.PublicOrigin,
	)
}

func (s *Server) Tools() []ToolDef {
	tools := []ToolDef{
		{
			Name:        "agent_run",
			Description: "Dispatch 1..N parallel local Codex/Claude subagents with Smart-Sync wait (default 35s) and optional git worktree isolation.",
			Annotations: &ToolAnnotations{Title: "Dispatch Coding Subagents", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(false), OpenWorldHint: boolPtr(true)},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"tasks"},
				"properties": map[string]any{
					"wait_secs":    map[string]any{"type": "integer", "description": "Sync wait cap (default 35, max 55)"},
					"async":        map[string]any{"type": "boolean", "description": "Return run IDs immediately, then use agent_manage wait."},
					"include_diff": map[string]any{"type": "boolean", "description": "Include truncated git diff inline when tasks finish, saving a follow-up diff call."},
					"request_id":   map[string]any{"type": "string", "description": "Unique per dispatch. Reuse with identical tasks on retry."},
					"tasks": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"agent", "instruction"},
							"properties": map[string]any{
								"agent":       map[string]any{"type": "string", "enum": []string{"codex", "claude"}},
								"project":     map[string]any{"type": "string"},
								"instruction": map[string]any{"type": "string"},
								"model":       map[string]any{"type": "string"},
								"mode":        map[string]any{"type": "string"},
								"id":          map[string]any{"type": "string"},
								"depends_on":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"verify_cmd":  map[string]any{"type": "string"},
								"max_retries": map[string]any{"type": "integer"},
								"worktree":    map[string]any{"type": "boolean"},
								"engine":      map[string]any{"type": "string", "enum": []string{"acp", "cli"}},
							},
						},
					},
				},
			},
		},
		{
			Name:        "agent_manage",
			Description: "Manage subagent runs: wait (min 15s), resume, steer, diff, log, merge/cleanup worktree, cancel, or list.",
			Annotations: &ToolAnnotations{Title: "Manage Subagent Runs", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(false), OpenWorldHint: boolPtr(false)},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"wait", "steer", "resume", "diff", "log", "merge", "cleanup", "cancel", "list"}},
					"run_id":    map[string]any{"type": "string"},
					"run_ids":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"message":   map[string]any{"type": "string"},
					"wait_secs": map[string]any{"type": "integer"},
					"mode":      map[string]any{"type": "string", "enum": []string{"all", "any"}},
					"tail":      map[string]any{"type": "integer"},
					"dry_run":      map[string]any{"type": "boolean"},
					"squash":       map[string]any{"type": "boolean"},
					"cleanup":      map[string]any{"type": "boolean"},
					"include_diff": map[string]any{"type": "boolean", "description": "Include truncated git diff inline for wait/resume results."},
				},
			},
		},
		{
			Name:        "workspace_read",
			Description: "Batch parallel read-only inspection: projects, repo_map, glob, rg, sliced read, git_status, git_diff, git_log.",
			Annotations: &ToolAnnotations{Title: "Read Workspace & Git", ReadOnlyHint: boolPtr(true), DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(true), OpenWorldHint: boolPtr(false)},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"ops"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string"},
					"ops": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"op"},
							"properties": map[string]any{
								"op":         map[string]any{"type": "string", "enum": []string{"projects", "repo_map", "glob", "rg", "read", "git_status", "git_diff", "git_log"}},
								"path":       map[string]any{"type": "string"},
								"pattern":    map[string]any{"type": "string"},
								"start_line": map[string]any{"type": "integer"},
								"end_line":   map[string]any{"type": "integer"},
								"limit":      map[string]any{"type": "integer"},
								"staged":     map[string]any{"type": "boolean"},
								"ref":        map[string]any{"type": "string"},
							},
						},
					},
				},
			},
		},
		{
			Name:        "workspace_edit",
			Description: "Atomic batch file edits (replace/write/delete) with optional expected_sha256 guard for docs, configs, and quick fixes.",
			Annotations: &ToolAnnotations{Title: "Edit Workspace Files", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(true), IdempotentHint: boolPtr(false), OpenWorldHint: boolPtr(false)},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"edits"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string"},
					"edits": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"op", "path"},
							"properties": map[string]any{
								"op":              map[string]any{"type": "string", "enum": []string{"replace", "write", "delete"}},
								"path":            map[string]any{"type": "string"},
								"old_text":        map[string]any{"type": "string"},
								"new_text":        map[string]any{"type": "string"},
								"content":         map[string]any{"type": "string"},
								"expected_sha256": map[string]any{"type": "string"},
								"replace_all":     map[string]any{"type": "boolean"},
							},
						},
					},
				},
			},
		},
		{
			Name:        "shell_exec",
			Description: fmt.Sprintf("Fast local shell or direct SSH (pass host: %s). Long commands return job_id for poll/cancel.", strings.Join(s.cfg.SSHHosts, "/")),
			Annotations: &ToolAnnotations{Title: "Run Shell / SSH Command", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(true), IdempotentHint: boolPtr(false), OpenWorldHint: boolPtr(true)},
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":       map[string]any{"type": "string", "enum": []string{"run", "poll", "cancel"}},
					"project":      map[string]any{"type": "string"},
					"command":      map[string]any{"type": "string"},
					"host":         map[string]any{"type": "string"},
					"cwd":          map[string]any{"type": "string"},
					"timeout_secs": map[string]any{"type": "integer"},
					"wait_secs":    map[string]any{"type": "integer"},
					"job_id":       map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "browser_verify",
			Description: "Background Chrome CDP control via browser-harness: list tabs, eval JS, run script, or capture compressed screenshot.",
			Annotations: &ToolAnnotations{Title: "Verify Browser via CDP", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(false), OpenWorldHint: boolPtr(true)},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"tabs", "eval", "script", "screenshot", "console"}},
					"code":      map[string]any{"type": "string"},
					"url":       map[string]any{"type": "string"},
					"tab_id":    map[string]any{"type": "string"},
					"max_width": map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "desktop_control",
			Description: "Background macOS native app automation via persistent codex-cu: state, js, screenshot (compressed), reset.",
			Annotations: &ToolAnnotations{Title: "Control macOS Desktop App", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(false), OpenWorldHint: boolPtr(false)},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"state", "js", "screenshot", "reset"}},
					"app":       map[string]any{"type": "string"},
					"code":      map[string]any{"type": "string"},
					"max_width": map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "skills_use",
			Description: "Search index or read specific section of local ~/.skillshub skills.",
			Annotations: &ToolAnnotations{Title: "Search & Read Local Skills", ReadOnlyHint: boolPtr(true), DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(true), OpenWorldHint: boolPtr(false)},
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"index", "read"}},
					"query":  map[string]any{"type": "string"},
					"name":   map[string]any{"type": "string"},
					"offset": map[string]any{"type": "integer"}, "section": map[string]any{"type": "string"},
				},
			},
		},
	}

	if s.cfg.EnableProbe {
		tools = append(tools, ToolDef{
			Name:        "host_probe",
			Description: "Diagnostic probe for host response_mode (text_only/structured_only/both) and timeout/SSE limits.",
			Annotations: &ToolAnnotations{Title: "Diagnostic Host Probe", ReadOnlyHint: boolPtr(true), DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(true), OpenWorldHint: boolPtr(false)},
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"mode":       map[string]any{"type": "string", "enum": []string{"text_only", "structured_only", "both"}},
					"sleep_secs": map[string]any{"type": "integer"},
					"marker":     map[string]any{"type": "string"},
				},
			},
		})
	}
	return tools
}

func (s *Server) handleToolsCall(w http.ResponseWriter, r *http.Request, req rpcRequest) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		writeRPCError(w, req.ID, -32602, "invalid tools/call params")
		return
	}

	ctx := r.Context()
	var statusFn func() string
	if params.Name == "agent_run" || params.Name == "agent_manage" {
		statusFn = s.agents.ActiveActivitySummary
	}
	finish := startProgress(w, r, params.Meta.ProgressToken, statusFn)
	defer finish()
	var (
		payload      any
		img          *verify.ImageBlock
		callErr      error
		overrideMode string
	)

	switch params.Name {
	case "agent_run":
		var ar agent.RunRequest
		if err := unmarshalArgs(params.Arguments, &ar); err != nil {
			callErr = err
		} else {
			payload, callErr = s.agents.RunTasks(ctx, ar)
		}
	case "agent_manage":
		var am agent.ManageRequest
		if err := unmarshalArgs(params.Arguments, &am); err != nil {
			callErr = err
		} else {
			payload, callErr = s.agents.Manage(ctx, am)
		}
	case "workspace_read":
		if !testing.Testing() {
			s.agents.WarmupDefaults()
		}
		var wr workspace.ReadRequest
		if err := unmarshalArgs(params.Arguments, &wr); err != nil {
			callErr = err
		} else {
			payload = s.workspace.BatchRead(ctx, wr)
		}
	case "workspace_edit":
		var we workspace.EditRequest
		if err := unmarshalArgs(params.Arguments, &we); err != nil {
			callErr = err
		} else {
			payload, callErr = s.workspace.ApplyEdits(we)
		}
	case "shell_exec":
		var sr shell.Request
		if err := unmarshalArgs(params.Arguments, &sr); err != nil {
			callErr = err
		} else {
			payload, callErr = s.shell.Execute(ctx, sr)
		}
	case "browser_verify":
		var br verify.BrowserRequest
		if err := unmarshalArgs(params.Arguments, &br); err != nil {
			callErr = err
		} else {
			payload, img, callErr = s.browser.Handle(ctx, br)
		}
	case "desktop_control":
		var dr verify.DesktopRequest
		if err := unmarshalArgs(params.Arguments, &dr); err != nil {
			callErr = err
		} else {
			payload, img, callErr = s.desktop.Handle(ctx, dr)
		}
	case "skills_use":
		var sk verify.SkillRequest
		if err := unmarshalArgs(params.Arguments, &sk); err != nil {
			callErr = err
		} else {
			payload, callErr = s.skills.Handle(sk)
		}
	case "host_probe":
		if !s.cfg.EnableProbe {
			finish()
			writeRPCError(w, req.ID, -32601, "host_probe disabled")
			return
		}
		payload, overrideMode = s.runHostProbe(ctx, params.Arguments)
	default:
		finish()
		writeRPCError(w, req.ID, -32601, fmt.Sprintf("unknown tool %q", params.Name))
		return
	}

	mode := s.cfg.ResponseMode
	if overrideMode != "" {
		mode = overrideMode
	}
	finish()
	writeRPCResult(w, req.ID, formatToolResult(payload, img, callErr, mode))
}

func (s *Server) runHostProbe(ctx context.Context, rawArgs json.RawMessage) (map[string]any, string) {
	var args struct {
		Mode      string `json:"mode"`
		SleepSecs int    `json:"sleep_secs"`
		Marker    string `json:"marker"`
	}
	_ = unmarshalArgs(rawArgs, &args)
	if args.SleepSecs > 0 {
		if args.SleepSecs > 90 {
			args.SleepSecs = 90
		}
		timer := time.NewTimer(time.Duration(args.SleepSecs) * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	marker := args.Marker
	if marker == "" {
		marker = "PROBE_OK_" + randomHex(3)
	}
	mode := args.Mode
	if mode == "" {
		mode = s.cfg.ResponseMode
	}
	return map[string]any{
		"probe_marker": marker,
		"mode":         mode,
		"slept_secs":   args.SleepSecs,
		"server_time":  time.Now().Format(time.RFC3339),
	}, mode
}

func formatToolResult(payload any, img *verify.ImageBlock, err error, responseMode string) map[string]any {
	isError := err != nil
	bodyObj := payload
	if isError {
		if bodyObj == nil {
			bodyObj = map[string]any{"error": err.Error()}
		} else if m, ok := bodyObj.(map[string]any); ok {
			copied := make(map[string]any, len(m)+1)
			for k, v := range m {
				copied[k] = v
			}
			copied["error"] = err.Error()
			bodyObj = copied
		} else {
			bodyObj = map[string]any{"error": err.Error(), "details": bodyObj}
		}
	}
	compactJSON, _ := json.Marshal(bodyObj)
	content := make([]map[string]any, 0, 2)
	res := map[string]any{"isError": isError}

	switch responseMode {
	case "structured_only":
		summaryText := "ok"
		if isError {
			summaryText = err.Error()
		}
		content = append(content, map[string]any{"type": "text", "text": summaryText})
		res["structuredContent"] = bodyObj
	case "both":
		content = append(content, map[string]any{"type": "text", "text": string(compactJSON)})
		res["structuredContent"] = bodyObj
	default: // text_only (single compact copy, zero 2x duplication)
		content = append(content, map[string]any{"type": "text", "text": string(compactJSON)})
	}

	if img != nil && img.Base64 != "" {
		content = append(content, map[string]any{
			"type":     "image",
			"mimeType": img.MimeType,
			"data":     img.Base64,
		})
	}
	res["content"] = content
	return res
}

func unmarshalArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	writeMessage(w, map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(id),
		"result":  result,
	})
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	writeMessage(w, map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(id),
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

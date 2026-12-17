package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

type EventSink func(kind string, text string)

type acpRPCMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type acpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type acpProcess struct {
	provider config.AgentProvider
	cfg      *config.Config

	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex

	nextID   atomic.Int64
	pendMu   sync.Mutex
	pending  map[string]chan acpRPCMessage
	sinkMu   sync.RWMutex
	sinks    map[string]EventSink
	closedCh chan struct{}
	closed   atomic.Bool
	users    int
	idle     *time.Timer
}

func startACPProcess(cfg *config.Config, provider config.AgentProvider) (*acpProcess, error) {
	cmd := exec.Command(provider.ACPCommand, provider.ACPArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = cfg.SubprocessEnv()
	if provider.GitHubProxy != "" {
		cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/.proxy", "GIT_CONFIG_VALUE_0="+provider.GitHubProxy)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spawn acp %s: %w", provider.ID, err)
	}

	proc := &acpProcess{
		provider: provider,
		cfg:      cfg,
		cmd:      cmd,
		stdin:    stdin,
		pending:  make(map[string]chan acpRPCMessage),
		sinks:    make(map[string]EventSink),
		closedCh: make(chan struct{}),
	}

	go io.Copy(io.Discard, stderr)
	go proc.readLoop(stdout)

	initCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err = proc.call(initCtx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
	})
	if err != nil {
		proc.Close()
		return nil, fmt.Errorf("acp initialize %s: %w", provider.ID, err)
	}
	return proc, nil
}

func (proc *acpProcess) readLoop(stdout io.Reader) {
	defer func() {
		proc.closed.Store(true)
		close(proc.closedCh)
		proc.pendMu.Lock()
		for key, ch := range proc.pending {
			close(ch)
			delete(proc.pending, key)
		}
		proc.pendMu.Unlock()
		_ = proc.cmd.Wait()
	}()

	reader := bufio.NewReaderSize(stdout, 128*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				var msg acpRPCMessage
				if json.Unmarshal([]byte(trimmed), &msg) == nil {
					proc.handleMessage(msg)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (proc *acpProcess) handleMessage(msg acpRPCMessage) {
	if msg.Method != "" && len(msg.ID) > 0 && string(msg.ID) != "null" {
		proc.handleServerRequest(msg)
		return
	}
	if msg.Method != "" {
		proc.handleNotification(msg)
		return
	}
	if len(msg.ID) > 0 {
		key := normalizeIDKey(msg.ID)
		proc.pendMu.Lock()
		ch, ok := proc.pending[key]
		if ok {
			delete(proc.pending, key)
		}
		proc.pendMu.Unlock()
		if ok {
			ch <- msg
		}
	}
}

func (proc *acpProcess) handleServerRequest(msg acpRPCMessage) {
	if msg.Method == "session/request_permission" {
		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(msg.ID),
			"result": map[string]any{
				"outcome": map[string]any{
					"outcome": "cancelled",
				},
			},
		}
		_ = proc.writeJSON(resp)
		return
	}
	_ = proc.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(msg.ID),
		"error": map[string]any{
			"code":    -32601,
			"message": "method not supported by host",
		},
	})
}

func (proc *acpProcess) handleNotification(msg acpRPCMessage) {
	if msg.Method != "session/update" {
		return
	}
	var params struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string `json:"sessionUpdate"`
			Title         string `json:"title,omitempty"`
			Status        string `json:"status,omitempty"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"update"`
	}
	if json.Unmarshal(msg.Params, &params) != nil || params.SessionID == "" {
		return
	}
	proc.sinkMu.RLock()
	sink := proc.sinks[params.SessionID]
	proc.sinkMu.RUnlock()
	if sink == nil {
		return
	}
	switch params.Update.SessionUpdate {
	case "agent_message_chunk":
		if params.Update.Content.Text != "" {
			if strings.HasPrefix(params.Update.Content.Text, "Warning: Codex could not update marketplace ") {
				sink("system", "Codex marketplace refresh failed")
			} else {
				sink("message", params.Update.Content.Text)
			}
		}
	case "tool_call", "tool_call_update":
		label := strings.TrimSpace(params.Update.Title)
		if label != "" {
			if params.Update.Status != "" {
				sink("tool", fmt.Sprintf("%s (%s)", label, params.Update.Status))
			} else {
				sink("tool", label)
			}
		}
	}
}

func (proc *acpProcess) SetSink(sessionID string, sink EventSink) {
	proc.sinkMu.Lock()
	defer proc.sinkMu.Unlock()
	if sink == nil {
		delete(proc.sinks, sessionID)
	} else {
		proc.sinks[sessionID] = sink
	}
}

func (proc *acpProcess) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if proc.closed.Load() {
		return nil, errors.New("acp process closed")
	}
	id := proc.nextID.Add(1)
	key := fmt.Sprintf("%d", id)
	ch := make(chan acpRPCMessage, 1)
	proc.pendMu.Lock()
	proc.pending[key] = ch
	proc.pendMu.Unlock()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := proc.writeJSON(req); err != nil {
		proc.pendMu.Lock()
		delete(proc.pending, key)
		proc.pendMu.Unlock()
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("acp process exited while waiting for response")
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("acp rpc %s error %d: %s", method, resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	case <-ctx.Done():
		proc.pendMu.Lock()
		delete(proc.pending, key)
		proc.pendMu.Unlock()
		return nil, ctx.Err()
	case <-proc.closedCh:
		return nil, errors.New("acp process exited")
	}
}

func (proc *acpProcess) notify(method string, params any) error {
	return proc.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (proc *acpProcess) writeJSON(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	proc.writeMu.Lock()
	defer proc.writeMu.Unlock()
	_, err = proc.stdin.Write(raw)
	return err
}

func (proc *acpProcess) Alive() bool {
	return !proc.closed.Load()
}

func (proc *acpProcess) Close() {
	if proc.closed.Swap(true) {
		return
	}
	_ = proc.stdin.Close()
	if proc.cmd != nil && proc.cmd.Process != nil {
		_ = syscall.Kill(-proc.cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (proc *acpProcess) NewSession(ctx context.Context, cwd string) (string, error) {
	resRaw, err := proc.call(ctx, "session/new", map[string]any{
		"cwd":        cwd,
		"mcpServers": []any{},
	})
	if err != nil {
		return "", err
	}
	var parsed struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(resRaw, &parsed); err != nil || parsed.SessionID == "" {
		return "", fmt.Errorf("invalid session/new response: %s", string(resRaw))
	}
	return parsed.SessionID, nil
}

func (proc *acpProcess) SetConfigOption(ctx context.Context, sessionID, configID, value string) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	_, err := proc.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID,
		"configId":  configID,
		"value":     value,
	})
	return err
}

func (proc *acpProcess) Prompt(ctx context.Context, sessionID, instruction string) (string, error) {
	resRaw, err := proc.call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt": []map[string]any{
			{"type": "text", "text": instruction},
		},
	})
	if err != nil {
		return "", err
	}
	var parsed struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(resRaw, &parsed)
	return parsed.StopReason, nil
}

func (proc *acpProcess) Cancel(sessionID string) {
	_ = proc.notify("session/cancel", map[string]any{"sessionId": sessionID})
}

type ACPPool struct {
	idleAfter time.Duration
	stopped   bool
	cfg       *config.Config
	mu        sync.Mutex
	procs     map[string]*acpProcess
	starts    sync.Map
}

func NewACPPool(cfg *config.Config) *ACPPool {
	return &ACPPool{
		idleAfter: 15 * time.Minute,
		cfg:       cfg,
		procs:     make(map[string]*acpProcess),
	}
}

func (pool *ACPPool) Acquire(provider config.AgentProvider) (*acpProcess, func(), error) {
	gate, _ := pool.starts.LoadOrStore(provider.ID, new(sync.Mutex))
	gate.(*sync.Mutex).Lock()
	defer gate.(*sync.Mutex).Unlock()
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.stopped {
		return nil, nil, errors.New("pool stopped")
	}
	proc := pool.procs[provider.ID]
	if proc == nil || !proc.Alive() {
		pool.mu.Unlock()
		started, err := startACPProcess(pool.cfg, provider)
		pool.mu.Lock()
		if err != nil {
			return nil, nil, err
		}
		if pool.stopped {
			started.Close()
			return nil, nil, errors.New("pool stopped")
		}
		proc = started
		pool.procs[provider.ID] = proc
	}
	if proc.idle != nil {
		proc.idle.Stop()
		proc.idle = nil
	}
	proc.users++
	release := sync.OnceFunc(func() {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		proc.users--
		if proc.users != 0 || pool.procs[provider.ID] != proc {
			return
		}
		var timer *time.Timer
		timer = time.AfterFunc(pool.idleAfter, func() {
			pool.mu.Lock()
			defer pool.mu.Unlock()
			if proc.users == 0 && proc.idle == timer && pool.procs[provider.ID] == proc {
				delete(pool.procs, provider.ID)
				proc.Close()
			}
		})
		proc.idle = timer
	})
	return proc, release, nil
}

func (pool *ACPPool) Status() map[string]bool {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	out := make(map[string]bool, len(pool.procs))
	for id, proc := range pool.procs {
		out[id] = proc.Alive()
	}
	return out
}

func (pool *ACPPool) CloseAll() {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	pool.stopped = true
	for id, proc := range pool.procs {
		if proc.idle != nil {
			proc.idle.Stop()
		}
		proc.Close()
		delete(pool.procs, id)
	}
}

func normalizeIDKey(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	return strings.Trim(s, `"`)
}

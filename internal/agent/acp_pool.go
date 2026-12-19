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

// PermissionHandler 处理 ACP 发出的 session/request_permission，返回 JSON-RPC result 对象。
type PermissionHandler func(providerID string, params json.RawMessage) map[string]any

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

const stderrRingSize = 16 * 1024

type stderrRing struct {
	mu   sync.Mutex
	buf  [stderrRingSize]byte
	pos  int
	full bool
}

func (r *stderrRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	if n >= stderrRingSize {
		copy(r.buf[:], p[n-stderrRingSize:])
		r.pos = 0
		r.full = true
		return n, nil
	}
	first := stderrRingSize - r.pos
	if n <= first {
		copy(r.buf[r.pos:], p)
		r.pos += n
		if r.pos == stderrRingSize {
			r.pos = 0
			r.full = true
		}
	} else {
		copy(r.buf[r.pos:], p[:first])
		copy(r.buf[:], p[first:])
		r.pos = n - first
		r.full = true
	}
	return n, nil
}

func (r *stderrRing) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		out := make([]byte, r.pos)
		copy(out, r.buf[:r.pos])
		return out
	}
	out := make([]byte, stderrRingSize)
	copy(out, r.buf[r.pos:])
	copy(out[stderrRingSize-r.pos:], r.buf[:r.pos])
	return out
}

type acpProcess struct {
	provider config.AgentProvider
	cfg      *config.Config

	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu     sync.Mutex
	stderr      *stderrRing
	permHandler PermissionHandler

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

func (proc *acpProcess) LastStderr(maxChars int) string {
	if proc == nil || proc.stderr == nil {
		return ""
	}
	s := strings.TrimSpace(string(proc.stderr.Bytes()))
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	if maxChars > 0 && len(s) > maxChars {
		s = "..." + s[len(s)-maxChars:]
	}
	return s
}

func (proc *acpProcess) withStderr(err error) error {
	if err == nil {
		return nil
	}
	if tail := proc.LastStderr(600); tail != "" {
		return fmt.Errorf("%w (stderr: %s)", err, tail)
	}
	return err
}

func startACPProcess(cfg *config.Config, provider config.AgentProvider, permHandler ...PermissionHandler) (*acpProcess, error) {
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

	var ph PermissionHandler
	if len(permHandler) > 0 {
		ph = permHandler[0]
	}
	stderrBuf := &stderrRing{}
	proc := &acpProcess{
		provider:    provider,
		cfg:         cfg,
		cmd:         cmd,
		stdin:       stdin,
		stderr:      stderrBuf,
		permHandler: ph,
		pending:  make(map[string]chan acpRPCMessage),
		sinks:    make(map[string]EventSink),
		closedCh: make(chan struct{}),
	}

	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrBuf, stderr)
	}()
	go proc.readLoop(stdout)

	initCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err = proc.call(initCtx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
	})
	if err != nil {
		proc.Close()
		select {
		case <-stderrDone:
		case <-time.After(150 * time.Millisecond):
		}
		return nil, fmt.Errorf("acp initialize %s: %w", provider.ID, proc.withStderr(err))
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
		if proc.permHandler == nil {
			resp := map[string]any{
				"jsonrpc": "2.0",
				"id":      json.RawMessage(msg.ID),
				"result":  cancelledPermissionOutcome(),
			}
			_ = proc.writeJSON(resp)
			return
		}
		// 异步等待本机人工审批，避免阻塞 readLoop 影响其他并发会话。
		reqID := append(json.RawMessage(nil), msg.ID...)
		reqParams := append(json.RawMessage(nil), msg.Params...)
		go func() {
			result := proc.permHandler(proc.provider.ID, reqParams)
			if result == nil {
				result = cancelledPermissionOutcome()
			}
			_ = proc.writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      reqID,
				"result":  result,
			})
		}()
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
			return nil, proc.withStderr(errors.New("acp process exited while waiting for response"))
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
		return nil, proc.withStderr(errors.New("acp process exited"))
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
	idleAfter     time.Duration
	stopped       bool
	warmupEnabled atomic.Bool
	cfg           *config.Config
	mu            sync.Mutex
	procs         map[string]*acpProcess
	starts        sync.Map
	permHandler   PermissionHandler
}

func (pool *ACPPool) SetPermissionHandler(h PermissionHandler) {
	pool.mu.Lock()
	pool.permHandler = h
	pool.mu.Unlock()
}

func NewACPPool(cfg *config.Config) *ACPPool {
	p := &ACPPool{
		idleAfter: 15 * time.Minute,
		cfg:       cfg,
		procs:     make(map[string]*acpProcess),
	}
	p.warmupEnabled.Store(true)
	return p
}

func (pool *ACPPool) SetWarmupEnabled(enabled bool) {
	pool.warmupEnabled.Store(enabled)
}

func (pool *ACPPool) scheduleIdleLocked(providerID string, proc *acpProcess) {
	if proc.idle != nil {
		proc.idle.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(pool.idleAfter, func() {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		if proc.users == 0 && proc.idle == timer && pool.procs[providerID] == proc {
			delete(pool.procs, providerID)
			proc.Close()
		}
	})
	proc.idle = timer
}

// Warmup asynchronously pre-starts an ACP provider process without blocking callers.
func (pool *ACPPool) Warmup(provider config.AgentProvider) {
	if !pool.warmupEnabled.Load() || strings.TrimSpace(provider.ACPCommand) == "" {
		return
	}
	pool.mu.Lock()
	if pool.stopped {
		pool.mu.Unlock()
		return
	}
	if existing := pool.procs[provider.ID]; existing != nil && existing.Alive() {
		pool.mu.Unlock()
		return
	}
	pool.mu.Unlock()

	go func() {
		gate, _ := pool.starts.LoadOrStore(provider.ID, new(sync.Mutex))
		gate.(*sync.Mutex).Lock()
		defer gate.(*sync.Mutex).Unlock()

		pool.mu.Lock()
		if pool.stopped || !pool.warmupEnabled.Load() {
			pool.mu.Unlock()
			return
		}
		if existing := pool.procs[provider.ID]; existing != nil && existing.Alive() {
			pool.mu.Unlock()
			return
		}
		pool.mu.Unlock()

		started, err := startACPProcess(pool.cfg, provider, pool.permHandler)
		if err != nil {
			return
		}

		pool.mu.Lock()
		defer pool.mu.Unlock()
		if pool.stopped {
			started.Close()
			return
		}
		if existing := pool.procs[provider.ID]; existing != nil && existing.Alive() {
			started.Close()
			return
		}
		pool.procs[provider.ID] = started
		pool.scheduleIdleLocked(provider.ID, started)
	}()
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
		started, err := startACPProcess(pool.cfg, provider, pool.permHandler)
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

func (pool *ACPPool) Invalidate(providerID string, proc *acpProcess) {
	if proc == nil {
		return
	}
	pool.mu.Lock()
	if pool.procs[providerID] == proc {
		if proc.idle != nil {
			proc.idle.Stop()
			proc.idle = nil
		}
		delete(pool.procs, providerID)
	}
	pool.mu.Unlock()
	proc.Close()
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

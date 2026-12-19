package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const defaultApprovalTimeout = 30 * time.Second

// PermissionOption 对应 ACP session/request_permission 的候选项。
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// PermissionRequest 是展示给本机 App / HUD 的待审批请求快照。
type PermissionRequest struct {
	ID        string             `json:"id"`
	SessionID string             `json:"session_id,omitempty"`
	RunID     string             `json:"run_id,omitempty"`
	Agent     string             `json:"agent"`
	Title     string             `json:"title"`
	Options   []PermissionOption `json:"options,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
	ExpiresAt time.Time          `json:"expires_at"`
}

type pendingApproval struct {
	req           PermissionRequest
	allowOptionID string
	decisionCh    chan bool
}

// ApprovalHub 管理 ACP 运行时的双向人工审批，默认 fail-closed（无本机订阅或超时即拒绝）。
type ApprovalHub struct {
	mu      sync.Mutex
	timeout time.Duration
	pending map[string]*pendingApproval
}

func newApprovalHub() *ApprovalHub {
	return &ApprovalHub{
		timeout: defaultApprovalTimeout,
		pending: make(map[string]*pendingApproval),
	}
}

func cancelledPermissionOutcome() map[string]any {
	return map[string]any{
		"outcome": map[string]any{
			"outcome": "cancelled",
		},
	}
}

func selectedPermissionOutcome(optionID string) map[string]any {
	return map[string]any{
		"outcome": map[string]any{
			"outcome":  "selected",
			"optionId": optionID,
		},
	}
}

func (mgr *Manager) hasHUDSubscribers() bool {
	mgr.subMu.Lock()
	defer mgr.subMu.Unlock()
	return len(mgr.subscribers) > 0
}

func (mgr *Manager) findRunBySession(sessionID string) *RunRecord {
	if sessionID == "" {
		return nil
	}
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	for _, rec := range mgr.runs {
		rec.mu.Lock()
		match := rec.SessionID == sessionID && (rec.Status == "running" || rec.Status == "starting")
		rec.mu.Unlock()
		if match {
			return rec
		}
	}
	return nil
}

func (mgr *Manager) findRunIDBySession(sessionID string) string {
	if rec := mgr.findRunBySession(sessionID); rec != nil {
		return rec.ID
	}
	return ""
}

func selectAllowOptionID(options []PermissionOption) string {
	// 优先选择明确的 allow_once，其次匹配其他 allow（排除 reject/deny），绝不盲选 options[0]。
	fallbackAllow := ""
	for _, opt := range options {
		kind := strings.ToLower(strings.TrimSpace(opt.Kind))
		name := strings.ToLower(strings.TrimSpace(opt.Name))
		if strings.Contains(kind, "reject") || strings.Contains(kind, "deny") || strings.Contains(name, "reject") || strings.Contains(name, "deny") {
			continue
		}
		if kind == "allow_once" || strings.Contains(kind, "allow_once") {
			return opt.OptionID
		}
		if fallbackAllow == "" && (strings.Contains(kind, "allow") || strings.Contains(name, "allow")) {
			fallbackAllow = opt.OptionID
		}
	}
	return fallbackAllow
}

func (mgr *Manager) recordPermissionNote(sessionID, code, detail string) {
	rec := mgr.findRunBySession(sessionID)
	if rec == nil {
		return
	}
	note := fmt.Sprintf("%s: %s", code, detail)
	rec.mu.Lock()
	rec.lastPermissionIssue = note
	rec.mu.Unlock()
	mgr.appendEvent(rec, "system", note)
}

func (mgr *Manager) handleACPPermission(providerID string, rawParams json.RawMessage) map[string]any {
	var parsed struct {
		SessionID string `json:"sessionId"`
		Title     string `json:"title"`
		ToolCall  struct {
			Title string `json:"title"`
			Kind  string `json:"kind"`
		} `json:"toolCall"`
		Options []PermissionOption `json:"options"`
	}
	_ = json.Unmarshal(rawParams, &parsed)

	title := strings.TrimSpace(parsed.ToolCall.Title)
	if title == "" {
		title = strings.TrimSpace(parsed.Title)
	}
	if title == "" {
		title = "请求执行需要人工确认的操作"
	}

	if !mgr.hasHUDSubscribers() {
		mgr.recordPermissionNote(parsed.SessionID, "approval_unavailable", "no local HUD/App subscriber connected for: "+clipText(title, 120))
		return cancelledPermissionOutcome()
	}

	allowOptionID := selectAllowOptionID(parsed.Options)
	if allowOptionID == "" {
		mgr.recordPermissionNote(parsed.SessionID, "permission_denied", "no explicit allow option offered by provider for: "+clipText(title, 120))
		return cancelledPermissionOutcome()
	}

	now := time.Now()
	timeout := mgr.approvals.timeout
	if timeout <= 0 {
		timeout = defaultApprovalTimeout
	}
	req := PermissionRequest{
		ID:        "perm_" + randomRunID(),
		SessionID: parsed.SessionID,
		RunID:     mgr.findRunIDBySession(parsed.SessionID),
		Agent:     providerID,
		Title:     clipText(title, 200),
		Options:   parsed.Options,
		CreatedAt: now,
		ExpiresAt: now.Add(timeout),
	}
	entry := &pendingApproval{
		req:           req,
		allowOptionID: allowOptionID,
		decisionCh:    make(chan bool, 1),
	}

	mgr.approvals.mu.Lock()
	mgr.approvals.pending[req.ID] = entry
	mgr.approvals.mu.Unlock()

	mgr.broadcast(HUDUpdate{
		Type:   "permission_request",
		RunID:  req.RunID,
		Agent:  req.Agent,
		Status: "pending",
		Kind:   req.ID,
		Text:   req.Title,
		TS:     now.UnixMilli(),
	})

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	allowed := false
	select {
	case allowed = <-entry.decisionCh:
	case <-timer.C:
		mgr.approvals.mu.Lock()
		delete(mgr.approvals.pending, req.ID)
		mgr.approvals.mu.Unlock()
		mgr.recordPermissionNote(parsed.SessionID, "approval_timed_out", fmt.Sprintf("permission timed out after %s: %s", timeout, clipText(title, 120)))
		mgr.broadcast(HUDUpdate{
			Type:   "permission_resolved",
			RunID:  req.RunID,
			Agent:  req.Agent,
			Status: "timed_out",
			Kind:   req.ID,
			TS:     time.Now().UnixMilli(),
		})
		return cancelledPermissionOutcome()
	}

	if allowed && entry.allowOptionID != "" {
		return selectedPermissionOutcome(entry.allowOptionID)
	}
	mgr.recordPermissionNote(parsed.SessionID, "permission_denied", "rejected by local user: "+clipText(title, 120))
	return cancelledPermissionOutcome()
}

// ListPendingPermissions 返回当前等待本机审批的请求列表。
func (mgr *Manager) ListPendingPermissions() []PermissionRequest {
	mgr.approvals.mu.Lock()
	defer mgr.approvals.mu.Unlock()
	out := make([]PermissionRequest, 0, len(mgr.approvals.pending))
	now := time.Now()
	for id, item := range mgr.approvals.pending {
		if now.After(item.req.ExpiresAt) {
			delete(mgr.approvals.pending, id)
			continue
		}
		out = append(out, item.req)
	}
	return out
}

// ResolvePermission 由本机 HUD / Mac App 提交用户审批决策。
func (mgr *Manager) ResolvePermission(id string, allow bool) (PermissionRequest, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return PermissionRequest{}, errors.New("permission id is required")
	}
	mgr.approvals.mu.Lock()
	entry, ok := mgr.approvals.pending[id]
	if ok {
		delete(mgr.approvals.pending, id)
	}
	mgr.approvals.mu.Unlock()
	if !ok {
		return PermissionRequest{}, fmt.Errorf("permission request %q not found or already resolved", id)
	}

	select {
	case entry.decisionCh <- allow:
	default:
	}

	decision := "rejected"
	if allow {
		decision = "allowed"
	}
	mgr.broadcast(HUDUpdate{
		Type:   "permission_resolved",
		RunID:  entry.req.RunID,
		Agent:  entry.req.Agent,
		Status: decision,
		Kind:   entry.req.ID,
		TS:     time.Now().UnixMilli(),
	})
	return entry.req, nil
}

// RequestCommandApproval 将宿主 shell_exec 命中 ask 策略的命令接入本机 App 实时审批横幅。
func (mgr *Manager) RequestCommandApproval(ctx context.Context, command, cwd, rule string) (bool, string) {
	if !mgr.hasHUDSubscribers() {
		return false, "no_desktop_subscriber"
	}
	now := time.Now()
	timeout := mgr.approvals.timeout
	if timeout <= 0 {
		timeout = defaultApprovalTimeout
	}
	title := "宿主命令审批：" + clipText(strings.TrimSpace(command), 160)
	if cwd != "" {
		title += " (" + cwd + ")"
	}
	reqID := "perm_cmd_" + randomRunID()[4:]
	req := PermissionRequest{
		ID:        reqID,
		Agent:     "shell",
		Title:     title,
		CreatedAt: now,
		ExpiresAt: now.Add(timeout),
	}
	entry := &pendingApproval{
		req:        req,
		decisionCh: make(chan bool, 1),
	}
	mgr.approvals.mu.Lock()
	mgr.approvals.pending[reqID] = entry
	mgr.approvals.mu.Unlock()

	mgr.broadcast(HUDUpdate{
		Type:  "permission_request",
		Agent: "shell",
		Kind:  reqID,
		Text:  title,
		TS:    now.UnixMilli(),
	})

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case allowed := <-entry.decisionCh:
		if allowed {
			return true, "approved"
		}
		return false, "rejected"
	case <-timer.C:
		mgr.approvals.mu.Lock()
		delete(mgr.approvals.pending, reqID)
		mgr.approvals.mu.Unlock()
		return false, "timed_out"
	case <-ctx.Done():
		mgr.approvals.mu.Lock()
		delete(mgr.approvals.pending, reqID)
		mgr.approvals.mu.Unlock()
		return false, "cancelled"
	}
}

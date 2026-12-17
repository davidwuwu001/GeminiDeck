package agent

import (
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

func (mgr *Manager) findRunIDBySession(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	for _, rec := range mgr.runs {
		rec.mu.Lock()
		match := rec.SessionID == sessionID && (rec.Status == "running" || rec.Status == "starting")
		id := rec.ID
		rec.mu.Unlock()
		if match {
			return id
		}
	}
	return ""
}

func (mgr *Manager) handleACPPermission(providerID string, rawParams json.RawMessage) map[string]any {
	if !mgr.hasHUDSubscribers() {
		return cancelledPermissionOutcome()
	}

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

	allowOptionID := ""
	for _, opt := range parsed.Options {
		kind := strings.ToLower(strings.TrimSpace(opt.Kind))
		name := strings.ToLower(strings.TrimSpace(opt.Name))
		if strings.Contains(kind, "allow_once") || strings.Contains(kind, "allow") || strings.Contains(name, "allow") {
			allowOptionID = opt.OptionID
			break
		}
	}
	if allowOptionID == "" && len(parsed.Options) > 0 {
		allowOptionID = parsed.Options[0].OptionID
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

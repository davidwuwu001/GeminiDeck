package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func (mgr *Manager) appendEvent(rec *RunRecord, kind, text string) {
	rec.mu.Lock()
	rec.seq++
	seq := rec.seq
	ev := RunEvent{
		Seq:  seq,
		TS:   time.Now().UnixMilli(),
		Kind: kind,
		Text: text,
	}
	if kind == "message" {
		rec.messageBuf.WriteString(text)
	}
	if kind == "tool" || kind == "system" {
		rec.lastActivity = clipText(text, 140)
	}
	rec.events = append(rec.events, ev)
	if len(rec.events) > maxLogEvents {
		rec.events = rec.events[len(rec.events)-maxLogEvents:]
	}
	if rec.logFile != nil {
		if line, err := json.Marshal(ev); err == nil {
			_, _ = rec.logFile.Write(append(line, '\n'))
		}
	}
	status := rec.Status
	rec.mu.Unlock()

	mgr.broadcast(HUDUpdate{
		Type:   "event",
		RunID:  rec.ID,
		Agent:  rec.Agent,
		Status: status,
		Kind:   kind,
		Text:   clipText(text, 240),
		TS:     ev.TS,
	})
}

func (mgr *Manager) waitForRuns(ctx context.Context, recs []*RunRecord, timeout time.Duration, mode string) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	if mode == "any" {
		anyDone := make(chan struct{}, len(recs))
		for _, rec := range recs {
			select {
			case <-rec.doneCh:
				return
			default:
				go func(ch chan struct{}) {
					select {
					case <-ch:
						select {
						case anyDone <- struct{}{}:
						default:
						}
					case <-ctx.Done():
					}
				}(rec.doneCh)
			}
		}
		select {
		case <-anyDone:
		case <-deadline.C:
		case <-ctx.Done():
		}
		return
	}

	for _, rec := range recs {
		select {
		case <-rec.doneCh:
		case <-deadline.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (mgr *Manager) summarizeRun(rec *RunRecord) map[string]any {
	return mgr.summarizeRunWithOptions(rec, false)
}

func (mgr *Manager) summarizeRunWithOptions(rec *RunRecord, includeDiff bool) map[string]any {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	end := rec.FinishedAt
	if end.IsZero() {
		end = time.Now()
	}
	summary := map[string]any{
		"run_id":     rec.ID,
		"agent":      rec.Agent,
		"engine":     rec.EngineUsed,
		"project":    rec.Project,
		"status":     rec.Status,
		"elapsed_ms": end.Sub(rec.StartedAt).Milliseconds(),
	}
	if rec.Model != "" {
		summary["model"] = rec.Model
	}
	if rec.Mode != "" {
		summary["mode"] = rec.Mode
	}
	if len(rec.FallbackHistory) > 0 {
		summary["fallback_history"] = append([]string(nil), rec.FallbackHistory...)
	}
	if rec.SessionID != "" {
		summary["session_id"] = rec.SessionID
	}
	if rec.WorktreeBranch != "" {
		summary["worktree_branch"] = rec.WorktreeBranch
		summary["worktree_cwd"] = rec.Cwd
	}
	msg := strings.TrimSpace(rec.messageBuf.String())
	if msg != "" {
		summary["summary"] = clipText(msg, maxSummaryChars)
	} else if rec.lastActivity != "" {
		summary["live_activity"] = rec.lastActivity
	}
	if rec.Status == "running" || rec.Status == "starting" {
		if n := len(rec.events); n > 0 {
			start := max(0, n-4)
			recent := make([]string, 0, n-start)
			for _, ev := range rec.events[start:] {
				recent = append(recent, fmt.Sprintf("[%s] %s", ev.Kind, clipText(strings.TrimSpace(ev.Text), 120)))
			}
			summary["recent_events"] = recent
		}
		summary["next_action"] = fmt.Sprintf("call agent_manage(action:'wait', run_ids:[%q])", rec.ID)
	}
	if len(rec.ChangedFiles) > 0 {
		summary["changed_files"] = rec.ChangedFiles
	}
	if rec.ChangeScope != "" {
		summary["change_scope"] = rec.ChangeScope
	}
	if rec.ChangeWarning != "" {
		summary["change_warning"] = rec.ChangeWarning
	}
	if includeDiff && rec.Status != "running" && rec.Status != "starting" && rec.diffCache != "" {
		diffText := rec.diffCache
		if len(diffText) > maxInlineDiffChars {
			diffText = diffText[:maxInlineDiffChars] + "\n...[diff truncated; call agent_manage(action:'diff') for full output]..."
		}
		summary["diff"] = diffText
	}
	if rec.RequestID != "" {
		summary["request_id"] = rec.RequestID
	}
	if rec.TaskKey != "" {
		summary["task_id"] = rec.TaskKey
	}
	if rec.VerifyResult != nil {
		summary["verify"] = rec.VerifyResult
	}
	if rec.Timings.hasAny() {
		summary["timings"] = rec.Timings
	}
	if rec.Error != "" {
		summary["error"] = clipText(rec.Error, 600)
	}
	if rec.Status == "failed" || rec.Status == "timed_out" || rec.Status == "cancelled" || rec.Status == "skipped" {
		if detail := classifyRunError(rec.Status, rec.Error, rec.Agent); detail != nil {
			summary["error_code"] = detail.Code
			summary["retryable"] = detail.Retryable
			summary["suggested_action"] = detail.SuggestedAction
		}
	}
	return summary
}

func (mgr *Manager) getRun(id string) (*RunRecord, bool) {
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	rec, ok := mgr.runs[id]
	return rec, ok
}

func shouldFallbackToCLI(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.HasPrefix(msg, "spawn acp ") ||
		strings.HasPrefix(msg, "acp initialize ") ||
		strings.HasPrefix(msg, "acp session/new ")
}

func clipText(s string, maxChars int) string {
	if len(s) <= maxChars {
		return s
	}
	return s[:maxChars] + "...[truncated]"
}

func randomRunID() string {
	buf := make([]byte, 5)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

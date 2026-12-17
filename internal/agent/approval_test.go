package agent

import (
	"encoding/json"
	"testing"
	"time"
)

func TestApprovalHubFailClosedWithoutSubscriberAndInteractiveAllowReject(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()
	mgr.approvals.timeout = 200 * time.Millisecond

	params := json.RawMessage(`{"sessionId":"s1","toolCall":{"title":"Edit workspace.go"},"options":[{"optionId":"opt_allow","name":"Allow once","kind":"allow_once"},{"optionId":"opt_reject","name":"Reject","kind":"reject_once"}]}`)

	// 1. No subscriber -> immediate fail-closed cancel
	out := mgr.handleACPPermission("claude", params)
	if out["outcome"].(map[string]any)["outcome"] != "cancelled" {
		t.Fatalf("expected cancelled without subscriber, got %+v", out)
	}

	// 2. With subscriber -> interactive allow selects opt_allow
	subCh, unsub := mgr.SubscribeHUD()
	defer unsub()

	resCh := make(chan map[string]any, 1)
	go func() {
		resCh <- mgr.handleACPPermission("claude", params)
	}()

	var permID string
	select {
	case ev := <-subCh:
		if ev.Type != "permission_request" {
			t.Fatalf("expected permission_request event, got %+v", ev)
		}
		permID = ev.Kind
	case <-time.After(time.Second):
		t.Fatal("did not receive permission_request event")
	}

	if pending := mgr.ListPendingPermissions(); len(pending) != 1 || pending[0].ID != permID {
		t.Fatalf("unexpected pending permissions: %+v", pending)
	}
	if _, err := mgr.ResolvePermission(permID, true); err != nil {
		t.Fatalf("ResolvePermission allow: %v", err)
	}
	got := <-resCh
	outcome := got["outcome"].(map[string]any)
	if outcome["outcome"] != "selected" || outcome["optionId"] != "opt_allow" {
		t.Fatalf("expected selected opt_allow, got %+v", got)
	}

	// 3. Timeout auto-cancels
	outTimeout := mgr.handleACPPermission("claude", params)
	if outTimeout["outcome"].(map[string]any)["outcome"] != "cancelled" {
		t.Fatalf("expected cancelled on timeout, got %+v", outTimeout)
	}
}

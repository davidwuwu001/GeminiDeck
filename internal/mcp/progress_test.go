package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAcceptsStream(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"application/json", false},
		{"text/event-stream", true},
		{"application/json, text/event-stream", true},
		{"text/event-stream;q=0.5", true},
		{"text/event-stream;q=0", false},
		{"text/event-stream;q=1.5", false},
		{"text/event-stream;q=invalid", false},
		{"not/a/valid;media", false},
	}
	for _, tc := range cases {
		if got := acceptsStream(tc.header); got != tc.want {
			t.Errorf("acceptsStream(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestWriteMessageJSONAndSSE(t *testing.T) {
	jsonRec := httptest.NewRecorder()
	writeMessage(jsonRec, map[string]any{"ok": true})
	if ct := jsonRec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("unexpected content-type: %q", ct)
	}
	var decoded map[string]any
	if err := json.Unmarshal(jsonRec.Body.Bytes(), &decoded); err != nil || decoded["ok"] != true {
		t.Fatalf("unexpected json body: %q (err=%v)", jsonRec.Body.String(), err)
	}

	sseRec := httptest.NewRecorder()
	sseRec.Header().Set("Content-Type", "text/event-stream")
	writeMessage(sseRec, map[string]any{"ok": true})
	body := sseRec.Body.String()
	if !strings.HasPrefix(body, "event: message\ndata: ") || !strings.HasSuffix(body, "\n\n") {
		t.Fatalf("unexpected sse framing: %q", body)
	}
}

func TestStartProgressNoOpWithoutStreamOrValidToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	stop := startProgress(rec, req, json.RawMessage(`"tok-1"`))
	stop()
	if rec.Body.Len() != 0 {
		t.Fatalf("expected no output when client does not accept SSE, got %q", rec.Body.String())
	}

	reqSSE := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	reqSSE.Header.Set("Accept", "text/event-stream")
	recInvalid := httptest.NewRecorder()
	stopInvalid := startProgress(recInvalid, reqSSE, json.RawMessage(`null`))
	stopInvalid()
	if recInvalid.Body.Len() != 0 {
		t.Fatalf("expected no output for invalid progressToken, got %q", recInvalid.Body.String())
	}
}

func TestStartProgressEmitsInitialNotificationAndStopsCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil).WithContext(ctx)
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()

	stop := startProgress(rec, req, json.RawMessage(`"req-42"`))
	stop()
	stop() // idempotent via sync.OnceFunc

	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store, no-transform" {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"method":"notifications/progress"`) || !strings.Contains(body, `"progressToken":"req-42"`) {
		t.Fatalf("missing initial progress notification: %q", body)
	}

	// Verify live status callback is included in progress message.
	recLive := httptest.NewRecorder()
	stopLive := startProgress(recLive, req, json.RawMessage(`"req-43"`), func() string { return "codex: running go test" })
	stopLive()
	if !strings.Contains(recLive.Body.String(), "codex: running go test") {
		t.Fatalf("expected live status in progress notification, got %q", recLive.Body.String())
	}
}

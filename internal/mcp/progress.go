package mcp

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

func acceptsStream(header string) bool {
	for _, entry := range strings.Split(header, ",") {
		media, params, err := mime.ParseMediaType(strings.TrimSpace(entry))
		if err != nil || media != "text/event-stream" {
			continue
		}
		quality, specified := params["q"]
		if !specified {
			return true
		}
		if value, parseErr := strconv.ParseFloat(quality, 64); parseErr == nil && value > 0 && value <= 1 {
			return true
		}
	}
	return false
}

func writeMessage(w http.ResponseWriter, msg any) {
	if w.Header().Get("Content-Type") == "text/event-stream" {
		data, err := json.Marshal(msg)
		if err == nil {
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", data)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(msg)
}

func startProgress(w http.ResponseWriter, r *http.Request, token json.RawMessage, statusFn ...func() string) func() {
	flusher, ok := w.(http.Flusher)
	if !ok || len(token) == 0 || !strings.ContainsRune("\"-0123456789", rune(token[0])) || !acceptsStream(r.Header.Get("Accept")) {
		return func() {}
	}
	var getStatus func() string
	if len(statusFn) > 0 {
		getStatus = statusFn[0]
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	send := func(elapsed int) {
		msg := fmt.Sprintf("已等待 %d 秒", elapsed)
		if getStatus != nil {
			if live := strings.TrimSpace(getStatus()); live != "" {
				msg = fmt.Sprintf("已等待 %d 秒 · %s", elapsed, live)
			}
		}
		writeMessage(w, map[string]any{"jsonrpc": "2.0", "method": "notifications/progress", "params": map[string]any{"progressToken": token, "progress": elapsed, "message": msg}})
		flusher.Flush()
	}
	send(0)
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for elapsed := 5; ; elapsed += 5 {
			select {
			case <-done:
				return
			case <-r.Context().Done():
				return
			case <-tick.C:
				send(elapsed)
			}
		}
	}()
	return sync.OnceFunc(func() { close(done); <-stopped })
}

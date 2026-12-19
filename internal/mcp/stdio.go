package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	maxStdioLineBytes   = 8 * 1024 * 1024
	maxStdioConcurrency = 32
)

// StdioBridgeConfig configures the thin stdio <-> Streamable HTTP bridge.
// All diagnostics must go to Stderr; stdout is reserved exclusively for NDJSON JSON-RPC frames.
type StdioBridgeConfig struct {
	Endpoint     string
	BearerToken  string
	HTTPClient   *http.Client
	EnsureDaemon func(ctx context.Context) error
	Stderr       io.Writer
}

type stdioBridge struct {
	cfg      StdioBridgeConfig
	client   *http.Client
	stderr   io.Writer
	out      io.Writer
	outMu    sync.Mutex
	ensureMu sync.Mutex
}

// RunStdioBridge relays newline-delimited JSON-RPC messages from in to a local
// AgentMesh HTTP daemon and streams JSON / SSE responses (including
// notifications/progress) back to out.
func RunStdioBridge(ctx context.Context, cfg StdioBridgeConfig, in io.Reader, out io.Writer) error {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return errors.New("stdio bridge endpoint is required")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				DialContext: (&net.Dialer{
					Timeout:   5 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     90 * time.Second,
			},
		}
	}
	stderr := cfg.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	b := &stdioBridge{
		cfg:    cfg,
		client: client,
		stderr: stderr,
		out:    out,
	}

	reader := bufio.NewReaderSize(in, 64*1024)
	sem := make(chan struct{}, maxStdioConcurrency)
	var wg sync.WaitGroup

	for {
		line, err := readLineLimited(reader, maxStdioLineBytes)
		if err != nil && !errors.Is(err, io.EOF) {
			if errors.Is(err, errLineTooLong) {
				b.writeError(nil, -32700, "JSON-RPC message exceeds 8MB limit")
				continue
			}
			b.logf("stdin read error: %v", err)
			break
		}

		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			payload := append([]byte(nil), trimmed...)
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				wg.Wait()
				return ctx.Err()
			}
			wg.Add(1)
			go func(msg []byte) {
				defer wg.Done()
				defer func() { <-sem }()
				b.handleMessage(ctx, msg)
			}(payload)
		}

		if errors.Is(err, io.EOF) {
			break
		}
	}

	wg.Wait()
	return nil
}

// ServeStdio exposes this Server directly over stdio (--standalone mode)
// using an in-memory streaming RoundTripper so both JSON and SSE progress
// streams reuse the exact same MCP handler with zero socket binds (sandbox-safe).
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer, stderr io.Writer) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", s.handlePostAuthorized)

	return RunStdioBridge(ctx, StdioBridgeConfig{
		Endpoint:   "http://in-memory.local/mcp",
		HTTPClient: &http.Client{Transport: &inMemoryRoundTripper{handler: mux}},
		Stderr:     stderr,
	}, in, out)
}

type inMemoryRoundTripper struct {
	handler http.Handler
}

func (rt *inMemoryRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	pr, pw := io.Pipe()
	rw := &pipeResponseWriter{
		header:       make(http.Header),
		pw:           pw,
		headersReady: make(chan struct{}),
	}
	go func() {
		defer pw.Close()
		defer rw.commit(http.StatusOK)
		rt.handler.ServeHTTP(rw, req)
	}()

	select {
	case <-rw.headersReady:
		return &http.Response{
			StatusCode: rw.status,
			Header:     rw.header.Clone(),
			Body:       pr,
			Request:    req,
		}, nil
	case <-req.Context().Done():
		_ = pr.Close()
		return nil, req.Context().Err()
	}
}

type pipeResponseWriter struct {
	header       http.Header
	pw           *io.PipeWriter
	status       int
	once         sync.Once
	headersReady chan struct{}
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }

func (w *pipeResponseWriter) commit(code int) {
	w.once.Do(func() {
		w.status = code
		close(w.headersReady)
	})
}

func (w *pipeResponseWriter) WriteHeader(code int) {
	w.commit(code)
}

func (w *pipeResponseWriter) Write(p []byte) (int, error) {
	w.commit(http.StatusOK)
	return w.pw.Write(p)
}

func (w *pipeResponseWriter) Flush() {
	w.commit(http.StatusOK)
}

var errLineTooLong = errors.New("line exceeds maximum size")

func readLineLimited(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > limit {
			// Drain remainder of oversized line so subsequent frames stay aligned.
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			return nil, errLineTooLong
		}
		buf = append(buf, chunk...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return buf, err
		}
	}
}

func (b *stdioBridge) handleMessage(ctx context.Context, raw []byte) {
	var envelope struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		b.writeError(nil, -32700, "invalid JSON")
		return
	}
	hasID := len(envelope.ID) > 0 && string(envelope.ID) != "null"

	resp, err := b.postWithAutoStart(ctx, raw)
	if err != nil {
		b.logf("bridge POST %s failed (%s): %v", b.cfg.Endpoint, envelope.Method, err)
		if hasID {
			b.writeError(envelope.ID, -32000, fmt.Sprintf("AgentMesh daemon unreachable (%v)", err))
		}
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if hasID {
			b.writeError(envelope.ID, -32001, "AgentMesh local auth failed; verify ~/.local/state/agentmesh/auth-secret.json or grant full file access")
		}
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if hasID {
			b.writeError(envelope.ID, -32000, fmt.Sprintf("AgentMesh daemon HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodySnippet))))
		}
		return
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		if err := b.relaySSE(resp.Body); err != nil && !errors.Is(err, io.EOF) {
			b.logf("SSE relay error (%s): %v", envelope.Method, err)
		}
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxStdioLineBytes))
	if err != nil {
		if hasID {
			b.writeError(envelope.ID, -32000, fmt.Sprintf("read daemon response: %v", err))
		}
		return
	}
	if !hasID {
		return
	}
	b.writeCompactJSON(body)
}

func (b *stdioBridge) postWithAutoStart(ctx context.Context, raw []byte) (*http.Response, error) {
	resp, err := b.doPost(ctx, raw)
	if err == nil || b.cfg.EnsureDaemon == nil || ctx.Err() != nil {
		return resp, err
	}

	b.ensureMu.Lock()
	ensureErr := b.cfg.EnsureDaemon(ctx)
	b.ensureMu.Unlock()
	if ensureErr != nil {
		b.logf("auto-start daemon failed: %v", ensureErr)
		return nil, err
	}
	return b.doPost(ctx, raw)
}

func (b *stdioBridge) doPost(ctx context.Context, raw []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.cfg.Endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if b.cfg.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BearerToken)
	}
	return b.client.Do(req)
}

func (b *stdioBridge) relaySSE(r io.Reader) error {
	reader := bufio.NewReaderSize(r, 32*1024)
	var dataLines []string
	flushEvent := func() {
		if len(dataLines) == 0 {
			return
		}
		joined := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		if joined != "" {
			b.writeCompactJSON([]byte(joined))
		}
	}

	for {
		line, err := reader.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			flushEvent()
		} else if strings.HasPrefix(trimmed, "data:") {
			val := strings.TrimPrefix(trimmed, "data:")
			val = strings.TrimPrefix(val, " ")
			dataLines = append(dataLines, val)
		}
		if err != nil {
			flushEvent()
			return err
		}
	}
}

func (b *stdioBridge) writeCompactJSON(raw []byte) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err == nil {
		b.writeLine(compact.Bytes())
		return
	}
	// Fallback: strip embedded newlines to preserve NDJSON framing.
	sanitized := bytes.ReplaceAll(trimmed, []byte("\n"), []byte(" "))
	sanitized = bytes.ReplaceAll(sanitized, []byte("\r"), nil)
	b.writeLine(sanitized)
}

func (b *stdioBridge) writeError(id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
	if err == nil {
		b.writeLine(frame)
	}
}

func (b *stdioBridge) writeLine(line []byte) {
	b.outMu.Lock()
	defer b.outMu.Unlock()
	_, _ = b.out.Write(line)
	_, _ = b.out.Write([]byte("\n"))
}

func (b *stdioBridge) logf(format string, args ...any) {
	if b.stderr != nil {
		_, _ = fmt.Fprintf(b.stderr, "[agentmesh stdio] "+format+"\n", args...)
	}
}

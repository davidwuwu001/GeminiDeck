package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxRequestIDLen    = 128
	maxPersistedRuns   = 200
	maxRequestFileByte = 1 << 20
)

// requestRecord 是持久化的请求映射：同一 request_id 只允许创建一次任务，
// 重启后仍能返回原 run_id 而不重放。
type requestRecord struct {
	RequestID string    `json:"request_id"`
	Payload   string    `json:"payload"`
	CreatedAt time.Time `json:"created_at"`
	RunIDs    []string  `json:"run_ids"`
	Done      bool      `json:"done"`

	ready chan struct{} `json:"-"`
}

func newRequestRecord(requestID, payload string) *requestRecord {
	return &requestRecord{RequestID: requestID, Payload: payload, CreatedAt: time.Now(), ready: make(chan struct{})}
}

// markReady 在创建阶段结束（成功或失败）后唤醒同 ID 的等待方。
func (rec *requestRecord) markReady() {
	if rec == nil {
		return
	}
	select {
	case <-rec.ready:
	default:
		close(rec.ready)
	}
}

func requestFileName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return "req-" + hex.EncodeToString(sum[:]) + ".json"
}

// requestPayload 只取参与语义相等的字段，忽略 wait_secs 与 async 以便同一任务
// 以同步或异步方式重复提交时仍可复用。
func requestPayload(req RunRequest) string {
	type plainTask struct {
		ID          string
		Agent       string
		Project     string
		Instruction string
		SessionID   string
		Model       string
		Mode        string
		Worktree    bool
		Engine      string
		TimeoutSecs int
		DependsOn   []string
		VerifyCmd   string
		MaxRetries  int
	}
	tasks := make([]plainTask, 0, len(req.Tasks))
	for _, spec := range req.Tasks {
		tasks = append(tasks, plainTask{
			ID:          spec.ID,
			Agent:       spec.Agent,
			Project:     spec.Project,
			Instruction: spec.Instruction,
			SessionID:   spec.SessionID,
			Model:       spec.Model,
			Mode:        spec.Mode,
			Worktree:    spec.Worktree,
			Engine:      spec.Engine,
			TimeoutSecs: spec.TimeoutSecs,
			DependsOn:   spec.DependsOn,
			VerifyCmd:   spec.VerifyCmd,
			MaxRetries:  spec.MaxRetries,
		})
	}
	raw, _ := json.Marshal(tasks)
	return string(raw)
}

// replayRequest 返回 handled=true 表示该请求已处理（复用或拒绝），调用方应直接返回。
func (mgr *Manager) replayRequest(ctx context.Context, requestID string, req RunRequest, waitSecs int) (handled bool, result map[string]any, err error) {
	mgr.reqMu.Lock()
	if existing, ok := mgr.requestRuns[requestID]; ok {
		if existing.Payload != requestPayload(req) {
			mgr.reqMu.Unlock()
			return true, nil, fmt.Errorf("request_id %q already used with different payload", requestID)
		}
		mgr.reqMu.Unlock()
		result, err = mgr.awaitExistingRequest(ctx, requestID, existing, req, waitSecs)
		return true, result, err
	}
	persisted, err := mgr.loadRequest(requestID)
	if err == nil {
		if persisted.Payload != requestPayload(req) {
			mgr.reqMu.Unlock()
			return true, nil, fmt.Errorf("request_id %q already used with different payload", requestID)
		}
		mgr.requestRuns[requestID] = persisted
		mgr.reqMu.Unlock()
		result, err = mgr.awaitExistingRequest(ctx, requestID, persisted, req, waitSecs)
		return true, result, err
	}
	mgr.requestRuns[requestID] = newRequestRecord(requestID, requestPayload(req))
	mgr.reqMu.Unlock()
	return false, nil, nil
}

// awaitExistingRequest 等待并发中的同 ID 请求完成创建，再返回同一批 run。
func (mgr *Manager) awaitExistingRequest(ctx context.Context, requestID string, existing *requestRecord, req RunRequest, waitSecs int) (map[string]any, error) {
	if existing.ready == nil {
		existing.ready = make(chan struct{})
		existing.markReady()
	}
	select {
	case <-existing.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(30 * time.Second):
		return nil, errors.New("request_id is pending; retry later")
	}

	mgr.reqMu.Lock()
	runIDs := append([]string(nil), existing.RunIDs...)
	mgr.reqMu.Unlock()
	if len(runIDs) == 0 {
		return nil, errors.New("request_id is pending; retry later")
	}
	recs := make([]*RunRecord, 0, len(runIDs))
	for _, id := range runIDs {
		if rec, ok := mgr.getRun(id); ok {
			recs = append(recs, rec)
		}
	}
	if len(recs) == 0 {
		return nil, errors.New("request_id has no recoverable runs")
	}
	if !req.Async && waitSecs > 0 {
		mgr.waitForRuns(ctx, recs, time.Duration(waitSecs)*time.Second, "all")
	}
	return mgr.runResponse(recs, requestID, req.Async, req.IncludeDiff), nil
}

func runIDs(recs []*RunRecord) []string {
	ids := make([]string, 0, len(recs))
	for _, rec := range recs {
		ids = append(ids, rec.ID)
	}
	return ids
}

func firstStatusLine(s string) string {
	if idx := strings.Index(s, "\n"); idx >= 0 {
		return s[:idx]
	}
	return s
}

func (mgr *Manager) runResponse(recs []*RunRecord, requestID string, async bool, includeDiff bool) map[string]any {
	summaries := make([]map[string]any, len(recs))
	for idx, rec := range recs {
		summaries[idx] = mgr.summarizeRunWithOptions(rec, includeDiff)
	}
	out := map[string]any{
		"runs":    summaries,
		"hud_url": mgr.cfg.PublicOrigin + "/hud",
	}
	if requestID != "" {
		out["request_id"] = requestID
	}
	if async {
		out["async"] = true
	}
	return out
}

// persistRun 以 0600 原子写入任务摘要，供重启后标记中断；不保存过程日志。
func (mgr *Manager) persistRun(rec *RunRecord) {
	rec.mu.Lock()
	snapshot := struct {
		ID            string     `json:"run_id"`
		Agent         string     `json:"agent"`
		Engine        string     `json:"engine"`
		Project       string     `json:"project"`
		Cwd           string     `json:"cwd"`
		SessionID     string     `json:"session_id,omitempty"`
		Model         string     `json:"model,omitempty"`
		Mode          string     `json:"mode,omitempty"`
		Instruction   string     `json:"instruction"`
		Status        string     `json:"status"`
		StartedAt     time.Time  `json:"started_at"`
		FinishedAt    time.Time  `json:"finished_at,omitempty"`
		Error         string     `json:"error,omitempty"`
		ChangedFiles  []FileStat `json:"changed_files,omitempty"`
		RequestID     string     `json:"request_id,omitempty"`
		ChangeScope   string     `json:"change_scope,omitempty"`
		ChangeWarning string     `json:"change_warning,omitempty"`
	}{
		ID:            rec.ID,
		Agent:         rec.Agent,
		Engine:        rec.EngineUsed,
		Project:       rec.Project,
		Cwd:           rec.Cwd,
		SessionID:     rec.SessionID,
		Model:         rec.Model,
		Mode:          rec.Mode,
		Instruction:   rec.Instruction,
		Status:        rec.Status,
		StartedAt:     rec.StartedAt,
		FinishedAt:    rec.FinishedAt,
		Error:         rec.Error,
		ChangedFiles:  rec.ChangedFiles,
		RequestID:     rec.RequestID,
		ChangeScope:   rec.ChangeScope,
		ChangeWarning: rec.ChangeWarning,
	}
	rec.mu.Unlock()
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	path := filepath.Join(mgr.runsDir, "run-"+snapshot.ID+".json")
	_ = atomicWriteFile(path, raw, 0o600)
}

func (mgr *Manager) persistRequest(rec *requestRecord) {
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	_ = atomicWriteFile(filepath.Join(mgr.runsDir, requestFileName(rec.RequestID)), raw, 0o600)
}

func (mgr *Manager) loadRequest(requestID string) (*requestRecord, error) {
	raw, err := os.ReadFile(filepath.Join(mgr.runsDir, requestFileName(requestID)))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxRequestFileByte {
		return nil, errors.New("request file too large")
	}
	var rec requestRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if rec.RequestID != requestID {
		return nil, errors.New("request file mismatch")
	}
	return &rec, nil
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// recoverPersistedRuns 在启动时读取任务摘要与请求映射：不重放任务，
// 未完成任务标记为 interrupted，已完成的保留结果供 diff/log 查询。
func (mgr *Manager) recoverPersistedRuns() {
	entries, err := os.ReadDir(mgr.runsDir)
	if err != nil {
		return
	}
	type recovered struct {
		run *RunRecord
		rec *requestRecord
	}
	_ = recovered{}
	runs := make([]*RunRecord, 0)
	requests := make(map[string]*requestRecord)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		switch {
		case strings.HasPrefix(name, "run-") && strings.HasSuffix(name, ".json"):
			raw, err := os.ReadFile(filepath.Join(mgr.runsDir, name))
			if err != nil || len(raw) > maxRequestFileByte {
				continue
			}
			var rec RunRecord
			if json.Unmarshal(raw, &rec) != nil {
				continue
			}
			if rec.ID == "" {
				continue
			}
			runs = append(runs, &rec)
		case strings.HasPrefix(name, "req-") && strings.HasSuffix(name, ".json"):
			raw, err := os.ReadFile(filepath.Join(mgr.runsDir, name))
			if err != nil || len(raw) > maxRequestFileByte {
				continue
			}
			var req requestRecord
			if json.Unmarshal(raw, &req) != nil || req.RequestID == "" {
				continue
			}
			requests[req.RequestID] = &req
		}
	}
	if len(runs) > maxPersistedRuns {
		sort.Slice(runs, func(i, j int) bool { return runs[i].StartedAt.After(runs[j].StartedAt) })
		runs = runs[:maxPersistedRuns]
	}
	for _, rec := range runs {
		if rec.Status == "running" || rec.Status == "starting" {
			rec.Status = "interrupted"
			rec.Error = "service restarted; task not replayed"
			rec.FinishedAt = time.Now()
			rec.ChangeScope = "uncertain"
			rec.ChangeWarning = "uncertain: interrupted by restart; workspace state not compared"
			mgr.persistRun(rec)
		}
		rec.doneCh = make(chan struct{})
		close(rec.doneCh)
		mgr.runs[rec.ID] = rec
	}
	for _, req := range requests {
		req.ready = make(chan struct{})
		req.markReady()
	}
	mgr.requestRuns = requests
}

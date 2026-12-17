package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

const (
	maxSummaryChars = 3200
	maxDiffChars    = 20000
	maxLogEvents    = 400
)

type TaskSpec struct {
	parent      *RunRecord
	ID          string   `json:"id,omitempty"`
	Agent       string   `json:"agent"`
	Project     string   `json:"project,omitempty"`
	Instruction string   `json:"instruction"`
	SessionID   string   `json:"session_id,omitempty"`
	Model       string   `json:"model,omitempty"`
	Mode        string   `json:"mode,omitempty"`
	Worktree    bool     `json:"worktree,omitempty"`
	Engine      string   `json:"engine,omitempty"`
	TimeoutSecs int      `json:"timeout_secs,omitempty"`
	DependsOn   []string `json:"depends_on,omitempty"`
	VerifyCmd   string   `json:"verify_cmd,omitempty"`
	MaxRetries  int      `json:"max_retries,omitempty"`
}

type RunRequest struct {
	Tasks     []TaskSpec `json:"tasks"`
	WaitSecs  int        `json:"wait_secs,omitempty"`
	RequestID string     `json:"request_id,omitempty"`
	Async     bool       `json:"async,omitempty"`
}

type ManageRequest struct {
	Action   string   `json:"action"`
	RunID    string   `json:"run_id,omitempty"`
	RunIDs   []string `json:"run_ids,omitempty"`
	Message  string   `json:"message,omitempty"`
	WaitSecs int      `json:"wait_secs,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	Path     string   `json:"path,omitempty"`
	Tail     int      `json:"tail,omitempty"`
	DryRun   bool     `json:"dry_run,omitempty"`
	Squash   bool     `json:"squash,omitempty"`
	Cleanup  bool     `json:"cleanup,omitempty"`
}

type RunEvent struct {
	Seq  int    `json:"seq"`
	TS   int64  `json:"ts"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type RunRecord struct {
	process        *acpProcess
	resumed        bool
	seq            int
	ID             string        `json:"run_id"`
	TaskKey        string        `json:"task_id,omitempty"`
	Agent          string        `json:"agent"`
	EngineUsed     string        `json:"engine"`
	Project        string        `json:"project"`
	RepoDir        string        `json:"-"`
	Cwd            string        `json:"cwd"`
	WorktreeBranch string        `json:"worktree_branch,omitempty"`
	DependsOn      []string      `json:"depends_on,omitempty"`
	VerifyResult   *VerifyResult `json:"verify,omitempty"`
	Timings        RunTimings    `json:"timings,omitempty"`
	SessionID      string     `json:"session_id,omitempty"`
	Model          string     `json:"model,omitempty"`
	Mode           string     `json:"mode,omitempty"`
	Instruction    string     `json:"instruction"`
	Status         string     `json:"status"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     time.Time  `json:"finished_at,omitempty"`
	Error          string     `json:"error,omitempty"`
	ChangedFiles   []FileStat `json:"changed_files,omitempty"`
	RequestID      string     `json:"request_id,omitempty"`
	ChangeScope    string     `json:"change_scope,omitempty"`
	ChangeWarning  string     `json:"change_warning,omitempty"`

	mu           sync.Mutex
	messageBuf   strings.Builder
	lastActivity string
	events       []RunEvent
	diffCache    string
	logFile      *os.File
	doneCh       chan struct{}
	cancelFn     context.CancelFunc
}

type HUDUpdate struct {
	Type   string `json:"type"`
	RunID  string `json:"run_id"`
	Agent  string `json:"agent"`
	Status string `json:"status"`
	Kind   string `json:"kind,omitempty"`
	Text   string `json:"text,omitempty"`
	TS     int64  `json:"ts"`
}

type Manager struct {
	cfg     *config.Config
	pool      *ACPPool
	approvals *ApprovalHub
	runsDir   string
	sem     chan struct{}

	mu          sync.RWMutex
	runs        map[string]*RunRecord
	reqMu       sync.Mutex
	requestRuns map[string]*requestRecord
	subMu       sync.Mutex
	subscribers map[chan HUDUpdate]struct{}
}

func NewManager(cfg *config.Config) *Manager {
	runsDir := filepath.Join(cfg.StateDir, "runs")
	_ = os.MkdirAll(runsDir, 0o700)
	mgr := &Manager{
		cfg:         cfg,
		pool:        NewACPPool(cfg),
		approvals:   newApprovalHub(),
		runsDir:     runsDir,
		sem:         make(chan struct{}, max(1, cfg.MaxConcurrency)),
		runs:        make(map[string]*RunRecord),
		requestRuns: make(map[string]*requestRecord),
		subscribers: make(map[chan HUDUpdate]struct{}),
	}
	mgr.pool.SetPermissionHandler(mgr.handleACPPermission)
	mgr.recoverPersistedRuns()
	return mgr
}

func (mgr *Manager) Close() {
	mgr.pool.CloseAll()
}

func (mgr *Manager) PoolStatus() map[string]bool {
	return mgr.pool.Status()
}

// WarmupDefaults 异步预热所有配置为 ACP 引擎的 provider，消除首单冷启动。
func (mgr *Manager) WarmupDefaults() {
	for _, prov := range mgr.cfg.Agents {
		if strings.EqualFold(strings.TrimSpace(prov.Engine), "acp") && strings.TrimSpace(prov.ACPCommand) != "" {
			mgr.pool.Warmup(prov)
		}
	}
}

func (mgr *Manager) SubscribeHUD() (chan HUDUpdate, func()) {
	ch := make(chan HUDUpdate, 128)
	mgr.subMu.Lock()
	mgr.subscribers[ch] = struct{}{}
	mgr.subMu.Unlock()
	return ch, func() {
		mgr.subMu.Lock()
		delete(mgr.subscribers, ch)
		mgr.subMu.Unlock()
	}
}

func (mgr *Manager) broadcast(ev HUDUpdate) {
	mgr.subMu.Lock()
	defer mgr.subMu.Unlock()
	for ch := range mgr.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (mgr *Manager) RunTasks(ctx context.Context, req RunRequest) (map[string]any, error) {
	if len(req.Tasks) == 0 {
		return nil, errors.New("tasks must be non-empty")
	}
	if len(req.Tasks) > 16 {
		return nil, errors.New("at most 16 tasks per call")
	}
	waitSecs := req.WaitSecs
	if waitSecs == 0 {
		waitSecs = mgr.cfg.SmartWaitSecs
	}
	if waitSecs > 55 {
		waitSecs = 55
	}

	requestID := strings.TrimSpace(req.RequestID)
	if requestID != "" {
		if len(requestID) > maxRequestIDLen {
			return nil, errors.New("request_id is too long")
		}
		handled, result, err := mgr.replayRequest(ctx, requestID, req, waitSecs)
		if handled || err != nil {
			return result, err
		}
	}
	committed := false
	defer func() {
		if !committed && requestID != "" {
			mgr.reqMu.Lock()
			if pending, ok := mgr.requestRuns[requestID]; ok {
				pending.markReady()
				delete(mgr.requestRuns, requestID)
			}
			mgr.reqMu.Unlock()
			_ = os.Remove(filepath.Join(mgr.runsDir, requestFileName(requestID)))
		}
	}()

	if err := validateDAG(req.Tasks); err != nil {
		return nil, err
	}
	// 整批先校验，任何一项失败都不启动任务；已建 worktree 自动回滚。
	prepared := make([]*preparedTask, 0, len(req.Tasks))
	createdWTs := make([]struct{ repoDir, wtPath, branch string }, 0)
	rollbackWTs := func() {
		for _, wt := range createdWTs {
			_ = removeWorktree(context.Background(), mgr.cfg, wt.repoDir, wt.wtPath, wt.branch)
		}
	}
	for idx, spec := range req.Tasks {
		item, err := mgr.validateTask(spec)
		if err != nil {
			rollbackWTs()
			return nil, fmt.Errorf("task[%d] (%s): %w", idx, spec.Agent, err)
		}
		item.repoDir = item.cwd
		if spec.Worktree {
			runID := "run_" + randomRunID()
			wtStart := time.Now()
			wtPath, branch, wtErr := createWorktree(context.Background(), mgr.cfg, item.cwd, runID)
			if wtErr != nil {
				rollbackWTs()
				return nil, fmt.Errorf("task[%d] (%s): %w", idx, spec.Agent, wtErr)
			}
			item.worktreeMS = time.Since(wtStart).Milliseconds()
			createdWTs = append(createdWTs, struct{ repoDir, wtPath, branch string }{item.repoDir, wtPath, branch})
			item.cwd = wtPath
			item.worktreeBranch = branch
			item.runID = runID
		}
		prepared = append(prepared, item)
	}

	started := make([]*RunRecord, len(req.Tasks))
	byTaskKey := make(map[string]*RunRecord, len(req.Tasks))
	// 先注册所有 RunRecord，确保 DAG 依赖引用可解析，再统一拉起 goroutine。
	launchFns := make([]func(), len(req.Tasks))
	for idx, spec := range req.Tasks {
		rec, launch, err := mgr.prepareRecord(spec, prepared[idx], requestID)
		if err != nil {
			rollbackWTs()
			return nil, fmt.Errorf("task[%d] (%s): %w", idx, spec.Agent, err)
		}
		started[idx] = rec
		launchFns[idx] = launch
		if key := strings.TrimSpace(spec.ID); key != "" {
			byTaskKey[key] = rec
		}
	}
	for idx, spec := range req.Tasks {
		var deps []*RunRecord
		for _, depID := range spec.DependsOn {
			if depRec, ok := byTaskKey[strings.TrimSpace(depID)]; ok {
				deps = append(deps, depRec)
			}
		}
		mgr.persistRun(started[idx])
		launch := launchFns[idx]
		rec := started[idx]
		go func(r *RunRecord, waitDeps []*RunRecord, runFn func()) {
			if len(waitDeps) > 0 {
				for _, dep := range waitDeps {
					<-dep.doneCh
					dep.mu.Lock()
					depStatus := dep.Status
					depKey := dep.TaskKey
					if depKey == "" {
						depKey = dep.ID
					}
					dep.mu.Unlock()
					if depStatus != "completed" {
						r.mu.Lock()
						r.Status = "skipped"
						r.Error = fmt.Sprintf("skipped: dependency %s %s", depKey, depStatus)
						r.FinishedAt = time.Now()
						if r.logFile != nil {
							_ = r.logFile.Close()
							r.logFile = nil
						}
						r.mu.Unlock()
						r.cancelFn()
						mgr.persistRun(r)
						close(r.doneCh)
						mgr.broadcast(HUDUpdate{Type: "run_finished", RunID: r.ID, Agent: r.Agent, Status: "skipped", TS: time.Now().UnixMilli()})
						return
					}
				}
			}
			runFn()
		}(rec, deps, launch)
	}
	committed = true
	if requestID != "" {
		mgr.reqMu.Lock()
		pending := mgr.requestRuns[requestID]
		if pending != nil {
			pending.RunIDs = runIDs(started)
			pending.Done = true
			pending.markReady()
		}
		mgr.reqMu.Unlock()
		mgr.persistRequest(&requestRecord{RequestID: requestID, Payload: requestPayload(req), CreatedAt: time.Now(), RunIDs: runIDs(started), Done: true})
	}

	if !req.Async && waitSecs > 0 {
		mgr.waitForRuns(ctx, started, time.Duration(waitSecs)*time.Second, "all")
	}
	if req.Async {
		mgr.broadcast(HUDUpdate{Type: "run_accepted", RunID: requestID, Status: "accepted", TS: time.Now().UnixMilli()})
	}
	return mgr.runResponse(started, requestID, req.Async), nil
}

func (mgr *Manager) Manage(ctx context.Context, req ManageRequest) (map[string]any, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "list":
		return map[string]any{
			"runs":    mgr.ListSnapshots(20),
			"pool":    mgr.pool.Status(),
			"hud_url": mgr.cfg.PublicOrigin + "/hud",
		}, nil
	case "wait":
		ids := req.RunIDs
		if len(ids) == 0 && req.RunID != "" {
			ids = []string{req.RunID}
		}
		if len(ids) == 0 {
			return nil, errors.New("wait requires run_id or run_ids")
		}
		recs := make([]*RunRecord, 0, len(ids))
		for _, id := range ids {
			rec, ok := mgr.getRun(id)
			if !ok {
				return nil, fmt.Errorf("unknown run_id %q", id)
			}
			recs = append(recs, rec)
		}
		waitSecs := req.WaitSecs
		if waitSecs <= 0 {
			waitSecs = config.DefaultWaitSecs
		}
		if waitSecs < mgr.cfg.MinWaitSecs {
			waitSecs = mgr.cfg.MinWaitSecs
		}
		if waitSecs > 55 {
			waitSecs = 55
		}
		mode := req.Mode
		if mode == "" {
			mode = "all"
		}
		mgr.waitForRuns(ctx, recs, time.Duration(waitSecs)*time.Second, mode)
		out := make([]map[string]any, len(recs))
		for idx, rec := range recs {
			out[idx] = mgr.summarizeRun(rec)
		}
		return map[string]any{"runs": out}, nil
	case "cancel":
		rec, ok := mgr.getRun(req.RunID)
		if !ok {
			return nil, fmt.Errorf("unknown run_id %q", req.RunID)
		}
		mgr.CancelRun(rec.ID)
		return mgr.summarizeRun(rec), nil
	case "steer", "resume":
		rec, ok := mgr.getRun(req.RunID)
		if !ok {
			return nil, fmt.Errorf("unknown run_id %q", req.RunID)
		}
		if strings.TrimSpace(req.Message) == "" {
			return nil, errors.New("message is required for steer/resume")
		}
		rec.mu.Lock()
		sid := rec.SessionID
		agentID := rec.Agent
		proj := rec.Project
		model := rec.Model
		mode := rec.Mode
		stillRunning := rec.Status == "running" || rec.Status == "starting"
		rec.mu.Unlock()
		if stillRunning {
			if action != "steer" {
				return nil, errors.New("session busy: wait for completion")
			}
			mgr.CancelRun(rec.ID)
			select {
			case <-rec.doneCh:
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
				return nil, errors.New("cancel pending")
			}
			// A cancelled turn cannot be assumed to have stopped on the provider.
			return nil, errors.New("turn cancelled; start a fresh task after checking workspace state")
		}
		return mgr.RunTasks(ctx, RunRequest{
			Tasks: []TaskSpec{{
				Agent:       agentID,
				Project:     proj,
				Instruction: req.Message,
				SessionID:   sid,
				parent:      rec,
				Model:       model,
				Mode:        mode,
			}},
			WaitSecs: req.WaitSecs,
		})
	case "diff":
		rec, ok := mgr.getRun(req.RunID)
		if !ok {
			return nil, fmt.Errorf("unknown run_id %q", req.RunID)
		}
		rec.mu.Lock()
		cwd := rec.Cwd
		stats := append([]FileStat(nil), rec.ChangedFiles...)
		diffText := rec.diffCache
		status := rec.Status
		changeScope := rec.ChangeScope
		changeWarning := rec.ChangeWarning
		rec.mu.Unlock()
		if len(diffText) > maxDiffChars {
			diffText = diffText[:maxDiffChars] + "\n...[diff truncated]..."
		}
		return map[string]any{
			"run_id":         rec.ID,
			"cwd":            cwd,
			"status":         status,
			"changed_files":  stats,
			"diff":           diffText,
			"change_scope":   changeScope,
			"change_warning": changeWarning,
		}, nil
	case "log":
		rec, ok := mgr.getRun(req.RunID)
		if !ok {
			return nil, fmt.Errorf("unknown run_id %q", req.RunID)
		}
		tail := req.Tail
		if tail <= 0 || tail > 100 {
			tail = 30
		}
		rec.mu.Lock()
		events := rec.events
		if len(events) > tail {
			events = events[len(events)-tail:]
		}
		copied := append([]RunEvent(nil), events...)
		rec.mu.Unlock()
		return map[string]any{
			"run_id": rec.ID,
			"events": copied,
		}, nil
	case "merge":
		rec, ok := mgr.getRun(req.RunID)
		if !ok {
			return nil, fmt.Errorf("unknown run_id %q", req.RunID)
		}
		rec.mu.Lock()
		status := rec.Status
		branch := rec.WorktreeBranch
		wtPath := rec.Cwd
		repoDir := rec.RepoDir
		projID := rec.Project
		rec.mu.Unlock()
		if status == "running" || status == "starting" {
			return nil, errors.New("cannot merge while run is active")
		}
		if branch == "" {
			return nil, errors.New("run was not executed in an isolated worktree")
		}
		if repoDir == "" {
			if proj, err := mgr.cfg.FindProject(projID); err == nil {
				repoDir = proj.Path
			}
		}
		res, err := mergeWorktree(ctx, mgr.cfg, repoDir, wtPath, branch, MergeWorktreeOptions{
			DryRun:  req.DryRun,
			Squash:  req.Squash,
			Cleanup: req.Cleanup,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"run_id":    rec.ID,
			"branch":    branch,
			"merged":    res.Merged,
			"dry_run":   res.DryRun,
			"conflicts": res.Conflicts,
			"summary":   res.Summary,
			"cleaned":   res.Cleaned,
			"commit":    res.Commit,
		}, nil
	case "cleanup":
		rec, ok := mgr.getRun(req.RunID)
		if !ok {
			return nil, fmt.Errorf("unknown run_id %q", req.RunID)
		}
		rec.mu.Lock()
		status := rec.Status
		branch := rec.WorktreeBranch
		wtPath := rec.Cwd
		repoDir := rec.RepoDir
		projID := rec.Project
		rec.mu.Unlock()
		if status == "running" || status == "starting" {
			return nil, errors.New("cannot cleanup while run is active")
		}
		if branch == "" {
			return nil, errors.New("run has no isolated worktree")
		}
		if repoDir == "" {
			if proj, err := mgr.cfg.FindProject(projID); err == nil {
				repoDir = proj.Path
			}
		}
		if err := cleanupWorktree(ctx, mgr.cfg, repoDir, wtPath, branch); err != nil {
			return nil, err
		}
		return map[string]any{
			"run_id":  rec.ID,
			"branch":  branch,
			"cleaned": true,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported agent_manage action %q", req.Action)
	}
}

func (mgr *Manager) CancelRun(runID string) bool {
	rec, ok := mgr.getRun(runID)
	if !ok {
		return false
	}
	rec.mu.Lock()
	cancelFn := rec.cancelFn
	active := rec.Status == "running" || rec.Status == "starting"
	rec.mu.Unlock()
	if !active {
		return false
	}
	if cancelFn != nil {
		cancelFn()
	}
	return true
}

func (mgr *Manager) ListSnapshots(limit int) []map[string]any {
	mgr.mu.RLock()
	all := make([]*RunRecord, 0, len(mgr.runs))
	for _, rec := range mgr.runs {
		all = append(all, rec)
	}
	mgr.mu.RUnlock()
	sort.Slice(all, func(i, j int) bool {
		return all[i].StartedAt.After(all[j].StartedAt)
	})
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	out := make([]map[string]any, len(all))
	for idx, rec := range all {
		out[idx] = mgr.summarizeRun(rec)
	}
	return out
}

type preparedTask struct {
	provider       config.AgentProvider
	proj           config.Project
	repoDir        string
	cwd            string
	model          string
	mode           string
	runID          string
	worktreeBranch string
	worktreeMS     int64
}

// validateTask 只做校验与解析，不产生副作用；RunTasks 对整批调用后再启动。
func (mgr *Manager) validateTask(spec TaskSpec) (*preparedTask, error) {
	if strings.TrimSpace(spec.Instruction) == "" {
		return nil, errors.New("instruction is required")
	}
	provider, err := mgr.cfg.FindAgent(spec.Agent)
	if err != nil {
		return nil, err
	}
	proj, err := mgr.cfg.FindProject(spec.Project)
	if err != nil {
		return nil, err
	}
	cwd, err := mgr.cfg.ValidatePath(proj.Path)
	if err != nil {
		return nil, err
	}

	if spec.Engine != "" && spec.Engine != "acp" && spec.Engine != "cli" {
		return nil, errors.New("unknown engine")
	}
	if spec.SessionID != "" && spec.parent == nil {
		return nil, errors.New("use agent_manage resume with run_id")
	}
	model := strings.TrimSpace(spec.Model)
	if model == "" {
		model = provider.DefaultModel
	}
	mode := strings.TrimSpace(spec.Mode)
	if mode == "" {
		mode = provider.DefaultMode
	}
	if provider.ID == "codex" && mode == "" {
		mode = "read-only"
	}
	if provider.ID == "codex" && mode != "read-only" && mode != "workspace-write" || provider.ID == "claude" && mode != "" && mode != "default" && mode != "plan" {
		return nil, errors.New("unsupported permission mode")
	}
	return &preparedTask{provider: provider, proj: proj, cwd: cwd, model: model, mode: mode}, nil
}

func (mgr *Manager) startSingle(spec TaskSpec) (*RunRecord, error) {
	item, err := mgr.validateTask(spec)
	if err != nil {
		return nil, err
	}
	rec, err := mgr.startPrepared(spec, item, "")
	if err != nil {
		return nil, err
	}
	mgr.persistRun(rec)
	return rec, nil
}

func (mgr *Manager) startPrepared(spec TaskSpec, item *preparedTask, requestID string) (*RunRecord, error) {
	rec, launch, err := mgr.prepareRecord(spec, item, requestID)
	if err != nil {
		return nil, err
	}
	go launch()
	return rec, nil
}

// prepareRecord 在整批校验通过后注册任务记录并返回启动函数；基线在任务 goroutine 内捕获，不阻塞派发。
func (mgr *Manager) prepareRecord(spec TaskSpec, item *preparedTask, requestID string) (*RunRecord, func(), error) {
	provider, proj, cwd := item.provider, item.proj, item.cwd
	model, mode := item.model, item.mode
	runID := item.runID
	worktreeBranch := item.worktreeBranch
	var previous *acpProcess
	if p := spec.parent; p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.resumed || p.Status != "completed" || p.SessionID == "" || p.SessionID != spec.SessionID || p.Agent != provider.ID || p.Project != proj.ID || p.process == nil || !p.process.Alive() {
			return nil, nil, errors.New("session unavailable or already resumed")
		}
		previous = p.process
		cwd = p.Cwd
		p.resumed = true
	}
	if runID == "" {
		runID = "run_" + randomRunID()
	}
	timeoutSecs := spec.TimeoutSecs
	if timeoutSecs <= 0 || timeoutSecs > 1800 {
		timeoutSecs = 600
	}

	runCtx, cancelFn := context.WithTimeout(context.Background(), time.Duration(timeoutSecs)*time.Second)
	logPath := filepath.Join(mgr.runsDir, runID+".jsonl")
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)

	rec := &RunRecord{
		process:        previous,
		ID:             runID,
		TaskKey:        strings.TrimSpace(spec.ID),
		Agent:          provider.ID,
		Project:        proj.ID,
		RepoDir:        item.repoDir,
		Cwd:            cwd,
		WorktreeBranch: worktreeBranch,
		DependsOn:      append([]string(nil), spec.DependsOn...),
		SessionID:      spec.SessionID,
		Model:          model,
		Mode:           mode,
		Instruction:    spec.Instruction,
		RequestID:      requestID,
		Status:         "starting",
		StartedAt:      time.Now(),
		Timings:        RunTimings{WorktreeMS: item.worktreeMS},
		logFile:        logFile,
		doneCh:         make(chan struct{}),
		cancelFn:       cancelFn,
	}

	mgr.mu.Lock()
	mgr.runs[runID] = rec
	mgr.mu.Unlock()

	mgr.broadcast(HUDUpdate{
		Type:   "run_started",
		RunID:  runID,
		Agent:  provider.ID,
		Status: "starting",
		Text:   clipText(spec.Instruction, 160),
		TS:     time.Now().UnixMilli(),
	})

	launch := func() {
		mgr.executeRun(runCtx, rec, provider, spec)
	}
	return rec, launch, nil
}

func (mgr *Manager) executeRun(ctx context.Context, rec *RunRecord, provider config.AgentProvider, spec TaskSpec) {
	defer rec.cancelFn()
	defer func() {
		rec.mu.Lock()
		rec.FinishedAt = time.Now()
		if rec.logFile != nil {
			_ = rec.logFile.Close()
			rec.logFile = nil
		}
		status := rec.Status
		rec.mu.Unlock()
		mgr.persistRun(rec)
		close(rec.doneCh)
		mgr.broadcast(HUDUpdate{
			Type:   "run_finished",
			RunID:  rec.ID,
			Agent:  rec.Agent,
			Status: status,
			TS:     time.Now().UnixMilli(),
		})
	}()

	queueStart := time.Now()
	select {
	case mgr.sem <- struct{}{}:
		defer func() { <-mgr.sem }()
	case <-ctx.Done():
		rec.mu.Lock()
		rec.Status = "cancelled"
		rec.Error = ctx.Err().Error()
		rec.mu.Unlock()
		return
	}

	rec.mu.Lock()
	rec.Status = "running"
	rec.Timings.QueueMS = time.Since(queueStart).Milliseconds()
	rec.mu.Unlock()

	// 基线在任务 goroutine 内捕获，不阻塞派发；失败不阻止任务，但完成态会标记不确定。
	base, baseErr := captureBaseline(ctx, mgr.cfg, rec.Cwd)
	if baseErr != nil {
		base = nil
		mgr.appendEvent(rec, "system", "baseline unavailable: "+baseErr.Error())
	} else {
		defer base.Close()
	}

	sink := func(kind, text string) {
		mgr.appendEvent(rec, kind, text)
	}

	engine := strings.ToLower(strings.TrimSpace(spec.Engine))
	if engine == "" {
		engine = strings.ToLower(strings.TrimSpace(provider.Engine))
	}
	if engine == "" {
		engine = "acp"
	}

	var runErr error
	if engine == "acp" {
		rec.mu.Lock()
		rec.EngineUsed = "acp"
		rec.mu.Unlock()
		runErr = mgr.executeViaACP(ctx, rec, provider, sink)
		if runErr != nil && spec.parent == nil && provider.AllowFallback && ctx.Err() == nil && shouldFallbackToCLI(runErr) {
			mgr.appendEvent(rec, "system", "ACP unavailable, falling back to native CLI: "+runErr.Error())
			rec.mu.Lock()
			rec.EngineUsed = "cli_fallback"
			rec.mu.Unlock()
			runErr = mgr.executeViaCLI(ctx, rec, provider, sink)
		}
	} else {
		rec.mu.Lock()
		rec.EngineUsed = "cli"
		rec.mu.Unlock()
		runErr = mgr.executeViaCLI(ctx, rec, provider, sink)
	}

	if runErr == nil && strings.TrimSpace(spec.VerifyCmd) != "" {
		maxRetries := spec.MaxRetries
		if maxRetries < 0 {
			maxRetries = 0
		}
		if maxRetries > maxVerifyRetries {
			maxRetries = maxVerifyRetries
		}
		verifyCmd := strings.TrimSpace(spec.VerifyCmd)
		var totalVerifyMS int64
		var lastVerify *VerifyResult
		for attempt := 1; attempt <= maxRetries+1; attempt++ {
			mgr.appendEvent(rec, "system", fmt.Sprintf("verify[%d]: %s", attempt, verifyCmd))
			vres := runVerifyCommand(ctx, mgr.cfg, rec.Cwd, verifyCmd)
			vres.Attempts = attempt
			totalVerifyMS += vres.DurationMS
			lastVerify = vres
			if vres.Passed {
				mgr.appendEvent(rec, "system", fmt.Sprintf("verify[%d] passed in %dms", attempt, vres.DurationMS))
				break
			}
			mgr.appendEvent(rec, "system", fmt.Sprintf("verify[%d] failed (exit=%d)", attempt, vres.ExitCode))
			if attempt <= maxRetries && ctx.Err() == nil && rec.EngineUsed == "acp" {
				retryPrompt := buildRetryPrompt(verifyCmd, vres, attempt)
				rec.mu.Lock()
				rec.Instruction = retryPrompt
				rec.mu.Unlock()
				if fixErr := mgr.executeViaACP(ctx, rec, provider, sink); fixErr != nil {
					runErr = fmt.Errorf("auto-retry %d failed: %w", attempt, fixErr)
					break
				}
			}
		}
		rec.mu.Lock()
		rec.VerifyResult = lastVerify
		rec.Timings.VerifyMS = totalVerifyMS
		rec.mu.Unlock()
		if runErr == nil && lastVerify != nil && !lastVerify.Passed {
			runErr = fmt.Errorf("verify_cmd failed (exit %d) after %d attempt(s)", lastVerify.ExitCode, lastVerify.Attempts)
		}
	}

	diffStart := time.Now()
	var stats []FileStat
	var diffText string
	if base != nil {
		var collected []FileStat
		var status string
		collected, status, baseErr = collectRunChanges(context.Background(), mgr.cfg, rec.Cwd, base)
		stats = collected
		diffText = status
	} else {
		stats, diffText = collectGitChanges(context.Background(), mgr.cfg, rec.Cwd)
		diffText = "uncertain: baseline unavailable\n" + diffText
	}
	rec.mu.Lock()
	rec.Timings.DiffMS = time.Since(diffStart).Milliseconds()
	rec.ChangedFiles = stats
	rec.diffCache = diffText
	if strings.HasPrefix(diffText, "uncertain:") {
		rec.ChangeScope = "uncertain"
	} else if len(stats) > 0 {
		rec.ChangeScope = "workspace"
	} else {
		rec.ChangeScope = "none"
	}
	rec.ChangeWarning = firstStatusLine(diffText)
	if runErr == nil && ctx.Err() != nil {
		runErr = ctx.Err()
	}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			rec.Status = "cancelled"
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			rec.Status = "timed_out"
		} else {
			rec.Status = "failed"
		}
		rec.Error = runErr.Error()
	} else {
		rec.Status = "completed"
	}
	rec.mu.Unlock()
}

func (mgr *Manager) executeViaACP(ctx context.Context, rec *RunRecord, provider config.AgentProvider, sink EventSink) error {
	acqStart := time.Now()
	proc, release, err := mgr.pool.Acquire(provider)
	if err != nil {
		return err
	}
	defer release()
	acqMS := time.Since(acqStart).Milliseconds()
	rec.mu.Lock()
	if rec.process != nil && rec.process != proc {
		rec.mu.Unlock()
		return errors.New("ACP process changed")
	}
	rec.process = proc
	sessionID := rec.SessionID
	cwd := rec.Cwd
	model := rec.Model
	mode := rec.Mode
	instruction := rec.Instruction
	rec.mu.Unlock()

	setup, finish := context.WithTimeout(ctx, 30*time.Second)
	defer finish()
	if sessionID == "" {
		newSID, err := proc.NewSession(setup, cwd)
		if err != nil {
			return err
		}
		sessionID = newSID
		rec.mu.Lock()
		rec.SessionID = sessionID
		rec.mu.Unlock()
	}
	if model != "" {
		if err := proc.SetConfigOption(setup, sessionID, "model", model); err != nil {
			return fmt.Errorf("model configuration rejected: %w", err)
		}
	}
	if mode != "" {
		if err := proc.SetConfigOption(setup, sessionID, "mode", mode); err != nil {
			return fmt.Errorf("mode configuration rejected: %w", err)
		}
	}

	promptStart := time.Now()
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	first := make(chan struct{})
	var once sync.Once
	var ttftMS int64
	proc.SetSink(sessionID, func(kind, text string) {
		if kind != "system" {
			once.Do(func() {
				ttftMS = time.Since(promptStart).Milliseconds()
				close(first)
			})
		}
		sink(kind, text)
	})
	defer proc.SetSink(sessionID, nil)
	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	go func() {
		select {
		case <-first:
		case <-turn.Done():
		case <-timer.C:
			cancel()
		}
	}()
	stop, err := proc.Prompt(turn, sessionID, instruction)
	execMS := time.Since(promptStart).Milliseconds()
	rec.mu.Lock()
	rec.Timings.ACPAcquireMS += acqMS
	if rec.Timings.TTFTMS == 0 && ttftMS > 0 {
		rec.Timings.TTFTMS = ttftMS
	}
	rec.Timings.ExecMS += execMS
	rec.mu.Unlock()
	if turn.Err() != nil {
		proc.Cancel(sessionID)
		if ctx.Err() == nil {
			return errors.New("no ACP output within 90s; cancelled, verify provider and workspace before retry")
		}
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("prompt failed (not replayed): %w", err)
	}
	if stop != "end_turn" {
		return fmt.Errorf("ACP stopped: %s", stop)
	}
	return nil
}

func (mgr *Manager) executeViaCLI(ctx context.Context, rec *RunRecord, provider config.AgentProvider, sink EventSink) error {
	rec.mu.Lock()
	sid := rec.SessionID
	cwd := rec.Cwd
	model := rec.Model
	mode := rec.Mode
	instruction := rec.Instruction
	rec.mu.Unlock()

	newSID, _, err := runNativeCLI(ctx, mgr.cfg, provider, cwd, instruction, sid, model, mode, sink)
	if newSID != "" {
		rec.mu.Lock()
		rec.SessionID = newSID
		rec.mu.Unlock()
	}
	return err
}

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
	if len(rec.ChangedFiles) > 0 {
		summary["changed_files"] = rec.ChangedFiles
	}
	if rec.ChangeScope != "" {
		summary["change_scope"] = rec.ChangeScope
	}
	if rec.ChangeWarning != "" {
		summary["change_warning"] = rec.ChangeWarning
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
	return strings.HasPrefix(msg, "spawn acp ") || strings.HasPrefix(msg, "acp initialize ")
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

package agent

import (
	"context"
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
	maxSummaryChars      = 3200
	maxDiffChars         = 20000
	maxInlineDiffChars   = 6000
	maxLogEvents         = 400
	defaultACPIdleTimout = 90 * time.Second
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
	Tasks       []TaskSpec `json:"tasks"`
	WaitSecs    int        `json:"wait_secs,omitempty"`
	RequestID   string     `json:"request_id,omitempty"`
	Async       bool       `json:"async,omitempty"`
	IncludeDiff bool       `json:"include_diff,omitempty"`
}

type ManageRequest struct {
	Action      string   `json:"action"`
	RunID       string   `json:"run_id,omitempty"`
	RunIDs      []string `json:"run_ids,omitempty"`
	Message     string   `json:"message,omitempty"`
	WaitSecs    int      `json:"wait_secs,omitempty"`
	Mode        string   `json:"mode,omitempty"`
	Path        string   `json:"path,omitempty"`
	Tail        int      `json:"tail,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
	Squash      bool     `json:"squash,omitempty"`
	Cleanup     bool     `json:"cleanup,omitempty"`
	IncludeDiff bool     `json:"include_diff,omitempty"`
}

type RunEvent struct {
	Seq  int    `json:"seq"`
	TS   int64  `json:"ts"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type RunRecord struct {
	process         *acpProcess
	forceCLIResume  bool
	resumed         bool
	seq             int
	ID              string        `json:"run_id"`
	TaskKey         string        `json:"task_id,omitempty"`
	Agent           string        `json:"agent"`
	EngineUsed      string        `json:"engine"`
	Project         string        `json:"project"`
	RepoDir         string        `json:"-"`
	Cwd             string        `json:"cwd"`
	WorktreeBranch  string        `json:"worktree_branch,omitempty"`
	DependsOn       []string      `json:"depends_on,omitempty"`
	VerifyResult    *VerifyResult `json:"verify,omitempty"`
	Timings         RunTimings    `json:"timings,omitempty"`
	SessionID       string        `json:"session_id,omitempty"`
	Model           string        `json:"model,omitempty"`
	Mode            string        `json:"mode,omitempty"`
	FallbackHistory []string      `json:"fallback_history,omitempty"`
	Instruction     string        `json:"instruction"`
	Status          string        `json:"status"`
	StartedAt       time.Time     `json:"started_at"`
	FinishedAt      time.Time     `json:"finished_at,omitempty"`
	Error           string        `json:"error,omitempty"`
	ChangedFiles    []FileStat    `json:"changed_files,omitempty"`
	RequestID       string        `json:"request_id,omitempty"`
	ChangeScope     string        `json:"change_scope,omitempty"`
	ChangeWarning   string        `json:"change_warning,omitempty"`

	mu                  sync.Mutex
	messageBuf          strings.Builder
	lastActivity        string
	lastPermissionIssue string
	events              []RunEvent
	diffCache           string
	logFile             *os.File
	doneCh              chan struct{}
	cancelFn            context.CancelFunc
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
	cfgMu          sync.RWMutex
	cfg            *config.Config
	pool           *ACPPool
	approvals      *ApprovalHub
	runsDir        string
	sem            chan struct{}
	acpIdleTimeout time.Duration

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
		cfg:            cfg,
		pool:           NewACPPool(cfg),
		approvals:      newApprovalHub(),
		runsDir:        runsDir,
		sem:            make(chan struct{}, max(1, cfg.MaxConcurrency)),
		acpIdleTimeout: defaultACPIdleTimout,
		runs:           make(map[string]*RunRecord),
		requestRuns:    make(map[string]*requestRecord),
		subscribers:    make(map[chan HUDUpdate]struct{}),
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

// ActiveActivitySummary 返回当前运行中子代理的精简实时状态，供 MCP SSE 进度推送使用。
func (mgr *Manager) ActiveActivitySummary() string {
	mgr.mu.RLock()
	active := make([]*RunRecord, 0, 4)
	for _, rec := range mgr.runs {
		active = append(active, rec)
	}
	mgr.mu.RUnlock()

	sort.Slice(active, func(i, j int) bool {
		return active[i].StartedAt.After(active[j].StartedAt)
	})

	parts := make([]string, 0, 2)
	for _, rec := range active {
		rec.mu.Lock()
		st := rec.Status
		agentName := rec.Agent
		act := rec.lastActivity
		rec.mu.Unlock()
		if st != "running" && st != "starting" {
			continue
		}
		if act != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", agentName, clipText(act, 60)))
		} else {
			parts = append(parts, fmt.Sprintf("%s: %s", agentName, st))
		}
		if len(parts) >= 2 {
			break
		}
	}
	return strings.Join(parts, " | ")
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
	prepared := make([]*preparedTask, len(req.Tasks))
	for idx, spec := range req.Tasks {
		item, err := mgr.validateTask(spec)
		if err != nil {
			return nil, fmt.Errorf("task[%d] (%s): %w", idx, spec.Agent, err)
		}
		item.repoDir = item.cwd
		prepared[idx] = item
	}

	// 并发创建所需的 git worktree，加速多任务并行派发。
	type createdWT struct{ repoDir, wtPath, branch string }
	var (
		wtMu       sync.Mutex
		createdWTs []createdWT
		wtFirstErr error
		wtWG       sync.WaitGroup
	)
	rollbackWTs := func() {
		wtMu.Lock()
		copied := append([]createdWT(nil), createdWTs...)
		wtMu.Unlock()
		for _, wt := range copied {
			_ = removeWorktree(context.Background(), mgr.cfg, wt.repoDir, wt.wtPath, wt.branch)
		}
	}
	for idx, spec := range req.Tasks {
		if !spec.Worktree {
			continue
		}
		wtWG.Add(1)
		go func(i int, sp TaskSpec, item *preparedTask) {
			defer wtWG.Done()
			runID := "run_" + randomRunID()
			wtStart := time.Now()
			wtPath, branch, wtErr := createWorktree(context.Background(), mgr.cfg, item.cwd, runID)
			if wtErr != nil {
				wtMu.Lock()
				if wtFirstErr == nil {
					wtFirstErr = fmt.Errorf("task[%d] (%s): %w", i, sp.Agent, wtErr)
				}
				wtMu.Unlock()
				return
			}
			wtMu.Lock()
			createdWTs = append(createdWTs, createdWT{item.repoDir, wtPath, branch})
			wtMu.Unlock()
			item.worktreeMS = time.Since(wtStart).Milliseconds()
			item.cwd = wtPath
			item.worktreeBranch = branch
			item.runID = runID
		}(idx, spec, prepared[idx])
	}
	wtWG.Wait()
	if wtFirstErr != nil {
		rollbackWTs()
		return nil, wtFirstErr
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
	return mgr.runResponse(started, requestID, req.Async, req.IncludeDiff), nil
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
			out[idx] = mgr.summarizeRunWithOptions(rec, req.IncludeDiff)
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
			WaitSecs:    req.WaitSecs,
			IncludeDiff: req.IncludeDiff,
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
	provider, err := mgr.snapshotProvider(spec.Agent)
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
	var (
		previous       *acpProcess
		forceCLIResume bool
	)
	if p := spec.parent; p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.resumed || p.Status != "completed" || p.SessionID == "" || p.SessionID != spec.SessionID || p.Agent != provider.ID || p.Project != proj.ID {
			return nil, nil, errors.New("session unavailable or already resumed")
		}
		if p.process != nil && p.process.Alive() {
			previous = p.process
		} else if provider.AllowFallback && strings.TrimSpace(provider.CLICommand) != "" {
			// 原 ACP 进程空闲回收或重启后，允许用已保存的 session_id 走原生 CLI 续接。
			forceCLIResume = true
		} else {
			return nil, nil, errors.New("session unavailable or already resumed")
		}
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
		forceCLIResume: forceCLIResume,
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

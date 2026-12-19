package hud

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/oauth"
	"github.com/david0077/agentmesh/internal/shell"
)

type Handler struct {
	auth   *oauth.Server
	mgr    *agent.Manager
	sh     *shell.Runner
	secure bool
}

func NewHandler(auth *oauth.Server, mgr *agent.Manager, secure bool) *Handler {
	return &Handler{auth: auth, mgr: mgr, secure: secure}
}

func (h *Handler) SetShellRunner(sh *shell.Runner) {
	h.sh = sh
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /hud", h.handlePage)
	mux.HandleFunc("POST /hud/login", h.handleLogin)
	mux.HandleFunc("GET /hud/api/runs", h.handleRuns)
	mux.HandleFunc("POST /hud/api/run", h.handleRun)
	mux.HandleFunc("POST /hud/api/cancel", h.handleCancel)
	mux.HandleFunc("GET /hud/api/permissions", h.handlePermissions)
	mux.HandleFunc("POST /hud/api/permissions/decide", h.handlePermissionDecide)
	mux.HandleFunc("POST /hud/api/merge", h.handleMerge)
	mux.HandleFunc("POST /hud/api/cleanup", h.handleCleanup)
	mux.HandleFunc("GET /hud/api/fallback", h.handleFallbackGet)
	mux.HandleFunc("POST /hud/api/fallback", h.handleFallbackUpdate)
	mux.HandleFunc("GET /hud/api/env/probe", h.handleEnvProbe)
	mux.HandleFunc("GET /hud/api/projects", h.handleProjectsGet)
	mux.HandleFunc("POST /hud/api/projects", h.handleProjectsUpsert)
	mux.HandleFunc("DELETE /hud/api/projects", h.handleProjectsDelete)
	mux.HandleFunc("GET /hud/api/agents", h.handleAgentsGet)
	mux.HandleFunc("POST /hud/api/agents", h.handleAgentsUpdate)
	mux.HandleFunc("POST /hud/api/agents/test", h.handleAgentTest)
	mux.HandleFunc("GET /hud/api/connection", h.handleConnectionGet)
	mux.HandleFunc("POST /hud/api/connection/origin", h.handleConnectionOriginUpdate)
	mux.HandleFunc("POST /hud/api/connection/oauth/redirect-uri", h.handleOAuthRedirectAdd)
	mux.HandleFunc("DELETE /hud/api/connection/oauth/redirect-uri", h.handleOAuthRedirectDelete)
	mux.HandleFunc("POST /hud/api/connection/tools", h.handleConnectionToolsUpdate)
	mux.HandleFunc("GET /hud/api/permissions/policy", h.handlePolicyGet)
	mux.HandleFunc("POST /hud/api/permissions/policy", h.handlePolicyUpdate)
	mux.HandleFunc("POST /hud/api/permissions/test", h.handlePolicyTest)
	mux.HandleFunc("GET /hud/events", h.handleSSE)
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if !h.auth.ValidatePassphrase(r.FormValue("passphrase")) {
		http.Error(w, "invalid passphrase", http.StatusUnauthorized)
		return
	}
	local := oauth.DirectLocal(r)
	if err := h.auth.IssueHUDCookie(w, r.TLS != nil || (h.secure && !local), local); err != nil {
		http.Error(w, "session storage unavailable", 500)
		return
	}
	http.Redirect(w, r, "/hud", http.StatusFound)
}

func (h *Handler) handlePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, ok := h.auth.ValidateHUD(r); !ok {
		_, _ = w.Write([]byte(hudLoginHTML))
		return
	}
	_, _ = w.Write([]byte(hudPageHTML))
}

func (h *Handler) handleRuns(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"runs":        h.mgr.ListSnapshots(30),
		"pool":        h.mgr.PoolStatus(),
		"oauth":       h.auth.Stats(),
		"permissions": h.mgr.ListPendingPermissions(),
	})
}

func (h *Handler) handleRun(w http.ResponseWriter, r *http.Request) {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop only", http.StatusForbidden)
		return
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	var req agent.RunRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if len(req.Tasks) == 0 {
		http.Error(w, "tasks required", http.StatusBadRequest)
		return
	}
	result, err := h.mgr.RunTasks(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (h *Handler) handleCancel(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	var req struct {
		RunID string `json:"run_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.RunID) == "" {
		http.Error(w, "run_id required", http.StatusBadRequest)
		return
	}
	ok := h.mgr.CancelRun(req.RunID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"cancelled": ok})
}

func (h *Handler) handlePermissions(w http.ResponseWriter, r *http.Request) {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop only", http.StatusForbidden)
		return
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"permissions": h.mgr.ListPendingPermissions(),
	})
}

func (h *Handler) handlePermissionDecide(w http.ResponseWriter, r *http.Request) {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop only", http.StatusForbidden)
		return
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	var req struct {
		ID    string `json:"id"`
		Allow bool   `json:"allow"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}
	resolved, err := h.mgr.ResolvePermission(req.ID, req.Allow)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":      resolved.ID,
		"allowed": req.Allow,
	})
}

func (h *Handler) handleMerge(w http.ResponseWriter, r *http.Request) {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop only", http.StatusForbidden)
		return
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	var req struct {
		RunID   string `json:"run_id"`
		DryRun  bool   `json:"dry_run"`
		Squash  bool   `json:"squash"`
		Cleanup bool   `json:"cleanup"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil || strings.TrimSpace(req.RunID) == "" {
		http.Error(w, "run_id required", http.StatusBadRequest)
		return
	}
	res, err := h.mgr.Manage(r.Context(), agent.ManageRequest{
		Action:  "merge",
		RunID:   req.RunID,
		DryRun:  req.DryRun,
		Squash:  req.Squash,
		Cleanup: req.Cleanup,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func (h *Handler) handleCleanup(w http.ResponseWriter, r *http.Request) {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop only", http.StatusForbidden)
		return
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	var req struct {
		RunID string `json:"run_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil || strings.TrimSpace(req.RunID) == "" {
		http.Error(w, "run_id required", http.StatusBadRequest)
		return
	}
	res, err := h.mgr.Manage(r.Context(), agent.ManageRequest{
		Action: "cleanup",
		RunID:  req.RunID,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func (h *Handler) handleFallbackGet(w http.ResponseWriter, r *http.Request) {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop only", http.StatusForbidden)
		return
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"agents": h.mgr.GetFallbackConfigs(),
	})
}

func (h *Handler) handleFallbackUpdate(w http.ResponseWriter, r *http.Request) {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop only", http.StatusForbidden)
		return
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	var req struct {
		Agents []agent.AgentFallbackConfig `json:"agents"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	updated, err := h.mgr.UpdateFallbackConfigs(req.Agents)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"agents": updated,
	})
}

func (h *Handler) handleSSE(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth.ValidateHUD(r); !ok {
		h.auth.WriteUnauthorized(w)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := h.mgr.SubscribeHUD()
	defer unsub()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	for {
		select {
		case ev := <-ch:
			data, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

const hudLoginHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>AgentMesh Live HUD</title>
<style>
body{font-family:-apple-system,BlinkMacSystemFont,sans-serif;background:#0b1120;color:#e2e8f0;display:flex;justify-content:center;align-items:center;min-height:100vh;margin:0}
.card{background:#111827;border:1px solid #1f2937;border-radius:14px;padding:28px;max-width:380px;width:90%}
input{width:100%;box-sizing:border-box;padding:10px;border-radius:8px;border:1px solid #374151;background:#0b1120;color:#fff;margin:12px 0}
button{width:100%;padding:10px;border:0;border-radius:8px;background:#3b82f6;color:#fff;font-weight:600;cursor:pointer}
</style></head><body><div class="card">
<h2 style="margin:0 0 8px">AgentMesh Live HUD</h2>
<p style="color:#94a3b8;font-size:13px">输入本机授权口令（见 ~/.local/state/agentmesh/auth-secret.json）</p>
<form method="POST" action="/hud/login">
<input type="password" name="passphrase" placeholder="am_pass_..." required autofocus>
<button type="submit">进入实时看板</button>
</form></div></body></html>`

const hudPageHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>AgentMesh Live HUD</title>
<style>
body{font-family:-apple-system,BlinkMacSystemFont,ui-sans-serif,sans-serif;background:#0b1120;color:#e2e8f0;margin:0;padding:18px}
header{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px;border-bottom:1px solid #1e293b;padding-bottom:12px}
.badge{padding:3px 9px;border-radius:999px;font-size:12px;font-weight:600;background:#1e293b;color:#93c5fd}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(360px,1fr));gap:14px}
.card{background:#111827;border:1px solid #1f2937;border-radius:12px;padding:14px;display:flex;flex-direction:column;gap:8px}
.row{display:flex;justify-content:space-between;align-items:center;gap:8px}
.st-running,.st-starting{color:#fbbf24}.st-completed{color:#34d399}.st-failed,.st-cancelled,.st-timed_out{color:#f87171}
pre{background:#020617;border:1px solid #1e293b;border-radius:8px;padding:10px;font-size:12px;overflow:auto;max-height:220px;margin:0;white-space:pre-wrap;word-break:break-word;font-family:ui-monospace,SFMono-Regular,monospace}
button{background:#ef4444;color:#fff;border:0;border-radius:6px;padding:4px 10px;font-size:12px;cursor:pointer}
</style></head><body>
<header>
  <div><strong style="font-size:18px">AgentMesh Live HUD</strong> <span id="pool" class="badge">加载中...</span></div>
  <span id="conn" class="badge">SSE 连接中</span>
</header>
<div id="runs" class="grid"></div>
<script>
const liveLogs = {};
async function refresh() {
  const r = await fetch('/hud/api/runs');
  if (!r.ok) return;
  const data = await r.json();
  document.getElementById('pool').textContent = 'Warm Pool: ' + JSON.stringify(data.pool || {});
  const root = document.getElementById('runs');
  root.innerHTML = '';
  for (const run of (data.runs || [])) {
    const card = document.createElement('div');
    card.className = 'card';
    const text = liveLogs[run.run_id] || run.summary || run.live_activity || run.error || '(waiting...)';
    const files = (run.changed_files || []).map(function(f){ return f.path + ' (+' + f.added + '/-' + f.removed + ')'; }).join('\n');
    const add=(tag,value)=>{const el=document.createElement(tag);el.textContent=value;card.appendChild(el);return el};
    add('strong',run.agent+' · '+run.project);
    add('div',run.status+' · '+run.run_id+' · '+(run.elapsed_ms/1000).toFixed(1)+'s');
    if(run.status==='running') add('button','中断').onclick=()=>cancelRun(run.run_id);
    add('pre',text);
    if(files) add('pre',files);
    root.appendChild(card);
  }
}
async function cancelRun(id) {
  await fetch('/hud/api/cancel', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({run_id:id})});
  refresh();
}
const es = new EventSource('/hud/events');
es.onopen = () => { document.getElementById('conn').textContent = 'SSE 实时在线'; };
es.onerror = () => { document.getElementById('conn').textContent = 'SSE 重连中'; };
let scheduled=false;
es.onmessage = (e) => {
  try {
    const ev = JSON.parse(e.data);
    if (ev.run_id && ev.text) {
      const piece = ev.kind === 'message' ? ev.text : ('\n[' + ev.kind + '] ' + ev.text + '\n');
      liveLogs[ev.run_id] = ((liveLogs[ev.run_id] || '') + piece).slice(-4000);
    }
    if(!scheduled){scheduled=true;setTimeout(()=>{scheduled=false;refresh()},300)}
  } catch {}
};
refresh();
setInterval(()=>{if(es.readyState!==1) refresh()}, 10000);
</script></body></html>`

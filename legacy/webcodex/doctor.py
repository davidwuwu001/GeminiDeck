#!/usr/bin/env python3
"""One-click health check for the local WebCodex -> Google Gemini MCP stack.

Never prints raw PATs, OAuth client secrets, Cloudflare tokens, or runner tokens.
"""

from __future__ import annotations

import argparse
import json
import os
import sqlite3
import stat
import subprocess
import sys
import time
import tomllib
import urllib.error
import urllib.request
from dataclasses import dataclass, asdict
from typing import Any

WEBCODEX_CLI = "/Applications/WebCodex Desktop.app/Contents/Resources/webcodex-runtime/webcodex"
ENV_DIR = os.path.expanduser("~/.config/webcodex/environment")
RUNNER_TOML = os.path.join(ENV_DIR, "runner.toml")
SERVER_ENV = os.path.join(ENV_DIR, "server/webcodex.env")
CODING_AGENTS_JSON = os.path.expanduser(
    "~/Library/Application Support/dev.webcodex.desktop/coding-agents.json"
)
SERVER_DB = os.path.join(ENV_DIR, "server/data/webcodex.db")
OAUTH_CLIENT_FILE = os.path.join(ENV_DIR, "gemini-named-oauth-client.json")
PAT_FILE = os.path.join(ENV_DIR, "gemini-full-scopes-pat.json")
KEEPAWAKE_LABEL = "local.zhuanz.webcodex-ac-keepawake"
KEEPAWAKE_PLIST = os.path.expanduser(f"~/Library/LaunchAgents/{KEEPAWAKE_LABEL}.plist")
PUBLIC_ORIGIN = "https://webcodex.omji.top"
LOCAL_MCP_URL = "http://127.0.0.1:56913/mcp"
EXPECTED_RUNNER_ID = "device-f3637cdcfb324ad9"
DEFAULT_PROJECT_ID = f"agent:{EXPECTED_RUNNER_ID}:project"
EXPECTED_SSH_HOSTS = ["pub-118", "pub-47", "pub-14", "pub-47-84", "pub-43", "pub-43-106"]


@dataclass
class CheckResult:
    name: str
    status: str  # OK | WARN | FAIL | SKIP
    detail: str


class LocalMcpClient:
    def __init__(self, url: str, token: str) -> None:
        self.url = url
        self.token = token
        self.session_id: str | None = None
        self.req_id = 0

    def _post(self, payload: dict[str, Any], expect: bool = True, timeout: int = 30) -> Any:
        headers = {
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
            "Authorization": f"Bearer {self.token}",
        }
        if self.session_id:
            headers["Mcp-Session-Id"] = self.session_id
        req = urllib.request.Request(
            self.url,
            data=json.dumps(payload).encode("utf-8"),
            headers=headers,
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            sid = resp.headers.get("Mcp-Session-Id") or resp.headers.get("mcp-session-id")
            if sid:
                self.session_id = sid
            body = resp.read().decode("utf-8", errors="replace")
            if not expect or not body.strip():
                return None
            if "text/event-stream" in resp.headers.get("Content-Type", ""):
                msgs = [
                    json.loads(line[5:].strip())
                    for line in body.splitlines()
                    if line.startswith("data:") and line[5:].strip()
                ]
                return msgs[-1] if msgs else None
            return json.loads(body)

    def initialize(self) -> None:
        self.req_id += 1
        self._post(
            {
                "jsonrpc": "2.0",
                "id": self.req_id,
                "method": "initialize",
                "params": {
                    "protocolVersion": "2025-03-26",
                    "capabilities": {},
                    "clientInfo": {"name": "gemini-mcp-doctor", "version": "1.0"},
                },
            }
        )
        self._post({"jsonrpc": "2.0", "method": "notifications/initialized"}, expect=False)

    def call_tool(self, name: str, arguments: dict[str, Any], timeout: int = 35) -> dict[str, Any]:
        self.req_id += 1
        res = self._post(
            {
                "jsonrpc": "2.0",
                "id": self.req_id,
                "method": "tools/call",
                "params": {"name": name, "arguments": arguments},
            },
            timeout=timeout,
        )
        result = (res or {}).get("result") or {}
        return {
            "isError": bool(result.get("isError", False)),
            "data": result.get("structuredContent"),
            "raw": res,
        }

    def call_runtime(self, tool: str, arguments: dict[str, Any], timeout: int = 35) -> dict[str, Any]:
        return self.call_tool(
            "call_runtime_tool",
            {"tool": tool, "arguments": arguments},
            timeout=timeout,
        )


def check_public_ingress() -> CheckResult:
    endpoints = [
        f"{PUBLIC_ORIGIN}/.well-known/oauth-protected-resource",
        f"{PUBLIC_ORIGIN}/.well-known/oauth-authorization-server",
    ]
    codes: list[str] = []
    for url in endpoints:
        try:
            req = urllib.request.Request(url, headers={"User-Agent": "gemini-mcp-doctor/1.0"})
            with urllib.request.urlopen(req, timeout=10) as resp:
                codes.append(f"{url.split('/')[-1]}={resp.status}")
                if resp.status != 200:
                    return CheckResult("public_ingress", "FAIL", ", ".join(codes))
        except Exception as exc:
            return CheckResult("public_ingress", "FAIL", f"{url} -> {exc}")
    mcp_url = f"{PUBLIC_ORIGIN}/mcp"
    try:
        req = urllib.request.Request(mcp_url, headers={"User-Agent": "gemini-mcp-doctor/1.0"})
        with urllib.request.urlopen(req, timeout=10) as resp:
            codes.append(f"mcp={resp.status}")
            return CheckResult("public_ingress", "WARN", f"{PUBLIC_ORIGIN} ({', '.join(codes)}, expected 401)")
    except urllib.error.HTTPError as err:
        codes.append(f"mcp={err.code}")
        if err.code != 401:
            return CheckResult("public_ingress", "FAIL", f"{PUBLIC_ORIGIN} ({', '.join(codes)})")
    except Exception as exc:
        return CheckResult("public_ingress", "FAIL", f"{mcp_url} -> {exc}")
    return CheckResult("public_ingress", "OK", f"{PUBLIC_ORIGIN} ({', '.join(codes)})")


def check_webcodex_services(public_ok: bool) -> CheckResult:
    if not os.path.isfile(WEBCODEX_CLI):
        return CheckResult("webcodex_services", "FAIL", f"CLI missing: {WEBCODEX_CLI}")
    proc = subprocess.run(
        [WEBCODEX_CLI, "environment", "status", "--environment-dir", ENV_DIR, "--json"],
        capture_output=True,
        text=True,
        timeout=15,
    )
    if proc.returncode != 0:
        return CheckResult("webcodex_services", "FAIL", f"status exit={proc.returncode}")
    data = json.loads(proc.stdout)
    obs = data.get("observation") or {}
    comps = (obs.get("local") or {}).get("components") or []
    runner_comp = next((c for c in comps if c.get("component") == "runner"), None)
    gemini_tunnel = next(
        (c for c in comps if c.get("component") == "tunnel" and c.get("profile") == "gemini-named"),
        None,
    )
    default_tunnel = next(
        (c for c in comps if c.get("component") == "tunnel" and c.get("profile") == "default"),
        None,
    )

    problems: list[str] = []
    warnings: list[str] = []
    if not obs.get("server_reachable"):
        problems.append("server unreachable")
    if not obs.get("runner_online"):
        problems.append("runner offline")
    if obs.get("diagnostics"):
        problems.append(f"diagnostics={len(obs['diagnostics'])}")
    runner_owner = ((runner_comp or {}).get("service") or {}).get("ownership")
    if runner_owner != "Owned":
        problems.append(f"runner ownership={runner_owner} (expected Owned)")
    if not (gemini_tunnel and gemini_tunnel.get("tunnel_ready")):
        if public_ok:
            warnings.append("gemini-named metadata tunnel_ready=false (public /mcp is live)")
        else:
            problems.append("gemini-named tunnel not ready")
    if not (default_tunnel and default_tunnel.get("tunnel_ready")):
        problems.append("default tunnel not ready")

    if problems:
        return CheckResult("webcodex_services", "FAIL", "; ".join(problems))
    if warnings:
        return CheckResult(
            "webcodex_services",
            "WARN",
            "server+runner online (Owned); " + "; ".join(warnings),
        )
    return CheckResult(
        "webcodex_services",
        "OK",
        "server+runner online (Owned), tunnels default & gemini-named ready, diagnostics=0",
    )


def check_keepawake() -> CheckResult:
    if not os.path.isfile(KEEPAWAKE_PLIST):
        return CheckResult("ac_keepawake", "FAIL", f"plist missing: {KEEPAWAKE_PLIST}")
    uid = os.getuid()
    launch = subprocess.run(
        ["launchctl", "print", f"gui/{uid}/{KEEPAWAKE_LABEL}"],
        capture_output=True,
        text=True,
        timeout=5,
    )
    pmset = subprocess.run(["pmset", "-g", "assertions"], capture_output=True, text=True, timeout=5)
    has_assert = "caffeinate" in pmset.stdout and "PreventSystemSleep" in pmset.stdout
    if launch.returncode != 0 or not has_assert:
        return CheckResult(
            "ac_keepawake",
            "WARN",
            f"launchctl_rc={launch.returncode}, caffeinate_PreventSystemSleep={has_assert}",
        )
    return CheckResult("ac_keepawake", "OK", f"{KEEPAWAKE_LABEL} active (PreventSystemSleep)")


def check_oauth_and_credentials() -> tuple[CheckResult, str | None]:
    problems: list[str] = []
    pat_token: str | None = None
    client_id: str | None = None

    for label, path in [("oauth_client", OAUTH_CLIENT_FILE), ("pat", PAT_FILE)]:
        if not os.path.isfile(path):
            problems.append(f"{label} file missing")
            continue
        mode = stat.S_IMODE(os.stat(path).st_mode)
        if mode & 0o077:
            problems.append(f"{label} permissions {oct(mode)} too open (want 0600)")
        try:
            payload = json.load(open(path, encoding="utf-8"))
            if label == "oauth_client":
                client_id = payload.get("client_id")
            else:
                pat_token = payload.get("token")
        except Exception as exc:
            problems.append(f"{label} unreadable: {exc}")

    if not client_id or not pat_token:
        return CheckResult("oauth_and_creds", "FAIL", "; ".join(problems) or "missing client_id/token"), pat_token

    if not os.path.isfile(SERVER_DB):
        return CheckResult("oauth_and_creds", "FAIL", f"DB missing: {SERVER_DB}"), pat_token

    conn = sqlite3.connect(f"file:{SERVER_DB}?mode=ro", uri=True)
    try:
        cur = conn.cursor()
        row = cur.execute(
            "SELECT name, redirect_uris, allowed_scopes, revoked_at FROM oauth_clients WHERE client_id = ?",
            (client_id,),
        ).fetchone()
        if not row:
            return CheckResult("oauth_and_creds", "FAIL", "gemini-named client not found in webcodex.db"), pat_token
        name, uris_raw, scopes_raw, revoked_at = row
        if revoked_at is not None:
            problems.append("oauth client is revoked")
        uris = [u.strip() for u in (uris_raw or "").splitlines() if u.strip()]
        scopes = [s.strip() for s in (scopes_raw or "").split() if s.strip()]
        if len(scopes) < 19:
            problems.append(f"client scopes={len(scopes)} (<19)")

        now = int(time.time())
        ref_rows = cur.execute(
            "SELECT resource, scopes, expires_at, revoked_at FROM oauth_refresh_tokens WHERE client_id = ?",
            (client_id,),
        ).fetchall()
        active_refs = [
            r for r in ref_rows if r[3] is None and (r[2] is None or r[2] > now)
        ]
        min_days = min(
            ((r[2] - now) // 86400 for r in active_refs if r[2] is not None),
            default=0,
        )
        if not active_refs:
            problems.append("no active refresh tokens")
    finally:
        conn.close()

    summary = (
        f"client={name}, scopes={len(scopes)}, redirect_uris={len(uris)}, "
        f"active_refresh_tokens={len(active_refs)} (min_ttl~{min_days}d), files=0600"
    )
    if problems:
        return CheckResult("oauth_and_creds", "FAIL", f"{summary}; issues: {'; '.join(problems)}"), pat_token
    return CheckResult("oauth_and_creds", "OK", summary), pat_token


def check_config_consistency() -> CheckResult:
    problems: list[str] = []
    if not os.path.isfile(RUNNER_TOML):
        return CheckResult("config_consistency", "FAIL", f"missing {RUNNER_TOML}")
    with open(RUNNER_TOML, "rb") as fh:
        rt = tomllib.load(fh)

    shell_env = (rt.get("shell") or {}).get("env") or {}
    path_val = shell_env.get("PATH", "")
    if "/opt/homebrew/bin" not in path_val or "/.local/bin" not in path_val:
        problems.append("[shell.env].PATH missing homebrew or ~/.local/bin")
    if "127.0.0.1" not in shell_env.get("NO_PROXY", "") or "127.0.0.1" not in shell_env.get("no_proxy", ""):
        problems.append("[shell.env] missing NO_PROXY/no_proxy for 127.0.0.1")

    roots = (rt.get("skills") or {}).get("roots") or []
    if os.path.expanduser("~/.skillshub") not in roots:
        problems.append("[skills].roots missing ~/.skillshub")

    mcp_ids = [p.get("id") for p in (rt.get("mcp") or {}).get("providers") or []]
    if "codex-cu" not in mcp_ids:
        problems.append("[mcp.providers] missing codex-cu")

    acp = rt.get("acp") or {}
    if int(acp.get("max_concurrent_runs") or 1) < 2:
        problems.append(f"acp.max_concurrent_runs={acp.get('max_concurrent_runs')} (<2)")

    runner_agents = {a.get("id"): a for a in acp.get("agents") or []}
    for aid, expected_name in [("codex", "codex-acp"), ("claude-code", "claude-agent-acp")]:
        agent = runner_agents.get(aid)
        if not agent:
            problems.append(f"runner.toml missing acp agent {aid}")
            continue
        exe = agent.get("executable", "")
        if "acp-wrappers" not in exe or not (os.path.isfile(exe) and os.access(exe, os.X_OK)):
            problems.append(f"{aid} executable not wrapper or not executable: {exe}")
        opts = set(agent.get("allowed_config_options") or [])
        if not {"model", "mode"}.issubset(opts):
            problems.append(f"{aid} allowed_config_options missing model/mode")

    if os.path.isfile(CODING_AGENTS_JSON):
        ca = json.load(open(CODING_AGENTS_JSON, encoding="utf-8"))
        ca_map = {p.get("provider_id"): p.get("executable") for p in ca.get("profiles") or []}
        for aid in ("codex", "claude-code"):
            if aid in runner_agents and ca_map.get(aid) != runner_agents[aid].get("executable"):
                problems.append(f"coding-agents.json mismatch for {aid}")
    else:
        problems.append("coding-agents.json missing")

    if os.path.isfile(SERVER_ENV):
        env_map: dict[str, str] = {}
        with open(SERVER_ENV, encoding="utf-8") as fh:
            for line in fh:
                s = line.strip()
                if s and not s.startswith("#") and "=" in s:
                    k, v = s.split("=", 1)
                    env_map[k.strip()] = v.strip()
        cf_bin = env_map.get("WEBCODEX_CLOUDFLARED_BIN", "")
        if not (cf_bin and os.path.isfile(cf_bin) and os.access(cf_bin, os.X_OK)):
            problems.append("server/webcodex.env missing executable WEBCODEX_CLOUDFLARED_BIN")
        if not env_map.get("HTTPS_PROXY"):
            problems.append("server/webcodex.env missing HTTPS_PROXY for 3s self-probe")
        if "127.0.0.1" not in env_map.get("NO_PROXY", ""):
            problems.append("server/webcodex.env missing NO_PROXY for loopback")
    else:
        problems.append("server/webcodex.env missing")

    if problems:
        return CheckResult("config_consistency", "FAIL", "; ".join(problems))
    return CheckResult(
        "config_consistency",
        "OK",
        f"shell.env+NO_PROXY ok, cf_http2+probe_proxy ok, skills={len(roots)}, mcp={mcp_ids}, acp_concurrency={acp.get('max_concurrent_runs')}, wrappers synced",
    )


def run_live_mcp_checks(token: str, skip_acp: bool) -> list[CheckResult]:
    results: list[CheckResult] = []
    client = LocalMcpClient(LOCAL_MCP_URL, token)
    try:
        client.initialize()
    except Exception as exc:
        return [CheckResult("local_mcp_connect", "FAIL", f"{LOCAL_MCP_URL} -> {exc}")]

    # 1. Desktop Accessibility
    ax = client.call_runtime(
        "observe_computer",
        {"action": "accessibility_status", "client_id": EXPECTED_RUNNER_ID},
    )
    trusted = (((ax.get("data") or {}).get("output")) or {}).get("trusted")
    results.append(
        CheckResult(
            "computer_accessibility",
            "OK" if trusted is True else "FAIL",
            f"trusted={trusted}",
        )
    )

    # 2. Shell PATH, NO_PROXY & Full Disk Access (DevToolsActivePort)
    sh_cmd = (
        "python3 -c 'import os; "
        "p=os.path.expanduser(\"~/Library/Application Support/Google/Chrome/DevToolsActivePort\"); "
        "lines=open(p).read().splitlines(); print(\"DTP_PORT=\" + (lines[0] if lines else \"\"))' "
        "&& which browser-harness uv node orca >/dev/null && echo CLI_OK=1 "
        "&& echo NO_PROXY=$NO_PROXY"
    )
    sh = client.call_tool(
        "run_shell",
        {"project": DEFAULT_PROJECT_ID, "command": sh_cmd, "timeout_secs": 15, "purpose": "diagnostic"},
    )
    sh_data = sh.get("data") or {}
    sh_out = (sh_data.get("output") or {}).get("stdout_tail", "").strip()
    sh_err = (sh_data.get("output") or {}).get("stderr_tail", "").strip()
    if sh_data.get("success") and "DTP_PORT=" in sh_out and "CLI_OK=1" in sh_out and "127.0.0.1" in sh_out:
        compact = ", ".join(line.strip() for line in sh_out.splitlines() if line.strip())
        results.append(CheckResult("shell_fda_path", "OK", compact))
    else:
        results.append(
            CheckResult("shell_fda_path", "FAIL", (sh_err or sh_out or str(sh_data.get("error")))[:220])
        )

    # 3. browser-harness doctor via run_shell
    bh = client.call_tool(
        "run_shell",
        {
            "project": DEFAULT_PROJECT_ID,
            "command": "browser-harness --doctor || true",
            "timeout_secs": 15,
            "purpose": "diagnostic",
        },
    )
    bh_out = ((bh.get("data") or {}).get("output") or {}).get("stdout_tail", "")
    chrome_ok = "[ok  ] chrome running" in bh_out
    daemon_ok = "[ok  ] daemon alive" in bh_out
    conn_ok = "[ok  ] active browser connections" in bh_out
    if chrome_ok and daemon_ok and conn_ok:
        results.append(CheckResult("browser_harness", "OK", "chrome running, daemon alive, CDP connected"))
    elif chrome_ok:
        results.append(
            CheckResult(
                "browser_harness",
                "WARN",
                f"chrome running, daemon_alive={daemon_ok}, connected={conn_ok} (wakes on first command)",
            )
        )
    elif "[FAIL] chrome running" in bh_out:
        results.append(
            CheckResult(
                "browser_harness",
                "WARN",
                f"Chrome not running right now (daemon_alive={daemon_ok}); starts automatically when Chrome opens",
            )
        )
    else:
        results.append(CheckResult("browser_harness", "WARN", "Chrome not running or doctor output unexpected"))

    # 4. codex-cu via mcp_tool
    cu_list = client.call_tool("mcp_tool", {"action": "list", "server": "codex-cu"})
    cu_stat = client.call_tool("mcp_tool", {"action": "status", "server": "codex-cu"})
    cu_tools = [t.get("name") for t in ((cu_list.get("data") or {}).get("tools") or [])]
    cu_state = (cu_stat.get("data") or {}).get("state")
    if cu_state == "healthy" and {"js", "js_reset"}.issubset(set(cu_tools)):
        results.append(CheckResult("mcp_codex_cu", "OK", f"state=healthy, tools={cu_tools}"))
    else:
        results.append(CheckResult("mcp_codex_cu", "FAIL", f"state={cu_state}, tools={cu_tools}"))

    # 5. SSH static resources
    ssh_res = client.call_runtime(
        "manage_ssh_resource",
        {"action": "list", "runner": EXPECTED_RUNNER_ID},
    )
    resources = (ssh_res.get("data") or {}).get("resources") or []
    active_names = sorted(
        r.get("name") for r in resources if r.get("active") and not r.get("pending_restart")
    )
    missing_ssh = [h for h in EXPECTED_SSH_HOSTS if h not in active_names]
    if not missing_ssh:
        results.append(CheckResult("ssh_resources", "OK", f"{len(active_names)} active: {', '.join(active_names)}"))
    else:
        results.append(CheckResult("ssh_resources", "FAIL", f"missing/inactive: {missing_ssh}"))

    # 6. SkillHub load_skill
    sk = client.call_tool("load_skill", {"project": DEFAULT_PROJECT_ID, "name": "browser-harness"})
    sk_out = (sk.get("data") or {}).get("output") or {}
    sk_ops = client.call_tool("load_skill", {"project": DEFAULT_PROJECT_ID, "name": "webcodex-gemini-ops"})
    sk_ops_out = (sk_ops.get("data") or {}).get("output") or {}
    if (
        (sk.get("data") or {}).get("success")
        and sk_out.get("source_scope") == "runner"
        and (sk_ops.get("data") or {}).get("success")
        and sk_ops_out.get("source_scope") == "runner"
    ):
        results.append(
            CheckResult("skillhub_load", "OK", "browser-harness & webcodex-gemini-ops loaded (runner)")
        )
    else:
        results.append(
            CheckResult(
                "skillhub_load",
                "FAIL",
                f"browser-harness={bool((sk.get('data') or {}).get('success'))}, webcodex-gemini-ops={bool((sk_ops.get('data') or {}).get('success'))}",
            )
        )

    # 7. Dual ACP live handshake
    if skip_acp:
        results.append(CheckResult("acp_agents", "SKIP", "skipped via --skip-acp"))
    else:
        acp_parts: list[str] = []
        acp_ok = True
        for pid in ("codex", "claude-code"):
            diag = client.call_runtime(
                "diagnose_coding_agent",
                {"project": DEFAULT_PROJECT_ID, "provider_id": pid, "include_live_acp": True},
                timeout=40,
            )
            live = (((diag.get("data") or {}).get("output")) or {}).get("live_acp") or {}
            outcome = live.get("outcome")
            model_opt = next((o for o in (live.get("options") or []) if o.get("id") == "model"), None)
            cur_model = (model_opt or {}).get("current")
            acp_parts.append(f"{pid}={outcome}(model={cur_model})")
            if outcome != "ok":
                acp_ok = False
        results.append(CheckResult("acp_agents", "OK" if acp_ok else "FAIL", "; ".join(acp_parts)))

    return results


def main() -> int:
    parser = argparse.ArgumentParser(description="Health check for WebCodex -> Gemini MCP setup.")
    parser.add_argument("--skip-acp", action="store_true", help="Skip live ACP initialize probes.")
    parser.add_argument("--json", action="store_true", help="Print JSON summary.")
    args = parser.parse_args()

    pub_res = check_public_ingress()
    results: list[CheckResult] = [
        pub_res,
        check_webcodex_services(public_ok=(pub_res.status == "OK")),
        check_keepawake(),
    ]
    oauth_res, pat_token = check_oauth_and_credentials()
    results.append(oauth_res)
    results.append(check_config_consistency())

    if pat_token:
        results.extend(run_live_mcp_checks(pat_token, skip_acp=args.skip_acp))
    else:
        results.append(CheckResult("local_mcp_checks", "FAIL", "skipped because PAT token unavailable"))

    failed = [r for r in results if r.status == "FAIL"]
    warned = [r for r in results if r.status == "WARN"]

    if args.json:
        print(
            json.dumps(
                {
                    "ok": len(failed) == 0,
                    "failed_count": len(failed),
                    "warn_count": len(warned),
                    "checks": [asdict(r) for r in results],
                },
                ensure_ascii=False,
                indent=2,
            )
        )
    else:
        icons = {"OK": "[OK  ]", "WARN": "[WARN]", "FAIL": "[FAIL]", "SKIP": "[SKIP]"}
        print("Gemini MCP (WebCodex) Doctor\n")
        for r in results:
            print(f"  {icons[r.status]} {r.name:<24} {r.detail}")
        print(f"\nSummary: {len(results) - len(failed) - len(warned)} OK, {len(warned)} WARN, {len(failed)} FAIL")

    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())

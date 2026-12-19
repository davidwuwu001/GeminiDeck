"""Loopback-only health check. --agents tests Codex/Claude; --stdio tests local stdio bridge."""
import argparse
import http.client
import json
import pathlib
import subprocess
import time


def rpc(method, params):
    secret = pathlib.Path.home() / ".local/state/agentmesh/auth-secret.json"
    if secret.stat().st_mode & 0o077:
        raise PermissionError("expected private credentials")
    token = json.loads(secret.read_text())["local_bearer"]
    conn = http.client.HTTPConnection("127.0.0.1", 57100, timeout=65)
    body = json.dumps(dict(jsonrpc="2.0", id=1, method=method, params=params))
    start = time.monotonic()
    try:
        conn.request("POST", "/mcp", body, {"Content-Type": "application/json",
                     "Authorization": "Bearer " + token})
        response = conn.getresponse()
        raw = response.read()
        print(params.get("name", method), response.status, len(raw), "bytes",
              round(1000*(time.monotonic()-start), 1), "ms", flush=True)
        if response.status != 200 or "result" not in json.loads(raw):
            raise RuntimeError("MCP request failed")
        return json.loads(raw)["result"]
    finally:
        conn.close()


def call(name, **args):
    result = rpc("tools/call", dict(name=name, arguments=args))
    if result.get("isError"):
        raise RuntimeError(name + " failed")
    return json.loads(result["content"][0]["text"])


def finish(runs):
    if any(r["status"] in ("running", "starting") for r in runs):
        return call("agent_manage", action="wait", run_ids=[r["run_id"] for r in runs],
                    wait_secs=50)["runs"]
    return runs


def verify(runs, markers):
    for r in runs:
        print(r["agent"], r["status"], r["elapsed_ms"], "ms", r["run_id"],
              "expected reply:", r.get("summary", "").strip() == markers[r["agent"]])
    if len(runs) != len(markers) or not all(
            r["status"] == "completed" and r.get("summary", "").strip() == markers[r["agent"]]
            for r in runs):
        raise RuntimeError("agent check incomplete; inspect HUD before retry")


def check_stdio():
    bin_path = pathlib.Path.home() / ".local/state/agentmesh/bin/agentmesh"
    payload = "\n".join([
        json.dumps({"jsonrpc": "2.0", "id": 1, "method": "initialize",
                    "params": {"protocolVersion": "2026-07-28", "capabilities": {},
                               "clientInfo": {"name": "doctor-stdio", "version": "1"}}}),
        json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}),
        json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": {}}),
        json.dumps({"jsonrpc": "2.0", "id": 3, "method": "tools/call",
                    "params": {"name": "shell_exec", "arguments": {"command": "echo AM_STDIO_OK"}}}),
    ]) + "\n"
    start = time.monotonic()
    proc = subprocess.run(
        [str(bin_path), "stdio", "--no-autostart"],
        input=payload,
        text=True,
        capture_output=True,
        timeout=30,
    )
    elapsed = round(1000 * (time.monotonic() - start), 1)
    if proc.returncode != 0:
        raise RuntimeError(f"stdio bridge exited {proc.returncode}: {proc.stderr.strip()}")
    lines = [ln for ln in proc.stdout.splitlines() if ln.strip()]
    if len(lines) != 3:
        raise RuntimeError(f"expected 3 stdio responses, got {len(lines)}: {proc.stdout!r}")
    by_id = {json.loads(ln)["id"]: json.loads(ln)["result"] for ln in lines}
    tools = by_id[2]["tools"]
    ws_read = next((t for t in tools if t["name"] == "workspace_read"), None)
    if not ws_read or not ws_read.get("annotations", {}).get("readOnlyHint"):
        raise RuntimeError("workspace_read missing readOnlyHint annotation over stdio")
    shell_res = json.loads(by_id[3]["content"][0]["text"])
    if shell_res.get("stdout", "").strip() != "AM_STDIO_OK":
        raise RuntimeError(f"stdio shell_exec mismatch: {shell_res}")
    print(f"stdio bridge OK ({len(tools)} tools, annotations verified) {elapsed} ms", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--agents", action="store_true")
    parser.add_argument("--stdio", action="store_true")
    args = parser.parse_args()
    rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                       "clientInfo": {"name": "doctor", "version": "1"}})
    print(len(rpc("tools/list", {})["tools"]), "tools")
    if call("shell_exec", command="echo AM_OK")["stdout"].strip() != "AM_OK":
        raise RuntimeError("shell check failed")
    if args.stdio:
        check_stdio()
    if args.agents:
        markers = {"codex": "AM_CODEX_OK", "claude": "AM_CLAUDE_OK"}
        tasks = [dict(agent=a, project="gemini-mcp", instruction="No tools. Reply only " + m)
                 for a, m in markers.items()]
        runs = call("agent_run", tasks=tasks, wait_secs=55)["runs"]
        runs = finish(runs)
        verify(runs, markers)
        first = runs[0]
        warm = call("agent_manage", action="resume", run_id=first["run_id"],
                    message="No tools. Reply only AM_WARM_OK", wait_secs=55)["runs"]
        warm = finish(warm)
        verify(warm, {"codex": "AM_WARM_OK"})
        if not first.get("session_id") or first["session_id"] != warm[0].get("session_id"):
            raise RuntimeError("session changed")

"""Loopback-only health check. --agents sends two short prompts and one follow-up."""
import argparse
import http.client
import json
import pathlib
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


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--agents", action="store_true")
    args = parser.parse_args()
    rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                       "clientInfo": {"name": "doctor", "version": "1"}})
    print(len(rpc("tools/list", {})["tools"]), "tools")
    if call("shell_exec", command="echo AM_OK")["stdout"].strip() != "AM_OK":
        raise RuntimeError("shell check failed")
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

#!/usr/bin/env python3
"""Loopback-only A/B benchmark: AgentMesh (57100) vs WebCodex (56913).

Runs the same fixed tasks alternately against both local MCP services and
prints a redacted structured JSON report: latency percentiles, response bytes,
success rate and environment. Never prints tokens or tool output.
"""
from __future__ import annotations

import argparse
import http.client
import json
import os
import platform
import stat
import subprocess
import sys
import time
from datetime import datetime, timezone
from typing import Any

AGENTMESH_PORT = 57100
WEBCODEX_PORT = 56913
AGENTMESH_SECRET = os.path.expanduser("~/.local/state/agentmesh/auth-secret.json")
WEBCODEX_PAT = os.path.expanduser("~/.config/webcodex/environment/gemini-full-scopes-pat.json")
WEBCODEX_PROJECT = "agent:device-f3637cdcfb324ad9:project"
AGENTMESH_PROJECT = "gemini-mcp"
REPO_DIR = "/Users/Zhuanz/Documents/project/gemini-mcp"
MARKER = "AM_BENCH_OK"
MAX_RESPONSE = 8 * 1024 * 1024


def load_secret(path: str, key: str) -> str:
    if stat.S_IMODE(os.stat(path).st_mode) & 0o077:
        raise PermissionError("credential file permissions are too open")
    with open(path, encoding="utf-8") as handle:
        value = json.load(handle).get(key)
    if not isinstance(value, str) or not value:
        raise ValueError("credential field missing")
    return value


def parse_body(text: str, content_type: str) -> dict[str, Any] | None:
    if not text.strip():
        return None
    if "text/event-stream" in content_type:
        messages = [
            json.loads(line[5:].strip())
            for line in text.splitlines()
            if line.startswith("data:") and line[5:].strip()
        ]
        return messages[-1] if messages else None
    return json.loads(text)


def http_post(port: int, headers: dict[str, str], body: dict[str, Any], timeout: float) -> tuple[int, int, Any, dict[str, str]]:
    """Loopback HTTP via http.client; no proxy, no redirect following, fixed port."""
    payload = json.dumps(body).encode("utf-8")
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    try:
        conn.request(
            "POST",
            "/mcp",
            body=payload,
            headers={
                "Content-Type": "application/json",
                "Accept": "application/json, text/event-stream",
                **headers,
            },
        )
        response = conn.getresponse()
        data = response.read(MAX_RESPONSE + 1)
        if len(data) > MAX_RESPONSE:
            raise ValueError("response exceeded size limit")
        response_headers = {k.lower(): v for k, v in response.getheaders()}
        content_type = response_headers.get("content-type", "").lower()
        text = data.decode("utf-8", errors="replace")
        reply = parse_body(text, content_type) if 200 <= response.status < 300 else None
        return response.status, len(data), reply, response_headers
    finally:
        conn.close()


class Client:
    def __init__(self, label: str, port: int, token: str, timeout: float) -> None:
        self.label = label
        self.port = port
        self.token = token
        self.timeout = timeout
        self.request_id = 0
        self.session_id: str | None = None
        self.samples: list[dict[str, Any]] = []

    def rpc(self, method: str, params: dict[str, Any]) -> tuple[int, int, Any, dict[str, str]]:
        self.request_id += 1
        headers = {"Authorization": f"Bearer {self.token}"}
        if self.session_id:
            headers["Mcp-Session-Id"] = self.session_id
        start = time.monotonic()
        try:
            status, size, reply, response_headers = http_post(
                self.port,
                headers,
                {"jsonrpc": "2.0", **({} if method.startswith("notifications/") else {"id": self.request_id}), "method": method, "params": params},
                self.timeout,
            )
        except (OSError, ValueError, http.client.HTTPException) as exc:
            self.samples.append(
                {"ok": False, "ms": round((time.monotonic() - start) * 1000, 2), "bytes": 0, "error": type(exc).__name__}
            )
            raise RuntimeError(f"{self.label} {method} transport failed ({type(exc).__name__})") from None
        elapsed_ms = round((time.monotonic() - start) * 1000, 2)
        if not 200 <= status < 300:
            self.samples.append({"ok": False, "ms": elapsed_ms, "bytes": size, "http": status})
            raise RuntimeError(f"{self.label} {method} HTTP {status}")
        if isinstance(reply, dict) and reply.get("error"):
            code = (reply["error"] or {}).get("code") if isinstance(reply["error"], dict) else None
            self.samples.append({"ok": False, "ms": elapsed_ms, "bytes": size, "rpc_error": code})
            raise RuntimeError(f"{self.label} {method} JSON-RPC error")
        self.samples.append({"ok": True, "ms": elapsed_ms, "bytes": size})
        return status, size, reply, response_headers

    def initialize(self, protocol: str) -> None:
        _, _, reply, response_headers = self.rpc(
            "initialize",
            {
                "protocolVersion": protocol,
                "capabilities": {},
                "clientInfo": {"name": "agentmesh-benchmark", "version": "1.0"},
            },
        )
        self.session_id = response_headers.get("mcp-session-id") or None
        self.rpc("notifications/initialized", {})

    def tools_list(self) -> int:
        _, _, reply, _ = self.rpc("tools/list", {})
        tools = reply.get("result", {}).get("tools") or []
        return len(tools)

    def shell(self, command: str) -> str:
        """Run command in REPO_DIR; return stdout text ('' on failure)."""
        try:
            if self.label == "agentmesh":
                _, _, reply, _ = self.rpc(
                    "tools/call",
                    {"name": "shell_exec", "arguments": {"command": command, "project": AGENTMESH_PROJECT, "cwd": "."}},
                )
                result = reply.get("result") or {}
                if result.get("isError"):
                    return ""
                payload = json.loads(result["content"][0]["text"])
                if payload.get("status") != "completed" or payload.get("exit_code") != 0:
                    return ""
                return payload.get("stdout") or ""
            _, _, reply, _ = self.rpc(
                "tools/call",
                {
                    "name": "run_shell",
                    "arguments": {
                            "project": WEBCODEX_PROJECT,
                            "command": "cd " + REPO_DIR + " && " + command,
                            "timeout_secs": 15,
                            "purpose": "diagnostic",
                    },
                },
            )
            result = reply.get("result") or {}
            if result.get("isError"):
                return ""
            data = result.get("structuredContent")
            if not data:
                data = json.loads(result["content"][0]["text"])
            if not data.get("success"):
                return ""
            return (data.get("output") or {}).get("stdout_tail") or ""
        except (RuntimeError, KeyError, IndexError, TypeError, ValueError):
            return ""


def percentile(values: list[float], pct: int) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    index = min(len(ordered) - 1, max(0, round((pct / 100) * (len(ordered) - 1))))
    return round(ordered[index], 2)


def summarize(samples: list[dict[str, Any]]) -> dict[str, Any]:
    ok = [s for s in samples if s.get("ok")]
    latency = [s["ms"] for s in ok]
    sizes = [s["bytes"] for s in ok]
    return {
        "requests": len(samples),
        "success": len(ok),
        "success_rate": round(len(ok) / len(samples), 4) if samples else 0.0,
        "latency_ms": {
            "p50": percentile(latency, 50),
            "p90": percentile(latency, 90),
            "p95": percentile(latency, 95),
            "p99": percentile(latency, 99),
            "min": round(min(latency), 2) if latency else 0.0,
            "max": round(max(latency), 2) if latency else 0.0,
        },
        "bytes": {"min": min(sizes) if sizes else 0, "p50": percentile(sizes, 50), "max": max(sizes) if sizes else 0},
    }


def environment() -> dict[str, Any]:
    info = platform.uname()
    git_branch = ""
    try:
        git_branch = subprocess.run(
            ["git", "rev-parse", "--short", "HEAD"],
            cwd=REPO_DIR,
            capture_output=True,
            text=True,
            timeout=5,
            check=False,
        ).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        pass
    return {
        "timestamp": datetime.now(timezone.utc).isoformat(timespec="seconds"),
        "host": info.machine,
        "os": f"{info.system} {info.release}",
        "python": platform.python_version(),
        "repo_head": git_branch,
        "loadavg": os.getloadavg(),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Loopback-only A/B benchmark for AgentMesh vs WebCodex.")
    parser.add_argument("--rounds", type=int, default=5, help="Alternate rounds per service (default 5).")
    parser.add_argument("--timeout", type=float, default=20.0, help="Per-request timeout in seconds (default 20).")
    args = parser.parse_args()
    if args.rounds < 1:
        parser.error("--rounds must be >= 1")

    clients: list[Client] = []
    try:
        clients.append(Client("agentmesh", AGENTMESH_PORT, load_secret(AGENTMESH_SECRET, "local_bearer"), args.timeout))
        clients.append(Client("webcodex", WEBCODEX_PORT, load_secret(WEBCODEX_PAT, "token"), args.timeout))
    except (OSError, ValueError, PermissionError) as exc:
        print(f"credential check failed: {type(exc).__name__}", file=sys.stderr)
        return 2

    report: dict[str, Any] = {
        "schema": "agentmesh-benchmark/1",
        "redaction": "no tokens, cookies, paths or command output are included",
        "environment": environment(),
        "caveats": [
            "Loopback only: measures local MCP services, not Gemini web/app end-to-end timing.",
            "Web page timing samples include model reasoning, approval and network; not covered here.",
        ],
        "services": {},
    }
    git_head = report["environment"].get("repo_head") or ""
    readme_bytes = os.path.getsize(os.path.join(REPO_DIR, "README.md")) if os.path.isfile(os.path.join(REPO_DIR, "README.md")) else 0
    report["baseline"] = {"cwd": "repo (shared)", "git_rev_parse_short_head": git_head, "readme_md_bytes": readme_bytes}
    ok = True
    for client in clients:
        report["services"][client.label] = {"port": client.port, "tools": None, "tasks": {}}
        try:
            client.initialize("2025-06-18" if client.label == "agentmesh" else "2025-03-26")
            report["services"][client.label]["tools"] = client.tools_list()
        except RuntimeError:
            report["services"][client.label]["error"] = "initialize failed"
            ok = False
    tasks: list[tuple[str, Any, Any]] = [
        ("tools/list", lambda c: c.tools_list(), lambda out: out > 0),
        ("echo", lambda c: c.shell("echo " + MARKER), lambda out: out.strip() == MARKER),
        ("git rev-parse", lambda c: c.shell("git rev-parse --short HEAD"),
         lambda out: out.strip() == git_head if git_head else False),
        ("wc", lambda c: c.shell("wc -c < README.md"),
         lambda out: out.strip() == str(readme_bytes) if readme_bytes else False),
    ]
    for round_index in range(args.rounds):
        # Alternate service order every round to cancel warm-up / ordering bias.
        order = clients if round_index % 2 == 0 else list(reversed(clients))
        report.setdefault("rounds", []).append({"round": round_index + 1, "order": [c.label for c in order]})
        for client in order:
            entry = report["services"][client.label]
            for name, task, check in tasks:
                start = len(client.samples)
                try:
                    output = task(client)
                except RuntimeError:
                    output = None
                sample = client.samples[start] if len(client.samples) > start else {"ok": False, "ms": 0, "bytes": 0}
                sample["ok"] = bool(sample.get("ok")) and output is not None and bool(check(output))
                entry["tasks"].setdefault(name, {"samples": []})
                entry["tasks"][name]["samples"].append(
                    {"round": round_index + 1, **sample, "passed": sample["ok"]}
                )

    for client in clients:
        entry = report["services"][client.label]
        entry["overall"] = summarize(client.samples)
        for name, task in entry["tasks"].items():
            entry["tasks"][name] = {
                **summarize(task["samples"]),
                "passed": sum(1 for s in task["samples"] if s["passed"]),
                "samples": task["samples"],
            }
        entry["ok"] = "error" not in entry and all(t["passed"] == t["requests"] for t in entry["tasks"].values()) and len(entry["tasks"]) == 4
        ok = ok and entry["ok"]
    print(json.dumps(report, ensure_ascii=False, indent=2))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())

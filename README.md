# Gemini MCP 本机基线与运维仓（基于 WebCodex Desktop）

本目录沉淀将 **Google Gemini（网页 / Mac App / 手机 App）** 通过固定域名 **`https://webcodex.omji.top/mcp`** 接入本机 macOS 的完整基线、避坑手册、脱敏配置模板与一键体检脚本。

> **安全原则**：本仓库只存放脱敏模板、路径索引和运维脚本，**严禁存放任何明文 PAT、OAuth Client Secret、Cloudflare Token、Runner Token 或 SSH 私钥**。

## 整体链路架构

```text
Google Gemini (Web / Mac App / Mobile App，多账号)
        │  HTTPS + OAuth 2.0 (19 scopes, 共享 Manual Client)
        ▼
Cloudflare Edge (webcodex.omji.top → CNAME webcodex-desktop tunnel)
        │  cloudflared (http2，Heysocks 规则直连，不走代理)
        ▼
WebCodex Server (127.0.0.1:56913 / 专用 CF OAuth 入口 127.0.0.1:55740)
        │  WebSocket
        ▼
WebCodex Runner (device-f3637cdcfb324ad9，LaunchAgent 受管 Owned)
  ├── 项目与 Shell (`[shell.env]` 含完整 PATH + 本地 NO_PROXY)
  ├── 本地 Skills (`~/.skillshub`, 121+ skills，含 `browser-harness`)
  ├── 本地 MCP (`mcp_tool` → `codex-cu` 桌面后台控制)
  ├── 浏览器控制 (`browser-harness` CDP 常驻 / WebCodex 托管浏览器 + Browser Bridge 扩展)
  ├── 桌面兜底 (`computer:*`，已授屏幕录制 + 辅助功能)
  ├── 远程 SSH (`pub-118`, `pub-47`, `pub-14`, `pub-47-84`, `pub-43`, `pub-43-106`)
  └── 并行编码代理 (ACP 包装脚本 → `codex` + `claude-code`, `max_concurrent_runs = 4`)
```

## 快速体检

WebCodex 升级、系统重启或排查异常后，直接运行一键体检：

```bash
python3 /Users/Zhuanz/Documents/project/gemini-mcp/scripts/doctor.py
```

常用参数：
- `--skip-acp`：跳过实连 ACP 握手（约 1 秒完成基础检查）
- `--json`：输出机器可读 JSON 报告

## 本机关键路径索引

| 组件 | 实际路径 | 说明 |
| --- | --- | --- |
| WebCodex CLI | `/Applications/WebCodex Desktop.app/Contents/Resources/webcodex-runtime/webcodex` | v0.5.1 |
| WebCodex Runner | `/Applications/WebCodex Desktop.app/Contents/Resources/webcodex-runtime/webcodex-runner` | `device-f3637cdcfb324ad9`，需辅助功能权限 |
| WebCodex 外层 App | `/Applications/WebCodex Desktop.app` | `dev.webcodex.desktop`，需完全磁盘访问权限 |
| Runner 配置 | `~/.config/webcodex/environment/runner.toml` | SSH / `[mcp]` / `[shell.env]` / `[acp]` / `[skills]` |
| Desktop ACP 同步配置 | `~/Library/Application Support/dev.webcodex.desktop/coding-agents.json` | 与 `runner.toml` 保持一致防桌面端覆盖 |
| Server 数据库 | `~/.config/webcodex/environment/server/data/webcodex.db` | OAuth 客户端与刷新令牌状态 |
| Server Bootstrap 凭据 | `~/.config/webcodex/environment/server/webcodex.env` | 含 `WEBCODEX_TOKEN`（`oauth` 管理命令使用） |
| `cloudflared` HTTP/2 包装器 | `~/.local/state/webcodex/cloudflared-http2-wrapper` | `0700`，通过 `WEBCODEX_CLOUDFLARED_BIN` 强制 IPv4 + HTTP/2 |
| 19 权限 Manual OAuth 凭据 | `~/.config/webcodex/environment/gemini-named-oauth-client.json` | `0600`，多账号复用同一 Client ID / Secret |
| 19 权限登录 PAT | `~/.config/webcodex/environment/gemini-full-scopes-pat.json` | `0600`，授权页登录与本地体检使用 |
| 插电防休眠 LaunchAgent | `~/Library/LaunchAgents/local.zhuanz.webcodex-ac-keepawake.plist` | `/usr/bin/caffeinate -s` |
| `codex-cu` 代理 | `~/.local/state/webcodex/codex-cu-mcp/bin/codex-cu-mcp` | 复用 ChatGPT 内置 Node 与 `Codex Computer Use.app` |
| ACP 包装脚本 | `~/.local/state/webcodex/acp-wrappers/{codex-acp,claude-agent-acp}` | `0700`，注入完整 `PATH` 与本地 `NO_PROXY` |
| Chrome 扩展桥接 | `~/.local/state/webcodex/browser-bridge/` | `WebCodex Browser Bridge`（ID: `pjhnlafbcbgcgjpkfiomhjnhpnaohgcg`） |
| 运维 Skill | `~/.skillshub/webcodex-gemini-ops/SKILL.md` | 已软链到 `~/.codex/skills`、`~/.claude/skills`、`~/.agents/skills` |

## 能力矩阵与分工

| 场景 | 首选链路 | 备用链路 | 边界说明 |
| --- | --- | --- | --- |
| 桌面原生 App 控制 | `mcp_tool` → `codex-cu` | WebCodex `computer:*` | `codex-cu` 后台不抢鼠标；其浏览器标签 API 在 Codex 外不可用 |
| Chrome 网页控制 | `load_skill("browser-harness")` + `run_shell` | WebCodex `browser:*` + Browser Bridge | 受限域名（如 `xiaohongshu.com`）可能被 Gemini 平台侧拦截 |
| 服务器运维 | 静态 SSH 资源（6 台） | — | 复用本机 `~/.ssh/config`，用完清空 `execution_context` |
| 本地工作流 Skill | `load_skill`（`~/.skillshub`） | — | 121+ Skill 已挂载，`run_shell` 含完整 `PATH` |
| 编码子代理 | `start_coding_agent`（`codex` / `claude-code`） | CLI 非交互调用 | 支持并行（上限 4），`allowed_config_options = ["model", "mode"]` |

## 文档导航

- 排障与防坑手册：[docs/troubleshooting.md](docs/troubleshooting.md)
- Gemini 指令模板（Gem / Saved Info）：[docs/gemini-instructions.md](docs/gemini-instructions.md)
- 脱敏配置模板：[templates/](templates/)
- 后续演进与观察项：[TODO.md](TODO.md)

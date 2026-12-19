# 排障与防坑手册

本文档记录在 macOS 上通过 WebCodex Desktop 对接 Google Gemini Custom MCP 过程中已验证的 8 类核心根因与标准解法。

---

## 1. Gemini 授权报错 `Account linking is required` / 权限不足（只有 6 项）

### 根因
1. **DCR 硬上限**：WebCodex 动态客户端注册（DCR）在源码中硬限制为 6 项基础 `LOCAL_USER` 权限，无法授予 `coding_agent:run`、`browser:*`、`computer:*`、`mcp:local`、`ssh:local`。
2. **权限取交集**：WebCodex 实际颁发的权限遵循 `grant_scopes ⊆ client.allowed_scopes ∩ login_PAT.scopes`。默认的 `~/.config/webcodex/environment/webcodex-user-token` 只有 8 项权限，用它登录授权页会触发 `invalid_scope`，导致 Gemini 前端显示 `Account linking is required`。
3. **旧源 Cookie 缓存**：同一域名下浏览器可能缓存 10 分钟的 `webcodex_authorize_session` Cookie，导致换 PAT 重登时仍沿用旧低权限会话。

### 解法
- 使用 `webcodex environment cloudflare-oauth gemini-named` 创建 19 权限手动 OAuth 客户端（凭据已持久化于 `~/.config/webcodex/environment/gemini-named-oauth-client.json`）。
- 授权页登录时**必须使用 19 权限专用 PAT**（`~/.config/webcodex/environment/gemini-full-scopes-pat.json`），不要用默认 `webcodex-user-token`。
- 若曾在同域名用错 PAT，先清除该域名的站点 Cookie 或使用无痕窗口重新授权。

---

## 2. 多 Gemini 账号接入踩坑（千万不要重跑 `--replace`）

### 根因
- WebCodex 对 Cloudflare 公网入口（`webcodex.omji.top`）做了 `oauth_public_ingress_clients` 隔离。用 `webcodex oauth create` 单独新建的客户端走公网入口会报 `invalid_client`。
- 重跑 `webcodex environment cloudflare-oauth gemini-named --replace` 会替换客户端并**吊销所有已接入账号的现有授权**。

### 解法
- 所有 Gemini 账号**共享同一个 `gemini-named` 手动客户端**（`client_id` / `client_secret` 见 `gemini-named-oauth-client.json`）。
- 新账号在 Gemini Connectors 弹窗中展开 `Additional settings` 复制其专属 `Redirect URI`，然后执行 `oauth add-redirect-uri` 追加回调地址（追加回调不会吊销已有 token）：

```bash
WEBCODEX_TOKEN="$(grep '^WEBCODEX_TOKEN=' ~/.config/webcodex/environment/server/webcodex.env | cut -d= -f2- | tr -d '\"'\''')" \
"/Applications/WebCodex Desktop.app/Contents/Resources/webcodex-runtime/webcodex" oauth add-redirect-uri \
  --server-url http://127.0.0.1:56913 \
  --client-id "$(python3 -c 'import json,os; print(json.load(open(os.path.expanduser("~/.config/webcodex/environment/gemini-named-oauth-client.json")))["client_id"])')" \
  --redirect-uri "<新账号的_REDIRECT_URI>"
```

- 注意：`webcodex oauth` 管理命令需要 `account:manage` 权限，必须使用 `server/webcodex.env` 里的 `WEBCODEX_TOKEN`，不能用 `webcodex-user-token`。

---

## 3. Cloudflare 固定域名隧道连不通或一直“启动中”

### 根因
1. **缺少远端 Ingress 规则**：Named Tunnel（`webcodex-desktop` / `0ad02442-fbc5-4648-91da-5cdaa68bf3aa`）仅配了 DNS CNAME，若远端未配置 `webcodex.omji.top → http://127.0.0.1:55740`，请求会落入默认 503/404。
2. **代理软件干扰 `cloudflared`**：Heysocks 全局/智能模式劫持 `cloudflared` 出站流量会导致隧道握手失败或频繁断连。
3. **Named Tunnel 默认走 QUIC + IPv6 且页面频繁跳“重连中 / `network_disconnected`”**：
   - WebCodex 仅对 Quick Tunnel 强制 `--protocol http2`，对 Named Tunnel 保留了 `cloudflared` 默认 `auto`（即 QUIC/UDP 7844 + IPv4/IPv6 混用），国内网络叠加代理 TUN 下极易大量丢弃 QUIC Initial 包并断连。
   - 同时 `webcodex-server` 定时用 `reqwest` 向 `https://webcodex.omji.top` 发自检探针（硬编码 **3 秒超时、0 次重试**，单次超时即刻置 `network_ready = false` 触发页面重连）；若 `server/webcodex.env` 未配代理，直连 CF Anycast（含 IPv6）超时率可达 ~40%。

### 解法
- 确认 Cloudflare Tunnel 远端 Ingress 包含：`webcodex.omji.top → http://127.0.0.1:55740` + 兜底 `http_status:404`。
- Heysocks 自定义规则中保持 `cloudflared` 与 Cloudflare Tunnel 网段直连（见 `templates/heysocks-rules.txt`）。
- 部署 `~/.local/state/webcodex/cloudflared-http2-wrapper`（`0700`，模板见 `templates/cloudflared-http2-wrapper`），在 `~/.config/webcodex/environment/server/webcodex.env` 中追加（**注意 `webcodex.env` 仅允许全大写变量名，切勿写小写 `no_proxy`**）：
  ```env
  WEBCODEX_CLOUDFLARED_BIN=/Users/Zhuanz/.local/state/webcodex/cloudflared-http2-wrapper
  HTTPS_PROXY=http://127.0.0.1:27890
  HTTP_PROXY=http://127.0.0.1:27890
  NO_PROXY=127.0.0.1,localhost,::1
  ```
  （`cloudflared` 启动前会被 `env_clear()` 清空环境，因此不受 `HTTPS_PROXY` 影响、继续直连 IPv4 TCP 7844；而 `webcodex-server` 的 3 秒探针会走 Heysocks，稳定在 0.6s 内返回。）
- 用官方命令重启 Server 生效：`webcodex environment restart server --environment-dir ~/.config/webcodex/environment --json`。
- 自检公网入口：`curl -s -o /dev/null -w "%{http_code}\n" https://webcodex.omji.top/.well-known/oauth-protected-resource` 应返回 `200`。

---

## 4. macOS TCC 权限主体分裂（辅助功能 vs 完全磁盘访问权限）

### 根因
`webcodex-runner` 位于 `/Applications/WebCodex Desktop.app/Contents/Resources/webcodex-runtime/webcodex-runner` 包内部，但 macOS TCC 对两类权限归属的主体不同：
- **辅助功能（Accessibility）**：由 LaunchAgent 直接拉起的二进制校验，主体为 **`webcodex-runner`**（`dev.webcodex.runner`）。
- **完全磁盘访问权限（Full Disk Access）**：读取 Chrome `DevToolsActivePort` 时，系统 `tccd` 日志显示 `subject=dev.webcodex.desktop`，归属主体为外层 **`WebCodex Desktop.app`**。只给 `webcodex-runner` 开完全磁盘访问权限仍然会报 `[Errno 1] Operation not permitted`。

### 解法
- **辅助功能** + **屏幕录制**：确保 `webcodex-runner`（以及外层 App）已勾选。
- **完全磁盘访问权限**：必须把 **`/Applications/WebCodex Desktop.app`** 加入列表并开启。
- 修改 TCC 权限后，用官方命令重启 Runner 使新权限生效：
  `"/Applications/WebCodex Desktop.app/Contents/Resources/webcodex-runtime/webcodex" environment restart runner --environment-dir ~/.config/webcodex/environment --json`

---

## 5. `run_shell` 找不到 Homebrew / `~/.local/bin` 命令，切勿手改 LaunchAgent plist

### 根因
- LaunchAgent 启动的 `webcodex-runner` 默认只有极简 `PATH=/usr/bin:/bin:/usr/sbin:/sbin`。
- 直接编辑 `~/Library/LaunchAgents/org.webcodex.webcodex-runner-502.plist` 会导致 WebCodex 将服务判定为 `ownership: "Foreign"`，破坏桌面端托管与升级。

### 解法
- 保持 LaunchAgent plist 原生不动（确保 `ownership: "Owned"`）。
- 在 `~/.config/webcodex/environment/runner.toml` 中使用原生 `[shell.env]` 配置段注入完整 `PATH`（见 `templates/runner.toml.example`）。

---

## 6. `browser-harness` 报 `python-socks is required to use a SOCKS proxy`

### 根因
- 开启 Heysocks 系统代理（`127.0.0.1:27890`）后，`browser-harness` 内部 `websockets` 连接本地 `ws://127.0.0.1:9222` 时命中系统代理配置，尝试走 `socks5h://127.0.0.1:27890` 导致握手失败。

### 解法
- 在 `runner.toml` 的 `[shell.env]` 中同时配置：
  ```toml
  NO_PROXY = "127.0.0.1,localhost,::1"
  no_proxy = "127.0.0.1,localhost,::1"
  ```
- 重启 Runner 后生效。

---

## 7. ACP 代理（Codex / Claude Code）握手失败、无法并行或报 403 模型未勾选

### 根因
1. **初始化退出（`coding_agent_initialize_failed`）**：`/opt/homebrew/bin/codex-acp` 和 `/opt/homebrew/bin/claude-agent-acp` 都是 `#!/usr/bin/env node` 脚本；`[shell.env]` 不作用于 ACP 子进程，Runner 进程自身最小 `PATH` 下找不到 `node`，直接以退出码 127 退出。
2. **并行报 `coding_agent_capacity_full`**：ACP 默认 `max_concurrent_runs` 为 `1`。
3. **Claude Code 报 `prompt_error` / 403**：`~/.claude/settings.json` 中的默认 `model` 在 Qoder 侧未勾选启用时，上游网关返回 `403`。

### 解法
- 使用 `~/.local/state/webcodex/acp-wrappers/{codex-acp,claude-agent-acp}` 包装脚本注入完整 `PATH` 与 `NO_PROXY`，并直接 `exec /opt/homebrew/bin/node ...`（模板见 `templates/acp-wrappers/`）。
- 同步更新 `runner.toml` 和 `~/Library/Application Support/dev.webcodex.desktop/coding-agents.json` 中的 `executable`（防止桌面端同步回滚），并在 `runner.toml` 配置：
  ```toml
  [acp]
  max_concurrent_runs = 4
  ```
  同时为两个代理开放 `allowed_config_options = ["model", "mode"]`。
- 若 Claude Code 报模型 403，可在调用 `start_coding_agent` 时显式传 `config.model`（如 `qoder/mmodel_latest`），或修改 `~/.claude/settings.json` 的默认模型 / 在 Qoder 勾选对应模型。

---

## 8. 能力边界：`codex-cu` 浏览器锁与 Gemini 平台域名拦截

### `codex-cu` 仅用于桌面原生 App
- 本机 Codex 插件 `26.1212.41730` 对 `node_repl` 加入了 `--require-browser-access` 宿主管道鉴权（需 `BROWSER_USE_ACCESS_*` 环境变量），外部代理无法连入 Codex 原始 Chrome 插件。
- **分工**：桌面 App 用 `codex-cu`（支持后台操控与截图透传）；Chrome 网页控制走 `browser-harness`（CDP）或 WebCodex 自带 `browser:*` + `WebCodex Browser Bridge`。

### `This website is inaccessible: <domain>` 属于 Gemini 平台拦截
- 该文案不在 WebCodex 任何二进制中，是 Google Gemini 服务端在工具调用参数审查阶段的平台安全策略拦截，本机与 WebCodex 侧无法解除。排查时不要误判为 WebCodex 故障。

# Gemini ↔ Mac MCP 工作台

本目录管理两套可并行的本机 MCP 服务，供 **Google Gemini（网页 / Mac App / 手机 App）** 连接用户的本机 macOS：

- **AgentMesh（主用）**：`https://agent.omji.top/mcp`，本机 `127.0.0.1:57100`。Go 单二进制、9 个紧凑工具、共享手动 OAuth 客户端、两账号完整授权。
- **WebCodex Desktop（保留退路 / A/B 基线）**：`https://webcodex.omji.top/mcp`，保留原有 19 项权限、项目、Skills、浏览器扩展与其他工具，不随 AgentMesh 改造而删除。
- **AgentMesh macOS App（本机控制台 v3）**：`macapp/AgentMesh.app`，连接本机 `127.0.0.1:57100`，提供状态总览、任务派发、运行队列、项目与诊断、菜单栏常驻、Keychain 口令持久化、系统通知、实时权限审批横幅与 Worktree 一键预检/合并/清理；正式图标由 `macapp/make-app-icon.swift` 生成（节点网格「A」形）。

> **安全原则**：仅在本仓库保存脱敏模板、路径索引与体检脚本。PAT、OAuth Client Secret、Cloudflare Token、SSH 私钥与运行令牌都保存在本机 `0600` 文件中，禁止写入仓库或输出到终端。

## 当前链路

```text
Gemini Web / Mac App / Mobile App（两个 Google 账号）
        │ HTTPS + OAuth 2.0（共享手动客户端，精确 Google 回调）
        ▼
Cloudflare Named Tunnel agentmesh-mac（agent.omji.top）
        │ cloudflared HTTP/2 + IPv4，本机代理规则直连
        ▼
AgentMesh Server 127.0.0.1:57100（LaunchAgent 常驻）
  ├── Warm ACP Pool → codex-acp / claude-agent-acp
  ├── workspace_read / workspace_edit（项目白名单）
  ├── shell_exec（本地 + 6 台 SSH 别名）
  ├── browser_verify（browser-harness / Chrome CDP）
  ├── desktop_control（codex-cu / macOS 辅助功能）
  └── skills_use（~/.skillshub）
```

## 快速体检

构建并启动原生 macOS App：

```bash
./macapp/build-macos-app.sh
```

首次打开 App 时，在安全输入框填写本机授权口令。App 只把口令发送到本机 AgentMesh，不在 App 数据目录保存。

```bash
python3 scripts/agentmesh-doctor.py --agents
python3 scripts/doctor.py
```

- `agentmesh-doctor.py` 只访问 `127.0.0.1:57100`，默认检查协议、工具列表与 `shell_exec`；加 `--agents` 会实跑 Codex + Claude Code 并行及 Codex 同会话续接。
- `doctor.py` 检查旧 WebCodex 链路，保留作退路。
- 本地凭据位于 `~/.local/state/agentmesh/auth-secret.json`（`0600`）；不要打印、提交或发送给他人。

## 当前能力与边界

| 能力 | 入口 | 验证状态 |
|---|---|---|
| 本地/SSH 命令与安全护栏 | `shell_exec` | 本地 echo 中位约 12 ms；`pub-118` 只读返回 `ssh_ok`；v3 代码层安全护栏（阻断毁灭性删除、清盘、敏感凭据访问、强推受保护分支）单测通过 |
| 工作区批量读/编辑/结构索引 | `workspace_read` / `workspace_edit` | 批量读、临时文件写读删通过；路径白名单、符号链接反例与 v3 `repo_map` / doublestar glob 有单测 |
| Codex + Claude 子代理编排 | `agent_run` / `agent_manage` | 实机并行返回预期标记；Codex 热续接通过；v3 新增 ACP 预热/stderr 诊断、DAG + verify 自动验收自愈、Worktree 预检/合并/清理及双向人工审批中心（默认 fail-closed），单测全绿 |
| Chrome 页面验收 | `browser_verify` | `tabs` / `eval` / `console` / `screenshot` 通过；依赖 browser-harness 守护进程与本机 TCC 权限 |
| macOS 桌面验收 | `desktop_control` | Finder 截图压缩通过；依赖 codex-cu 与辅助功能；已补桥接层单测 |
| SkillHub | `skills_use` | `browser-harness` 索引命中；按节读取与路径安全边界已补单测 |
| 多账号 OAuth | `agentmesh oauth stats` | 当前 1 个客户端、2 个已登记 Google 回调、2 个有效刷新令牌 |

**重要限制**

- AgentMesh 主二进制需在 macOS「隐私与安全性」中获得 **完全磁盘访问权限**（或至少允许访问“文稿”文件夹）。二进制已用固定 Apple Development 身份签名，后续重建应使用 `scripts/build-agentmesh.sh`，授权可跨重建保留。
- `browser-harness` 需要本机 Chrome 的远程调试已开启并保持守护进程运行；首次配置或重启后可用 `browser-harness doctor --json` 检查。
- `shell_exec` 是用户权限的 Shell，不是隔离沙箱；写操作、删除、重启服务前必须确认。
- `workspace_read` / `workspace_edit` 有项目根目录白名单；批量编辑逐文件原子写，不保证跨文件事务。
- 当前只启用 `codex-cu` 作为桌面桥，其他可选 MCP 桥默认不加载。

## 关键路径

| 组件 | 路径 |
|---|---|
| AgentMesh 二进制 | `~/.local/state/agentmesh/bin/agentmesh` |
| AgentMesh 配置 | `~/.config/agentmesh/config.json` |
| AgentMesh 运行状态 | `~/.local/state/agentmesh/`（`0600`，含 OAuth 状态与运行轨迹） |
| AgentMesh LaunchAgent | `~/Library/LaunchAgents/local.zhuanz.agentmesh.plist` |
| Tunnel LaunchAgent | `~/Library/LaunchAgents/local.zhuanz.agentmesh-tunnel.plist` |
| Tunnel 配置 | `~/.config/agentmesh/cloudflared.yml` |
| 重建脚本 | `scripts/build-agentmesh.sh` |
| WebCodex 旧链路 | `/Applications/WebCodex Desktop.app/Contents/Resources/webcodex-runtime/webcodex` |
| 插电防休眠 | `~/Library/LaunchAgents/local.zhuanz.webcodex-ac-keepawake.plist` |
| macOS App 源码 | `macapp/AgentMeshApp/Sources/AgentMeshApp/AgentMeshApp.swift` |
| macOS App 构建脚本 | `macapp/build-macos-app.sh` |

## 账号与运维

- 重建部署：运行 `scripts/build-agentmesh.sh`（会依次执行 race 测试、vet、构建和固定证书签名），然后把 `~/.local/state/agentmesh/bin/agentmesh.next` 替换为 `agentmesh` 并执行 `launchctl kickstart -k gui/$(id -u)/local.zhuanz.agentmesh`。固定签名可保留已有 TCC 授权。
- 增加第 3 个 Gemini 账号：先在 Gemini 连接器页面复制该账号的 `https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-...` 回调；停止 AgentMesh 服务后用 `agentmesh oauth add-redirect-uri --uri <URI>` 追加，再启动服务；用同一手动客户端登录授权。**不要重建或替换共享客户端**，否则旧令牌会被吊销。
- OAuth 动态注册默认关闭；公共入口只接受 `agent.omji.top` 对应资源和已登记回调。
- 修改配置 / 重新部署后检查 `curl -fsS http://127.0.0.1:57100/healthz` 与公网 `.well-known/*`、`/mcp` 未授权 401。

## 文档

- [Gemini 指令模板](docs/gemini-instructions.md)
- [AgentMesh v1 技术设计](docs/specs/agentmesh-v1-design.md)
- [验收记录与实测数据](docs/changelog.md)
- [双系统 A/B 基准报告](docs/benchmarks/agentmesh-ab-20261217.json)
- [旧 WebCodex 排障手册](docs/troubleshooting.md)
- [任务跟踪](TODO.md)

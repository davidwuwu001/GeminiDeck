# GeminiDeck

**Local & Cloud Multi-Agent Control Plane for Google Gemini on macOS.**

GeminiDeck（底层引擎 `agentmesh`）把 **Google Gemini（Mac App / 网页版 / 手机 App）** 变成真正能驾驭本机 Mac 的多代理编程工作台：一边通过 **本地 MCP（`stdio`）** 零隧道、零 OAuth、毫秒级直连本机，一边通过 **Cloud MCP（Streamable HTTP + OAuth 2.0）** 随时在网页和手机上远程调度——两条通路共享同一个守护进程、热代理池、运行队列 HUD 与 3 级命令权限中心。

## 核心能力

- **双通道统一架构（Local MCP + Cloud MCP）**
  - **Gemini Mac App「本地 MCP」**：薄 `stdio` 桥接器（`agentmesh stdio`）直连本机共享守护进程，实时透传 SSE `notifications/progress`，零 Tunnel、零 OAuth、10ms 级响应。
  - **跨端「Cloud MCP」**：支持 Streamable HTTP + PKCE OAuth 2.0，配合 Quick Tunnel 或固定 Cloudflare Named Tunnel，可在浏览器和手机 Gemini App 上无缝续接同一批任务。
- **Codex + Claude Code 多代理并发编排**
  - 常驻 ACP 热进程池免冷启动，支持多任务并行、DAG `depends_on` 依赖编排、`git worktree` 并发隔离、合并前冲突预检、改动后 `verify_cmd` 自动验收自愈、以及 403/429 模型自动兜底切换。
- **原生 SwiftUI macOS 控制台（`GeminiDeck`）**
  - 实时 SSE 运行队列、日志与 Diff 追踪、一键可视化项目管理（支持原生访达新建文件夹）、代理与模型配置中心、连接与配对向导、以及菜单栏常驻提醒。
- **3 级宿主命令权限中心与安全护栏**
  - **底层 5 条硬红线**（毁灭性删根/家目录、磁盘擦写、Fork 炸弹、敏感凭据读取、强推 `main`/`master`）代码层永久拦截，不可覆盖。
  - **宽松 / 标准 / 严格** 三档策略联动 11 组常用开发白名单预设（Shell 只读、Git、Make/Go、Swift、Node、Docker、Homebrew、Curl、Python/Shell 脚本等），未命中项支持实时桌面弹窗人工审批与执行审计。

## 架构概览

```text
Gemini Mac App (本地 MCP / stdio) ──► agentmesh stdio (薄桥接) ──┐
                                                                 ▼
Gemini Web / Mobile (Cloud MCP)   ──► HTTPS + OAuth 2.0 ──► agentmesh serve (127.0.0.1:57100)
                                                              ├── Warm ACP Pool (Codex / Claude Code)
                                                              ├── workspace_read / workspace_edit
                                                              ├── shell_exec (3 级权限中心 + 5 条硬红线)
                                                              ├── browser_verify / desktop_control / skills_use
                                                              └── GeminiDeck macOS App (SSE 实时 HUD + 弹窗审批)
```

## 快速开始

### 1. 构建与启动

需要 macOS（Apple Silicon 推荐）、Go 1.23+、Swift 5.9+，以及本机已登录的 `codex` / `claude` CLI。

```bash
# 初始化默认配置（生成 ~/.config/agentmesh/config.json 与 0600 本地凭据）
go run ./cmd/agentmesh init

# 测试、构建并部署本机守护进程 + 原生 macOS 控制台
make all
```

也可以直接双击打开编译生成的 `macapp/AgentMesh.app`（显示名称 **GeminiDeck**），它已内嵌后端二进制并支持在界面内完成向导配对。

### 2. 接入 Gemini Mac App「本地 MCP」（推荐）

打开 **Gemini Mac App → 自定义 → 关联应用 →「+ 自定义」→「本地 MCP」**：

1. **名称**：`GeminiDeck`（或 `AgentMesh`）
2. **命令**：`<你的二进制路径>/agentmesh stdio`（默认 `~/.local/state/agentmesh/bin/agentmesh stdio`，可在 App「连接与 MCP」一键复制）
3. **权限**：勾选「授予完整文件访问权限」，使桥接器能够读取本机 `0600` 凭据并访问关联项目；所有实际终端命令仍受 GeminiDeck 权限中心管控。

### 3. 接入跨端「Cloud MCP」（网页 / 手机）

在 **GeminiDeck → 连接与 MCP** 中选择「零域名 Quick Tunnel」或「自有域名 / Cloudflare Tunnel」，然后按页面提示复制 MCP URL、Client ID/Secret 并回填 Google OAuth Redirect URI 即可热生效。

## 常用命令（`Makefile`）

```bash
make test     # 运行全部 Go 单元测试（-race）
make deploy   # 跑测试、签名构建并重启本机守护进程
make app      # 构建并启动原生 macOS 控制台
make dmg      # 打包发布用 DMG 安装镜像
make doctor   # 端到端体检（HTTP + stdio 桥接 + Codex/Claude 并发与热续接）
make all      # deploy + app + doctor 一条龙
```

## 安全说明

- 所有本机凭据（`auth-secret.json`、`oauth-state.json`）均保存在 `~/.local/state/agentmesh/`（`0600` 权限），**严禁提交到任何仓库**。
- `agentmesh` 底层路径与配置目录（`~/.config/agentmesh`、`~/.local/state/agentmesh`）保持向后兼容，升级到 GeminiDeck 无需重新授权或迁移配置。

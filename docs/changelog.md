# 变更与验收记录

## 2026-12-17 — AgentMesh V3 能力升级与单测补强（`870bed1` 起）

工作区：本地 `main`，在 V2 基线（`64b1eed`）上合入 V3 能力升级并补齐核心薄弱模块单测。

### 完成内容

- **Workspace 结构化检索**（`internal/workspace/workspace.go`）：新增 `repo_map` 仓库结构映射与 doublestar (`**`) glob 匹配。
- **ACP 预热与诊断**（`internal/agent/acp_pool.go`）：补充热池预热流程与子进程 stderr 诊断采集。
- **DAG + Verify 自愈流水线**（`internal/agent/pipeline.go`）：支持同批次任务 `id`/`depends_on` 依赖校验与无环检测、任务完成后自动执行验证命令、失败后构造重试修复提示，以及分阶段耗时统计（`RunTimings`）。
- **Worktree 完整生命周期**（`internal/agent/worktree.go`）：新增 `mergeWorktree`（支持 `dry_run` 冲突预检、`squash` 合入、冲突自动 `merge --abort`）与 `cleanupWorktree`。
- **双向人工审批中心**（`internal/agent/approval.go`、`internal/hud/hud.go`）：将 ACP `session/request_permission` 接入本机 HUD/App 实时审批，默认 fail-closed（无本机订阅或 30 秒超时自动拒绝）。
- **Shell 安全护栏**（`internal/shell/guard.go`）：在执行前拦截根/主目录毁灭性删除、磁盘擦除、Fork 炸弹、敏感凭据文件读取及受保护分支强推。
- **macOS 控制面 v3**（`macapp/AgentMeshApp/Sources/AgentMeshApp/ControlPlaneV3.swift`、`AgentMeshApp.swift`）：新增菜单栏常驻（`MenuBarExtra`）、Keychain 口令持久化/清除、原生系统通知、实时权限审批横幅、自动验收/阶段耗时展示及 Worktree 一键预检/合并/清理操作条。
- **单元测试补强**：新增 `internal/mcp/progress_test.go`、`internal/verify/skills_test.go`、`internal/verify/desktop_test.go`、`internal/agent/cli_fallback_test.go`。

### 验证状态

- `go test -race ./...` 全 8 个 `internal/*` 包全绿，`go vet ./...` 零告警；`scripts/build-agentmesh.sh` 固定签名（`com.zhuanz.agentmesh`）通过并部署，`launchctl kickstart` 后 `/healthz` 返回 `ok: true`。
- `python3 scripts/agentmesh-doctor.py --agents` 实机全过：`initialize` 3.3 ms、`tools/list` 1.5 ms（4,792 B，9 工具）、`shell_exec` 53.9 ms；Codex + Claude 并行（12,938 ms / 5,779 ms）与 Codex 同会话热续接（6,149 ms）均返回预期标记。
- 待补专项实机闭环：Worktree 并发合并/清理、DAG+verify 自愈流水线及 macOS App 实时审批界面验收。

## 2026-12-17 — AgentMesh V2 并行加固与实测（AM-011 至 AM-017）

工作区：本地 `main`，基于 `ce8f96c`，六个子代理并行实现后由主线程集成。旧 WebCodex 未改动。

### 完成内容

- AM-011 HUD/来源边界：`oauth.DirectLocal` 校验回环地址、Host、Origin 与代理头；本机 App 与公网 HUD 会话 Cookie 分离（`hud-desktop` / `hud-session`），公网强制 Secure。
- AM-012 调度：`request_id` 幂等（同 ID 同载荷复用、冲突拒绝）、整批预校验后启动、`async` 立即返回、任务摘要与请求映射 0600 持久化、重启标记 interrupted 不重放。主线程修复失败任务 `finished_at` 未落盘（persist 移入 defer）。
- AM-013 Git 基线：任务前捕获脏文件基线，完成态比较含新增/删除/还原/同尺寸大文件；敏感路径不保留副本不输出内容；差异限幅并明确 uncertain。
- AM-014 ACP 热池：`Acquire/release` 引用计数，空闲回收、活跃保护，provider 独立启动锁。
- AM-016 浏览器 console 改真实 CDP 事件（`Runtime.consoleAPICalled` / `exceptionThrown` / `Log.entryAdded`），截图失败明确报错；Shell 超时杀进程组、运行作业上限 16、存量 64、输出首尾限幅且 UTF-8 安全。
- AM-017 新增 `scripts/agentmesh-benchmark.py`：本机回环、交替顺序、脱敏结构化报告。
- MCP SSE progress（`internal/mcp/progress.go`）：`_meta.progressToken` + `Accept: text/event-stream` 时首包立即、每 5 秒推进度。
- AM-015 SwiftUI App 重写（子代理完成，待最终打包验收）：request_id + async 派发、防重复提交、取消验回执、SSE 实时刷新 + 断线退避、任务详情与变更告警、Cookie 仅存内存且禁用系统代理。
- AM-019 App 图标（进行中）：`macapp/make-app-icon.swift` 程序化绘制节点网格「A」形图标，已产出 `AppIcon.icns` 与 1024 PNG，主线程目检 1024/128px 通过。

### 已验证证据（最终集成二进制，固定签名 com.zhuanz.agentmesh）

1. `go test -race ./...`、`go vet ./...` 全绿；`scripts/build-agentmesh.sh` 构建签名通过并部署，`launchctl kickstart` 后 `/healthz` 正常。
2. `doctor --agents`：codex 并行 4619 ms、claude 3354 ms、Codex 同会话续接 3120 ms，均返回预期标记；`shell_exec` 18.9 ms。
3. 15 轮交替 A/B 基准（`docs/benchmarks/agentmesh-ab-20261217.json`，120 请求全部成功）：
   - `tools/list`：AgentMesh p50 1.03 ms / 4565 B，WebCodex p50 10.38 ms / 62888 B（延迟约 10.1×，体积约 13.8×）。
   - `echo`：6.2 ms vs 115.33 ms（约 18.6×）。
   - `git rev-parse`：15.56 ms vs 113.74 ms（约 7.3×）。
   - `wc`：7.82 ms vs 115.65 ms（约 14.8×）。
4. 工具原语复验：SSH `pub-118` 返回 `ssh_ok`；`skills_use` 命中 browser-harness；`browser_verify` tabs 返回真实标签、console 返回 `source: cdp`、screenshot 39,586 B 图像块；`desktop_control` Finder 截图 52,476 B 图像块。
5. 公网 `/mcp` 未授权 401；`finished_at` 持久化实测非零。
6. AM-015 App 界面闭环（Release 包，固定签名）：本机直连免口令登录；派发表单填任务→异步提交→自动跳运行队列→SSE「实时推送中」；只读任务返回 `UI_V2_OK`（3.8s）；较长任务执行中点「中断」→状态「已中断 1.7s」，取消回执生效。
7. AM-019 图标：`swift macapp/make-app-icon.swift` 0.9s 产出 `AppIcon.icns`（16–1024 全套含 @2x）与 1024 PNG；`build-macos-app.sh` 写入 `CFBundleIconFile`；Finder 列表与 App 侧栏 BrandMark 实测渲染深蓝节点网格「A」图标，128px 缩放结构清晰。

### 结论与限制

- 本机工具链路相对 WebCodex 约 7–19×（中位），工具描述体积约 14×；**未达成 100× 综合目标**。Gemini 网页端到端历史单次样本约 1.46×，含推理与审批，不作稳定承诺。
- 验证期间 magpie 的 Codex 账号窗口上限曾临时 98→100（仅用窗口内额度，不花 credits），验证后已恢复 98。窗口接近用尽时 Codex 子代理仍会被 magpie 拒绝，属外部配额而非代码缺陷。
- 待补：Gemini 网页 V2 端到端复测（OAuth 未变、工具层向后兼容，列入观察项）、Worktree 并发写入实机验收、多账号账号级隔离。
- 已知小项：agentmesh 主二进制有完全磁盘访问但无「屏幕录制」权限，`shell_exec screencapture` 报 could not create image from display；桌面截图走 codex-cu（已有屏幕录制）正常。如需本机直接截屏，可在隐私设置补授屏幕录制。

## 2026-12-17 — AgentMesh v1 收尾

工作区：`/Users/Zhuanz/Documents/project/gemini-mcp`（本地 `main`，本轮未提交）。

### 完成内容

- 新建纯 Go 标准库服务 AgentMesh；独立域名 `agent.omji.top`、`agentmesh-mac` Tunnel、`127.0.0.1:57100`，旧 WebCodex 保持不动。
- 共享手动 OAuth 客户端，关闭动态注册；严格校验 PKCE S256、客户端密钥、精确回调和资源；HUD 会话与本机诊断 Bearer 隔离。
- 两个 Gemini 账号（Ultra `elroicaty544@gmail.com` 与 Pro `gg18240413895@gmail.com`）各登记精确回调并完成 `agentmesh:full` 授权；`oauth stats` 显示 1 个客户端、2 个回调、2 个有效刷新令牌。
- 加固 ACP：固定模型/受限 mode、拒绝自动审批、配置失败即停、会话单次续接、取消不重放、隐藏内部思考、90 秒首包超时。
- 修复 `formatToolResult` 对有类型空 map 的错误写入崩溃，并加入回归测试（`TestToolErrorWithTypedNilMapDoesNotPanic`）。
- 修复 browser-harness 标签字段（`targetId`）、截图 helper（`capture_screenshot`）、代理环境清理；补 `internal/verify/browser_test.go`。
- 固定 AgentMesh 签名身份为 `com.zhuanz.agentmesh`（Apple Development: Shijian Wu），新增 `scripts/build-agentmesh.sh`，避免重建后 TCC 身份变化反复询问。

### 已验证证据

1. **测试与构建**
   - `go test -race ./...`：全部通过（`internal/agent`、`config`、`hud`、`mcp`、`oauth`、`shell`、`verify`、`workspace`）。
   - `go vet ./...`：通过。
   - `codesign --verify --verbose=2` 与指定要求：通过；Identifier `com.zhuanz.agentmesh`。
2. **公网与服务**
   - `https://agent.omji.top/.well-known/oauth-authorization-server` → 200。
   - `https://agent.omji.top/.well-known/oauth-protected-resource` → 200。
   - `https://agent.omji.top/mcp` 未认证 → 401；`/hud/api/runs` 未认证 → 401；`/oauth/register` → 403；伪造 `Origin` → 403。
   - 本机 `tools/list` 实测 4,360 B、9 个工具（旧 WebCodex 本地 `tools/list` 为 62,887 B、31 工具，约缩小 14.4 倍）。
3. **本机性能（7 次重复，同一 `echo AM_OK`）**
   - WebCodex 本机 `run_shell` 中位 142.3 ms（范围 74.8–165.7 ms）。
   - AgentMesh `shell_exec` 中位 12.3 ms（范围 7.8–15.1 ms），约 11.6 倍。
4. **子代理（本机 MCP，实机 ACP）**
   - 并行：Codex 冷启动约 15.5 s 返回 `AM_CODEX_OK`；Claude 约 3.9 s 返回 `AM_CLAUDE_OK`。
   - Codex 同会话续接：约 7.1 s 返回 `AM_WARM_OK`。
   - 早前实测亦通过；一次冷启动 17.9 s / 续接 3.7 s、另一次 15.5 s / 7.1 s，存在正常模型波动。
5. **工具原语**
   - `workspace_read`/`workspace_edit`：临时文件 `write` → `read` → `delete` 成功，已清理。
   - `shell_exec` SSH `pub-118`：`echo ssh_ok` 返回 `status=completed`。
   - `skills_use`：`browser-harness` 索引命中。
   - `browser_verify`：`tabs` 返回真实标签 ID、`eval` 返回当前标题、`console` 返回 page_info、`screenshot` 返回 18,564 B 压缩图。
   - `desktop_control`： Finder 截图返回 25,662 B 压缩图。
6. **Gemini 网页端实测（Pro 账号，Hydrogen 模型，同一个只读 `uname -sm` 请求）**
   - 旧 WebCodex：发送到最终 `Darwin arm64` 约 69.7 s；约 50 s 出现工具审批，随后返回结果。
   - AgentMesh：发送到最终 `Darwin arm64` 约 47.6 s；约 25.8 s 出现单次审批，随后返回结果。
   - Ultra 账号通过 Agentmesh 的真实 `shell_exec` 审批后也返回 `Darwin arm64`（成功）。
   - 说明：这是单次配对观测，包含 Gemini 模型推理、人工审批和网络抖动，不是稳定性能承诺；工具侧延迟以本地重复基准为准。
7. **资源快照**
   - AgentMesh core RSS 约 17.3 MB；`cloudflared` 约 28.5 MB；Codex/Claude ACP 在热池中约 409 MB / 285 MB（按需子进程）。

### 当前待人工确认项

- macOS TCC 弹框：“agentmesh 想访问文稿文件夹中的文件”。需要用户在弹框点「允许」，并在「系统设置 → 隐私与安全性 → 完全磁盘访问权限」加入 `/Users/Zhuanz/.local/state/agentmesh/bin/agentmesh`。完成后本地 `shell_exec` 才会脱离等待提示；当前二进制已经固定签名，后续重建不会失效。
- `browser-harness` 守护进程当前已运行并可用，但重启电脑后需由 AgentMesh 在拥有完全磁盘访问后自启，或手动启动一次 `browser-harness`。

## 2026-12-17 — AgentMesh macOS App v0.1

- 新增 SwiftUI 原生控制台 `macapp/AgentMesh.app`，包含总览、运行队列、项目、诊断和任务派发器。
- 新增 `POST /hud/api/run`，由 App 复用现有 HUD Cookie 会话派发 Codex/Claude 任务。
- 修复本机 HTTP HUD Cookie 的 Secure 属性判断，公网 HTTPS 继续使用 Secure，本机 App 可以通过 `127.0.0.1` 使用会话。
- 真实界面验收通过：App 完成登录，派发 `gemini-mcp` 项目的 Codex 只读任务，运行卡片显示 `completed` 与 `UI_SMOKE_OK`，Codex Warm ACP 显示在线。
- 构建验证通过：`swift build -c release --package-path macapp/AgentMeshApp --product AgentMeshApp`，App Bundle 签名校验通过。
- 当前决策：首版不把授权口令写入 Keychain，使用一次性安全输入框，后续再加入 Keychain 和菜单栏驻留。

### 已知边界

- MCP SSE progress 未实现；当前 `host_probe` 只做 marker/sleep。
- 多账号共享同一 Mac 操作权限；无账号级隔离。
- 本机 Shell 与桌面/浏览器是高权限操作，需依赖 Gemini 工具审批与用户确认。
- 原 WebCodex 历史服务仍运行；未改其配置、令牌或端口。

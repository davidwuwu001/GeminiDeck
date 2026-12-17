# TODO 与演进跟踪

## V2 本轮实施

- [x] AM-011 主线程 · HUD 和来源校验 · `TestDesktopAndTunnelBoundary`、`TestCredentialBoundaries` 通过；公网 `/mcp`、`/hud/api/runs` 未授权 401
- [x] AM-012 调度 · `dispatch_test.go` 5 用例（批量预校验、幂等冲突、并发同 ID、异步、重启不重放）通过；`finished_at` 落盘缺陷已修复并实测
- [x] AM-013 Git · `changes_test.go` 7 用例（新增/修改/删除、HEAD 移动、截断、并发隔离、敏感文件、还原脏文件、同尺寸大文件）通过
- [x] AM-014 ACP · `TestIdleLease` 通过；`Acquire/release` 已接入调度，实机并行与续接通过
- [x] AM-015 Mac · Release 构建签名通过；界面实测异步派发（UI_V2_OK）、SSE 实时推送、执行中「中断」回执（已中断 1.7s）
- [x] AM-016 浏览器及 Shell · console 实测返回真实 CDP 事件源；`TestTimeoutKillsProcessGroup`、输出限幅与 UTF-8 边界等 9 项 shell 测试通过
- [x] AM-017 基准 · 15 轮交替 A/B 全部成功，报告见 `docs/benchmarks/agentmesh-ab-20261217.json`
- [x] AM-018 集成 · race/vet/签名/部署/healthz/doctor --agents/15 轮基准/App 界面闭环均通过；发布记录见 changelog。Gemini 网页 V2 端到端复测列入观察项（OAuth 未变，工具层向后兼容）
- [x] AM-019 Mac App 图标 · `make-app-icon.swift` 生成全套 icns；Finder 与 App 内侧栏实测渲染深蓝节点网格图标，128px 结构清晰

已完成与验收数据见 [docs/changelog.md](docs/changelog.md)；当前技术设计见 [docs/specs/agentmesh-v1-design.md](docs/specs/agentmesh-v1-design.md)。

## 当前阻塞 / 待人工操作

- [x] **AgentMesh 的 macOS 隐私授权已完成**：`shell_exec` 与 `doctor --agents` 实测通过；二进制固定身份 `com.zhuanz.agentmesh`，重建走 `scripts/build-agentmesh.sh` 保留授权。

## AgentMesh macOS App

- [x] SwiftUI 控制台 v0.1 已构建并启动，覆盖总览、运行队列、项目、诊断、任务派发。
- [x] App 本机授权、`POST /hud/api/run`、Codex 只读任务和结果回传已通过真实界面验收。
- [ ] 菜单栏驻留、Keychain 授权保存、远程 AgentMesh 地址配置、系统通知。

## 观察项（1–2 周）

- [ ] **AgentMesh / WebCodex 双系统对比观察**：记录 Gemini Web / Mac App / 手机 App 的延迟、断线、OAuth Refresh 续期与审批体验；旧 `webcodex.omji.top` 继续保留作为退路。
- [ ] **Gemini 网页 V2 端到端复测**：在两个账号的 Gemini 网页里各跑一次 Agentmesh `shell_exec` 与 `agent_run`，确认 V2 工具 Schema（新增 request_id/async）与 SSE progress 在宿主侧表现；v1 已验证授权链路，本轮未重复网页计时。
- [ ] **确认 Claude Code 全局默认模型**：`~/.claude/settings.json` 当前默认 `qoder/gfmodel[1m]`，Qoder 侧未勾选时会 403；AgentMesh 已显式传 `qoder/mmodel_latest`，仍建议统一全局默认配置。
- [ ] **验证电脑重启后的自动恢复**：确认 AgentMesh LaunchAgent、Tunnel、插电防休眠和 browser-harness 守护进程可自动恢复；若 browser-harness 未自启，按 README 的完全磁盘访问要求处理。
- [ ] **magpie Codex 用量上限**：账号 `gg18240413895` 的 5 小时窗口上限 98%，窗口接近用尽时 Codex 子代理会被拒（12:51 恢复）。本轮验证曾临时调到 100 并已恢复 98；如需高峰期可用，考虑调整上限或增加账号。

## 已知边界 / 暂不做

- [ ] 多档宿主超时矩阵（MCP SSE progress 已实现：`_meta.progressToken` + `Accept: text/event-stream` 时每 5 秒推进度；宿主实际支持情况待测）。
- [ ] Worktree 并发写入的独立实机验收（实现已存在，未单独压测）。
- [ ] AgentMesh 多账号隔离（当前两个账号共享同一受信任 Mac 用户环境，依靠工具审批与提示词边界）。
- [ ] 第 3 个及以上 Gemini 账号接入：按 README「账号与运维」流程追加回调，勿重建共享客户端。

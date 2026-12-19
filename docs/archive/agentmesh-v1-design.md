# AgentMesh MCP v1 技术设计

## V2 增量设计 AM-011 至 AM-018

服务继续复用 Go 标准库与现有 MCP、HUD、SwiftUI 入口。主线程负责 HTTP 边界、共享接口、合并与验收。所有功能兼容已有客户端。以本机独立进程和明确登记的项目为边界。

- AM-011 公网 HUD 强制 Secure，直接回环请求单独判定。公网授权表单仍须匹配 Origin。新增派发仅供本机。HUD 登录、列表和 SSE 继续复用原会话。
- AM-012 统一调度入口 RunRequest 新增可选 request_id 与 async。相同 ID、同一请求返回已建任务，冲突拒绝。整批校验后启动。持久化任务摘要和请求映射，重启标记中断，避免重放。运行结果新增 change_scope 与 change_warning。主线程对接 MCP Schema。
- AM-013 工作区基线与完成态比较，包含新文件，差异限幅，状态不确定要明确。接口 captureBaseline(ctx context.Context,cfg *config.Config,dir string) (*Baseline,error) 以及 collectRunChanges(ctx context.Context,cfg *config.Config,dir string,base *Baseline) ([]FileStat,string,error)。显式 Worktree 隔离。
- AM-014 ACP 空闲释放、活跃保护。接口 pool.Acquire(provider config.AgentProvider) (*acpProcess,func(),error)，由调度入口 defer 释放引用。过期会话明确失效。
- AM-015 SwiftUI 使用 request_id 和 async=true，提交期间防重，取消验回执，HUD SSE 触发刷新，断线退避与状态提示，保留项目设置和实时任务浏览。
- AM-016 browser_verify.console 通过本机 harness 提供真实事件或明确失败，隔离标签选择，拒绝伪成功。Shell 超时清理子进程和输出限幅。
- AM-017 双服务 A/B 工具报告成功率、字节、延迟分布与环境，保留网页计时样本限制。AM-018 最终验收含 race、vet、签名、App 交互、服务健康和可回滚发布。多账号当前共享同一受信用户，独立凭据迁移及长期跨端压测另行跟踪。
- AM-019 App 图标：以可复跑的 Swift/CoreGraphics 脚本绘制 1024px 主图并生成全套 iconset，`iconutil` 产出 `AppIcon.icns`；构建脚本复制进 `Contents/Resources` 并在 Info.plist 写 `CFBundleIconFile`。视觉方向为深色渐变圆角方底上的发光节点网格（呼应本机代理编排），无文字，16px 下仍可辨识。验收看 Finder 与 Dock 实际渲染。

## 1. 目标与边界

让 Gemini（Web / Mac App / Mobile App）担任 Tech Lead：对齐需求、调研、拆解、并行调度本机 Codex / Claude Code、审查 Diff 与验收；必要时也可直接读写工作区、执行 Shell/SSH、操作 Chrome 与桌面。

- 纯 Go 标准库单二进制（Go 1.27），无第三方依赖。
- 主入口 `https://agent.omji.top/mcp`，本机 `127.0.0.1:57100`，独立 `agentmesh-mac` Named Tunnel 与 `agent.omji.top`。
- 旧 `https://webcodex.omji.top/mcp` 完整保留，作为退路和 A/B 基线。
- `shell_exec` 与桌面/浏览器工具是受信任本机用户能力，不是 OS 级沙箱；项目路径白名单只约束 `workspace_*` 工具。

## 2. 代码结构

```text
cmd/agentmesh/main.go        serve / init / oauth add-redirect-uri / oauth stats / version
internal/config/             配置加载、路径白名单、最小环境变量、代理与项目登记
internal/oauth/              手动共享客户端、精确 Google 回调、PKCE S256、Token/Refresh
internal/mcp/                Streamable HTTP JSON-RPC、9 工具体系、紧凑响应
internal/agent/              Warm ACP Pool、CLI 降级、Smart-Sync、会话续接、Worktree
internal/workspace/          批量只读、原子编辑、rg/git 查询
internal/shell/              本地与 6 台 SSH、ControlMaster、异步 Job
internal/verify/             browser-harness、codex-cu、SkillHub
internal/hud/                同源认证看板、SSE、任务中断
scripts/agentmesh-doctor.py  本机只读/代理体检，不输出密钥
scripts/build-agentmesh.sh   测试 + 构建 + 固定证书签名
```

## 3. OAuth 与认证

- 仅使用预登记的手动客户端；`allow_dcr=false`，动态注册端点返回 403。
- 两个 Google 回调精确匹配 `https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-*`，按账号追加，不创建多个客户端，避免公共入口隔离导致旧令牌失效。
- 授权码 5 分钟一次性；强制 PKCE `S256`、`client_id`、`client_secret`、`redirect_uri`、`resource=https://agent.omji.top/mcp` 和固定 scope `agentmesh:full`。
- 刷新令牌轮换；旧刷新令牌重用被拒绝；Access 24h、Refresh 90d，均持久化在 `0600` 状态文件。
- HUD 使用独立短期会话 Cookie（`SameSite=Strict`，`Path=/hud`）；本机诊断 Bearer 只接受直接回环地址且不带代理头。公众入口不接受 HUD Cookie 或本机管理员 Bearer。
- 添加账号回调前必须停止服务：CLI 使用文件锁防止运行中的内存状态覆盖；修改后重启服务。
- 所有表单 POST 做 Origin 校验；同源 Referrer 策略保留 `Origin` 以兼容浏览器表单，同时不泄露 OAuth 查询参数。

## 4. 工具契约

顶层固定 8 个工具，诊断时多一个 `host_probe`（总计 9 个，Schema 约 4.36 KB）。

| 工具 | 参数 | 行为 |
|---|---|---|
| `agent_run` | `tasks[]`, `wait_secs`（默认 35，最大 55） | 并行调度 `codex`/`claude`；返回 `run_id`、`status`、`summary` 等 |
| `agent_manage` | `action`=`wait`/`steer`/`resume`/`diff`/`log`/`cancel`/`list`；`wait_secs >= 15` | `resume` 仅续接已完成且未被续接的同一会话；`steer` 仅取消当前轮 |
| `workspace_read` | `project`, `ops[]`=`projects`/`glob`/`rg`/`read`/`git_status`/`git_diff`/`git_log` | 每批最多 64 项、并发 4；只读 |
| `workspace_edit` | `project`, `edits[]`=`replace`/`write`/`delete` | 文件级原子写；可选 SHA 校验；不保证跨文件事务 |
| `shell_exec` | `command`, `host?`, `project?`, `cwd?`, `action`=`run`/`poll`/`cancel` | 本地 `/bin/sh` 或 6 个 SSH 别名；长任务返回 `job_id` |
| `browser_verify` | `action`=`tabs`/`eval`/`script`/`screenshot`/`console` | 通过 browser-harness CDP；截图压缩返回 |
| `desktop_control` | `action`=`state`/`js`/`screenshot`/`reset`, `app?`, `code?` | 常驻 codex-cu 单会话 |
| `skills_use` | `action`=`index`/`read`, `query?`, `name?`, `section?`, `offset?` | 读取 `~/.skillshub` 规范；索引最多 60 条并支持分页 |
| `host_probe` | `mode`, `sleep_secs`, `marker` | 仅诊断响应字段与超时，不用于业务；带 `_meta.progressToken` 且 `Accept: text/event-stream` 时走 SSE progress |

响应默认 `text_only`，只返回一份紧凑 JSON；可选 `structured_only` / `both` 仅用于诊断。工具错误返回 `isError:true`，不因错误封装向空 map 写入而崩溃。

## 5. ACP 子代理与调度

- 每个 provider 独立启动锁；Warm Pool 保留 `codex-acp` / `claude-agent-acp` 进程，新会话复用同一进程。
- 派发前显式设置 `model`（默认 Codex `gpt-6.3-astra`、Claude `qoder/mmodel_latest`）和 `mode`；Codex 默认 `read-only`，仅允许 `read-only`/`workspace-write`，Claude 允许空/`default`/`plan`。配置失败即终止，不继续运行。
- 忽略模型内部思考事件，不落 JSONL、不推 HUD、不返回云端。仅保存用户可见消息、工具状态和系统事件。
- `session/request_permission` 默认返回取消，不存在自动 `allow_always`。
- 首包 60 秒内无输出则取消；总超时默认 600 秒；取消后不自动重放。`steer` 只取消，调用方需检查工作区后再开新 run。
- 仅 ACP spawn/initialize 失败时允许原生 CLI 降级；已开始执行后的连接错误不自动重试，避免重复写文件。
- 同一会话续接绑定 `run_id`、原进程、代理、项目和 `cwd`，一个 run 只能 `resume` 一次；并发续接被拒绝。
- Worktree 创建在 `~/.codex/worktrees/<run_id>/<repo>`；LLM 输出不回传整段过程日志，仅摘要、状态与受限 Diff/日志。

## 6. 环境与安全边界

- `workspace_read`/`workspace_edit` 只能操作登记项目根内的路径；拒绝 `..`、悬空符号链接和未登记绝对路径。
- 子进程只继承必要环境变量（`HOME`、`USER`、`LOGNAME`、`LANG`、`TMPDIR`、`SSH_AUTH_SOCK`、代理变量等），不继承任意密钥环境。
- `browser_verify` 子进程移除 `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY` 并固定本地 `NO_PROXY`，避免 CDP WebSocket 误走代理。
- AgentMesh 主二进制使用固定 Apple Development 证书签名（`com.zhuanz.agentmesh`）；macOS 完全磁盘访问或“文稿”授权按签名身份保留。重建必须走 `scripts/build-agentmesh.sh`。
- Chrome CDP 依赖本机 Chrome 的远程调试许可与 `browser-harness` 守护进程；AgentMesh 获得完全磁盘访问后可自行拉起守护进程。

## 7. 验收门禁

1. `go test -race ./...` 与 `go vet ./...` 通过；部署二进制与源码构建一致并用固定证书签名可验证。
2. `tools/list <= 6,500 B`；公网 `/.well-known/*` 200、`/mcp` 未认证 401、伪造来源/HUD Cookie 403 或 401。
3. 本机 `shell_exec echo` 中位 `<20 ms`（7 次基准）；`pub-118` 只读连通；`workspace_read/edit` 正反例通过。
4. 实机并行 `codex` + `claude` 返回预期标记；Codex 同会话 `resume` 通过；重复续接和非法 mode 被拒绝。
5. `browser_verify` 的 `tabs`/`eval`/`console`/`screenshot`、`desktop_control` Finder 截图、`skills_use` 索引/章节读取均有实测。
6. 两个 Gemini 账号各自完成 OAuth，持有 `agentmesh:full` 刷新令牌，并在 Gemini 网页里通过 Agentmesh 工具返回真实本机结果。

## 8. 暂不做与已知限制

- MCP SSE progress 已实现（`internal/mcp/progress.go`）：首包立即、每 5 秒推进度、结束发 message 事件；普通 JSON 调用不受影响。多档宿主超时矩阵与 Gemini 宿主对 progress 的实际支持仍待实测。
- Worktree 隔离代码保留但未做真实写入并发验收。
- 本机多账号共享同一用户权限；无法在 AgentMesh 层做账号级文件/命令隔离，需通过 Gemini 工具审批与提示词约束。
- 常驻核心 AgentMesh RSS 约 17 MB；`cloudflared` 约 28 MB；Codex/Claude ACP 子进程在运行或热池保留时约数百 MB，属于按需子进程，不计入核心常驻内存。

## 9. macOS App v0.1

- SwiftUI 原生 App 位于 `macapp/AgentMeshApp`，只连接本机 `http://127.0.0.1:57100`。
- App 使用现有 HUD Cookie 会话，不复制 MCP 认证逻辑；首次打开可从本机输入授权口令，Cookie 仅存于当前 URLSession。
- App 页面包括总览、运行队列、项目、诊断和任务派发器。任务派发调用新增 `POST /hud/api/run`，取消调用现有 `POST /hud/api/cancel`，状态每 2 秒读取 `GET /hud/api/runs`。
- 本机 HTTP 登录 Cookie 根据当前请求是否为 TLS 设置 Secure 属性。公网 HUD 仍使用 Secure Cookie，本机 App 使用非 Secure Cookie。
- 当前 App 是单机控制台第一版，尚未实现菜单栏驻留、Keychain 持久化、远程 AgentMesh 地址配置和系统通知。

# TODO 与演进跟踪

## 待处理项

- [ ] **确认 Claude Code 全局默认模型**：`~/.claude/settings.json` 当前默认 `model` 为 `qoder/gfmodel[1m]`，未在 Qoder 侧勾选时会报 403；决定在 Qoder 勾选它，或把默认模型改为已启用模型（如 `qoder/mmodel_latest`、`qoder/dfmodel`、`ali/deepseek-v4.1-flash-1214[1m]`）。目前通过 WebCodex 调用时已允许传 `config.model` 临时指定。
- [ ] **观察 1–2 周 WebCodex 实际使用体验**：记录以下维度，决定继续沿用 WebCodex 底座还是自研轻量 Mac App：
  - [ ] WebCodex Desktop 版本升级后，是否覆盖 `runner.toml` / `coding-agents.json` 中的 ACP 包装脚本路径或 `[shell.env]`
  - [ ] 多设备（网页 / Mac App / 手机 App）跨网络延迟与 OAuth 刷新令牌续期稳定性
  - [ ] `codex-cu` 随 ChatGPT Desktop 插件更新时的兼容性表现
  - [ ] Gemini 端图片回传与长输出截断体验

## 可选增强

- [ ] 如需接入第 3 个及以上 Gemini 账号，按 `~/.skillshub/webcodex-gemini-ops/SKILL.md` 中的多账号 SOP 执行（严禁使用 `cloudflare-oauth --replace`）。
- [ ] 如需在 Gemini 中后台操控其他本地 App，按需在 `runner.toml` 扩展 `[[mcp.providers]]` 或在 `~/.skillshub` 增加对应 Skill。

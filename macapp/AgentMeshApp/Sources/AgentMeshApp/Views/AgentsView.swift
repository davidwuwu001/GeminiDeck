import SwiftUI

struct AgentsView: View {
    @EnvironmentObject private var model: AppModel
    @State private var drafts: [AgentProviderConfig] = []
    @State private var fallbackTextByID: [String: String] = [:]
    @State private var acpArgsTextByID: [String: String] = [:]
    @State private var expandedAdvanced: Set<String> = []
    @State private var dirty = false

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(alignment: .center) {
                PageTitle(
                    title: "代理与模型",
                    subtitle: "自动探测本机 Codex / Claude Code 环境，配置主模型、备用模型链、跨 Agent 兜底与执行路径"
                )
                Spacer()
                Button {
                    Task {
                        await model.loadEnvProbe()
                        await model.loadAgentConfigs()
                        syncDraftsFromModel()
                    }
                } label: {
                    Label("重新探测", systemImage: "arrow.clockwise")
                }
                .disabled(model.isSavingFallback)

                Button {
                    saveAll()
                } label: {
                    if model.isSavingFallback {
                        ProgressView().controlSize(.small)
                    } else {
                        Label("保存并生效", systemImage: "checkmark.circle.fill")
                    }
                }
                .buttonStyle(.borderedProminent)
                .tint(.appAccent)
                .disabled(model.isSavingFallback || drafts.isEmpty || !dirty)
            }

            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    // 1. 本机环境自动探测条
                    VStack(alignment: .leading, spacing: 10) {
                        HStack {
                            Label("本机 CLI / ACP 环境探测", systemImage: "stethoscope")
                                .font(.subheadline.weight(.semibold))
                            Spacer()
                            Text("\(model.envTools.filter(\.found).count)/\(model.envTools.count) 项就绪")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        if model.envTools.isEmpty {
                            Text("正在扫描本机已安装的代理与工具…").font(.caption).foregroundStyle(.secondary)
                        } else {
                            LazyVGrid(columns: [GridItem(.adaptive(minimum: 220), spacing: 10)], spacing: 10) {
                                ForEach(model.envTools) { tool in
                                    HStack(spacing: 8) {
                                        Image(systemName: tool.found ? "checkmark.circle.fill" : "xmark.circle.fill")
                                            .foregroundStyle(tool.found ? .green : .orange)
                                        VStack(alignment: .leading, spacing: 2) {
                                            Text(tool.name).font(.caption.weight(.semibold))
                                            Text(tool.path ?? "未检测到，请检查安装或 PATH")
                                                .font(.caption2.monospaced())
                                                .foregroundStyle(.secondary)
                                                .lineLimit(1)
                                                .truncationMode(.middle)
                                        }
                                        Spacer(minLength: 0)
                                    }
                                    .padding(10)
                                    .background(Color.white.opacity(0.04))
                                    .clipShape(RoundedRectangle(cornerRadius: 10))
                                }
                            }
                        }
                    }
                    .padding(16)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))

                    // 2. 每个 Agent 的完整配置卡片
                    ForEach($drafts) { $agent in
                        agentCard(agent: $agent)
                    }
                }
            }
        }
        .onAppear {
            syncDraftsFromModel()
            Task {
                await model.loadEnvProbe()
                await model.loadAgentConfigs()
                syncDraftsFromModel()
            }
        }
        .onChange(of: model.agentConfigs) { _, _ in
            if !dirty {
                syncDraftsFromModel()
            }
        }
    }

    @ViewBuilder
    private func agentCard(agent: Binding<AgentProviderConfig>) -> some View {
        let id = agent.wrappedValue.id
        let others = drafts.filter { $0.id != id }
        let isOnline = model.pool[id.lowercased()] == true
        let testRes = model.agentTestResults[id]

        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 10) {
                Image(systemName: "cpu")
                    .font(.title3)
                    .foregroundStyle(id == "codex" ? Color.appAccent : Color.appBlue)
                Text(agent.wrappedValue.name).font(.headline)
                Text(id)
                    .font(.caption.monospaced())
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 2)
                    .background(Color.white.opacity(0.07))
                    .clipShape(Capsule())
                Text(isOnline ? "ACP 热池在线" : "按需启动")
                    .font(.caption2)
                    .foregroundStyle(isOnline ? .green : .secondary)
                Spacer()
                Button {
                    Task { await model.testAgent(id) }
                } label: {
                    Label("测试连通", systemImage: "bolt.shield")
                }
                .controlSize(.small)
            }

            if let testRes {
                HStack(spacing: 8) {
                    Image(systemName: testRes.ok ? "checkmark.seal.fill" : "exclamationmark.triangle.fill")
                        .foregroundStyle(testRes.ok ? .green : .orange)
                    Text(testRes.message).font(.caption)
                    if let cli = testRes.cliPath, !cli.isEmpty {
                        Text("CLI: \(cli)").font(.caption2.monospaced()).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                    }
                }
                .padding(.horizontal, 10).padding(.vertical, 6)
                .background((testRes.ok ? Color.green : Color.orange).opacity(0.1))
                .clipShape(RoundedRectangle(cornerRadius: 8))
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("默认主模型（留空使用代理内置默认）")
                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                TextField("例如 gpt-5.3-codex 或 claude-sonnet-4", text: agent.defaultModel)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(.body, design: .monospaced))
                    .onChange(of: agent.wrappedValue.defaultModel) { _, _ in dirty = true }
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("备用模型列表（遇到 403/429 时按顺序切换，逗号或换行分隔）")
                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                TextField("例如 gpt-5.2, o3-mini", text: fallbackBinding(for: id))
                    .textFieldStyle(.roundedBorder)
                    .font(.system(.body, design: .monospaced))
            }

            HStack(spacing: 12) {
                Text("同 Agent 全部失败时，跨 Agent 兜底")
                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                Spacer()
                Picker("", selection: agent.fallbackAgent) {
                    Text("不切换其他 Agent").tag("")
                    ForEach(others) { other in
                        Text("切换至 \(other.name) (\(other.id))").tag(other.id)
                    }
                }
                .labelsHidden()
                .frame(width: 220)
                .onChange(of: agent.wrappedValue.fallbackAgent) { _, _ in dirty = true }
            }

            // 兜底链路预览
            let chain = buildChainPreview(for: agent.wrappedValue)
            HStack(spacing: 6) {
                Image(systemName: "arrow.triangle.branch").font(.caption).foregroundStyle(.secondary)
                Text("兜底链路：\(chain)")
                    .font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(2)
            }

            DisclosureGroup(
                isExpanded: Binding(
                    get: { expandedAdvanced.contains(id) },
                    set: { open in
                        if open { expandedAdvanced.insert(id) } else { expandedAdvanced.remove(id) }
                    }
                )
            ) {
                VStack(alignment: .leading, spacing: 10) {
                    HStack(spacing: 12) {
                        Picker("执行引擎", selection: agent.engine) {
                            Text("ACP 热池优先").tag("acp")
                            Text("原生 CLI").tag("cli")
                        }
                        .frame(width: 220)
                        .onChange(of: agent.wrappedValue.engine) { _, _ in dirty = true }

                        Toggle("允许 ACP 失败时自动回退 CLI", isOn: agent.allowFallback)
                            .onChange(of: agent.wrappedValue.allowFallback) { _, _ in dirty = true }
                    }

                    HStack(spacing: 12) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("CLI 可执行路径").font(.caption2).foregroundStyle(.secondary)
                            TextField("codex 或 /opt/homebrew/bin/codex", text: agent.cliCommand)
                                .textFieldStyle(.roundedBorder).font(.system(.caption, design: .monospaced))
                                .onChange(of: agent.wrappedValue.cliCommand) { _, _ in dirty = true }
                        }
                        VStack(alignment: .leading, spacing: 4) {
                            Text("ACP 命令").font(.caption2).foregroundStyle(.secondary)
                            TextField("node", text: agent.acpCommand)
                                .textFieldStyle(.roundedBorder).font(.system(.caption, design: .monospaced))
                                .onChange(of: agent.wrappedValue.acpCommand) { _, _ in dirty = true }
                        }
                    }

                    HStack(spacing: 12) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("ACP 参数（逗号分隔）").font(.caption2).foregroundStyle(.secondary)
                            TextField("codex-acp", text: acpArgsBinding(for: id))
                                .textFieldStyle(.roundedBorder).font(.system(.caption, design: .monospaced))
                        }
                        VStack(alignment: .leading, spacing: 4) {
                            Text("默认权限模式 / 代理").font(.caption2).foregroundStyle(.secondary)
                            TextField("read-only / workspace-write", text: agent.defaultMode)
                                .textFieldStyle(.roundedBorder).font(.system(.caption, design: .monospaced))
                                .onChange(of: agent.wrappedValue.defaultMode) { _, _ in dirty = true }
                        }
                    }
                }
                .padding(.top, 8)
            } label: {
                Text("高级路径与引擎设置")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.secondary)
            }
        }
        .padding(18)
        .background(Color.cardBackground)
        .clipShape(RoundedRectangle(cornerRadius: 16))
        .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))
    }

    private func fallbackBinding(for id: String) -> Binding<String> {
        Binding(
            get: { fallbackTextByID[id] ?? "" },
            set: { newValue in
                fallbackTextByID[id] = newValue
                dirty = true
            }
        )
    }

    private func acpArgsBinding(for id: String) -> Binding<String> {
        Binding(
            get: { acpArgsTextByID[id] ?? "" },
            set: { newValue in
                acpArgsTextByID[id] = newValue
                dirty = true
            }
        )
    }

    private func parseList(_ raw: String) -> [String] {
        raw.components(separatedBy: CharacterSet(charactersIn: ",\n，"))
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
    }

    private func buildChainPreview(for agent: AgentProviderConfig) -> String {
        var steps: [String] = []
        let primary = agent.defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
        steps.append(primary.isEmpty ? "默认模型" : primary)
        steps.append(contentsOf: parseList(fallbackTextByID[agent.id] ?? ""))
        if !agent.fallbackAgent.isEmpty {
            let targetName = drafts.first { $0.id == agent.fallbackAgent }?.name ?? agent.fallbackAgent
            steps.append("[\(targetName)]")
        }
        return steps.joined(separator: " → ")
    }

    private func syncDraftsFromModel() {
        drafts = model.agentConfigs
        var fbMap: [String: String] = [:]
        var argsMap: [String: String] = [:]
        for item in model.agentConfigs {
            fbMap[item.id] = item.fallbackModels.joined(separator: ", ")
            argsMap[item.id] = item.acpArgs.joined(separator: ", ")
        }
        fallbackTextByID = fbMap
        acpArgsTextByID = argsMap
        dirty = false
    }

    private func saveAll() {
        let payload = drafts.map { item -> AgentProviderConfig in
            var copy = item
            copy.fallbackModels = parseList(fallbackTextByID[item.id] ?? "")
            copy.acpArgs = parseList(acpArgsTextByID[item.id] ?? "")
            return copy
        }
        Task {
            if await model.saveAgentConfigs(payload) {
                syncDraftsFromModel()
            }
        }
    }
}

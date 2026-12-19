import SwiftUI

// MARK: - 模型报错兜底数据模型

struct AgentFallbackConfig: Identifiable, Codable, Equatable {
    let id: String
    let name: String
    var defaultModel: String
    var fallbackModels: [String]
    var fallbackAgent: String

    enum CodingKeys: String, CodingKey {
        case id, name
        case defaultModel = "default_model"
        case fallbackModels = "fallback_models"
        case fallbackAgent = "fallback_agent"
    }
}

struct FallbackConfigPayload: Codable {
    let agents: [AgentFallbackConfig]
}

// MARK: - 模型兜底设置视图

struct FallbackSettingsView: View {
    @EnvironmentObject private var model: AppModel
    @State private var drafts: [AgentFallbackConfig] = []
    @State private var modelTextByID: [String: String] = [:]
    @State private var dirty = false

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(alignment: .top) {
                PageTitle(
                    title: "模型兜底",
                    subtitle: "当 Codex 或 Claude Code 遇到模型报错（403 / 不支持）或限流（429）时，按顺序自动切换，避免任务中断"
                )
                Spacer()
                HStack(spacing: 10) {
                    Button {
                        Task {
                            await model.loadFallbackConfigs()
                            syncDraftsFromModel()
                        }
                    } label: {
                        Label("重新加载", systemImage: "arrow.clockwise")
                    }
                    .disabled(model.connectionState != .connected || model.isSavingFallback)

                    Button {
                        let payload = buildPayload()
                        Task {
                            let ok = await model.saveFallbackConfigs(payload)
                            if ok {
                                syncDraftsFromModel()
                            }
                        }
                    } label: {
                        if model.isSavingFallback {
                            ProgressView().controlSize(.small)
                        } else {
                            Label("保存并生效", systemImage: "checkmark.circle.fill")
                        }
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(.appAccent)
                    .disabled(model.connectionState != .connected || model.isSavingFallback || drafts.isEmpty || !dirty)
                }
            }

            if drafts.isEmpty {
                EmptyState(
                    icon: "arrow.triangle.branch",
                    title: "尚未加载 Agent 配置",
                    detail: "请确认本机 AgentMesh 服务已在线，然后点击右上角「重新加载」。"
                )
            } else {
                ScrollView {
                    VStack(alignment: .leading, spacing: 14) {
                        ForEach($drafts) { $item in
                            AgentFallbackCard(
                                item: $item,
                                fallbackText: Binding(
                                    get: { modelTextByID[item.id] ?? item.fallbackModels.joined(separator: ", ") },
                                    set: { newValue in
                                        modelTextByID[item.id] = newValue
                                        item.fallbackModels = parseModelList(newValue)
                                        dirty = true
                                    }
                                ),
                                otherAgents: drafts.filter { $0.id != item.id },
                                onEdited: { dirty = true }
                            )
                        }

                        VStack(alignment: .leading, spacing: 6) {
                            Label("工作机制与生效方式", systemImage: "info.circle")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.secondary)
                            Text("• 保存后立即热更新到本机 AgentMesh 内存，并持久化写入 ~/.config/agentmesh/config.json，无需重启服务。")
                                .font(.caption).foregroundStyle(.secondary)
                            Text("• 触发顺序：主模型报错（403 / 模型不可用 / 429 额度限流）→ 按顺序尝试同 Agent 备用模型 → 若仍失败且启用了跨 Agent 兜底，则自动切换至备用 Agent 并保持只读/写入模式映射。")
                                .font(.caption).foregroundStyle(.secondary)
                        }
                        .padding(14)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.white.opacity(0.04))
                        .clipShape(RoundedRectangle(cornerRadius: 12))
                    }
                }
            }
        }
        .onAppear {
            if model.fallbackConfigs.isEmpty {
                Task {
                    await model.loadFallbackConfigs()
                    syncDraftsFromModel()
                }
            } else {
                syncDraftsFromModel()
            }
        }
        .onChange(of: model.fallbackConfigs) { _, _ in
            if !dirty {
                syncDraftsFromModel()
            }
        }
    }

    private func syncDraftsFromModel() {
        drafts = model.fallbackConfigs
        var map: [String: String] = [:]
        for item in drafts {
            map[item.id] = item.fallbackModels.joined(separator: ", ")
        }
        modelTextByID = map
        dirty = false
    }

    private func buildPayload() -> [AgentFallbackConfig] {
        drafts.map { item in
            var copy = item
            copy.defaultModel = item.defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
            copy.fallbackModels = parseModelList(modelTextByID[item.id] ?? "")
            copy.fallbackAgent = item.fallbackAgent.trimmingCharacters(in: .whitespacesAndNewlines)
            return copy
        }
    }

    private func parseModelList(_ raw: String) -> [String] {
        let separators = CharacterSet(charactersIn: ",，\n;")
        var seen: Set<String> = []
        var result: [String] = []
        for token in raw.components(separatedBy: separators) {
            let trimmed = token.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty && !seen.contains(trimmed) {
                seen.insert(trimmed)
                result.append(trimmed)
            }
        }
        return result
    }
}

private struct AgentFallbackCard: View {
    @Binding var item: AgentFallbackConfig
    @Binding var fallbackText: String
    let otherAgents: [AgentFallbackConfig]
    let onEdited: () -> Void

    private var chainPreview: String {
        var steps: [String] = []
        let primary = item.defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
        steps.append(primary.isEmpty ? "默认模型" : primary)
        for m in item.fallbackModels where !m.isEmpty && m != primary {
            steps.append(m)
        }
        if !item.fallbackAgent.isEmpty {
            let targetName = otherAgents.first { $0.id == item.fallbackAgent }?.name ?? item.fallbackAgent
            steps.append("切换至 \(targetName)")
        }
        return steps.joined(separator: "  →  ")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Label(item.name, systemImage: "cpu")
                    .font(.headline)
                Text(item.id)
                    .font(.caption.monospaced())
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 8).padding(.vertical, 3)
                    .background(Color.white.opacity(0.07))
                    .clipShape(Capsule())
                Spacer()
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("默认主模型").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                TextField("例如 gpt-6.3-astra 或 qoder/mmodel_latest", text: $item.defaultModel)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(.body, design: .monospaced))
                    .onChange(of: item.defaultModel) { _, _ in onEdited() }
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("备用模型列表（按顺序自动切换，逗号或换行分隔）")
                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                TextField("例如 gpt-5.3-codex, gpt-5.2", text: $fallbackText)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(.body, design: .monospaced))
            }

            HStack(spacing: 12) {
                Text("同 Agent 全部失败时，跨 Agent 兜底")
                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                Spacer()
                Picker("跨 Agent 兜底", selection: $item.fallbackAgent) {
                    Text("不切换其他 Agent").tag("")
                    ForEach(otherAgents) { other in
                        Text("自动切换至 \(other.name) (\(other.id))").tag(other.id)
                    }
                }
                .labelsHidden()
                .frame(width: 240)
                .onChange(of: item.fallbackAgent) { _, _ in onEdited() }
            }

            HStack(spacing: 6) {
                Image(systemName: "arrow.triangle.branch")
                    .font(.caption)
                    .foregroundStyle(Color.appAccent)
                Text("兜底链路：\(chainPreview)")
                    .font(.caption.monospaced())
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }
            .padding(.top, 2)
        }
        .padding(18)
        .background(Color.cardBackground)
        .clipShape(RoundedRectangle(cornerRadius: 14))
        .overlay(RoundedRectangle(cornerRadius: 14).stroke(Color.white.opacity(0.06)))
    }
}

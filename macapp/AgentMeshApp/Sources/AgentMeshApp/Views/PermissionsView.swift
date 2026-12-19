import SwiftUI

struct PermissionsView: View {
    @EnvironmentObject private var model: AppModel
    @State private var defaultAction = "allow"
    @State private var selectedPresets: Set<String> = []
    @State private var rulesDraft: [CommandRuleItem] = []
    @State private var newRuleName = ""
    @State private var newRulePattern = ""
    @State private var newRuleAction = "allow"
    @State private var testCommandText = ""
    @State private var dirty = false

    private var payload: PolicyControlPayload? { model.policyPayload }

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(alignment: .center) {
                PageTitle(
                    title: "权限中心",
                    subtitle: "可视化控制宿主命令的 3 级权限（白名单放行 / 实时弹窗审批 / 红线拦截）与执行审计"
                )
                Spacer()
                Button {
                    Task {
                        await model.loadHostPolicy()
                        syncFromModel()
                    }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                Button {
                    resetToInitialDefaults()
                } label: {
                    Label("还原默认", systemImage: "arrow.counterclockwise")
                }
                .disabled(payload == nil)
                .help("恢复为初始推荐策略（标准档位 + 6 项常用开发预设，清空自定义规则）")
                Button {
                    savePolicy()
                } label: {
                    Label("保存策略", systemImage: "checkmark.circle.fill")
                }
                .buttonStyle(.borderedProminent)
                .tint(.appAccent)
                .disabled(!dirty || payload == nil)
            }

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    // 1. 默认安全模式
                    VStack(alignment: .leading, spacing: 10) {
                        Label("安全策略档位（联动下方白名单开关）", systemImage: "shield.lefthalf.filled")
                            .font(.headline)
                        Picker("默认策略", selection: Binding(
                            get: { defaultAction },
                            set: { next in
                                guard next != defaultAction else { return }
                                defaultAction = next
                                applyRecommendedPresets(for: next)
                                dirty = true
                            }
                        )) {
                            Text("宽松：仅拦截硬红线").tag("allow")
                            Text("标准：未命中则弹窗审批").tag("ask")
                            Text("严格：仅放行白名单").tag("deny")
                        }
                        .pickerStyle(.segmented)

                        Text("切换档位会自动联动下方预设开关到推荐组合，你仍可继续微调单项开关。以下 5 条底层硬红线永久拦截，不受任何档位或白名单覆盖。")
                            .font(.caption)
                            .foregroundStyle(.secondary)

                        if let redlines = payload?.redlinesCatalog, !redlines.isEmpty {
                            DisclosureGroup("查看 5 条底层硬红线（永久拦截 · 只读）") {
                                VStack(spacing: 6) {
                                    ForEach(redlines) { item in
                                        HStack(alignment: .top, spacing: 10) {
                                            Text("永久拦截")
                                                .font(.caption2.weight(.semibold))
                                                .foregroundStyle(.red)
                                                .padding(.horizontal, 7)
                                                .padding(.vertical, 2)
                                                .background(Color.red.opacity(0.15))
                                                .clipShape(Capsule())
                                            VStack(alignment: .leading, spacing: 2) {
                                                Text(item.title).font(.caption.weight(.semibold))
                                                Text(item.description).font(.caption2).foregroundStyle(.secondary)
                                                Text(item.examples).font(.caption2.monospaced()).foregroundStyle(.tertiary)
                                            }
                                            Spacer(minLength: 0)
                                        }
                                        .padding(8)
                                        .background(Color.white.opacity(0.03))
                                        .clipShape(RoundedRectangle(cornerRadius: 8))
                                    }
                                }
                                .padding(.top, 6)
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.secondary)
                        }
                    }
                    .padding(18)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))

                    // 2. 场景预设一键开关
                    VStack(alignment: .leading, spacing: 12) {
                        HStack {
                            Label("常用宿主能力白名单预设", systemImage: "switch.2")
                                .font(.headline)
                            Spacer()
                            if let catalog = payload?.presetsCatalog {
                                let enabledCount = catalog.filter { selectedPresets.contains($0.id) }.count
                                Text("已开 \(enabledCount) / \(catalog.count)")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.secondary)
                                Button("恢复当前档位推荐") {
                                    applyRecommendedPresets(for: defaultAction)
                                    dirty = true
                                }
                                .controlSize(.small)
                            }
                        }

                        if defaultAction == "allow" {
                            Text("提示：当前为「宽松」档位，即使关闭下方开关，非红线命令仍会自动放行；如需让关闭项触发弹窗审批或拦截，请切换上方为「标准」或「严格」。")
                                .font(.caption)
                                .foregroundStyle(.orange)
                        }

                        if let catalog = payload?.presetsCatalog {
                            LazyVGrid(columns: [GridItem(.adaptive(minimum: 270), spacing: 10)], spacing: 10) {
                                ForEach(catalog) { preset in
                                    let isOn = selectedPresets.contains(preset.id)
                                    HStack(alignment: .top, spacing: 10) {
                                        Toggle("", isOn: Binding(
                                            get: { isOn },
                                            set: { enabled in
                                                if enabled { selectedPresets.insert(preset.id) } else { selectedPresets.remove(preset.id) }
                                                dirty = true
                                            }
                                        ))
                                        .labelsHidden()
                                        .toggleStyle(.switch)
                                        .controlSize(.small)
                                        VStack(alignment: .leading, spacing: 4) {
                                            HStack(spacing: 6) {
                                                Text(preset.name).font(.subheadline.weight(.semibold))
                                                Spacer(minLength: 4)
                                                presetStatusBadge(isOn: isOn)
                                            }
                                            Text(preset.description).font(.caption).foregroundStyle(.secondary)
                                            Text(preset.patterns.joined(separator: " · "))
                                                .font(.caption2.monospaced())
                                                .foregroundStyle(.tertiary)
                                                .lineLimit(2)
                                        }
                                        Spacer(minLength: 0)
                                    }
                                    .padding(12)
                                    .background(Color.white.opacity(isOn ? 0.07 : 0.03))
                                    .clipShape(RoundedRectangle(cornerRadius: 12))
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 12)
                                            .stroke(isOn ? Color.appAccent.opacity(0.4) : Color.white.opacity(0.05))
                                    )
                                }
                            }
                        } else {
                            ProgressView("正在加载权限策略…")
                        }
                    }
                    .padding(18)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))

                    // 3. 自定义规则 + 实时试测
                    VStack(alignment: .leading, spacing: 12) {
                        Label("自定义命令规则与实时试测", systemImage: "list.bullet.rectangle")
                            .font(.headline)

                        if rulesDraft.isEmpty {
                            Text("暂无自定义规则，可在下方添加命令前缀或通配符（例如 `docker compose *`、`pnpm build*`）。")
                                .font(.caption).foregroundStyle(.secondary)
                        } else {
                            VStack(spacing: 8) {
                                ForEach($rulesDraft) { $rule in
                                    HStack(spacing: 10) {
                                        Toggle("", isOn: $rule.enabled)
                                            .labelsHidden()
                                            .onChange(of: rule.enabled) { _, _ in dirty = true }
                                        Text(rule.name).font(.caption.weight(.semibold)).frame(width: 120, alignment: .leading)
                                        Text(rule.pattern)
                                            .font(.caption.monospaced())
                                            .foregroundStyle(.secondary)
                                            .frame(maxWidth: .infinity, alignment: .leading)
                                        decisionBadge(rule.action)
                                        Button {
                                            rulesDraft.removeAll { $0.id == rule.id }
                                            dirty = true
                                        } label: {
                                            Image(systemName: "trash").foregroundStyle(.red.opacity(0.8))
                                        }
                                        .buttonStyle(.plain)
                                    }
                                    .padding(.horizontal, 10).padding(.vertical, 7)
                                    .background(Color.white.opacity(0.04))
                                    .clipShape(RoundedRectangle(cornerRadius: 8))
                                }
                            }
                        }

                        HStack(spacing: 8) {
                            TextField("规则名（如 放行构建）", text: $newRuleName)
                                .textFieldStyle(.roundedBorder).frame(width: 150)
                            TextField("命令模式（如 make * 或 swift build*）", text: $newRulePattern)
                                .textFieldStyle(.roundedBorder).font(.system(.caption, design: .monospaced))
                            Picker("", selection: $newRuleAction) {
                                Text("放行").tag("allow")
                                Text("弹窗审批").tag("ask")
                                Text("禁止").tag("deny")
                            }
                            .labelsHidden()
                            .frame(width: 96)
                            Button("添加规则") {
                                let pat = newRulePattern.trimmingCharacters(in: .whitespacesAndNewlines)
                                guard !pat.isEmpty else { return }
                                let name = newRuleName.trimmingCharacters(in: .whitespacesAndNewlines)
                                rulesDraft.append(CommandRuleItem(
                                    id: "rule-\(Int(Date().timeIntervalSince1970))",
                                    name: name.isEmpty ? pat : name,
                                    pattern: pat,
                                    action: newRuleAction,
                                    enabled: true,
                                    projectOnly: false
                                ))
                                newRuleName = ""
                                newRulePattern = ""
                                dirty = true
                            }
                            .disabled(newRulePattern.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                        }

                        Divider().opacity(0.2)

                        HStack(spacing: 8) {
                            TextField("输入任意命令试测当前已保存策略（例如 rm -rf / 或 make all）", text: $testCommandText)
                                .textFieldStyle(.roundedBorder)
                                .font(.system(.caption, design: .monospaced))
                            Button("试测") {
                                Task { await model.testHostCommand(testCommandText) }
                            }
                            .disabled(testCommandText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                        }
                        if let res = model.policyTestResult {
                            HStack(spacing: 8) {
                                decisionBadge(res.decision)
                                Text("命中规则：\(res.rule)")
                                    .font(.caption.monospaced())
                                    .foregroundStyle(.secondary)
                            }
                        }
                    }
                    .padding(18)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))

                    // 4. 实时执行审计日志
                    VStack(alignment: .leading, spacing: 10) {
                        Label("最近宿主命令审计记录", systemImage: "clock.arrow.circlepath")
                            .font(.headline)
                        if let logs = payload?.auditLogs, !logs.isEmpty {
                            VStack(spacing: 6) {
                                ForEach(logs.prefix(20)) { entry in
                                    HStack(spacing: 10) {
                                        Text(entry.timestamp).font(.caption2.monospaced()).foregroundStyle(.tertiary)
                                        decisionBadge(entry.decision)
                                        Text(entry.command)
                                            .font(.caption.monospaced())
                                            .lineLimit(1)
                                            .truncationMode(.middle)
                                            .frame(maxWidth: .infinity, alignment: .leading)
                                        Text(entry.rule)
                                            .font(.caption2.monospaced())
                                            .foregroundStyle(.secondary)
                                        Text(entry.status)
                                            .font(.caption2)
                                            .foregroundStyle(entry.status == "executed" ? .green : .orange)
                                    }
                                    .padding(.horizontal, 10).padding(.vertical, 6)
                                    .background(Color.white.opacity(0.03))
                                    .clipShape(RoundedRectangle(cornerRadius: 8))
                                }
                            }
                        } else {
                            Text("尚无宿主命令执行记录。通过 MCP 或代理执行的命令会实时记录在这里。")
                                .font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    .padding(18)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))
                }
            }
        }
        .onAppear {
            syncFromModel()
            Task {
                await model.loadHostPolicy()
                syncFromModel()
            }
        }
        .onChange(of: model.policyPayload) { _, _ in
            if !dirty {
                syncFromModel()
            }
        }
    }

    private func decisionBadge(_ action: String) -> some View {
        let (label, color): (String, Color) = {
            switch action {
            case "allow": return ("放行", .green)
            case "ask": return ("审批", .orange)
            default: return ("拦截", .red)
            }
        }()
        return Text(label)
            .font(.caption2.weight(.semibold))
            .foregroundStyle(color)
            .padding(.horizontal, 8).padding(.vertical, 2)
            .background(color.opacity(0.16))
            .clipShape(Capsule())
    }

    private func presetStatusBadge(isOn: Bool) -> some View {
        let (label, color): (String, Color) = {
            if isOn {
                return ("已放行", .green)
            }
            switch defaultAction {
            case "allow": return ("宽松仍放行", .secondary)
            case "ask": return ("需弹窗审批", .orange)
            default: return ("已拦截", .red)
            }
        }()
        return Text(label)
            .font(.caption2.weight(.semibold))
            .foregroundStyle(color)
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            .background(color.opacity(0.14))
            .clipShape(Capsule())
    }

    private func applyRecommendedPresets(for action: String) {
        let allIDs = Set((payload?.presetsCatalog ?? []).map(\.id))
        switch action {
        case "allow":
            selectedPresets = allIDs
        case "ask":
            let standard: Set<String> = [
                "shell_readonly", "git_ops", "make_build",
                "swift_xcode", "node_frontend", "open_app",
            ]
            selectedPresets = allIDs.intersection(standard)
        default: // "deny"
            selectedPresets = allIDs.intersection(["shell_readonly"])
        }
    }

    private func syncFromModel() {
        guard let policy = payload?.policy else { return }
        defaultAction = policy.defaultAction
        selectedPresets = Set(policy.presets)
        rulesDraft = policy.rules
        dirty = false
    }

    private func resetToInitialDefaults() {
        defaultAction = "ask"
        applyRecommendedPresets(for: "ask")
        rulesDraft = []
        let next = HostPolicyConfigModel(
            defaultAction: defaultAction,
            presets: Array(selectedPresets).sorted(),
            rules: []
        )
        Task {
            if await model.saveHostPolicy(next) {
                syncFromModel()
                model.notice = "已还原为初始默认策略（标准档位 · 6 项日常预设）"
            }
        }
    }

    private func savePolicy() {
        let next = HostPolicyConfigModel(
            defaultAction: defaultAction,
            presets: Array(selectedPresets).sorted(),
            rules: rulesDraft
        )
        Task {
            if await model.saveHostPolicy(next) {
                syncFromModel()
            }
        }
    }
}

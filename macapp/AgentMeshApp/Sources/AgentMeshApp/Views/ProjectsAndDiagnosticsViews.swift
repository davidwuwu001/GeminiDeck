import SwiftUI

struct ProjectsView: View {
    @EnvironmentObject private var model: AppModel
    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(alignment: .center) {
                PageTitle(title: "项目", subtitle: "AgentMesh 当前允许访问的工作区，变更后热更新生效")
                Spacer()
                Button {
                    Task { await model.loadProjectsFromServer() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                Button {
                    model.pickAndAddProject()
                } label: {
                    Label("添加工作区", systemImage: "folder.badge.plus")
                }
                .buttonStyle(.borderedProminent)
                .tint(.appAccent)
            }
            ScrollView {
                LazyVStack(spacing: 10) {
                    ForEach(model.projects) { project in
                        let isDefault = model.defaultProject == project.id
                        HStack(spacing: 14) {
                            Image(systemName: "folder.fill").foregroundStyle(isDefault ? Color.appAccent : Color.appBlue)
                            VStack(alignment: .leading, spacing: 4) {
                                HStack(spacing: 8) {
                                    Text(project.name).font(.headline)
                                    if isDefault {
                                        Text("默认")
                                            .font(.caption2.weight(.semibold))
                                            .foregroundStyle(.black)
                                            .padding(.horizontal, 7).padding(.vertical, 2)
                                            .background(Color.appAccent)
                                            .clipShape(Capsule())
                                    }
                                }
                                Text(project.path).font(.caption.monospaced()).foregroundStyle(.secondary).textSelection(.enabled)
                            }
                            Spacer()
                            Text(project.id).font(.caption.monospaced()).foregroundStyle(.tertiary).textSelection(.enabled)
                            if !isDefault {
                                Button("设为默认") {
                                    Task { _ = await model.upsertProject(id: project.id, name: project.name, path: project.path, setDefault: true) }
                                }
                                .controlSize(.small)
                            }
                            Button {
                                Task { _ = await model.deleteProject(project) }
                            } label: {
                                Image(systemName: "trash")
                                    .foregroundStyle(.red.opacity(0.85))
                            }
                            .buttonStyle(.plain)
                            .help("移除此工作区")
                        }
                        .padding(16).background(Color.cardBackground).clipShape(RoundedRectangle(cornerRadius: 14))
                    }
                    if model.projects.isEmpty {
                        EmptyState(icon: "folder", title: "没有登记项目", detail: "点击右上角「添加工作区」选择本地代码目录即可立即生效。")
                    }
                }
            }
        }
        .onAppear {
            Task { await model.loadProjectsFromServer() }
        }
    }
}

struct DiagnosticsView: View {
    @EnvironmentObject private var model: AppModel

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack {
                PageTitle(title: "诊断", subtitle: "服务、实时事件流与执行侧连接状态")
                Spacer()
                Button {
                    model.showingOnboarding = true
                } label: {
                    Label("重新打开引导", systemImage: "sparkles")
                }
                Button { model.copyDiagnostics() } label: {
                    Label("复制诊断", systemImage: "doc.on.doc")
                }
                .help("复制非敏感诊断信息，不含口令与 Cookie")
            }
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    DiagnosticRow(title: "AgentMesh 服务", value: "\(model.connectionState.label)（\(model.managedServerRunning ? "App 内嵌托管" : "外部服务")）", ok: model.connectionState == .connected)
                    DiagnosticRow(title: "公网入口", value: model.connectionInfo?.publicOrigin ?? "未读取", ok: (model.connectionInfo?.publicOrigin ?? "").hasPrefix("https://"))
                    DiagnosticRow(title: "内嵌 Tunnel", value: model.tunnelStatus, ok: model.tunnelRunning)
                    DiagnosticRow(title: "实时事件流", value: model.streamDetail, ok: model.streamLive)
                    DiagnosticRow(title: "最近刷新", value: model.lastRefreshText, ok: model.lastRefresh != nil)
                    DiagnosticRow(title: "连接方式", value: "127.0.0.1 直连 · 无代理 · 不跟随跳转", ok: true)
                    DiagnosticRow(title: "会话", value: "本机 HUD Cookie · 仅本次运行内存", ok: model.connectionState == .connected)
                    DiagnosticRow(title: "派发模式", value: "异步 · request_id 防重复提交", ok: true)
                    DiagnosticRow(title: "Codex ACP", value: model.pool["codex"] == true ? "在线" : "未预热", ok: model.pool["codex"] == true)
                    DiagnosticRow(title: "Claude Code ACP", value: model.pool["claude"] == true ? "在线" : "未预热", ok: model.pool["claude"] == true)
                    DiagnosticRow(title: "OAuth 客户端", value: "\(model.oauth.clients) 个客户端 · \(model.oauth.redirectURIs) 个回调", ok: model.oauth.clients > 0)
                    DiagnosticRow(title: "Gemini 刷新令牌", value: "\(model.oauth.activeRefreshTokens) 个有效", ok: model.oauth.activeRefreshTokens > 0)
                    DiagnosticRow(title: "项目白名单", value: "\(model.projects.count) 个工作区", ok: !model.projects.isEmpty)

                    Text("连接中断时，状态刷新与事件流都会按 2 秒到 30 秒退避重试；恢复后自动继续实时推送。")
                        .font(.caption).foregroundStyle(.secondary)
                        .padding(.top, 6)
                }
            }
        }
    }
}

struct TaskComposer: View {
    @EnvironmentObject private var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @AppStorage("composer.agent") private var agent = "codex"
    @AppStorage("composer.project") private var storedProject = ""
    @AppStorage("composer.mode") private var mode = "read-only"
    @State private var instruction = ""

    private var project: Binding<String> {
        Binding(
            get: { model.projects.contains { $0.id == storedProject } ? storedProject : (model.projects.first?.id ?? "") },
            set: { storedProject = $0 }
        )
    }

    private var selectedProject: ProjectInfo? {
        model.projects.first { $0.id == project.wrappedValue }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Text("派发任务").font(.system(size: 24, weight: .bold, design: .rounded))
                Spacer()
                Button("关闭") { dismiss() }
                    .disabled(model.isSubmitting)
            }
            Picker("执行侧", selection: $agent) {
                Text("Codex").tag("codex")
                Text("Claude Code").tag("claude")
            }
            .pickerStyle(.segmented)
            .disabled(model.isSubmitting)

            VStack(alignment: .leading, spacing: 6) {
                Picker("项目", selection: project) {
                    Text("选择项目").tag("")
                    ForEach(model.projects) { Text($0.name).tag($0.id) }
                }
                .disabled(model.isSubmitting || model.projects.isEmpty)
                if let selectedProject {
                    Text(selectedProject.path).font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                } else {
                    Text("没有可用项目，请先在 AgentMesh 登记工作区。").font(.caption).foregroundStyle(.orange)
                }
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("任务说明").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                TextEditor(text: $instruction)
                    .font(.body).scrollContentBackground(.hidden).padding(10).frame(minHeight: 150)
                    .background(Color.cardBackground).clipShape(RoundedRectangle(cornerRadius: 12))
                    .disabled(model.isSubmitting)
            }
            if agent == "codex" {
                Picker("模式", selection: $mode) {
                    Text("只读审查").tag("read-only")
                    Text("工作区写入").tag("workspace-write")
                }
                .pickerStyle(.segmented)
                .disabled(model.isSubmitting)
            }
            Text("任务以异步方式提交；提交失败后重试会复用同一 request_id，不会重复启动。")
                .font(.caption).foregroundStyle(.tertiary)
            HStack {
                if model.isSubmitting {
                    ProgressView().controlSize(.small)
                    Text("正在提交…").font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                Button("取消") { dismiss() }
                    .disabled(model.isSubmitting)
                Button {
                    model.startTask(
                        agent: agent,
                        project: project.wrappedValue,
                        instruction: instruction,
                        mode: agent == "codex" ? mode : "default"
                    )
                } label: {
                    Text(model.isSubmitting ? "提交中" : "开始执行")
                }
                .buttonStyle(.borderedProminent).tint(.appAccent)
                .keyboardShortcut(.defaultAction)
                .disabled(model.isSubmitting
                    || instruction.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    || project.wrappedValue.isEmpty)
            }
        }
        .padding(24).frame(width: 520)
    }
}

struct DiagnosticRow: View {
    let title: String
    let value: String
    let ok: Bool
    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: ok ? "checkmark.circle.fill" : "exclamationmark.triangle.fill")
                .foregroundStyle(ok ? .green : .orange)
            Text(title).font(.headline)
            Spacer()
            Text(value).foregroundStyle(.secondary).multilineTextAlignment(.trailing).textSelection(.enabled)
        }
        .padding(16).background(Color.cardBackground).clipShape(RoundedRectangle(cornerRadius: 14))
    }
}

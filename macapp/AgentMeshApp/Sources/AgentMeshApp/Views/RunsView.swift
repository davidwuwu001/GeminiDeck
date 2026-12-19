import SwiftUI

private enum RunFilter: String, CaseIterable, Identifiable {
    case all = "全部"
    case active = "进行中"
    case finished = "已结束"
    case failed = "异常"
    var id: String { rawValue }

    func matches(_ run: RunSnapshot) -> Bool {
        switch self {
        case .all: return true
        case .active: return run.active
        case .finished: return !run.active && !run.failed
        case .failed: return run.failed
        }
    }
}

struct RunsView: View {
    @EnvironmentObject private var model: AppModel
    @State private var filter: RunFilter = .all

    private var filtered: [RunSnapshot] {
        model.runs.filter { filter.matches($0) }
    }

    private var selectedRun: RunSnapshot? {
        filtered.first { $0.runID == model.selectedRunID } ?? filtered.first
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            PageTitle(title: "运行队列", subtitle: "实时观察本机代理的执行状态，点击任务查看详情")
            HStack(spacing: 12) {
                Picker("筛选", selection: $filter) {
                    ForEach(RunFilter.allCases) { Text($0.rawValue).tag($0) }
                }
                .pickerStyle(.segmented)
                .frame(width: 300)
                Text("\(filtered.count) 个任务")
                    .font(.caption).foregroundStyle(.secondary)
                Spacer()
                Text(model.streamLive ? "实时推送中" : model.streamLabel)
                    .font(.caption).foregroundStyle(model.streamLive ? .green : .orange)
            }
            HStack(alignment: .top, spacing: 16) {
                ScrollView {
                    LazyVStack(spacing: 10) {
                        ForEach(filtered) { run in
                            RunCard(run: run, isSelected: selectedRun?.runID == run.runID) {
                                model.selectedRunID = run.runID
                            }
                        }
                        if filtered.isEmpty {
                            EmptyState(icon: "bolt.horizontal.circle", title: "队列为空", detail: "派发任务后，运行状态会实时出现在这里。")
                                .padding(.top, 60)
                        }
                    }
                }
                .frame(maxWidth: .infinity)

                if let run = selectedRun {
                    RunDetailView(run: run)
                        .frame(width: 400)
                } else {
                    Text("选择一个任务查看详情")
                        .font(.subheadline).foregroundStyle(.secondary)
                        .frame(width: 400, height: 200)
                        .background(Color.cardBackground)
                        .clipShape(RoundedRectangle(cornerRadius: 16))
                }
            }
        }
    }
}

struct RunCard: View {
    @EnvironmentObject private var model: AppModel
    let run: RunSnapshot
    let isSelected: Bool
    let onSelect: () -> Void

    private var preview: String {
        if let live = model.liveText[run.runID], !live.isEmpty { return live }
        return run.summary ?? run.liveActivity ?? run.error ?? "等待代理输出…"
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Circle().fill(run.statusColor).frame(width: 9, height: 9)
                Text("\(run.agent.capitalized) · \(run.project)").font(.headline)
                Spacer()
                Text(run.statusLabel).font(.caption.weight(.semibold))
                    .foregroundStyle(run.statusColor)
                    .padding(.horizontal, 8).padding(.vertical, 3)
                    .background(run.statusColor.opacity(0.15)).clipShape(Capsule())
                Text(run.elapsedText).font(.caption.monospaced()).foregroundStyle(.secondary)
            }
            Text(preview)
                .font(.callout)
                .foregroundStyle(run.error == nil ? Color.primary.opacity(0.85) : Color.red)
                .lineLimit(3)
                .frame(maxWidth: .infinity, alignment: .leading)
            HStack(spacing: 12) {
                Text(run.runID).font(.caption2.monospaced()).foregroundStyle(.tertiary).lineLimit(1).truncationMode(.middle)
                if let warning = run.changeWarning, !warning.isEmpty {
                    Label("变更需复核", systemImage: "exclamationmark.triangle.fill")
                        .font(.caption2).foregroundStyle(.orange)
                }
                if let files = run.changedFiles, !files.isEmpty {
                    Text("\(files.count) 个变更文件").font(.caption2).foregroundStyle(.secondary)
                }
                Spacer()
                if run.active {
                    Button {
                        model.cancel(run)
                    } label: {
                        if model.cancellingRunIDs.contains(run.runID) {
                            ProgressView().controlSize(.small)
                        } else {
                            Text("中断")
                        }
                    }
                    .buttonStyle(.bordered).tint(.red).controlSize(.small)
                }
            }
        }
        .padding(14)
        .background(Color.cardBackground)
        .clipShape(RoundedRectangle(cornerRadius: 14))
        .overlay(
            RoundedRectangle(cornerRadius: 14)
                .stroke(isSelected ? Color.appAccent.opacity(0.7) : Color.white.opacity(0.05), lineWidth: isSelected ? 1.5 : 1)
        )
        .contentShape(Rectangle())
        .onTapGesture(perform: onSelect)
    }
}

struct RunDetailView: View {
    @EnvironmentObject private var model: AppModel
    let run: RunSnapshot

    private var liveOutput: String? {
        guard let live = model.liveText[run.runID], !live.isEmpty else { return nil }
        return live
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                HStack(spacing: 8) {
                    Circle().fill(run.statusColor).frame(width: 9, height: 9)
                    Text("\(run.agent.capitalized) · \(run.project)").font(.headline)
                    Spacer()
                    if run.active {
                        Button {
                            model.cancel(run)
                        } label: {
                            if model.cancellingRunIDs.contains(run.runID) {
                                ProgressView().controlSize(.small)
                            } else {
                                Text("中断任务")
                            }
                        }
                        .buttonStyle(.bordered).tint(.red).controlSize(.small)
                    }
                }

                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text(run.statusLabel).font(.title3.weight(.semibold)).foregroundStyle(run.statusColor)
                        Spacer()
                        Text("用时 \(run.elapsedText)").font(.caption.monospaced()).foregroundStyle(.secondary)
                    }
                    HStack(spacing: 6) {
                        Text(run.runID).font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                        Button {
                            model.copy(run.runID)
                        } label: {
                            Image(systemName: "doc.on.doc")
                        }
                        .buttonStyle(.plain).foregroundStyle(.secondary)
                        .help("复制任务 ID")
                    }
                }

                if let warning = run.changeWarning, !warning.isEmpty {
                    Label(warning, systemImage: "exclamationmark.triangle.fill")
                        .font(.callout).foregroundStyle(.orange)
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.orange.opacity(0.12))
                        .clipShape(RoundedRectangle(cornerRadius: 10))
                        .textSelection(.enabled)
                }

                DetailSection(title: "任务说明") {
                    Text(run.instruction ?? "（服务未返回任务说明）")
                        .font(.callout).textSelection(.enabled)
                }

                DetailSection(title: "执行信息") {
                    VStack(alignment: .leading, spacing: 5) {
                        MetaRow(label: "引擎", value: run.engine ?? "—")
                        MetaRow(label: "模型", value: run.model ?? "默认")
                        MetaRow(label: "模式", value: run.mode ?? "—")
                        MetaRow(label: "开始", value: run.startedTimeText ?? "—")
                        MetaRow(label: "变更范围", value: run.changeScope ?? (run.changedFiles?.isEmpty == false ? "未标注" : "无变更"))
                        if let branch = run.worktreeBranch, !branch.isEmpty {
                            MetaRow(label: "Worktree", value: branch)
                        }
                        if let timings = run.timings, !timings.summaryLine.isEmpty {
                            MetaRow(label: "阶段耗时", value: timings.summaryLine)
                        }
                    }
                }

                if let v = run.verify {
                    DetailSection(title: v.passed ? "自动验收（通过）" : "自动验收（失败）") {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("\(v.command) · 第 \(v.attempts) 次 · \(v.durationMS)ms · exit \(v.exitCode)")
                                .font(.caption.monospaced())
                                .foregroundStyle(v.passed ? .green : .red)
                            if let out = v.output, !out.isEmpty {
                                Text(out)
                                    .font(.system(.caption, design: .monospaced))
                                    .textSelection(.enabled)
                            }
                        }
                    }
                }

                if let history = run.fallbackHistory, !history.isEmpty {
                    DetailSection(title: "已自动兜底") {
                        VStack(alignment: .leading, spacing: 4) {
                            ForEach(history, id: \.self) { step in
                                Label(step, systemImage: "arrow.triangle.branch")
                                    .font(.caption.monospaced())
                                    .foregroundStyle(.orange)
                            }
                        }
                    }
                }

                WorktreeActionsBar(run: run)

                if let error = run.error, !error.isEmpty {
                    DetailSection(title: "错误") {
                        Text(error).font(.callout).foregroundStyle(.red).textSelection(.enabled)
                    }
                }

                if let live = liveOutput {
                    DetailSection(title: "实时输出") {
                        Text(live)
                            .font(.system(.caption, design: .monospaced))
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                } else if let summary = run.summary, !summary.isEmpty {
                    DetailSection(title: "结果摘要") {
                        Text(summary).font(.callout).textSelection(.enabled)
                    }
                } else if let activity = run.liveActivity, !activity.isEmpty {
                    DetailSection(title: "当前进度") {
                        Text(activity).font(.callout).foregroundStyle(.secondary).textSelection(.enabled)
                    }
                }

                if let files = run.changedFiles, !files.isEmpty {
                    DetailSection(title: "变更文件 · \(files.count)") {
                        VStack(alignment: .leading, spacing: 5) {
                            ForEach(files, id: \.path) { file in
                                HStack(spacing: 8) {
                                    Text(file.path).font(.caption.monospaced()).lineLimit(1).truncationMode(.middle)
                                    Spacer()
                                    Text("+\(file.added)").font(.caption.monospaced()).foregroundStyle(.green)
                                    Text("-\(file.removed)").font(.caption.monospaced()).foregroundStyle(.red)
                                }
                            }
                        }
                    }
                }
            }
            .padding(16)
        }
        .background(Color.cardBackground)
        .clipShape(RoundedRectangle(cornerRadius: 16))
    }
}

struct DetailSection<Content: View>: View {
    let title: String
    @ViewBuilder let content: () -> Content

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title).font(.caption.weight(.semibold)).foregroundStyle(.secondary)
            content()
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

struct MetaRow: View {
    let label: String
    let value: String
    var body: some View {
        HStack(alignment: .top, spacing: 8) {
            Text(label).font(.caption).foregroundStyle(.tertiary).frame(width: 64, alignment: .leading)
            Text(value).font(.caption.monospaced()).foregroundStyle(.secondary).textSelection(.enabled)
            Spacer(minLength: 0)
        }
    }
}

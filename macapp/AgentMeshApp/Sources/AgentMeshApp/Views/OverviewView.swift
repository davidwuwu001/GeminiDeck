import SwiftUI

struct OverviewView: View {
    @EnvironmentObject private var model: AppModel
    var activeRuns: [RunSnapshot] { model.runs.filter(\.active) }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 24) {
                VStack(alignment: .leading, spacing: 8) {
                    Text("本机工作台").font(.system(size: 34, weight: .bold, design: .rounded))
                    Text("把需求拆开，把执行交给本机代理，把验收留在你手里。")
                        .font(.title3).foregroundStyle(.secondary)
                }
                HStack(spacing: 14) {
                    MetricCard(title: "进行中", value: "\(activeRuns.count)", detail: "实时任务")
                    MetricCard(title: "热池", value: "\(model.pool.values.filter { $0 }.count)/\(max(model.pool.count, 2))", detail: "ACP processes")
                    MetricCard(title: "项目", value: "\(model.projects.count)", detail: "已登记工作区")
                    MetricCard(title: "刷新令牌", value: "\(model.oauth.activeRefreshTokens)", detail: "Gemini accounts")
                }
                HStack(alignment: .top, spacing: 18) {
                    VStack(alignment: .leading, spacing: 14) {
                        SectionHeader(title: "最近运行", action: "查看全部") { model.selectedSection = "runs" }
                        if model.runs.isEmpty {
                            EmptyState(icon: "waveform.path.ecg", title: "还没有任务", detail: "从右上角派发第一个 Codex 或 Claude 任务。")
                        } else {
                            ForEach(model.runs.prefix(4)) { run in
                                Button {
                                    model.selectedRunID = run.runID
                                    model.selectedSection = "runs"
                                } label: {
                                    RunRow(run: run)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    VStack(alignment: .leading, spacing: 14) {
                        SectionHeader(title: "执行侧", action: "查看诊断") { model.selectedSection = "diagnostics" }
                        AgentStatusCard(name: "Codex", online: model.pool["codex"] == true, color: .appAccent)
                        AgentStatusCard(name: "Claude Code", online: model.pool["claude"] == true, color: .appBlue)
                    }
                    .frame(width: 280, alignment: .leading)
                }
            }
        }
    }
}

struct MetricCard: View {
    let title: String
    let value: String
    let detail: String
    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            Text(title).font(.caption.weight(.semibold)).foregroundStyle(.secondary)
            Text(value).font(.system(size: 28, weight: .bold, design: .rounded))
            Text(detail).font(.caption2).foregroundStyle(.tertiary)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(16).background(Color.cardBackground).clipShape(RoundedRectangle(cornerRadius: 14))
    }
}

struct RunRow: View {
    let run: RunSnapshot
    var body: some View {
        HStack(spacing: 12) {
            Circle().fill(run.statusColor).frame(width: 9, height: 9)
            VStack(alignment: .leading, spacing: 3) {
                Text("\(run.agent.capitalized) · \(run.project)").font(.subheadline.weight(.semibold))
                Text(run.summary ?? run.liveActivity ?? run.error ?? "等待输出")
                    .font(.caption).foregroundStyle(.secondary).lineLimit(1)
            }
            Spacer()
            Text(run.statusLabel).font(.caption.weight(.medium)).foregroundStyle(run.statusColor)
            Text(run.elapsedText).font(.caption.monospaced()).foregroundStyle(.tertiary)
        }
        .padding(.vertical, 10)
        .contentShape(Rectangle())
        .overlay(alignment: .bottom) { Rectangle().fill(Color.white.opacity(0.06)).frame(height: 1) }
    }
}

struct AgentStatusCard: View {
    let name: String
    let online: Bool
    let color: Color
    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: "cpu").font(.title3).foregroundStyle(color)
            VStack(alignment: .leading, spacing: 3) {
                Text(name).font(.subheadline.weight(.semibold))
                Text(online ? "Warm ACP 在线" : "等待首次调用").font(.caption).foregroundStyle(.secondary)
            }
            Spacer()
            Circle().fill(online ? .green : .gray).frame(width: 8, height: 8)
        }
        .padding(14).background(Color.cardBackground).clipShape(RoundedRectangle(cornerRadius: 14))
    }
}

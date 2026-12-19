import SwiftUI

struct OnboardingView: View {
    @EnvironmentObject private var model: AppModel
    @State private var step = 0
    @State private var redirectInput = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 20) {
            HStack(spacing: 12) {
                BrandMark(size: 40)
                VStack(alignment: .leading, spacing: 2) {
                    Text("欢迎使用 AgentMesh")
                        .font(.system(size: 22, weight: .bold, design: .rounded))
                    Text("3 步把本机 Codex / Claude Code 接入 Gemini")
                        .font(.subheadline).foregroundStyle(.secondary)
                }
                Spacer()
                Button("跳过") { model.markOnboardingDone() }
                    .buttonStyle(.plain)
                    .foregroundStyle(.secondary)
            }

            // 步骤指示条
            HStack(spacing: 8) {
                stepBadge(index: 0, title: "1. 环境自检")
                stepBadge(index: 1, title: "2. 选择项目")
                stepBadge(index: 2, title: "3. 配对 Gemini")
            }

            Group {
                switch step {
                case 0: envStep
                case 1: projectStep
                default: pairingStep
                }
            }
            .frame(maxWidth: .infinity, minHeight: 260, alignment: .topLeading)
            .padding(18)
            .background(Color.cardBackground)
            .clipShape(RoundedRectangle(cornerRadius: 16))

            HStack {
                if step > 0 {
                    Button("上一步") { step -= 1 }
                }
                Spacer()
                if step < 2 {
                    Button("下一步") { step += 1 }
                        .buttonStyle(.borderedProminent)
                        .tint(.appAccent)
                } else {
                    Button("完成并进入工作台") {
                        model.markOnboardingDone()
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(.appAccent)
                }
            }
        }
        .padding(26)
        .frame(width: 620)
        .onAppear {
            Task {
                await model.loadEnvProbe()
                await model.loadConnectionInfo()
                await model.loadProjectsFromServer()
            }
        }
    }

    private func stepBadge(index: Int, title: String) -> some View {
        Button {
            step = index
        } label: {
            Text(title)
                .font(.caption.weight(.semibold))
                .padding(.horizontal, 12).padding(.vertical, 6)
                .frame(maxWidth: .infinity)
                .background(step == index ? Color.appAccent.opacity(0.22) : Color.white.opacity(0.05))
                .foregroundStyle(step == index ? Color.appAccent : .secondary)
                .clipShape(RoundedRectangle(cornerRadius: 8))
        }
        .buttonStyle(.plain)
    }

    private var envStep: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("本机执行环境检测").font(.headline)
                Spacer()
                Button("重新检测") { Task { await model.loadEnvProbe() } }
                    .controlSize(.small)
            }
            Text("至少需要安装 Codex CLI 或 Claude Code CLI 之一；如需免域名体验公网接入，建议安装 cloudflared。")
                .font(.caption).foregroundStyle(.secondary)
            LazyVGrid(columns: [GridItem(.flexible()), GridItem(.flexible())], spacing: 8) {
                ForEach(model.envTools) { tool in
                    HStack(spacing: 8) {
                        Image(systemName: tool.found ? "checkmark.circle.fill" : "minus.circle")
                            .foregroundStyle(tool.found ? .green : .secondary)
                        Text(tool.name).font(.caption)
                        Spacer()
                    }
                    .padding(8)
                    .background(Color.white.opacity(0.04))
                    .clipShape(RoundedRectangle(cornerRadius: 8))
                }
            }
        }
    }

    private var projectStep: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("添加第一个代码工作区").font(.headline)
                Spacer()
                Button {
                    model.pickAndAddProject(setDefault: true)
                } label: {
                    Label("选择文件夹", systemImage: "folder.badge.plus")
                }
                .buttonStyle(.borderedProminent)
                .tint(.appAccent)
            }
            Text("AgentMesh 只允许 Gemini 和本地代理访问你显式登记的项目目录，保护其他个人文件安全。")
                .font(.caption).foregroundStyle(.secondary)

            if model.projects.isEmpty {
                Text("暂未添加项目，点击右上角「选择文件夹」添加一个本地代码仓库。")
                    .font(.callout).foregroundStyle(.orange)
                    .padding(.top, 16)
            } else {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(model.projects.prefix(4)) { proj in
                        HStack(spacing: 8) {
                            Image(systemName: "folder.fill").foregroundStyle(Color.appAccent)
                            Text(proj.name).font(.subheadline.weight(.semibold))
                            Text(proj.path).font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                            Spacer()
                        }
                        .padding(8)
                        .background(Color.white.opacity(0.04))
                        .clipShape(RoundedRectangle(cornerRadius: 8))
                    }
                }
            }
        }
    }

    private var pairingStep: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("暴露公网地址并配对 Gemini").font(.headline)
                Spacer()
                if !model.tunnelRunning {
                    Button("一键开 Quick Tunnel") { model.startQuickTunnel() }
                        .controlSize(.small)
                } else {
                    Text(model.tunnelStatus).font(.caption).foregroundStyle(.green)
                }
            }

            if let info = model.connectionInfo {
                VStack(alignment: .leading, spacing: 8) {
                    miniCopyRow("MCP 地址", info.mcpURL)
                    miniCopyRow("Client ID", info.clientID)
                    miniCopyRow("Client Secret", info.clientSecret)
                }
                HStack(spacing: 8) {
                    TextField("粘贴 Gemini 返回的 Redirect URI", text: $redirectInput)
                        .textFieldStyle(.roundedBorder)
                        .font(.caption.monospaced())
                    Button("绑定") {
                        let target = redirectInput
                        Task {
                            if await model.addOAuthRedirectURI(target) {
                                redirectInput = ""
                            }
                        }
                    }
                    .disabled(redirectInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
                Text("已有 \(info.redirectURIs.count) 个回调地址，\(info.activeRefreshTokens) 个已授权账号。后续随时可在「连接与 MCP」页修改。")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    private func miniCopyRow(_ label: String, _ value: String) -> some View {
        HStack(spacing: 8) {
            Text(label).font(.caption.weight(.semibold)).foregroundStyle(.secondary).frame(width: 82, alignment: .leading)
            Text(value).font(.caption.monospaced()).lineLimit(1).truncationMode(.middle).frame(maxWidth: .infinity, alignment: .leading)
            Button("复制") {
                model.copy(value)
                model.notice = "已复制 \(label)"
            }
            .controlSize(.mini)
        }
    }
}

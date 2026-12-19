import SwiftUI

struct ConnectionView: View {
    @EnvironmentObject private var model: AppModel
    @State private var tunnelMode: TunnelMode = .external
    @State private var publicOriginDraft = ""
    @State private var tunnelTokenDraft = ""
    @State private var newRedirectURI = ""
    @State private var showSecret = false

    // 工具与扩展配置草稿
    @State private var sshHostsText = ""
    @State private var skillsRootsText = ""
    @State private var browserHarnessText = ""
    @State private var codexCuText = ""
    @State private var pluginsDraft: [PluginConfigItem] = []
    @State private var newPluginID = ""
    @State private var newPluginName = ""
    @State private var newPluginExec = ""

    private var info: ConnectionInfoPayload? { model.connectionInfo }
    private var isHTTPSReady: Bool {
        (info?.publicOrigin ?? "").hasPrefix("https://")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(alignment: .center) {
                PageTitle(
                    title: "连接与 MCP 接入",
                    subtitle: "配置公网 HTTPS 通道、零命令行配对 Gemini OAuth，以及管理 SSH / 扩展 MCP 插件"
                )
                Spacer()
                Button {
                    Task { await model.loadConnectionInfo() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                Button {
                    model.showingOnboarding = true
                } label: {
                    Label("配对引导", systemImage: "sparkles")
                }
                .buttonStyle(.borderedProminent)
                .tint(.appAccent)
            }

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    // 1. 三灯连接状态条
                    HStack(spacing: 12) {
                        statusPill(
                            title: "本机服务",
                            value: model.managedServerRunning ? "内嵌托管中" : (model.connectionState == .connected ? "外部常驻在线" : "未连接"),
                            ok: model.connectionState == .connected
                        )
                        statusPill(
                            title: "公网 HTTPS 入口",
                            value: isHTTPSReady ? (info?.publicOrigin ?? "已就绪") : "尚未配置公网 HTTPS",
                            ok: isHTTPSReady
                        )
                        statusPill(
                            title: "Gemini OAuth",
                            value: "\((info?.activeRefreshTokens ?? 0)) 个已授权账号 · \((info?.redirectURIs.count ?? 0)) 个回调",
                            ok: (info?.activeRefreshTokens ?? 0) > 0
                        )
                    }

                    // 1.5 本地 MCP（Gemini Mac App 零隧道直连）
                    VStack(alignment: .leading, spacing: 12) {
                        HStack {
                            Label("本地 MCP（Gemini Mac App 零隧道直连，推荐本机使用）", systemImage: "bolt.horizontal.circle")
                                .font(.headline)
                            Spacer()
                            Text("共享 HUD 与 3 级权限中心")
                                .font(.caption2.weight(.semibold))
                                .padding(.horizontal, 8)
                                .padding(.vertical, 3)
                                .background(Color.green.opacity(0.16))
                                .foregroundStyle(.green)
                                .clipShape(Capsule())
                        }

                        let stdioCmd = info?.localStdioCommand ?? "\(NSHomeDirectory())/.local/state/agentmesh/bin/agentmesh stdio"
                        copyableRow(label: "启动命令", value: stdioCmd, masked: false)

                        VStack(alignment: .leading, spacing: 4) {
                            Text("接入步骤：打开 Gemini Mac App → 自定义 → 关联应用 →「+ 自定义」→ 切换到「本地 MCP」：")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.secondary)
                            Text("1. 名称填 AgentMesh，命令粘贴上方启动命令。")
                                .font(.caption).foregroundStyle(.secondary)
                            Text("2. 勾选「授予完整文件访问权限」（允许读取本机 auth-secret.json 与跨项目代码，实际命令执行仍受本应用 3 级权限中心管控）。")
                                .font(.caption).foregroundStyle(.secondary)
                            Text("3. 本机直连无需公网域名/Tunnel/OAuth；如需在手机或网页版 Gemini 远程调度，继续配置下方 Cloud MCP 即可双端共享状态。")
                                .font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    .padding(18)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.green.opacity(0.25)))

                    // 2. 公网入口与 Tunnel 托管
                    VStack(alignment: .leading, spacing: 12) {
                        Label("步骤 1：公网 HTTPS 通道", systemImage: "network")
                            .font(.headline)
                        Picker("通道模式", selection: $tunnelMode) {
                            ForEach(TunnelMode.allCases) { Text($0.rawValue).tag($0) }
                        }
                        .pickerStyle(.segmented)

                        switch tunnelMode {
                        case .external:
                            HStack(spacing: 10) {
                                TextField("例如 https://agent.example.com", text: $publicOriginDraft)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(.body, design: .monospaced))
                                Button("热更新生效") {
                                    Task { _ = await model.updatePublicOrigin(publicOriginDraft) }
                                }
                                .buttonStyle(.borderedProminent)
                                .tint(.appAccent)
                            }
                            Text("适合已配置自有域名 / Cloudflare Named Tunnel / Nginx 反代的用户，保存后立即更新 OAuth 元数据与 MCP 地址。")
                                .font(.caption).foregroundStyle(.secondary)

                        case .quickTunnel:
                            HStack(spacing: 12) {
                                if model.tunnelRunning {
                                    Button("停止 Quick Tunnel") { model.stopTunnel() }
                                        .buttonStyle(.bordered)
                                        .tint(.red)
                                } else {
                                    Button("一键启动零域名通道") { model.startQuickTunnel() }
                                        .buttonStyle(.borderedProminent)
                                        .tint(.appAccent)
                                }
                                Text(model.tunnelStatus)
                                    .font(.caption)
                                    .foregroundStyle(model.tunnelRunning ? .green : .secondary)
                                Spacer()
                            }
                            Text("无需买域名，10 秒通过本机 cloudflared 生成临时 https://*.trycloudflare.com 地址并自动同步给 AgentMesh，适合新手快速体验。")
                                .font(.caption).foregroundStyle(.secondary)

                        case .namedToken:
                            VStack(alignment: .leading, spacing: 8) {
                                TextField("绑定域名，例如 https://agent.yourdomain.com", text: $publicOriginDraft)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(.body, design: .monospaced))
                                SecureField("粘贴 Cloudflare Tunnel Token", text: $tunnelTokenDraft)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(.body, design: .monospaced))
                                HStack(spacing: 10) {
                                    if model.tunnelRunning {
                                        Button("停止 Tunnel") { model.stopTunnel() }
                                            .buttonStyle(.bordered)
                                            .tint(.red)
                                    } else {
                                        Button("启动并绑定域名") {
                                            model.startNamedTunnel(origin: publicOriginDraft, token: tunnelTokenDraft)
                                        }
                                        .buttonStyle(.borderedProminent)
                                        .tint(.appAccent)
                                        .disabled(publicOriginDraft.isEmpty || tunnelTokenDraft.isEmpty)
                                    }
                                    Text(model.tunnelStatus).font(.caption).foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                    .padding(18)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))

                    // 3. Gemini OAuth 配对向导
                    VStack(alignment: .leading, spacing: 14) {
                        HStack {
                            Label("步骤 2：配对 Gemini 自定义 MCP 连接器", systemImage: "key.horizontal")
                                .font(.headline)
                            Spacer()
                            Button {
                                model.copy(model.recommendedGeminiInstructions)
                                model.notice = "已复制推荐 Gemini 系统指令"
                            } label: {
                                Label("复制推荐 Gemini 指令", systemImage: "doc.on.doc")
                            }
                            .controlSize(.small)
                        }

                        if let info {
                            copyableRow(label: "MCP 地址", value: info.mcpURL, masked: false)
                            copyableRow(label: "Client ID", value: info.clientID, masked: false)
                            HStack(spacing: 8) {
                                copyableRow(label: "Client Secret", value: info.clientSecret, masked: !showSecret)
                                Button {
                                    showSecret.toggle()
                                } label: {
                                    Image(systemName: showSecret ? "eye.slash" : "eye")
                                }
                                .buttonStyle(.plain)
                                .foregroundStyle(.secondary)
                                .help(showSecret ? "隐藏 Secret" : "显示 Secret")
                            }

                            Divider().opacity(0.2)

                            VStack(alignment: .leading, spacing: 8) {
                                Text("回填 Gemini 生成的 Redirect URI（支持多账号，热绑定无需重启）")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.secondary)
                                HStack(spacing: 10) {
                                    TextField("https://oauth-redirect.googleusercontent.com/r/...", text: $newRedirectURI)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(.caption, design: .monospaced))
                                    Button("绑定回调") {
                                        let target = newRedirectURI
                                        Task {
                                            if await model.addOAuthRedirectURI(target) {
                                                newRedirectURI = ""
                                            }
                                        }
                                    }
                                    .buttonStyle(.borderedProminent)
                                    .tint(.appAccent)
                                    .disabled(newRedirectURI.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                                }

                                if info.redirectURIs.isEmpty {
                                    Text("尚未绑定任何 Google 回调地址。在 Gemini 创建自定义连接器后，把页面显示的回调地址粘贴到上方即可。")
                                        .font(.caption).foregroundStyle(.orange)
                                } else {
                                    VStack(alignment: .leading, spacing: 6) {
                                        ForEach(info.redirectURIs, id: \.self) { uri in
                                            HStack(spacing: 8) {
                                                Image(systemName: "checkmark.circle.fill")
                                                    .foregroundStyle(.green)
                                                    .font(.caption)
                                                Text(uri)
                                                    .font(.caption.monospaced())
                                                    .lineLimit(1)
                                                    .truncationMode(.middle)
                                                    .textSelection(.enabled)
                                                Spacer()
                                                Button {
                                                    Task { _ = await model.removeOAuthRedirectURI(uri) }
                                                } label: {
                                                    Image(systemName: "trash")
                                                        .foregroundStyle(.red.opacity(0.8))
                                                }
                                                .buttonStyle(.plain)
                                                .help("移除此回调地址")
                                            }
                                            .padding(.horizontal, 10)
                                            .padding(.vertical, 6)
                                            .background(Color.white.opacity(0.04))
                                            .clipShape(RoundedRectangle(cornerRadius: 8))
                                        }
                                    }
                                }
                            }
                        } else {
                            ProgressView("正在读取连接与 OAuth 信息…")
                        }
                    }
                    .padding(18)
                    .background(Color.cardBackground)
                    .clipShape(RoundedRectangle(cornerRadius: 16))
                    .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.white.opacity(0.08)))

                    // 4. 工具与外部 MCP 插件配置
                    VStack(alignment: .leading, spacing: 12) {
                        HStack {
                            Label("步骤 3：工具边界与扩展 MCP 插件", systemImage: "puzzlepiece.extension")
                                .font(.headline)
                            Spacer()
                            Button("保存工具配置") {
                                saveTools()
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(.appAccent)
                        }

                        VStack(alignment: .leading, spacing: 6) {
                            Text("SSH 允许主机别名（逗号分隔，留空表示禁用 SSH）")
                                .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                            TextField("例如 prod-web, staging-db", text: $sshHostsText)
                                .textFieldStyle(.roundedBorder)
                                .font(.system(.caption, design: .monospaced))
                        }

                        VStack(alignment: .leading, spacing: 6) {
                            Text("Skills 根目录（逗号分隔）")
                                .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                            TextField("例如 ~/.skillshub", text: $skillsRootsText)
                                .textFieldStyle(.roundedBorder)
                                .font(.system(.caption, design: .monospaced))
                        }

                        HStack(spacing: 12) {
                            VStack(alignment: .leading, spacing: 6) {
                                Text("Browser Harness 路径")
                                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                                TextField("~/.local/bin/browser-harness", text: $browserHarnessText)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(.caption, design: .monospaced))
                            }
                            VStack(alignment: .leading, spacing: 6) {
                                Text("Desktop Control (codex-cu) 路径")
                                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                                TextField("可选，留空不启用", text: $codexCuText)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(.caption, design: .monospaced))
                            }
                        }

                        Divider().opacity(0.2)

                        VStack(alignment: .leading, spacing: 8) {
                            Text("扩展 MCP 插件（已持久化到 config.json plugins 字段）")
                                .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                            ForEach($pluginsDraft) { $plugin in
                                HStack(spacing: 10) {
                                    Toggle("", isOn: $plugin.enabled).labelsHidden()
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text("\(plugin.name) (\(plugin.id))").font(.caption.weight(.semibold))
                                        Text(plugin.executable).font(.caption2.monospaced()).foregroundStyle(.secondary)
                                    }
                                    Spacer()
                                    Button {
                                        pluginsDraft.removeAll { $0.id == plugin.id }
                                    } label: {
                                        Image(systemName: "trash").foregroundStyle(.red.opacity(0.8))
                                    }
                                    .buttonStyle(.plain)
                                }
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(Color.white.opacity(0.04))
                                .clipShape(RoundedRectangle(cornerRadius: 8))
                            }

                            HStack(spacing: 8) {
                                TextField("插件 ID", text: $newPluginID)
                                    .textFieldStyle(.roundedBorder).frame(width: 110)
                                TextField("名称", text: $newPluginName)
                                    .textFieldStyle(.roundedBorder).frame(width: 130)
                                TextField("可执行文件路径", text: $newPluginExec)
                                    .textFieldStyle(.roundedBorder)
                                Button("添加插件") {
                                    let pid = newPluginID.trimmingCharacters(in: .whitespacesAndNewlines)
                                    let execPath = newPluginExec.trimmingCharacters(in: .whitespacesAndNewlines)
                                    guard !pid.isEmpty, !execPath.isEmpty else { return }
                                    let pname = newPluginName.trimmingCharacters(in: .whitespacesAndNewlines)
                                    pluginsDraft.append(PluginConfigItem(
                                        id: pid,
                                        name: pname.isEmpty ? pid : pname,
                                        enabled: true,
                                        executable: execPath
                                    ))
                                    newPluginID = ""
                                    newPluginName = ""
                                    newPluginExec = ""
                                }
                                .disabled(newPluginID.isEmpty || newPluginExec.isEmpty)
                            }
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
            syncFromInfo()
            Task { await model.loadConnectionInfo() }
        }
        .onChange(of: model.connectionInfo) { _, _ in
            syncFromInfo()
        }
    }

    private func statusPill(title: String, value: String, ok: Bool) -> some View {
        HStack(spacing: 10) {
            Circle().fill(ok ? Color.green : Color.orange).frame(width: 9, height: 9)
            VStack(alignment: .leading, spacing: 2) {
                Text(title).font(.caption).foregroundStyle(.secondary)
                Text(value).font(.caption.weight(.semibold)).lineLimit(1).truncationMode(.middle)
            }
            Spacer(minLength: 0)
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.cardBackground)
        .clipShape(RoundedRectangle(cornerRadius: 12))
    }

    private func copyableRow(label: String, value: String, masked: Bool) -> some View {
        HStack(spacing: 10) {
            Text(label)
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
                .frame(width: 92, alignment: .leading)
            Text(masked ? String(repeating: "•", count: min(max(value.count, 12), 28)) : value)
                .font(.system(.caption, design: .monospaced))
                .lineLimit(1)
                .truncationMode(.middle)
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(Color.white.opacity(0.05))
                .clipShape(RoundedRectangle(cornerRadius: 8))
            Button {
                model.copy(value)
                model.notice = "已复制 \(label)"
            } label: {
                Label("复制", systemImage: "doc.on.doc")
            }
            .controlSize(.small)
        }
    }

    private func syncFromInfo() {
        guard let info else { return }
        publicOriginDraft = info.publicOrigin
        sshHostsText = info.sshHosts.joined(separator: ", ")
        skillsRootsText = info.skillsRoots.joined(separator: ", ")
        browserHarnessText = info.browserHarnessBin
        codexCuText = info.codexCuBin
        pluginsDraft = info.plugins
    }

    private func saveTools() {
        let ssh = parseCSV(sshHostsText)
        let skills = parseCSV(skillsRootsText)
        Task {
            _ = await model.saveToolSettings(
                sshHosts: ssh,
                skillsRoots: skills,
                browserHarnessBin: browserHarnessText,
                codexCuBin: codexCuText,
                plugins: pluginsDraft
            )
        }
    }

    private func parseCSV(_ raw: String) -> [String] {
        raw.components(separatedBy: CharacterSet(charactersIn: ",\n，"))
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
    }
}

import AppKit
import Foundation
import SwiftUI

extension AppModel {
    // MARK: - 连接层与配置中心 API（M2 + M3）

    func refreshControlPlane() async {
        async let conn: Void = loadConnectionInfo()
        async let probe: Void = loadEnvProbe()
        async let ag: Void = loadAgentConfigs()
        async let proj: Void = loadProjectsFromServer()
        _ = await (conn, probe, ag, proj)

        if !hasCompletedOnboarding && projects.isEmpty && connectionState == .connected {
            showingOnboarding = true
        }
    }

    func loadConnectionInfo() async {
        do {
            let (data, response) = try await session.data(from: baseURL.appending(path: "/hud/api/connection"))
            guard let http = response as? HTTPURLResponse, http.statusCode == 200 else { return }
            connectionInfo = try JSONDecoder().decode(ConnectionInfoPayload.self, from: data)
        } catch {
            // 后台加载静默处理
        }
    }

    @discardableResult
    func updatePublicOrigin(_ origin: String) async -> Bool {
        let trimmed = origin.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            errorMessage = "公网入口地址不能为空"
            return false
        }
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/connection/origin"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: ["public_origin": trimmed])
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "更新公网入口失败（HTTP \(code)）")
                return false
            }
            connectionInfo = try JSONDecoder().decode(ConnectionInfoPayload.self, from: data)
            notice = "公网入口已热更新生效"
            return true
        } catch {
            errorMessage = "更新公网入口失败：\(error.localizedDescription)"
            return false
        }
    }

    @discardableResult
    func addOAuthRedirectURI(_ uri: String) async -> Bool {
        let trimmed = uri.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            errorMessage = "请粘贴 Gemini 提供的 Redirect URI"
            return false
        }
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/connection/oauth/redirect-uri"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: ["uri": trimmed])
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "绑定回调失败（HTTP \(code)）")
                return false
            }
            connectionInfo = try JSONDecoder().decode(ConnectionInfoPayload.self, from: data)
            notice = "已热绑定 Gemini 回调地址，无需重启服务"
            return true
        } catch {
            errorMessage = "绑定回调失败：\(error.localizedDescription)"
            return false
        }
    }

    @discardableResult
    func removeOAuthRedirectURI(_ uri: String) async -> Bool {
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/connection/oauth/redirect-uri"))
            request.httpMethod = "DELETE"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: ["uri": uri])
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "解绑回调失败（HTTP \(code)）")
                return false
            }
            connectionInfo = try JSONDecoder().decode(ConnectionInfoPayload.self, from: data)
            notice = "已移除该回调地址"
            return true
        } catch {
            errorMessage = "解绑回调失败：\(error.localizedDescription)"
            return false
        }
    }

    @discardableResult
    func saveToolSettings(
        sshHosts: [String],
        skillsRoots: [String],
        browserHarnessBin: String,
        codexCuBin: String,
        plugins: [PluginConfigItem]
    ) async -> Bool {
        struct Payload: Encodable {
            let sshHosts: [String]
            let skillsRoots: [String]
            let browserHarnessBin: String
            let codexCuBin: String
            let plugins: [PluginConfigItem]

            enum CodingKeys: String, CodingKey {
                case sshHosts = "ssh_hosts"
                case skillsRoots = "skills_roots"
                case browserHarnessBin = "browser_harness_bin"
                case codexCuBin = "codex_cu_bin"
                case plugins
            }
        }
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/connection/tools"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONEncoder().encode(Payload(
                sshHosts: sshHosts,
                skillsRoots: skillsRoots,
                browserHarnessBin: browserHarnessBin,
                codexCuBin: codexCuBin,
                plugins: plugins
            ))
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "保存工具配置失败（HTTP \(code)）")
                return false
            }
            connectionInfo = try JSONDecoder().decode(ConnectionInfoPayload.self, from: data)
            notice = "工具与扩展配置已保存并生效"
            return true
        } catch {
            errorMessage = "保存工具配置失败：\(error.localizedDescription)"
            return false
        }
    }

    // MARK: - 环境探测与 Agent 管理

    func loadEnvProbe() async {
        do {
            let (data, response) = try await session.data(from: baseURL.appending(path: "/hud/api/env/probe"))
            guard let http = response as? HTTPURLResponse, http.statusCode == 200 else { return }
            let payload = try JSONDecoder().decode(EnvProbePayload.self, from: data)
            envTools = payload.tools
            if let p = payload.pool {
                pool = p
            }
        } catch {
            // 静默忽略
        }
    }

    func loadAgentConfigs() async {
        do {
            let (data, response) = try await session.data(from: baseURL.appending(path: "/hud/api/agents"))
            guard let http = response as? HTTPURLResponse, http.statusCode == 200 else { return }
            let payload = try JSONDecoder().decode(AgentsPayload.self, from: data)
            agentConfigs = payload.agents
        } catch {
            // 静默忽略
        }
    }

    @discardableResult
    func saveAgentConfigs(_ agents: [AgentProviderConfig]) async -> Bool {
        guard !isSavingFallback else { return false }
        isSavingFallback = true
        defer { isSavingFallback = false }
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/agents"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONEncoder().encode(AgentsPayload(agents: agents))
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "保存代理配置失败（HTTP \(code)）")
                return false
            }
            let payload = try JSONDecoder().decode(AgentsPayload.self, from: data)
            agentConfigs = payload.agents
            notice = "代理与模型配置已保存并热更新生效"
            return true
        } catch {
            errorMessage = "保存代理配置失败：\(error.localizedDescription)"
            return false
        }
    }

    func testAgent(_ agentID: String) async {
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/agents/test"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: ["agent": agentID])
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "测试代理失败（HTTP \(code)）")
                return
            }
            let result = try JSONDecoder().decode(AgentTestResult.self, from: data)
            agentTestResults[agentID] = result
            notice = "\(agentID): \(result.message)"
        } catch {
            errorMessage = "测试代理失败：\(error.localizedDescription)"
        }
    }

    // MARK: - 项目工作区热管理

    func loadProjectsFromServer() async {
        do {
            let (data, response) = try await session.data(from: baseURL.appending(path: "/hud/api/projects"))
            guard let http = response as? HTTPURLResponse, http.statusCode == 200 else { return }
            let payload = try JSONDecoder().decode(ProjectsPayload.self, from: data)
            defaultProject = payload.defaultProject
            projects = payload.projects
        } catch {
            // 静默忽略
        }
    }

    func pickAndAddProject(setDefault: Bool = false) {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.canCreateDirectories = true
        panel.allowsMultipleSelection = false
        panel.prompt = "添加工作区"
        panel.message = "选择或新建允许 Gemini 与本地代理访问的项目文件夹"
        guard panel.runModal() == .OK, let url = panel.url else { return }
        let path = url.path
        let name = url.lastPathComponent
        Task {
            _ = await upsertProject(id: "", name: name, path: path, setDefault: setDefault || projects.isEmpty)
        }
    }

    @discardableResult
    func upsertProject(id: String = "", name: String, path: String, setDefault: Bool) async -> Bool {
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/projects"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: [
                "id": id,
                "name": name,
                "path": path,
                "set_default": setDefault,
            ])
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "保存项目失败（HTTP \(code)）")
                return false
            }
            let payload = try JSONDecoder().decode(ProjectsPayload.self, from: data)
            defaultProject = payload.defaultProject
            projects = payload.projects
            notice = "已更新工作区：\(name)"
            return true
        } catch {
            errorMessage = "保存项目失败：\(error.localizedDescription)"
            return false
        }
    }

    @discardableResult
    func deleteProject(_ project: ProjectInfo) async -> Bool {
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/projects"))
            request.httpMethod = "DELETE"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: ["id": project.id])
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "移除项目失败（HTTP \(code)）")
                return false
            }
            let payload = try JSONDecoder().decode(ProjectsPayload.self, from: data)
            defaultProject = payload.defaultProject
            projects = payload.projects
            notice = "已移除工作区：\(project.name)"
            return true
        } catch {
            errorMessage = "移除项目失败：\(error.localizedDescription)"
            return false
        }
    }

    // MARK: - 公网 Tunnel 托管（M3）

    func startQuickTunnel() {
        tunnelStatus = "正在启动 Quick Tunnel…"
        do {
            try runtime.startQuickTunnel(
                localURL: "http://127.0.0.1:57100",
                onURLDiscovered: { [weak self] url in
                    Task { @MainActor [weak self] in
                        guard let self else { return }
                        self.tunnelURL = url
                        self.tunnelRunning = true
                        self.tunnelStatus = "Quick Tunnel 运行中"
                        _ = await self.updatePublicOrigin(url)
                    }
                },
                onTerminated: { [weak self] status in
                    Task { @MainActor [weak self] in
                        guard let self else { return }
                        self.tunnelRunning = false
                        self.tunnelStatus = "Tunnel 已停止（exit \(status)）"
                    }
                }
            )
            tunnelRunning = true
        } catch {
            tunnelRunning = false
            tunnelStatus = "未启动"
            errorMessage = error.localizedDescription
        }
    }

    func startNamedTunnel(origin: String, token: String) {
        let cleanOrigin = origin.trimmingCharacters(in: .whitespacesAndNewlines)
        guard cleanOrigin.hasPrefix("https://") else {
            errorMessage = "固定域名必须以 https:// 开头"
            return
        }
        tunnelStatus = "正在启动 Named Tunnel…"
        do {
            try runtime.startNamedTunnel(token: token) { [weak self] status in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    self.tunnelRunning = false
                    self.tunnelStatus = "Tunnel 已停止（exit \(status)）"
                }
            }
            tunnelRunning = true
            tunnelURL = cleanOrigin
            tunnelStatus = "Named Tunnel 运行中"
            Task { _ = await self.updatePublicOrigin(cleanOrigin) }
        } catch {
            tunnelRunning = false
            tunnelStatus = "未启动"
            errorMessage = error.localizedDescription
        }
    }

    func stopTunnel() {
        runtime.stopTunnel()
        tunnelRunning = false
        tunnelStatus = "未启动"
        notice = "已停止内嵌 Tunnel"
    }

    var recommendedGeminiInstructions: String {
        let mcp = connectionInfo?.mcpURL ?? "https://<your-domain>/mcp"
        return """
        我是本机 Mac 的 AgentMesh 用户，主用 MCP 连接器地址为 \(mcp)。
        1. 读代码优先调用 workspace_read 一次性批量执行 repo_map/glob/rg/read/git_status。
        2. 写代码优先用 agent_run 派发给本机 codex / claude，附带 verify_cmd + max_retries 自动验收，并传 include_diff: true 回传精简 diff；多任务有依赖用 id + depends_on；同仓并行写加 worktree: true。
        3. 返回 running 时按 next_action 用 agent_manage wait 等待，不重复派单；失败时严格按 error_code 和 suggested_action 恢复。
        4. 禁止输出或提交任何 token、PAT、OAuth secret、SSH 私钥或密码；删除或不可逆操作前必须先向我确认。
        """
    }

    private func apiErrorText(_ data: Data, fallback: String) -> String {
        let raw = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return raw.isEmpty ? fallback : raw
    }

    // MARK: - 宿主命令 3 级权限中心 API

    func loadHostPolicy() async {
        do {
            let (data, response) = try await session.data(from: baseURL.appending(path: "/hud/api/permissions/policy"))
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "加载权限策略失败（HTTP \(code)）")
                return
            }
            policyPayload = try JSONDecoder().decode(PolicyControlPayload.self, from: data)
        } catch {
            errorMessage = "解析权限策略失败：\(error.localizedDescription)"
        }
    }

    @discardableResult
    func saveHostPolicy(_ policy: HostPolicyConfigModel) async -> Bool {
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/permissions/policy"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONEncoder().encode(policy)
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "保存权限策略失败（HTTP \(code)）")
                return false
            }
            policyPayload = try JSONDecoder().decode(PolicyControlPayload.self, from: data)
            notice = "宿主命令权限策略已保存并热更新生效"
            return true
        } catch {
            errorMessage = "保存权限策略失败：\(error.localizedDescription)"
            return false
        }
    }

    func testHostCommand(_ command: String) async {
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/permissions/test"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: ["command": command])
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                errorMessage = apiErrorText(data, fallback: "试测命令失败（HTTP \(code)）")
                return
            }
            policyTestResult = try JSONDecoder().decode(PolicyTestResult.self, from: data)
        } catch {
            errorMessage = "试测命令失败：\(error.localizedDescription)"
        }
    }
}

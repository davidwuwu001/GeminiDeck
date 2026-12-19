import AppKit
import Foundation
import SwiftUI

private enum AppError: LocalizedError {
    case requestFailed
    case http(Int, String)

    var errorDescription: String? {
        switch self {
        case .requestFailed: return "AgentMesh 请求失败"
        case .http(let code, let detail): return "AgentMesh 返回 HTTP \(code)\(detail.isEmpty ? "" : "：\(detail)")"
        }
    }
}

/// 本机 HUD 只允许回环直连：拒绝代理，拒绝一切 HTTP 跳转，避免 Cookie 被带到其他地址。
private final class LocalOnlySessionDelegate: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
    func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest
    ) async -> URLRequest? {
        nil
    }
}

@MainActor
final class AppModel: ObservableObject {
    @Published var connectionState: ConnectionState = .connecting
    @Published var runs: [RunSnapshot] = []
    @Published var pendingPermissions: [PendingPermission] = []
    @Published var fallbackConfigs: [AgentFallbackConfig] = []
    @Published var isSavingFallback = false
    @Published var liveText: [String: String] = [:]
    @Published var projects: [ProjectInfo] = []
    @Published var defaultProject: String = ""
    @Published var pool: [String: Bool] = [:]
    @Published var oauth = OAuthStats(clients: 0, redirectURIs: 0, activeRefreshTokens: 0)
    @Published var connectionInfo: ConnectionInfoPayload?
    @Published var envTools: [EnvToolStatus] = []
    @Published var agentConfigs: [AgentProviderConfig] = []
    @Published var agentTestResults: [String: AgentTestResult] = [:]
    @Published var policyPayload: PolicyControlPayload?
    @Published var policyTestResult: PolicyTestResult?
    @Published var selectedSection = "overview"
    @Published var selectedRunID: String?
    @Published var showingComposer = false
    @Published var showingOnboarding = false
    @Published var hasCompletedOnboarding: Bool = UserDefaults.standard.bool(forKey: "agentmesh.onboarding.done")
    @Published var managedServerRunning = false
    @Published var tunnelRunning = false
    @Published var tunnelStatus = "未启动"
    @Published var tunnelURL = ""
    @Published var isSubmitting = false
    @Published var cancellingRunIDs: Set<String> = []
    @Published var errorMessage: String?
    @Published var notice: String?
    @Published var passphrase = ""
    @Published var streamLive = false
    @Published var streamLabel = "事件流连接中"
    @Published var lastRefresh: Date?

    let baseURL = URL(string: "http://127.0.0.1:57100")!
    let session: URLSession
    let runtime = RuntimeManager()
    private var refreshTask: Task<Void, Never>?
    private var streamTask: Task<Void, Never>?
    private var debounceTask: Task<Void, Never>?
    private var pendingRequestID: String?
    private var pendingFingerprint: String?
    private var lastAuthAttempt: Date?
    private var didInitialControlPlaneLoad = false

    init() {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpCookieAcceptPolicy = .always
        configuration.httpShouldSetCookies = true
        configuration.connectionProxyDictionary = [:]
        session = URLSession(configuration: configuration, delegate: LocalOnlySessionDelegate(), delegateQueue: nil)
        NotificationCenter.default.addObserver(
            forName: NSApplication.willTerminateNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.runtime.shutdownAll()
            }
        }
        loadProjects()
        refreshNow()
    }

    deinit {
        refreshTask?.cancel()
        streamTask?.cancel()
    }

    func markOnboardingDone() {
        hasCompletedOnboarding = true
        UserDefaults.standard.set(true, forKey: "agentmesh.onboarding.done")
        showingOnboarding = false
    }

    func refreshNow() {
        refreshTask?.cancel()
        refreshTask = Task { [weak self] in
            await self?.authenticateAndRefresh()
            await self?.pollLoop()
        }
        startEventStream()
    }

    var streamDetail: String { streamLive ? "SSE 实时推送" : streamLabel }

    var lastRefreshText: String {
        guard let lastRefresh else { return "尚未刷新" }
        return RunSnapshot.timeFormatter.string(from: lastRefresh)
    }

    // MARK: - 认证与轮询

    func authenticateAndRefresh() async {
        DesktopNotifier.ensureAuthorized()
        connectionState = .connecting
        let startedEmbedded = await runtime.startEmbeddedServerIfNeeded(healthURL: baseURL.appending(path: "/healthz"))
        managedServerRunning = runtime.isManagingServer || startedEmbedded
        let secretURL = FileManager.default.homeDirectoryForCurrentUser
            .appending(path: ".local/state/agentmesh/auth-secret.json")
        if let data = try? Data(contentsOf: secretURL),
           let secret = try? JSONDecoder().decode(LocalSecret.self, from: data) {
            await authenticate(with: secret.adminPassphrase)
            if connectionState == .connected && !didInitialControlPlaneLoad {
                didInitialControlPlaneLoad = true
                await refreshControlPlane()
            }
            return
        }
        if let saved = KeychainStore.load(), !saved.isEmpty {
            await authenticate(with: saved)
            if connectionState == .connected && !didInitialControlPlaneLoad {
                didInitialControlPlaneLoad = true
                await refreshControlPlane()
            }
            return
        }
        connectionState = .needsPermission
    }

    func authenticateWithEnteredPassphrase() {
        let value = passphrase
        guard !value.isEmpty else { return }
        Task {
            await authenticate(with: value)
            if connectionState == .connected {
                KeychainStore.save(value)
                passphrase = ""
            }
        }
    }

    private func authenticate(with value: String) async {
        lastAuthAttempt = Date()
        connectionState = .connecting

        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/login"))
            request.httpMethod = "POST"
            request.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
            request.httpBody = "passphrase=\(formEncode(value))".data(using: .utf8)
            let (_, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse, (200..<400).contains(http.statusCode) else {
                connectionState = .failed("本机授权口令无效")
                return
            }
            await refreshDashboard()
        } catch {
            connectionState = .failed("本机授权失败：\(error.localizedDescription)")
        }
    }

    /// 轮询只作为 SSE 的兜底：实时流在线时放慢到 10 秒，失败时按 2s→30s 指数退避。
    private func pollLoop() async {
        var failures = 0
        while !Task.isCancelled {
            let ok = await refreshDashboard()
            failures = ok ? 0 : failures + 1
            let delay: Double = ok ? (streamLive ? 10 : 2) : min(30, pow(2, Double(min(failures, 5))))
            try? await Task.sleep(for: .seconds(delay))
        }
    }

    @discardableResult
    func refreshDashboard() async -> Bool {
        do {
            let (data, response) = try await session.data(from: baseURL.appending(path: "/hud/api/runs"))
            guard let http = response as? HTTPURLResponse else { return false }
            guard http.statusCode == 200 else {
                if http.statusCode == 401 {
                    connectionState = .needsPermission
                    reauthenticateIfPossible()
                } else {
                    connectionState = .failed("服务返回 HTTP \(http.statusCode)，正在重试")
                }
                return false
            }
            let payload = try JSONDecoder().decode(DashboardPayload.self, from: data)
            runs = payload.runs
            pool = payload.pool
            oauth = payload.oauth
            pendingPermissions = payload.permissions ?? []
            connectionState = .connected
            lastRefresh = Date()
            if fallbackConfigs.isEmpty {
                Task { await loadFallbackConfigs() }
            }
            return true
        } catch {
            if connectionState == .connected || connectionState == .connecting {
                connectionState = .failed("连接中断，正在重试")
            }
            return false
        }
    }

    private func reauthenticateIfPossible() {
        guard let last = lastAuthAttempt, Date().timeIntervalSince(last) > 5 else { return }
        Task { await authenticateAndRefresh() }
    }

    // MARK: - 实时事件流

    private func startEventStream() {
        guard streamTask == nil else { return }
        streamTask = Task { [weak self] in
            await self?.runEventStream()
        }
    }

    private func runEventStream() async {
        var failures = 0
        while !Task.isCancelled {
            guard connectionState == .connected else {
                streamLive = false
                streamLabel = "等待授权后连接"
                try? await Task.sleep(for: .seconds(2))
                continue
            }
            do {
                var request = URLRequest(url: baseURL.appending(path: "/hud/events"))
                request.setValue("text/event-stream", forHTTPHeaderField: "Accept")
                request.timeoutInterval = 90
                let (bytes, response) = try await session.bytes(for: request)
                guard let http = response as? HTTPURLResponse else { throw AppError.requestFailed }
                guard http.statusCode == 200 else { throw AppError.http(http.statusCode, "") }
                streamLive = true
                streamLabel = "实时在线"
                failures = 0
                var line = Data()
                for try await byte in bytes {
                    if byte == 0x0A {
                        handleStreamLine(line)
                        line.removeAll(keepingCapacity: true)
                    } else {
                        line.append(byte)
                    }
                }
            } catch is CancellationError {
                return
            } catch {
                // 断线由退避重连处理，不输出可能含敏感信息的响应内容。
            }
            streamLive = false
            failures += 1
            let delay = min(30, pow(2, Double(min(failures, 5))))
            streamLabel = String(format: "事件流断开，%.0f 秒后重连", delay)
            try? await Task.sleep(for: .seconds(delay))
        }
    }

    private func handleStreamLine(_ data: Data) {
        guard let line = String(data: data, encoding: .utf8) else { return }
        let trimmed = line.trimmingCharacters(in: .whitespaces)
        guard trimmed.hasPrefix("data:") else { return }
        let payload = String(trimmed.dropFirst(5)).trimmingCharacters(in: .whitespaces)
        guard let json = payload.data(using: .utf8),
              let update = try? JSONDecoder().decode(HUDUpdate.self, from: json) else { return }
        if update.type == "permission_request" {
            DesktopNotifier.post(title: "AgentMesh 需要操作审批", body: update.text ?? "子代理请求执行需要确认的操作")
        } else if update.type == "run_finished", let status = update.status {
            let label = status == "completed" ? "任务已完成" : "任务结束（\(status)）"
            DesktopNotifier.post(title: "AgentMesh \(label)", body: update.runID ?? "")
        }
        if let runID = update.runID, let text = update.text, !text.isEmpty {
            let piece = update.kind == "message" ? text : "\n[\(update.kind ?? update.type)] \(text)"
            let merged = (liveText[runID] ?? "") + piece
            liveText[runID] = String(merged.suffix(4000))
        }
        scheduleRefresh()
    }

    private func scheduleRefresh() {
        guard debounceTask == nil else { return }
        debounceTask = Task {
            try? await Task.sleep(for: .milliseconds(300))
            debounceTask = nil
            await refreshDashboard()
        }
    }

    // MARK: - 派发与取消

    func startTask(agent: String, project: String, instruction: String, mode: String) {
        guard !isSubmitting else { return }
        let fingerprint = "\(agent)|\(project)|\(mode)|\(instruction)"
        let requestID: String
        if let pending = pendingRequestID, pendingFingerprint == fingerprint {
            requestID = pending
        } else {
            requestID = UUID().uuidString.lowercased()
        }
        pendingRequestID = requestID
        pendingFingerprint = fingerprint
        isSubmitting = true

        Task {
            do {
                let body = TaskRequest(
                    requestID: requestID,
                    asyncMode: true,
                    tasks: [AgentTask(agent: agent, project: project, instruction: instruction, mode: mode)],
                    waitSecs: nil
                )
                var request = URLRequest(url: baseURL.appending(path: "/hud/api/run"))
                request.httpMethod = "POST"
                request.setValue("application/json", forHTTPHeaderField: "Content-Type")
                request.httpBody = try JSONEncoder().encode(body)
                let (data, response) = try await session.data(for: request)
                guard let http = response as? HTTPURLResponse else { throw AppError.requestFailed }
                guard http.statusCode == 200 else {
                    throw AppError.http(http.statusCode, errorDetail(data))
                }
                let result = try JSONDecoder().decode(RunResponse.self, from: data)
                pendingRequestID = nil
                pendingFingerprint = nil
                showingComposer = false
                selectedSection = "runs"
                selectedRunID = result.runs.first?.runID
                notice = "已提交 \(result.runs.count) 个任务，执行状态会实时更新。"
                await refreshDashboard()
            } catch {
                errorMessage = error.localizedDescription
            }
            isSubmitting = false
        }
    }

    func cancel(_ run: RunSnapshot) {
        guard !cancellingRunIDs.contains(run.runID) else { return }
        cancellingRunIDs.insert(run.runID)
        Task {
            do {
                var request = URLRequest(url: baseURL.appending(path: "/hud/api/cancel"))
                request.httpMethod = "POST"
                request.setValue("application/json", forHTTPHeaderField: "Content-Type")
                request.httpBody = try JSONEncoder().encode(["run_id": run.runID])
                let (data, response) = try await session.data(for: request)
                guard let http = response as? HTTPURLResponse, http.statusCode == 200 else {
                    throw AppError.http((response as? HTTPURLResponse)?.statusCode ?? 0, errorDetail(data))
                }
                let receipt = try JSONDecoder().decode(CancelReceipt.self, from: data)
                if receipt.cancelled {
                    notice = "已向 \(run.runID) 发送中断，等待代理确认。"
                } else {
                    errorMessage = "任务已结束或不存在，未执行中断。"
                }
                await refreshDashboard()
            } catch {
                errorMessage = error.localizedDescription
            }
            cancellingRunIDs.remove(run.runID)
        }
    }

    private func errorDetail(_ data: Data) -> String {
        guard let text = String(data: data, encoding: .utf8)?
            .trimmingCharacters(in: .whitespacesAndNewlines), !text.isEmpty,
            !text.hasPrefix("{") else { return "" }
        return String(text.prefix(200))
    }

    func decidePermission(_ id: String, allow: Bool) {
        Task {
            do {
                var request = URLRequest(url: baseURL.appending(path: "/hud/api/permissions/decide"))
                request.httpMethod = "POST"
                request.setValue("application/json", forHTTPHeaderField: "Content-Type")
                request.httpBody = try JSONSerialization.data(withJSONObject: ["id": id, "allow": allow])
                let (data, response) = try await session.data(for: request)
                let code = (response as? HTTPURLResponse)?.statusCode ?? 0
                guard code == 200 else {
                    let msg = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines)
                    errorMessage = msg?.isEmpty == false ? msg : "审批失败（HTTP \(code)）"
                    return
                }
                pendingPermissions.removeAll { $0.id == id }
                notice = allow ? "已允许本次操作" : "已拒绝本次操作"
                await refreshDashboard()
            } catch {
                errorMessage = "审批请求失败：\(error.localizedDescription)"
            }
        }
    }

    func mergeWorktree(_ run: RunSnapshot, dryRun: Bool, squash: Bool, cleanup: Bool) {
        Task {
            do {
                var request = URLRequest(url: baseURL.appending(path: "/hud/api/merge"))
                request.httpMethod = "POST"
                request.setValue("application/json", forHTTPHeaderField: "Content-Type")
                request.httpBody = try JSONSerialization.data(withJSONObject: [
                    "run_id": run.runID,
                    "dry_run": dryRun,
                    "squash": squash,
                    "cleanup": cleanup,
                ])
                let (data, response) = try await session.data(for: request)
                let code = (response as? HTTPURLResponse)?.statusCode ?? 0
                guard code == 200 else {
                    let msg = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines)
                    errorMessage = msg?.isEmpty == false ? msg : "合并失败（HTTP \(code)）"
                    return
                }
                let receipt = try JSONDecoder().decode(MergeReceipt.self, from: data)
                notice = receipt.summary
                await refreshDashboard()
            } catch {
                errorMessage = "Worktree 合并失败：\(error.localizedDescription)"
            }
        }
    }

    func cleanupWorktree(_ run: RunSnapshot) {
        Task {
            do {
                var request = URLRequest(url: baseURL.appending(path: "/hud/api/cleanup"))
                request.httpMethod = "POST"
                request.setValue("application/json", forHTTPHeaderField: "Content-Type")
                request.httpBody = try JSONSerialization.data(withJSONObject: ["run_id": run.runID])
                let (data, response) = try await session.data(for: request)
                let code = (response as? HTTPURLResponse)?.statusCode ?? 0
                guard code == 200 else {
                    let msg = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines)
                    errorMessage = msg?.isEmpty == false ? msg : "清理失败（HTTP \(code)）"
                    return
                }
                notice = "已清理 Worktree：\(run.worktreeBranch ?? run.runID)"
                await refreshDashboard()
            } catch {
                errorMessage = "Worktree 清理失败：\(error.localizedDescription)"
            }
        }
    }

    func loadFallbackConfigs() async {
        do {
            let (data, response) = try await session.data(from: baseURL.appending(path: "/hud/api/fallback"))
            guard let http = response as? HTTPURLResponse, http.statusCode == 200 else { return }
            let payload = try JSONDecoder().decode(FallbackConfigPayload.self, from: data)
            fallbackConfigs = payload.agents
        } catch {
            // 静默忽略后台刷新失败，由界面手动重试提示
        }
    }

    @discardableResult
    func saveFallbackConfigs(_ agents: [AgentFallbackConfig]) async -> Bool {
        guard !isSavingFallback else { return false }
        isSavingFallback = true
        defer { isSavingFallback = false }
        do {
            var request = URLRequest(url: baseURL.appending(path: "/hud/api/fallback"))
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONEncoder().encode(FallbackConfigPayload(agents: agents))
            let (data, response) = try await session.data(for: request)
            let code = (response as? HTTPURLResponse)?.statusCode ?? 0
            guard code == 200 else {
                let msg = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines)
                errorMessage = msg?.isEmpty == false ? msg : "保存模型兜底配置失败（HTTP \(code)）"
                return false
            }
            let payload = try JSONDecoder().decode(FallbackConfigPayload.self, from: data)
            fallbackConfigs = payload.agents
            notice = "模型兜底策略已保存并热更新生效"
            return true
        } catch {
            errorMessage = "保存模型兜底配置失败：\(error.localizedDescription)"
            return false
        }
    }

    func copyDiagnostics() {
        let lines = [
            "服务: \(connectionState.label)",
            "事件流: \(streamDetail)",
            "最近刷新: \(lastRefreshText)",
            "地址: 127.0.0.1:57100 · 直连 · 已禁用代理与跳转 · Cookie 仅内存",
            "Codex ACP: \(pool["codex"] == true ? "在线" : "未预热")",
            "Claude Code ACP: \(pool["claude"] == true ? "在线" : "未预热")",
            "OAuth: \(oauth.clients) 个客户端 · \(oauth.activeRefreshTokens) 个刷新令牌",
            "项目: \(projects.count) 个 · 任务: \(runs.count) 个",
        ]
        copy(lines.joined(separator: "\n"))
    }

    func copy(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }

    private func loadProjects() {
        let url = FileManager.default.homeDirectoryForCurrentUser
            .appending(path: ".config/agentmesh/config.json")
        guard let data = try? Data(contentsOf: url),
              let config = try? JSONDecoder().decode(LocalConfig.self, from: data) else { return }
        projects = config.projects
    }

    private func formEncode(_ value: String) -> String {
        var allowed = CharacterSet.alphanumerics
        allowed.insert(charactersIn: "-._~")
        return value.addingPercentEncoding(withAllowedCharacters: allowed) ?? ""
    }
}

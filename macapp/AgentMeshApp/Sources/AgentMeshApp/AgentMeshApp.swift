import AppKit
import Foundation
import SwiftUI

@main
struct AgentMeshApp: App {
    @StateObject private var model = AppModel()

    var body: some Scene {
        WindowGroup("AgentMesh", id: "main") {
            ContentView()
                .environmentObject(model)
                .frame(minWidth: 1060, minHeight: 720)
        }
        .commands {
            CommandGroup(after: .newItem) {
                Button("刷新状态") { model.refreshNow() }
                    .keyboardShortcut("r", modifiers: [.command])
            }
        }

        MenuBarExtra {
            MenuBarStatusView()
                .environmentObject(model)
        } label: {
            let active = model.runs.filter(\.active).count
            let perms = model.pendingPermissions.count
            if perms > 0 {
                Label("\(perms)", systemImage: "hand.raised.fill")
            } else if active > 0 {
                Label("\(active)", systemImage: "bolt.horizontal.circle.fill")
            } else {
                Image(systemName: "network")
            }
        }
        .menuBarExtraStyle(.window)
    }
}

struct ProjectInfo: Identifiable, Decodable {
    let id: String
    let name: String
    let path: String
}

struct ChangedFile: Decodable {
    let path: String
    let added: Int
    let removed: Int
}

struct RunSnapshot: Identifiable, Decodable {
    let runID: String
    let agent: String
    let project: String
    let status: String
    let elapsedMS: Int64
    let summary: String?
    let liveActivity: String?
    let error: String?
    let changedFiles: [ChangedFile]?
    let instruction: String?
    let engine: String?
    let mode: String?
    let model: String?
    let startedAt: String?
    let sessionID: String?
    let worktreeBranch: String?
    let changeScope: String?
    let changeWarning: String?
    let verify: VerifyInfo?
    let timings: TimingInfo?
    let fallbackHistory: [String]?

    var id: String { runID }
    var active: Bool { status == "running" || status == "starting" }
    var failed: Bool { ["failed", "cancelled", "timed_out", "interrupted"].contains(status) }

    var statusLabel: String {
        switch status {
        case "starting": return "启动中"
        case "running": return "执行中"
        case "completed": return "已完成"
        case "failed": return "失败"
        case "cancelled": return "已中断"
        case "timed_out": return "已超时"
        case "interrupted": return "服务重启中断"
        default: return status
        }
    }

    var elapsedText: String {
        let seconds = Double(elapsedMS) / 1000
        if seconds < 60 { return String(format: "%.1fs", seconds) }
        return String(format: "%.0fm %.0fs", seconds / 60, seconds.truncatingRemainder(dividingBy: 60))
    }

    var startedTimeText: String? {
        guard let startedAt, let date = ISO8601DateFormatter().date(from: startedAt) else { return nil }
        return Self.timeFormatter.string(from: date)
    }

    static let timeFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateFormat = "HH:mm:ss"
        return formatter
    }()

    enum CodingKeys: String, CodingKey {
        case runID = "run_id"
        case agent, project, status
        case elapsedMS = "elapsed_ms"
        case summary, liveActivity = "live_activity", error
        case changedFiles = "changed_files"
        case instruction, engine, mode, model
        case startedAt = "started_at"
        case sessionID = "session_id"
        case worktreeBranch = "worktree_branch"
        case changeScope = "change_scope"
        case changeWarning = "change_warning"
        case verify, timings
        case fallbackHistory = "fallback_history"
    }
}

struct RunResponse: Decodable {
    let runs: [RunSnapshot]
    let hudURL: String?

    enum CodingKeys: String, CodingKey {
        case runs
        case hudURL = "hud_url"
    }
}

struct CancelReceipt: Decodable {
    let cancelled: Bool
}

struct HUDUpdate: Decodable {
    let type: String
    let runID: String?
    let status: String?
    let kind: String?
    let text: String?

    enum CodingKeys: String, CodingKey {
        case type, status, kind, text
        case runID = "run_id"
    }
}

struct OAuthStats: Decodable {
    let clients: Int
    let redirectURIs: Int
    let activeRefreshTokens: Int

    enum CodingKeys: String, CodingKey {
        case clients
        case redirectURIs = "redirect_uris"
        case activeRefreshTokens = "active_refresh_tokens"
    }
}

struct DashboardPayload: Decodable {
    let runs: [RunSnapshot]
    let pool: [String: Bool]
    let oauth: OAuthStats
    let permissions: [PendingPermission]?
}

struct LocalSecret: Decodable {
    let adminPassphrase: String

    enum CodingKeys: String, CodingKey {
        case adminPassphrase = "admin_passphrase"
    }
}

struct LocalConfig: Decodable {
    let projects: [ProjectInfo]
}

struct AgentTask: Encodable {
    let agent: String
    let project: String
    let instruction: String
    let mode: String
}

struct TaskRequest: Encodable {
    let requestID: String
    let asyncMode: Bool
    let tasks: [AgentTask]
    let waitSecs: Int?

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case asyncMode = "async"
        case tasks
        case waitSecs = "wait_secs"
    }
}

enum ConnectionState: Equatable {
    case connecting
    case connected
    case needsPermission
    case failed(String)

    var label: String {
        switch self {
        case .connecting: return "连接中"
        case .connected: return "AgentMesh 在线"
        case .needsPermission: return "需要权限"
        case .failed(let reason): return reason
        }
    }

    var color: Color {
        switch self {
        case .connecting, .needsPermission: return .orange
        case .connected: return .green
        case .failed: return .red
        }
    }
}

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
    @Published var pool: [String: Bool] = [:]
    @Published var oauth = OAuthStats(clients: 0, redirectURIs: 0, activeRefreshTokens: 0)
    @Published var selectedSection = "overview"
    @Published var selectedRunID: String?
    @Published var showingComposer = false
    @Published var isSubmitting = false
    @Published var cancellingRunIDs: Set<String> = []
    @Published var errorMessage: String?
    @Published var notice: String?
    @Published var passphrase = ""
    @Published var streamLive = false
    @Published var streamLabel = "事件流连接中"
    @Published var lastRefresh: Date?

    private let baseURL = URL(string: "http://127.0.0.1:57100")!
    private let session: URLSession
    private var refreshTask: Task<Void, Never>?
    private var streamTask: Task<Void, Never>?
    private var debounceTask: Task<Void, Never>?
    private var pendingRequestID: String?
    private var pendingFingerprint: String?
    private var lastAuthAttempt: Date?

    init() {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpCookieAcceptPolicy = .always
        configuration.httpShouldSetCookies = true
        configuration.connectionProxyDictionary = [:]
        session = URLSession(configuration: configuration, delegate: LocalOnlySessionDelegate(), delegateQueue: nil)
        loadProjects()
        refreshNow()
    }

    deinit {
        refreshTask?.cancel()
        streamTask?.cancel()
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
        let secretURL = FileManager.default.homeDirectoryForCurrentUser
            .appending(path: ".local/state/agentmesh/auth-secret.json")
        if let data = try? Data(contentsOf: secretURL),
           let secret = try? JSONDecoder().decode(LocalSecret.self, from: data) {
            await authenticate(with: secret.adminPassphrase)
            return
        }
        if let saved = KeychainStore.load(), !saved.isEmpty {
            await authenticate(with: saved)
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

struct ContentView: View {
    @EnvironmentObject private var model: AppModel

    var body: some View {
        NavigationSplitView {
            Sidebar()
        } detail: {
            ZStack(alignment: .top) {
                Color.appBackground.ignoresSafeArea()
                Group {
                    switch model.selectedSection {
                    case "runs": RunsView()
                    case "projects": ProjectsView()
                    case "fallback": FallbackSettingsView()
                    case "diagnostics": DiagnosticsView()
                    default: OverviewView()
                    }
                }
                .padding(28)
                .disabled(model.connectionState == .needsPermission)
                if model.connectionState == .needsPermission {
                    PermissionCard()
                        .padding(28)
                }
                VStack(spacing: 8) {
                    ApprovalBannerStack()
                    if let notice = model.notice {
                        NoticeBanner(text: notice) { model.notice = nil }
                            .padding(.top, 8)
                            .transition(.move(edge: .top).combined(with: .opacity))
                    }
                }
            }
            .animation(.easeOut(duration: 0.2), value: model.notice)
            .toolbar {
                ToolbarItemGroup {
                    if model.connectionState == .connected {
                        StreamPill()
                    }
                    ConnectionPill()
                    Button {
                        model.showingComposer = true
                    } label: {
                        Label("派发任务", systemImage: "plus")
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(.appAccent)
                    .disabled(model.connectionState != .connected || model.isSubmitting)
                }
            }
            .sheet(isPresented: $model.showingComposer) { TaskComposer() }
        }
        .preferredColorScheme(.dark)
        .alert("请求失败", isPresented: Binding(
            get: { model.errorMessage != nil },
            set: { if !$0 { model.errorMessage = nil } }
        )) {
            Button("好") { model.errorMessage = nil }
        } message: {
            Text(model.errorMessage ?? "")
        }
    }
}

struct Sidebar: View {
    @EnvironmentObject private var model: AppModel
    @State private var hoveredID: String?
    private let items = [
        ("overview", "总览", "square.grid.2x2"),
        ("runs", "运行队列", "bolt.horizontal.circle"),
        ("projects", "项目", "folder"),
        ("fallback", "模型兜底", "arrow.triangle.branch"),
        ("diagnostics", "诊断", "waveform.path.ecg")
    ]

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 12) {
                BrandMark(size: 38)
                VStack(alignment: .leading, spacing: 2) {
                    Text("AgentMesh").font(.system(size: 17, weight: .semibold, design: .rounded))
                    Text("Mac control plane").font(.caption).foregroundStyle(.secondary)
                }
            }
            .padding(.bottom, 34)

            Text("工作台").font(.caption.weight(.semibold)).foregroundStyle(.secondary).padding(.bottom, 10)
            ForEach(items, id: \.0) { item in
                let isSelected = model.selectedSection == item.0
                let isHovered = hoveredID == item.0
                Button {
                    withAnimation(.easeOut(duration: 0.18)) { model.selectedSection = item.0 }
                } label: {
                    Label(item.1, systemImage: item.2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.vertical, 10).padding(.horizontal, 12)
                        .background(
                            RoundedRectangle(cornerRadius: 9)
                                .fill(isSelected ? Color.white.opacity(0.1) : (isHovered ? Color.white.opacity(0.05) : Color.clear))
                        )
                        .contentShape(RoundedRectangle(cornerRadius: 9))
                }
                .buttonStyle(.plain)
                .contentShape(RoundedRectangle(cornerRadius: 9))
                .foregroundStyle(isSelected ? .white : (isHovered ? .white.opacity(0.9) : .secondary))
                .onHover { hovering in
                    if hovering {
                        hoveredID = item.0
                    } else if hoveredID == item.0 {
                        hoveredID = nil
                    }
                }
            }

            Spacer()
            VStack(alignment: .leading, spacing: 8) {
                Text("本机服务").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                HStack(spacing: 8) {
                    Circle().fill(model.connectionState.color).frame(width: 8, height: 8)
                    Text(model.connectionState.label).font(.caption).lineLimit(2)
                }
                Text("127.0.0.1:57100 · 直连").font(.caption2.monospaced()).foregroundStyle(.tertiary)
                Text("最近刷新 \(model.lastRefreshText)").font(.caption2).foregroundStyle(.tertiary)
            }
        }
        .padding(22)
        .frame(minWidth: 215, maxWidth: 235)
        .background(Color.sidebarBackground)
    }
}

/// 品牌图标：优先使用打包进 App 的 AppIcon.icns，资源缺失时回退到 SF Symbol。
struct BrandMark: View {
    let size: CGFloat

    private var iconImage: NSImage? {
        if let url = Bundle.main.url(forResource: "AppIcon", withExtension: "icns"),
           let image = NSImage(contentsOf: url) {
            return image
        }
        if let url = Bundle.main.url(forResource: "AppIcon", withExtension: "png"),
           let image = NSImage(contentsOf: url) {
            return image
        }
        // 直接 `swift run` 时资源不在 Bundle 内，按源码目录回退查找。
        let candidate = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .appending(path: "assets/AppIcon-1024.png")
        return NSImage(contentsOfFile: candidate.path)
    }

    var body: some View {
        Group {
            if let image = iconImage {
                Image(nsImage: image)
                    .resizable()
                    .interpolation(.high)
                    .scaledToFit()
            } else {
                ZStack {
                    RoundedRectangle(cornerRadius: size * 0.28).fill(Color.appAccent)
                    Image(systemName: "point.3.connected.trianglepath.dotted")
                        .font(.system(size: size * 0.5, weight: .bold))
                        .foregroundStyle(.black.opacity(0.75))
                }
            }
        }
        .frame(width: size, height: size)
    }
}

struct ConnectionPill: View {
    @EnvironmentObject private var model: AppModel
    var body: some View {
        HStack(spacing: 7) {
            Circle().fill(model.connectionState.color).frame(width: 7, height: 7)
            Text(model.connectionState.label).font(.caption.weight(.medium)).lineLimit(1)
        }
        .padding(.horizontal, 11).padding(.vertical, 7)
        .background(Color.white.opacity(0.07)).clipShape(Capsule())
        .help("连接中断时会自动按 2–30 秒退避重试")
    }
}

struct StreamPill: View {
    @EnvironmentObject private var model: AppModel
    var body: some View {
        HStack(spacing: 7) {
            Image(systemName: model.streamLive ? "dot.radiowaves.left.and.right" : "antenna.radiowaves.left.and.right.slash")
                .font(.caption)
            Text(model.streamDetail).font(.caption.weight(.medium)).lineLimit(1)
        }
        .foregroundStyle(model.streamLive ? .green : .orange)
        .padding(.horizontal, 11).padding(.vertical, 7)
        .background(Color.white.opacity(0.07)).clipShape(Capsule())
    }
}

struct NoticeBanner: View {
    let text: String
    let onClose: () -> Void
    var body: some View {
        HStack(spacing: 10) {
            Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
            Text(text).font(.subheadline)
            Spacer()
            Button(action: onClose) { Image(systemName: "xmark") }
                .buttonStyle(.plain).foregroundStyle(.secondary)
        }
        .padding(.horizontal, 14).padding(.vertical, 10)
        .background(Color.cardBackground)
        .clipShape(RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.white.opacity(0.1)))
        .frame(maxWidth: 520)
        .shadow(radius: 12, y: 6)
    }
}

struct PermissionCard: View {
    @EnvironmentObject private var model: AppModel

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Label("连接本机 AgentMesh", systemImage: "lock.shield")
                .font(.title3.weight(.semibold))
            Text("App 没有可用的本机会话。输入一次授权口令即可建立 HUD 会话，口令与 Cookie 只保留在本次 App 运行的内存中。")
                .font(.subheadline)
                .foregroundStyle(.secondary)
            HStack(spacing: 10) {
                SecureField("am_pass_...", text: $model.passphrase)
                    .textFieldStyle(.roundedBorder)
                    .onSubmit { model.authenticateWithEnteredPassphrase() }
                Button("连接") { model.authenticateWithEnteredPassphrase() }
                    .buttonStyle(.borderedProminent)
                    .tint(.appAccent)
                    .disabled(model.passphrase.isEmpty || model.connectionState == .connecting)
            }
            Text("仅连接 127.0.0.1，不使用代理，不跟随跳转。")
                .font(.caption).foregroundStyle(.tertiary)
        }
        .padding(20)
        .frame(maxWidth: 620, alignment: .leading)
        .background(Color.cardBackground)
        .clipShape(RoundedRectangle(cornerRadius: 16))
        .overlay(RoundedRectangle(cornerRadius: 16).stroke(Color.orange.opacity(0.35)))
    }
}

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

struct ProjectsView: View {
    @EnvironmentObject private var model: AppModel
    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            PageTitle(title: "项目", subtitle: "AgentMesh 当前允许访问的工作区")
            ScrollView {
                LazyVStack(spacing: 10) {
                    ForEach(model.projects) { project in
                        HStack(spacing: 14) {
                            Image(systemName: "folder.fill").foregroundStyle(Color.appAccent)
                            VStack(alignment: .leading, spacing: 4) {
                                Text(project.name).font(.headline)
                                Text(project.path).font(.caption.monospaced()).foregroundStyle(.secondary).textSelection(.enabled)
                            }
                            Spacer()
                            Text(project.id).font(.caption.monospaced()).foregroundStyle(.tertiary).textSelection(.enabled)
                        }
                        .padding(16).background(Color.cardBackground).clipShape(RoundedRectangle(cornerRadius: 14))
                    }
                    if model.projects.isEmpty {
                        EmptyState(icon: "folder", title: "没有登记项目", detail: "请在 ~/.config/agentmesh/config.json 中登记工作区。")
                    }
                }
            }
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
                Button { model.copyDiagnostics() } label: {
                    Label("复制诊断", systemImage: "doc.on.doc")
                }
                .help("复制非敏感诊断信息，不含口令与 Cookie")
            }
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    DiagnosticRow(title: "AgentMesh 服务", value: model.connectionState.label, ok: model.connectionState == .connected)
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

struct SectionHeader: View {
    let title: String
    let action: String
    let onTap: () -> Void
    var body: some View {
        HStack {
            Text(title).font(.title2.weight(.semibold))
            Spacer()
            Button(action, action: onTap).buttonStyle(.link)
        }
    }
}

struct PageTitle: View {
    let title: String
    let subtitle: String
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(title).font(.system(size: 28, weight: .bold, design: .rounded))
            Text(subtitle).font(.subheadline).foregroundStyle(.secondary)
        }
    }
}

struct EmptyState: View {
    let icon: String
    let title: String
    let detail: String
    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: icon).font(.system(size: 32)).foregroundStyle(Color.appAccent)
            Text(title).font(.headline)
            Text(detail).font(.subheadline).foregroundStyle(.secondary).multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity).padding(40)
        .background(Color.cardBackground).clipShape(RoundedRectangle(cornerRadius: 16))
    }
}

extension RunSnapshot {
    var statusColor: Color {
        switch status {
        case "completed": return .green
        case "running", "starting": return .orange
        case "failed", "cancelled", "timed_out", "interrupted": return .red
        default: return .gray
        }
    }
}

extension Color {
    static let appBackground = Color(red: 0.055, green: 0.065, blue: 0.09)
    static let sidebarBackground = Color(red: 0.075, green: 0.085, blue: 0.115)
    static let cardBackground = Color.white.opacity(0.065)
    static let appAccent = Color(red: 0.68, green: 0.89, blue: 0.68)
    static let appBlue = Color(red: 0.55, green: 0.72, blue: 0.98)
}

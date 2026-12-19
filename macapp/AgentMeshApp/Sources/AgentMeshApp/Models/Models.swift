import Foundation
import SwiftUI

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

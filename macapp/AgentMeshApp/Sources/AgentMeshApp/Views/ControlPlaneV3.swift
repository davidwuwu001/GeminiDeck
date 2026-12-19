import AppKit
import Foundation
import Security
import SwiftUI
import UserNotifications

// MARK: - V3 数据模型（权限审批 / Verify / Timings / Worktree Merge）

struct PendingPermission: Identifiable, Decodable {
    let id: String
    let sessionID: String?
    let runID: String?
    let agent: String
    let title: String

    enum CodingKeys: String, CodingKey {
        case id, agent, title
        case sessionID = "session_id"
        case runID = "run_id"
    }
}

struct VerifyInfo: Decodable {
    let command: String
    let passed: Bool
    let exitCode: Int
    let durationMS: Int64
    let output: String?
    let attempts: Int

    enum CodingKeys: String, CodingKey {
        case command, passed, output, attempts
        case exitCode = "exit_code"
        case durationMS = "duration_ms"
    }
}

struct TimingInfo: Decodable {
    let queueMS: Int64?
    let worktreeMS: Int64?
    let acpAcquireMS: Int64?
    let ttftMS: Int64?
    let execMS: Int64?
    let verifyMS: Int64?
    let diffMS: Int64?

    enum CodingKeys: String, CodingKey {
        case queueMS = "queue_ms"
        case worktreeMS = "worktree_ms"
        case acpAcquireMS = "acp_acquire_ms"
        case ttftMS = "ttft_ms"
        case execMS = "exec_ms"
        case verifyMS = "verify_ms"
        case diffMS = "diff_ms"
    }

    var summaryLine: String {
        var parts: [String] = []
        if let v = worktreeMS, v > 0 { parts.append("wt \(v)ms") }
        if let v = acpAcquireMS, v > 0 { parts.append("acp \(v)ms") }
        if let v = ttftMS, v > 0 { parts.append("ttft \(v)ms") }
        if let v = execMS, v > 0 { parts.append("exec \(v)ms") }
        if let v = verifyMS, v > 0 { parts.append("verify \(v)ms") }
        if let v = diffMS, v > 0 { parts.append("diff \(v)ms") }
        return parts.joined(separator: " · ")
    }
}

struct MergeReceipt: Decodable {
    let runID: String
    let branch: String?
    let merged: Bool
    let dryRun: Bool
    let conflicts: [String]?
    let summary: String
    let cleaned: Bool?
    let commit: String?

    enum CodingKeys: String, CodingKey {
        case branch, merged, conflicts, summary, cleaned, commit
        case runID = "run_id"
        case dryRun = "dry_run"
    }
}

// MARK: - Keychain 持久化（可选保存本机授权口令）

enum KeychainStore {
    private static let service = "dev.agentmesh.console"
    private static let legacyService = "com.zhuanz.agentmesh.console"
    private static let account = "admin_passphrase"

    static func save(_ value: String) {
        guard let data = value.data(using: .utf8) else { return }
        delete()
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
        ]
        SecItemAdd(query as CFDictionary, nil)
    }

    static func load() -> String? {
        if let value = load(service: service) {
            return value
        }
        return load(service: legacyService)
    }

    private static func load(service target: String) -> String? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: target,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess, let data = item as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    static func delete() {
        for target in [service, legacyService] {
            let query: [String: Any] = [
                kSecClass as String: kSecClassGenericPassword,
                kSecAttrService as String: target,
                kSecAttrAccount as String: account,
            ]
            SecItemDelete(query as CFDictionary)
        }
    }
}

// MARK: - 原生 macOS 系统通知

@MainActor
enum DesktopNotifier {
    private static var requested = false

    static func ensureAuthorized() {
        guard !requested, Bundle.main.bundleIdentifier != nil else { return }
        requested = true
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { _, _ in }
    }

    static func post(title: String, body: String) {
        guard Bundle.main.bundleIdentifier != nil else { return }
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        content.sound = .default
        let req = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
        UNUserNotificationCenter.current().add(req)
    }
}

// MARK: - 菜单栏常驻视图

struct MenuBarStatusView: View {
    @EnvironmentObject private var model: AppModel
    @Environment(\.openWindow) private var openWindow

    private var activeCount: Int { model.runs.filter(\.active).count }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("GeminiDeck").font(.headline)
                Spacer()
                Text(model.connectionState == .connected ? "在线" : "未连接")
                    .font(.caption)
                    .foregroundStyle(model.connectionState == .connected ? .green : .orange)
            }
            Text("活跃任务：\(activeCount) · 待审批：\(model.pendingPermissions.count)")
                .font(.caption)
                .foregroundStyle(.secondary)

            if !model.pendingPermissions.isEmpty {
                Divider()
                ForEach(model.pendingPermissions) { perm in
                    VStack(alignment: .leading, spacing: 4) {
                        Text("\(perm.agent.capitalized): \(perm.title)")
                            .font(.caption.weight(.medium))
                            .lineLimit(2)
                        HStack {
                            Button("允许") { model.decidePermission(perm.id, allow: true) }
                                .buttonStyle(.borderedProminent).controlSize(.mini)
                            Button("拒绝") { model.decidePermission(perm.id, allow: false) }
                                .buttonStyle(.bordered).controlSize(.mini)
                        }
                    }
                }
            }

            Divider()
            Button("打开主控制台") {
                NSApp.activate(ignoringOtherApps: true)
                openWindow(id: "main")
            }
            Button("刷新状态") { model.refreshNow() }
            Button("清除 Keychain 口令") {
                KeychainStore.delete()
                model.notice = "已清除 Keychain 中保存的口令"
            }
            Divider()
            Button("退出 AgentMesh") { NSApp.terminate(nil) }
        }
        .padding(12)
        .frame(width: 280)
    }
}

// MARK: - 实时权限审批横幅

struct ApprovalBannerStack: View {
    @EnvironmentObject private var model: AppModel

    var body: some View {
        if !model.pendingPermissions.isEmpty {
            VStack(spacing: 8) {
                ForEach(model.pendingPermissions) { perm in
                    HStack(spacing: 12) {
                        Image(systemName: "hand.raised.fill")
                            .foregroundStyle(.orange)
                        VStack(alignment: .leading, spacing: 2) {
                            Text("\(perm.agent.capitalized) 请求操作授权（30s 超时自动拒绝）")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.orange)
                            Text(perm.title)
                                .font(.callout)
                                .lineLimit(2)
                        }
                        Spacer()
                        Button("允许本次") {
                            model.decidePermission(perm.id, allow: true)
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(.green)
                        .controlSize(.small)

                        Button("拒绝") {
                            model.decidePermission(perm.id, allow: false)
                        }
                        .buttonStyle(.bordered)
                        .tint(.red)
                        .controlSize(.small)
                    }
                    .padding(12)
                    .background(Color.orange.opacity(0.14))
                    .overlay(
                        RoundedRectangle(cornerRadius: 10)
                            .stroke(Color.orange.opacity(0.45), lineWidth: 1)
                    )
                    .clipShape(RoundedRectangle(cornerRadius: 10))
                }
            }
            .padding(.horizontal, 28)
            .padding(.top, 12)
        }
    }
}

// MARK: - Worktree 一键预检 / 合并 / 清理操作条

struct WorktreeActionsBar: View {
    @EnvironmentObject private var model: AppModel
    let run: RunSnapshot

    var body: some View {
        if let branch = run.worktreeBranch, !branch.isEmpty, !run.active {
            DetailSection(title: "Worktree 集成操作") {
                HStack(spacing: 8) {
                    Button("冲突预检 (Dry-Run)") {
                        model.mergeWorktree(run, dryRun: true, squash: false, cleanup: false)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)

                    Button("Squash 合入并清理") {
                        model.mergeWorktree(run, dryRun: false, squash: true, cleanup: true)
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(.green)
                    .controlSize(.small)

                    Button("仅清理 Worktree") {
                        model.cleanupWorktree(run)
                    }
                    .buttonStyle(.bordered)
                    .tint(.orange)
                    .controlSize(.small)
                }
            }
        }
    }
}

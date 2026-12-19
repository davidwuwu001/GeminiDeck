import AppKit
import Foundation
import SwiftUI

@main
struct AgentMeshApp: App {
    @StateObject private var model = AppModel()

    var body: some Scene {
        WindowGroup("GeminiDeck", id: "main") {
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
                    case "agents": AgentsView()
                    case "connection": ConnectionView()
                    case "permissions": PermissionsView()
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
            .sheet(isPresented: $model.showingOnboarding) { OnboardingView() }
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
        ("agents", "代理与模型", "cpu"),
        ("connection", "连接与 MCP", "link.circle"),
        ("permissions", "权限中心", "shield.lefthalf.filled"),
        ("diagnostics", "诊断", "waveform.path.ecg")
    ]

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 12) {
                BrandMark(size: 38)
                VStack(alignment: .leading, spacing: 2) {
                    Text("GeminiDeck").font(.system(size: 17, weight: .semibold, design: .rounded))
                    Text("Control plane for Gemini").font(.caption).foregroundStyle(.secondary)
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

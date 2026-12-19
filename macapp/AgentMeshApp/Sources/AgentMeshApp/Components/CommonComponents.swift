import SwiftUI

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

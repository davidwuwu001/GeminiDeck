import Foundation

/// 负责托管 App 内嵌的 `agentmesh` 二进制以及可选的 `cloudflared` 公网通道进程。
/// 若本机已有外部 LaunchAgent 在监听 `127.0.0.1:57100`，则自动复用外部服务而不重复启动。
@MainActor
final class RuntimeManager {
    private var embeddedServer: Process?
    private var tunnelProcess: Process?
    private var tunnelPipe: Pipe?

    var isManagingServer: Bool {
        embeddedServer?.isRunning == true
    }

    var isTunnelRunning: Bool {
        tunnelProcess?.isRunning == true
    }

    /// 查找内嵌在 App Bundle 中的 `agentmesh` 二进制（或本机安装路径）。
    func locateServerBinary() -> URL? {
        if let bundled = Bundle.main.url(forResource: "agentmesh", withExtension: nil),
           FileManager.default.isExecutableFile(atPath: bundled.path) {
            return bundled
        }
        let homeBin = FileManager.default.homeDirectoryForCurrentUser
            .appending(path: ".local/state/agentmesh/bin/agentmesh")
        if FileManager.default.isExecutableFile(atPath: homeBin.path) {
            return homeBin
        }
        return nil
    }

    /// 如果本机服务尚未运行且存在内嵌/本机二进制，则自动拉起 `agentmesh serve`。
    func startEmbeddedServerIfNeeded(healthURL: URL) async -> Bool {
        if await isHealthy(healthURL) {
            return false
        }
        if let proc = embeddedServer, proc.isRunning {
            return true
        }
        guard let binary = locateServerBinary() else {
            return false
        }
        let proc = Process()
        proc.executableURL = binary
        proc.arguments = ["serve"]
        var env = ProcessInfo.processInfo.environment
        let extraPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
        env["PATH"] = (env["PATH"].map { "\($0):\(extraPath)" }) ?? extraPath
        proc.environment = env
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        do {
            try proc.run()
            embeddedServer = proc
        } catch {
            return false
        }
        // 最多等待 4 秒让服务完成首次初始化与监听
        for _ in 0..<20 {
            try? await Task.sleep(for: .milliseconds(200))
            if await isHealthy(healthURL) {
                return true
            }
        }
        return proc.isRunning
    }

    private func isHealthy(_ url: URL) async -> Bool {
        var req = URLRequest(url: url)
        req.timeoutInterval = 1.2
        let cfg = URLSessionConfiguration.ephemeral
        cfg.connectionProxyDictionary = [:]
        let session = URLSession(configuration: cfg)
        defer { session.invalidateAndCancel() }
        do {
            let (_, resp) = try await session.data(for: req)
            return (resp as? HTTPURLResponse)?.statusCode == 200
        } catch {
            return false
        }
    }

    /// 查找本机 `cloudflared` 可执行文件。
    func locateCloudflared() -> String? {
        let candidates = [
            "/opt/homebrew/bin/cloudflared",
            "/usr/local/bin/cloudflared",
            FileManager.default.homeDirectoryForCurrentUser.appending(path: ".local/bin/cloudflared").path,
        ]
        for path in candidates where FileManager.default.isExecutableFile(atPath: path) {
            return path
        }
        return nil
    }

    /// 启动零域名 Quick Tunnel，并在 stderr 解析出公网 HTTPS 域名后回调。
    func startQuickTunnel(
        localURL: String,
        onURLDiscovered: @escaping @Sendable (String) -> Void,
        onTerminated: @escaping @Sendable (Int32) -> Void
    ) throws {
        stopTunnel()
        guard let bin = locateCloudflared() else {
            throw NSError(domain: "AgentMesh.Tunnel", code: 1, userInfo: [
                NSLocalizedDescriptionKey: "未找到 cloudflared，请先执行 brew install cloudflared"
            ])
        }
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: bin)
        proc.arguments = ["tunnel", "--protocol", "http2", "--edge-ip-version", "4", "--url", localURL]
        let pipe = Pipe()
        proc.standardError = pipe
        proc.standardOutput = pipe

        final class URLScanner: @unchecked Sendable {
            private let lock = NSLock()
            private var emitted = false
            private let regex = try? NSRegularExpression(pattern: #"https://[a-zA-Z0-9-]+\.trycloudflare\.com"#)
            func scan(_ text: String, onFound: @escaping @Sendable (String) -> Void) {
                lock.lock()
                defer { lock.unlock() }
                guard !emitted, let regex else { return }
                let range = NSRange(text.startIndex..., in: text)
                if let match = regex.firstMatch(in: text, range: range),
                   let swiftRange = Range(match.range, in: text) {
                    emitted = true
                    onFound(String(text[swiftRange]))
                }
            }
        }
        let scanner = URLScanner()
        pipe.fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            guard !data.isEmpty, let chunk = String(data: data, encoding: .utf8) else { return }
            scanner.scan(chunk, onFound: onURLDiscovered)
        }
        proc.terminationHandler = { p in
            pipe.fileHandleForReading.readabilityHandler = nil
            onTerminated(p.terminationStatus)
        }
        try proc.run()
        tunnelProcess = proc
        tunnelPipe = pipe
    }

    /// 使用 Cloudflare Tunnel Token 启动固定域名 Named Tunnel。
    func startNamedTunnel(
        token: String,
        onTerminated: @escaping @Sendable (Int32) -> Void
    ) throws {
        stopTunnel()
        let cleanToken = token.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanToken.isEmpty else {
            throw NSError(domain: "AgentMesh.Tunnel", code: 2, userInfo: [
                NSLocalizedDescriptionKey: "请填写 Cloudflare Tunnel Token"
            ])
        }
        guard let bin = locateCloudflared() else {
            throw NSError(domain: "AgentMesh.Tunnel", code: 1, userInfo: [
                NSLocalizedDescriptionKey: "未找到 cloudflared，请先执行 brew install cloudflared"
            ])
        }
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: bin)
        proc.arguments = ["tunnel", "--protocol", "http2", "--edge-ip-version", "4", "run", "--token", cleanToken]
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        proc.terminationHandler = { p in
            onTerminated(p.terminationStatus)
        }
        try proc.run()
        tunnelProcess = proc
    }

    func stopTunnel() {
        tunnelPipe?.fileHandleForReading.readabilityHandler = nil
        tunnelPipe = nil
        if let proc = tunnelProcess, proc.isRunning {
            proc.terminate()
        }
        tunnelProcess = nil
    }

    func shutdownAll() {
        stopTunnel()
        if let proc = embeddedServer, proc.isRunning {
            proc.terminate()
        }
        embeddedServer = nil
    }
}

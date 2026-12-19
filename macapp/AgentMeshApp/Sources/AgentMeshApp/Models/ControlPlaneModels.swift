import Foundation

struct EnvToolStatus: Identifiable, Decodable, Equatable {
    let id: String
    let name: String
    let found: Bool
    let path: String?
}

struct EnvProbePayload: Decodable {
    let tools: [EnvToolStatus]
    let pool: [String: Bool]?
}

struct ProjectsPayload: Decodable {
    let defaultProject: String
    let projects: [ProjectInfo]
    let allowedRoots: [String]

    enum CodingKeys: String, CodingKey {
        case defaultProject = "default_project"
        case projects
        case allowedRoots = "allowed_roots"
    }
}

struct AgentProviderConfig: Identifiable, Codable, Equatable {
    var id: String
    var name: String
    var engine: String
    var acpCommand: String
    var acpArgs: [String]
    var cliCommand: String
    var defaultModel: String
    var fallbackModels: [String]
    var fallbackAgent: String
    var defaultMode: String
    var allowFallback: Bool
    var githubProxy: String

    enum CodingKeys: String, CodingKey {
        case id, name, engine
        case acpCommand = "acp_command"
        case acpArgs = "acp_args"
        case cliCommand = "cli_command"
        case defaultModel = "default_model"
        case fallbackModels = "fallback_models"
        case fallbackAgent = "fallback_agent"
        case defaultMode = "default_mode"
        case allowFallback = "allow_fallback"
        case githubProxy = "github_proxy"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? id
        engine = try c.decodeIfPresent(String.self, forKey: .engine) ?? "acp"
        acpCommand = try c.decodeIfPresent(String.self, forKey: .acpCommand) ?? ""
        acpArgs = try c.decodeIfPresent([String].self, forKey: .acpArgs) ?? []
        cliCommand = try c.decodeIfPresent(String.self, forKey: .cliCommand) ?? ""
        defaultModel = try c.decodeIfPresent(String.self, forKey: .defaultModel) ?? ""
        fallbackModels = try c.decodeIfPresent([String].self, forKey: .fallbackModels) ?? []
        fallbackAgent = try c.decodeIfPresent(String.self, forKey: .fallbackAgent) ?? ""
        defaultMode = try c.decodeIfPresent(String.self, forKey: .defaultMode) ?? ""
        allowFallback = try c.decodeIfPresent(Bool.self, forKey: .allowFallback) ?? true
        githubProxy = try c.decodeIfPresent(String.self, forKey: .githubProxy) ?? ""
    }

    init(
        id: String,
        name: String,
        engine: String = "acp",
        acpCommand: String = "",
        acpArgs: [String] = [],
        cliCommand: String = "",
        defaultModel: String = "",
        fallbackModels: [String] = [],
        fallbackAgent: String = "",
        defaultMode: String = "",
        allowFallback: Bool = true,
        githubProxy: String = ""
    ) {
        self.id = id
        self.name = name
        self.engine = engine
        self.acpCommand = acpCommand
        self.acpArgs = acpArgs
        self.cliCommand = cliCommand
        self.defaultModel = defaultModel
        self.fallbackModels = fallbackModels
        self.fallbackAgent = fallbackAgent
        self.defaultMode = defaultMode
        self.allowFallback = allowFallback
        self.githubProxy = githubProxy
    }
}

struct AgentsPayload: Codable {
    let agents: [AgentProviderConfig]
}

struct AgentTestResult: Decodable, Equatable {
    let ok: Bool
    let agent: String
    let cliFound: Bool
    let cliPath: String?
    let acpFound: Bool
    let acpPath: String?
    let acpOnline: Bool
    let message: String

    enum CodingKeys: String, CodingKey {
        case ok, agent, message
        case cliFound = "cli_found"
        case cliPath = "cli_path"
        case acpFound = "acp_found"
        case acpPath = "acp_path"
        case acpOnline = "acp_online"
    }
}

struct PluginConfigItem: Identifiable, Codable, Equatable {
    var id: String
    var name: String
    var enabled: Bool
    var executable: String
    var args: [String]

    enum CodingKeys: String, CodingKey {
        case id, name, enabled, executable, args
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? id
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? true
        executable = try c.decodeIfPresent(String.self, forKey: .executable) ?? ""
        args = try c.decodeIfPresent([String].self, forKey: .args) ?? []
    }

    init(id: String, name: String, enabled: Bool = true, executable: String = "", args: [String] = []) {
        self.id = id
        self.name = name
        self.enabled = enabled
        self.executable = executable
        self.args = args
    }
}

struct ConnectionInfoPayload: Decodable, Equatable {
    let publicOrigin: String
    let mcpURL: String
    let hudURL: String
    let listenAddr: String
    let localStdioCommand: String?
    let clientID: String
    let clientSecret: String
    let redirectURIs: [String]
    let clients: Int
    let activeRefreshTokens: Int
    let sshHosts: [String]
    let skillsRoots: [String]
    let browserHarnessBin: String
    let codexCuBin: String
    let plugins: [PluginConfigItem]

    enum CodingKeys: String, CodingKey {
        case publicOrigin = "public_origin"
        case mcpURL = "mcp_url"
        case hudURL = "hud_url"
        case listenAddr = "listen_addr"
        case localStdioCommand = "local_stdio_command"
        case clientID = "client_id"
        case clientSecret = "client_secret"
        case redirectURIs = "redirect_uris"
        case clients
        case activeRefreshTokens = "active_refresh_tokens"
        case sshHosts = "ssh_hosts"
        case skillsRoots = "skills_roots"
        case browserHarnessBin = "browser_harness_bin"
        case codexCuBin = "codex_cu_bin"
        case plugins
    }
}

enum TunnelMode: String, CaseIterable, Identifiable {
    case external = "自有反代 / 域名"
    case quickTunnel = "零域名 Quick Tunnel"
    case namedToken = "Cloudflare Tunnel Token"

    var id: String { rawValue }
}

// MARK: - 宿主命令 3 级权限中心模型

struct CommandRuleItem: Identifiable, Codable, Equatable {
    var id: String
    var name: String
    var pattern: String
    var action: String
    var enabled: Bool
    var projectOnly: Bool?

    enum CodingKeys: String, CodingKey {
        case id, name, pattern, action, enabled
        case projectOnly = "project_only"
    }
}

struct HostPolicyConfigModel: Codable, Equatable {
    var defaultAction: String
    var presets: [String]
    var rules: [CommandRuleItem]

    enum CodingKeys: String, CodingKey {
        case defaultAction = "default_action"
        case presets, rules
    }

    init(defaultAction: String, presets: [String], rules: [CommandRuleItem]) {
        self.defaultAction = defaultAction
        self.presets = presets
        self.rules = rules
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        defaultAction = try c.decodeIfPresent(String.self, forKey: .defaultAction) ?? "allow"
        presets = try c.decodeIfPresent([String].self, forKey: .presets) ?? []
        rules = try c.decodeIfPresent([CommandRuleItem].self, forKey: .rules) ?? []
    }
}

struct PresetDescriptorModel: Identifiable, Decodable, Equatable {
    let id: String
    let name: String
    let description: String
    let patterns: [String]
}

struct AuditLogEntryModel: Identifiable, Decodable, Equatable {
    let id: String
    let timestamp: String
    let source: String
    let command: String
    let cwd: String?
    let decision: String
    let rule: String
    let status: String
    let exitCode: Int

    enum CodingKeys: String, CodingKey {
        case id, timestamp, source, command, cwd, decision, rule, status
        case exitCode = "exit_code"
    }
}

struct RedlineDescriptorModel: Identifiable, Decodable, Equatable {
    let id: String
    let title: String
    let description: String
    let examples: String
}

struct PolicyControlPayload: Decodable, Equatable {
    let policy: HostPolicyConfigModel
    let presetsCatalog: [PresetDescriptorModel]
    let redlinesCatalog: [RedlineDescriptorModel]
    let auditLogs: [AuditLogEntryModel]

    enum CodingKeys: String, CodingKey {
        case policy
        case presetsCatalog = "presets_catalog"
        case redlinesCatalog = "redlines_catalog"
        case auditLogs = "audit_logs"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        policy = try c.decode(HostPolicyConfigModel.self, forKey: .policy)
        presetsCatalog = try c.decodeIfPresent([PresetDescriptorModel].self, forKey: .presetsCatalog) ?? []
        redlinesCatalog = try c.decodeIfPresent([RedlineDescriptorModel].self, forKey: .redlinesCatalog) ?? []
        auditLogs = try c.decodeIfPresent([AuditLogEntryModel].self, forKey: .auditLogs) ?? []
    }
}

struct PolicyTestResult: Decodable, Equatable {
    let command: String
    let decision: String
    let rule: String
}

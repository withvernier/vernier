import Foundation

final class VernierSettingsStore: @unchecked Sendable {
    static let shared = VernierSettingsStore(defaults: .standard)

    enum Key {
        static let serverMode = "vrn.desktop.serverMode"
        static let port = "vrn.desktop.port"
        static let externalURL = "vrn.desktop.externalURL"
        static let repoPath = "vrn.desktop.repoPath"
        static let recentRepos = "vrn.desktop.recentRepos"
        static let devLiveUIDir = "vrn.desktop.devLiveUIDir"
        static let defaultDataRepo = "vrn.desktop.defaultDataRepo"
        static let openRepos = "vrn.desktop.openRepos"
        static let notificationsEnabled = "vrn.desktop.notificationsEnabled"
        static let launchAtLogin = "vrn.desktop.launchAtLogin"
        static let globalSearchShortcut = "vrn.desktop.globalSearchShortcut"
        static let lastThemeDark = "vernier.lastThemeDark"
        static let lastThemeBackgroundHex = "vernier.lastThemeBackgroundHex"
    }

    let defaults: UserDefaults

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
    }

    var savedServerModeRaw: String? {
        get { defaults.string(forKey: Key.serverMode) }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.serverMode) }
            else { defaults.removeObject(forKey: Key.serverMode) }
        }
    }

    var savedPort: Int {
        get { defaults.integer(forKey: Key.port) }
        set { defaults.set(newValue, forKey: Key.port) }
    }

    var savedExternalURLRaw: String? {
        get { defaults.string(forKey: Key.externalURL) }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.externalURL) }
            else { defaults.removeObject(forKey: Key.externalURL) }
        }
    }

    var savedRepoPath: String? {
        get { defaults.string(forKey: Key.repoPath) }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.repoPath) }
            else { defaults.removeObject(forKey: Key.repoPath) }
        }
    }

    var savedRecentReposRaw: [String] {
        get { defaults.stringArray(forKey: Key.recentRepos) ?? [] }
        set { defaults.set(newValue, forKey: Key.recentRepos) }
    }

    var devLiveUIDir: Bool {
        get { defaults.bool(forKey: Key.devLiveUIDir) }
        set { defaults.set(newValue, forKey: Key.devLiveUIDir) }
    }

    var defaultDataRepo: String? {
        get { defaults.string(forKey: Key.defaultDataRepo) }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.defaultDataRepo) }
            else { defaults.removeObject(forKey: Key.defaultDataRepo) }
        }
    }

    var openRepos: [String]? {
        get { defaults.stringArray(forKey: Key.openRepos) }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.openRepos) }
            else { defaults.removeObject(forKey: Key.openRepos) }
        }
    }

    var notificationsEnabled: Bool {
        get {
            if defaults.object(forKey: Key.notificationsEnabled) == nil {
                return true
            }
            return defaults.bool(forKey: Key.notificationsEnabled)
        }
        set { defaults.set(newValue, forKey: Key.notificationsEnabled) }
    }

    var launchAtLogin: Bool {
        get { defaults.bool(forKey: Key.launchAtLogin) }
        set { defaults.set(newValue, forKey: Key.launchAtLogin) }
    }

    var globalSearchShortcutRaw: String? {
        get { defaults.string(forKey: Key.globalSearchShortcut) }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.globalSearchShortcut) }
            else { defaults.removeObject(forKey: Key.globalSearchShortcut) }
        }
    }

    var lastThemeDark: Bool? {
        get { defaults.object(forKey: Key.lastThemeDark) as? Bool }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.lastThemeDark) }
            else { defaults.removeObject(forKey: Key.lastThemeDark) }
        }
    }

    var lastThemeBackgroundHex: String? {
        get { defaults.string(forKey: Key.lastThemeBackgroundHex) }
        set {
            if let newValue { defaults.set(newValue, forKey: Key.lastThemeBackgroundHex) }
            else { defaults.removeObject(forKey: Key.lastThemeBackgroundHex) }
        }
    }

    func hasSavedWindowFrame(named name: String) -> Bool {
        defaults.string(forKey: "NSWindow Frame \(name)") != nil
    }

    func resolveServerMode(env: [String: String] = ProcessInfo.processInfo.environment) -> DeskLaunchMode {
        DeskProcessHelpers.resolveServerMode(
            envURL: env["VRN_DESK_URL"],
            savedMode: savedServerModeRaw
        )
    }

    func resolvePort(env: [String: String] = ProcessInfo.processInfo.environment) -> Int {
        DeskProcessHelpers.resolvePort(
            envPort: env["VRN_DESK_PORT"],
            sharedPort: env["VRN_PORT"],
            savedPort: savedPort
        )
    }

    func resolveExternalURL(env: [String: String] = ProcessInfo.processInfo.environment) -> URL {
        DeskProcessHelpers.resolveExternalURL(
            envURL: env["VRN_DESK_URL"],
            savedURL: savedExternalURLRaw,
            fallbackPort: resolvePort(env: env)
        )
    }

    func resolveRepoPath(env: [String: String] = ProcessInfo.processInfo.environment) -> String {
        DeskProcessHelpers.resolveRepoPath(
            envRepo: env["VRN_DESK_REPO"],
            savedRepo: savedRepoPath
        )
    }

    func existingRecentRepos(fileExists: (String) -> Bool = { FileManager.default.fileExists(atPath: $0) }) -> [String] {
        savedRecentReposRaw.filter(fileExists)
    }

    func recordRecentRepo(_ path: String, fileExists: (String) -> Bool = { FileManager.default.fileExists(atPath: $0) }) {
        let trimmed = path.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        savedRecentReposRaw = DeskProcessHelpers.mergeRecentRepos(
            existing: existingRecentRepos(fileExists: fileExists),
            adding: trimmed
        )
    }

    func saveLastRepoPath(_ path: String, fileExists: (String) -> Bool = { FileManager.default.fileExists(atPath: $0) }) {
        let trimmed = path.trimmingCharacters(in: .whitespacesAndNewlines)
        savedRepoPath = trimmed
        if !trimmed.isEmpty {
            recordRecentRepo(trimmed, fileExists: fileExists)
        }
    }
}

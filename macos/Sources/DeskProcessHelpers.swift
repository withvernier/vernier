import Foundation

enum DeskLaunchMode: String, Sendable {
    case managed = "managed"
    case external = "external"
}

enum DeskStartupResult: Sendable {
    case attached(URL)
    case started(URL)
    case cancelled
    case failed(title: String, detail: String, logs: String)
}

struct DeskDataDirPlan: Equatable, Sendable {
    let path: String
    let directoriesToEnsure: [String]
    let isIsolated: Bool
}

final class LogRingBuffer: @unchecked Sendable {
    private let lock = NSLock()
    private var lines: [String] = []
    private let limit: Int

    init(limit: Int = 50) {
        self.limit = max(0, limit)
    }

    var count: Int {
        lock.lock()
        let current = lines.count
        lock.unlock()
        return current
    }

    func append(_ chunk: String) {
        let newLines = chunk
            .replacingOccurrences(of: "\r\n", with: "\n")
            .split(separator: "\n", omittingEmptySubsequences: true)
            .map(String.init)
        guard !newLines.isEmpty else { return }
        lock.lock()
        lines.append(contentsOf: newLines)
        if lines.count > limit {
            lines.removeFirst(lines.count - limit)
        }
        lock.unlock()
    }

    func clear() {
        lock.lock()
        lines.removeAll()
        lock.unlock()
    }

    func dump() -> String {
        lock.lock()
        let out = lines.joined(separator: "\n")
        lock.unlock()
        return out
    }
}

enum DeskProcessHelpers {
    static let defaultPort = 8791
    static let validPortRange = 1024...65535

    static func validatedHTTPURL(_ raw: String) -> URL? {
        guard let url = URL(string: raw),
              let scheme = url.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              let host = url.host, !host.isEmpty else {
            return nil
        }
        return url
    }

    static func isLoopbackHost(_ host: String?) -> Bool {
        guard let h = host?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() else {
            return false
        }
        return h == "127.0.0.1" || h == "localhost" || h == "::1" || h == "[::1]"
    }

    static func effectivePort(for url: URL) -> Int {
        if let port = url.port {
            return port
        }
        return url.scheme?.lowercased() == "https" ? 443 : 80
    }

    static func resolveServerMode(envURL: String?, savedMode: String?) -> DeskLaunchMode {
        if let env = envURL?.trimmingCharacters(in: .whitespacesAndNewlines), !env.isEmpty {
            return .external
        }
        let raw = savedMode ?? DeskLaunchMode.managed.rawValue
        return DeskLaunchMode(rawValue: raw) ?? .managed
    }

    static func resolvePort(envPort: String?, sharedPort: String? = nil, savedPort: Int, defaultPort: Int = defaultPort) -> Int {
        for raw in [envPort, sharedPort].compactMap({ $0 }) {
            if let parsed = Int(raw), validPortRange.contains(parsed) {
                return parsed
            }
        }
        return validPortRange.contains(savedPort) ? savedPort : defaultPort
    }

    static func resolveExternalURL(envURL: String?, savedURL: String?, fallbackPort: Int) -> URL {
        if let env = envURL?.trimmingCharacters(in: .whitespacesAndNewlines),
           !env.isEmpty, let url = validatedHTTPURL(env) {
            return url
        }
        if let saved = savedURL?.trimmingCharacters(in: .whitespacesAndNewlines),
           !saved.isEmpty, let url = validatedHTTPURL(saved) {
            return url
        }
        return URL(string: "http://127.0.0.1:\(fallbackPort)")!
    }

    static func resolveRepoPath(envRepo: String?, savedRepo: String?) -> String {
        if let env = envRepo?.trimmingCharacters(in: .whitespacesAndNewlines), !env.isEmpty {
            return env
        }
        return savedRepo?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    static func mergeRecentRepos(existing: [String], adding path: String, limit: Int = 8) -> [String] {
        var list = existing.filter { $0 != path }
        list.insert(path, at: 0)
        let cap = max(0, limit)
        if list.count > cap {
            list = Array(list.prefix(cap))
        }
        return list
    }

    static func isDiskImagePath(bundlePath: String, resolvedPath: String) -> Bool {
        bundlePath.hasPrefix("/Volumes/") || resolvedPath.hasPrefix("/Volumes/")
    }

    static func resolveDataDirPlan(
        repo: String,
        home: String,
        preferIsolated: Bool,
        defaultRepo: String?,
        hasIsolatedPostgres: Bool,
        hasDefaultPostgres: Bool,
        canonicalizer: (String) -> String = LegacyDataMigrator.canonicalPath
    ) -> DeskDataDirPlan {
        let trimmed = repo.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            let demoPath = "\(home)/.vernier-demo"
            return DeskDataDirPlan(path: demoPath, directoriesToEnsure: [demoPath], isIsolated: false)
        }
        let canonical = canonicalizer(trimmed)
        let defaultDir = "\(home)/.vernier"
        let isolatedPath = LegacyDataMigrator.isolatedDataPath(for: canonical, home: home)
        let isolatedDirs = [
            defaultDir,
            (isolatedPath as NSString).deletingLastPathComponent,
            isolatedPath,
        ]
        if preferIsolated {
            return DeskDataDirPlan(path: isolatedPath, directoriesToEnsure: isolatedDirs, isIsolated: true)
        }
        if let defaultRepo, !defaultRepo.isEmpty, defaultRepo != canonical {
            return DeskDataDirPlan(path: isolatedPath, directoriesToEnsure: isolatedDirs, isIsolated: true)
        }
        if defaultRepo != canonical, hasIsolatedPostgres, !hasDefaultPostgres {
            return DeskDataDirPlan(path: isolatedPath, directoriesToEnsure: isolatedDirs, isIsolated: true)
        }
        return DeskDataDirPlan(path: defaultDir, directoriesToEnsure: [defaultDir], isIsolated: false)
    }

    static func buildDeskArguments(
        port: Int,
        dataDir: String,
        selectedRepo: String,
        devLiveUIDir: Bool,
        liveUIIndexExists: (String) -> Bool
    ) -> [String] {
        var args = ["-port", "\(port)", "-data", dataDir, "-notify=false"]
        if !selectedRepo.isEmpty {
            args.append(contentsOf: ["-project", "-repo", selectedRepo])
            if devLiveUIDir {
                let uiDir = URL(fileURLWithPath: selectedRepo)
                    .appendingPathComponent("internal/desk/ui/dist", isDirectory: true)
                if liveUIIndexExists(uiDir.appendingPathComponent("index.html").path) {
                    args.append(contentsOf: ["-ui-dir", uiDir.path])
                }
            }
        }
        return args
    }

    static func buildChildEnvironment(
        baseEnv: [String: String],
        home: String,
        bundledPostgresBinPath: String?
    ) -> [String: String] {
        var env = baseEnv
        var pathParts = [
            "\(home)/.bun/bin",
            "\(home)/.local/bin",
            "\(home)/go/bin",
            "/opt/homebrew/opt/postgresql@17/bin",
            "/opt/homebrew/bin",
            "/usr/local/opt/postgresql@17/bin",
            "/usr/local/go/bin",
            "/usr/local/bin",
            "/usr/bin",
            "/bin",
            "/usr/sbin",
            "/sbin",
        ]
        if let pgBin = bundledPostgresBinPath {
            pathParts.insert(pgBin, at: 0)
        } else {
            env["VRN_PG_AUTO_DOWNLOAD"] = env["VRN_PG_AUTO_DOWNLOAD"] ?? "1"
        }
        if let existing = env["PATH"], !existing.isEmpty {
            pathParts.append(existing)
        }
        env["PATH"] = pathParts.joined(separator: ":")
        return env
    }

    static func buildRebuildEnvironment(
        baseEnv: [String: String],
        home: String,
        appBundlePath: String,
        appPID: Int32,
        deskPID: Int32?
    ) -> [String: String] {
        var env = baseEnv
        let devPaths = [
            "\(home)/.bun/bin",
            "\(home)/.local/bin",
            "\(home)/go/bin",
            "/opt/homebrew/opt/postgresql@17/bin",
            "/opt/homebrew/bin",
            "/usr/local/go/bin",
            "/usr/local/bin",
            "/usr/bin",
            "/bin",
            "/usr/sbin",
            "/sbin",
        ]
        env["PATH"] = (devPaths + [env["PATH"] ?? ""]).filter { !$0.isEmpty }.joined(separator: ":")
        env["VERNIER_APP_DST"] = appBundlePath
        env["VERNIER_WAIT_PID"] = "\(appPID)"
        if let deskPID {
            env["VERNIER_WAIT_DESK_PID"] = "\(deskPID)"
        }
        return env
    }

    static func findRebuildRepo(candidates: [String], hasSyncScript: (String) -> Bool) -> String? {
        for dir in candidates where !dir.isEmpty {
            let script = URL(fileURLWithPath: dir).appendingPathComponent("macos/sync-app.sh").path
            if hasSyncScript(script) {
                return dir
            }
        }
        return nil
    }

    static func tailLines(_ text: String, maxLines: Int = 16) -> String {
        text.split(separator: "\n").suffix(max(0, maxLines)).joined(separator: "\n")
    }

    static func isVernierProbeResponse(statusCode: Int, body: String?) -> Bool {
        guard (200...299).contains(statusCode), let body else {
            return false
        }
        return body.contains("<title>Vernier</title>") || body.contains("vrn-boot-splash")
    }
}

import CryptoKit
import Foundation

private let kDeskModeKey = "vrn.desktop.serverMode"
private let kDeskPortKey = "vrn.desktop.port"
private let kDeskExternalURLKey = "vrn.desktop.externalURL"
private let kDeskRepoPathKey = "vrn.desktop.repoPath"
private let kDeskRecentReposKey = "vrn.desktop.recentRepos"
private let kDeskDevLiveUIDirKey = "vrn.desktop.devLiveUIDir"
let kDeskDefaultDataRepoKey = "vrn.desktop.defaultDataRepo"

@MainActor
final class DeskProcessManager {
    var childProcess: Process?
    var childPipeReadHandle: FileHandle?
    var ownsServer = false
    let logs = LogRingBuffer(limit: 50)
    let lifecycleState = DeskLifecycleState()

    private var boundServerMode: DeskLaunchMode?
    private var boundPort: Int?
    private var boundExternalURL: URL?
    private var boundRepoPath: String?
    var preferIsolatedDataDir: Bool

    init(
        repoPath: String? = nil,
        port: Int? = nil,
        serverMode: DeskLaunchMode? = nil,
        externalURL: URL? = nil,
        preferIsolatedDataDir: Bool = false
    ) {
        self.boundRepoPath = repoPath?.trimmingCharacters(in: .whitespacesAndNewlines)
        self.boundPort = port
        self.boundServerMode = serverMode
        self.boundExternalURL = externalURL
        self.preferIsolatedDataDir = preferIsolatedDataDir
    }

    static var defaultServerMode: DeskLaunchMode {
        DeskProcessHelpers.resolveServerMode(
            envURL: ProcessInfo.processInfo.environment["VRN_DESK_URL"],
            savedMode: UserDefaults.standard.string(forKey: kDeskModeKey)
        )
    }

    static var defaultPort: Int {
        DeskProcessHelpers.resolvePort(
            envPort: ProcessInfo.processInfo.environment["VRN_DESK_PORT"],
            sharedPort: ProcessInfo.processInfo.environment["VRN_PORT"],
            savedPort: UserDefaults.standard.integer(forKey: kDeskPortKey)
        )
    }

    static var defaultExternalURL: URL {
        DeskProcessHelpers.resolveExternalURL(
            envURL: ProcessInfo.processInfo.environment["VRN_DESK_URL"],
            savedURL: UserDefaults.standard.string(forKey: kDeskExternalURLKey),
            fallbackPort: defaultPort
        )
    }

    static var defaultRepoPath: String {
        DeskProcessHelpers.resolveRepoPath(
            envRepo: ProcessInfo.processInfo.environment["VRN_DESK_REPO"],
            savedRepo: UserDefaults.standard.string(forKey: kDeskRepoPathKey)
        )
    }

    static var savedRecentRepos: [String] {
        (UserDefaults.standard.stringArray(forKey: kDeskRecentReposKey) ?? []).filter {
            FileManager.default.fileExists(atPath: $0)
        }
    }

    static func recordRecentRepo(_ path: String) {
        let trimmed = path.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let list = DeskProcessHelpers.mergeRecentRepos(existing: savedRecentRepos, adding: trimmed)
        UserDefaults.standard.set(list, forKey: kDeskRecentReposKey)
    }

    static func saveLastRepoPath(_ path: String) {
        let trimmed = path.trimmingCharacters(in: .whitespacesAndNewlines)
        UserDefaults.standard.set(trimmed, forKey: kDeskRepoPathKey)
        if !trimmed.isEmpty {
            recordRecentRepo(trimmed)
        }
    }

    var serverMode: DeskLaunchMode {
        get { boundServerMode ?? Self.defaultServerMode }
        set {
            if boundServerMode != nil { boundServerMode = newValue }
            UserDefaults.standard.set(newValue.rawValue, forKey: kDeskModeKey)
        }
    }

    var port: Int {
        get { boundPort ?? Self.defaultPort }
        set {
            if boundPort != nil {
                boundPort = newValue
            } else {
                UserDefaults.standard.set(newValue, forKey: kDeskPortKey)
            }
        }
    }

    var externalURL: URL {
        get { boundExternalURL ?? Self.defaultExternalURL }
        set {
            if boundExternalURL != nil { boundExternalURL = newValue }
            UserDefaults.standard.set(newValue.absoluteString, forKey: kDeskExternalURLKey)
        }
    }

    var repoPath: String {
        get { boundRepoPath ?? Self.defaultRepoPath }
        set {
            let trimmed = newValue.trimmingCharacters(in: .whitespacesAndNewlines)
            if boundRepoPath != nil { boundRepoPath = trimmed }
            Self.saveLastRepoPath(trimmed)
        }
    }

    var devLiveUIDir: Bool {
        get { UserDefaults.standard.bool(forKey: kDeskDevLiveUIDirKey) }
        set { UserDefaults.standard.set(newValue, forKey: kDeskDevLiveUIDirKey) }
    }

    var recentRepos: [String] { Self.savedRecentRepos }

    var isOwningChild: Bool {
        ownsServer && (childProcess?.isRunning ?? false)
    }

    var currentBaseURL: URL {
        if serverMode == .external {
            return externalURL
        }
        return URL(string: "http://127.0.0.1:\(port)")!
    }

    nonisolated static func validatedHTTPURL(_ raw: String) -> URL? {
        DeskProcessHelpers.validatedHTTPURL(raw)
    }

    nonisolated static func isLoopbackHost(_ host: String?) -> Bool {
        DeskProcessHelpers.isLoopbackHost(host)
    }

    nonisolated static func effectivePort(for url: URL) -> Int {
        DeskProcessHelpers.effectivePort(for: url)
    }

    nonisolated static func legacyProjectDataDir(forCanonicalRepo canonical: String, home: String) -> String {
        let hash8 = SHA256.hash(data: Data(canonical.utf8))
            .prefix(4)
            .map { String(format: "%02x", $0) }
            .joined()
        let rawName = URL(fileURLWithPath: canonical).lastPathComponent
        let clean = String(rawName.map {
            ($0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-" || $0 == "_")) ? $0 : "-"
        }).trimmingCharacters(in: CharacterSet(charactersIn: "-"))
        let slug = clean.isEmpty ? "repo" : String(clean.prefix(16))
        return "\(home)/.vernier/projects/\(slug)-\(hash8)"
    }

    // Preserves legacy ~/.vernier/projects/<slug>-<hash8> directories until isolatedDataPath exists.
    nonisolated static func resolveProjectDataDir(
        forRepoPath repoPath: String,
        home: String = FileManager.default.homeDirectoryForCurrentUser.path,
        fm: FileManager = .default
    ) -> String {
        let canonical = LegacyDataMigrator.canonicalPath(repoPath)
        let isolated = LegacyDataMigrator.isolatedDataPath(for: canonical, home: home)
        if !fm.fileExists(atPath: isolated) {
            let legacy = legacyProjectDataDir(forCanonicalRepo: canonical, home: home)
            var isDir: ObjCBool = false
            if fm.fileExists(atPath: legacy, isDirectory: &isDir), isDir.boolValue {
                return legacy
            }
        }
        return isolated
    }

    func isRunningFromDiskImage() -> Bool {
        DeskProcessHelpers.isDiskImagePath(
            bundlePath: Bundle.main.bundlePath,
            resolvedPath: Bundle.main.bundleURL.resolvingSymlinksInPath().path
        )
    }

    func bundledHelperURL(_ name: String) -> URL? {
        let helpersDir = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers", isDirectory: true)
        let candidate = helpersDir.appendingPathComponent(name)
        if FileManager.default.isExecutableFile(atPath: candidate.path) {
            return candidate
        }
        return nil
    }

    func bundledPostgresBinDir() -> URL? {
        let pgBin = Bundle.main.bundleURL
            .appendingPathComponent("Contents/Helpers/postgres/bin", isDirectory: true)
        let initdb = pgBin.appendingPathComponent("initdb")
        let pgCtl = pgBin.appendingPathComponent("pg_ctl")
        if FileManager.default.isExecutableFile(atPath: initdb.path),
           FileManager.default.isExecutableFile(atPath: pgCtl.path) {
            return pgBin
        }
        return nil
    }

    func canonicalRepoPath(_ repo: String) -> String {
        LegacyDataMigrator.canonicalPath(repo)
    }

    func isolatedDataDirForRepo(_ canonical: String) throws -> String {
        let fm = FileManager.default
        let home = fm.homeDirectoryForCurrentUser.path
        let targetPath = Self.resolveProjectDataDir(forRepoPath: canonical, home: home, fm: fm)
        try LegacyDataMigrator.ensurePrivateDirectory("\(home)/.vernier", fm: fm)
        try LegacyDataMigrator.ensurePrivateDirectory((targetPath as NSString).deletingLastPathComponent, fm: fm)
        try LegacyDataMigrator.ensurePrivateDirectory(targetPath, fm: fm)
        return targetPath
    }

    func dataDirForRepo(_ repo: String, preferIsolated: Bool = false) throws -> String {
        let fm = FileManager.default
        let home = fm.homeDirectoryForCurrentUser.path
        let trimmed = repo.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            let demoPath = "\(home)/.vernier-demo"
            try LegacyDataMigrator.ensurePrivateDirectory(demoPath, fm: fm)
            return demoPath
        }
        let canonical = canonicalRepoPath(trimmed)
        let defaultDir = "\(home)/.vernier"
        let isolatedPath = LegacyDataMigrator.isolatedDataPath(for: canonical, home: home)
        let resolvedProjectDir = Self.resolveProjectDataDir(forRepoPath: canonical, home: home, fm: fm)
        let usesLegacyProjectsDir = resolvedProjectDir != isolatedPath
        let defaultRepo = UserDefaults.standard.string(forKey: kDeskDefaultDataRepoKey)
        let hasDefaultPostgres = fm.fileExists(atPath: "\(defaultDir)/postgres")
        let effectivePreferIsolated = preferIsolated
            || usesLegacyProjectsDir
            || (defaultRepo != canonical && !hasDefaultPostgres)

        let plan = DeskProcessHelpers.resolveDataDirPlan(
            repo: canonical,
            home: home,
            preferIsolated: effectivePreferIsolated,
            defaultRepo: defaultRepo,
            hasIsolatedPostgres: fm.fileExists(atPath: "\(resolvedProjectDir)/postgres"),
            hasDefaultPostgres: hasDefaultPostgres
        )
        if plan.isIsolated && usesLegacyProjectsDir {
            try LegacyDataMigrator.ensurePrivateDirectory(defaultDir, fm: fm)
            try LegacyDataMigrator.ensurePrivateDirectory((resolvedProjectDir as NSString).deletingLastPathComponent, fm: fm)
            try LegacyDataMigrator.ensurePrivateDirectory(resolvedProjectDir, fm: fm)
            return resolvedProjectDir
        }
        for dir in plan.directoriesToEnsure {
            try LegacyDataMigrator.ensurePrivateDirectory(dir, fm: fm)
        }
        return plan.path
    }

    func ensureServerReady(forceRestart: Bool = false) async -> DeskStartupResult {
        if forceRestart {
            stopIfOwned()
        }

        let targetURL = currentBaseURL
        if serverMode == .external {
            if await Self.probeDesk(baseURL: targetURL) {
                return .attached(targetURL)
            }
            return .failed(
                title: VernierL10n.t("desk.error.externalUnavailableTitle"),
                detail: VernierL10n.t("desk.error.externalUnavailableDetail", args: ["url": targetURL.absoluteString]),
                logs: ""
            )
        }

        if await Self.probeDesk(baseURL: targetURL) {
            if forceRestart {
                return .failed(
                    title: VernierL10n.t("desk.error.portBusyTitle", args: ["port": "\(port)"]),
                    detail: VernierL10n.t("desk.error.portBusyDetail", args: ["port": "\(port)"]),
                    logs: ""
                )
            }
            return .attached(targetURL)
        }

        guard let helperURL = bundledHelperURL("vrn-desk") else {
            return .failed(
                title: VernierL10n.t("desk.error.missingHelperTitle"),
                detail: VernierL10n.t("desk.error.missingHelperDetail"),
                logs: ""
            )
        }

        return await spawnBundledDesk(
            helperURL: helperURL,
            targetURL: targetURL,
            preferIsolated: preferIsolatedDataDir
        )
    }

    private func makeDeskProcess(
        helperURL: URL, dataDir: String, selectedRepo: String, startupDir: URL?
    ) -> (Process, Pipe) {
        let proc = Process()
        proc.executableURL = helperURL
        proc.arguments = DeskProcessHelpers.buildDeskArguments(
            port: port,
            dataDir: dataDir,
            selectedRepo: selectedRepo,
            devLiveUIDir: devLiveUIDir,
            liveUIIndexExists: { FileManager.default.fileExists(atPath: $0) }
        )
        var environment = buildChildEnvironment()
        environment["VRN_DESK_STARTUP_DIR"] = startupDir?.path
        proc.environment = environment

        let pipe = Pipe()
        proc.standardOutput = pipe
        proc.standardError = pipe
        return (proc, pipe)
    }

    func spawnBundledDesk(
        helperURL: URL,
        targetURL: URL,
        preferIsolated: Bool = false,
        skipLegacyImport: Bool = false
    ) async -> DeskStartupResult {
        stopIfOwned()
        logs.clear()

        let selectedRepo = repoPath
        var isDir: ObjCBool = false
        if !selectedRepo.isEmpty,
           !(FileManager.default.fileExists(atPath: selectedRepo, isDirectory: &isDir) && isDir.boolValue) {
            return .failed(
                title: VernierL10n.t("alert.repoNotFound.title"),
                detail: VernierL10n.t("desk.error.repoMissingDetail", args: ["path": selectedRepo]),
                logs: ""
            )
        }

        let effectivePreferIsolated = preferIsolated || preferIsolatedDataDir
        let dataDir: String
        do {
            dataDir = try dataDirForRepo(selectedRepo, preferIsolated: effectivePreferIsolated)
        } catch {
            return .failed(title: VernierL10n.t("desk.error.dataDirFailedTitle"), detail: error.localizedDescription, logs: "")
        }
        let defaultDir = "\(FileManager.default.homeDirectoryForCurrentUser.path)/.vernier"
        let usingDefaultDir = !selectedRepo.isEmpty && dataDir == defaultDir
        let legacyImport: LegacyImportRecord?
        if !selectedRepo.isEmpty && !usingDefaultDir && !skipLegacyImport {
            do {
                legacyImport = try LegacyDataMigrator.importLegacyIfNeeded(from: defaultDir, to: dataDir)
            } catch {
                return .failed(title: VernierL10n.t("desk.error.migrationFailedTitle"), detail: error.localizedDescription, logs: "")
            }
        } else {
            legacyImport = nil
        }

        if Task.isCancelled {
            if let legacyImport { LegacyDataMigrator.rollback(legacyImport) }
            return .cancelled
        }

        let startupDir = DeskStartupReadiness.makeProgressDirectory()
        defer {
            if let startupDir { try? FileManager.default.removeItem(at: startupDir) }
        }
        let (proc, pipe) = makeDeskProcess(helperURL: helperURL, dataDir: dataDir, selectedRepo: selectedRepo, startupDir: startupDir)
        let ring = self.logs
        let readHandle = pipe.fileHandleForReading
        readHandle.readabilityHandler = { handle in
            let data = handle.availableData
            if data.isEmpty { handle.readabilityHandler = nil; return }
            if let text = String(data: data, encoding: .utf8) { ring.append(text) }
        }

        lifecycleState.generation &+= 1
        let generation = lifecycleState.generation
        lifecycleState.isReadyForAutoRestart = false
        attachTerminationHandler(to: proc, generation: generation)

        do {
            try proc.run()
            try? pipe.fileHandleForWriting.close()
        } catch {
            proc.terminationHandler = nil
            readHandle.readabilityHandler = nil
            try? pipe.fileHandleForWriting.close()
            try? readHandle.close()
            if let legacyImport { LegacyDataMigrator.rollback(legacyImport) }
            return .failed(title: VernierL10n.t("desk.error.spawnFailedTitle"), detail: error.localizedDescription, logs: logs.dump())
        }

        self.childProcess = proc
        self.childPipeReadHandle = readHandle
        self.ownsServer = true
        lifecycleState.pendingLegacyImport = legacyImport

        return await awaitBundledDeskStartup(
            proc: proc,
            generation: generation,
            helperURL: helperURL,
            targetURL: targetURL,
            selectedRepo: selectedRepo,
            usingDefaultDir: usingDefaultDir,
            preferIsolated: effectivePreferIsolated,
            legacyImport: legacyImport,
            startupDir: startupDir
        )
    }

    private func buildChildEnvironment() -> [String: String] {
        DeskProcessHelpers.buildChildEnvironment(
            baseEnv: ProcessInfo.processInfo.environment,
            home: FileManager.default.homeDirectoryForCurrentUser.path,
            bundledPostgresBinPath: bundledPostgresBinDir()?.path
        )
    }

    func installCLIToLocalBin() -> Result<String, Error> {
        if isRunningFromDiskImage() {
            return .failure(NSError(domain: "VernierCLI", code: 2, userInfo: [
                NSLocalizedDescriptionKey: VernierL10n.t("cli.error.dmg", args: ["path": Bundle.main.bundlePath])
            ]))
        }
        let fm = FileManager.default
        let binDir = fm.homeDirectoryForCurrentUser.appendingPathComponent(".local/bin", isDirectory: true)
        do {
            try fm.createDirectory(at: binDir, withIntermediateDirectories: true)
            var installed: [String] = []
            for name in ["vrn", "vrn-agent", "vrn-desk"] {
                guard let src = bundledHelperURL(name) else { continue }
                let dst = binDir.appendingPathComponent(name)
                if fm.fileExists(atPath: dst.path) || (try? fm.attributesOfItem(atPath: dst.path)) != nil {
                    try fm.removeItem(at: dst)
                }
                try fm.createSymbolicLink(at: dst, withDestinationURL: src)
                installed.append(name)
            }
            if installed.isEmpty {
                return .failure(NSError(domain: "VernierCLI", code: 1, userInfo: [
                    NSLocalizedDescriptionKey: VernierL10n.t("cli.error.missingHelpers")
                ]))
            }
            return .success(VernierL10n.t("cli.installedSummary", args: ["dir": binDir.path, "items": installed.joined(separator: ", ")]))
        } catch {
            return .failure(error)
        }
    }

    func canRebuildFromRepo(extraCandidates: [String] = []) -> String? {
        DeskProcessHelpers.findRebuildRepo(
            candidates: [repoPath] + extraCandidates + recentRepos,
            hasSyncScript: { FileManager.default.fileExists(atPath: $0) }
        )
    }

    func rebuildAndRelaunchFromRepo(extraCandidates: [String] = []) async -> Result<String, Error> {
        guard let sourceRepo = canRebuildFromRepo(extraCandidates: extraCandidates) else {
            return .failure(NSError(domain: "VernierRebuild", code: 1, userInfo: [
                NSLocalizedDescriptionKey: VernierL10n.t("alert.rebuild.repoNotFound.detail")
            ]))
        }
        let scriptPath = URL(fileURLWithPath: sourceRepo).appendingPathComponent("macos/sync-app.sh").path
        let runningDeskPID: Int32? = (ownsServer && childProcess?.isRunning == true) ? childProcess?.processIdentifier : nil
        let env = DeskProcessHelpers.buildRebuildEnvironment(
            baseEnv: ProcessInfo.processInfo.environment,
            home: FileManager.default.homeDirectoryForCurrentUser.path,
            appBundlePath: Bundle.main.bundlePath,
            appPID: ProcessInfo.processInfo.processIdentifier,
            deskPID: runningDeskPID
        )

        return await Task.detached(priority: .userInitiated) {
            let proc = Process()
            proc.executableURL = URL(fileURLWithPath: "/bin/bash")
            proc.arguments = [scriptPath, "--detached-swap"]
            proc.currentDirectoryURL = URL(fileURLWithPath: sourceRepo)
            proc.environment = env

            let pipe = Pipe()
            proc.standardOutput = pipe
            proc.standardError = pipe
            do {
                try proc.run()
                let data = pipe.fileHandleForReading.readDataToEndOfFile()
                proc.waitUntilExit()
                let out = String(data: data, encoding: .utf8) ?? ""
                if proc.terminationStatus == 0 {
                    return .success(out)
                }
                let tail = DeskProcessHelpers.tailLines(out)
                return .failure(NSError(domain: "VernierRebuild", code: Int(proc.terminationStatus), userInfo: [
                    NSLocalizedDescriptionKey: tail.isEmpty
                        ? VernierL10n.t("rebuild.error.exitCode", args: ["code": "\(proc.terminationStatus)"])
                        : tail
                ]))
            } catch {
                return .failure(error)
            }
        }.value
    }

    nonisolated static func probeDesk(baseURL: URL) async -> Bool {
        var req = URLRequest(url: baseURL)
        req.timeoutInterval = 0.9
        req.cachePolicy = .reloadIgnoringLocalCacheData
        let config = URLSessionConfiguration.ephemeral
        config.connectionProxyDictionary = [:]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        do {
            let (data, resp) = try await session.data(for: req)
            guard let http = resp as? HTTPURLResponse else {
                return false
            }
            return DeskProcessHelpers.isVernierProbeResponse(
                statusCode: http.statusCode,
                body: String(data: data, encoding: .utf8)
            )
        } catch {
            return false
        }
    }
}

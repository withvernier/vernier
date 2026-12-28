import AppKit
import Darwin
import Foundation
import WebKit

@MainActor
final class ProjectWindowRegistry {
    static let shared = ProjectWindowRegistry()

    nonisolated static let primaryPort = DeskProcessHelpers.defaultPort
    nonisolated static let reservedTutorialPort = 8792
    nonisolated static let portPoolRange: ClosedRange<Int> = 8793...8840
    nonisolated static let openReposDefaultsKey = VernierSettingsStore.Key.openRepos
    nonisolated static let demoKey = "__demo__"

    private(set) var controllersByRepo: [String: VernierProjectWindowController] = [:]
    private(set) var openOrder: [String] = []
    private(set) var recentActivationOrder: [String] = []
    private(set) var activeController: VernierProjectWindowController?
    private(set) var isTerminating = false

    weak var appDelegate: VernierAppDelegate?

    let settings: VernierSettingsStore
    let environment: [String: String]
    let autoStartOnOpen: Bool
    let directoryChecker: (String) -> Bool
    private let portAvailabilityChecker: (Int) -> Bool
    private let noteOpenedDocument: @MainActor (String) -> Void
    private let syncRecentDocuments: @MainActor ([String]) -> Void

    init(
        settings: VernierSettingsStore = .shared,
        environment: [String: String] = ProcessInfo.processInfo.environment,
        autoStartOnOpen: Bool = true,
        directoryExists: @escaping (String) -> Bool = ProjectWindowRegistry.directoryExists,
        isPortAvailable: @escaping (Int) -> Bool = ProjectWindowRegistry.isLocalTCPPortAvailable,
        noteOpenedDocument: @escaping @MainActor (String) -> Void = { VernierRecentDocuments.noteOpenedRepository($0) },
        syncRecentDocuments: @escaping @MainActor ([String]) -> Void = { VernierRecentDocuments.syncSavedRecentRepos($0) }
    ) {
        self.settings = settings
        self.environment = environment
        self.autoStartOnOpen = autoStartOnOpen
        self.directoryChecker = directoryExists
        self.portAvailabilityChecker = isPortAvailable
        self.noteOpenedDocument = noteOpenedDocument
        self.syncRecentDocuments = syncRecentDocuments
    }

    convenience init(
        defaults: UserDefaults,
        autoStartOnOpen: Bool = true,
        directoryExists: @escaping (String) -> Bool = ProjectWindowRegistry.directoryExists,
        isPortAvailable: @escaping (Int) -> Bool = ProjectWindowRegistry.isLocalTCPPortAvailable
    ) {
        self.init(
            settings: VernierSettingsStore(defaults: defaults),
            environment: [:],
            autoStartOnOpen: autoStartOnOpen,
            directoryExists: directoryExists,
            isPortAvailable: isPortAvailable,
            noteOpenedDocument: { _ in },
            syncRecentDocuments: { _ in }
        )
    }

    func attach(to delegate: VernierAppDelegate) {
        self.appDelegate = delegate
    }

    var activePorts: Set<Int> {
        Set(controllersByRepo.values.filter { !$0.isExternal }.map(\.port))
    }

    var hasRunningManagedDesk: Bool {
        controllersByRepo.values.contains { $0.hasRunningManagedDesk }
    }

    var orderedControllers: [VernierProjectWindowController] {
        openOrder.compactMap { controllersByRepo[$0] }
    }

    var openRepoPaths: [String] {
        openOrder.compactMap { key in
            guard let controller = controllersByRepo[key], controller.isLocalRepo else { return nil }
            return controller.repoPath
        }
    }

    var openTargets: [DeskTarget] {
        openOrder.compactMap { key in
            guard let controller = controllersByRepo[key], !controller.isDemo else { return nil }
            return controller.target
        }
    }

    var mostRecentController: VernierProjectWindowController? {
        if let keyWindow = NSApp.keyWindow,
           let matched = controller(forWindow: keyWindow) {
            return matched
        }
        if let active = activeController, controllersByRepo[active.registryKey] === active {
            return active
        }
        for key in recentActivationOrder {
            if let controller = controllersByRepo[key] {
                return controller
            }
        }
        return orderedControllers.last
    }

    func automationTarget(for request: VernierRoute, recents: [String]) -> VernierProjectWindowController? {
        if let key = request.project {
            if let open = orderedControllers.first(where: { $0.notificationWindow == .secondary(key) }) {
                return open.canAcceptDeskAutomation ? open : nil
            }
            if let profile = matchingRemoteProfile(forAutomationKey: key) {
                return openOrFocusRemote(profile: profile, projectID: profile.lastProjectID)
            }
            guard let known = recents.first(where: { VernierRoute.projectKey($0) == key }),
                  known.hasPrefix("/"), directoryChecker(known),
                  LegacyDataMigrator.canonicalPath(known) == known else { return nil }
            return openOrFocus(repoPath: known)
        }
        if let current = mostRecentController {
            if current.canAcceptDeskAutomation { return current }
            if current.isDemo && (request.action == .search || request.action == .show) { return current }
            return nil
        }
        let choices = VernierRecentDocuments.closedRecentRepos(allRecents: recents, openRepos: [])
        guard choices.count == 1 else { return nil }
        return openOrFocus(repoPath: choices[0])
    }

    func isRepoOpen(_ repoPath: String) -> Bool {
        controller(forRepoPath: repoPath) != nil
    }

    func controller(forRepoPath repoPath: String) -> VernierProjectWindowController? {
        let trimmed = repoPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        let canonical = LegacyDataMigrator.canonicalPath(trimmed)
        return controllersByRepo[canonical]
    }

    func controller(forWindow window: NSWindow) -> VernierProjectWindowController? {
        controllersByRepo.values.first { $0.window === window }
    }

    func controller(forNotificationWindow target: NotificationWindow) -> VernierProjectWindowController? {
        if target == .main {
            return mostRecentController
        }
        return controllersByRepo.values.first { $0.notificationWindow == target }
    }

    // MARK: - Opening, Focusing & Restoring Peer Windows

    @discardableResult
    func openOrFocus(repoPath: String, closeDemoIfPresent: Bool = false) -> VernierProjectWindowController? {
        let trimmed = repoPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return openOrFocusDemo() }

        guard directoryChecker(trimmed) else {
            presentWarning(
                title: VernierL10n.t("alert.repoNotFound.title"),
                detail: VernierL10n.t("alert.repoNotFound.detail", args: ["path": trimmed]),
                over: mostRecentController?.window
            )
            return nil
        }

        let canonical = LegacyDataMigrator.canonicalPath(trimmed)
        if let existing = controllersByRepo[canonical] {
            noteOpenedDocument(canonical)
            appDelegate?.dismissRecentLauncher()
            if autoStartOnOpen {
                existing.focusWindow()
            } else {
                markControllerActive(existing)
            }
            return existing
        }

        if closeDemoIfPresent, let demo = controllersByRepo[Self.demoKey] {
            closeController(demo)
        }

        let preferredPort = controllersByRepo.isEmpty
            ? settings.resolvePort(env: environment)
            : Self.primaryPort
        let port = Self.pickFreePort(
            excluding: activePorts,
            preferredPort: preferredPort,
            isPortAvailable: portAvailabilityChecker
        )
        guard port > 0 else {
            presentWarning(
                title: VernierL10n.t("alert.noFreePort.title"),
                detail: VernierL10n.t("alert.noFreePort.detail"),
                over: mostRecentController?.window
            )
            return nil
        }

        let defaultRepo = settings.defaultDataRepo
        let preferIsolated = (defaultRepo != canonical) && !controllersByRepo.isEmpty
        let deskManager = DeskProcessManager(
            repoPath: canonical,
            port: port,
            serverMode: .managed,
            preferIsolatedDataDir: preferIsolated,
            settings: settings
        )
        settings.saveLastRepoPath(canonical)
        noteOpenedDocument(canonical)

        return registerAndPresent(
            registryKey: canonical,
            repoPath: canonical,
            deskManager: deskManager
        )
    }

    @discardableResult
    func openOrFocusDemo() -> VernierProjectWindowController? {
        if let existing = controllersByRepo[Self.demoKey] {
            if autoStartOnOpen {
                existing.focusWindow()
            } else {
                markControllerActive(existing)
            }
            return existing
        }

        let preferredPort = controllersByRepo.isEmpty
            ? settings.resolvePort(env: environment)
            : Self.primaryPort
        let port = Self.pickFreePort(
            excluding: activePorts,
            preferredPort: preferredPort,
            isPortAvailable: portAvailabilityChecker
        )
        guard port > 0 else {
            presentWarning(
                title: VernierL10n.t("alert.noFreePort.title"),
                detail: VernierL10n.t("alert.noFreePort.detail"),
                over: mostRecentController?.window
            )
            return nil
        }

        let deskManager = DeskProcessManager(
            repoPath: "",
            port: port,
            serverMode: .managed,
            preferIsolatedDataDir: false,
            settings: settings
        )
        return registerAndPresent(
            registryKey: Self.demoKey,
            repoPath: "",
            deskManager: deskManager
        )
    }

    @discardableResult
    func openOrFocusExternal(url: URL) -> VernierProjectWindowController? {
        let profile = existingOrMigratedRemoteProfile(for: url)
        return openOrFocusRemote(profile: profile, projectID: profile.lastProjectID, persistProfile: false)
    }

    func restoreWindowsOnLaunch(envRepo: String? = ProcessInfo.processInfo.environment["VRN_DESK_REPO"]) {
        syncRecentDocuments(settings.existingRecentRepos())
        if let envURLRaw = environment["VRN_DESK_URL"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !envURLRaw.isEmpty,
           let envURL = DeskProcessHelpers.validatedHTTPURL(envURLRaw) {
            _ = openOrFocusExternal(url: envURL)
            return
        }
        if let env = envRepo?.trimmingCharacters(in: .whitespacesAndNewlines),
           !env.isEmpty, directoryChecker(env) {
            _ = openOrFocus(repoPath: env)
            return
        }
        if let savedTargets = settings.openTargets {
            restorePersistedTargets(savedTargets)
            return
        }
        if settings.resolveServerMode(env: environment) == .external {
            _ = openOrFocusExternal(url: settings.resolveExternalURL(env: environment))
            return
        }

        let persisted = Self.loadPersistedOpenRepos(
            defaults: settings.defaults,
            envRepo: envRepo,
            directoryExists: directoryChecker
        )
        if persisted.isEmpty {
            presentLauncherOrDemo()
            return
        }

        for repo in persisted {
            _ = openOrFocus(repoPath: repo)
        }
    }

    func handleSystemDidWakeAll() async {
        for controller in orderedControllers {
            await controller.handleSystemDidWake()
        }
    }

    func markControllerActive(_ controller: VernierProjectWindowController) {
        guard controllersByRepo[controller.registryKey] === controller else { return }
        if activeController === controller && recentActivationOrder.first == controller.registryKey {
            return
        }
        activeController = controller
        recentActivationOrder.removeAll { $0 == controller.registryKey }
        recentActivationOrder.insert(controller.registryKey, at: 0)
        if controller.isLocalRepo {
            settings.saveLastRepoPath(controller.repoPath)
        }
        appDelegate?.rebuildRecentReposMenu()
        appDelegate?.rebuildRemoteServersMenu()
        appDelegate?.rebuildStatusBarMenu()
        appDelegate?.updateDockBadge()
        appDelegate?.publishWidgetSnapshot()
    }

    func closeController(_ controller: VernierProjectWindowController) {
        controller.window.close()
        handleControllerClosed(controller)
    }

    func handleControllerClosed(_ controller: VernierProjectWindowController) {
        guard controllersByRepo[controller.registryKey] === controller else { return }
        controllersByRepo.removeValue(forKey: controller.registryKey)
        openOrder.removeAll { $0 == controller.registryKey }
        recentActivationOrder.removeAll { $0 == controller.registryKey }

        if activeController === controller {
            activeController = recentActivationOrder.compactMap { controllersByRepo[$0] }.first
                ?? orderedControllers.last
        }

        if !isTerminating {
            persistCurrentOpenRepos()
        }
        appDelegate?.rebuildRecentReposMenu()
        appDelegate?.rebuildRemoteServersMenu()
        appDelegate?.rebuildStatusBarMenu()
        appDelegate?.updateDockBadge()
        appDelegate?.publishWidgetSnapshot()
    }

    @discardableResult
    func stopAllForTermination(graceSeconds: TimeInterval = DeskLifecyclePolicy.stopGraceSeconds) -> Task<Void, Never>? {
        if isTerminating {
            return nil
        }
        isTerminating = true
        persistCurrentOpenRepos()
        let all = orderedControllers
        controllersByRepo.removeAll()
        openOrder.removeAll()
        recentActivationOrder.removeAll()
        activeController = nil
        let handles = all.compactMap { $0.detachDeskForShutdown() }
        return DeskProcessShutdown.schedule(handles, graceSeconds: graceSeconds)
    }

    // MARK: - Notification Routing Across Peer Windows

    func forEachNotificationWindow(_ visit: (NotificationWindow, WKWebView) -> Void) {
        for controller in orderedControllers where controller.canReceiveNotifications {
            visit(controller.notificationWindow, controller.webView)
        }
    }

    func openNotification(
        in destination: NotificationWindow,
        code: String?,
        encodeJSJSON: (Any) -> String?
    ) {
        guard let controller = controller(forNotificationWindow: destination) else { return }
        controller.focusWindow()
        guard controller.canReceiveNotifications,
              let code, !code.isEmpty,
              let encoded = encodeJSJSON("open:\(code)") else { return }
        controller.webView.evaluateJavaScript(
            "window.__vernierNativeCommand && window.__vernierNativeCommand(\(encoded))"
        )
    }

    // MARK: - Pure Helpers (Port Allocation, Persistence, Paths)

    nonisolated static func externalKey(for url: URL) -> String {
        "__external__:\(url.absoluteString)"
    }

    nonisolated static func directoryExists(_ path: String) -> Bool {
        var isDir: ObjCBool = false
        return FileManager.default.fileExists(atPath: path, isDirectory: &isDir) && isDir.boolValue
    }

    nonisolated static func pickFreePort(
        excluding usedPorts: Set<Int>,
        preferredPort: Int = primaryPort,
        isPortAvailable: (Int) -> Bool = isLocalTCPPortAvailable
    ) -> Int {
        var blocked = usedPorts
        blocked.insert(reservedTutorialPort)

        var candidates: [Int] = []
        if DeskProcessHelpers.validPortRange.contains(preferredPort),
           preferredPort != reservedTutorialPort {
            candidates.append(preferredPort)
        }
        if !candidates.contains(primaryPort) {
            candidates.append(primaryPort)
        }
        for port in portPoolRange where !candidates.contains(port) {
            candidates.append(port)
        }

        for candidate in candidates where !blocked.contains(candidate) {
            if isPortAvailable(candidate) {
                return candidate
            }
        }
        return 0
    }

    nonisolated static func isLocalTCPPortAvailable(_ port: Int) -> Bool {
        guard DeskProcessHelpers.validPortRange.contains(port) else { return false }
        let fd = Darwin.socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { return false }
        defer { Darwin.close(fd) }
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = in_port_t(UInt16(port).bigEndian)
        addr.sin_addr = in_addr(s_addr: inet_addr("127.0.0.1"))
        let res = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        return res == 0
    }

    nonisolated static func loadPersistedOpenRepos(
        defaults: UserDefaults = .standard,
        legacyRepoPath: String? = nil,
        envRepo: String? = ProcessInfo.processInfo.environment["VRN_DESK_REPO"],
        directoryExists: (String) -> Bool = ProjectWindowRegistry.directoryExists,
        canonicalizer: (String) -> String = LegacyDataMigrator.canonicalPath
    ) -> [String] {
        if let env = envRepo?.trimmingCharacters(in: .whitespacesAndNewlines),
           !env.isEmpty, directoryExists(env) {
            return [canonicalizer(env)]
        }

        if let saved = defaults.stringArray(forKey: openReposDefaultsKey) {
            var seen: Set<String> = []
            var resolved: [String] = []
            for raw in saved {
                let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !trimmed.isEmpty, directoryExists(trimmed) else { continue }
                let canonical = canonicalizer(trimmed)
                if seen.insert(canonical).inserted {
                    resolved.append(canonical)
                }
            }
            return resolved
        }

        let fallback = (legacyRepoPath ?? defaults.string(forKey: VernierSettingsStore.Key.repoPath) ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        if !fallback.isEmpty, directoryExists(fallback) {
            return [canonicalizer(fallback)]
        }
        return []
    }

    nonisolated static func persistOpenRepos(_ repos: [String], defaults: UserDefaults = .standard) {
        defaults.set(repos, forKey: openReposDefaultsKey)
    }

    // MARK: - Internals

    func registerAndPresent(
        registryKey: String,
        repoPath: String,
        target: DeskTarget? = nil,
        remoteProfile: RemoteServerProfile? = nil,
        deskManager: DeskProcessManager?,
        secretStore: VernierSecretStore = VernierKeychain.shared
    ) -> VernierProjectWindowController {
        let controller = VernierProjectWindowController(
            registryKey: registryKey,
            repoPath: repoPath,
            target: target,
            remoteProfile: remoteProfile,
            deskManager: deskManager,
            secretStore: secretStore,
            cascadeIndex: controllersByRepo.count,
            appDelegate: appDelegate,
            onActivate: { [weak self] activated in
                self?.markControllerActive(activated)
            },
            onClose: { [weak self] closed in
                self?.handleControllerClosed(closed)
            }
        )
        controllersByRepo[registryKey] = controller
        openOrder.append(registryKey)
        activeController = controller
        recentActivationOrder.removeAll { $0 == registryKey }
        recentActivationOrder.insert(registryKey, at: 0)
        persistCurrentOpenRepos()

        appDelegate?.dismissRecentLauncher()
        if autoStartOnOpen {
            controller.showAndStart()
        }
        appDelegate?.rebuildRecentReposMenu()
        appDelegate?.rebuildRemoteServersMenu()
        appDelegate?.rebuildStatusBarMenu()
        appDelegate?.updateDockBadge()
        appDelegate?.publishWidgetSnapshot()
        return controller
    }

    func persistCurrentOpenRepos() {
        Self.persistOpenRepos(openRepoPaths, defaults: settings.defaults)
        settings.openTargets = openTargets
    }

    private func presentWarning(title: String, detail: String, over window: NSWindow?) {
        guard appDelegate != nil else { return }
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = title
        alert.informativeText = detail
        alert.addButton(withTitle: VernierL10n.t("common.ok"))
        if let window, window.isVisible {
            alert.beginSheetModal(for: window)
        } else {
            alert.runModal()
        }
    }
}

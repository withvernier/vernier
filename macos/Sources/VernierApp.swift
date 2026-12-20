import AppKit
import Foundation
import ServiceManagement
@preconcurrency import UserNotifications
import WebKit

enum LaunchAtLoginResult {
    case enabled
    case requiresApproval
    case disabled
    case fallbackLaunchAgent(enabled: Bool)
    case fallbackPreferenceOnly(enabled: Bool, reason: String)
}

struct MenuQueueItem {
    let code: String
    let title: String
    let subtitle: String
}

@main
@MainActor
final class VernierAppDelegate: NSObject, NSApplicationDelegate {
    let windowRegistry = ProjectWindowRegistry.shared
    lazy var spotlight = VernierSpotlight()
    var meetingRecorder: VernierMeetingRecorder?
    let globalShortcut = VernierGlobalShortcut()
    var automationObservers: [NSObjectProtocol] = []
    var pendingDraftIDs: Set<String> = []
    private var startupRoutes: [VernierRoute]? = []
    var isRebuilding = false
    var statusItem: NSStatusItem?
    var recentReposMenu: NSMenu?
    var launchAtLoginMenuItem: NSMenuItem?
    var isStatusMenuOpen = false
    var hasDeferredStatusMenuRebuild = false
    var notificationsAuthorized = false
    private var sigtermSource: DispatchSourceSignal?
    private var sigintSource: DispatchSourceSignal?
    private let wakeObserver = DeskWakeObserver()
    private var recentLauncher: VernierRecentLauncherController?
    private var terminationReplyReady = false
    private var isAwaitingTerminationShutdown = false

    var activeController: VernierProjectWindowController? {
        windowRegistry.mostRecentController
    }

    var notificationsUserEnabled: Bool {
        get { VernierSettingsStore.shared.notificationsEnabled }
        set { VernierSettingsStore.shared.notificationsEnabled = newValue }
    }

    static func main() {
        let app = NSApplication.shared
        let delegate = VernierAppDelegate()
        app.delegate = delegate
        app.setActivationPolicy(.regular)
        app.run()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        setupSignalHandlers()
        windowRegistry.attach(to: self)
        setupWakeObserver()
        let registered = globalShortcut.select(.saved())
        buildMainMenu()
        setupStatusBarItem()
        setupNotifications()
        windowRegistry.restoreWindowsOnLaunch()
        let routes = startupRoutes ?? []
        startupRoutes = nil
        observeExtensions()
        #if VERNIER_EXTENSIONS
        VernierExtensions.start()
        #endif
        NotificationCenter.default.post(name: Notification.Name("Vernier.ExtensionsReady"), object: nil)
        publishWidgetSnapshot()
        for request in routes { route(request) }
        if !registered {
            automationWarning("Global Search shortcut unavailable. Choose another in Desk.",
                              "Сочетание для поиска занято. Выберите другое в меню «Стол».")
        }
        NSApp.activate(ignoringOtherApps: true)
    }

    func applicationDidBecomeActive(_ notification: Notification) {
        guard startupRoutes == nil, !(NSApp.keyWindow is SpotlightWindow) else { return }
        NotificationCenter.default.post(name: Notification.Name("Vernier.ExtensionsReady"), object: nil)
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if terminationReplyReady { return .terminateNow }
        if isAwaitingTerminationShutdown { return .terminateLater }
        _ = windowRegistry.stopAllForTermination()
        guard DeskProcessShutdown.hasPendingTasks else {
            terminationReplyReady = true
            return .terminateNow
        }
        isAwaitingTerminationShutdown = true
        DeskProcessShutdown.notifyOnMainRunLoopWhenIdle { [weak self] in
            MainActor.assumeIsolated {
                self?.terminationReplyReady = true
                self?.isAwaitingTerminationShutdown = false
                NSApp.reply(toApplicationShouldTerminate: true)
            }
        }
        return .terminateLater
    }

    func applicationWillTerminate(_ notification: Notification) {
        meetingRecorder?.finishOnTermination()
        globalShortcut.stop()
        automationObservers.forEach { NotificationCenter.default.removeObserver($0) }
        automationObservers.removeAll()
        wakeObserver.stop()
        sigtermSource?.cancel()
        sigtermSource = nil
        sigintSource?.cancel()
        sigintSource = nil
        windowRegistry.stopAllForTermination()
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if let target = windowRegistry.mostRecentController {
            target.focusWindow()
        } else if hasSavedRecentRepos() {
            presentRecentLauncher()
        } else {
            menuChooseRepository()
        }
        NSApp.activate(ignoringOtherApps: true)
        return true
    }

    func application(_ sender: NSApplication, open urls: [URL]) {
        for url in urls {
            guard let request = VernierRoute.parse(url) else { continue }
            if startupRoutes != nil { startupRoutes?.append(request) }
            else { route(request) }
        }
        let paths = VernierRecentDocuments.normalizeFolderURLs(urls)
        guard !paths.isEmpty else { return }
        for path in paths {
            _ = windowRegistry.openOrFocus(repoPath: path, closeDemoIfPresent: true)
        }
        NSApp.activate(ignoringOtherApps: true)
    }

    func application(_ sender: NSApplication, openFile filename: String) -> Bool {
        let paths = VernierRecentDocuments.normalizeFolderURLs([URL(fileURLWithPath: filename)])
        guard let first = paths.first else { return false }
        let opened = windowRegistry.openOrFocus(repoPath: first, closeDemoIfPresent: true) != nil
        if opened {
            NSApp.activate(ignoringOtherApps: true)
        }
        return opened
    }

    func applicationDockMenu(_ sender: NSApplication) -> NSMenu? {
        VernierRecentDocuments.makeDockMenu(registry: windowRegistry, target: self)
    }

    @objc func dockMenuOpenRepo(_ sender: NSMenuItem) {
        guard let path = sender.representedObject as? String, !path.isEmpty else { return }
        _ = windowRegistry.openOrFocus(repoPath: path, closeDemoIfPresent: true)
        NSApp.activate(ignoringOtherApps: true)
    }

    func hasSavedRecentRepos() -> Bool {
        !VernierRecentDocuments.closedRecentRepos(
            allRecents: DeskProcessManager.savedRecentRepos,
            openRepos: windowRegistry.openRepoPaths
        ).isEmpty
    }

    func presentRecentLauncher() {
        let entries = VernierRecentDocuments.buildDockMenuEntries(
            openRepos: windowRegistry.openRepoPaths,
            allRecents: DeskProcessManager.savedRecentRepos
        )
        let launcher = recentLauncher ?? VernierRecentLauncherController(
            onOpenRepo: { [weak self] path in
                _ = self?.windowRegistry.openOrFocus(repoPath: path, closeDemoIfPresent: true)
            },
            onChooseFolder: { [weak self] in
                self?.menuChooseRepository()
            },
            onOpenDemo: { [weak self] in
                _ = self?.windowRegistry.openOrFocusDemo()
            }
        )
        self.recentLauncher = launcher
        launcher.show(recentRepos: entries.closedRecents)
    }

    func dismissRecentLauncher() {
        recentLauncher?.dismiss()
    }

    func resetRecentLauncherForLocaleChange() {
        let wasVisible = recentLauncher?.isVisible == true
        recentLauncher?.dismiss()
        recentLauncher = nil
        if wasVisible {
            presentRecentLauncher()
        }
    }

    private func setupSignalHandlers() {
        func observe(_ sig: Int32) -> DispatchSourceSignal {
            signal(sig, SIG_IGN)
            let source = DispatchSource.makeSignalSource(signal: sig, queue: .global(qos: .userInitiated))
            source.setEventHandler {
                let mainRunLoop = CFRunLoopGetMain()
                CFRunLoopPerformBlock(mainRunLoop, CFRunLoopMode.commonModes.rawValue) {
                    MainActor.assumeIsolated { NSApp.terminate(nil) }
                }
                CFRunLoopWakeUp(mainRunLoop)
            }
            source.resume()
            return source
        }
        sigtermSource = observe(SIGTERM)
        sigintSource = observe(SIGINT)
    }

    private func setupWakeObserver() {
        wakeObserver.start { [weak self] in
            guard let self, !self.isRebuilding else { return }
            await self.windowRegistry.handleSystemDidWakeAll()
        }
    }

    func updateDockBadge() {
        let total = windowRegistry.orderedControllers.reduce(0) { $0 + max(0, $1.dockBadgeCount) }
        NSApp.dockTile.badgeLabel = total > 0 ? "\(total)" : nil
    }

    func handleNotifyDismissMessage(_ body: Any, source: NotificationWindow) {
        let rawIds: [String]
        if let dict = body as? [String: Any] {
            rawIds = (dict["ids"] as? [Any])?.compactMap { $0 as? String }
                ?? (dict["id"] as? String).map { [$0] } ?? []
        } else if let list = body as? [Any] {
            rawIds = list.compactMap { $0 as? String }
        } else {
            rawIds = (body as? String).map { [$0] } ?? []
        }
        dismissNotifications(ids: rawIds.compactMap(source.identifier))
    }

    func dismissNotifications(ids: [String]) {
        guard !ids.isEmpty, Bundle.main.bundleIdentifier != nil else { return }
        let center = UNUserNotificationCenter.current()
        center.removeDeliveredNotifications(withIdentifiers: ids)
        center.removePendingNotificationRequests(withIdentifiers: ids)
    }

    // MARK: - macOS Login Item (SMAppService + Unsigned Build Fallback)

    func isRunningInsideAppBundle() -> Bool {
        Bundle.main.bundleIdentifier != nil
            && Bundle.main.bundleURL.pathExtension.lowercased() == "app"
    }

    private func fallbackLaunchAgentURL() -> URL? {
        guard let bundleID = Bundle.main.bundleIdentifier, !bundleID.isEmpty else {
            return nil
        }
        return FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/LaunchAgents", isDirectory: true)
            .appendingPathComponent("\(bundleID).login-item.plist")
    }

    private func hasFallbackLaunchAgent() -> Bool {
        guard let url = fallbackLaunchAgentURL() else { return false }
        return FileManager.default.fileExists(atPath: url.path)
    }

    private func installFallbackLaunchAgent() -> Bool {
        guard isRunningInsideAppBundle(),
              let bundleID = Bundle.main.bundleIdentifier,
              let plistURL = fallbackLaunchAgentURL() else {
            return false
        }
        let payload: [String: Any] = [
            "Label": "\(bundleID).login-item",
            "ProgramArguments": ["/usr/bin/open", "-a", Bundle.main.bundleURL.path],
            "RunAtLoad": true,
            "ProcessType": "Interactive",
        ]
        do {
            let dir = plistURL.deletingLastPathComponent()
            try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
            let data = try PropertyListSerialization.data(
                fromPropertyList: payload,
                format: .xml,
                options: 0
            )
            try data.write(to: plistURL, options: .atomic)
            return true
        } catch {
            VernierLog.app.error("Login item fallback LaunchAgent write failed: \(error.localizedDescription, privacy: .public)")
            return false
        }
    }

    private func removeFallbackLaunchAgent() {
        guard let plistURL = fallbackLaunchAgentURL() else { return }
        if FileManager.default.fileExists(atPath: plistURL.path) {
            try? FileManager.default.removeItem(at: plistURL)
        }
    }

    var isLaunchAtLoginEnabled: Bool {
        guard isRunningInsideAppBundle() else {
            return VernierSettingsStore.shared.launchAtLogin
        }
        let status = SMAppService.mainApp.status
        if status == .enabled || status == .requiresApproval {
            return true
        }
        return hasFallbackLaunchAgent()
    }

    func launchAtLoginStatusDescription() -> String {
        guard isRunningInsideAppBundle() else {
            return VernierSettingsStore.shared.launchAtLogin
                ? VernierL10n.t("login.status.outsideAppSaved")
                : VernierL10n.t("login.status.disabled")
        }
        switch SMAppService.mainApp.status {
        case .enabled:
            return VernierL10n.t("login.status.enabledSMAppService")
        case .requiresApproval:
            return VernierL10n.t("login.status.requiresApproval")
        case .notRegistered, .notFound:
            return hasFallbackLaunchAgent()
                ? VernierL10n.t("login.status.enabledLaunchAgent")
                : VernierL10n.t("login.status.disabled")
        @unknown default:
            return hasFallbackLaunchAgent()
                ? VernierL10n.t("login.status.enabled")
                : VernierL10n.t("login.status.disabled")
        }
    }

    func applyLaunchAtLogin(_ enabled: Bool) -> LaunchAtLoginResult {
        VernierSettingsStore.shared.launchAtLogin = enabled
        guard isRunningInsideAppBundle() else {
            return .fallbackPreferenceOnly(
                enabled: enabled,
                reason: VernierL10n.t("login.outsideAppReason")
            )
        }

        let service = SMAppService.mainApp
        if enabled {
            do {
                try service.register()
                removeFallbackLaunchAgent()
                return service.status == .requiresApproval ? .requiresApproval : .enabled
            } catch {
                VernierLog.app.warning("Login item SMAppService.register fallback: \(error.localizedDescription, privacy: .public)")
                if installFallbackLaunchAgent() {
                    return .fallbackLaunchAgent(enabled: true)
                }
                return .fallbackPreferenceOnly(enabled: true, reason: error.localizedDescription)
            }
        }

        var smError: Error?
        let currentStatus = service.status
        if currentStatus == .enabled || currentStatus == .requiresApproval {
            do {
                try service.unregister()
            } catch {
                smError = error
                VernierLog.app.warning("Login item SMAppService.unregister fallback: \(error.localizedDescription, privacy: .public)")
            }
        }
        let hadFallback = hasFallbackLaunchAgent()
        removeFallbackLaunchAgent()
        if let smError {
            return hadFallback
                ? .fallbackLaunchAgent(enabled: false)
                : .fallbackPreferenceOnly(enabled: false, reason: smError.localizedDescription)
        }
        return .disabled
    }

    func openLoginItemsSystemSettings() {
        SMAppService.openSystemSettingsLoginItems()
    }

    func syncLaunchAtLoginMenuItem() {
        launchAtLoginMenuItem?.state = isLaunchAtLoginEnabled ? .on : .off
    }

    // MARK: - Active Agent Run Detection

    struct DeskProcessRow: Sendable {
        let pid: Int32
        let ppid: Int32
        let stat: String
        let comm: String
    }

    nonisolated private static let ignoredDeskChildProcessNames: Set<String> = [
        "postgres", "pg_ctl", "initdb", "pg_isready", "pg_config", "pg_dump", "pg_restore", "psql",
        "git", "git-remote-https", "git-remote-http", "ssh", "lsof", "ps", "osascript", "open", "afplay",
    ]

    nonisolated static func parseProcessTable(_ output: String) -> [DeskProcessRow] {
        var rows: [DeskProcessRow] = []
        for rawLine in output.split(whereSeparator: \.isNewline) {
            let trimmed = rawLine.trimmingCharacters(in: .whitespaces)
            guard !trimmed.isEmpty else { continue }
            let parts = trimmed.split(maxSplits: 3, omittingEmptySubsequences: true, whereSeparator: { $0.isWhitespace })
            guard parts.count == 4, let pid = Int32(parts[0]), let ppid = Int32(parts[1]) else { continue }
            rows.append(DeskProcessRow(pid: pid, ppid: ppid, stat: String(parts[2]), comm: String(parts[3]).trimmingCharacters(in: .whitespaces)))
        }
        return rows
    }

    nonisolated static func normalizedProcessName(_ comm: String) -> String {
        URL(fileURLWithPath: comm).lastPathComponent.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "()"))
    }

    nonisolated static func countDeskChildAgentProcesses(in rows: [DeskProcessRow], appPID: Int32, bundlePath: String, resolvedBundlePath: String) -> Int {
        let bundledDeskPaths = Set([
            URL(fileURLWithPath: bundlePath).appendingPathComponent("Contents/Helpers/vrn-desk").path,
            URL(fileURLWithPath: resolvedBundlePath).appendingPathComponent("Contents/Helpers/vrn-desk").path,
        ])
        var deskPIDs: Set<Int32> = []
        for row in rows where !row.stat.hasPrefix("Z") {
            let name = normalizedProcessName(row.comm)
            if (row.ppid == appPID && name == "vrn-desk") || bundledDeskPaths.contains(row.comm) {
                deskPIDs.insert(row.pid)
            }
        }
        guard !deskPIDs.isEmpty else { return 0 }

        var count = 0
        for row in rows where deskPIDs.contains(row.ppid) && !row.stat.hasPrefix("Z") {
            if row.comm.lowercased().hasPrefix("postgres:") { continue }
            let name = normalizedProcessName(row.comm)
            if !name.isEmpty && !ignoredDeskChildProcessNames.contains(name) {
                count += 1
            }
        }
        return count
    }

    nonisolated static func inspectDeskChildAgentProcessCount(appPID: Int32, bundlePath: String, resolvedBundlePath: String) -> Int {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/bin/ps")
        proc.arguments = ["-axo", "pid=,ppid=,stat=,comm="]
        let pipe = Pipe()
        proc.standardOutput = pipe
        proc.standardError = FileHandle.nullDevice
        do {
            try proc.run()
            try? pipe.fileHandleForWriting.close()
            let data = pipe.fileHandleForReading.readDataToEndOfFile()
            try? pipe.fileHandleForReading.close()
            proc.waitUntilExit()
            guard proc.terminationStatus == 0, let output = String(data: data, encoding: .utf8) else { return 0 }
            let rows = parseProcessTable(output)
            return countDeskChildAgentProcesses(in: rows, appPID: appPID, bundlePath: bundlePath, resolvedBundlePath: resolvedBundlePath)
        } catch {
            try? pipe.fileHandleForWriting.close()
            try? pipe.fileHandleForReading.close()
            return 0
        }
    }

    func uiReportedActiveRunsCount() -> Int {
        windowRegistry.orderedControllers.reduce(0) { sum, controller in
            sum + max(controller.menuActiveRunItems.count, controller.statusReportedActiveRunsCount ?? 0)
        }
    }

    func resolveActiveAgentRunsCount() async -> Int {
        let uiCount = uiReportedActiveRunsCount()
        let appPID = ProcessInfo.processInfo.processIdentifier
        let bundlePath = Bundle.main.bundlePath
        let resolvedBundlePath = Bundle.main.bundleURL.resolvingSymlinksInPath().path
        let procCount = await Task.detached(priority: .userInitiated) {
            Self.inspectDeskChildAgentProcessCount(appPID: appPID, bundlePath: bundlePath, resolvedBundlePath: resolvedBundlePath)
        }.value
        return max(uiCount, procCount)
    }

    func formatActiveRunsCount(_ count: Int, locale: String? = nil) -> String {
        VernierL10n.formatActiveRunsCount(count, locale: locale)
    }
}


extension VernierAppDelegate {
    @objc func menuRecordConversation() {
        conversationRecorder().showFloatingRecorder()
    }

    @objc func menuImportMeetingAudio() {
        conversationRecorder().showAudioImporter()
    }

    func addMeetingCommands(to menu: NSMenu, locale: String?) {
        let recordConversation = menu.addCommand(VernierMeetingRecorder.title(locale: locale),
                                                     symbol: "mic", action: #selector(menuRecordConversation))
        recordConversation.target = self
        let importAudio = VernierL10n.currentLocale(storedOverride: locale) == "ru" ? "Открыть аудио для расшифровки…" : "Open Audio for Transcription…"
        menu.addCommand(importAudio, symbol: "waveform", action: #selector(menuImportMeetingAudio)).target = self
    }

    private func conversationRecorder() -> VernierMeetingRecorder {
        if let meetingRecorder { return meetingRecorder }
        let recorder = VernierMeetingRecorder()
        recorder.signalDestination = { [weak self] in
            guard let project = self?.activeController, project.isLocalRepo, !project.isDemo else { return nil }
            return { [weak project] file, id in await project?.ingestMeetingTranscript(file, id: id) == true }
        }
        meetingRecorder = recorder
        return recorder
    }
}

extension VernierProjectWindowController {
    func ingestMeetingTranscript(_ file: URL, id: String) async -> Bool {
        guard isLocalRepo, let origin = automationOrigin else { return false }
        let markdown: String
        do {
            markdown = try String(contentsOf: file, encoding: .utf8)
        } catch {
            VernierLog.app.error("Failed to read meeting transcript: \(error.localizedDescription, privacy: .public)")
            return false
        }
        guard markdown.split(separator: "\n").count > 1 else { return false }
        let title = VernierMeetingRecorder.title()
        let script = """
        if (location.origin !== expectedOrigin) return false;
        const bytes = new TextEncoder();
        const parts = [];
        let chunk = '';
        for (const line of body.split('\\n')) {
            const next = chunk + line + '\\n';
            if (bytes.encode(JSON.stringify(next)).length <= 112 * 1024) chunk = next;
            else {
                if (!chunk || bytes.encode(JSON.stringify(line)).length > 112 * 1024) return false;
                parts.push(chunk);
                chunk = line + '\\n';
            }
        }
        if (chunk.trim()) parts.push(chunk);
        for (let i = 0; i < parts.length; i++) {
            const root = 'vernier-recorder:' + id;
            const payload = {
                channel: 'messenger', external_id: i ? `${root}:${i}` : root,
                sender: 'Vernier Recorder · GigaAM-v4', sender_kind: 'external_ai', private: true,
                title: parts.length > 1 ? `${title} (${i + 1}/${parts.length})` : title, body: parts[i]
            };
            if (i) payload.parent_external_id = root;
            const response = await fetch('/api/ingest', {
                method: 'POST', credentials: 'same-origin', redirect: 'error',
                headers: { 'X-VRN-Desk': '1', 'Content-Type': 'application/json' },
                body: JSON.stringify(payload)
            });
            if (!response.ok) return false;
            const accepted = await response.json();
            if (!accepted.letter_id || accepted.confidentiality !== 'private' || accepted.integrity !== 'untrusted') return false;
        }
        return parts.length > 0;
        """
        do {
            let result = try await webView.callAsyncJavaScript(
                script, arguments: ["expectedOrigin": origin, "id": id, "title": title, "body": markdown], contentWorld: .page
            )
            return result as? Bool == true
        } catch {
            VernierLog.bridge.error("Meeting transcript ingest JS call failed: \(error.localizedDescription, privacy: .public)")
            return false
        }
    }
}

enum MeetingRecorderError: LocalizedError {
    case recordingFailed, logFailed, lineFormat, emptyLine

    var errorDescription: String? {
        switch self {
        case .recordingFailed: VernierMeetingRecorder.localized("Не удалось начать запись с микрофона.", "Could not start recording from the microphone.")
        case .lineFormat: VernierMeetingRecorder.localized("Не удалось настроить аудиовыход.", "Could not configure system audio capture.")
        case .emptyLine: VernierMeetingRecorder.localized("Аудиовыход не передал данные. Проверьте доступ Vernier к системному аудио.", "System audio delivered no data. Check Vernier’s system audio recording permission.")
        case .logFailed: VernierMeetingRecorder.localized("Не удалось открыть журнал обработки.", "Could not open the transcription log.")
        }
    }
}

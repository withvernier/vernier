import AppKit
import CryptoKit
import Foundation
import WebKit

let kProjectWindowScriptHandlers: [String] = [
    "vernierTheme",
    "vernierWindow",
    "vernierBadge",
    "vernierSettings",
    "vernierMenuState",
    "vernierStatus",
    "vernierLauncher",
    "vernierRebuildApp",
    "vernierInstallCLI",
    "vernierSetLocale",
    "vernierLocale",
] + NotificationWindow.handlers

@MainActor
private final class WeakProjectScriptHandler: NSObject, WKScriptMessageHandler {
    weak var target: VernierProjectWindowController?

    init(target: VernierProjectWindowController) {
        self.target = target
    }

    func userContentController(
        _ userContentController: WKUserContentController,
        didReceive message: WKScriptMessage
    ) {
        target?.handleScriptMessage(message)
    }
}

@MainActor
final class VernierProjectWindowController: NSObject, NSWindowDelegate {
    let registryKey: String
    let repoPath: String
    let displayName: String
    let notificationWindow: NotificationWindow
    let deskManager: DeskProcessManager
    let window: NSWindow
    let webView: WKWebView

    weak var appDelegate: VernierAppDelegate?

    var activeDeskURL: URL?
    var isShowingBootScreen = false
    var menuProjectName: String
    var currentBranch: String?
    var menuPendingItems: [MenuQueueItem] = []
    var menuActiveRunItems: [MenuQueueItem] = []
    var statusReportedActiveRunsCount: Int?
    var coordinatorMenuState = CoordinatorMenuState()
    var isCoordinatorSyncing = false
    var dockBadgeCount = 0

    var automationTasks: [UUID: Task<Void, Never>] = [:]
    private var bootTask: Task<Void, Never>?
    private var bootGeneration: UInt64 = 0
    private var onActivate: ((VernierProjectWindowController) -> Void)?
    private var onClose: ((VernierProjectWindowController) -> Void)?
    private var didClose = false
    private var unifiedToolbar: NSToolbar?
    private var isFullScreenTransitioningOrActive = false

    var port: Int { deskManager.port }
    var isDemo: Bool { registryKey == ProjectWindowRegistry.demoKey }
    var isExternal: Bool { deskManager.serverMode == .external }
    var isLocalRepo: Bool { !repoPath.isEmpty && !isExternal }
    var isFullScreenEffective: Bool {
        isFullScreenTransitioningOrActive || window.styleMask.contains(.fullScreen)
    }

    var canReceiveNotifications: Bool { isDeskReadyForNativeCommands }

    var isDeskReadyForNativeCommands: Bool {
        activeDeskURL != nil && !isShowingBootScreen && webView.url.map(isActiveDeskOrigin) == true
    }

    init(
        registryKey: String,
        repoPath: String,
        deskManager: DeskProcessManager,
        cascadeIndex: Int = 0,
        appDelegate: VernierAppDelegate? = nil,
        onActivate: ((VernierProjectWindowController) -> Void)? = nil,
        onClose: ((VernierProjectWindowController) -> Void)? = nil
    ) {
        self.registryKey = registryKey
        self.repoPath = repoPath
        self.deskManager = deskManager
        self.appDelegate = appDelegate
        self.onActivate = onActivate
        self.onClose = onClose
        self.notificationWindow = .project(registryKey)

        let label = Self.makeDisplayName(repoPath: repoPath, deskManager: deskManager)
        self.displayName = label
        self.menuProjectName = label

        let win = Self.makeWindow(
            displayName: label,
            registryKey: registryKey,
            cascadeIndex: cascadeIndex
        )
        self.window = win
        self.unifiedToolbar = win.toolbar

        let config = Self.makeWebViewConfiguration(forKey: registryKey)
        let wv = WKWebView(frame: win.contentView?.bounds ?? win.frame, configuration: config)
        self.webView = wv

        super.init()

        let proxy = WeakProjectScriptHandler(target: self)
        for name in kProjectWindowScriptHandlers {
            config.userContentController.add(proxy, name: name)
        }
        wv.autoresizingMask = [.width, .height]
        wv.navigationDelegate = self
        wv.uiDelegate = self
        wv.allowsLinkPreview = false
        wv.allowsMagnification = false
        wv.setValue(false, forKey: "drawsBackground")
        if #available(macOS 13.3, *) {
            wv.isInspectable = true
        }
        win.contentView?.addSubview(wv)
        win.representedURL = projectDirectory
        win.delegate = self

        setupDeskLifecycleHandlers()
    }

    // Deterministic per-repository data store keeps cookies and storage isolated across localhost ports.
    static func isolatedDataStore(forKey key: String) -> WKWebsiteDataStore {
        let seed = "vernier-window:\(key)"
        var bytes = Array(SHA256.hash(data: Data(seed.utf8)).prefix(16))
        bytes[6] = (bytes[6] & 0x0f) | 0x50
        bytes[8] = (bytes[8] & 0x3f) | 0x80
        let uuid = UUID(uuid: (
            bytes[0], bytes[1], bytes[2], bytes[3], bytes[4], bytes[5], bytes[6], bytes[7],
            bytes[8], bytes[9], bytes[10], bytes[11], bytes[12], bytes[13], bytes[14], bytes[15]
        ))
        if #available(macOS 14.0, *) {
            return WKWebsiteDataStore(forIdentifier: uuid)
        }
        return .nonPersistent()
    }

    private static func makeDisplayName(repoPath: String, deskManager: DeskProcessManager) -> String {
        if deskManager.serverMode == .external {
            return deskManager.externalURL.host ?? "Vernier"
        }
        if !repoPath.isEmpty {
            let name = URL(fileURLWithPath: repoPath).lastPathComponent
            return name.isEmpty ? "Vernier" : name
        }
        return VernierL10n.t("window.demoName")
    }

    private static func shortKeyHash(_ key: String) -> String {
        LegacyDataMigrator.sha256HexPrefix(key, byteCount: 4)
    }

    private static func makeWebViewConfiguration(forKey key: String) -> WKWebViewConfiguration {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = isolatedDataStore(forKey: key)
        config.preferences.setValue(true, forKey: "developerExtrasEnabled")
        installBootstrapUserScripts(on: config.userContentController, locale: VernierL10n.currentLocale())
        return config
    }

    static func installBootstrapUserScripts(on controller: WKUserContentController, locale: String) {
        controller.removeAllUserScripts()
        let script = WKUserScript(
            source: VernierL10n.makeLocaleBootstrapScript(locale: locale),
            injectionTime: .atDocumentStart,
            forMainFrameOnly: true
        )
        controller.addUserScript(script)
    }

    private static func makeWindow(
        displayName: String,
        registryKey: String,
        cascadeIndex: Int
    ) -> NSWindow {
        let screen = NSScreen.main?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1512, height: 940)
        let targetW = min(1440.0, max(980.0, screen.width - 72.0))
        let targetH = min(900.0, max(680.0, screen.height - 64.0))
        let offset = CGFloat((cascadeIndex % 6) * 28)
        let x = min(screen.maxX - targetW, max(screen.minX, screen.minX + (screen.width - targetW) / 2.0 + offset))
        let y = max(screen.minY, screen.minY + (screen.height - targetH) / 2.0 - offset)
        let initialRect = NSRect(x: x, y: y, width: targetW, height: targetH)

        let win = NSWindow(
            contentRect: initialRect,
            styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
            backing: .buffered,
            defer: false
        )
        win.title = displayName == "Vernier" ? "Vernier" : "Vernier — \(displayName)"
        win.titleVisibility = .hidden
        win.titlebarAppearsTransparent = true
        win.isMovableByWindowBackground = false
        win.isReleasedWhenClosed = false
        win.minSize = NSSize(width: 760, height: 540)
        win.tabbingMode = .disallowed
        win.collectionBehavior = [.fullScreenPrimary]

        let hash8 = shortKeyHash(registryKey)
        let toolbar = NSToolbar(identifier: "VernierUnifiedToolbar-\(hash8)")
        toolbar.showsBaselineSeparator = false
        toolbar.displayMode = .iconOnly
        win.toolbar = toolbar
        win.toolbarStyle = .unified

        let settings = VernierSettingsStore.shared
        let isDarkSystem = NSApp.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        let initialDark = settings.lastThemeDark ?? isDarkSystem
        applyTheme(to: win, dark: initialDark, backgroundHex: settings.lastThemeBackgroundHex)

        let autosaveKey = "VernierProjectWindow-\(hash8)"
        if settings.hasSavedWindowFrame(named: autosaveKey) {
            win.setFrameUsingName(autosaveKey)
        } else if cascadeIndex == 0,
                  settings.hasSavedWindowFrame(named: "VernierMainWindowV2") {
            win.setFrameUsingName("VernierMainWindowV2")
        } else {
            win.setFrame(initialRect, display: false)
        }
        win.setFrameAutosaveName(autosaveKey)
        return win
    }

    static let lastThemeDarkDefaultsKey = VernierSettingsStore.Key.lastThemeDark
    static let lastThemeBackgroundHexDefaultsKey = VernierSettingsStore.Key.lastThemeBackgroundHex

    static func colorFromHex(_ raw: String?) -> NSColor? {
        guard let s = raw?.trimmingCharacters(in: .whitespacesAndNewlines),
              s.count == 7, s.first == "#", s.dropFirst().allSatisfy(\.isHexDigit),
              let rgb = UInt32(s.dropFirst(), radix: 16) else { return nil }
        return NSColor(srgbRed: CGFloat((rgb >> 16) & 0xFF) / 255.0, green: CGFloat((rgb >> 8) & 0xFF) / 255.0, blue: CGFloat(rgb & 0xFF) / 255.0, alpha: 1.0)
    }

    static func applyTheme(to win: NSWindow, dark: Bool, backgroundHex: String? = nil) {
        win.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        win.backgroundColor = colorFromHex(backgroundHex) ?? (dark
            ? NSColor(srgbRed: 0.067, green: 0.071, blue: 0.082, alpha: 1.0)
            : NSColor(srgbRed: 0.973, green: 0.969, blue: 0.961, alpha: 1.0))
    }

    static func applyFullScreenChrome(
        to window: NSWindow,
        unifiedToolbar: NSToolbar?,
        enteringFullScreen: Bool
    ) {
        if enteringFullScreen {
            if window.toolbar != nil {
                window.toolbar = nil
            }
            return
        }
        if let toolbar = unifiedToolbar, window.toolbar !== toolbar {
            window.toolbar = toolbar
            window.toolbarStyle = .unified
        }
    }

    static func syncAuxiliaryPanelsAppearance(
        _ appearance: NSAppearance?,
        in windows: [NSWindow]? = nil
    ) {
        let candidates = windows ?? NSApp?.windows ?? []
        for candidate in candidates {
            guard let panel = candidate as? NSPanel,
                  panel is SpotlightWindow
                      || panel is MeetingRecorderWindow
                      || panel.frameAutosaveName == "VernierAgentPanel"
            else { continue }
            panel.appearance = appearance
        }
    }

    func applyWindowTheme(dark: Bool, backgroundHex: String? = nil) {
        Self.applyTheme(to: window, dark: dark, backgroundHex: backgroundHex)
        Self.syncAuxiliaryPanelsAppearance(window.appearance)
        let settings = VernierSettingsStore.shared
        settings.lastThemeDark = dark
        if let hex = backgroundHex?.trimmingCharacters(in: .whitespacesAndNewlines), Self.colorFromHex(hex) != nil {
            settings.lastThemeBackgroundHex = hex
        } else {
            settings.lastThemeBackgroundHex = nil
        }
    }

    // MARK: - Window Lifecycle & Presentation

    func focusWindow() {
        let wasKey = window.isKeyWindow
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        if wasKey {
            onActivate?(self)
        }
    }

    func showAndStart() {
        focusWindow()
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.syncTitlebarMetrics(isFullScreen: self.isFullScreenEffective)
        }
        bootDesk(forceRestart: false)
    }

    func reload() {
        if activeDeskURL != nil {
            webView.reload()
        } else {
            bootDesk(forceRestart: false)
        }
    }

    func zoomIn() { webView.pageZoom = min(1.5, webView.pageZoom + 0.1) }
    func zoomOut() { webView.pageZoom = max(0.7, webView.pageZoom - 0.1) }
    func zoomReset() { webView.pageZoom = 1.0 }

    func sendNativeCommand(_ cmd: String) {
        focusWindow()
        guard activeDeskURL != nil, let encoded = appDelegate?.encodeJSJSON(cmd) else { return }
        webView.evaluateJavaScript("window.__vernierNativeCommand && window.__vernierNativeCommand(\(encoded))")
    }

    func renderBootScreen(title: String, subtitle: String, errorLogs: String?) {
        isShowingBootScreen = true
        let html = VernierBootScreenRenderer.renderHTML(title: title, subtitle: subtitle, errorLogs: errorLogs)
        webView.loadHTMLString(html, baseURL: nil)
    }

    func syncTitlebarMetrics(isFullScreen: Bool) {
        if isFullScreen {
            webView.evaluateJavaScript(
                "document.documentElement.style.setProperty('--vrn-mac-inset-left','16px');document.documentElement.style.setProperty('--vrn-mac-bar-top','8px');"
            )
            return
        }
        guard let contentView = window.contentView,
              let closeBtn = window.standardWindowButton(.closeButton),
              let zoomBtn = window.standardWindowButton(.zoomButton) else {
            return
        }
        let zoomInWindow = zoomBtn.convert(zoomBtn.bounds, to: nil)
        let closeInWindow = closeBtn.convert(closeBtn.bounds, to: nil)
        let winHeight = contentView.bounds.height
        let centerYFromTop = winHeight - closeInWindow.midY
        let barTop = max(4.0, (centerYFromTop - 18.0).rounded())
        let insetLeft = max(78.0, (zoomInWindow.maxX + 14.0).rounded(.up))
        webView.evaluateJavaScript(
            "document.documentElement.style.setProperty('--vrn-mac-inset-left','\(Int(insetLeft))px');document.documentElement.style.setProperty('--vrn-mac-bar-top','\(Int(barTop))px');"
        )
    }

    // MARK: - Embedded Desk Lifecycle

    private func setupDeskLifecycleHandlers() {
        deskManager.lifecycleState.onChildCrashed = { [weak self] status, attempt, maxAttempts, delay in
            guard let self, self.appDelegate?.isRebuilding != true else { return }
            self.activeDeskURL = nil
            self.menuActiveRunItems = []
            self.statusReportedActiveRunsCount = nil
            self.appDelegate?.rebuildStatusBarMenu()
            let delaySeconds = max(1, Int(delay.rounded()))
            self.renderBootScreen(
                title: VernierL10n.t("boot.crash.restartingTitle"),
                subtitle: VernierL10n.t(
                    "boot.crash.restartingSubtitle",
                    args: ["status": "\(status)", "attempt": "\(attempt)", "max": "\(maxAttempts)", "seconds": "\(delaySeconds)"]
                ),
                errorLogs: nil
            )
        }
        deskManager.lifecycleState.onAutoRestartTriggered = { [weak self] in
            guard let self, self.appDelegate?.isRebuilding != true else { return }
            self.bootDesk(forceRestart: false, preserveCrashCounter: true)
        }
        deskManager.lifecycleState.onAutoRestartExhausted = { [weak self] status, logs in
            guard let self, self.appDelegate?.isRebuilding != true else { return }
            self.activeDeskURL = nil
            self.menuActiveRunItems = []
            self.statusReportedActiveRunsCount = nil
            self.appDelegate?.rebuildStatusBarMenu()
            self.renderBootScreen(
                title: VernierL10n.t("boot.crash.exhaustedTitle", args: ["status": "\(status)"]),
                subtitle: VernierL10n.t("boot.crash.exhaustedSubtitle"),
                errorLogs: logs
            )
        }
    }

    func bootDesk(forceRestart: Bool, preserveCrashCounter: Bool = false) {
        bootTask?.cancel()
        bootGeneration &+= 1
        let gen = bootGeneration
        if !preserveCrashCounter {
            deskManager.resetCrashBackoff()
        }

        let modeText: String
        if deskManager.serverMode == .external {
            modeText = VernierL10n.t("boot.connectingExternal", args: ["url": deskManager.externalURL.absoluteString])
        } else if !repoPath.isEmpty {
            modeText = VernierL10n.t("boot.startingProject", args: ["name": localizedDisplayName()])
        } else {
            modeText = VernierL10n.t("boot.connectingLocal")
        }
        activeDeskURL = nil
        menuActiveRunItems = []
        statusReportedActiveRunsCount = nil
        renderBootScreen(
            title: modeText,
            subtitle: VernierL10n.t("boot.checkingServer"),
            errorLogs: nil
        )

        bootTask = Task { @MainActor [weak self] in
            guard let self else { return }
            let result = await self.deskManager.ensureServerReady(forceRestart: forceRestart)
            guard !Task.isCancelled, self.bootGeneration == gen else { return }
            self.bootTask = nil
            switch result {
            case .attached(let url), .started(let url):
                self.activeDeskURL = url
                self.isShowingBootScreen = false
                self.appDelegate?.rebuildRecentReposMenu()
                self.appDelegate?.rebuildStatusBarMenu()
                var req = URLRequest(url: url)
                req.cachePolicy = .reloadIgnoringLocalCacheData
                self.webView.load(req)
            case .cancelled:
                return
            case .failed(let title, let detail, let logs):
                self.activeDeskURL = nil
                self.renderBootScreen(title: title, subtitle: detail, errorLogs: logs)
            }
        }
    }

    func handleSystemDidWake() async {
        guard appDelegate?.isRebuilding != true, !didClose else { return }
        let targetURL = deskManager.currentBaseURL
        if await DeskProcessManager.probeDesk(baseURL: targetURL) {
            if activeDeskURL == nil || isShowingBootScreen {
                activeDeskURL = targetURL
                isShowingBootScreen = false
                appDelegate?.rebuildRecentReposMenu()
                appDelegate?.rebuildStatusBarMenu()
                var req = URLRequest(url: targetURL)
                req.cachePolicy = .reloadIgnoringLocalCacheData
                webView.load(req)
            } else {
                do {
                    _ = try await webView.evaluateJavaScript(
                        "window.dispatchEvent(new Event('online')); window.dispatchEvent(new CustomEvent('vernier:wake'));"
                    )
                } catch {
                    VernierLog.window.error("Wake JS dispatch failed: \(error.localizedDescription, privacy: .public)")
                }
            }
            return
        }
        VernierLog.window.notice("Wake check: vrn-desk unavailable on \(targetURL.absoluteString, privacy: .private), restarting")
        bootDesk(forceRestart: false)
    }

    func detachDeskForShutdown() -> OwnedDeskShutdownHandle? {
        for task in automationTasks.values { task.cancel() }
        automationTasks.removeAll()
        bootTask?.cancel()
        bootTask = nil
        return deskManager.detachOwnedProcessForShutdown()
    }

    func stopDesk() {
        if let handle = detachDeskForShutdown() {
            DeskProcessShutdown.schedule([handle])
        }
    }

    // MARK: - NSWindowDelegate

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        true
    }

    func windowWillClose(_ notification: Notification) {
        guard !didClose else { return }
        didClose = true
        webView.stopLoading()
        for name in kProjectWindowScriptHandlers {
            webView.configuration.userContentController.removeScriptMessageHandler(forName: name)
        }
        stopDesk()
        onActivate = nil
        let closeCallback = onClose
        onClose = nil
        closeCallback?(self)
    }

    func windowDidBecomeKey(_ notification: Notification) {
        onActivate?(self)
    }

    func windowDidBecomeMain(_ notification: Notification) {
        onActivate?(self)
    }

    func windowDidResize(_ notification: Notification) {
        syncTitlebarMetrics(isFullScreen: isFullScreenEffective)
    }

    func windowWillEnterFullScreen(_ notification: Notification) {
        isFullScreenTransitioningOrActive = true
        Self.applyFullScreenChrome(to: window, unifiedToolbar: unifiedToolbar, enteringFullScreen: true)
        syncTitlebarMetrics(isFullScreen: true)
    }

    func windowDidEnterFullScreen(_ notification: Notification) {
        isFullScreenTransitioningOrActive = true
        Self.applyFullScreenChrome(to: window, unifiedToolbar: unifiedToolbar, enteringFullScreen: true)
        syncTitlebarMetrics(isFullScreen: true)
    }

    func windowDidFailToEnterFullScreen(_ window: NSWindow) {
        isFullScreenTransitioningOrActive = false
        Self.applyFullScreenChrome(to: self.window, unifiedToolbar: unifiedToolbar, enteringFullScreen: false)
        syncTitlebarMetrics(isFullScreen: isFullScreenEffective)
    }

    func windowWillExitFullScreen(_ notification: Notification) {
        isFullScreenTransitioningOrActive = false
        Self.applyFullScreenChrome(to: window, unifiedToolbar: unifiedToolbar, enteringFullScreen: false)
    }

    func windowDidExitFullScreen(_ notification: Notification) {
        isFullScreenTransitioningOrActive = false
        Self.applyFullScreenChrome(to: window, unifiedToolbar: unifiedToolbar, enteringFullScreen: false)
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.syncTitlebarMetrics(isFullScreen: self.isFullScreenEffective)
        }
    }
}

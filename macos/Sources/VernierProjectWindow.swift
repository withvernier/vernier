import AppKit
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
    VernierFolderBridge.pickerMessageName,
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
    let target: DeskTarget
    var remoteProfile: RemoteServerProfile?
    let secretStore: VernierSecretStore
    let displayName: String
    let notificationWindow: NotificationWindow
    let deskManager: DeskProcessManager?
    let window: NSWindow
    let webView: WKWebView
    private(set) lazy var folderBridge = VernierFolderBridge(controller: self)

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
    var bootTask: Task<Void, Never>?
    var bootGeneration: UInt64 = 0
    var activeSSOAuthCoordinator: VernierRemoteAuthCoordinator?
    private var onActivate: ((VernierProjectWindowController) -> Void)?
    private var onClose: ((VernierProjectWindowController) -> Void)?
    var didClose = false
    private var unifiedToolbar: NSToolbar?
    private var isFullScreenTransitioningOrActive = false

    var port: Int {
        deskManager?.port ?? remoteProfile.map { DeskProcessManager.effectivePort(for: $0.baseURL) } ?? 0
    }
    var isDemo: Bool { target.isDemo }
    var isRemote: Bool { target.isRemote }
    var isExternal: Bool { isRemote || deskManager?.serverMode == .external }
    var isLocalRepo: Bool { target.isLocal && !repoPath.isEmpty && !isExternal }
    var hasRunningManagedDesk: Bool { deskManager?.isOwningChild == true }
    var isTrustedRemoteAutomation: Bool { isRemote && remoteProfile?.isTrustedForAutomation == true }
    var canAcceptDeskAutomation: Bool { projectDirectory != nil || isTrustedRemoteAutomation }
    var isFullScreenEffective: Bool {
        isFullScreenTransitioningOrActive || window.styleMask.contains(.fullScreen)
    }

    var canReceiveNotifications: Bool { isDeskReadyForNativeCommands }

    var isDeskReadyForNativeCommands: Bool {
        activeDeskURL != nil && !isShowingBootScreen && webView.url.map(isTrustedDeskOrigin) == true
    }

    func isCurrentBootGeneration(_ gen: UInt64) -> Bool { bootGeneration == gen }
    func clearBootTask() { bootTask = nil }

    init(
        registryKey: String,
        repoPath: String,
        target: DeskTarget? = nil,
        remoteProfile: RemoteServerProfile? = nil,
        deskManager: DeskProcessManager?,
        secretStore: VernierSecretStore = VernierKeychain.shared,
        cascadeIndex: Int = 0,
        appDelegate: VernierAppDelegate? = nil,
        onActivate: ((VernierProjectWindowController) -> Void)? = nil,
        onClose: ((VernierProjectWindowController) -> Void)? = nil
    ) {
        let resolvedTarget: DeskTarget
        if let target {
            resolvedTarget = target
        } else if let remoteProfile {
            resolvedTarget = .remoteProject(profileID: remoteProfile.id, projectID: remoteProfile.lastProjectID)
        } else if registryKey == ProjectWindowRegistry.demoKey {
            resolvedTarget = .demo
        } else {
            resolvedTarget = .localProject(canonicalPath: repoPath)
        }

        self.registryKey = registryKey
        self.repoPath = repoPath
        self.target = resolvedTarget
        self.remoteProfile = remoteProfile
        self.secretStore = secretStore
        self.deskManager = deskManager
        self.appDelegate = appDelegate
        self.onActivate = onActivate
        self.onClose = onClose
        self.notificationWindow = .project(registryKey)

        let label = Self.makeDisplayName(
            repoPath: repoPath,
            target: resolvedTarget,
            remoteProfile: remoteProfile,
            deskManager: deskManager
        )
        self.displayName = label
        self.menuProjectName = label

        let win = Self.makeWindow(
            displayName: label,
            registryKey: registryKey,
            cascadeIndex: cascadeIndex
        )
        self.window = win
        self.unifiedToolbar = win.toolbar

        let config = Self.makeWebViewConfiguration(for: resolvedTarget, registryKey: registryKey)
        let wv = VernierFolderWebView(frame: win.contentView?.bounds ?? win.frame, configuration: config)
        self.webView = wv

        super.init()

        let proxy = WeakProjectScriptHandler(target: self)
        for name in kProjectWindowScriptHandlers {
            config.userContentController.add(proxy, name: name)
        }
        wv.folderBridge = folderBridge
        wv.registerForDraggedTypes(wv.registeredDraggedTypes + [.fileURL])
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
        let uuid = RemoteServerProfile.deterministicUUID(seed: "vernier-window:\(key)")
        if #available(macOS 14.0, *) {
            return WKWebsiteDataStore(forIdentifier: uuid)
        }
        return .nonPersistent()
    }

    // Remote windows share one WKWebsiteDataStore per server profile UUID; local windows stay per-repo isolated.
    static func websiteDataStore(for target: DeskTarget, registryKey: String) -> WKWebsiteDataStore {
        if case .remoteProject(let profileID, _) = target {
            if #available(macOS 14.0, *) {
                return WKWebsiteDataStore(forIdentifier: profileID)
            }
            return .nonPersistent()
        }
        return isolatedDataStore(forKey: registryKey)
    }

    private static func makeDisplayName(
        repoPath: String,
        target: DeskTarget,
        remoteProfile: RemoteServerProfile?,
        deskManager: DeskProcessManager?
    ) -> String {
        if case .remoteProject(_, let projectID) = target {
            if let projectID, !projectID.isEmpty {
                return projectID
            }
            return remoteProfile?.displayName ?? "Vernier"
        }
        if deskManager?.serverMode == .external {
            return deskManager?.externalURL.host ?? "Vernier"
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

    private static func makeWebViewConfiguration(for target: DeskTarget, registryKey: String) -> WKWebViewConfiguration {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = websiteDataStore(for: target, registryKey: registryKey)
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
                  panel is MeetingRecorderWindow
                      || panel is SpotlightWindow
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
        guard isDeskReadyForNativeCommands, let encoded = appDelegate?.encodeJSJSON(cmd) else { return }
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

    func detachDeskForShutdown() -> OwnedDeskShutdownHandle? {
        for task in automationTasks.values { task.cancel() }
        automationTasks.removeAll()
        bootTask?.cancel()
        bootTask = nil
        activeSSOAuthCoordinator?.cancelActiveSession()
        activeSSOAuthCoordinator = nil
        return deskManager?.detachOwnedProcessForShutdown()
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

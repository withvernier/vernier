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

enum VernierBootScreenRenderer {
    static func renderHTML(title: String, subtitle: String, errorLogs: String?) -> String {
        let isError = errorLogs != nil
        let escTitle = htmlEscape(title)
        let escSub = htmlEscape(subtitle)
        let escLogs = htmlEscape(errorLogs ?? "")
        let logBlock = isError && !escLogs.isEmpty
            ? "<pre class=\"logs\">\(escLogs)</pre>"
            : ""
        let actionsBlock = isError
            ? """
              <div class="actions">
                <button class="primary" onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('retry')">Повторить</button>
                <button onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('choose-repo')">Выбрать репозиторий…</button>
                <button onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('demo')">Открыть демо</button>
                <button onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('settings')">Настройки</button>
              </div>
              """
            : "<div class=\"spinner\" aria-hidden=\"true\"></div>"

        return """
        <!doctype html>
        <html lang="ru">
        <head>
        <meta charset="utf-8" />
        <style>
          :root { color-scheme: light dark; --bg:#f8f7f5; --card:#ffffff; --fg:#1d1f24; --muted:#6e717a; --border:rgba(0,0,0,0.09); --sub:rgba(0,0,0,0.04); --accent:#2c7a56; }
          @media (prefers-color-scheme: dark) {
            :root { --bg:#16171b; --card:#1f2126; --fg:#ecebe8; --muted:#9598a2; --border:rgba(255,255,255,0.11); --sub:rgba(255,255,255,0.06); --accent:#6fc499; }
          }
          * { box-sizing: border-box; }
          body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center; padding:32px; background:var(--bg); color:var(--fg); font-family:-apple-system,BlinkMacSystemFont,"Inter",system-ui,sans-serif; -webkit-user-select:none; }
          .card { width:100%; max-width:520px; border-radius:20px; border:1px solid var(--border); background:var(--card); padding:28px; box-shadow:0 20px 50px -24px rgba(0,0,0,0.3); }
          .brand { display:flex; align-items:center; gap:12px; margin-bottom:18px; }
          .mark { width:36px; height:36px; border-radius:10px; background:var(--sub); border:1px solid var(--border); display:grid; place-items:center; }
          .word { font-size:12px; font-weight:600; letter-spacing:0.22em; color:var(--muted); }
          h1 { margin:0 0 8px; font-size:17px; font-weight:600; letter-spacing:-0.015em; }
          p { margin:0; font-size:13px; line-height:1.5; color:var(--muted); word-break:break-word; }
          .spinner { margin-top:20px; width:20px; height:20px; border-radius:999px; border:2px solid var(--border); border-top-color:var(--accent); animation:spin 0.8s linear infinite; }
          @keyframes spin { to { transform:rotate(360deg); } }
          .logs { margin:16px 0 0; max-height:180px; overflow:auto; padding:10px 12px; border-radius:10px; border:1px solid var(--border); background:var(--sub); font-family:ui-monospace,SFMono-Regular,Menlo,monospace; font-size:11px; line-height:1.45; white-space:pre-wrap; word-break:break-word; -webkit-user-select:text; }
          .actions { display:flex; flex-wrap:wrap; gap:8px; margin-top:18px; }
          button { height:32px; padding:0 13px; border-radius:10px; border:1px solid var(--border); background:var(--sub); color:var(--fg); font-size:12.5px; font-weight:500; cursor:pointer; }
          button:hover { filter:brightness(1.06); }
          button.primary { border-color:color-mix(in srgb, var(--accent) 45%, transparent); background:color-mix(in srgb, var(--accent) 16%, transparent); color:var(--accent); }
        </style>
        </head>
        <body>
          <div class="card">
            <div class="brand">
              <div class="mark">
                <svg width="20" height="20" viewBox="0 0 32 32" fill="none">
                  <path d="M5.5 12h21M9 7.8v4.2M14 9.5v2.5M19 7.8v4.2M24 9.5v2.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/>
                  <path d="M5.5 20h21M11 20v4.2M16 20v2.5M19 20v4.2M23 20v2.5" stroke="currentColor" stroke-opacity="0.55" stroke-width="1.7" stroke-linecap="round"/>
                  <path d="M19 7.8v16.4" stroke="var(--accent)" stroke-width="2" stroke-linecap="round"/>
                </svg>
              </div>
              <span class="word">VERNIER</span>
            </div>
            <h1>\(escTitle)</h1>
            <p>\(escSub)</p>
            \(logBlock)
            \(actionsBlock)
          </div>
        </body>
        </html>
        """
    }

    private static func htmlEscape(_ s: String) -> String {
        s.replacingOccurrences(of: "&", with: "&amp;")
            .replacingOccurrences(of: "<", with: "&lt;")
            .replacingOccurrences(of: ">", with: "&gt;")
            .replacingOccurrences(of: "\"", with: "&quot;")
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

    var canReceiveNotifications: Bool {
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
        return "Демо"
    }

    private static func shortKeyHash(_ key: String) -> String {
        SHA256.hash(data: Data(key.utf8))
            .prefix(4)
            .map { String(format: "%02x", $0) }
            .joined()
    }

    private static func makeWebViewConfiguration(forKey key: String) -> WKWebViewConfiguration {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = isolatedDataStore(forKey: key)
        config.preferences.setValue(true, forKey: "developerExtrasEnabled")
        let macosFlagScript = WKUserScript(
            source: "document.documentElement.classList.add('vrn-macos');",
            injectionTime: .atDocumentStart,
            forMainFrameOnly: true
        )
        config.userContentController.addUserScript(macosFlagScript)
        return config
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

        let defaults = UserDefaults.standard
        let isDarkSystem = NSApp.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        let initialDark = (defaults.object(forKey: lastThemeDarkDefaultsKey) as? Bool) ?? isDarkSystem
        applyTheme(to: win, dark: initialDark, backgroundHex: defaults.string(forKey: lastThemeBackgroundHexDefaultsKey))

        let autosaveKey = "VernierProjectWindow-\(hash8)"
        if UserDefaults.standard.string(forKey: "NSWindow Frame \(autosaveKey)") != nil {
            win.setFrameUsingName(autosaveKey)
        } else if cascadeIndex == 0,
                  UserDefaults.standard.string(forKey: "NSWindow Frame VernierMainWindowV2") != nil {
            win.setFrameUsingName("VernierMainWindowV2")
        } else {
            win.setFrame(initialRect, display: false)
        }
        win.setFrameAutosaveName(autosaveKey)
        return win
    }

    static let lastThemeDarkDefaultsKey = "vernier.lastThemeDark"
    static let lastThemeBackgroundHexDefaultsKey = "vernier.lastThemeBackgroundHex"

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

    func applyWindowTheme(dark: Bool, backgroundHex: String? = nil) {
        Self.applyTheme(to: window, dark: dark, backgroundHex: backgroundHex)
        let defaults = UserDefaults.standard
        defaults.set(dark, forKey: Self.lastThemeDarkDefaultsKey)
        if let hex = backgroundHex?.trimmingCharacters(in: .whitespacesAndNewlines), Self.colorFromHex(hex) != nil {
            defaults.set(hex, forKey: Self.lastThemeBackgroundHexDefaultsKey)
        } else {
            defaults.removeObject(forKey: Self.lastThemeBackgroundHexDefaultsKey)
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
                title: "Встроенный vrn-desk перезапускается…",
                subtitle: "Процесс завершился с кодом \(status). Авто-восстановление (попытка \(attempt)/\(maxAttempts)) через \(delaySeconds) с…",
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
                title: "Встроенный vrn-desk аварийно завершился (код \(status))",
                subtitle: "Исчерпан лимит автоматических перезапусков. Нажмите «Перезапустить» (⌘R) после проверки логов.",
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
            modeText = "Подключение к \(deskManager.externalURL.absoluteString)…"
        } else if !repoPath.isEmpty {
            modeText = "Запуск Vernier · \(displayName)…"
        } else {
            modeText = "Подключение к локальному Vernier Desk…"
        }
        activeDeskURL = nil
        menuActiveRunItems = []
        statusReportedActiveRunsCount = nil
        renderBootScreen(
            title: modeText,
            subtitle: "Проверка локального сервера и базы PostgreSQL 17",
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
                _ = try? await webView.evaluateJavaScript(
                    "window.dispatchEvent(new Event('online')); window.dispatchEvent(new CustomEvent('vernier:wake'));"
                )
            }
            return
        }
        NSLog("Vernier wake check: vrn-desk unavailable on %@, restarting", targetURL.absoluteString)
        bootDesk(forceRestart: false)
    }

    func stopDesk() {
        bootTask?.cancel()
        bootTask = nil
        deskManager.stopIfOwned()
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

import AppKit
import Foundation
import WebKit

enum CoordinatorModeKind: String, CaseIterable {
    case armed
    case suggest
    case paused
    case off

    static let switchable: [CoordinatorModeKind] = [.armed, .suggest, .paused]

    init(rawMode: String?) {
        switch (rawMode ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "armed":
            self = .armed
        case "suggest":
            self = .suggest
        case "paused":
            self = .paused
        default:
            self = .off
        }
    }

    func displayTitle(locale: String? = nil) -> String {
        VernierL10n.t("coordinator.mode.\(rawValue)", locale: locale)
    }

    var displayTitle: String { displayTitle(locale: nil) }

    func detailDescription(locale: String? = nil) -> String {
        VernierL10n.t("coordinator.mode.\(rawValue)Desc", locale: locale)
    }

    var detailDescription: String { detailDescription(locale: nil) }

    var symbolSpec: (name: String, tint: NSColor) {
        switch self {
        case .armed: return ("bolt.circle.fill", .systemGreen)
        case .suggest: return ("sparkles", .systemBlue)
        case .paused: return ("pause.circle.fill", .systemOrange)
        case .off: return ("circle.dotted", .secondaryLabelColor)
        }
    }
}

struct CoordinatorMenuState {
    var mode: CoordinatorModeKind = .off
    var activeCount: Int = 0
    var readyCount: Int = 0
    var stalledCount: Int = 0
    var pausedByBreaker: Bool = false
    var pauseReason: String = ""
    var lastSyncAt: Date?

    func tooltipText(locale: String? = nil) -> String {
        var lines = [
            VernierL10n.t("coordinator.tooltip.mode", locale: locale, args: ["mode": mode.displayTitle(locale: locale)]),
            mode.detailDescription(locale: locale),
        ]
        if pausedByBreaker {
            let reason = pauseReason.isEmpty ? VernierL10n.t("coordinator.tooltip.breakerDefault", locale: locale) : pauseReason
            lines.append(VernierL10n.t("coordinator.tooltip.breaker", locale: locale, args: ["reason": reason]))
        }
        if readyCount > 0 || stalledCount > 0 {
            lines.append(VernierL10n.t("coordinator.tooltip.counts", locale: locale, args: ["ready": "\(readyCount)", "stalled": "\(stalledCount)"]))
        }
        return lines.joined(separator: "\n")
    }

    var tooltipText: String { tooltipText(locale: nil) }
}

extension VernierAppDelegate {
    func encodeJSJSON(_ value: Any) -> String? {
        let options: JSONSerialization.WritingOptions = [.fragmentsAllowed]
        guard JSONSerialization.isValidJSONObject(value) || value is String || value is NSNumber || value is NSNull,
              let data = try? JSONSerialization.data(withJSONObject: value, options: options),
              let raw = String(data: data, encoding: .utf8) else {
            return nil
        }
        return raw
            .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
            .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
    }

    func sendNativeCommand(_ cmd: String) {
        activeController?.sendNativeCommand(cmd)
    }

    func refreshCoordinatorStatus(force: Bool = false) {
        activeController?.refreshCoordinatorStatus(force: force)
    }

    func setCoordinatorMode(_ mode: CoordinatorModeKind) {
        activeController?.setCoordinatorMode(mode)
    }

    func stopAllCoordinatorAgents() {
        activeController?.stopAllCoordinatorAgents()
    }

    func handleNotificationMessage(_ name: String, body: Any, from source: NotificationWindow) {
        switch name {
        case "vernierNotify":
            guard let dict = body as? [String: Any],
                  let id = dict["id"] as? String,
                  let title = dict["title"] as? String,
                  let msgBody = dict["body"] as? String else { return }
            deliverNotification(
                id: id,
                title: title,
                body: msgBody,
                code: dict["code"] as? String,
                source: source,
                branch: dict["branch"] as? String
            )
        case "vernierNotifyControl":
            if let action = body as? String, source.allowsControl(action) {
                handleNotifyControl(action, source: source)
            }
        case "vernierNotifyDismiss":
            handleNotifyDismissMessage(body, source: source)
        default:
            break
        }
    }
}

extension VernierProjectWindowController: WKNavigationDelegate, WKUIDelegate {
    var effectiveCoordinatorState: CoordinatorMenuState {
        guard activeDeskURL != nil, !isShowingBootScreen else {
            return CoordinatorMenuState()
        }
        return coordinatorMenuState
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        syncTitlebarMetrics(isFullScreen: isFullScreenEffective)
        if activeDeskURL != nil, !isShowingBootScreen {
            syncLocaleToWebView(VernierL10n.currentLocale(), notifyWeb: false)
            refreshCoordinatorStatus(force: true)
        }
    }

    // MARK: - Origin Validation

    func isActiveDeskOrigin(_ url: URL) -> Bool {
        guard let active = activeDeskURL,
              let scheme = url.scheme?.lowercased(),
              let activeScheme = active.scheme?.lowercased(),
              scheme == activeScheme,
              let host = url.host?.lowercased(),
              let activeHost = active.host?.lowercased(),
              host == activeHost else {
            return false
        }
        return DeskProcessManager.effectivePort(for: url) == DeskProcessManager.effectivePort(for: active)
    }

    func isTrustedMainFrameOrigin(_ frameInfo: WKFrameInfo) -> Bool {
        guard frameInfo.isMainFrame, let active = activeDeskURL else {
            return false
        }
        let origin = frameInfo.securityOrigin
        let activeScheme = (active.scheme ?? "").lowercased()
        let activeHost = (active.host ?? "").lowercased()
        let originScheme = origin.protocol.lowercased()
        let originHost = origin.host.lowercased()
        guard !originScheme.isEmpty, originScheme == activeScheme, originHost == activeHost else {
            return false
        }
        let originPort = origin.port == 0 ? (originScheme == "https" ? 443 : 80) : origin.port
        return originPort == DeskProcessManager.effectivePort(for: active)
    }

    func isTrustedLoopbackDeskMessage(_ frameInfo: WKFrameInfo) -> Bool {
        guard isTrustedMainFrameOrigin(frameInfo) else {
            return false
        }
        return DeskProcessManager.isLoopbackHost(frameInfo.securityOrigin.host)
    }

    func isTrustedLauncherMessage(_ frameInfo: WKFrameInfo) -> Bool {
        guard frameInfo.isMainFrame, isShowingBootScreen, activeDeskURL == nil else {
            return false
        }
        let origin = frameInfo.securityOrigin
        return origin.protocol.isEmpty && origin.host.isEmpty && origin.port == 0
    }

    // MARK: - Script Message Dispatch

    func handleScriptMessage(_ message: WKScriptMessage) {
        if message.name == "vernierLauncher" {
            guard isTrustedLauncherMessage(message.frameInfo),
                  let action = message.body as? String else { return }
            handleLauncherAction(action)
            return
        }

        if message.name == "vernierRebuildApp" {
            guard isTrustedLoopbackDeskMessage(message.frameInfo) else {
                NSLog("Vernier security: blocked vernierRebuildApp from untrusted origin")
                return
            }
            appDelegate?.requestRebuildAndRelaunch(from: self)
            return
        }
        if message.name == "vernierInstallCLI" {
            handleInstallCLIMessage(message)
            return
        }

        guard isTrustedMainFrameOrigin(message.frameInfo) else {
            NSLog("Vernier security: blocked script message %@ from untrusted frame/origin", message.name)
            return
        }

        handleDeskMessage(name: message.name, body: message.body)
    }

    private func handleLauncherAction(_ action: String) {
        switch action {
        case "retry":
            bootDesk(forceRestart: true)
        case "choose-repo":
            appDelegate?.menuChooseRepository()
        case "demo":
            appDelegate?.menuOpenDemoMode()
        case "settings":
            appDelegate?.openSettingsDialog(for: self)
        default:
            break
        }
    }

    private func handleDeskMessage(name: String, body: Any) {
        defer { if ["vernierMenuState", "vernierStatus", "vernierBadge"].contains(name) { appDelegate?.publishWidgetSnapshot(from: self) } }
        switch name {
        case "vernierTheme":
            if let dict = body as? [String: Any], let mode = dict["mode"] as? String {
                applyWindowTheme(dark: mode == "dark", backgroundHex: dict["backgroundHex"] as? String)
            } else if let mode = body as? String {
                applyWindowTheme(dark: mode == "dark")
            }
        case "vernierWindow":
            guard let action = body as? String else { return }
            if action == "drag", let event = NSApp.currentEvent {
                window.performDrag(with: event)
            } else if action == "zoom" {
                window.performZoom(nil)
            }
        case "vernierBadge":
            if let count = body as? Int {
                dockBadgeCount = max(0, count)
                appDelegate?.updateDockBadge()
            }
        case "vernierSettings":
            appDelegate?.openSettingsDialog(for: self)
        case "vernierMenuState":
            applyMenuStatePayload(body)
        case "vernierStatus":
            applyStatusPayload(body)
        case "vernierSetLocale", "vernierLocale":
            appDelegate?.handleLocaleMessage(body, from: self)
        case "vernierNotify", "vernierNotifyControl", "vernierNotifyDismiss":
            appDelegate?.handleNotificationMessage(name, body: body, from: notificationWindow)
        default:
            break
        }
    }

    private func applyMenuStatePayload(_ body: Any) {
        guard let dict = body as? [String: Any] else { return }
        if let project = (dict["project"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
           !NotificationWindow.isPlaceholderProjectName(project) {
            menuProjectName = project
        }
        if let br = (dict["branch"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines), !br.isEmpty {
            currentBranch = br
        }
        if let rawPending = dict["pending"] as? [[String: Any]] {
            menuPendingItems = rawPending.compactMap { item in
                guard let code = item["code"] as? String else { return nil }
                let title = (item["title"] as? String) ?? code
                let level = VernierAppDelegate.normalizeGateLevel(item["level"] as? String)
                return MenuQueueItem(code: code, title: title, subtitle: level)
            }
        }
        if let rawRuns = dict["activeRuns"] as? [[String: Any]] {
            menuActiveRunItems = parseMenuActiveRuns(rawRuns)
        }
        if let explicitCount = parseNonNegativeInt(dict["activeRunsCount"])
            ?? parseNonNegativeInt(dict["active_runs_count"]) {
            statusReportedActiveRunsCount = explicitCount
        }
        _ = applyOptionalCoordinatorPayload(from: dict)
        appDelegate?.rebuildStatusBarMenu()
        refreshCoordinatorStatus(force: false)
    }

    func applyStatusPayload(_ body: Any) {
        if let count = parseNonNegativeInt(body) {
            statusReportedActiveRunsCount = count
            appDelegate?.rebuildStatusBarMenu()
            return
        }
        guard let dict = body as? [String: Any] else { return }
        var menuUpdated = false
        if let rawRuns = (dict["activeRuns"] as? [[String: Any]])
            ?? (dict["active_runs"] as? [[String: Any]]) {
            menuActiveRunItems = parseMenuActiveRuns(rawRuns)
            statusReportedActiveRunsCount = rawRuns.count
            menuUpdated = true
        } else if let rawList = (dict["activeRuns"] as? [Any])
            ?? (dict["active_runs"] as? [Any]) {
            statusReportedActiveRunsCount = rawList.count
            menuUpdated = true
        }
        if let explicitCount = parseNonNegativeInt(dict["activeRunsCount"])
            ?? parseNonNegativeInt(dict["active_runs_count"])
            ?? parseNonNegativeInt(dict["activeRuns"])
            ?? parseNonNegativeInt(dict["active_runs"]) {
            statusReportedActiveRunsCount = explicitCount
            menuUpdated = true
        }
        if applyOptionalCoordinatorPayload(from: dict) {
            menuUpdated = true
        }
        if menuUpdated {
            appDelegate?.rebuildStatusBarMenu()
        }
        refreshCoordinatorStatus(force: false)
    }

    // MARK: - Coordinator Status & Control Bridge

    private func applyOptionalCoordinatorPayload(from dict: [String: Any]) -> Bool {
        if let coordDict = dict["coordinator"] as? [String: Any] {
            return updateCoordinatorState(from: coordDict)
        }
        if let rawMode = (dict["coordinatorMode"] as? String) ?? (dict["coordinator_mode"] as? String) {
            coordinatorMenuState.mode = CoordinatorModeKind(rawMode: rawMode)
            coordinatorMenuState.lastSyncAt = Date()
            return true
        }
        return false
    }

    @discardableResult
    private func updateCoordinatorState(from dict: [String: Any]) -> Bool {
        var next = coordinatorMenuState
        if let rawMode = dict["mode"] as? String {
            next.mode = CoordinatorModeKind(rawMode: rawMode)
        }
        if let active = parseNonNegativeInt(dict["active_count"]) ?? parseNonNegativeInt(dict["activeCount"]) {
            next.activeCount = active
        }
        if let ready = parseNonNegativeInt(dict["ready_count"]) ?? parseNonNegativeInt(dict["readyCount"]) {
            next.readyCount = ready
        }
        if let stalled = parseNonNegativeInt(dict["stalled_count"]) ?? parseNonNegativeInt(dict["stalledCount"]) {
            next.stalledCount = stalled
        }
        if let breaker = (dict["paused_by_breaker"] as? Bool) ?? (dict["pausedByBreaker"] as? Bool) {
            next.pausedByBreaker = breaker
        }
        if let reason = (dict["pause_reason"] as? String) ?? (dict["pauseReason"] as? String) {
            next.pauseReason = reason.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        next.lastSyncAt = Date()
        coordinatorMenuState = next
        return true
    }

    func refreshCoordinatorStatus(force: Bool = false) {
        guard activeDeskURL != nil, !isShowingBootScreen else { return }
        if isCoordinatorSyncing { return }
        if !force, let lastSync = coordinatorMenuState.lastSyncAt, Date().timeIntervalSince(lastSync) < 3.0 {
            return
        }
        isCoordinatorSyncing = true
        Task { @MainActor [weak self] in
            guard let self else { return }
            defer { self.isCoordinatorSyncing = false }
            let script = """
            const res = await fetch('/api/coordinator/status', {
              method: 'GET',
              credentials: 'same-origin',
              headers: { 'X-VRN-Desk': '1' }
            });
            if (!res.ok) return { _unavailable: true };
            return await res.json();
            """
            guard let raw = try? await self.webView.callAsyncJavaScript(
                script,
                arguments: [:],
                in: nil,
                contentWorld: .page
            ) as? [String: Any] else {
                return
            }
            if raw["_unavailable"] != nil {
                self.coordinatorMenuState = CoordinatorMenuState(lastSyncAt: Date())
            } else {
                self.updateCoordinatorState(from: raw)
            }
            self.appDelegate?.rebuildStatusBarMenu()
        }
    }

    func setCoordinatorMode(_ mode: CoordinatorModeKind) {
        guard mode != .off, activeDeskURL != nil, !isShowingBootScreen else { return }
        Task { @MainActor [weak self] in
            guard let self else { return }
            let script = """
            const res = await fetch('/api/coordinator/mode', {
              method: 'POST',
              credentials: 'same-origin',
              headers: { 'X-VRN-Desk': '1', 'Content-Type': 'application/json' },
              body: JSON.stringify({ mode })
            });
            if (!res.ok) return { _error: res.status };
            return await res.json();
            """
            guard let raw = try? await self.webView.callAsyncJavaScript(
                script,
                arguments: ["mode": mode.rawValue],
                in: nil,
                contentWorld: .page
            ) as? [String: Any], raw["_error"] == nil else {
                self.appDelegate?.pushNotifyStatusToWeb(
                    toastMessage: VernierL10n.t("coordinator.toast.modeFailed"),
                    toastKind: "error",
                    source: self.notificationWindow
                )
                return
            }
            self.updateCoordinatorState(from: raw)
            self.appDelegate?.rebuildStatusBarMenu()
            self.appDelegate?.pushNotifyStatusToWeb(
                toastMessage: VernierL10n.t("coordinator.toast.modeChanged", args: ["mode": mode.displayTitle]),
                toastKind: "success",
                source: self.notificationWindow
            )
        }
    }

    func stopAllCoordinatorAgents() {
        guard activeDeskURL != nil, !isShowingBootScreen else { return }
        Task { @MainActor [weak self] in
            guard let self else { return }
            let script = """
            const res = await fetch('/api/coordinator/stop-all', {
              method: 'POST',
              credentials: 'same-origin',
              headers: { 'X-VRN-Desk': '1' }
            });
            if (!res.ok) return { _error: res.status };
            return await res.json();
            """
            guard let raw = try? await self.webView.callAsyncJavaScript(
                script,
                arguments: [:],
                in: nil,
                contentWorld: .page
            ) as? [String: Any], raw["_error"] == nil else {
                self.appDelegate?.pushNotifyStatusToWeb(
                    toastMessage: VernierL10n.t("coordinator.toast.stopFailed"),
                    toastKind: "error",
                    source: self.notificationWindow
                )
                return
            }
            self.updateCoordinatorState(from: raw)
            if self.coordinatorMenuState.activeCount == 0 {
                self.statusReportedActiveRunsCount = 0
            }
            self.appDelegate?.rebuildStatusBarMenu()
            self.appDelegate?.pushNotifyStatusToWeb(
                toastMessage: VernierL10n.t("coordinator.toast.stopped"),
                toastKind: "warning",
                source: self.notificationWindow
            )
        }
    }

    private func parseMenuActiveRuns(_ rawRuns: [[String: Any]]) -> [MenuQueueItem] {
        rawRuns.compactMap { item in
            guard let code = item["code"] as? String else { return nil }
            let title = (item["title"] as? String) ?? code
            let part = (item["part"] as? String) ?? ""
            return MenuQueueItem(code: code, title: title, subtitle: part)
        }
    }

    private func parseNonNegativeInt(_ value: Any?) -> Int? {
        guard let value else { return nil }
        if value is Bool {
            return nil
        }
        if let num = value as? NSNumber {
            guard CFGetTypeID(num) != CFBooleanGetTypeID() else { return nil }
            return max(0, num.intValue)
        }
        if let intVal = value as? Int {
            return max(0, intVal)
        }
        return nil
    }

    // MARK: - WKNavigationDelegate & WKUIDelegate

    private func isAllowedDeskMainFramePath(_ rawPath: String) -> Bool {
        if rawPath.isEmpty || rawPath == "/" || rawPath == "/index.html" {
            return true
        }
        guard rawPath.hasPrefix("/p/") else { return false }
        var rest = rawPath.dropFirst(3)
        if rest.hasSuffix("/") { rest = rest.dropLast() }
        return !rest.isEmpty && !rest.contains("/") && rest != "." && rest != ".."
    }

    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        decisionHandler: @escaping @MainActor @Sendable (WKNavigationActionPolicy) -> Void
    ) {
        guard let url = navigationAction.request.url else {
            decisionHandler(.cancel)
            return
        }
        let scheme = url.scheme?.lowercased() ?? ""
        if scheme == "about" {
            decisionHandler(.allow)
            return
        }
        if isActiveDeskOrigin(url) {
            let isMainFrame = navigationAction.targetFrame?.isMainFrame ?? true
            if !isMainFrame || isAllowedDeskMainFramePath(url.path) {
                decisionHandler(.allow)
            } else {
                NSLog("Vernier navigation guard: blocked main-frame navigation to %@", url.path)
                decisionHandler(.cancel)
            }
            return
        }
        if scheme == "http" || scheme == "https" {
            NSWorkspace.shared.open(url)
            decisionHandler(.cancel)
            return
        }
        decisionHandler(.cancel)
    }

    func webView(
        _ webView: WKWebView,
        createWebViewWith configuration: WKWebViewConfiguration,
        for navigationAction: WKNavigationAction,
        windowFeatures: WKWindowFeatures
    ) -> WKWebView? {
        if let url = navigationAction.request.url,
           let scheme = url.scheme?.lowercased(),
           scheme == "http" || scheme == "https" {
            NSWorkspace.shared.open(url)
        }
        return nil
    }

    func webView(
        _ webView: WKWebView,
        runJavaScriptAlertPanelWithMessage message: String,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping @MainActor @Sendable () -> Void
    ) {
        let alert = NSAlert()
        alert.messageText = localizedWindowTitle()
        alert.informativeText = message
        alert.addButton(withTitle: VernierL10n.t("common.ok"))
        alert.beginSheetModal(for: window) { _ in completionHandler() }
    }

    func webView(
        _ webView: WKWebView,
        runJavaScriptConfirmPanelWithMessage message: String,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping @MainActor @Sendable (Bool) -> Void
    ) {
        let alert = NSAlert()
        alert.messageText = localizedWindowTitle()
        alert.informativeText = message
        alert.addButton(withTitle: VernierL10n.t("common.confirm"))
        alert.addButton(withTitle: VernierL10n.t("common.cancel"))
        alert.beginSheetModal(for: window) { resp in
            completionHandler(resp == .alertFirstButtonReturn)
        }
    }
}

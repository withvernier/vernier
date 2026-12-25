import AppKit
import Foundation
import WebKit

extension VernierAppDelegate {
    nonisolated static func encodeJSJSON(_ value: Any) -> String? {
        let options: JSONSerialization.WritingOptions = [.fragmentsAllowed]
        guard JSONSerialization.isValidJSONObject(value) || value is String || value is NSNumber || value is NSNull else {
            return nil
        }
        do {
            let data = try JSONSerialization.data(withJSONObject: value, options: options)
            guard let raw = String(data: data, encoding: .utf8) else {
                VernierLog.bridge.error("Failed to decode UTF-8 from serialized JS JSON payload")
                return nil
            }
            return raw
                .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
                .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
        } catch {
            VernierLog.bridge.error("Failed to encode JS JSON payload: \(error.localizedDescription, privacy: .public)")
            return nil
        }
    }

    func encodeJSJSON(_ value: Any) -> String? {
        Self.encodeJSJSON(value)
    }

    func sendNativeCommand(_ cmd: String) {
        activeController?.sendNativeCommand(cmd)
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

extension VernierProjectWindowController {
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

    func isTrustedDeskOrigin(_ url: URL) -> Bool {
        guard isActiveDeskOrigin(url) else {
            return false
        }
        if isRemote {
            return remoteProfile?.isTrustedOrigin(url) == true
        }
        return DeskProcessManager.isLoopbackHost(url.host)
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
        guard originPort == DeskProcessManager.effectivePort(for: active) else {
            return false
        }
        if isRemote {
            return remoteProfile?.isTrustedSecurityOrigin(
                protocol: originScheme,
                host: originHost,
                port: originPort
            ) == true
        }
        return DeskProcessManager.isLoopbackHost(originHost)
    }

    func isTrustedLocalLoopbackOrigin(_ frameInfo: WKFrameInfo) -> Bool {
        guard !isRemote, isTrustedMainFrameOrigin(frameInfo) else {
            return false
        }
        return DeskProcessManager.isLoopbackHost(frameInfo.securityOrigin.host)
    }

    func isTrustedLoopbackDeskMessage(_ frameInfo: WKFrameInfo) -> Bool {
        isTrustedLocalLoopbackOrigin(frameInfo)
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
            guard isTrustedLocalLoopbackOrigin(message.frameInfo) else {
                VernierLog.bridge.warning("Security: blocked vernierRebuildApp from untrusted origin")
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
            VernierLog.bridge.warning("Security: blocked script message \(message.name, privacy: .public) from untrusted frame/origin")
            return
        }

        if message.name == VernierFolderBridge.pickerMessageName {
            folderBridge.userContentController(webView.configuration.userContentController, didReceive: message)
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

    // MARK: - Payload Parsing

    private func parseMenuActiveRuns(_ rawRuns: [[String: Any]]) -> [MenuQueueItem] {
        rawRuns.compactMap { item in
            guard let code = item["code"] as? String else { return nil }
            let title = (item["title"] as? String) ?? code
            let part = (item["part"] as? String) ?? ""
            let holdActive = (item["holdActive"] as? Bool) ?? (item["hold_active"] as? Bool) ?? false
            return MenuQueueItem(code: code, title: title, subtitle: part, holdActive: holdActive)
        }
    }

    func parseNonNegativeInt(_ value: Any?) -> Int? {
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
}

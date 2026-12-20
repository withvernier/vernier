import AppKit
import Foundation
import WebKit
@preconcurrency import UserNotifications

private let coordinatorModeMenuItemTag = 9001

extension VernierAppDelegate: UNUserNotificationCenterDelegate, NSMenuDelegate {
    // MARK: - Native Menu Bar Status Item

    private func makeStatusBarIcon() -> NSImage {
        let size = NSSize(width: 16, height: 16)
        let img = NSImage(size: size, flipped: true) { _ in
            NSColor.labelColor.setStroke()
            let path = NSBezierPath()
            path.lineCapStyle = .round
            path.lineWidth = 1.35

            path.move(to: NSPoint(x: 1.5, y: 5.5))
            path.line(to: NSPoint(x: 14.5, y: 5.5))
            for (x, topY) in [(3.5, 2.5), (6.8, 3.6), (10.2, 2.5), (13.0, 3.6)] as [(CGFloat, CGFloat)] {
                path.move(to: NSPoint(x: x, y: topY))
                path.line(to: NSPoint(x: x, y: 5.5))
            }

            path.move(to: NSPoint(x: 1.5, y: 10.5))
            path.line(to: NSPoint(x: 14.5, y: 10.5))
            for (x, botY) in [(4.5, 13.4), (7.5, 12.2), (10.2, 13.5), (12.6, 12.2)] as [(CGFloat, CGFloat)] {
                path.move(to: NSPoint(x: x, y: 10.5))
                path.line(to: NSPoint(x: x, y: botY))
            }

            path.move(to: NSPoint(x: 10.2, y: 2.2))
            path.line(to: NSPoint(x: 10.2, y: 13.8))
            path.stroke()
            return true
        }
        img.isTemplate = true
        return img
    }

    func setupStatusBarItem() {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        if let btn = item.button {
            btn.image = makeStatusBarIcon()
            btn.imagePosition = .imageLeading
            btn.font = .monospacedDigitSystemFont(ofSize: 12, weight: .medium)
            btn.toolTip = "Vernier Desk"
        }
        self.statusItem = item
        rebuildStatusBarMenu()
    }

    static func normalizeGateLevel(_ rawLevel: String?) -> String {
        let upper = (rawLevel ?? "").trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
        switch upper {
        case "A0", "L0": return "A0"
        case "A1", "L1": return "A1"
        case "A2", "L2": return "A2"
        case "A3", "L3": return "A3"
        case "A4", "L4": return "A4"
        default: return upper.isEmpty ? "A2" : upper
        }
    }

    private func makeLevelSymbol(for rawLevel: String) -> NSImage? {
        switch Self.normalizeGateLevel(rawLevel) {
        case "A1": return makeMenuSymbol("questionmark.circle.fill", tint: .systemBlue, pointSize: 10)
        case "A2": return makeMenuSymbol("doc.text.fill", tint: .systemPurple, pointSize: 10)
        case "A3": return makeMenuSymbol("exclamationmark.triangle.fill", tint: .systemOrange, pointSize: 10)
        case "A4": return makeMenuSymbol("arrow.triangle.merge", tint: .systemGreen, pointSize: 10)
        default: return makeMenuSymbol("circle.fill", tint: .secondaryLabelColor, pointSize: 8.5)
        }
    }

    private func makeCoordinatorModeSymbol(for mode: CoordinatorModeKind) -> NSImage? {
        let spec = mode.symbolSpec
        return makeMenuSymbol(spec.name, tint: spec.tint, pointSize: 9.5)
    }

    private func truncateMenuText(_ text: String, limit: Int) -> String {
        text.count > limit ? String(text.prefix(max(1, limit - 1))) + "…" : text
    }

    private func effectiveStatusActiveRunsCount(for controller: VernierProjectWindowController?) -> Int {
        guard let controller else { return 0 }
        let uiRuns = max(controller.menuActiveRunItems.count, controller.statusReportedActiveRunsCount ?? 0)
        return max(uiRuns, controller.effectiveCoordinatorState.activeCount)
    }

    private func updateStatusBarButton(locale: String? = nil) {
        guard let btn = statusItem?.button else { return }
        let t: (String, [String: String]) -> String = { VernierL10n.t($0, locale: locale, args: $1) }
        let active = activeController
        let pendingCount = active?.menuPendingItems.count ?? 0
        let activeCount = effectiveStatusActiveRunsCount(for: active)
        btn.title = pendingCount > 0 ? " \(pendingCount)" : (activeCount > 0 ? " \(activeCount)" : "")

        let projectName = active?.menuProjectName ?? "Vernier"
        let modeBadge: String
        if let active {
            modeBadge = t(active.deskManager.isOwningChild ? "status.mode.embedded" : "status.mode.connected", [:])
        } else {
            modeBadge = t("status.mode.noWindows", [:])
        }
        let coord = active?.effectiveCoordinatorState ?? CoordinatorMenuState()
        let breakerNote = coord.pausedByBreaker ? t("status.breakerNote", [:]) : ""
        btn.toolTip = [
            "Vernier · \(projectName) (\(modeBadge))",
            t("status.tooltip.coordinator", ["mode": coord.mode.displayTitle(locale: locale), "breaker": breakerNote]),
            t("status.tooltip.pending", ["count": "\(pendingCount)"]),
            t("status.tooltip.activeRuns", ["count": "\(activeCount)"]),
        ].joined(separator: "\n")
    }

    func rebuildStatusBarMenu(locale: String? = nil) {
        NotificationCenter.default.post(name: Notification.Name("Vernier.RefreshWidget"), object: nil)
        VernierAgentPanel.refreshVisible(locale: locale)
        if let locale, Bundle.main.bundleIdentifier != nil {
            UNUserNotificationCenter.current().setNotificationCategories([AgentNotification.category(locale: locale)])
        }
        guard let item = statusItem else { return }
        updateStatusBarButton(locale: locale)
        if isStatusMenuOpen {
            hasDeferredStatusMenuRebuild = true
            syncOpenStatusMenuCoordinatorItem(in: item.menu, locale: locale)
            return
        }

        let menu = NSMenu()
        menu.autoenablesItems = false
        menu.delegate = self

        let active = activeController
        let projectName = active?.menuProjectName ?? "Vernier"
        let headerSuffix: String
        if let active {
            headerSuffix = VernierL10n.t(active.deskManager.isOwningChild ? "status.mode.embedded" : "status.mode.connected", locale: locale)
        } else {
            headerSuffix = VernierL10n.t("status.mode.noWindows", locale: locale)
        }
        menu.addItem(.sectionHeader(title: "Vernier · \(projectName) (\(headerSuffix))"))
        menu.addItem(.separator())

        appendStatusQueueItems(to: menu, for: active, locale: locale)
        appendStatusActiveRuns(to: menu, for: active, locale: locale)
        appendStatusCoordinatorSection(to: menu, for: active, locale: locale)
        appendStatusOpenWindowsSection(to: menu, active: active, locale: locale)
        appendStatusActionItems(to: menu, locale: locale)
        item.menu = menu
    }

    private func appendStatusQueueItems(to menu: NSMenu, for controller: VernierProjectWindowController?, locale: String?) {
        let pendingItems = controller?.menuPendingItems ?? []
        if pendingItems.isEmpty {
            menu.addItem(.sectionHeader(title: VernierL10n.t("status.section.pending", locale: locale)))
            let empty = NSMenuItem(title: VernierL10n.t("status.pendingEmpty", locale: locale), action: nil, keyEquivalent: "")
            empty.isEnabled = false
            empty.image = makeMenuSymbol("checkmark.circle", tint: .secondaryLabelColor, pointSize: 9.5)
            menu.addItem(empty)
            return
        }
        menu.addItem(.sectionHeader(title: VernierL10n.t("status.section.pendingCount", locale: locale, args: ["count": "\(pendingItems.count)"])))
        for entry in pendingItems {
            let level = Self.normalizeGateLevel(entry.subtitle)
            let shortTitle = truncateMenuText(entry.title, limit: 42)
            let row = NSMenuItem(title: "\(entry.code) · \(level) — \(shortTitle)", action: #selector(statusMenuOpenEntity(_:)), keyEquivalent: "")
            row.target = self
            row.representedObject = entry.code
            row.image = makeLevelSymbol(for: level)
            row.toolTip = "\(entry.code) · \(level) — \(entry.title)"
            menu.addItem(row)
        }
    }

    private func appendStatusActiveRuns(to menu: NSMenu, for controller: VernierProjectWindowController?, locale: String?) {
        guard let controller else { return }
        let runs = controller.menuActiveRunItems
        guard !runs.isEmpty else { return }
        menu.addItem(.separator())
        menu.addItem(.sectionHeader(title: VernierL10n.t("status.section.activeRunsCount", locale: locale, args: ["count": "\(runs.count)"])))
        for run in runs {
            let part = run.subtitle.trimmingCharacters(in: .whitespacesAndNewlines)
            let badge = part.isEmpty ? run.code : "\(run.code) · \(part)"
            let shortTitle = truncateMenuText(run.title, limit: 38)
            let row = NSMenuItem(title: "\(badge) — \(shortTitle)", action: nil, keyEquivalent: "")
            row.submenu = liveAgentMenu(run, project: controller.notificationWindow, locale: locale)
            row.image = makeMenuSymbol("circle.fill", tint: .systemGreen, pointSize: 8.5, weight: .semibold)
            row.toolTip = "\(badge) — \(run.title)"
            menu.addItem(row)
        }
    }

    private func appendStatusCoordinatorSection(to menu: NSMenu, for controller: VernierProjectWindowController?, locale: String?) {
        menu.addItem(.separator())
        menu.addItem(.sectionHeader(title: VernierL10n.t("status.section.coordinator", locale: locale)))

        let coord = controller?.effectiveCoordinatorState ?? CoordinatorMenuState()
        let canControl = controller != nil && controller?.activeDeskURL != nil && controller?.isShowingBootScreen == false

        let modeItem = NSMenuItem(
            title: VernierL10n.t("status.coordinator.mode", locale: locale, args: ["mode": coord.mode.displayTitle(locale: locale)]),
            action: nil,
            keyEquivalent: ""
        )
        modeItem.tag = coordinatorModeMenuItemTag
        modeItem.image = makeCoordinatorModeSymbol(for: coord.mode)
        modeItem.toolTip = coord.tooltipText(locale: locale)

        let modeSubmenu = NSMenu(title: VernierL10n.t("status.coordinator.modeMenuTitle", locale: locale))
        modeSubmenu.autoenablesItems = false
        for mode in CoordinatorModeKind.switchable {
            let opt = NSMenuItem(title: mode.displayTitle(locale: locale), action: #selector(statusMenuSelectCoordinatorMode(_:)), keyEquivalent: "")
            opt.target = self
            opt.representedObject = mode.rawValue
            opt.image = makeCoordinatorModeSymbol(for: mode)
            opt.state = (coord.mode == mode) ? .on : .off
            opt.isEnabled = canControl
            opt.toolTip = mode.detailDescription(locale: locale)
            modeSubmenu.addItem(opt)
        }
        modeItem.submenu = modeSubmenu
        menu.addItem(modeItem)

        if effectiveStatusActiveRunsCount(for: controller) > 0 {
            let stopItem = NSMenuItem(title: VernierL10n.t("status.coordinator.stopAll", locale: locale), action: #selector(statusMenuStopAllAgents), keyEquivalent: "")
            stopItem.target = self
            stopItem.isEnabled = canControl
            stopItem.image = makeMenuSymbol("stop.circle.fill", tint: .systemRed, pointSize: 10)
            stopItem.toolTip = VernierL10n.t("status.coordinator.stopAllTooltip", locale: locale)
            menu.addItem(stopItem)
        }
    }

    private func appendStatusOpenWindowsSection(to menu: NSMenu, active: VernierProjectWindowController?, locale: String?) {
        let openWindows = windowRegistry.orderedControllers
        guard openWindows.count > 1 else { return }
        let openNames = openWindows.map {
            NotificationWindow.baseName(displayName: $0.displayName, menuProjectName: $0.menuProjectName)
        }
        let duplicates = NotificationWindow.duplicateDisplayNames(in: openNames)
        menu.addItem(.separator())
        menu.addItem(.sectionHeader(title: VernierL10n.t("status.section.openWindowsCount", locale: locale, args: ["count": "\(openWindows.count)"])))
        for controller in openWindows {
            let label = NotificationWindow.makeSubtitle(
                displayName: controller.displayName,
                menuProjectName: controller.menuProjectName,
                repoPath: controller.repoPath,
                duplicateDisplayNames: duplicates,
                branch: nil
            )
            let title = "\(label) (:\(controller.port))"
            let row = NSMenuItem(title: title, action: #selector(statusMenuSelectWindow(_:)), keyEquivalent: "")
            row.target = self
            row.representedObject = controller.registryKey
            row.state = (controller === active) ? .on : .off
            row.image = makeMenuSymbol("macwindow", tint: nil, pointSize: 10)
            menu.addItem(row)
        }
    }

    private func syncOpenStatusMenuCoordinatorItem(in menu: NSMenu?, locale: String? = nil) {
        guard let modeItem = menu?.item(withTag: coordinatorModeMenuItemTag) else { return }
        let active = activeController
        let coord = active?.effectiveCoordinatorState ?? CoordinatorMenuState()
        let canControl = active != nil && active?.activeDeskURL != nil && active?.isShowingBootScreen == false
        modeItem.title = VernierL10n.t("status.coordinator.mode", locale: locale, args: ["mode": coord.mode.displayTitle(locale: locale)])
        modeItem.image = makeCoordinatorModeSymbol(for: coord.mode)
        modeItem.toolTip = coord.tooltipText(locale: locale)
        for sub in modeItem.submenu?.items ?? [] {
            let optMode = CoordinatorModeKind(rawMode: sub.representedObject as? String)
            sub.state = (coord.mode == optMode) ? .on : .off
            sub.isEnabled = canControl
        }
    }

    private func makeActionMenuItem(
        _ title: String,
        symbol: String,
        action: Selector,
        key: String = "",
        mods: NSEvent.ModifierFlags = [.command],
        target: AnyObject? = nil
    ) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: action, keyEquivalent: key)
        if !key.isEmpty { item.keyEquivalentModifierMask = mods }
        item.target = target ?? self
        item.image = makeMenuSymbol(symbol, tint: nil, pointSize: 10)
        return item
    }

    private func appendStatusActionItems(to menu: NSMenu, locale: String?) {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem(t("status.action.showDesk"), symbol: "macwindow", action: #selector(statusMenuShowDesk)))
        menu.addItem(makeActionMenuItem(LiveAgentLabels.localized(locale).panel, symbol: "rectangle.inset.filled", action: #selector(showAgentPanel)))
        menu.addItem(makeActionMenuItem(t("status.action.openCoordinator"), symbol: "rectangle.3.group", action: #selector(statusMenuOpenCoordinator)))
        menu.addItem(makeActionMenuItem(t("status.action.search"), symbol: "magnifyingglass", action: #selector(menuOpenSearch), key: "k"))

        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem(t("menu.file.openRepo"), symbol: "folder", action: #selector(menuChooseRepository), key: "o"))
        menu.addItem(makeActionMenuItem(t("menu.file.newWindow"), symbol: "macwindow.badge.plus", action: #selector(openRepositoryInNewWindow(_:)), key: "n"))
        menu.addItem(makeActionMenuItem(t("menu.file.rebuild"), symbol: "hammer", action: #selector(menuRebuildAndRelaunch), key: "b", mods: [.command, .shift]))
        menu.addItem(makeActionMenuItem(t("menu.app.settings"), symbol: "gearshape", action: #selector(menuOpenSettings), key: ","))

        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem(t("menu.app.quit"), symbol: "power", action: #selector(NSApplication.terminate(_:)), key: "q", target: NSApp))
    }

    func menuWillOpen(_ menu: NSMenu) {
        guard menu === statusItem?.menu else { return }
        isStatusMenuOpen = true
        refreshCoordinatorStatus(force: true)
    }

    func menuDidClose(_ menu: NSMenu) {
        guard menu === statusItem?.menu else { return }
        isStatusMenuOpen = false
        if hasDeferredStatusMenuRebuild {
            hasDeferredStatusMenuRebuild = false
            rebuildStatusBarMenu()
        }
    }

    @objc func statusMenuShowDesk() {
        if let active = activeController {
            active.focusWindow()
        } else {
            menuChooseRepository()
        }
    }

    @objc func statusMenuSelectWindow(_ sender: NSMenuItem) {
        guard let key = sender.representedObject as? String,
              let controller = windowRegistry.controllersByRepo[key] else { return }
        controller.focusWindow()
    }

    @objc func statusMenuOpenCoordinator() { sendNativeCommand("coordinator") }

    @objc func statusMenuSelectCoordinatorMode(_ sender: NSMenuItem) {
        let mode = CoordinatorModeKind(rawMode: sender.representedObject as? String)
        guard mode != .off else { return }
        setCoordinatorMode(mode)
    }

    @objc func statusMenuStopAllAgents() { stopAllCoordinatorAgents() }

    @objc func statusMenuOpenEntity(_ sender: NSMenuItem) {
        guard let code = sender.representedObject as? String else { return }
        activeController?.sendNativeCommand("open:\(code)")
    }

    // MARK: - Native Notifications

    func setupNotifications() {
        guard Bundle.main.bundleIdentifier != nil else { return }
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        center.setNotificationCategories([AgentNotification.category()])
        center.requestAuthorization(options: [.alert, .sound, .badge]) { [weak self] granted, _ in
            Task { @MainActor in
                self?.notificationsAuthorized = granted
                self?.pushNotifyStatusToWeb(toastMessage: nil)
            }
        }
    }

    func pushNotifyStatusToWeb(
        toastMessage: String? = nil,
        toastKind: String = "info",
        source: NotificationWindow? = nil
    ) {
        let resolvedSource = source ?? activeController?.notificationWindow
        windowRegistry.forEachNotificationWindow { target, view in
            let message = (resolvedSource == nil || resolvedSource == target) ? toastMessage : nil
            let payload: [String: Any] = [
                "status": notificationsAuthorized ? "granted" : "denied",
                "enabled": notificationsAuthorized && notificationsUserEnabled,
                "toastMessage": message ?? NSNull(),
                "toastKind": toastKind,
            ]
            guard let encoded = encodeJSJSON(payload) else { return }
            view.evaluateJavaScript("window.__vernierNativeNotifyStatus && window.__vernierNativeNotifyStatus(\(encoded))")
        }
    }

    func deliverNotification(
        id: String,
        title: String,
        body: String,
        code: String?,
        force: Bool = false,
        source: NotificationWindow,
        branch: String? = nil
    ) {
        guard let identifier = source.identifier(id) else { return }
        guard Bundle.main.bundleIdentifier != nil else { return }
        guard force || (notificationsAuthorized && notificationsUserEnabled) else { return }
        let content = UNMutableNotificationContent()
        content.title = title
        let subtitle = notificationSubtitle(for: source, branch: branch)
        if !subtitle.isEmpty {
            content.subtitle = subtitle
        }
        content.body = body
        content.sound = .default
        content.threadIdentifier = source.threadIdentifier
        if let code {
            content.userInfo = ["code": code]
            if LiveAgentCommand.isTask(code) { content.categoryIdentifier = AgentNotification.categoryID }
        }
        let req = UNNotificationRequest(identifier: identifier, content: content, trigger: nil)
        UNUserNotificationCenter.current().add(req) { error in
            if let error {
                VernierLog.notifications.error("Notification delivery failed: \(error.localizedDescription, privacy: .public)")
            }
        }
    }

    private func notificationSubtitle(for source: NotificationWindow, branch: String?) -> String {
        guard let controller = windowRegistry.controller(forNotificationWindow: source) else {
            return ""
        }
        let openNames = windowRegistry.orderedControllers.map {
            NotificationWindow.baseName(displayName: $0.displayName, menuProjectName: $0.menuProjectName)
        }
        let duplicates = NotificationWindow.duplicateDisplayNames(in: openNames)
        let explicitBranch = branch?.trimmingCharacters(in: .whitespacesAndNewlines)
        let resolvedBranch = (explicitBranch?.isEmpty == false) ? explicitBranch : controller.currentBranch
        return NotificationWindow.makeSubtitle(
            displayName: controller.displayName,
            menuProjectName: controller.menuProjectName,
            repoPath: controller.repoPath,
            duplicateDisplayNames: duplicates,
            branch: resolvedBranch
        )
    }

    func handleNotifyControl(_ action: String, source: NotificationWindow) {
        switch action {
        case "status":
            Task { @MainActor in
                let settings = await UNUserNotificationCenter.current().notificationSettings()
                self.notificationsAuthorized =
                    settings.authorizationStatus == .authorized ||
                    settings.authorizationStatus == .provisional
                self.pushNotifyStatusToWeb()
            }
        case "open-settings":
            openNotificationSystemSettings()
        case "test":
            handleNotifyTestAction(source: source)
        case "toggle":
            handleNotifyToggleAction(source: source)
        default:
            break
        }
    }

    private func openNotificationSystemSettings() {
        if let url = URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension") {
            NSWorkspace.shared.open(url)
        }
    }

    private func handleNotifyTestAction(source: NotificationWindow) {
        Task { @MainActor in
            let center = UNUserNotificationCenter.current()
            let granted: Bool
            do {
                granted = try await center.requestAuthorization(options: [.alert, .sound, .badge])
            } catch {
                VernierLog.notifications.error("Notification test authorization failed: \(error.localizedDescription, privacy: .public)")
                granted = false
            }
            self.notificationsAuthorized = granted
            if granted {
                let pending = self.windowRegistry.controller(forNotificationWindow: source)?.menuPendingItems.first
                self.deliverNotification(
                    id: "vernier-test-\(Int(Date().timeIntervalSince1970))",
                    title: VernierL10n.t("notify.test.title"),
                    body: pending.map { VernierL10n.t("notify.test.bodyPending", args: ["code": $0.code, "title": $0.title]) }
                        ?? VernierL10n.t("notify.test.bodyDefault"),
                    code: pending?.code,
                    force: true,
                    source: source
                )
                self.pushNotifyStatusToWeb(toastMessage: VernierL10n.t("notify.toast.testSent"), toastKind: "success", source: source)
            } else {
                self.pushNotifyStatusToWeb(
                    toastMessage: VernierL10n.t("notify.toast.allowInSettings"),
                    toastKind: "warning",
                    source: source
                )
                self.openNotificationSystemSettings()
            }
        }
    }

    private func handleNotifyToggleAction(source: NotificationWindow) {
        Task { @MainActor in
            let center = UNUserNotificationCenter.current()
            let settings = await center.notificationSettings()
            if settings.authorizationStatus == .denied {
                self.notificationsAuthorized = false
                self.pushNotifyStatusToWeb(
                    toastMessage: VernierL10n.t("notify.toast.deniedOpeningSettings"),
                    toastKind: "warning", source: source
                )
                self.openNotificationSystemSettings()
                return
            }
            if settings.authorizationStatus == .notDetermined {
                let granted: Bool
                do {
                    granted = try await center.requestAuthorization(options: [.alert, .sound, .badge])
                } catch {
                    VernierLog.notifications.error("Notification toggle authorization failed: \(error.localizedDescription, privacy: .public)")
                    granted = false
                }
                self.notificationsAuthorized = granted
                self.notificationsUserEnabled = granted
                if granted {
                    self.deliverNotification(
                        id: "vernier-enabled-\(Int(Date().timeIntervalSince1970))",
                        title: VernierL10n.t("notify.enabled.title"),
                        body: VernierL10n.t("notify.enabled.bodyInitial"),
                        code: nil,
                        force: true, source: source
                    )
                    self.pushNotifyStatusToWeb(toastMessage: VernierL10n.t("notify.toast.enabled"), toastKind: "success", source: source)
                } else {
                    self.pushNotifyStatusToWeb(toastMessage: VernierL10n.t("notify.toast.declined"), toastKind: "warning", source: source)
                }
                return
            }
            self.notificationsAuthorized = true
            let next = !self.notificationsUserEnabled
            self.notificationsUserEnabled = next
            if !next {
                let pending = await center.pendingNotificationRequests()
                let reminders = pending.filter { $0.content.categoryIdentifier == AgentNotification.categoryID }
                center.removePendingNotificationRequests(withIdentifiers: reminders.map(\.identifier))
            }
            if next {
                let pending = self.windowRegistry.controller(forNotificationWindow: source)?.menuPendingItems.first
                self.deliverNotification(
                    id: "vernier-enabled-\(Int(Date().timeIntervalSince1970))",
                    title: VernierL10n.t("notify.enabled.title"),
                    body: pending.map { VernierL10n.t("notify.enabled.bodyPending", args: ["code": $0.code, "title": $0.title]) }
                        ?? VernierL10n.t("notify.enabled.bodyDefault"),
                    code: pending?.code,
                    force: true, source: source
                )
                self.pushNotifyStatusToWeb(toastMessage: VernierL10n.t("notify.toast.enabled"), toastKind: "success", source: source)
            } else {
                self.pushNotifyStatusToWeb(toastMessage: VernierL10n.t("notify.toast.disabled"), toastKind: "info", source: source)
            }
        }
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        completionHandler([.banner, .sound, .list])
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping () -> Void
    ) {
        let request = response.notification.request
        let code = request.content.userInfo["code"] as? String
        guard let destination = NotificationWindow.destination(for: request.identifier),
              let action = AgentNotification.action(response.actionIdentifier, code: code) else {
            completionHandler()
            return
        }
        Task { @MainActor in
            defer { completionHandler() }
            await self.handleAgentNotification(action, request: request, destination: destination, center: center)
        }
    }
}

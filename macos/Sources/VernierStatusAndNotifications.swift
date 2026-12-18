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

    private func makeMenuSymbol(_ systemName: String, tint: NSColor? = nil, pointSize: CGFloat = 10, weight: NSFont.Weight = .medium) -> NSImage? {
        guard let base = NSImage(systemSymbolName: systemName, accessibilityDescription: nil) else { return nil }
        var config = NSImage.SymbolConfiguration(pointSize: pointSize, weight: weight)
        if let tint {
            config = config.applying(NSImage.SymbolConfiguration(paletteColors: [tint]))
        }
        let image = base.withSymbolConfiguration(config) ?? base
        image.isTemplate = (tint == nil)
        return image
    }

    private func makeLevelSymbol(for rawLevel: String) -> NSImage? {
        switch rawLevel.trimmingCharacters(in: .whitespacesAndNewlines).uppercased() {
        case "L1": return makeMenuSymbol("questionmark.circle.fill", tint: .systemBlue, pointSize: 10)
        case "L2": return makeMenuSymbol("doc.text.fill", tint: .systemPurple, pointSize: 10)
        case "L3": return makeMenuSymbol("exclamationmark.triangle.fill", tint: .systemOrange, pointSize: 10)
        case "L4": return makeMenuSymbol("arrow.triangle.merge", tint: .systemGreen, pointSize: 10)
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

    private func updateStatusBarButton() {
        guard let btn = statusItem?.button else { return }
        let active = activeController
        let pendingCount = active?.menuPendingItems.count ?? 0
        let activeCount = effectiveStatusActiveRunsCount(for: active)
        btn.title = pendingCount > 0 ? " \(pendingCount)" : (activeCount > 0 ? " \(activeCount)" : "")

        let projectName = active?.menuProjectName ?? "Vernier"
        let modeBadge: String
        if let active {
            modeBadge = active.deskManager.isOwningChild ? "встроенный" : "подключён"
        } else {
            modeBadge = "нет открытых окон"
        }
        let coord = active?.effectiveCoordinatorState ?? CoordinatorMenuState()
        let breakerNote = coord.pausedByBreaker ? " (предохранитель)" : ""
        btn.toolTip = [
            "Vernier · \(projectName) (\(modeBadge))",
            "Координатор: \(coord.mode.displayTitle)\(breakerNote)",
            "Ждут решения: \(pendingCount)",
            "Агенты в работе: \(activeCount)",
        ].joined(separator: "\n")
    }

    func rebuildStatusBarMenu() {
        guard let item = statusItem else { return }
        updateStatusBarButton()
        if isStatusMenuOpen {
            hasDeferredStatusMenuRebuild = true
            syncOpenStatusMenuCoordinatorItem(in: item.menu)
            return
        }

        let menu = NSMenu()
        menu.autoenablesItems = false
        menu.delegate = self

        let active = activeController
        let projectName = active?.menuProjectName ?? "Vernier"
        let headerSuffix: String
        if let active {
            headerSuffix = active.deskManager.isOwningChild ? "встроенный" : "подключён"
        } else {
            headerSuffix = "нет открытых окон"
        }
        menu.addItem(.sectionHeader(title: "Vernier · \(projectName) (\(headerSuffix))"))
        menu.addItem(.separator())

        appendStatusQueueItems(to: menu, for: active)
        appendStatusActiveRuns(to: menu, for: active)
        appendStatusCoordinatorSection(to: menu, for: active)
        appendStatusOpenWindowsSection(to: menu, active: active)
        appendStatusActionItems(to: menu)
        item.menu = menu
    }

    private func appendStatusQueueItems(to menu: NSMenu, for controller: VernierProjectWindowController?) {
        let pendingItems = controller?.menuPendingItems ?? []
        if pendingItems.isEmpty {
            menu.addItem(.sectionHeader(title: "Ждут решения"))
            let empty = NSMenuItem(title: "Очередь решений пуста", action: nil, keyEquivalent: "")
            empty.isEnabled = false
            empty.image = makeMenuSymbol("checkmark.circle", tint: .secondaryLabelColor, pointSize: 9.5)
            menu.addItem(empty)
            return
        }
        menu.addItem(.sectionHeader(title: "Ждут решения (\(pendingItems.count))"))
        for entry in pendingItems {
            let level = entry.subtitle.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
            let shortTitle = truncateMenuText(entry.title, limit: 42)
            let row = NSMenuItem(title: "\(entry.code) · \(level) — \(shortTitle)", action: #selector(statusMenuOpenEntity(_:)), keyEquivalent: "")
            row.target = self
            row.representedObject = entry.code
            row.image = makeLevelSymbol(for: level)
            row.toolTip = "\(entry.code) · \(level) — \(entry.title)"
            menu.addItem(row)
        }
    }

    private func appendStatusActiveRuns(to menu: NSMenu, for controller: VernierProjectWindowController?) {
        let runs = controller?.menuActiveRunItems ?? []
        guard !runs.isEmpty else { return }
        menu.addItem(.separator())
        menu.addItem(.sectionHeader(title: "Агенты в работе (\(runs.count))"))
        for run in runs {
            let part = run.subtitle.trimmingCharacters(in: .whitespacesAndNewlines)
            let badge = part.isEmpty ? run.code : "\(run.code) · \(part)"
            let shortTitle = truncateMenuText(run.title, limit: 38)
            let row = NSMenuItem(title: "\(badge) — \(shortTitle)", action: #selector(statusMenuOpenEntity(_:)), keyEquivalent: "")
            row.target = self
            row.representedObject = run.code
            row.image = makeMenuSymbol("circle.fill", tint: .systemGreen, pointSize: 8.5, weight: .semibold)
            row.toolTip = "\(badge) — \(run.title)"
            menu.addItem(row)
        }
    }

    private func appendStatusCoordinatorSection(to menu: NSMenu, for controller: VernierProjectWindowController?) {
        menu.addItem(.separator())
        menu.addItem(.sectionHeader(title: "Координатор"))

        let coord = controller?.effectiveCoordinatorState ?? CoordinatorMenuState()
        let canControl = controller != nil && controller?.activeDeskURL != nil && controller?.isShowingBootScreen == false

        let modeItem = NSMenuItem(title: "Режим: \(coord.mode.displayTitle)", action: nil, keyEquivalent: "")
        modeItem.tag = coordinatorModeMenuItemTag
        modeItem.image = makeCoordinatorModeSymbol(for: coord.mode)
        modeItem.toolTip = coord.tooltipText

        let modeSubmenu = NSMenu(title: "Режим координатора")
        modeSubmenu.autoenablesItems = false
        for mode in CoordinatorModeKind.switchable {
            let opt = NSMenuItem(title: mode.displayTitle, action: #selector(statusMenuSelectCoordinatorMode(_:)), keyEquivalent: "")
            opt.target = self
            opt.representedObject = mode.rawValue
            opt.image = makeCoordinatorModeSymbol(for: mode)
            opt.state = (coord.mode == mode) ? .on : .off
            opt.isEnabled = canControl
            opt.toolTip = mode.detailDescription
            modeSubmenu.addItem(opt)
        }
        modeItem.submenu = modeSubmenu
        menu.addItem(modeItem)

        if effectiveStatusActiveRunsCount(for: controller) > 0 {
            let stopItem = NSMenuItem(title: "Остановить всех агентов", action: #selector(statusMenuStopAllAgents), keyEquivalent: "")
            stopItem.target = self
            stopItem.isEnabled = canControl
            stopItem.image = makeMenuSymbol("stop.circle.fill", tint: .systemRed, pointSize: 10)
            stopItem.toolTip = "Поставить координатор на паузу и остановить все активные запуски"
            menu.addItem(stopItem)
        }
    }

    private func appendStatusOpenWindowsSection(to menu: NSMenu, active: VernierProjectWindowController?) {
        let openWindows = windowRegistry.orderedControllers
        guard openWindows.count > 1 else { return }
        let openNames = openWindows.map {
            NotificationWindow.baseName(displayName: $0.displayName, menuProjectName: $0.menuProjectName)
        }
        let duplicates = NotificationWindow.duplicateDisplayNames(in: openNames)
        menu.addItem(.separator())
        menu.addItem(.sectionHeader(title: "Открытые окна (\(openWindows.count))"))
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

    private func syncOpenStatusMenuCoordinatorItem(in menu: NSMenu?) {
        guard let modeItem = menu?.item(withTag: coordinatorModeMenuItemTag) else { return }
        let active = activeController
        let coord = active?.effectiveCoordinatorState ?? CoordinatorMenuState()
        let canControl = active != nil && active?.activeDeskURL != nil && active?.isShowingBootScreen == false
        modeItem.title = "Режим: \(coord.mode.displayTitle)"
        modeItem.image = makeCoordinatorModeSymbol(for: coord.mode)
        modeItem.toolTip = coord.tooltipText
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

    private func appendStatusActionItems(to menu: NSMenu) {
        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem("Показать стол", symbol: "macwindow", action: #selector(statusMenuShowDesk)))
        menu.addItem(makeActionMenuItem("Открыть Штаб", symbol: "rectangle.3.group", action: #selector(statusMenuOpenCoordinator)))
        menu.addItem(makeActionMenuItem("Поиск и команды…", symbol: "magnifyingglass", action: #selector(menuOpenSearch), key: "k"))

        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem("Открыть репозиторий…", symbol: "folder", action: #selector(menuChooseRepository), key: "o"))
        menu.addItem(makeActionMenuItem("Новое окно для репозитория…", symbol: "macwindow.badge.plus", action: #selector(openRepositoryInNewWindow(_:)), key: "n"))
        menu.addItem(makeActionMenuItem("Пересобрать и обновить Vernier…", symbol: "arrow.triangle.2.circlepath", action: #selector(menuRebuildAndRelaunch), key: "b", mods: [.command, .shift]))
        menu.addItem(makeActionMenuItem("Настройки…", symbol: "gearshape", action: #selector(menuOpenSettings), key: ","))

        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem("Завершить Vernier", symbol: "power", action: #selector(NSApplication.terminate(_:)), key: "q", target: NSApp))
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
        }
        let req = UNNotificationRequest(identifier: identifier, content: content, trigger: nil)
        UNUserNotificationCenter.current().add(req) { error in
            if let error {
                NSLog("Vernier notification error: \(error.localizedDescription)")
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
            let granted = (try? await center.requestAuthorization(options: [.alert, .sound, .badge])) ?? false
            self.notificationsAuthorized = granted
            if granted {
                let pending = self.windowRegistry.controller(forNotificationWindow: source)?.menuPendingItems.first
                self.deliverNotification(
                    id: "vernier-test-\(Int(Date().timeIntervalSince1970))",
                    title: "Vernier · уведомления работают",
                    body: pending.map { "\($0.code) ждёт решения: \($0.title)" } ?? "Нативные баннеры macOS подключены.",
                    code: pending?.code,
                    force: true,
                    source: source
                )
                self.pushNotifyStatusToWeb(toastMessage: "Тестовое уведомление отправлено в macOS", toastKind: "success", source: source)
            } else {
                self.pushNotifyStatusToWeb(
                    toastMessage: "Разрешите уведомления для Vernier в Системных настройках → Уведомления",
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
                    toastMessage: "Уведомления запрещены в macOS — открываю Системные настройки",
                    toastKind: "warning", source: source
                )
                self.openNotificationSystemSettings()
                return
            }
            if settings.authorizationStatus == .notDetermined {
                let granted = (try? await center.requestAuthorization(options: [.alert, .sound, .badge])) ?? false
                self.notificationsAuthorized = granted
                self.notificationsUserEnabled = granted
                if granted {
                    self.deliverNotification(
                        id: "vernier-enabled-\(Int(Date().timeIntervalSince1970))",
                        title: "Уведомления Vernier включены",
                        body: "Новые задачи и ответы агентов появятся в центре уведомлений macOS.",
                        code: nil,
                        force: true, source: source
                    )
                    self.pushNotifyStatusToWeb(toastMessage: "Нативные уведомления macOS включены", toastKind: "success", source: source)
                } else {
                    self.pushNotifyStatusToWeb(toastMessage: "Доступ к уведомлениям macOS отклонён", toastKind: "warning", source: source)
                }
                return
            }
            self.notificationsAuthorized = true
            let next = !self.notificationsUserEnabled
            self.notificationsUserEnabled = next
            if next {
                let pending = self.windowRegistry.controller(forNotificationWindow: source)?.menuPendingItems.first
                self.deliverNotification(
                    id: "vernier-enabled-\(Int(Date().timeIntervalSince1970))",
                    title: "Уведомления Vernier включены",
                    body: pending.map { "Сейчас ждёт решения: \($0.code) — \($0.title)" } ?? "Новые события появятся в центре уведомлений macOS.",
                    code: pending?.code,
                    force: true, source: source
                )
                self.pushNotifyStatusToWeb(toastMessage: "Нативные уведомления macOS включены", toastKind: "success", source: source)
            } else {
                self.pushNotifyStatusToWeb(toastMessage: "Уведомления macOS выключены", toastKind: "info", source: source)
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
        let destination = NotificationWindow.destination(for: request.identifier)
        Task { @MainActor in
            guard let destination else { return }
            self.windowRegistry.openNotification(
                in: destination,
                code: code,
                encodeJSJSON: self.encodeJSJSON
            )
        }
        completionHandler()
    }
}

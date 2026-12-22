import AppKit
import Foundation
import WebKit

extension VernierAppDelegate {
    // MARK: - Alert & Panel Presentation Helper

    func presentAlert(
        _ alert: NSAlert,
        over targetWindow: NSWindow? = nil,
        completion: (@MainActor (NSApplication.ModalResponse) -> Void)? = nil
    ) {
        let hostWindow = targetWindow ?? activeController?.window
        if let hostWindow, hostWindow.isVisible {
            if let completion { alert.beginSheetModal(for: hostWindow, completionHandler: completion) }
            else { alert.beginSheetModal(for: hostWindow) }
        } else {
            completion?(alert.runModal())
        }
    }

    // MARK: - Native Menu Actions

    @objc func menuReload() { activeController?.reload() }
    @objc func menuRestartServer() { activeController?.bootDesk(forceRestart: true) }
    @objc func menuRebuildAndRelaunch() { requestRebuildAndRelaunch() }

    func requestRebuildAndRelaunch(from targetController: VernierProjectWindowController? = nil) {
        guard !isRebuilding else { return }
        let target = targetController ?? activeController
        target?.focusWindow()
        NSApp.activate(ignoringOtherApps: true)

        let manager = target?.deskManager ?? DeskProcessManager()
        guard let sourceRepo = manager.canRebuildFromRepo(extraCandidates: windowRegistry.openRepoPaths) else {
            let alert = NSAlert()
            alert.alertStyle = .warning
            alert.messageText = VernierL10n.t("alert.rebuild.repoNotFound.title")
            alert.informativeText = VernierL10n.t("alert.rebuild.repoNotFound.detail")
            alert.addButton(withTitle: VernierL10n.t("common.ok"))
            presentAlert(alert, over: target?.window)
            return
        }

        isRebuilding = true
        Task { @MainActor [weak self, weak target] in
            guard let self else { return }
            let activeRunsCount = await self.resolveActiveAgentRunsCount()
            if activeRunsCount == 0 {
                self.executeRebuildAndRelaunch(target: target, sourceRepo: sourceRepo)
                return
            }
            self.presentActiveRunsRebuildAlert(activeRunsCount: activeRunsCount, sourceRepo: sourceRepo, target: target)
        }
    }

    private func presentActiveRunsRebuildAlert(
        activeRunsCount: Int, sourceRepo: String, target: VernierProjectWindowController?
    ) {
        let confirm = NSAlert()
        confirm.alertStyle = .warning
        confirm.messageText = VernierL10n.t("alert.rebuild.activeRuns.title", args: ["runs": formatActiveRunsCount(activeRunsCount)])
        confirm.informativeText = makeActiveRunsRebuildWarningText(activeRunsCount: activeRunsCount, sourceRepo: sourceRepo)
        let cancelButton = confirm.addButton(withTitle: VernierL10n.t("common.cancel"))
        cancelButton.keyEquivalent = "\u{1b}"
        let rebuildButton = confirm.addButton(withTitle: VernierL10n.t("alert.rebuild.activeRuns.confirm"))
        rebuildButton.hasDestructiveAction = true

        presentAlert(confirm, over: target?.window) { [weak self, weak target] resp in
            guard let self else { return }
            guard resp == .alertSecondButtonReturn else {
                self.isRebuilding = false
                return
            }
            self.executeRebuildAndRelaunch(target: target, sourceRepo: sourceRepo)
        }
    }

    private func makeActiveRunsRebuildWarningText(activeRunsCount: Int, sourceRepo: String) -> String {
        let allRuns = windowRegistry.orderedControllers.flatMap(\.menuActiveRunItems)
        let labels = allRuns.prefix(4).map { $0.subtitle.isEmpty ? $0.code : "\($0.code) \($0.subtitle)" }
        let activeTasksLine: String
        if !labels.isEmpty {
            let extra = allRuns.count - labels.count
            let suffix = extra > 0 ? VernierL10n.t("alert.rebuild.activeRuns.andMore", args: ["count": "\(extra)"]) : ""
            activeTasksLine = VernierL10n.t(
                "alert.rebuild.activeRuns.tasksLine",
                args: ["tasks": labels.joined(separator: ", "), "suffix": suffix]
            )
        } else {
            activeTasksLine = "\n"
        }
        return VernierL10n.t(
            "alert.rebuild.activeRuns.detail",
            args: ["count": "\(activeRunsCount)", "tasksLine": activeTasksLine, "repo": sourceRepo]
        )
    }

    private func executeRebuildAndRelaunch(target: VernierProjectWindowController?, sourceRepo: String) {
        if let target {
            target.activeDeskURL = nil
            target.renderBootScreen(
                title: VernierL10n.t("boot.rebuild.title"),
                subtitle: VernierL10n.t("boot.rebuild.subtitle"),
                errorLogs: nil
            )
        }
        let manager = target?.deskManager ?? DeskProcessManager()
        let extraCandidates = [sourceRepo] + windowRegistry.openRepoPaths
        Task { @MainActor [weak self, weak target] in
            guard let self else { return }
            switch await manager.rebuildAndRelaunchFromRepo(extraCandidates: extraCandidates) {
            case .success:
                self.windowRegistry.stopAllForTermination()
                NSApp.terminate(nil)
            case .failure(let err):
                self.isRebuilding = false
                target?.renderBootScreen(
                    title: VernierL10n.t("boot.rebuild.failedTitle"),
                    subtitle: VernierL10n.t("boot.rebuild.failedSubtitle"),
                    errorLogs: err.localizedDescription
                )
            }
        }
    }

    @objc func menuChooseRepository() {
        presentRepositoryChooser(title: VernierL10n.t("dialog.chooseRepo.title"), closeDemoIfPresent: true)
    }

    @objc func openRepositoryInNewWindow(_ sender: Any?) {
        presentRepositoryChooser(title: VernierL10n.t("dialog.openRepoNewWindow.title"), closeDemoIfPresent: false)
    }

    private func presentRepositoryChooser(title: String, closeDemoIfPresent: Bool) {
        let hostWindow = activeController?.window
        if let hostWindow, hostWindow.isVisible { hostWindow.makeKeyAndOrderFront(nil) }
        NSApp.activate(ignoringOtherApps: true)
        let panel = NSOpenPanel()
        panel.title = title
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.allowsMultipleSelection = false
        panel.prompt = VernierL10n.t("common.open")
        let currentRepo = activeController?.repoPath ?? DeskProcessManager.defaultRepoPath
        if !currentRepo.isEmpty {
            panel.directoryURL = URL(fileURLWithPath: currentRepo).deletingLastPathComponent()
        }
        let handleSelection: @MainActor (NSApplication.ModalResponse) -> Void = { [weak self] resp in
            guard let self, resp == .OK, let url = panel.url else { return }
            self.windowRegistry.openOrFocus(repoPath: url.path, closeDemoIfPresent: closeDemoIfPresent)
        }
        if let hostWindow, hostWindow.isVisible { panel.beginSheetModal(for: hostWindow, completionHandler: handleSelection) }
        else { panel.begin(completionHandler: handleSelection) }
    }

    @objc func menuOpenRecentRepo(_ sender: NSMenuItem) {
        guard let path = sender.representedObject as? String else { return }
        windowRegistry.openOrFocus(repoPath: path, closeDemoIfPresent: true)
    }

    @objc func menuOpenDemoMode() { windowRegistry.openOrFocusDemo() }

    @objc func menuInstallCLI() {
        let hostWindow = activeController?.window
        hostWindow?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        let manager = activeController?.deskManager ?? DeskProcessManager()
        let alert = NSAlert()
        switch manager.installCLIToLocalBin() {
        case .success(let msg):
            alert.alertStyle = .informational
            alert.messageText = VernierL10n.t("alert.cli.installedTitle")
            alert.informativeText = VernierL10n.t("alert.cli.installedDetail", args: ["message": msg])
        case .failure(let err):
            alert.alertStyle = .warning
            alert.messageText = VernierL10n.t("alert.cli.failedTitle")
            alert.informativeText = err.localizedDescription
        }
        alert.addButton(withTitle: VernierL10n.t("common.ok"))
        presentAlert(alert, over: hostWindow)
    }

    @objc func menuZoomIn() { activeController?.zoomIn() }
    @objc func menuZoomOut() { activeController?.zoomOut() }
    @objc func menuZoomReset() { activeController?.zoomReset() }
    @objc func menuToggleTheme() { sendNativeCommand("toggle-theme") }
    @objc func menuOpenStream() { sendNativeCommand("stream") }
    @objc func menuOpenChat() { sendNativeCommand("chat") }
    @objc func menuOpenKnowledge() { sendNativeCommand("knowledge") }
    @objc func menuOpenGraph() { sendNativeCommand("graph") }
    @objc func menuOpenExpose() { sendNativeCommand("expose") }
    @objc func menuOpenSearch() { toggleSpotlight() }
    @objc func menuNewTask() { sendNativeCommand("new-task") }

    @objc func menuToggleLaunchAtLogin() {
        let target = !isLaunchAtLoginEnabled
        let result = applyLaunchAtLogin(target)
        syncLaunchAtLoginMenuItem()
        presentLaunchAtLoginNoticeIfNeeded(result)
    }

    func presentLaunchAtLoginNoticeIfNeeded(_ result: LaunchAtLoginResult, over window: NSWindow? = nil) {
        switch result {
        case .enabled, .disabled, .fallbackLaunchAgent:
            return
        case .requiresApproval:
            NSApp.activate(ignoringOtherApps: true)
            let alert = NSAlert()
            alert.alertStyle = .informational
            alert.messageText = VernierL10n.t("alert.login.approvalTitle")
            alert.informativeText = VernierL10n.t("alert.login.approvalDetail")
            alert.addButton(withTitle: VernierL10n.t("alert.login.openSettings"))
            alert.addButton(withTitle: VernierL10n.t("common.later"))
            presentAlert(alert, over: window) { [weak self] resp in
                if resp == .alertFirstButtonReturn {
                    self?.openLoginItemsSystemSettings()
                }
            }
        case .fallbackPreferenceOnly(_, let reason):
            NSApp.activate(ignoringOtherApps: true)
            let alert = NSAlert()
            alert.alertStyle = .warning
            alert.messageText = VernierL10n.t("alert.login.unavailableTitle")
            alert.informativeText = VernierL10n.t("alert.login.unavailableDetail", args: ["reason": reason])
            alert.addButton(withTitle: VernierL10n.t("common.ok"))
            presentAlert(alert, over: window)
        }
    }

    @objc func menuOpenSettings() {
        openSettingsDialog(for: activeController)
    }

    func openSettingsDialog(for targetController: VernierProjectWindowController?) {
        targetController?.focusWindow()
        NSApp.activate(ignoringOtherApps: true)

        let manager = targetController?.deskManager ?? DeskProcessManager()
        let alert = NSAlert()
        alert.messageText = VernierL10n.t("settings.title")
        alert.informativeText = VernierL10n.t("settings.info")
        let saveButton = alert.addButton(withTitle: VernierL10n.t("settings.saveApply"))
        alert.addButton(withTitle: VernierL10n.t("common.cancel"))

        let initial = SettingsSnapshot(
            mode: manager.serverMode,
            port: manager.port,
            url: manager.externalURL.absoluteString,
            repo: targetController?.repoPath ?? manager.repoPath,
            liveUI: manager.devLiveUIDir,
            launchAtLogin: isLaunchAtLoginEnabled
        )
        let modePicker = NSSegmentedControl(
            labels: [VernierL10n.t("settings.mode.embedded"), VernierL10n.t("settings.mode.external")],
            trackingMode: .selectOne, target: nil, action: nil
        )
        modePicker.selectedSegment = initial.mode == .managed ? 0 : 1
        let (portGroup, portField) = makeSettingsField("settings.port.placeholder", value: "\(initial.port)")
        let (urlGroup, urlField) = makeSettingsField("settings.url.placeholder", value: initial.url)
        let (repoGroup, repoField) = makeSettingsField("settings.repo.placeholder", value: initial.repo)
        let liveUICheck = NSButton(checkboxWithTitle: VernierL10n.t("settings.devLiveUI"), target: nil, action: nil)
        liveUICheck.state = initial.liveUI ? .on : .off
        let launchAtLoginCheck = NSButton(checkboxWithTitle: VernierL10n.t("settings.launchAtLogin"), target: nil, action: nil)
        launchAtLoginCheck.state = initial.launchAtLogin ? .on : .off
        launchAtLoginCheck.toolTip = launchAtLoginStatusDescription()

        let stack = NSStackView(frame: NSRect(x: 0, y: 0, width: 380, height: 232))
        stack.orientation = .vertical
        stack.spacing = 8
        stack.alignment = .leading
        for view in [modePicker, portGroup, urlGroup, repoGroup, liveUICheck, launchAtLoginCheck] as [NSView] {
            stack.addArrangedSubview(view)
        }
        alert.accessoryView = stack

        let validator = SettingsDialogValidator(
            modePicker: modePicker, portField: portField, urlField: urlField,
            repoField: repoField, liveUICheck: liveUICheck, saveButton: saveButton
        )
        presentAlert(alert, over: targetController?.window) { [weak self, weak targetController] resp in
            _ = validator
            guard let self, resp == .alertFirstButtonReturn else { return }
            self.applySettingsFromDialog(
                target: targetController, manager: manager, initial: initial,
                nextMode: modePicker.selectedSegment == 0 ? .managed : .external,
                rawPort: portField.stringValue, rawURL: urlField.stringValue, rawRepo: repoField.stringValue,
                nextLiveUI: liveUICheck.state == .on, nextLaunchAtLogin: launchAtLoginCheck.state == .on
            )
        }
    }

    private func makeSettingsField(_ labelKey: String, value: String) -> (NSStackView, NSTextField) {
        let text = VernierL10n.t(labelKey)
        let caption = NSTextField(labelWithString: text)
        caption.font = .systemFont(ofSize: 11, weight: .medium)
        caption.textColor = .secondaryLabelColor
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        field.placeholderString = text
        field.stringValue = value
        field.setAccessibilityLabel(text)
        field.widthAnchor.constraint(equalToConstant: 380).isActive = true
        let group = NSStackView(views: [caption, field])
        group.orientation = .vertical
        group.alignment = .leading
        group.spacing = 2
        return (group, field)
    }

    private func applySettingsFromDialog(
        target: VernierProjectWindowController?,
        manager: DeskProcessManager,
        initial: SettingsSnapshot,
        nextMode: DeskLaunchMode,
        rawPort: String,
        rawURL: String,
        rawRepo: String,
        nextLiveUI: Bool,
        nextLaunchAtLogin: Bool
    ) {
        let parsedPort = Int(rawPort.trimmingCharacters(in: .whitespacesAndNewlines))
            .flatMap { DeskProcessHelpers.validPortRange.contains($0) ? $0 : nil }
        let nextPort = parsedPort ?? initial.port
        let validURL = DeskProcessManager.validatedHTTPURL(rawURL.trimmingCharacters(in: .whitespacesAndNewlines))
        let nextURL = validURL?.absoluteString ?? initial.url
        let resolvedExternalURL = validURL ?? manager.externalURL
        let nextRepo = rawRepo.trimmingCharacters(in: .whitespacesAndNewlines)

        let launchChanged = nextLaunchAtLogin != initial.launchAtLogin
        var loginResult: LaunchAtLoginResult?
        if launchChanged {
            loginResult = applyLaunchAtLogin(nextLaunchAtLogin)
            syncLaunchAtLoginMenuItem()
        }

        let serverSettingsChanged = nextMode != initial.mode || nextPort != initial.port
            || nextURL != initial.url || nextRepo != initial.repo || nextLiveUI != initial.liveUI
        if serverSettingsChanged || !launchChanged {
            let opensOtherWindow = nextMode == .external || target == nil
                || target?.isExternal == true || nextRepo != initial.repo
            let settingsTarget = opensOtherWindow ? DeskProcessManager() : manager
            settingsTarget.serverMode = nextMode
            if let parsedPort, !opensOtherWindow || parsedPort != initial.port || target == nil {
                settingsTarget.port = parsedPort
            }
            if let validURL { settingsTarget.externalURL = validURL }
            settingsTarget.devLiveUIDir = nextLiveUI

            if nextMode == .external {
                windowRegistry.openOrFocusExternal(url: resolvedExternalURL)
            } else if opensOtherWindow {
                if nextRepo.isEmpty { windowRegistry.openOrFocusDemo() }
                else { windowRegistry.openOrFocus(repoPath: nextRepo, closeDemoIfPresent: target?.isDemo == true) }
            } else {
                target?.bootDesk(forceRestart: true)
            }
        }
        if let loginResult { presentLaunchAtLoginNoticeIfNeeded(loginResult, over: activeController?.window) }
    }

    func rebuildRecentReposMenu(locale: String? = nil) {
        guard let menu = recentReposMenu else { return }
        menu.removeAllItems()
        let recents = DeskProcessManager.savedRecentRepos
        if recents.isEmpty {
            let empty = NSMenuItem(title: VernierL10n.t("menu.file.noRecentRepos", locale: locale), action: nil, keyEquivalent: "")
            empty.isEnabled = false
            menu.addItem(empty)
            return
        }
        for path in recents {
            let name = URL(fileURLWithPath: path).lastPathComponent
            let item = NSMenuItem(title: "\(name) — \(path)", action: #selector(menuOpenRecentRepo(_:)), keyEquivalent: "")
            item.target = self
            item.representedObject = path
            let open = windowRegistry.isRepoOpen(path)
            item.image = makeMenuSymbol(open ? "macwindow" : "folder")
            if open { item.state = .on }
            menu.addItem(item)
        }
    }

    func buildMainMenu(locale: String? = nil) {
        let mainMenu = NSMenu()
        mainMenu.addItem(makeAppMenuItem(locale: locale))
        mainMenu.addItem(makeFileMenuItem(locale: locale))
        mainMenu.addItem(makeEditMenuItem(locale: locale))
        mainMenu.addItem(makeDeskMenuItem(locale: locale))
        mainMenu.addItem(makeViewMenuItem(locale: locale))
        let (winItem, winMenu) = makeWindowMenuItem(locale: locale)
        mainMenu.addItem(winItem)

        NSApp.mainMenu = mainMenu
        NSApp.windowsMenu = winMenu
    }

    private func makeAppMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let appItem = NSMenuItem()
        let appMenu = NSMenu(title: "Vernier")
        appMenu.addCommand(t("menu.app.about"), symbol: "info.circle", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)))
        appMenu.addItem(.separator())
        appMenu.addCommand(t("menu.app.settings"), symbol: "gearshape", action: #selector(menuOpenSettings), key: ",")
        let launchAtLoginItem = appMenu.addCommand(t("menu.app.launchAtLogin"), symbol: "power.circle", action: #selector(menuToggleLaunchAtLogin))
        launchAtLoginItem.target = self
        launchAtLoginItem.state = isLaunchAtLoginEnabled ? .on : .off
        self.launchAtLoginMenuItem = launchAtLoginItem
        appMenu.addCommand(t("menu.app.installCLI"), symbol: "terminal", action: #selector(menuInstallCLI))
        appMenu.addItem(.separator())
        appMenu.addCommand(t("menu.app.hide"), symbol: "eye.slash", action: #selector(NSApplication.hide(_:)), key: "h")
        let hideOthers = appMenu.addCommand(t("menu.app.hideOthers"), symbol: "rectangle.on.rectangle.slash", action: #selector(NSApplication.hideOtherApplications(_:)), key: "h")
        hideOthers.keyEquivalentModifierMask = [.command, .option]
        appMenu.addCommand(t("menu.app.showAll"), symbol: "square.stack.3d.up", action: #selector(NSApplication.unhideAllApplications(_:)))
        appMenu.addItem(.separator())
        appMenu.addCommand(t("menu.app.quit"), symbol: "power", action: #selector(NSApplication.terminate(_:)), key: "q")
        appItem.submenu = appMenu
        return appItem
    }

    private func makeFileMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let fileItem = NSMenuItem()
        let fileMenu = NSMenu(title: t("menu.file"))
        fileMenu.addCommand(t("menu.file.openRepo"), symbol: "folder", action: #selector(menuChooseRepository), key: "o")
        let newWindowItem = fileMenu.addCommand(t("menu.file.newWindow"), symbol: "macwindow.badge.plus", action: #selector(openRepositoryInNewWindow(_:)), key: "n")
        newWindowItem.target = self
        let recentItem = NSMenuItem(title: t("menu.file.recentRepos"), action: nil, keyEquivalent: "")
        let recentSub = NSMenu(title: t("menu.file.recentRepos"))
        recentItem.image = makeMenuSymbol("clock.arrow.circlepath")
        recentItem.submenu = recentSub
        self.recentReposMenu = recentSub
        rebuildRecentReposMenu(locale: locale)
        fileMenu.addItem(recentItem)
        let connectItem = fileMenu.addCommand(t("menu.file.connectServer"), symbol: "network", action: #selector(menuConnectToServer), key: "K")
        connectItem.keyEquivalentModifierMask = [.command, .shift]
        connectItem.target = self
        let remoteItem = NSMenuItem(title: t("menu.file.remoteServers"), action: nil, keyEquivalent: "")
        let remoteSub = NSMenu(title: t("menu.file.remoteServers"))
        remoteItem.image = makeMenuSymbol("server.rack")
        remoteItem.submenu = remoteSub
        self.remoteServersMenu = remoteSub
        rebuildRemoteServersMenu(locale: locale)
        fileMenu.addItem(remoteItem)
        fileMenu.addCommand(t("menu.file.openDemo"), symbol: "play.rectangle", action: #selector(menuOpenDemoMode))
        addMeetingCommands(to: fileMenu, locale: locale)
        fileMenu.addItem(.separator())
        addProjectActions(to: fileMenu, locale: locale)
        let rebuildItem = fileMenu.addCommand(t("menu.file.rebuild"), symbol: "hammer", action: #selector(menuRebuildAndRelaunch), key: "B")
        rebuildItem.keyEquivalentModifierMask = [.command, .shift]
        fileMenu.addCommand(t("menu.file.restartServer"), symbol: "arrow.clockwise.circle", action: #selector(menuRestartServer))
        fileItem.submenu = fileMenu
        return fileItem
    }

    private func makeEditMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let editItem = NSMenuItem()
        let editMenu = NSMenu(title: t("menu.edit"))
        editMenu.addCommand(t("menu.edit.undo"), symbol: "arrow.uturn.backward", action: Selector(("undo:")), key: "z")
        editMenu.addCommand(t("menu.edit.redo"), symbol: "arrow.uturn.forward", action: Selector(("redo:")), key: "Z")
        editMenu.addItem(.separator())
        editMenu.addCommand(t("menu.edit.cut"), symbol: "scissors", action: #selector(NSText.cut(_:)), key: "x")
        editMenu.addCommand(t("menu.edit.copy"), symbol: "doc.on.doc", action: #selector(NSText.copy(_:)), key: "c")
        editMenu.addCommand(t("menu.edit.paste"), symbol: "doc.on.clipboard", action: #selector(NSText.paste(_:)), key: "v")
        editMenu.addCommand(t("menu.edit.selectAll"), symbol: "rectangle.dashed", action: #selector(NSText.selectAll(_:)), key: "a")
        editItem.submenu = editMenu
        return editItem
    }

    private func makeDeskMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let deskItem = NSMenuItem()
        let deskMenu = NSMenu(title: t("menu.desk"))
        deskMenu.addCommand(t("menu.desk.stream"), symbol: "list.bullet", action: #selector(menuOpenStream), key: "1")
        deskMenu.addCommand(t("menu.desk.chat"), symbol: "bubble.left.and.bubble.right", action: #selector(menuOpenChat), key: "2")
        deskMenu.addCommand(t("menu.desk.knowledge"), symbol: "book", action: #selector(menuOpenKnowledge), key: "3")
        deskMenu.addCommand(t("menu.desk.graph"), symbol: "point.3.filled.connected.trianglepath.dotted", action: #selector(menuOpenGraph), key: "4")
        deskMenu.addCommand(t("menu.desk.expose"), symbol: "rectangle.grid.2x2", action: #selector(menuOpenExpose), key: "5")
        deskMenu.addItem(.separator())
        deskMenu.addCommand(t("menu.desk.search"), symbol: "magnifyingglass", action: #selector(menuOpenSearch), key: "k")
        let newTaskItem = deskMenu.addCommand(t("menu.desk.newTask"), symbol: "plus.square", action: #selector(menuNewTask), key: "N")
        newTaskItem.keyEquivalentModifierMask = [.command, .shift]
        let branches = deskMenu.addCommand(t("menu.desk.agentWorkspace"), symbol: "arrow.triangle.branch", action: #selector(menuOpenAgentWorkspace), key: "e")
        branches.keyEquivalentModifierMask = [.command, .shift]
        branches.target = self
        deskMenu.addItem(.separator())
        addAutomationMenu(to: deskMenu, locale: locale)
        deskItem.submenu = deskMenu
        return deskItem
    }

    private func makeViewMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let viewItem = NSMenuItem()
        let viewMenu = NSMenu(title: t("menu.view"))
        viewMenu.addCommand(t("menu.view.reload"), symbol: "arrow.clockwise", action: #selector(menuReload), key: "r")
        viewMenu.addItem(.separator())
        viewMenu.addCommand(t("menu.view.actualSize"), symbol: "1.magnifyingglass", action: #selector(menuZoomReset), key: "0")
        viewMenu.addCommand(t("menu.view.zoomIn"), symbol: "plus.magnifyingglass", action: #selector(menuZoomIn), key: "=")
        viewMenu.addCommand(t("menu.view.zoomOut"), symbol: "minus.magnifyingglass", action: #selector(menuZoomOut), key: "-")
        viewMenu.addItem(.separator())
        let themeItem = viewMenu.addCommand(t("menu.view.toggleTheme"), symbol: "circle.lefthalf.filled", action: #selector(menuToggleTheme), key: "T")
        themeItem.keyEquivalentModifierMask = [.command, .shift]
        let fsItem = viewMenu.addCommand(t("menu.view.fullScreen"), symbol: "arrow.up.left.and.arrow.down.right", action: #selector(NSWindow.toggleFullScreen(_:)), key: "f")
        fsItem.keyEquivalentModifierMask = [.command, .control]
        viewItem.submenu = viewMenu
        return viewItem
    }

    private func makeWindowMenuItem(locale: String?) -> (NSMenuItem, NSMenu) {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let winItem = NSMenuItem()
        let winMenu = NSMenu(title: t("menu.window"))
        winMenu.addCommand(t("menu.window.minimize"), symbol: "minus.circle", action: #selector(NSWindow.performMiniaturize(_:)), key: "m")
        winMenu.addCommand(t("menu.window.zoom"), symbol: "plus.circle", action: #selector(NSWindow.performZoom(_:)))
        winMenu.addCommand(t("menu.window.close"), symbol: "xmark.circle", action: #selector(NSWindow.performClose(_:)), key: "w")
        winItem.submenu = winMenu
        return (winItem, winMenu)
    }
}

private struct SettingsSnapshot {
    let mode: DeskLaunchMode
    let port: Int
    let url: String
    let repo: String
    let liveUI: Bool
    let launchAtLogin: Bool
}

@MainActor
private final class SettingsDialogValidator: NSObject, NSTextFieldDelegate {
    private let modePicker: NSSegmentedControl
    private let portField: NSTextField
    private let urlField: NSTextField
    private let repoField: NSTextField
    private let liveUICheck: NSButton
    private let saveButton: NSButton

    init(
        modePicker: NSSegmentedControl, portField: NSTextField, urlField: NSTextField,
        repoField: NSTextField, liveUICheck: NSButton, saveButton: NSButton
    ) {
        self.modePicker = modePicker
        self.portField = portField
        self.urlField = urlField
        self.repoField = repoField
        self.liveUICheck = liveUICheck
        self.saveButton = saveButton
        super.init()
        modePicker.target = self
        modePicker.action = #selector(refresh)
        portField.delegate = self
        urlField.delegate = self
        refresh()
    }

    func controlTextDidChange(_ obj: Notification) { refresh() }

    @objc private func refresh() {
        let embedded = modePicker.selectedSegment == 0
        portField.isEnabled = embedded
        repoField.isEnabled = embedded
        liveUICheck.isEnabled = embedded
        urlField.isEnabled = !embedded
        let raw = (embedded ? portField : urlField).stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        saveButton.isEnabled = embedded
            ? Int(raw).map { DeskProcessHelpers.validPortRange.contains($0) } ?? false
            : DeskProcessManager.validatedHTTPURL(raw) != nil
    }
}

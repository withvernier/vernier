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
            if let completion {
                alert.beginSheetModal(for: hostWindow, completionHandler: completion)
            } else {
                alert.beginSheetModal(for: hostWindow)
            }
        } else {
            let response = alert.runModal()
            completion?(response)
        }
    }

    // MARK: - Native Menu Actions

    @objc func menuReload() {
        activeController?.reload()
    }

    @objc func menuRestartServer() {
        activeController?.bootDesk(forceRestart: true)
    }

    @objc func menuRebuildAndRelaunch() {
        requestRebuildAndRelaunch()
    }

    func requestRebuildAndRelaunch(from targetController: VernierProjectWindowController? = nil) {
        guard !isRebuilding else { return }
        let target = targetController ?? activeController
        target?.focusWindow()
        NSApp.activate(ignoringOtherApps: true)

        let manager = target?.deskManager ?? DeskProcessManager()
        let openCandidates = windowRegistry.openRepoPaths
        guard let sourceRepo = manager.canRebuildFromRepo(extraCandidates: openCandidates) else {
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
            self.presentActiveRunsRebuildAlert(
                activeRunsCount: activeRunsCount,
                sourceRepo: sourceRepo,
                target: target
            )
        }
    }

    private func presentActiveRunsRebuildAlert(
        activeRunsCount: Int,
        sourceRepo: String,
        target: VernierProjectWindowController?
    ) {
        let confirm = NSAlert()
        confirm.alertStyle = .warning
        confirm.messageText = VernierL10n.t(
            "alert.rebuild.activeRuns.title",
            args: ["runs": formatActiveRunsCount(activeRunsCount)]
        )
        confirm.informativeText = makeActiveRunsRebuildWarningText(
            activeRunsCount: activeRunsCount,
            sourceRepo: sourceRepo
        )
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
        let labels = allRuns.prefix(4).map { item -> String in
            item.subtitle.isEmpty ? item.code : "\(item.code) \(item.subtitle)"
        }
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

    private func executeRebuildAndRelaunch(
        target: VernierProjectWindowController?,
        sourceRepo: String
    ) {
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
            let res = await manager.rebuildAndRelaunchFromRepo(extraCandidates: extraCandidates)
            switch res {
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
        presentRepositoryChooser(
            title: VernierL10n.t("dialog.chooseRepo.title"),
            closeDemoIfPresent: true
        )
    }

    @objc func openRepositoryInNewWindow(_ sender: Any?) {
        presentRepositoryChooser(
            title: VernierL10n.t("dialog.openRepoNewWindow.title"),
            closeDemoIfPresent: false
        )
    }

    private func presentRepositoryChooser(title: String, closeDemoIfPresent: Bool) {
        let hostWindow = activeController?.window
        if let hostWindow, hostWindow.isVisible {
            hostWindow.makeKeyAndOrderFront(nil)
        }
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
        if let hostWindow, hostWindow.isVisible {
            panel.beginSheetModal(for: hostWindow, completionHandler: handleSelection)
        } else {
            panel.begin(completionHandler: handleSelection)
        }
    }

    @objc func menuOpenRecentRepo(_ sender: NSMenuItem) {
        guard let path = sender.representedObject as? String else { return }
        windowRegistry.openOrFocus(repoPath: path, closeDemoIfPresent: true)
    }

    @objc func menuOpenDemoMode() {
        windowRegistry.openOrFocusDemo()
    }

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
    @objc func menuOpenToday() { sendNativeCommand("today") }
    @objc func menuOpenKnowledge() { sendNativeCommand("knowledge") }
    @objc func menuOpenGraph() { sendNativeCommand("graph") }
    @objc func menuOpenExpose() { sendNativeCommand("expose") }
    @objc func menuOpenSearch() { sendNativeCommand("search") }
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
        alert.addButton(withTitle: VernierL10n.t("settings.saveApply"))
        alert.addButton(withTitle: VernierL10n.t("common.cancel"))

        let stack = NSStackView(frame: NSRect(x: 0, y: 0, width: 380, height: 172))
        stack.orientation = .vertical
        stack.spacing = 8
        stack.alignment = .leading

        let modePicker = NSSegmentedControl(
            labels: [VernierL10n.t("settings.mode.embedded"), VernierL10n.t("settings.mode.external")],
            trackingMode: .selectOne,
            target: nil,
            action: nil
        )
        let initialMode = manager.serverMode
        modePicker.selectedSegment = initialMode == .managed ? 0 : 1

        let portField = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        portField.placeholderString = VernierL10n.t("settings.port.placeholder")
        let initialPort = manager.port
        portField.stringValue = "\(initialPort)"

        let urlField = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        urlField.placeholderString = VernierL10n.t("settings.url.placeholder")
        let initialURL = manager.externalURL.absoluteString
        urlField.stringValue = initialURL

        let repoField = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        repoField.placeholderString = VernierL10n.t("settings.repo.placeholder")
        let initialRepo = targetController?.repoPath ?? manager.repoPath
        repoField.stringValue = initialRepo

        let liveUICheck = NSButton(
            checkboxWithTitle: VernierL10n.t("settings.devLiveUI"),
            target: nil,
            action: nil
        )
        let initialLiveUI = manager.devLiveUIDir
        liveUICheck.state = initialLiveUI ? .on : .off

        let launchAtLoginCheck = NSButton(
            checkboxWithTitle: VernierL10n.t("settings.launchAtLogin"),
            target: nil,
            action: nil
        )
        let initialLaunchAtLogin = isLaunchAtLoginEnabled
        launchAtLoginCheck.state = initialLaunchAtLogin ? .on : .off
        launchAtLoginCheck.toolTip = launchAtLoginStatusDescription()

        for view in [modePicker, portField, urlField, repoField, liveUICheck, launchAtLoginCheck] as [NSView] {
            stack.addArrangedSubview(view)
        }
        alert.accessoryView = stack

        presentAlert(alert, over: targetController?.window) { [weak self, weak targetController] resp in
            guard let self, resp == .alertFirstButtonReturn else { return }
            self.applySettingsFromDialog(
                target: targetController,
                manager: manager,
                initialMode: initialMode,
                initialPort: initialPort,
                initialURL: initialURL,
                initialRepo: initialRepo,
                initialLiveUI: initialLiveUI,
                initialLaunchAtLogin: initialLaunchAtLogin,
                nextMode: modePicker.selectedSegment == 0 ? .managed : .external,
                rawPort: portField.stringValue,
                rawURL: urlField.stringValue,
                rawRepo: repoField.stringValue,
                nextLiveUI: liveUICheck.state == .on,
                nextLaunchAtLogin: launchAtLoginCheck.state == .on
            )
        }
    }

    private func applySettingsFromDialog(
        target: VernierProjectWindowController?,
        manager: DeskProcessManager,
        initialMode: DeskLaunchMode,
        initialPort: Int,
        initialURL: String,
        initialRepo: String,
        initialLiveUI: Bool,
        initialLaunchAtLogin: Bool,
        nextMode: DeskLaunchMode,
        rawPort: String,
        rawURL: String,
        rawRepo: String,
        nextLiveUI: Bool,
        nextLaunchAtLogin: Bool
    ) {
        let parsedPort: Int?
        if let parsed = Int(rawPort.trimmingCharacters(in: .whitespacesAndNewlines)),
           DeskProcessHelpers.validPortRange.contains(parsed) {
            parsedPort = parsed
        } else {
            parsedPort = nil
        }
        let nextPort = parsedPort ?? initialPort
        let trimmedURL = rawURL.trimmingCharacters(in: .whitespacesAndNewlines)
        let validURL = DeskProcessManager.validatedHTTPURL(trimmedURL)
        let nextURL = validURL?.absoluteString ?? initialURL
        let resolvedExternalURL = validURL ?? manager.externalURL
        let nextRepo = rawRepo.trimmingCharacters(in: .whitespacesAndNewlines)

        let launchChanged = nextLaunchAtLogin != initialLaunchAtLogin
        var loginResult: LaunchAtLoginResult?
        if launchChanged {
            loginResult = applyLaunchAtLogin(nextLaunchAtLogin)
            syncLaunchAtLoginMenuItem()
        }

        let serverSettingsChanged =
            nextMode != initialMode
            || nextPort != initialPort
            || nextURL != initialURL
            || nextRepo != initialRepo
            || nextLiveUI != initialLiveUI

        if serverSettingsChanged || !launchChanged {
            let opensOtherWindow =
                nextMode == .external
                || target == nil
                || target?.isExternal == true
                || nextRepo != initialRepo
            let settingsTarget = opensOtherWindow ? DeskProcessManager() : manager
            settingsTarget.serverMode = nextMode
            if let parsedPort, !opensOtherWindow || parsedPort != initialPort || target == nil {
                settingsTarget.port = parsedPort
            }
            if let validURL {
                settingsTarget.externalURL = validURL
            }
            settingsTarget.devLiveUIDir = nextLiveUI

            if nextMode == .external {
                windowRegistry.openOrFocusExternal(url: resolvedExternalURL)
            } else if opensOtherWindow {
                if nextRepo.isEmpty {
                    windowRegistry.openOrFocusDemo()
                } else {
                    windowRegistry.openOrFocus(repoPath: nextRepo, closeDemoIfPresent: target?.isDemo == true)
                }
            } else {
                target?.bootDesk(forceRestart: true)
            }
        }
        if let loginResult {
            presentLaunchAtLoginNoticeIfNeeded(loginResult, over: activeController?.window)
        }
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
            if windowRegistry.isRepoOpen(path) {
                item.state = .on
            }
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
        appMenu.addItem(withTitle: t("menu.app.about"), action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: t("menu.app.settings"), action: #selector(menuOpenSettings), keyEquivalent: ",")
        let launchAtLoginItem = appMenu.addItem(withTitle: t("menu.app.launchAtLogin"), action: #selector(menuToggleLaunchAtLogin), keyEquivalent: "")
        launchAtLoginItem.target = self
        launchAtLoginItem.state = isLaunchAtLoginEnabled ? .on : .off
        self.launchAtLoginMenuItem = launchAtLoginItem
        appMenu.addItem(withTitle: t("menu.app.installCLI"), action: #selector(menuInstallCLI), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: t("menu.app.hide"), action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        let hideOthers = appMenu.addItem(withTitle: t("menu.app.hideOthers"), action: #selector(NSApplication.hideOtherApplications(_:)), keyEquivalent: "h")
        hideOthers.keyEquivalentModifierMask = [.command, .option]
        appMenu.addItem(withTitle: t("menu.app.showAll"), action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: t("menu.app.quit"), action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appItem.submenu = appMenu
        return appItem
    }

    private func makeFileMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let fileItem = NSMenuItem()
        let fileMenu = NSMenu(title: t("menu.file"))
        fileMenu.addItem(withTitle: t("menu.file.openRepo"), action: #selector(menuChooseRepository), keyEquivalent: "o")
        let newWindowItem = fileMenu.addItem(withTitle: t("menu.file.newWindow"), action: #selector(openRepositoryInNewWindow(_:)), keyEquivalent: "n")
        newWindowItem.target = self
        let recentItem = NSMenuItem(title: t("menu.file.recentRepos"), action: nil, keyEquivalent: "")
        let recentSub = NSMenu(title: t("menu.file.recentRepos"))
        recentItem.submenu = recentSub
        self.recentReposMenu = recentSub
        rebuildRecentReposMenu(locale: locale)
        fileMenu.addItem(recentItem)
        fileMenu.addItem(withTitle: t("menu.file.openDemo"), action: #selector(menuOpenDemoMode), keyEquivalent: "")
        fileMenu.addItem(.separator())
        addProjectActions(to: fileMenu, locale: locale)
        let rebuildItem = fileMenu.addItem(withTitle: t("menu.file.rebuild"), action: #selector(menuRebuildAndRelaunch), keyEquivalent: "B")
        rebuildItem.keyEquivalentModifierMask = [.command, .shift]
        fileMenu.addItem(withTitle: t("menu.file.restartServer"), action: #selector(menuRestartServer), keyEquivalent: "")
        fileItem.submenu = fileMenu
        return fileItem
    }

    private func makeEditMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let editItem = NSMenuItem()
        let editMenu = NSMenu(title: t("menu.edit"))
        editMenu.addItem(withTitle: t("menu.edit.undo"), action: Selector(("undo:")), keyEquivalent: "z")
        editMenu.addItem(withTitle: t("menu.edit.redo"), action: Selector(("redo:")), keyEquivalent: "Z")
        editMenu.addItem(.separator())
        editMenu.addItem(withTitle: t("menu.edit.cut"), action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        editMenu.addItem(withTitle: t("menu.edit.copy"), action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: t("menu.edit.paste"), action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: t("menu.edit.selectAll"), action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editItem.submenu = editMenu
        return editItem
    }

    private func makeDeskMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let deskItem = NSMenuItem()
        let deskMenu = NSMenu(title: t("menu.desk"))
        deskMenu.addItem(withTitle: t("menu.desk.stream"), action: #selector(menuOpenStream), keyEquivalent: "1")
        deskMenu.addItem(withTitle: t("menu.desk.today"), action: #selector(menuOpenToday), keyEquivalent: "2")
        deskMenu.addItem(withTitle: t("menu.desk.knowledge"), action: #selector(menuOpenKnowledge), keyEquivalent: "3")
        deskMenu.addItem(withTitle: t("menu.desk.graph"), action: #selector(menuOpenGraph), keyEquivalent: "4")
        deskMenu.addItem(withTitle: t("menu.desk.expose"), action: #selector(menuOpenExpose), keyEquivalent: "5")
        deskMenu.addItem(.separator())
        deskMenu.addItem(withTitle: t("menu.desk.search"), action: #selector(menuOpenSearch), keyEquivalent: "k")
        let newTaskItem = deskMenu.addItem(withTitle: t("menu.desk.newTask"), action: #selector(menuNewTask), keyEquivalent: "N")
        newTaskItem.keyEquivalentModifierMask = [.command, .shift]
        let branches = deskMenu.addItem(withTitle: t("menu.desk.agentWorkspace"), action: #selector(menuOpenAgentWorkspace), keyEquivalent: "e")
        branches.keyEquivalentModifierMask = [.command, .shift]
        branches.target = self
        deskItem.submenu = deskMenu
        return deskItem
    }

    private func makeViewMenuItem(locale: String?) -> NSMenuItem {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let viewItem = NSMenuItem()
        let viewMenu = NSMenu(title: t("menu.view"))
        viewMenu.addItem(withTitle: t("menu.view.reload"), action: #selector(menuReload), keyEquivalent: "r")
        viewMenu.addItem(.separator())
        viewMenu.addItem(withTitle: t("menu.view.actualSize"), action: #selector(menuZoomReset), keyEquivalent: "0")
        viewMenu.addItem(withTitle: t("menu.view.zoomIn"), action: #selector(menuZoomIn), keyEquivalent: "+")
        viewMenu.addItem(withTitle: t("menu.view.zoomOut"), action: #selector(menuZoomOut), keyEquivalent: "-")
        viewMenu.addItem(.separator())
        let themeItem = viewMenu.addItem(withTitle: t("menu.view.toggleTheme"), action: #selector(menuToggleTheme), keyEquivalent: "T")
        themeItem.keyEquivalentModifierMask = [.command, .shift]
        let fsItem = viewMenu.addItem(withTitle: t("menu.view.fullScreen"), action: #selector(NSWindow.toggleFullScreen(_:)), keyEquivalent: "f")
        fsItem.keyEquivalentModifierMask = [.command, .control]
        viewItem.submenu = viewMenu
        return viewItem
    }

    private func makeWindowMenuItem(locale: String?) -> (NSMenuItem, NSMenu) {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let winItem = NSMenuItem()
        let winMenu = NSMenu(title: t("menu.window"))
        winMenu.addItem(withTitle: t("menu.window.minimize"), action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        winMenu.addItem(withTitle: t("menu.window.zoom"), action: #selector(NSWindow.performZoom(_:)), keyEquivalent: "")
        winMenu.addItem(withTitle: t("menu.window.close"), action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        winItem.submenu = winMenu
        return (winItem, winMenu)
    }
}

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
            alert.messageText = "Репозиторий для пересборки не найден"
            alert.informativeText = "Откройте репозиторий Vernier (с файлом macos/sync-app.sh) через Файл → Открыть репозиторий… (⌘O)."
            alert.addButton(withTitle: "OK")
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
        confirm.messageText = "Обновить Vernier.app? В работе \(formatActiveRunsCount(activeRunsCount))"
        confirm.informativeText = makeActiveRunsRebuildWarningText(
            activeRunsCount: activeRunsCount,
            sourceRepo: sourceRepo
        )
        let cancelButton = confirm.addButton(withTitle: "Отмена")
        cancelButton.keyEquivalent = "\u{1b}"
        let rebuildButton = confirm.addButton(withTitle: "Обновить сейчас")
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
            let suffix = extra > 0 ? " и ещё \(extra)" : ""
            activeTasksLine = "\nАктивные задачи: \(labels.joined(separator: ", "))\(suffix).\n"
        } else {
            activeTasksLine = "\n"
        }
        return "Обнаружено активных запусков агентов: \(activeRunsCount).\(activeTasksLine)\nПри обновлении встроенный сервер vrn-desk и приложение будут перезапущены, а активные запуски будут поставлены на паузу с сохранением worktree и базы PostgreSQL.\n\nСкрипт: \(sourceRepo)/macos/sync-app.sh"
    }

    private func executeRebuildAndRelaunch(
        target: VernierProjectWindowController?,
        sourceRepo: String
    ) {
        if let target {
            target.activeDeskURL = nil
            target.renderBootScreen(
                title: "Пересборка Vernier.app из репозитория…",
                subtitle: "Обновляю WebUI, Go-бинарники и Swift-оболочку (~5 сек, база PostgreSQL сохраняется).",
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
                    title: "Не удалось пересобрать Vernier.app",
                    subtitle: "Текущая установка не изменена. Исправьте ошибку и повторите.",
                    errorLogs: err.localizedDescription
                )
            }
        }
    }

    @objc func menuChooseRepository() {
        presentRepositoryChooser(
            title: "Выберите Git-репозиторий Vernier",
            closeDemoIfPresent: true
        )
    }

    @objc func openRepositoryInNewWindow(_ sender: Any?) {
        presentRepositoryChooser(
            title: "Открыть репозиторий в новом окне",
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
        panel.prompt = "Открыть"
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
            alert.messageText = "CLI Vernier установлен"
            alert.informativeText = "\(msg)\n\nУбедитесь, что ~/.local/bin добавлен в ваш PATH."
        case .failure(let err):
            alert.alertStyle = .warning
            alert.messageText = "Не удалось установить CLI"
            alert.informativeText = err.localizedDescription
        }
        alert.addButton(withTitle: "OK")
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
            alert.messageText = "Разрешите автозапуск Vernier в Системных настройках"
            alert.informativeText = "macOS зарегистрировала Vernier как объект входа, но требуется подтверждение в разделе Основные → Объекты входа."
            alert.addButton(withTitle: "Открыть настройки входа")
            alert.addButton(withTitle: "Позже")
            presentAlert(alert, over: window) { [weak self] resp in
                if resp == .alertFirstButtonReturn {
                    self?.openLoginItemsSystemSettings()
                }
            }
        case .fallbackPreferenceOnly(_, let reason):
            NSApp.activate(ignoringOtherApps: true)
            let alert = NSAlert()
            alert.alertStyle = .warning
            alert.messageText = "Автозапуск через SMAppService недоступен"
            alert.informativeText = "Для локальной неподписанной сборки macOS отклонила SMAppService. Настройка сохранена безопасно.\n\nДетали: \(reason)"
            alert.addButton(withTitle: "OK")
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
        alert.messageText = "Настройки Vernier"
        alert.informativeText = "Встроенный режим подключается к уже работающему vrn-desk или запускает свой встроенный сервер (с PostgreSQL 17). Внешний режим — только подключение по URL."
        alert.addButton(withTitle: "Сохранить и применить")
        alert.addButton(withTitle: "Отмена")

        let stack = NSStackView(frame: NSRect(x: 0, y: 0, width: 380, height: 172))
        stack.orientation = .vertical
        stack.spacing = 8
        stack.alignment = .leading

        let modePicker = NSSegmentedControl(
            labels: ["Встроенный vrn-desk", "Внешний URL"],
            trackingMode: .selectOne,
            target: nil,
            action: nil
        )
        let initialMode = manager.serverMode
        modePicker.selectedSegment = initialMode == .managed ? 0 : 1

        let portField = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        portField.placeholderString = "Порт встроенного сервера (по умолчанию 8791)"
        let initialPort = manager.port
        portField.stringValue = "\(initialPort)"

        let urlField = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        urlField.placeholderString = "Внешний URL (например http://127.0.0.1:8791)"
        let initialURL = manager.externalURL.absoluteString
        urlField.stringValue = initialURL

        let repoField = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        repoField.placeholderString = "Путь к Git-репозиторию (пусто = демо-режим)"
        let initialRepo = targetController?.repoPath ?? manager.repoPath
        repoField.stringValue = initialRepo

        let liveUICheck = NSButton(
            checkboxWithTitle: "Dev: отдавать UI с диска (internal/desk/ui) без пересборки Go",
            target: nil,
            action: nil
        )
        let initialLiveUI = manager.devLiveUIDir
        liveUICheck.state = initialLiveUI ? .on : .off

        let launchAtLoginCheck = NSButton(
            checkboxWithTitle: "Запускать при входе в macOS",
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

    func rebuildRecentReposMenu() {
        guard let menu = recentReposMenu else { return }
        menu.removeAllItems()
        let recents = DeskProcessManager.savedRecentRepos
        if recents.isEmpty {
            let empty = NSMenuItem(title: "Нет недавних репозиториев", action: nil, keyEquivalent: "")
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

    func buildMainMenu() {
        let mainMenu = NSMenu()
        mainMenu.addItem(makeAppMenuItem())
        mainMenu.addItem(makeFileMenuItem())
        mainMenu.addItem(makeEditMenuItem())
        mainMenu.addItem(makeDeskMenuItem())
        mainMenu.addItem(makeViewMenuItem())
        let (winItem, winMenu) = makeWindowMenuItem()
        mainMenu.addItem(winItem)

        NSApp.mainMenu = mainMenu
        NSApp.windowsMenu = winMenu
    }

    private func makeAppMenuItem() -> NSMenuItem {
        let appItem = NSMenuItem()
        let appMenu = NSMenu(title: "Vernier")
        appMenu.addItem(withTitle: "О программе Vernier", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "Настройки…", action: #selector(menuOpenSettings), keyEquivalent: ",")
        let launchAtLoginItem = appMenu.addItem(
            withTitle: "Запускать при входе в macOS",
            action: #selector(menuToggleLaunchAtLogin),
            keyEquivalent: ""
        )
        launchAtLoginItem.target = self
        launchAtLoginItem.state = isLaunchAtLoginEnabled ? .on : .off
        self.launchAtLoginMenuItem = launchAtLoginItem
        appMenu.addItem(withTitle: "Установить CLI vrn в ~/.local/bin…", action: #selector(menuInstallCLI), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "Скрыть Vernier", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        let hideOthers = appMenu.addItem(withTitle: "Скрыть остальные", action: #selector(NSApplication.hideOtherApplications(_:)), keyEquivalent: "h")
        hideOthers.keyEquivalentModifierMask = [.command, .option]
        appMenu.addItem(withTitle: "Показать все", action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "Завершить Vernier", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appItem.submenu = appMenu
        return appItem
    }

    private func makeFileMenuItem() -> NSMenuItem {
        let fileItem = NSMenuItem()
        let fileMenu = NSMenu(title: "Файл")
        fileMenu.addItem(withTitle: "Открыть репозиторий…", action: #selector(menuChooseRepository), keyEquivalent: "o")
        let newWindowItem = fileMenu.addItem(
            withTitle: "Новое окно для репозитория…",
            action: #selector(openRepositoryInNewWindow(_:)),
            keyEquivalent: "n"
        )
        newWindowItem.target = self
        let recentItem = NSMenuItem(title: "Недавние репозитории", action: nil, keyEquivalent: "")
        let recentSub = NSMenu(title: "Недавние репозитории")
        recentItem.submenu = recentSub
        self.recentReposMenu = recentSub
        rebuildRecentReposMenu()
        fileMenu.addItem(recentItem)
        fileMenu.addItem(withTitle: "Открыть демо-режим", action: #selector(menuOpenDemoMode), keyEquivalent: "")
        fileMenu.addItem(.separator())
        let rebuildItem = fileMenu.addItem(withTitle: "Пересобрать и обновить Vernier…", action: #selector(menuRebuildAndRelaunch), keyEquivalent: "B")
        rebuildItem.keyEquivalentModifierMask = [.command, .shift]
        fileMenu.addItem(withTitle: "Перезапустить встроенный сервер", action: #selector(menuRestartServer), keyEquivalent: "")
        fileItem.submenu = fileMenu
        return fileItem
    }

    private func makeEditMenuItem() -> NSMenuItem {
        let editItem = NSMenuItem()
        let editMenu = NSMenu(title: "Правка")
        editMenu.addItem(withTitle: "Отменить", action: Selector(("undo:")), keyEquivalent: "z")
        editMenu.addItem(withTitle: "Повторить", action: Selector(("redo:")), keyEquivalent: "Z")
        editMenu.addItem(.separator())
        editMenu.addItem(withTitle: "Вырезать", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        editMenu.addItem(withTitle: "Копировать", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: "Вставить", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: "Выделить всё", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editItem.submenu = editMenu
        return editItem
    }

    private func makeDeskMenuItem() -> NSMenuItem {
        let deskItem = NSMenuItem()
        let deskMenu = NSMenu(title: "Стол")
        deskMenu.addItem(withTitle: "Поток", action: #selector(menuOpenStream), keyEquivalent: "1")
        deskMenu.addItem(withTitle: "Сегодня", action: #selector(menuOpenToday), keyEquivalent: "2")
        deskMenu.addItem(withTitle: "Знания", action: #selector(menuOpenKnowledge), keyEquivalent: "3")
        deskMenu.addItem(withTitle: "Граф реальности", action: #selector(menuOpenGraph), keyEquivalent: "4")
        deskMenu.addItem(withTitle: "Обзор стола", action: #selector(menuOpenExpose), keyEquivalent: "5")
        deskMenu.addItem(.separator())
        deskMenu.addItem(withTitle: "Поиск и команды", action: #selector(menuOpenSearch), keyEquivalent: "k")
        let newTaskItem = deskMenu.addItem(withTitle: "Новая задача", action: #selector(menuNewTask), keyEquivalent: "N")
        newTaskItem.keyEquivalentModifierMask = [.command, .shift]
        deskItem.submenu = deskMenu
        return deskItem
    }

    private func makeViewMenuItem() -> NSMenuItem {
        let viewItem = NSMenuItem()
        let viewMenu = NSMenu(title: "Вид")
        viewMenu.addItem(withTitle: "Перезагрузить", action: #selector(menuReload), keyEquivalent: "r")
        viewMenu.addItem(.separator())
        viewMenu.addItem(withTitle: "Фактический размер", action: #selector(menuZoomReset), keyEquivalent: "0")
        viewMenu.addItem(withTitle: "Увеличить", action: #selector(menuZoomIn), keyEquivalent: "+")
        viewMenu.addItem(withTitle: "Уменьшить", action: #selector(menuZoomOut), keyEquivalent: "-")
        viewMenu.addItem(.separator())
        let themeItem = viewMenu.addItem(withTitle: "Переключить тему", action: #selector(menuToggleTheme), keyEquivalent: "T")
        themeItem.keyEquivalentModifierMask = [.command, .shift]
        let fsItem = viewMenu.addItem(withTitle: "Полноэкранный режим", action: #selector(NSWindow.toggleFullScreen(_:)), keyEquivalent: "f")
        fsItem.keyEquivalentModifierMask = [.command, .control]
        viewItem.submenu = viewMenu
        return viewItem
    }

    private func makeWindowMenuItem() -> (NSMenuItem, NSMenu) {
        let winItem = NSMenuItem()
        let winMenu = NSMenu(title: "Окно")
        winMenu.addItem(withTitle: "Свернуть", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        winMenu.addItem(withTitle: "Масштаб", action: #selector(NSWindow.performZoom(_:)), keyEquivalent: "")
        winMenu.addItem(withTitle: "Закрыть окно", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        winItem.submenu = winMenu
        return (winItem, winMenu)
    }
}

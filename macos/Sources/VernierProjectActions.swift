import AppKit

extension VernierProjectWindowController {
    /// Resolve from the native window binding only, never from web content or a saved default.
    var projectDirectory: URL? {
        guard isLocalRepo, !isDemo, repoPath.hasPrefix("/"),
              ProjectWindowRegistry.directoryExists(repoPath) else { return nil }
        let url = URL(fileURLWithPath: repoPath, isDirectory: true)
        guard url.resolvingSymlinksInPath().path == repoPath else { return nil }
        return url
    }
}

extension ProjectWindowRegistry {
    func projectForMenu(keyWindow: NSWindow?) -> VernierProjectWindowController? {
        if let keyWindow { return controller(forWindow: keyWindow) }
        return mostRecentController
    }
}

extension VernierAppDelegate: NSMenuItemValidation {
    func addProjectActions(to menu: NSMenu, locale: String?) {
        let actions: [(String, Selector, String)] = [
            ("menu.file.revealProject", #selector(menuRevealProject), "finder"),
            ("menu.file.openTerminal", #selector(menuOpenTerminal), "terminal"),
            ("menu.file.copyProjectPath", #selector(menuCopyProjectPath), "doc.on.doc")
        ]
        for (key, selector, symbol) in actions {
            let item = menu.addCommand(VernierL10n.t(key, locale: locale), symbol: symbol, action: selector)
            item.target = self
        }
        menu.addItem(.separator())
    }

    private var projectWindow: VernierProjectWindowController? {
        windowRegistry.projectForMenu(keyWindow: NSApp.keyWindow)
    }

    func validateMenuItem(_ item: NSMenuItem) -> Bool {
        switch item.action {
        case #selector(menuRevealProject), #selector(menuOpenTerminal), #selector(menuCopyProjectPath):
            return projectWindow?.projectDirectory != nil
        case #selector(menuOpenAgentWorkspace):
            guard let projectWindow, projectWindow.projectDirectory != nil else { return false }
            return projectWindow.isDeskReadyForNativeCommands
        case #selector(copyTaskLink):
            return projectWindow?.canAcceptDeskAutomation == true && projectWindow?.automationOrigin != nil
        case #selector(menuRebuildAndRelaunch), #selector(menuInstallCLI), #selector(menuChooseRepository):
            return activeController?.isRemote != true
        case #selector(menuRestartServer):
            return activeController != nil && activeController?.isRemote != true
        case #selector(menuSignInRemoteSSO):
            guard let active = activeController, active.isRemote else { return false }
            return active.remoteProfile?.authMode.supportsInteractiveSSO == true
        case #selector(menuOpenStream),
             #selector(menuOpenChat),
             #selector(menuOpenKnowledge),
             #selector(menuOpenGraph),
             #selector(menuOpenExpose),
             #selector(menuNewTask),
             #selector(menuReload),
             #selector(menuZoomIn),
             #selector(menuZoomOut),
             #selector(menuZoomReset),
             #selector(menuToggleTheme):
            return activeController != nil
        default:
            return true
        }
    }

    @objc func menuOpenAgentWorkspace() {
        guard let projectWindow, projectWindow.projectDirectory != nil, projectWindow.isDeskReadyForNativeCommands else { return }
        projectWindow.sendNativeCommand("agent-workspace")
    }

    @objc func menuRevealProject() {
        guard let folder = projectWindow?.projectDirectory else { return }
        NSWorkspace.shared.activateFileViewerSelecting([folder])
    }

    @objc func menuOpenTerminal() {
        guard let projectWindow, let folder = projectWindow.projectDirectory else { return }
        let workspace = NSWorkspace.shared
        guard let app = workspace.urlForApplication(withBundleIdentifier: "com.apple.Terminal") else {
            showProjectActionError("alert.terminal.failed", in: projectWindow)
            return
        }
        workspace.open([folder], withApplicationAt: app, configuration: NSWorkspace.OpenConfiguration()) {
            [weak self, weak projectWindow] _, error in
            guard let error else { return }
            Task { @MainActor in
                guard let projectWindow else { return }
                self?.showProjectActionError("alert.terminal.failed", in: projectWindow, detail: error.localizedDescription)
            }
        }
    }

    @objc func menuCopyProjectPath() {
        guard let projectWindow, let folder = projectWindow.projectDirectory else { return }
        if !Self.copyProjectPath(folder, to: .general) {
            showProjectActionError("alert.copyProjectPath.failed", in: projectWindow)
        }
    }

    static func copyProjectPath(_ folder: URL, to pasteboard: NSPasteboard) -> Bool {
        guard folder.isFileURL else { return false }
        pasteboard.clearContents()
        return pasteboard.setString(folder.path, forType: .string)
    }

    private func showProjectActionError(_ key: String, in controller: VernierProjectWindowController, detail: String? = nil) {
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = VernierL10n.t(key)
        alert.informativeText = detail ?? controller.repoPath
        presentAlert(alert, over: controller.window)
    }
}

import AppKit
import WebKit

extension VernierAppDelegate {
    func automationWarning(_ key: String, locale: String? = nil) {
        let alert = NSAlert()
        alert.messageText = VernierL10n.t(key, locale: locale)
        presentAlert(alert)
    }

    func route(_ request: VernierRoute, shareID: String? = nil) {
        NSApp.activate(ignoringOtherApps: true)
        guard let controller = windowRegistry.automationTarget(for: request, recents: DeskProcessManager.savedRecentRepos)
                ?? chooseAutomationProject(for: request) else {
            if let shareID { declineDraft(shareID) }
            else if request.project != nil {
                automationWarning("automation.warning.projectUnavailable")
            }
            return
        }
        controller.focusWindow()
        if request.action == .show { return }
        let ticket = UUID()
        controller.automationTasks[ticket] = Task { [weak self, weak controller] in
            guard let self else { return }
            guard let controller else {
                if let shareID { self.finishDraft(shareID, deferUntilActive: true) }
                return
            }
            defer { controller.automationTasks[ticket] = nil }
            let accepted: Bool
            do {
                accepted = try await controller.deliver(request.action)
            } catch is CancellationError {
                accepted = false
            } catch {
                VernierLog.bridge.error("Automation action delivery failed: \(error.localizedDescription, privacy: .public)")
                accepted = false
            }
            if accepted {
                if let shareID { self.finishDraft(shareID) }
            } else if Task.isCancelled {
                if let shareID { self.finishDraft(shareID, deferUntilActive: true) }
            } else if let shareID {
                self.declineDraft(shareID)
            } else {
                self.automationWarning("automation.warning.commandRejected")
            }
        }
    }

    private func chooseAutomationProject(for request: VernierRoute) -> VernierProjectWindowController? {
        guard request.project == nil else { return nil }
        let panel = NSOpenPanel()
        panel.title = VernierL10n.t("dialog.chooseRepo.title")
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        guard panel.runModal() == .OK, let url = panel.url else { return nil }
        return windowRegistry.openOrFocus(repoPath: url.path, closeDemoIfPresent: true)
    }

    @objc func copyTaskLink() {
        guard let controller = windowRegistry.projectForMenu(keyWindow: NSApp.keyWindow),
              controller.projectDirectory != nil, let origin = controller.automationOrigin else {
            NSSound.beep()
            return
        }
        Task {
            let script = """
            if (location.origin !== expectedOrigin) return null;
            return document.querySelector('[data-sheet-id][data-focused="true"]')?.dataset.sheetId ?? null;
            """
            let sheet: Any?
            do {
                sheet = try await controller.webView.callAsyncJavaScript(
                    script, arguments: ["expectedOrigin": origin], contentWorld: .page
                )
            } catch {
                VernierLog.bridge.error("Copy task link JS call failed: \(error.localizedDescription, privacy: .public)")
                sheet = nil
            }
            guard let id = (sheet as? String).flatMap(VernierRoute.sheetTask),
                  let url = VernierRoute(.task(id), project: VernierRoute.projectKey(controller.registryKey)).url
            else {
                automationWarning("automation.warning.selectTaskFirst")
                return
            }
            NSPasteboard.general.clearContents()
            NSPasteboard.general.writeObjects([url as NSURL])
        }
    }

    func observeExtensions() {
        let center = NotificationCenter.default
        automationObservers.append(center.addObserver(
            forName: Notification.Name("Vernier.RefreshWidget"), object: nil, queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated { self?.publishWidgetSnapshot() }
        })
        automationObservers.append(center.addObserver(
            forName: Notification.Name("Vernier.SharedDraft"), object: nil, queue: .main
        ) { [weak self] notification in
            MainActor.assumeIsolated { self?.receiveDraft(notification) }
        })
    }

    private func receiveDraft(_ notification: Notification) {
        guard let info = notification.userInfo, let id = info["id"] as? String,
              !id.isEmpty, pendingDraftIDs.insert(id).inserted else { return }
        guard let title = info["title"] as? String, let body = info["body"] as? String,
              let files = info["files"] as? [URL],
              let draft = VernierDraft.shared(title: title, body: body, files: files) else {
            declineDraft(id)
            return
        }
        route(VernierRoute(.compose(draft)), shareID: id)
    }

    private func declineDraft(_ id: String) {
        let alert = NSAlert()
        alert.messageText = VernierL10n.t("automation.draft.failedTitle")
        alert.informativeText = VernierL10n.t("automation.draft.failedMessage")
        alert.addButton(withTitle: VernierL10n.t("automation.draft.keep"))
        alert.addButton(withTitle: VernierL10n.t("automation.draft.discard")).hasDestructiveAction = true
        presentAlert(alert) { [weak self] response in
            if response == .alertSecondButtonReturn { self?.finishDraft(id) }
            else { self?.finishDraft(id, deferUntilActive: true) }
        }
    }

    private func finishDraft(_ id: String, deferUntilActive: Bool = false) {
        guard pendingDraftIDs.remove(id) != nil else { return }
        let event = deferUntilActive ? "Vernier.SharedDraftDeferred" : "Vernier.SharedDraftHandled"
        NotificationCenter.default.post(name: Notification.Name(event), object: nil, userInfo: ["id": id])
    }

    func publishWidgetSnapshot(from source: VernierProjectWindowController? = nil) {
        let current = activeController
        guard source == nil || source === current else { return }
        NotificationCenter.default.post(name: Notification.Name("Vernier.WidgetSnapshot"),
                                        object: nil, userInfo: Self.widgetSnapshot(current))
    }

    static func widgetSnapshot(_ controller: VernierProjectWindowController?) -> [String: Any] {
        guard let controller, controller.projectDirectory != nil else {
            return ["active": 0, "pending": 0, "project": "", "task": 0]
        }
        let items = controller.menuPendingItems + controller.menuActiveRunItems
        let task = items.lazy.compactMap { VernierRoute.sheetTask("entity:" + $0.code) }.first
        return [
            "active": controller.statusReportedActiveRunsCount ?? controller.menuActiveRunItems.count,
            "pending": controller.dockBadgeCount,
            "project": VernierRoute.projectKey(controller.registryKey),
            "task": task ?? 0
        ]
    }
}

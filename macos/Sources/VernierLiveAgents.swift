import AppKit

enum LiveAgentCommand {
    static func isTask(_ code: String) -> Bool {
        isTask(code, prefix: nil)
    }

    static func isTask(_ code: String, prefix: String?) -> Bool {
        if let expected = prefix?.trimmingCharacters(in: .whitespacesAndNewlines), !expected.isEmpty {
            let norm = VernierRoute.normalizeTaskPrefix(expected)
            return code.range(of: #"\A\#(norm)-[1-9][0-9]{0,14}\z"#, options: .regularExpression) != nil
        }
        guard !code.hasPrefix("MAIL-") else { return false }
        return code.range(of: #"\A[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,14}\z"#, options: .regularExpression) != nil
    }

    static func workspaceID(_ run: MenuQueueItem) -> String? {
        let fields = run.subtitle.components(separatedBy: " · #")
        guard isTask(run.code), fields.count == 2,
              fields[0].range(of: #"\AR[1-9][0-9]{0,14}\z"#, options: .regularExpression) != nil,
              fields[1].range(of: #"\A[1-9][0-9]{0,14}\z"#, options: .regularExpression) != nil
        else { return nil }
        return "\(run.code):\(fields[0]):\(fields[1])"
    }
}

/// Keep the originating project attached even as other windows become key.
struct LiveAgentTarget {
    let project: NotificationWindow
    let command: String

    @MainActor
    func perform(in registry: ProjectWindowRegistry) {
        guard let controller = registry.controller(forNotificationWindow: project),
              controller.isDeskReadyForNativeCommands else {
            NSSound.beep()
            return
        }
        controller.sendNativeCommand(command)
    }
}

extension VernierAppDelegate {
    func liveAgentMenu(_ run: MenuQueueItem, project: NotificationWindow, locale: String?, isRemote: Bool = false) -> NSMenu {
        let labels = LiveAgentLabels.localized(locale)
        let menu = NSMenu()
        func add(_ title: String, _ symbol: String, _ command: String) {
            let item = menu.addCommand(title, symbol: symbol, action: #selector(openLiveAgent(_:)))
            item.target = self
            item.representedObject = LiveAgentTarget(project: project, command: command)
        }
        add(labels.open, "rectangle.on.rectangle", "open:\(run.code)")
        if LiveAgentCommand.isTask(run.code) {
            add(labels.changes, "plusminus", "live:changes:\(run.code)")
        }
        if let id = LiveAgentCommand.workspaceID(run) {
            if !isRemote {
                menu.addItem(.separator())
                add(labels.editor, "chevron.left.forwardslash.chevron.right", "live:editor:\(id)")
                add("Terminal", "terminal", "live:terminal:\(id)")
            }
            if run.holdActive {
                if isRemote { menu.addItem(.separator()) }
                add(labels.releaseHold, "lock.open", "live:hold-release:\(id)")
            }
        }
        return menu
    }

    @objc func openLiveAgent(_ sender: NSMenuItem) {
        (sender.representedObject as? LiveAgentTarget)?.perform(in: windowRegistry)
    }

    @objc func showAgentPanel() {
        VernierAgentPanel.show(in: windowRegistry)
    }
}

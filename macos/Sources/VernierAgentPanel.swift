import AppKit

@MainActor
final class VernierAgentPanel: NSObject, NSTableViewDataSource, NSTableViewDelegate {
    private static var current: VernierAgentPanel?
    private static let pinKey = "vrn.desktop.agentPanel.pinned"

    static func show(in registry: ProjectWindowRegistry) {
        let controller = current ?? VernierAgentPanel(registry: registry)
        current = controller
        controller.refresh()
        controller.panel.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    static func refreshVisible(locale: String?) {
        guard let current, current.panel.isVisible else { return }
        current.refresh(locale: locale)
    }

    private let registry: ProjectWindowRegistry
    private let defaults: UserDefaults
    let panel = NSPanel(
        contentRect: NSRect(x: 0, y: 0, width: 340, height: 224),
        styleMask: [.titled, .closable, .resizable, .utilityWindow], backing: .buffered, defer: false
    )
    private let picker = NSPopUpButton()
    private let pin = NSButton()
    private let table = NSTableView()
    private let empty = NSTextField(labelWithString: "")
    private var rows: [(target: LiveAgentTarget, label: String)] = []
    private(set) var selectedKey: String?
    private var projectKeys: [String] = []

    init(registry: ProjectWindowRegistry, defaults: UserDefaults = .standard) {
        self.registry = registry
        self.defaults = defaults
        super.init()
        panel.isReleasedWhenClosed = false
        panel.hidesOnDeactivate = false
        panel.collectionBehavior = [.moveToActiveSpace, .fullScreenAuxiliary]
        panel.contentMinSize = NSSize(width: 260, height: 120)
        panel.center()
        panel.setFrameAutosaveName("VernierAgentPanel")
        picker.target = self
        picker.action = #selector(selectProject)
        picker.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        pin.bezelStyle = .toolbar
        pin.setButtonType(.pushOnPushOff)
        pin.target = self
        pin.action = #selector(togglePin)
        setPinned(defaults.object(forKey: Self.pinKey) as? Bool ?? true)
        configureList()
    }

    private func configureList() {
        let scroll = NSScrollView()
        scroll.hasVerticalScroller = true
        scroll.drawsBackground = false
        table.backgroundColor = .clear
        table.headerView = nil
        table.rowHeight = 32
        table.columnAutoresizingStyle = .lastColumnOnlyAutoresizingStyle
        table.addTableColumn(NSTableColumn(identifier: NSUserInterfaceItemIdentifier("run")))
        table.delegate = self
        table.dataSource = self
        table.target = self
        table.action = #selector(openTask)
        scroll.documentView = table
        empty.textColor = .secondaryLabelColor
        guard let view = panel.contentView else { return }
        for item in [picker, pin, scroll, empty] as [NSView] {
            item.translatesAutoresizingMaskIntoConstraints = false
            view.addSubview(item)
        }
        NSLayoutConstraint.activate([
            picker.topAnchor.constraint(equalTo: view.topAnchor, constant: 10),
            picker.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 10),
            picker.trailingAnchor.constraint(equalTo: pin.leadingAnchor, constant: -6),
            pin.centerYAnchor.constraint(equalTo: picker.centerYAnchor),
            pin.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -10),
            pin.widthAnchor.constraint(equalToConstant: 28),
            scroll.topAnchor.constraint(equalTo: picker.bottomAnchor, constant: 8),
            scroll.bottomAnchor.constraint(equalTo: view.bottomAnchor, constant: -6),
            scroll.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 6),
            scroll.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -6),
            empty.centerXAnchor.constraint(equalTo: scroll.centerXAnchor),
            empty.centerYAnchor.constraint(equalTo: scroll.centerYAnchor),
        ])
    }

    @objc private func togglePin() {
        setPinned(pin.state == .on)
        defaults.set(pin.state == .on, forKey: Self.pinKey)
    }

    func setPinned(_ value: Bool) {
        panel.level = value ? .floating : .normal
        pin.state = value ? .on : .off
        pin.image = makeMenuSymbol(value ? "pin.fill" : "pin")
    }

    @objc private func selectProject() {
        guard projectKeys.indices.contains(picker.indexOfSelectedItem) else { return }
        refresh(project: projectKeys[picker.indexOfSelectedItem])
    }

    func refresh(project: String? = nil, locale: String? = nil) {
        let labels = LiveAgentLabels.localized(locale)
        panel.title = labels.panel
        pin.toolTip = labels.pin
        pin.setAccessibilityLabel(labels.pin)
        let projects = registry.orderedControllers
        let keys = projects.map(\.registryKey)
        let names = projects.map {
            NotificationWindow.baseName(displayName: $0.displayName, menuProjectName: $0.menuProjectName)
        }
        let duplicates = NotificationWindow.duplicateDisplayNames(in: names)
        let titles = zip(projects, names).map { controller, name -> String in
            guard duplicates.contains(name) else { return name }
            if controller.isRemote, let host = controller.remoteProfile?.hostDisplay {
                return "\(name) · \(host)"
            }
            return "\(name) (:\(controller.port))"
        }
        if keys != projectKeys || picker.itemTitles != titles {
            picker.removeAllItems()
            picker.addItems(withTitles: titles)
            projectKeys = keys
        }
        let key = project ?? selectedKey
        let selected = projects.first { $0.registryKey == key } ?? registry.mostRecentController
        selectedKey = selected?.registryKey
        if let key = selectedKey, let index = keys.firstIndex(of: key) {
            picker.selectItem(at: index)
        }
        picker.isEnabled = !projects.isEmpty
        empty.stringValue = projects.isEmpty ? VernierL10n.t("status.mode.noWindows", locale: locale) : labels.empty
        rows = []
        if let selected {
            for run in selected.menuActiveRunItems {
                let target = LiveAgentTarget(project: selected.notificationWindow, command: "open:\(run.code)")
                let hold = run.holdActive ? "[\(labels.holdActive)]" : ""
                let badge = [run.code, run.subtitle, hold].filter { !$0.isEmpty }.joined(separator: " · ")
                rows.append((target, "\(badge) — \(run.title)"))
            }
        }
        empty.isHidden = !rows.isEmpty
        table.reloadData()
    }

    func numberOfRows(in tableView: NSTableView) -> Int { rows.count }

    func target(at index: Int) -> LiveAgentTarget? {
        rows.indices.contains(index) ? rows[index].target : nil
    }

    @objc private func openTask() {
        guard let target = target(at: table.clickedRow) else { return }
        table.deselectAll(nil)
        target.perform(in: registry)
    }

    func tableView(_ tableView: NSTableView, viewFor tableColumn: NSTableColumn?, row: Int) -> NSView? {
        let field = NSTextField(labelWithString: rows[row].label)
        field.lineBreakMode = .byTruncatingTail
        field.toolTip = rows[row].label
        field.font = .systemFont(ofSize: 12, weight: .medium)
        return field
    }
}

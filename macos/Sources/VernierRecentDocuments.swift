import AppKit
import Foundation

struct DockMenuRepoEntry: Equatable, Sendable {
    let path: String
    let displayName: String
    let displayPath: String
    let isOpen: Bool
}

struct DockMenuEntries: Equatable, Sendable {
    let openWindows: [DockMenuRepoEntry]
    let closedRecents: [DockMenuRepoEntry]
}

enum VernierRecentDocuments {
    // MARK: - Pure Testable Helpers

    nonisolated static func defaultDirectoryExists(_ path: String) -> Bool {
        var isDir: ObjCBool = false
        return FileManager.default.fileExists(atPath: path, isDirectory: &isDir) && isDir.boolValue
    }

    nonisolated static func displayName(for repoPath: String) -> String {
        let name = URL(fileURLWithPath: repoPath).lastPathComponent
        return (name.isEmpty || name == "/") ? repoPath : name
    }

    nonisolated static func abbreviatedDisplayPath(
        _ path: String,
        home: String = FileManager.default.homeDirectoryForCurrentUser.path
    ) -> String {
        let normalizedHome = home.hasSuffix("/") && home.count > 1 ? String(home.dropLast()) : home
        guard !normalizedHome.isEmpty else { return path }
        if path == normalizedHome { return "~" }
        if path.hasPrefix(normalizedHome + "/") {
            return "~" + path.dropFirst(normalizedHome.count)
        }
        return path
    }

    nonisolated static func normalizeFolderURLs(
        _ urls: [URL],
        directoryExists: (String) -> Bool = VernierRecentDocuments.defaultDirectoryExists,
        canonicalizer: (String) -> String = LegacyDataMigrator.canonicalPath
    ) -> [String] {
        var seen: Set<String> = []
        var result: [String] = []
        for url in urls where url.isFileURL {
            let rawPath = url.path.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !rawPath.isEmpty, directoryExists(rawPath) else { continue }
            let canonical = canonicalizer(rawPath).trimmingCharacters(in: .whitespacesAndNewlines)
            if !canonical.isEmpty, seen.insert(canonical).inserted {
                result.append(canonical)
            }
        }
        return result
    }

    nonisolated static func closedRecentRepos(
        allRecents: [String],
        openRepos: [String],
        directoryExists: (String) -> Bool = VernierRecentDocuments.defaultDirectoryExists,
        canonicalizer: (String) -> String = LegacyDataMigrator.canonicalPath
    ) -> [String] {
        let openSet = Set(openRepos.compactMap { raw -> String? in
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else { return nil }
            let canonical = canonicalizer(trimmed).trimmingCharacters(in: .whitespacesAndNewlines)
            return canonical.isEmpty ? nil : canonical
        })

        var seen: Set<String> = []
        var closed: [String] = []
        for raw in allRecents {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty, directoryExists(trimmed) else { continue }
            let canonical = canonicalizer(trimmed).trimmingCharacters(in: .whitespacesAndNewlines)
            if !canonical.isEmpty, !openSet.contains(canonical), seen.insert(canonical).inserted {
                closed.append(canonical)
            }
        }
        return closed
    }

    nonisolated static func buildDockMenuEntries(
        openRepos: [String],
        allRecents: [String],
        directoryExists: (String) -> Bool = VernierRecentDocuments.defaultDirectoryExists,
        canonicalizer: (String) -> String = LegacyDataMigrator.canonicalPath,
        home: String = FileManager.default.homeDirectoryForCurrentUser.path
    ) -> DockMenuEntries {
        var seenOpen: Set<String> = []
        var openEntries: [DockMenuRepoEntry] = []
        for raw in openRepos {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else { continue }
            let canonical = canonicalizer(trimmed).trimmingCharacters(in: .whitespacesAndNewlines)
            guard !canonical.isEmpty, seenOpen.insert(canonical).inserted else { continue }
            openEntries.append(makeEntry(path: canonical, isOpen: true, home: home))
        }

        let closedPaths = closedRecentRepos(
            allRecents: allRecents,
            openRepos: openRepos,
            directoryExists: directoryExists,
            canonicalizer: canonicalizer
        )
        let closedEntries = closedPaths.map { makeEntry(path: $0, isOpen: false, home: home) }
        return DockMenuEntries(openWindows: openEntries, closedRecents: closedEntries)
    }

    nonisolated private static func makeEntry(path: String, isOpen: Bool, home: String) -> DockMenuRepoEntry {
        DockMenuRepoEntry(
            path: path,
            displayName: displayName(for: path),
            displayPath: abbreviatedDisplayPath(path, home: home),
            isOpen: isOpen
        )
    }

    // MARK: - NSDocumentController Registration

    @MainActor
    static func noteOpenedRepository(
        _ repoPath: String,
        directoryExists: (String) -> Bool = VernierRecentDocuments.defaultDirectoryExists,
        canonicalizer: (String) -> String = LegacyDataMigrator.canonicalPath
    ) {
        let trimmed = repoPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, directoryExists(trimmed) else { return }
        let canonical = canonicalizer(trimmed).trimmingCharacters(in: .whitespacesAndNewlines)
        guard !canonical.isEmpty, directoryExists(canonical) else { return }
        NSDocumentController.shared.noteNewRecentDocumentURL(URL(fileURLWithPath: canonical, isDirectory: true))
    }

    @MainActor
    static func syncSavedRecentRepos(
        _ recents: [String],
        directoryExists: (String) -> Bool = VernierRecentDocuments.defaultDirectoryExists,
        canonicalizer: (String) -> String = LegacyDataMigrator.canonicalPath
    ) {
        var seen: Set<String> = []
        var valid: [String] = []
        for raw in recents {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty, directoryExists(trimmed) else { continue }
            let canonical = canonicalizer(trimmed).trimmingCharacters(in: .whitespacesAndNewlines)
            if !canonical.isEmpty, directoryExists(canonical), seen.insert(canonical).inserted {
                valid.append(canonical)
            }
        }
        // Register oldest first so the most recent repository stays at the top of App Expose and Dock recents.
        for canonical in valid.reversed() {
            NSDocumentController.shared.noteNewRecentDocumentURL(URL(fileURLWithPath: canonical, isDirectory: true))
        }
    }

    // MARK: - Dock Menu

    @MainActor
    static func makeDockMenu(
        registry: ProjectWindowRegistry,
        target: VernierAppDelegate,
        locale: String? = nil
    ) -> NSMenu {
        let entries = buildDockMenuEntries(
            openRepos: registry.openRepoPaths,
            allRecents: DeskProcessManager.savedRecentRepos
        )
        let activePath = registry.mostRecentController?.repoPath
        let nameCounts = countDisplayNames(entries.openWindows + entries.closedRecents)
        let menu = NSMenu(title: "Vernier")

        appendDockSection(
            title: VernierL10n.t("dock.openWindows", locale: locale),
            entries: entries.openWindows,
            activePath: activePath,
            duplicateNames: nameCounts,
            target: target,
            to: menu
        )
        appendDockSection(
            title: VernierL10n.t("menu.file.recentRepos", locale: locale),
            entries: Array(entries.closedRecents.prefix(10)),
            activePath: nil,
            duplicateNames: nameCounts,
            target: target,
            to: menu
        )

        if !menu.items.isEmpty { menu.addItem(.separator()) }
        let openItem = menu.addCommand(
            VernierL10n.t("menu.file.openRepo", locale: locale),
            symbol: "folder", action: #selector(VernierAppDelegate.menuChooseRepository)
        )
        openItem.target = target
        return menu
    }

    @MainActor
    private static func appendDockSection(
        title: String,
        entries: [DockMenuRepoEntry],
        activePath: String?,
        duplicateNames: [String: Int],
        target: VernierAppDelegate,
        to menu: NSMenu
    ) {
        guard !entries.isEmpty else { return }
        if !menu.items.isEmpty { menu.addItem(.separator()) }
        let header = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        header.isEnabled = false
        menu.addItem(header)
        for entry in entries {
            let item = NSMenuItem(
                title: dockItemTitle(for: entry, duplicateNames: duplicateNames),
                action: #selector(VernierAppDelegate.dockMenuOpenRepo(_:)),
                keyEquivalent: ""
            )
            item.target = target
            item.image = makeMenuSymbol(entry.isOpen ? "macwindow" : "folder")
            item.representedObject = entry.path
            item.toolTip = entry.displayPath
            if let activePath, activePath == entry.path { item.state = .on }
            menu.addItem(item)
        }
    }

    nonisolated private static func countDisplayNames(_ entries: [DockMenuRepoEntry]) -> [String: Int] {
        var counts: [String: Int] = [:]
        for entry in entries { counts[entry.displayName, default: 0] += 1 }
        return counts
    }

    nonisolated private static func dockItemTitle(
        for entry: DockMenuRepoEntry,
        duplicateNames: [String: Int]
    ) -> String {
        guard (duplicateNames[entry.displayName] ?? 0) > 1 else { return entry.displayName }
        let parent = URL(fileURLWithPath: entry.path).deletingLastPathComponent().lastPathComponent
        return parent.isEmpty || parent == "/" ? entry.displayPath : "\(entry.displayName) — \(parent)"
    }
}

// MARK: - Quiet Native Recent Projects Launcher

private enum VernierLauncherPalette {
    static func adaptive(light: NSColor, dark: NSColor) -> NSColor {
        NSColor(name: nil) { $0.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light }
    }

    // Warm Alabaster (light) and Smoked Graphite (dark).
    static let windowBackground = adaptive(light: NSColor(calibratedRed: 0.969, green: 0.965, blue: 0.957, alpha: 1), dark: NSColor(calibratedRed: 0.086, green: 0.090, blue: 0.106, alpha: 1))
    static let cardBackground = adaptive(light: NSColor(calibratedRed: 1.0, green: 1.0, blue: 1.0, alpha: 1), dark: NSColor(calibratedRed: 0.122, green: 0.129, blue: 0.149, alpha: 1))
    static let rowHoverBackground = adaptive(light: NSColor(calibratedWhite: 0.0, alpha: 0.045), dark: NSColor(calibratedWhite: 1.0, alpha: 0.07))
    static let hairline = adaptive(light: NSColor(calibratedWhite: 0.0, alpha: 0.09), dark: NSColor(calibratedWhite: 1.0, alpha: 0.11))
    static let primaryText = adaptive(light: NSColor(calibratedRed: 0.114, green: 0.122, blue: 0.141, alpha: 1), dark: NSColor(calibratedRed: 0.925, green: 0.922, blue: 0.910, alpha: 1))
    static let secondaryText = adaptive(light: NSColor(calibratedRed: 0.431, green: 0.443, blue: 0.478, alpha: 1), dark: NSColor(calibratedRed: 0.584, green: 0.596, blue: 0.635, alpha: 1))
    static let accent = adaptive(light: NSColor(calibratedRed: 0.173, green: 0.478, blue: 0.337, alpha: 1), dark: NSColor(calibratedRed: 0.435, green: 0.769, blue: 0.600, alpha: 1))
}

@MainActor
private final class FlippedDocumentView: NSView {
    override var isFlipped: Bool { true }
}

@MainActor
private final class SurfaceContainerView: NSView {
    var fillColor: NSColor
    var borderColor: NSColor?
    var cornerRadius: CGFloat

    init(fillColor: NSColor, borderColor: NSColor? = nil, cornerRadius: CGFloat = 0) {
        self.fillColor = fillColor
        self.borderColor = borderColor
        self.cornerRadius = cornerRadius
        super.init(frame: .zero)
        wantsLayer = true
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }

    override var wantsUpdateLayer: Bool { true }

    override func updateLayer() {
        guard let layer else { return }
        layer.backgroundColor = fillColor.cgColor
        layer.cornerRadius = cornerRadius
        layer.borderColor = borderColor?.cgColor
        layer.borderWidth = borderColor == nil ? 0 : 1
    }
}

@MainActor
private final class RecentRepoRowView: NSView {
    private let entry: DockMenuRepoEntry
    private let onSelect: (String) -> Void
    private var isHovered = false
    private var hoverArea: NSTrackingArea?

    init(entry: DockMenuRepoEntry, onSelect: @escaping (String) -> Void) {
        self.entry = entry
        self.onSelect = onSelect
        super.init(frame: .zero)
        wantsLayer = true
        translatesAutoresizingMaskIntoConstraints = false
        setupContent()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }

    override var wantsUpdateLayer: Bool { true }

    override func updateLayer() {
        layer?.cornerRadius = 8
        layer?.backgroundColor = isHovered ? VernierLauncherPalette.rowHoverBackground.cgColor : NSColor.clear.cgColor
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let hoverArea { removeTrackingArea(hoverArea) }
        let area = NSTrackingArea(
            rect: bounds,
            options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
            owner: self,
            userInfo: nil
        )
        addTrackingArea(area)
        hoverArea = area
    }

    override func mouseEntered(with event: NSEvent) { isHovered = true; needsDisplay = true }
    override func mouseExited(with event: NSEvent) { isHovered = false; needsDisplay = true }

    override func mouseUp(with event: NSEvent) {
        if bounds.contains(convert(event.locationInWindow, from: nil)) {
            onSelect(entry.path)
        }
    }

    private func setupContent() {
        let iconView = NSImageView()
        iconView.translatesAutoresizingMaskIntoConstraints = false
        if let symbol = NSImage(systemSymbolName: "folder", accessibilityDescription: nil) {
            let cfg = NSImage.SymbolConfiguration(pointSize: 14, weight: .regular)
            iconView.image = symbol.withSymbolConfiguration(cfg) ?? symbol
        }
        iconView.contentTintColor = VernierLauncherPalette.accent

        let titleLabel = NSTextField(labelWithString: entry.displayName)
        titleLabel.font = .systemFont(ofSize: 13, weight: .medium)
        titleLabel.textColor = VernierLauncherPalette.primaryText
        titleLabel.lineBreakMode = .byTruncatingTail

        let pathLabel = NSTextField(labelWithString: entry.displayPath)
        pathLabel.font = .systemFont(ofSize: 11, weight: .regular)
        pathLabel.textColor = VernierLauncherPalette.secondaryText
        pathLabel.lineBreakMode = .byTruncatingMiddle

        let textStack = NSStackView(views: [titleLabel, pathLabel])
        textStack.orientation = .vertical
        textStack.alignment = .leading
        textStack.spacing = 2

        let rowStack = NSStackView(views: [iconView, textStack])
        rowStack.orientation = .horizontal
        rowStack.alignment = .centerY
        rowStack.spacing = 10
        rowStack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(rowStack)

        NSLayoutConstraint.activate([
            heightAnchor.constraint(greaterThanOrEqualToConstant: 46),
            iconView.widthAnchor.constraint(equalToConstant: 18),
            iconView.heightAnchor.constraint(equalToConstant: 18),
            rowStack.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 12),
            rowStack.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -12),
            rowStack.topAnchor.constraint(equalTo: topAnchor, constant: 7),
            rowStack.bottomAnchor.constraint(equalTo: bottomAnchor, constant: -7),
        ])
    }
}

@MainActor
final class VernierRecentLauncherController: NSObject, NSWindowDelegate {
    private(set) var window: NSWindow?
    private var rowsStack: NSStackView?
    private let onOpenRepo: (String) -> Void
    private let onChooseFolder: () -> Void
    private let onOpenDemo: () -> Void

    init(
        onOpenRepo: @escaping (String) -> Void,
        onChooseFolder: @escaping () -> Void,
        onOpenDemo: @escaping () -> Void
    ) {
        self.onOpenRepo = onOpenRepo
        self.onChooseFolder = onChooseFolder
        self.onOpenDemo = onOpenDemo
        super.init()
    }

    var isVisible: Bool { window?.isVisible == true }

    func show(recentRepos: [DockMenuRepoEntry]) {
        let launcherWindow = window ?? buildWindow()
        rebuildRows(with: recentRepos)
        launcherWindow.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func dismiss() {
        window?.orderOut(nil)
    }

    @objc private func chooseFolderClicked() { onChooseFolder() }
    @objc private func openDemoClicked() { onOpenDemo() }

    private func buildWindow() -> NSWindow {
        let win = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 460, height: 420),
            styleMask: [.titled, .closable, .fullSizeContentView],
            backing: .buffered,
            defer: false
        )
        win.title = "Vernier"
        win.titleVisibility = .hidden
        win.titlebarAppearsTransparent = true
        win.isMovableByWindowBackground = true
        win.isReleasedWhenClosed = false
        win.backgroundColor = VernierLauncherPalette.windowBackground
        win.delegate = self
        win.center()

        let root = SurfaceContainerView(fillColor: VernierLauncherPalette.windowBackground)
        win.contentView = root

        let header = makeHeaderView()
        let listCard = makeListCardView()
        let footer = makeFooterView()

        let mainStack = NSStackView(views: [header, listCard, footer])
        mainStack.orientation = .vertical
        mainStack.alignment = .leading
        mainStack.spacing = 16
        mainStack.translatesAutoresizingMaskIntoConstraints = false
        root.addSubview(mainStack)

        NSLayoutConstraint.activate([
            mainStack.leadingAnchor.constraint(equalTo: root.leadingAnchor, constant: 24),
            mainStack.trailingAnchor.constraint(equalTo: root.trailingAnchor, constant: -24),
            mainStack.topAnchor.constraint(equalTo: root.topAnchor, constant: 34),
            mainStack.bottomAnchor.constraint(equalTo: root.bottomAnchor, constant: -20),
            header.widthAnchor.constraint(equalTo: mainStack.widthAnchor),
            listCard.widthAnchor.constraint(equalTo: mainStack.widthAnchor),
            footer.widthAnchor.constraint(equalTo: mainStack.widthAnchor),
        ])

        self.window = win
        return win
    }

    private func makeHeaderView() -> NSView {
        let wordmark = NSTextField(labelWithString: "VERNIER")
        wordmark.font = .systemFont(ofSize: 11, weight: .semibold)
        wordmark.textColor = VernierLauncherPalette.secondaryText

        let heading = NSTextField(labelWithString: VernierL10n.t("launcher.heading"))
        heading.font = .systemFont(ofSize: 18, weight: .semibold)
        heading.textColor = VernierLauncherPalette.primaryText

        let subtitle = NSTextField(labelWithString: VernierL10n.t("launcher.subtitle"))
        subtitle.font = .systemFont(ofSize: 12.5, weight: .regular)
        subtitle.textColor = VernierLauncherPalette.secondaryText

        let stack = NSStackView(views: [wordmark, heading, subtitle])
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 4
        return stack
    }

    private func makeListCardView() -> NSView {
        let card = SurfaceContainerView(
            fillColor: VernierLauncherPalette.cardBackground,
            borderColor: VernierLauncherPalette.hairline,
            cornerRadius: 14
        )
        card.translatesAutoresizingMaskIntoConstraints = false

        let rows = NSStackView()
        rows.orientation = .vertical
        rows.alignment = .leading
        rows.spacing = 2
        rows.translatesAutoresizingMaskIntoConstraints = false
        self.rowsStack = rows

        let scroll = NSScrollView()
        scroll.drawsBackground = false
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.borderType = .noBorder
        scroll.translatesAutoresizingMaskIntoConstraints = false

        let docView = FlippedDocumentView()
        docView.translatesAutoresizingMaskIntoConstraints = false
        docView.addSubview(rows)
        scroll.documentView = docView
        card.addSubview(scroll)

        NSLayoutConstraint.activate([
            card.heightAnchor.constraint(greaterThanOrEqualToConstant: 210),
            scroll.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 8),
            scroll.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -8),
            scroll.topAnchor.constraint(equalTo: card.topAnchor, constant: 8),
            scroll.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -8),
            docView.widthAnchor.constraint(equalTo: scroll.contentView.widthAnchor),
            rows.leadingAnchor.constraint(equalTo: docView.leadingAnchor),
            rows.trailingAnchor.constraint(equalTo: docView.trailingAnchor),
            rows.topAnchor.constraint(equalTo: docView.topAnchor),
            rows.bottomAnchor.constraint(equalTo: docView.bottomAnchor),
        ])
        return card
    }

    private func makeFooterView() -> NSView {
        let openFolderButton = NSButton(
            title: VernierL10n.t("launcher.openFolder"),
            target: self,
            action: #selector(chooseFolderClicked)
        )
        openFolderButton.bezelStyle = .rounded
        openFolderButton.keyEquivalent = "\r"

        let demoButton = NSButton(title: VernierL10n.t("launcher.demoMode"), target: self, action: #selector(openDemoClicked))
        demoButton.bezelStyle = .rounded

        let spacer = NSView()
        spacer.setContentHuggingPriority(.defaultLow, for: .horizontal)

        let stack = NSStackView(views: [demoButton, spacer, openFolderButton])
        stack.orientation = .horizontal
        stack.alignment = .centerY
        stack.spacing = 10
        return stack
    }

    private func rebuildRows(with entries: [DockMenuRepoEntry]) {
        guard let rowsStack else { return }
        for view in rowsStack.arrangedSubviews {
            rowsStack.removeArrangedSubview(view)
            view.removeFromSuperview()
        }
        if entries.isEmpty {
            let empty = NSTextField(labelWithString: VernierL10n.t("launcher.empty"))
            empty.font = .systemFont(ofSize: 12.5, weight: .regular)
            empty.textColor = VernierLauncherPalette.secondaryText
            rowsStack.addArrangedSubview(empty)
            return
        }
        for entry in entries.prefix(12) {
            let row = RecentRepoRowView(entry: entry) { [weak self] path in
                self?.onOpenRepo(path)
            }
            rowsStack.addArrangedSubview(row)
            row.widthAnchor.constraint(equalTo: rowsStack.widthAnchor).isActive = true
        }
    }
}

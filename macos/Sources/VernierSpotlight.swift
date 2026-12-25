import AppKit

private struct SpotlightText {
    let placeholder, empty, unavailable, partial: String

    let tabs: [String]

    init(_ locale: String) {
        switch locale {
        case "ru": tabs = ["Все", "Задачи", "Документы", "Код", "Команды"]
        case "de": tabs = ["Alle", "Aufgaben", "Dokumente", "Code", "Befehle"]
        case "es": tabs = ["Todo", "Tareas", "Documentos", "Código", "Comandos"]
        case "fr": tabs = ["Tout", "Tâches", "Documents", "Code", "Commandes"]
        case "ja": tabs = ["すべて", "タスク", "ドキュメント", "コード", "コマンド"]
        case "ko": tabs = ["전체", "작업", "문서", "코드", "명령"]
        case "zh-CN": tabs = ["全部", "任务", "文档", "代码", "命令"]
        case "pt-BR": tabs = ["Tudo", "Tarefas", "Documentos", "Código", "Comandos"]
        default: tabs = ["All", "Tasks", "Documents", "Code", "Commands"]
        }
        let labels: (String, String, String, String)
        switch locale {
        case "ru": labels = ("Поиск", "Ничего не найдено", "Поиск недоступен. Проверьте проект.", "Только локальные результаты")
        case "de": labels = ("Suchen", "Keine Ergebnisse", "Suche nicht verfügbar. Projekt prüfen.", "Nur lokale Ergebnisse")
        case "es": labels = ("Buscar", "Sin resultados", "Búsqueda no disponible. Revisa el proyecto.", "Solo resultados locales")
        case "fr": labels = ("Rechercher", "Aucun résultat", "Recherche indisponible. Vérifiez le projet.", "Résultats locaux uniquement")
        case "ja": labels = ("検索", "結果なし", "検索できません。プロジェクトを確認してください。", "ローカルの結果のみ")
        case "ko": labels = ("검색", "검색 결과 없음", "검색할 수 없습니다. 프로젝트를 확인하세요.", "로컬 결과만 표시")
        case "zh-CN": labels = ("搜索", "没有结果", "搜索不可用，请检查项目。", "仅显示本地结果")
        case "pt-BR": labels = ("Buscar", "Nenhum resultado", "Pesquisa indisponível. Verifique o projeto.", "Apenas resultados locais")
        default: labels = ("Search", "No results", "Search unavailable. Check your project.", "Local results only")
        }
        (placeholder, empty, unavailable, partial) = labels
    }
}

// This transparent strip sits above the lens but behind the editor.
private final class SpotlightDragArea: NSView {
    var movePanel: ((NSPoint, NSRect?) -> Void)?
    private var offset = NSPoint.zero

    override var mouseDownCanMoveWindow: Bool { false }

    override func resetCursorRects() {
        addCursorRect(bounds, cursor: .openHand)
    }

    override func mouseDown(with event: NSEvent) {
        offset = event.locationInWindow
        offset.y -= window?.frame.height ?? 0
    }

    override func mouseDragged(with event: NSEvent) {
        guard let point = window?.convertPoint(toScreen: event.locationInWindow) else { return }
        let screen = NSScreen.screens.first { $0.frame.contains(point) }
        movePanel?(NSPoint(x: point.x - offset.x, y: point.y - offset.y), screen?.visibleFrame)
    }
}

final class SpotlightWindow: NSPanel {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }

    // Route editing shortcuts to this field, not to the underlying project.
    override func performKeyEquivalent(with event: NSEvent) -> Bool {
        let modifiers = event.modifierFlags.intersection([.command, .option, .control, .shift])
        guard let editor = firstResponder as? NSTextView else {
            return super.performKeyEquivalent(with: event)
        }
        let key = event.charactersIgnoringModifiers?.lowercased()
        if modifiers == [.command, .shift], key == "z" {
            editor.undoManager?.redo()
            return true
        }
        if modifiers == .command {
            switch key {
            case "v": editor.pasteAsPlainText(nil)
            case "a": editor.selectAll(nil)
            case "x": editor.cut(nil)
            case "c": editor.copy(nil)
            case "z": editor.undoManager?.undo()
            default: return super.performKeyEquivalent(with: event)
            }
            return true
        }
        return super.performKeyEquivalent(with: event)
    }
}

private final class SpotlightGroupHeader: NSTableCellView {
    static let reuseIdentifier = NSUserInterfaceItemIdentifier("group")
    private let heading = NSTextField(labelWithString: "")

    override init(frame: NSRect) {
        super.init(frame: frame)
        identifier = Self.reuseIdentifier
        heading.font = .systemFont(ofSize: 10, weight: .semibold)
        heading.textColor = .secondaryLabelColor
        heading.lineBreakMode = .byTruncatingTail
        heading.maximumNumberOfLines = 1
        textField = heading
        addSubview(heading)
    }

    required init?(coder: NSCoder) { nil }

    func configure(_ text: String) {
        heading.stringValue = text.uppercased()
        needsLayout = true
    }

    override func layout() {
        super.layout()
        let height = ceil(heading.intrinsicContentSize.height)
        heading.frame = NSRect(x: 11, y: 6, width: max(0, bounds.width - 22), height: height)
    }
}

@MainActor
final class VernierSpotlight: NSObject, NSTextFieldDelegate, NSWindowDelegate, NSTableViewDataSource, NSTableViewDelegate {
    let panel = SpotlightWindow(contentRect: .zero, styleMask: [.borderless, .nonactivatingPanel],
                                backing: .buffered, defer: false)
    let motion = VernierSearchMotion()
    let input = NSTextField()
    let tabs = SearchFilters()
    let preview = SearchPreview(frame: .zero)
    private let headerRule = NSBox()
    private let footerRule = NSBox()
    let footer = SearchHints(frame: .zero)
    let columnRule = NSBox()
    private let project = NSTextField(labelWithString: "")
    private let escape = SearchKeycap("Esc")
    private let clear = NSButton()
    private enum Entry { case group(String), item(Int) }
    private var entries: [Entry] = []
    private var positions: [Int] = []
    private static let prefixes = ["", "#", "@", "/", ">"]
    private var selectedTab = 0
    private let dragArea = SpotlightDragArea()
    private var topLeft: NSPoint?
    private let glass = SearchBackdrop()
    private let lens = NSImageView()
    let scroll = NSScrollView()
    private let table = SearchTable()
    private let divider = NSBox()
    private let notice = NSTextField(labelWithString: "")
    private let spinner = NSProgressIndicator()
    private var text = SpotlightText(VernierL10n.currentLocale())
    private let settings: VernierSettingsStore
    private var source: SpotlightSource?
    private var bounds = NSRect.zero
    private var request: Task<Void, Never>?
    private var timeout: Task<Void, Never>?
    private var token: String?
    private var dismissing = false
    private var selecting = false
    private(set) var rows: [SpotlightItem] = []
    private(set) var currentIndex = -1
    static let barHeight: CGFloat = 88
    static let resultHeight: CGFloat = 45

    init(settings: VernierSettingsStore = .shared) {
        self.settings = settings
        super.init()
        panel.delegate = self
        panel.isReleasedWhenClosed = false
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.level = .floating
        panel.hasShadow = true
        panel.hidesOnDeactivate = false
        panel.becomesKeyOnlyIfNeeded = false
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .transient, .ignoresCycle]
        panel.appearance = Self.resolvedAppearance(for: nil, settings: settings)
        panel.contentView = glass
        table.wantsLayer = true
        lens.image = makeMenuSymbol("magnifyingglass", pointSize: 16, weight: .regular)
        lens.contentTintColor = .secondaryLabelColor
        input.isBordered = false
        input.drawsBackground = false
        input.focusRingType = .none
        input.usesSingleLineMode = true
        input.lineBreakMode = .byTruncatingTail
        input.font = .systemFont(ofSize: 15, weight: .regular)
        input.delegate = self
        panel.initialFirstResponder = input
        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.isDisplayedWhenStopped = false
        divider.boxType = .separator
        notice.textColor = .secondaryLabelColor
        notice.lineBreakMode = .byTruncatingTail
        configureList()
        headerRule.boxType = .separator
        footerRule.boxType = .separator
        columnRule.boxType = .separator
        project.font = .systemFont(ofSize: 11)
        project.textColor = .secondaryLabelColor
        project.lineBreakMode = .byTruncatingTail
        project.alignment = .right
        clear.isBordered = false
        clear.image = makeMenuSymbol("xmark.circle.fill")
        clear.contentTintColor = .secondaryLabelColor
        clear.target = self
        clear.action = #selector(clearQuery)
        clear.title = ""
        table.hover = { [weak self] row in
            guard let self, self.entries.indices.contains(row), case .item(let index) = self.entries[row],
                  index != self.currentIndex else { return }
            self.select(index, reveal: false)
        }
        table.appearanceDidChange = { [weak self] in
            guard let self else { return }
            self.motion.refreshAppearance(for: self.table)
        }
        tabs.target = self
        tabs.action = #selector(changeTab)
        dragArea.movePanel = { [weak self] point, screen in
            self?.movePanel(to: point, screen: screen)
        }
        for view in [lens, dragArea, input, spinner, tabs, divider, notice, scroll, preview,
                     headerRule, footerRule, columnRule, footer, project, escape, clear] as [NSView] {
            glass.addSubview(view)
        }
    }

    private func configureList() {
        scroll.drawsBackground = false
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        table.headerView = nil
        table.backgroundColor = .clear
        table.rowHeight = Self.resultHeight
        table.intercellSpacing = .zero
        table.selectionHighlightStyle = .regular
        table.style = .plain
        table.columnAutoresizingStyle = .lastColumnOnlyAutoresizingStyle
        let column = NSTableColumn(identifier: NSUserInterfaceItemIdentifier("item"))
        column.resizingMask = .autoresizingMask
        table.addTableColumn(column)
        table.delegate = self
        table.dataSource = self
        table.target = self
        table.action = #selector(clickResult)
        scroll.documentView = table
    }

    func toggle(source: SpotlightSource?) {
        guard !panel.isVisible else { dismiss(); return }
        let screen = NSScreen.screens.first { $0.frame.contains(NSEvent.mouseLocation) } ?? NSScreen.main
        guard let screen else { return }
        prepare(source: source, screen: screen.visibleFrame)
        motion.present(panel)
        panel.makeKeyAndOrderFront(nil)
        panel.makeFirstResponder(input)
    }

    static func resolvedAppearance(
        for source: SpotlightSource?,
        settings: VernierSettingsStore = .shared
    ) -> NSAppearance? {
        if let appearance = source?.appearance { return appearance }
        if let dark = settings.lastThemeDark {
            return NSAppearance(named: dark ? .darkAqua : .aqua)
        }
        return nil
    }

    func prepare(source: SpotlightSource?, screen: NSRect) {
        motion.interruptClose(panel)
        invalidate()
        self.source = source
        panel.appearance = Self.resolvedAppearance(for: source, settings: settings)
        bounds = screen
        text = SpotlightText(VernierL10n.currentLocale())
        let labels = SearchInstructions(VernierL10n.currentLocale())
        input.placeholderString = labels.placeholder
        input.setAccessibilityLabel([text.placeholder, source?.projectName].compactMap { $0 }.joined(separator: " · "))
        project.stringValue = source?.projectName ?? "Vernier"
        footer.configure(labels)
        clear.setAccessibilityLabel(labels.clear)
        input.stringValue = ""
        tabs.configure(text.tabs)
        selectedTab = 0
        update("")
    }

    func dismiss() {
        guard !dismissing else { return }
        dismissing = true
        defer { dismissing = false }
        let accepted = selecting
        invalidate()
        source = nil
        motion.close(panel, selecting: accepted) { [weak self] in
            self?.input.stringValue = ""
            self?.display([])
        }
    }

    func windowDidResignKey(_ notification: Notification) {
        dismiss()
    }

    private func invalidate() {
        request?.cancel()
        timeout?.cancel()
        if let token { source?.cancel(token) }
        token = nil
        selecting = false
        spinner.stopAnimation(nil)
    }

    func controlTextDidChange(_ obj: Notification) {
        let composing = (input.currentEditor() as? NSTextView)?.hasMarkedText() ?? false
        if composing {
            invalidate()
            display([])
            return
        }
        update(input.stringValue)
    }

    private static func explicitTab(_ query: String) -> Int? {
        guard let first = query.first else { return nil }
        return prefixes.firstIndex(of: String(first))
    }

    @objc private func clearQuery() {
        input.stringValue = ""
        update("")
        panel.makeFirstResponder(input)
    }

    private func cycleTab(_ delta: Int) {
        tabs.selectedSegment = (tabs.selectedSegment + delta + tabs.segmentCount) % tabs.segmentCount
        changeTab()
    }

    @objc private func changeTab() {
        guard Self.prefixes.indices.contains(tabs.selectedSegment) else { return }
        selectedTab = tabs.selectedSegment
        let query = input.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        if Self.explicitTab(query) != nil {
            input.stringValue = query.dropFirst().trimmingCharacters(in: .whitespaces)
        }
        update(input.stringValue)
        panel.makeFirstResponder(input)
    }

    func update(_ value: String) {
        invalidate()
        let raw = value.trimmingCharacters(in: .whitespacesAndNewlines)
        let explicit = Self.explicitTab(raw)
        tabs.selectedSegment = explicit ?? selectedTab
        let query = explicit == nil ? Self.prefixes[selectedTab] + raw : raw
        let suggestions = raw.isEmpty || (explicit != nil && raw.count == 1)
        display([])
        guard let source else {
            display([], message: text.unavailable)
            return
        }
        request = Task { [weak self] in
            if !suggestions {
                do { try await Task.sleep(for: .milliseconds(130)) } catch { return }
            }
            guard let self, !Task.isCancelled else { return }
            let id = UUID().uuidString
            self.token = id
            self.expire(id)
            self.spinner.startAnimation(nil)
            let result = await source.search(query, token: id)
            guard self.token == id, !Task.isCancelled else { return }
            self.timeout?.cancel()
            self.spinner.stopAnimation(nil)
            let items = result?.items ?? []
            let failed = result?.error ?? true
            let noMatches = items.isEmpty || (items.count == 1 && items.first?.kind == "ask")
            let status = noMatches ? (failed ? self.text.unavailable : self.text.empty)
                : (failed ? self.text.partial : "")
            self.display(items, message: status)
        }
    }

    private func expire(_ id: String) {
        timeout?.cancel()
        timeout = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(8)) } catch { return }
            guard let self, self.token == id else { return }
            self.invalidate()
            self.display([], message: self.text.unavailable)
        }
    }

    func control(_ control: NSControl, textView: NSTextView, doCommandBy command: Selector) -> Bool {
        guard !textView.hasMarkedText() else { return false }
        switch command {
        case #selector(NSResponder.cancelOperation(_:)): dismiss()
        case #selector(NSResponder.moveDown(_:)): move(1)
        case #selector(NSResponder.moveUp(_:)): move(-1)
        case #selector(NSResponder.insertNewline(_:)): choose(currentIndex)
        case #selector(NSResponder.insertTab(_:)): cycleTab(1)
        case #selector(NSResponder.insertBacktab(_:)): cycleTab(-1)
        case #selector(NSResponder.scrollToBeginningOfDocument(_:)), #selector(NSResponder.moveToBeginningOfDocument(_:)):
            select(0)
        case #selector(NSResponder.scrollToEndOfDocument(_:)), #selector(NSResponder.moveToEndOfDocument(_:)):
            select(rows.count - 1)
        default: return false
        }
        return true
    }

    func move(_ step: Int) {
        guard !rows.isEmpty else { return }
        select((currentIndex + step + rows.count) % rows.count)
    }

    private func select(_ index: Int, reveal: Bool = true) {
        guard rows.indices.contains(index), !selecting else { return }
        let changing = currentIndex != -1 && currentIndex != index
        currentIndex = index
        let position = positions[index]
        table.selectRowIndexes(IndexSet(integer: position), byExtendingSelection: false)
        preview.show(rows[index])
        footer.update(rows[index])
        if changing { motion.changePreview(preview) }
        if reveal { table.scrollRowToVisible(index == 0 ? 0 : position) }
        motion.highlight(table.rect(ofRow: position), in: table)
    }

    @objc private func clickResult() {
        guard entries.indices.contains(table.clickedRow), case .item(let index) = entries[table.clickedRow] else { return }
        choose(index)
    }

    func choose(_ index: Int) {
        guard let source, let token, rows.indices.contains(index), !selecting else { return }
        selecting = true
        let item = rows[index]
        expire(token)
        request = Task { [weak self] in
            guard !Task.isCancelled else { return }
            let accepted = await source.select(item.id, token: token)
            guard let self, self.token == token, !Task.isCancelled else { return }
            if accepted {
                self.token = nil
                self.dismiss()
                source.reveal()
            } else {
                self.invalidate()
                self.display([], message: self.text.unavailable)
            }
        }
    }

    static func frame(in screen: NSRect, topLeft: NSPoint? = nil) -> NSRect {
        let width = min(900, (screen.width * 0.9).rounded())
        let height = min(542 + SearchHints.height(for: width), (screen.height * 0.8).rounded())
        let x = topLeft?.x ?? (screen.midX - width / 2)
        let top = topLeft?.y ?? (screen.maxY - min(170, screen.height * 0.10))
        return NSRect(x: min(max(x.rounded(), screen.minX), screen.maxX - width),
                      y: min(max(top.rounded() - height, screen.minY), screen.maxY - height),
                      width: width, height: height)
    }

    func movePanel(to point: NSPoint, screen: NSRect?) {
        if let screen { bounds = screen }
        topLeft = point
        layoutPanel()
    }

    private func display(_ results: [SpotlightItem], message: String = "") {
        motion.reset(preview)
        rows = results
        currentIndex = -1
        entries.removeAll(keepingCapacity: true)
        positions.removeAll(keepingCapacity: true)
        var group: String?
        for (index, item) in rows.enumerated() {
            if let heading = item.group, !heading.isEmpty, heading != group {
                entries.append(.group(heading))
                group = heading
            }
            positions.append(entries.count)
            entries.append(.item(index))
        }
        notice.stringValue = message
        clear.isHidden = input.stringValue.isEmpty
        layoutPanel()
        table.reloadData()
        if rows.isEmpty {
            preview.show(nil)
            footer.update(nil)
        } else {
            select(0)
        }
    }

    private func layoutPanel() {
        guard !bounds.isEmpty else { return }
        let rect = Self.frame(in: bounds, topLeft: topLeft)
        if topLeft != nil { topLeft = NSPoint(x: rect.minX, y: rect.maxY) }
        panel.setFrame(rect, display: true)
        let w = rect.width, y = rect.height - Self.barHeight
        dragArea.frame = NSRect(x: 0, y: y + 42, width: w, height: 46)
        lens.frame = NSRect(x: 17, y: y + 55, width: 20, height: 20)
        let cap = escape.intrinsicContentSize
        escape.frame = NSRect(x: w - cap.width - 16, y: y + 55, width: cap.width, height: cap.height)
        project.isHidden = w < 640
        let projectWidth = project.isHidden ? 0 : min(142, ceil(project.intrinsicContentSize.width) + 10)
        project.frame = NSRect(x: escape.frame.minX - projectWidth - 12, y: y + 57, width: projectWidth, height: 16)
        let end = project.frame.minX
        input.frame = NSRect(x: 46, y: y + 53, width: max(0, end - 97), height: 23)
        spinner.frame = NSRect(x: end - 46, y: y + 57, width: 16, height: 16)
        clear.frame = NSRect(x: end - 26, y: y + 54, width: 22, height: 22)
        headerRule.frame = NSRect(x: 0, y: y + 42, width: w, height: 1)
        tabs.frame = NSRect(x: 14, y: y + 8, width: max(0, w - 28), height: 26)
        divider.frame = NSRect(x: 0, y: y, width: w, height: 1)
        let side: CGFloat = w >= 740 ? min(320, floor(w * 0.36)) : 0
        let listWidth = w - side
        let footerHeight = SearchHints.height(for: w)
        footer.frame = NSRect(x: 0, y: 0, width: w, height: footerHeight)
        footerRule.frame = NSRect(x: 0, y: footerHeight, width: w, height: 1)
        notice.isHidden = notice.stringValue.isEmpty
        let bottom = footerHeight + 1 + (notice.isHidden ? 0 : 30)
        let height = max(0, y - bottom)
        notice.frame = NSRect(x: 18, y: rows.isEmpty ? y - 53 : footerHeight + 5,
                              width: max(0, w - 36), height: 20)
        scroll.isHidden = rows.isEmpty
        scroll.frame = NSRect(x: 8, y: bottom, width: max(0, listWidth - 16), height: height)
        table.tableColumns.first?.width = scroll.contentSize.width
        preview.isHidden = side == 0 || rows.isEmpty
        preview.frame = NSRect(x: listWidth, y: bottom, width: side, height: height)
        columnRule.isHidden = preview.isHidden
        columnRule.frame = NSRect(x: listWidth - 1, y: bottom, width: 1, height: height)
        panel.invalidateShadow()
    }

    func numberOfRows(in tableView: NSTableView) -> Int { entries.count }

    func tableView(_ tableView: NSTableView, heightOfRow row: Int) -> CGFloat {
        switch entries[row] {
        case .group: return 31
        case .item: return Self.resultHeight
        }
    }

    func tableView(_ tableView: NSTableView, shouldSelectRow row: Int) -> Bool {
        if case .item = entries[row] { return true }
        return false
    }

    func tableView(_ tableView: NSTableView, rowViewForRow row: Int) -> NSTableRowView? {
        SpotlightRow()
    }

    func tableView(_ tableView: NSTableView, viewFor column: NSTableColumn?, row index: Int) -> NSView? {
        guard entries.indices.contains(index), let column else { return nil }
        switch entries[index] {
        case .group(let text):
            let header = tableView.makeView(withIdentifier: SpotlightGroupHeader.reuseIdentifier, owner: self) as? SpotlightGroupHeader
                ?? SpotlightGroupHeader(frame: .zero)
            header.configure(text)
            return header
        case .item(let result):
            let cell = tableView.makeView(withIdentifier: column.identifier, owner: self) as? SpotlightCell
                ?? SpotlightCell(frame: .zero)
            cell.identifier = column.identifier
            cell.configure(rows[result])
            return cell
        }
    }
}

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
        if modifiers == .command, let editor = firstResponder as? NSTextView {
            switch event.charactersIgnoringModifiers?.lowercased() {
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

@MainActor
final class VernierSpotlight: NSObject, NSTextFieldDelegate, NSWindowDelegate, NSTableViewDataSource, NSTableViewDelegate {
    let panel = SpotlightWindow(contentRect: .zero, styleMask: [.borderless, .nonactivatingPanel],
                                backing: .buffered, defer: false)
    let input = NSTextField()
    let tabs = NSSegmentedControl()
    private static let prefixes = ["", "#", "@", "/", ">"]
    private var selectedTab = 0
    private let dragArea = SpotlightDragArea()
    private var topLeft: NSPoint?
    private let glass = NSVisualEffectView()
    private let lens = NSImageView()
    private let scroll = NSScrollView()
    private let table = NSTableView()
    private let divider = NSBox()
    private let notice = NSTextField(labelWithString: "")
    private let spinner = NSProgressIndicator()
    private var text = SpotlightText(VernierL10n.currentLocale())
    private var source: SpotlightSource?
    private var bounds = NSRect.zero
    private var request: Task<Void, Never>?
    private var timeout: Task<Void, Never>?
    private var token: String?
    private var dismissing = false
    private var selecting = false
    private(set) var rows: [SpotlightItem] = []
    private(set) var currentIndex = -1
    static let barHeight: CGFloat = 98
    static let rowHeight: CGFloat = 42

    override init() {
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
        glass.material = .popover
        glass.state = .active
        glass.wantsLayer = true
        glass.layer?.cornerRadius = 18
        glass.layer?.cornerCurve = .continuous
        glass.layer?.masksToBounds = true
        panel.contentView = glass
        lens.image = makeMenuSymbol("magnifyingglass", pointSize: 24, weight: .regular)
        lens.contentTintColor = .secondaryLabelColor
        input.isBordered = false
        input.drawsBackground = false
        input.focusRingType = .none
        input.usesSingleLineMode = true
        input.lineBreakMode = .byTruncatingTail
        input.font = .systemFont(ofSize: 24, weight: .regular)
        input.delegate = self
        panel.initialFirstResponder = input
        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.isDisplayedWhenStopped = false
        divider.boxType = .separator
        notice.textColor = .secondaryLabelColor
        notice.lineBreakMode = .byTruncatingTail
        configureList()
        tabs.segmentCount = Self.prefixes.count
        tabs.trackingMode = .selectOne
        tabs.segmentStyle = .rounded
        tabs.segmentDistribution = .fillProportionally
        tabs.controlSize = .small
        tabs.target = self
        tabs.action = #selector(changeTab)
        dragArea.movePanel = { [weak self] point, screen in
            self?.movePanel(to: point, screen: screen)
        }
        for view in [lens, dragArea, input, spinner, tabs, divider, notice, scroll] as [NSView] {
            glass.addSubview(view)
        }
    }

    private func configureList() {
        scroll.drawsBackground = false
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        table.headerView = nil
        table.backgroundColor = .clear
        table.rowHeight = Self.rowHeight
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
        panel.makeKeyAndOrderFront(nil)
        panel.makeFirstResponder(input)
    }

    func prepare(source: SpotlightSource?, screen: NSRect) {
        invalidate()
        self.source = source
        bounds = screen
        text = SpotlightText(VernierL10n.currentLocale())
        let title = [text.placeholder, source?.projectName].compactMap { $0 }.joined(separator: " · ")
        input.placeholderString = title
        input.setAccessibilityLabel(title)
        input.stringValue = ""
        for (index, label) in text.tabs.enumerated() {
            tabs.setLabel(label, forSegment: index)
        }
        selectedTab = 0
        update("")
    }

    func dismiss() {
        guard !dismissing else { return }
        dismissing = true
        defer { dismissing = false }
        invalidate()
        source = nil
        input.stringValue = ""
        display([])
        if panel.isVisible { panel.orderOut(nil) }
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
            let status = items.isEmpty ? (failed ? self.text.unavailable : self.text.empty)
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
        default: return false
        }
        return true
    }

    func move(_ step: Int) {
        guard !rows.isEmpty else { return }
        currentIndex = (currentIndex + step + rows.count) % rows.count
        table.selectRowIndexes(IndexSet(integer: currentIndex), byExtendingSelection: false)
        table.scrollRowToVisible(currentIndex)
    }

    @objc private func clickResult() {
        choose(table.clickedRow)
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

    static func frame(in screen: NSRect, count: Int, notice: Bool, topLeft: NSPoint? = nil) -> NSRect {
        let width = min(screen.width, min(640, max(1, screen.width - 32)))
        let list = count == 0 ? 0 : min(CGFloat(count), 7) * rowHeight + 16
        let height = min(screen.height, barHeight + list + (notice ? 36 : 0))
        let x = topLeft?.x ?? (screen.midX - width / 2)
        let top = topLeft?.y ?? (screen.maxY - min(170, screen.height * 0.21))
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
        rows = results
        currentIndex = results.isEmpty ? -1 : 0
        notice.stringValue = message
        layoutPanel()
        table.reloadData()
        if !rows.isEmpty { move(0) }
    }

    private func layoutPanel() {
        guard !bounds.isEmpty else { return }
        let message = notice.stringValue
        let rect = Self.frame(in: bounds, count: rows.count, notice: !message.isEmpty, topLeft: topLeft)
        if topLeft != nil { topLeft = NSPoint(x: rect.minX, y: rect.maxY) }
        panel.setFrame(rect, display: true)
        let w = rect.width, y = rect.height - Self.barHeight
        dragArea.frame = NSRect(x: 0, y: y + 38, width: w, height: 60)
        lens.frame = NSRect(x: 19, y: y + 54, width: 28, height: 28)
        input.frame = NSRect(x: 57, y: y + 52, width: w - 98, height: 32)
        spinner.frame = NSRect(x: w - 32, y: y + 60, width: 16, height: 16)
        tabs.frame = NSRect(x: 18, y: y + 10, width: w - 36, height: 24)
        divider.isHidden = rows.isEmpty && message.isEmpty
        divider.frame = NSRect(x: 0, y: y, width: w, height: 1)
        notice.isHidden = message.isEmpty
        notice.frame = NSRect(x: 21, y: 10, width: w - 42, height: 18)
        let footer: CGFloat = message.isEmpty ? 0 : 36
        scroll.frame = NSRect(x: 8, y: footer + 8, width: w - 16, height: max(0, y - footer - 16))
        scroll.isHidden = rows.isEmpty
        table.tableColumns.first?.width = scroll.contentSize.width
        panel.invalidateShadow()
    }

    func numberOfRows(in tableView: NSTableView) -> Int { rows.count }

    func tableView(_ tableView: NSTableView, rowViewForRow row: Int) -> NSTableRowView? {
        SpotlightRow()
    }

    func tableView(_ tableView: NSTableView, viewFor column: NSTableColumn?, row index: Int) -> NSView? {
        guard rows.indices.contains(index), let column else { return nil }
        let cell = tableView.makeView(withIdentifier: column.identifier, owner: self) as? SpotlightCell ?? SpotlightCell()
        cell.identifier = column.identifier
        cell.configure(rows[index])
        return cell
    }
}

private final class SpotlightRow: NSTableRowView {
    override var interiorBackgroundStyle: NSView.BackgroundStyle { .normal }

    override func drawSelection(in dirtyRect: NSRect) {
        NSColor.controlAccentColor.withAlphaComponent(0.17).setFill()
        NSBezierPath(roundedRect: bounds.insetBy(dx: 1, dy: 1), xRadius: 9, yRadius: 9).fill()
    }
}

private final class SpotlightCell: NSTableCellView {
    private let symbol = NSImageView()
    private let title = NSTextField(labelWithString: "")
    private let detail = NSTextField(labelWithString: "")

    init() {
        super.init(frame: .zero)
        symbol.contentTintColor = .secondaryLabelColor
        title.font = .systemFont(ofSize: 15, weight: .medium)
        detail.font = .systemFont(ofSize: 12)
        detail.textColor = .secondaryLabelColor
        title.lineBreakMode = .byTruncatingTail
        detail.lineBreakMode = .byTruncatingMiddle
        title.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)
        detail.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        for view in [symbol, title, detail] as [NSView] {
            view.translatesAutoresizingMaskIntoConstraints = false
            addSubview(view)
        }
        NSLayoutConstraint.activate([
            symbol.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 12),
            symbol.widthAnchor.constraint(equalToConstant: 22),
            symbol.centerYAnchor.constraint(equalTo: centerYAnchor),
            title.leadingAnchor.constraint(equalTo: symbol.trailingAnchor, constant: 16),
            title.centerYAnchor.constraint(equalTo: centerYAnchor),
            detail.leadingAnchor.constraint(greaterThanOrEqualTo: title.trailingAnchor, constant: 12),
            detail.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -12),
            detail.widthAnchor.constraint(lessThanOrEqualTo: widthAnchor, multiplier: 0.36),
            detail.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) { nil }

    func configure(_ item: SpotlightItem) {
        symbol.image = makeMenuSymbol(item.symbol, pointSize: 16)
        title.stringValue = item.title
        detail.stringValue = item.detail
    }
}

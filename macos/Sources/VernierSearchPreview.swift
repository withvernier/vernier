import AppKit

@MainActor
private func label(_ size: CGFloat, _ weight: NSFont.Weight = .regular, secondary: Bool = false) -> NSTextField {
    let field = NSTextField(labelWithString: "")
    field.font = .systemFont(ofSize: size, weight: weight)
    field.textColor = secondary ? .secondaryLabelColor : .labelColor
    field.lineBreakMode = .byTruncatingTail
    return field
}

/// Only the panel samples the windows beneath it. Keep text and controls opaque.
final class SearchBackdrop: NSVisualEffectView {
    private let tint = NSBox()

    init() {
        super.init(frame: .zero)
        blendingMode = .behindWindow
        material = .sidebar
        state = .active
        wantsLayer = true
        layer?.cornerRadius = 18
        layer?.cornerCurve = .continuous
        layer?.masksToBounds = true
        tint.boxType = .custom
        tint.borderWidth = 0
        tint.frame = bounds
        tint.autoresizingMask = [.width, .height]
        addSubview(tint)
        NSWorkspace.shared.notificationCenter.addObserver(
            self, selector: #selector(refreshContrast),
            name: NSWorkspace.accessibilityDisplayOptionsDidChangeNotification, object: nil
        )
        refreshContrast()
    }

    required init?(coder: NSCoder) { nil }

    @objc private func refreshContrast() {
        let workspace = NSWorkspace.shared
        setContrast(opaque: workspace.accessibilityDisplayShouldReduceTransparency,
                    highContrast: workspace.accessibilityDisplayShouldIncreaseContrast)
    }

    func setContrast(opaque: Bool, highContrast: Bool) {
        let opacity: CGFloat = opaque ? 1 : (highContrast ? 0.65 : 0.12)
        tint.fillColor = NSColor.windowBackgroundColor.withAlphaComponent(opacity)
    }
}

final class SearchFilters: NSControl {
    private var buttons: [NSButton] = []
    var segmentCount: Int { buttons.count }
    var selectedSegment = 0 { didSet { updateSelection() } }

    func configure(_ labels: [String]) {
        buttons.forEach { $0.removeFromSuperview() }
        buttons = labels.enumerated().map { index, text in
            let button = NSButton(title: text, target: self, action: #selector(selectFilter(_:)))
            button.tag = index
            button.isBordered = false
            button.focusRingType = .none
            button.font = .systemFont(ofSize: 12, weight: .medium)
            button.wantsLayer = true
            button.layer?.cornerRadius = 7
            addSubview(button)
            return button
        }
        updateSelection()
        needsLayout = true
    }

    override func layout() {
        super.layout()
        let widths = buttons.map { ceil($0.intrinsicContentSize.width) + 20 }
        let scale = min(1, bounds.width / max(1, widths.reduce(0,+) + CGFloat(widths.count - 1) * 4))
        var x: CGFloat = 0
        for (button, width) in zip(buttons, widths) {
            button.frame = NSRect(x: x, y: 0, width: floor(width * scale), height: bounds.height)
            x = button.frame.maxX + 4 * scale
        }
    }

    @objc private func selectFilter(_ sender: NSButton) {
        selectedSegment = sender.tag
        sendAction(action, to: target)
    }

    override func viewDidChangeEffectiveAppearance() {
        super.viewDidChangeEffectiveAppearance()
        updateSelection()
    }

    private func updateSelection() {
        for button in buttons {
            let active = button.tag == selectedSegment
            effectiveAppearance.performAsCurrentDrawingAppearance {
                button.layer?.backgroundColor = active ? NSColor.labelColor.cgColor : nil
            }
            button.contentTintColor = active ? .windowBackgroundColor : .secondaryLabelColor
            button.setAccessibilityValue(active ? 1 : 0)
        }
    }
}

final class SearchPreview: NSView {
    private let edge = NSBox()
    private let kind = label(11, .medium, secondary: true)
    private let action = label(11, .regular, secondary: true)
    private let shortcut = label(11, .medium, secondary: true)
    private let scroll = NSScrollView()
    private let content = NSTextField(wrappingLabelWithString: "")
    private let body = NSView()
    private let line = NSBox()
    private(set) var item: SpotlightItem?

    override init(frame: NSRect) {
        super.init(frame: frame)
        edge.boxType = .separator
        line.boxType = .separator
        scroll.drawsBackground = false
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.documentView = body
        body.addSubview(content)
        content.maximumNumberOfLines = 0
        content.lineBreakMode = .byWordWrapping
        for view in [edge, kind, scroll, line, action, shortcut] as [NSView] { addSubview(view) }
    }

    required init?(coder: NSCoder) { nil }

    override func draw(_ dirtyRect: NSRect) {
        NSColor.labelColor.withAlphaComponent(0.025).setFill()
        dirtyRect.fill()
    }

    func show(_ item: SpotlightItem?) {
        self.item = item
        kind.stringValue = [item?.kindLabel, item?.status].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: "   ·   ")
        kind.textColor = item?.stale == true ? .systemOrange : .secondaryLabelColor
        action.stringValue = item?.action.map { "↵   " + $0 } ?? ""
        shortcut.stringValue = item?.shortcut ?? ""
        let text = NSMutableAttributedString()
        func append(_ value: String?, _ font: NSFont, _ color: NSColor) {
            guard let value, !value.isEmpty else { return }
            let paragraph = NSMutableParagraphStyle()
            paragraph.lineSpacing = 2
            paragraph.paragraphSpacingBefore = text.length == 0 ? 0 : 9
            text.append(NSAttributedString(string: (text.length == 0 ? "" : "\n") + value, attributes: [
                .font: font, .foregroundColor: color, .paragraphStyle: paragraph,
            ]))
        }
        append(item?.title, .systemFont(ofSize: 15, weight: .semibold), .labelColor)
        append(item?.location, .monospacedSystemFont(ofSize: 11, weight: .regular), .secondaryLabelColor)
        if let item {
            let snippet = item.snippet?.isEmpty == false ? item.snippet : item.detail
            if snippet != item.location && snippet != item.status && snippet != item.title {
                let font = item.kind == "code" ? NSFont.monospacedSystemFont(ofSize: 12, weight: .regular) : .systemFont(ofSize: 13)
                append(snippet, font, .secondaryLabelColor)
            }
        }
        content.attributedStringValue = text
        needsLayout = true
        layoutSubtreeIfNeeded()
        body.scroll(NSPoint(x: 0, y: max(0, body.frame.height - scroll.contentSize.height)))
    }

    override func layout() {
        super.layout()
        let width = bounds.width, height = bounds.height
        guard width >= 100, height >= 90 else { return }
        edge.frame = NSRect(x: 0, y: 0, width: 1, height: height)
        kind.frame = NSRect(x: 16, y: height - 33, width: width - 32, height: 18)
        line.frame = NSRect(x: 0, y: 36, width: width, height: 1)
        action.frame = NSRect(x: 16, y: 10, width: width - 64, height: 16)
        shortcut.frame = NSRect(x: width - 36, y: 10, width: 28, height: 16)
        scroll.frame = NSRect(x: 16, y: 45, width: width - 32, height: max(0, height - 88))
        let w = max(1, scroll.contentSize.width)
        let h = ceil(content.cell?.cellSize(forBounds: NSRect(x: 0, y: 0, width: w, height: 100000)).height ?? 0)
        body.frame = NSRect(x: 0, y: 0, width: w, height: max(scroll.contentSize.height, h))
        content.frame = NSRect(x: 0, y: body.frame.height - h, width: w, height: h)
    }
}

final class SearchTable: NSTableView {
    var hover: ((Int) -> Void)?
    private var tracking: NSTrackingArea?
    override var acceptsFirstResponder: Bool { false }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let tracking { removeTrackingArea(tracking) }
        let area = NSTrackingArea(rect: .zero, options: [.mouseMoved, .inVisibleRect, .activeAlways], owner: self)
        addTrackingArea(area)
        tracking = area
    }

    override func mouseMoved(with event: NSEvent) {
        hover?(row(at: convert(event.locationInWindow, from: nil)))
    }
}

final class SpotlightRow: NSTableRowView {
    override var interiorBackgroundStyle: NSView.BackgroundStyle { .normal }

    // A single highlight layer follows the selected row across group boundaries.
    override func drawSelection(in dirtyRect: NSRect) {}
}

final class SpotlightCell: NSTableCellView {
    private let symbol = NSImageView()
    private let title = label(13)
    private let detail = label(11, .regular, secondary: true)
    private let shortcut = label(11, .medium, secondary: true)

    override init(frame: NSRect) {
        super.init(frame: frame)
        detail.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
        shortcut.alignment = .center
        shortcut.wantsLayer = true
        shortcut.layer?.cornerRadius = 5
        shortcut.layer?.borderWidth = 1
        for view in [symbol, title, detail, shortcut] as [NSView] { addSubview(view) }
    }

    required init?(coder: NSCoder) { nil }

    func configure(_ item: SpotlightItem) {
        symbol.image = makeMenuSymbol(item.symbol, pointSize: 14)
        symbol.contentTintColor = .secondaryLabelColor
        title.stringValue = item.title
        detail.stringValue = item.detail
        detail.textColor = item.stale == true ? .systemOrange : .secondaryLabelColor
        shortcut.stringValue = item.shortcut ?? ""
        shortcut.isHidden = shortcut.stringValue.isEmpty
        effectiveAppearance.performAsCurrentDrawingAppearance {
            shortcut.layer?.borderColor = NSColor.separatorColor.cgColor
        }
        toolTip = item.title
        needsLayout = true
    }

    override func layout() {
        super.layout()
        let mid = bounds.midY
        let textWidth = max(0, bounds.width - (shortcut.stringValue.isEmpty ? 48 : 80))
        symbol.frame = NSRect(x: 10, y: mid - 8, width: 16, height: 16)
        title.frame = NSRect(x: 36, y: mid - (detail.stringValue.isEmpty ? 9 : 1), width: textWidth, height: 18)
        detail.frame = NSRect(x: 36, y: mid - 17, width: textWidth, height: 16)
        shortcut.frame = NSRect(x: bounds.width - 32, y: mid - 9, width: 20, height: 18)
    }
}

struct SearchInstructions {
    let placeholder, clear, footer: String

    init(_ locale: String) {
        let labels: (String, String, String, String, String, String)
        switch locale {
        case "ru": labels = ("Поиск задач, документов, кода и команд…", "Очистить поиск", "навигация", "открыть", "фильтр", "закрыть")
        case "de": labels = ("Aufgaben, Dokumente, Code oder Befehle suchen…", "Suche leeren", "navigieren", "öffnen", "filtern", "schließen")
        case "es": labels = ("Buscar tareas, documentos, código o comandos…", "Limpiar búsqueda", "navegar", "abrir", "filtrar", "cerrar")
        case "fr": labels = ("Rechercher tâches, documents, code ou commandes…", "Effacer la recherche", "naviguer", "ouvrir", "filtrer", "fermer")
        case "ja": labels = ("タスク、ドキュメント、コード、コマンドを検索…", "検索をクリア", "移動", "開く", "絞り込み", "閉じる")
        case "ko": labels = ("작업, 문서, 코드 또는 명령 검색…", "검색 지우기", "이동", "열기", "필터", "닫기")
        case "zh-CN": labels = ("搜索任务、文档、代码或命令…", "清除搜索", "导航", "打开", "筛选", "关闭")
        case "pt-BR": labels = ("Buscar tarefas, documentos, código ou comandos…", "Limpar busca", "navegar", "abrir", "filtrar", "fechar")
        default: labels = ("Search tasks, docs, code, or commands…", "Clear search", "navigate", "open", "filter", "close")
        }
        placeholder = labels.0
        clear = labels.1
        footer = "↑ ↓  \(labels.2)     ·     ↵  \(labels.3)     ·     Tab  \(labels.4)     ·     Esc  \(labels.5)"
    }
}

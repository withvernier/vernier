import AppKit

/// Draw the key and its outline in the same appearance, including during a theme change.
final class SearchKeycap: NSView {
    static let height: CGFloat = 21
    private let glyph = NSTextField(labelWithString: "")
    var key: String {
        didSet { if oldValue != key { updateGlyph() } }
    }

    init(_ key: String) {
        self.key = key
        super.init(frame: .zero)
        glyph.alignment = .center
        glyph.textColor = .labelColor
        addSubview(glyph)
        updateGlyph()
    }

    required init?(coder: NSCoder) { nil }

    private func updateGlyph() {
        glyph.stringValue = key
        switch key {
        case "↩", "↑", "↓": glyph.font = .systemFont(ofSize: 14, weight: .medium)
        default: glyph.font = .monospacedSystemFont(ofSize: 11, weight: .medium)
        }
        invalidateIntrinsicContentSize()
        needsLayout = true
    }

    override var intrinsicContentSize: NSSize {
        NSSize(width: max(22, ceil(glyph.intrinsicContentSize.width) + 8), height: Self.height)
    }

    override func layout() {
        super.layout()
        let height = ceil(glyph.intrinsicContentSize.height)
        glyph.frame = NSRect(x: 0, y: floor((bounds.height - height) / 2), width: bounds.width, height: height)
    }

    override func draw(_ dirtyRect: NSRect) {
        let box = NSBezierPath(roundedRect: bounds.insetBy(dx: 0.5, dy: 0.5), xRadius: 5, yRadius: 5)
        let dark = effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        NSColor.white.withAlphaComponent(dark ? 0.12 : 0.52).setFill()
        box.fill()
        NSColor.labelColor.withAlphaComponent(0.16).setStroke()
        box.stroke()
    }

    override func viewDidChangeEffectiveAppearance() {
        super.viewDidChangeEffectiveAppearance()
        needsDisplay = true
    }
}

final class SearchHint: NSView {
    let keys: [SearchKeycap]
    let caption = NSTextField(labelWithString: "")
    var groupWidth: CGFloat { keys.reduce(0) { $0 + $1.intrinsicContentSize.width + 3 } + 4 }
    var idealWidth: CGFloat { groupWidth + ceil(caption.intrinsicContentSize.width) + 6 }

    init(_ symbols: [String]) {
        keys = symbols.map(SearchKeycap.init)
        super.init(frame: .zero)
        caption.font = .systemFont(ofSize: 12)
        caption.textColor = .secondaryLabelColor
        caption.lineBreakMode = .byTruncatingTail
        for key in keys { addSubview(key) }
        addSubview(caption)
    }

    required init?(coder: NSCoder) { nil }

    func setCaption(_ value: String) {
        caption.stringValue = value
        toolTip = (keys.map(\.key) + [value]).joined(separator: " ")
        needsLayout = true
    }

    override func layout() {
        super.layout()
        var x: CGFloat = 0
        for key in keys {
            let size = key.intrinsicContentSize
            key.frame = NSRect(x: x, y: floor((bounds.height - size.height) / 2), width: size.width, height: size.height)
            x = key.frame.maxX + 3
        }
        let h = ceil(caption.intrinsicContentSize.height)
        caption.frame = NSRect(x: groupWidth, y: floor((bounds.height - h) / 2),
                               width: max(0, bounds.width - groupWidth), height: h)
    }
}

final class SearchHints: NSView {
    let navigation = SearchHint(["↑", "↓"])
    let filters = SearchHint(["Tab", "⇧Tab"])
    let close = SearchHint(["Esc"])
    let action = SearchHint(["↩"])
    private var defaultAction = ""
    private var currentAction = ""

    override init(frame: NSRect) {
        super.init(frame: frame)
        for group in [navigation, filters, close, action] { addSubview(group) }
        action.caption.textColor = .labelColor
        action.caption.font = .systemFont(ofSize: 12, weight: .medium)
    }

    required init?(coder: NSCoder) { nil }

    func configure(_ labels: SearchInstructions) {
        navigation.setCaption(labels.navigate)
        filters.setCaption(labels.filter)
        close.setCaption(labels.close)
        defaultAction = labels.open
        update(nil)
    }

    func update(_ item: SpotlightItem?) {
        currentAction = item?.action ?? defaultAction
        action.setCaption(currentAction)
        action.isHidden = item == nil
        needsLayout = true
    }

    static func height(for width: CGFloat) -> CGFloat { width < 680 ? 68 : 44 }

    override func layout() {
        super.layout()
        let width = bounds.width
        let inset: CGFloat = width < 480 ? 10 : 16
        if action.caption.stringValue != currentAction { action.caption.stringValue = currentAction }
        if width < 680 {
            let first = min(floor(width / 2) - inset, max(navigation.idealWidth, close.idealWidth) + 18)
            for (i, hint) in [navigation, filters, close, action].enumerated() {
                let left = i.isMultiple(of: 2)
                let x = left ? inset : inset + first
                hint.frame = NSRect(x: x, y: i < 2 ? 34 : 5,
                                    width: max(0, left ? first - 6 : width - x - inset), height: 29)
            }
            if action.idealWidth > action.frame.width { action.caption.stringValue = defaultAction }
            return
        }
        var x = inset
        for hint in [navigation, filters, close] {
            hint.frame = NSRect(x: x, y: 0, width: hint.idealWidth, height: bounds.height)
            x = hint.frame.maxX + 22
        }
        let actionWidth = min(action.idealWidth, max(0, width - x - inset))
        action.frame = NSRect(x: width - inset - actionWidth, y: 0, width: actionWidth, height: bounds.height)
    }
}

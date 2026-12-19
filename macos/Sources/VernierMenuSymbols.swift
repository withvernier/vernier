import AppKit

// Keep the commands recognizable on older macOS symbol catalogs.
private let menuSymbolFallbacks = [
    "finder": "folder.fill",
    "point.3.filled.connected.trianglepath.dotted": "network",
    "macwindow.badge.plus": "plus.rectangle",
    "rectangle.on.rectangle.slash": "eye.slash"
]

@MainActor
func makeMenuSymbol(
    _ systemName: String, tint: NSColor? = nil,
    pointSize: CGFloat = 13, weight: NSFont.Weight = .medium
) -> NSImage? {
    let symbol = NSImage(systemSymbolName: systemName, accessibilityDescription: nil)
    guard let base = symbol ?? menuSymbolFallbacks[systemName].flatMap({
        NSImage(systemSymbolName: $0, accessibilityDescription: nil)
    }) else { return nil }
    var config = NSImage.SymbolConfiguration(pointSize: pointSize, weight: weight)
    if let tint {
        config = config.applying(NSImage.SymbolConfiguration(paletteColors: [tint]))
    }
    let image = base.withSymbolConfiguration(config) ?? base
    image.isTemplate = (tint == nil)
    return image
}

extension NSMenu {
    /// Keep the symbol with its command so rebuilding the menu in another
    /// locale never relies on the title or the position of an item.
    @MainActor
    @discardableResult
    func addCommand(_ title: String, symbol: String, action: Selector, key: String = "") -> NSMenuItem {
        let item = addItem(withTitle: title, action: action, keyEquivalent: key)
        item.image = makeMenuSymbol(symbol)
        return item
    }
}

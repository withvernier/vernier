import AppKit
import Foundation
@testable import VernierShell

@MainActor
private final class AppearanceFixture: SpotlightSource {
    let projectName = "ThemeFixture"
    var appearance: NSAppearance?

    init(appearance: NSAppearance? = nil) {
        self.appearance = appearance
    }

    func search(_ query: String, token: String) async -> SpotlightResults? {
        SpotlightResults(items: [], error: false)
    }

    func select(_ id: String, token: String) async -> Bool { false }
    func cancel(_ token: String) {}
    func reveal() {}
}

@main
struct SpotlightAppearanceTests {
    @MainActor
    static func main() throws {
        _ = NSApplication.shared
        let harness = TestHarness()
        harness.runMain("SearchFilters active/inactive attributedTitle contrast in aqua and darkAqua") {
            try testFilterContrastAcrossAppearances()
        }
        harness.runMain("SearchFilters live appearance and selection updates") {
            try testFilterLiveAppearanceAndSelectionUpdates()
        }
        harness.runMain("Spotlight panel syncs appearance with active WebView window, auxiliary sync, and lastThemeDark") {
            try testSpotlightAppearanceSyncAndFallback()
        }
        exit(harness.finish())
    }

    @MainActor
    private static func testFilterContrastAcrossAppearances() throws {
        let (defaults, suite) = makeIsolatedDefaults(prefix: "spotlight-contrast")
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = VernierSettingsStore(defaults: defaults)
        let ui = VernierSpotlight(settings: store)
        defer { ui.dismiss() }
        let screen = NSRect(x: 0, y: 0, width: 1200, height: 800)

        for name in [NSAppearance.Name.aqua, .darkAqua] {
            let appearance = try XCTUnwrap(NSAppearance(named: name))
            let source = AppearanceFixture(appearance: appearance)
            ui.prepare(source: source, screen: screen)
            ui.panel.contentView?.layoutSubtreeIfNeeded()
            try XCTAssertEqual(ui.panel.appearance?.name, name, "panel appearance")
            try verifyFilters(ui.tabs, selected: 0, appearance: name)
            try verifyRenderedActiveFilterContrast(appearance: name)
        }
    }

    @MainActor
    private static func testFilterLiveAppearanceAndSelectionUpdates() throws {
        let (defaults, suite) = makeIsolatedDefaults(prefix: "spotlight-live-filters")
        defer { defaults.removePersistentDomain(forName: suite) }
        let ui = VernierSpotlight(settings: VernierSettingsStore(defaults: defaults))
        defer { ui.dismiss() }

        let lightSource = AppearanceFixture(appearance: NSAppearance(named: .aqua))
        ui.prepare(source: lightSource, screen: NSRect(x: 0, y: 0, width: 1200, height: 800))
        ui.panel.contentView?.layoutSubtreeIfNeeded()
        try verifyFilters(ui.tabs, selected: 0, appearance: .aqua)

        ui.tabs.selectedSegment = 2
        try verifyFilters(ui.tabs, selected: 2, appearance: .aqua)

        VernierProjectWindowController.syncAuxiliaryPanelsAppearance(NSAppearance(named: .darkAqua), in: [ui.panel])
        try XCTAssertEqual(ui.panel.appearance?.name, .darkAqua)
        try verifyFilters(ui.tabs, selected: 2, appearance: .darkAqua)

        VernierProjectWindowController.syncAuxiliaryPanelsAppearance(NSAppearance(named: .aqua), in: [ui.panel])
        try XCTAssertEqual(ui.panel.appearance?.name, .aqua)
        try verifyFilters(ui.tabs, selected: 2, appearance: .aqua)
    }

    @MainActor
    private static func testSpotlightAppearanceSyncAndFallback() throws {
        let (defaults, suite) = makeIsolatedDefaults(prefix: "spotlight-sync")
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = VernierSettingsStore(defaults: defaults)
        let screen = NSRect(x: 0, y: 0, width: 1200, height: 800)

        try withTempDir(prefix: "vrn-spotlight-sync") { root in
            let repoDir = root.appendingPathComponent("demo-repo")
            try FileManager.default.createDirectory(at: repoDir, withIntermediateDirectories: true)

            let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
            defer { for item in registry.orderedControllers { registry.closeController(item) } }

            let controller = try XCTUnwrap(registry.openOrFocus(repoPath: repoDir.path))
            let bridge = VernierSpotlightBridge(controller: controller, registry: registry)
            let ui = VernierSpotlight(settings: store)
            defer { ui.dismiss() }

            // Active WebView window theme takes precedence over stored lastThemeDark.
            store.lastThemeDark = true
            VernierProjectWindowController.applyTheme(to: controller.window, dark: false)
            try XCTAssertEqual(bridge.appearance?.name, .aqua, "bridge light appearance")
            ui.prepare(source: bridge, screen: screen)
            try XCTAssertEqual(ui.panel.appearance?.name, .aqua, "panel matches active light window")

            store.lastThemeDark = false
            VernierProjectWindowController.applyTheme(to: controller.window, dark: true)
            try XCTAssertEqual(bridge.appearance?.name, .darkAqua, "bridge dark appearance")
            ui.prepare(source: bridge, screen: screen)
            try XCTAssertEqual(ui.panel.appearance?.name, .darkAqua, "panel matches active dark window")

            // syncAuxiliaryPanelsAppearance updates SpotlightWindow & MeetingRecorderWindow, not unrelated panels.
            let recorder = MeetingRecorderWindow(contentRect: .zero, styleMask: [.borderless], backing: .buffered, defer: false)
            let unrelated = NSPanel(contentRect: .zero, styleMask: [.titled], backing: .buffered, defer: false)
            unrelated.appearance = NSAppearance(named: .darkAqua)
            VernierProjectWindowController.syncAuxiliaryPanelsAppearance(
                NSAppearance(named: .aqua),
                in: [ui.panel, recorder, unrelated]
            )
            try XCTAssertEqual(ui.panel.appearance?.name, .aqua, "syncAuxiliaryPanelsAppearance -> aqua")
            try XCTAssertEqual(recorder.appearance?.name, .aqua, "recorder -> aqua")
            try XCTAssertEqual(unrelated.appearance?.name, .darkAqua, "unrelated panel untouched")

            // applyWindowTheme propagates appearance to open auxiliary panels including SpotlightWindow.
            let previousDark = VernierSettingsStore.shared.lastThemeDark
            let previousHex = VernierSettingsStore.shared.lastThemeBackgroundHex
            defer {
                VernierSettingsStore.shared.lastThemeDark = previousDark
                VernierSettingsStore.shared.lastThemeBackgroundHex = previousHex
            }
            controller.applyWindowTheme(dark: false)
            try XCTAssertEqual(controller.window.appearance?.name, .aqua)
            try XCTAssertEqual(VernierSettingsStore.shared.lastThemeDark, false)
            VernierProjectWindowController.syncAuxiliaryPanelsAppearance(controller.window.appearance, in: [ui.panel])
            try XCTAssertEqual(ui.panel.appearance?.name, .aqua)

            // Once active window closes or is absent, fallback uses VernierSettingsStore.lastThemeDark.
            registry.closeController(controller)
            try XCTAssertNil(bridge.appearance, "closed window yields nil bridge appearance")

            store.lastThemeDark = false
            ui.prepare(source: bridge, screen: screen)
            try XCTAssertEqual(ui.panel.appearance?.name, .aqua, "closed window falls back to lastThemeDark=false")

            store.lastThemeDark = true
            ui.prepare(source: nil, screen: screen)
            try XCTAssertEqual(ui.panel.appearance?.name, .darkAqua, "nil source falls back to lastThemeDark=true")

            store.lastThemeDark = false
            ui.prepare(source: nil, screen: screen)
            try XCTAssertEqual(ui.panel.appearance?.name, .aqua, "nil source falls back to lastThemeDark=false")

            store.lastThemeDark = nil
            ui.prepare(source: nil, screen: screen)
            try XCTAssertNil(ui.panel.appearance, "nil source and nil lastThemeDark follow system appearance")
        }
    }

    @MainActor
    private static func verifyFilters(
        _ filters: SearchFilters,
        selected: Int,
        appearance: NSAppearance.Name
    ) throws {
        try XCTAssertTrue(filters.buttons.count == 5, "expected 5 filter buttons")
        let backdrop = appearance == .darkAqua
            ? NSColor(srgbRed: 0.14, green: 0.14, blue: 0.16, alpha: 1)
            : NSColor(srgbRed: 0.94, green: 0.94, blue: 0.95, alpha: 1)

        try XCTAssertEqual(
            filters.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]),
            appearance,
            "filters effectiveAppearance polarity"
        )
        var expectedSecondary: NSColor?
        filters.effectiveAppearance.performAsCurrentDrawingAppearance {
            expectedSecondary = NSColor.secondaryLabelColor.usingColorSpace(.sRGB)
        }
        let secondaryRef = try XCTUnwrap(expectedSecondary)
        let backdropLum = try relativeLuminance(of: backdrop)

        for (index, button) in filters.buttons.enumerated() {
            try XCTAssertNil(button.contentTintColor, "borderless filter must not rely on contentTintColor")
            let attr = button.attributedTitle
            try XCTAssertTrue(attr.length > 0 && attr.string == button.title, "attributedTitle matches button title")
            let fg = try XCTUnwrap(
                attr.attribute(.foregroundColor, at: 0, effectiveRange: nil) as? NSColor,
                "explicit .foregroundColor required"
            )
            let fgSRGB = try srgbColor(fg)
            if index == selected {
                let bgCG = try XCTUnwrap(button.layer?.backgroundColor, "active filter must have background")
                let bgColor = try XCTUnwrap(NSColor(cgColor: bgCG))
                let bgComposite = try composite(bgColor, over: backdrop)
                let bgLum = try relativeLuminance(of: bgComposite)
                let fgLum = try relativeLuminance(of: try composite(fgSRGB, over: bgComposite))
                let ratio = contrastRatio(fgLum, bgLum)
                try XCTAssertTrue(ratio >= 4.5, "active filter contrast in \(appearance.rawValue) was \(ratio)")
                if appearance == .darkAqua {
                    try XCTAssertTrue(bgLum > 0.5 && fgLum < 0.15, "darkAqua active pill must be dark text on light pill")
                } else {
                    try XCTAssertTrue(bgLum < 0.15 && fgLum > 0.5, "aqua active pill must be light text on dark pill")
                }
            } else {
                try XCTAssertNil(button.layer?.backgroundColor, "inactive filter must not have pill background")
                let diff = abs(fgSRGB.redComponent - secondaryRef.redComponent)
                    + abs(fgSRGB.greenComponent - secondaryRef.greenComponent)
                    + abs(fgSRGB.blueComponent - secondaryRef.blueComponent)
                    + abs(fgSRGB.alphaComponent - secondaryRef.alphaComponent)
                try XCTAssertTrue(diff < 0.02, "inactive foreground should match secondaryLabelColor in \(appearance.rawValue)")
                let inactiveLum = try relativeLuminance(of: try composite(fgSRGB, over: backdrop))
                let ratio = contrastRatio(inactiveLum, backdropLum)
                try XCTAssertTrue(ratio >= 2.5, "inactive filter contrast in \(appearance.rawValue) was \(ratio)")
            }
        }
    }

    @MainActor
    private static func verifyRenderedActiveFilterContrast(appearance: NSAppearance.Name) throws {
        let host = NSView(frame: NSRect(x: 0, y: 0, width: 320, height: 40))
        host.appearance = NSAppearance(named: appearance)
        host.wantsLayer = true
        host.layer?.backgroundColor = (appearance == .darkAqua
            ? NSColor(srgbRed: 0.14, green: 0.14, blue: 0.16, alpha: 1)
            : NSColor(srgbRed: 0.94, green: 0.94, blue: 0.95, alpha: 1)).cgColor

        let filters = SearchFilters(frame: NSRect(x: 10, y: 7, width: 300, height: 26))
        host.addSubview(filters)
        filters.configure(["Все", "Задачи", "Документы", "Код", "Команды"])
        host.layoutSubtreeIfNeeded()

        let active = try XCTUnwrap(filters.buttons.first)
        let rect = active.convert(active.bounds, to: host)
        let bitmap = try XCTUnwrap(host.bitmapImageRepForCachingDisplay(in: host.bounds))
        host.cacheDisplay(in: host.bounds, to: bitmap)

        func pixelBrightness(at point: CGPoint) throws -> CGFloat {
            let x = max(0, min(bitmap.pixelsWide - 1, Int(point.x * CGFloat(bitmap.pixelsWide) / host.bounds.width)))
            let y = max(0, min(bitmap.pixelsHigh - 1, Int((host.bounds.height - point.y) * CGFloat(bitmap.pixelsHigh) / host.bounds.height)))
            let sample = try XCTUnwrap(bitmap.colorAt(x: x, y: y)?.usingColorSpace(.sRGB))
            return sample.brightnessComponent
        }

        let pillBg = try pixelBrightness(at: CGPoint(x: rect.minX + 3, y: rect.midY))
        var maxDelta: CGFloat = 0
        var x = rect.minX + 4
        while x <= rect.maxX - 4 {
            var y = rect.midY - 6
            while y <= rect.midY + 6 {
                maxDelta = max(maxDelta, abs(try pixelBrightness(at: CGPoint(x: x, y: y)) - pillBg))
                y += 1
            }
            x += 1
        }
        try XCTAssertTrue(
            maxDelta > 0.35,
            "rendered active filter text in \(appearance.rawValue) has insufficient pixel contrast (delta=\(maxDelta))"
        )
    }

    private static func srgbColor(_ color: NSColor) throws -> NSColor {
        try XCTUnwrap(color.usingColorSpace(.sRGB), "color must convert to sRGB")
    }

    private static func composite(_ fg: NSColor, over bg: NSColor) throws -> NSColor {
        let f = try srgbColor(fg)
        let b = try srgbColor(bg)
        let a = f.alphaComponent
        return NSColor(
            srgbRed: f.redComponent * a + b.redComponent * (1 - a),
            green: f.greenComponent * a + b.greenComponent * (1 - a),
            blue: f.blueComponent * a + b.blueComponent * (1 - a),
            alpha: 1
        )
    }

    private static func linearChannel(_ value: CGFloat) -> Double {
        let c = Double(value)
        return c <= 0.03928 ? c / 12.92 : pow((c + 0.055) / 1.055, 2.4)
    }

    private static func relativeLuminance(of color: NSColor) throws -> Double {
        let s = try srgbColor(color)
        return 0.2126 * linearChannel(s.redComponent)
            + 0.7152 * linearChannel(s.greenComponent)
            + 0.0722 * linearChannel(s.blueComponent)
    }

    private static func contrastRatio(_ first: Double, _ second: Double) -> Double {
        (max(first, second) + 0.05) / (min(first, second) + 0.05)
    }
}

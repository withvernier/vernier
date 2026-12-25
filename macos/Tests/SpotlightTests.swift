import AppKit
import WebKit
@testable import VernierShell

@MainActor
private final class Fixture: SpotlightSource {
    let projectName = "Sample"
    var appearance: NSAppearance?
    var queries: [String] = []
    var requested: [String] = []
    var cancelled: [String] = []
    var selections: [String] = []
    var reveals = 0
    var deferred: CheckedContinuation<SpotlightResults?, Never>?

    func search(_ query: String, token: String) async -> SpotlightResults? {
        requested.append(token)
        queries.append(query)
        if query == "old" { return await withCheckedContinuation { deferred = $0 } }
        if query == "offline" { return nil }
        return SpotlightResults(items: [
            SpotlightItem(id: "1", title: query.isEmpty ? "Suggestions" : query, detail: "", kind: "task", action: "Открыть задачу"),
            SpotlightItem(id: "2", title: "Documentation", detail: "README", kind: "doc", action: "Открыть документ"),
        ], error: false)
    }

    func select(_ id: String, token: String) async -> Bool {
        guard token == requested.last else { return false }
        selections.append(id)
        return true
    }

    func cancel(_ token: String) { cancelled.append(token) }
    func reveal() { reveals += 1 }
}

@main
struct SpotlightTests {
    @MainActor
    static func main() async throws {
        _ = NSApplication.shared
        let source = Fixture()
        let ui = VernierSpotlight()
        let screen = NSRect(x: -910, y: 120, width: 900, height: 685)
        ui.prepare(source: source, screen: screen)
        try XCTAssertTrue(ui.panel.styleMask.contains(.nonactivatingPanel))
        try XCTAssertTrue(!ui.panel.canBecomeMain && ui.panel.canBecomeKey)
        try XCTAssertTrue(ui.panel.collectionBehavior.contains(.fullScreenAuxiliary))
        try XCTAssertTrue(ui.input.accessibilityLabel()?.contains("Sample") == true)
        try XCTAssertTrue(ui.panel.frame == VernierSpotlight.frame(in: screen))
        let top = ui.panel.frame.maxY
        let small = NSRect(x: 0, y: 0, width: 420, height: 290)
        try XCTAssertTrue(small.contains(VernierSpotlight.frame(in: small)))
        ui.update("   ")
        try XCTAssertTrue(ui.rows.isEmpty && source.requested.isEmpty)
        ui.update("ignored")
        ui.update("old")
        try await waitFor { source.deferred != nil }
        try XCTAssertTrue(source.requested.count == 1)
        ui.update("latest")
        try await waitFor { !ui.rows.isEmpty }
        source.deferred?.resume(returning: SpotlightResults(items: [], error: false))
        await Task.yield()
        try XCTAssertTrue(source.cancelled == [source.requested[0]])
        try XCTAssertTrue(ui.rows.first?.title == "latest" && ui.currentIndex == 0)
        try XCTAssertTrue(ui.panel.frame.maxY == top && ui.panel.frame.height > VernierSpotlight.barHeight)
        try XCTAssertTrue(!ui.panel.isVisible && source.reveals == 0)
        let editor = NSTextView()
        func key(_ command: Selector) throws {
            try XCTAssertTrue(ui.control(ui.input, textView: editor, doCommandBy: command))
        }
        try key(#selector(NSResponder.moveUp(_:)))
        try XCTAssertTrue(ui.currentIndex == 1)
        try key(#selector(NSResponder.moveDown(_:)))
        try XCTAssertTrue(ui.currentIndex == 0)
        try key(#selector(NSResponder.moveDown(_:)))
        try key(#selector(NSResponder.insertNewline(_:)))
        try key(#selector(NSResponder.insertNewline(_:)))
        try await waitFor { source.reveals == 1 }
        try XCTAssertTrue(source.selections == ["2"] && ui.rows.isEmpty)
        ui.prepare(source: source, screen: screen)
        ui.update("latest")
        try await waitFor { !ui.rows.isEmpty }
        try key(#selector(NSResponder.cancelOperation(_:)))
        try XCTAssertTrue(ui.rows.isEmpty && ui.input.stringValue.isEmpty && source.reveals == 1)
        try XCTAssertTrue(source.cancelled.last == source.requested.last)
        ui.prepare(source: source, screen: screen)
        ui.update("offline")
        try await waitFor { source.queries.last == "offline" && ui.panel.frame.height > VernierSpotlight.barHeight }
        try XCTAssertTrue(ui.rows.isEmpty)
        ui.update("")
        try XCTAssertTrue(ui.panel.frame == VernierSpotlight.frame(in: screen))
        ui.dismiss()
        print("PASS Spotlight stable frame, placement, stale answers, keyboard, single selection and cancellation")
        try await testPreviewAndKeyboard()
        try await testPages()
        try await testSuggestionsAndDragging()
        try testWindowIdentity()
        try await testScript()
        try testBackdrop()
        try testMotion()
        try await testSearchDeparture()
        try await testSearchAlignment()
        try await testRedoAppearanceAndCleanup()
        try testNativeMenu()
    }

    @MainActor
    private static func testBackdrop() throws {
        let ui = VernierSpotlight()
        let screen = NSRect(x: 0, y: 0, width: 1440, height: 900)
        ui.prepare(source: nil, screen: screen)
        defer { ui.dismiss() }
        guard let glass = ui.panel.contentView as? SearchBackdrop,
              let tint = glass.subviews.first(where: { ($0 as? NSBox)?.boxType == .custom }) as? NSBox else {
            throw TestFailure(message: "Missing search material")
        }
        try XCTAssertTrue(glass.blendingMode == .behindWindow && glass.material == .hudWindow && glass.state == .active)
        try XCTAssertTrue(!ui.panel.isOpaque && ui.panel.alphaValue == 1 && glass.layer?.masksToBounds != true)
        let mask = try XCTUnwrap(glass.maskImage)
        try XCTAssertTrue(mask.resizingMode == .stretch && mask.capInsets.top == SearchBackdrop.cornerRadius)
        try XCTAssertTrue(tint.frame == glass.bounds && tint.borderWidth == 1 && tint.cornerRadius == SearchBackdrop.cornerRadius && glass.bounds.width < screen.width)
        glass.setContrast(opaque: false, highContrast: false)
        let normal = tint.fillColor.alphaComponent; try XCTAssertTrue(normal > 0 && normal < 1)
        glass.setContrast(opaque: false, highContrast: true)
        let high = tint.fillColor.alphaComponent
        try XCTAssertTrue(high > normal && high < 1)
        glass.setContrast(opaque: true, highContrast: false)
        try XCTAssertTrue(tint.fillColor.alphaComponent == 1)
        for appearance in [NSAppearance.Name.aqua, .darkAqua] {
            ui.panel.appearance = NSAppearance(named: appearance)
            glass.viewDidChangeEffectiveAppearance()
            try XCTAssertTrue(tint.borderColor.alphaComponent > 0)
        }
        print("PASS Window-only blur and contrast preferences with opaque controls")
    }

    @MainActor
    private static func testMotion() throws {
        let ui = VernierSpotlight()
        let panel = ui.panel
        let table = NSTableView(frame: NSRect(x: 0, y: 0, width: 420, height: 360))
        table.wantsLayer = true
        let first = CGRect(x: 0, y: 0, width: 400, height: 36)
        let next = CGRect(x: 0, y: 36, width: 400, height: 50)
        let last = CGRect(x: 0, y: 300, width: 400, height: 50)
        let normal = VernierSearchMotion(reduceMotion: { false })
        let reduced = VernierSearchMotion(reduceMotion: { true })
        normal.present(panel)
        let arrival = panel.contentView?.layer?.animation(forKey: "search.arrival") as? CAAnimationGroup
        try XCTAssertTrue(arrival?.animations?.count == 2 && arrival?.duration ?? 0 > 0)
        normal.highlight(first, in: table)
        try XCTAssertTrue(!normal.isMoving)
        normal.highlight(next, in: table)
        try XCTAssertTrue(normal.isMoving && normal.selectionFrame == next.insetBy(dx: 1, dy: 1))
        normal.highlight(last, in: table)
        try XCTAssertTrue(!normal.isMoving && normal.selectionFrame == last.insetBy(dx: 1, dy: 1))
        normal.changePreview(ui.preview)
        try XCTAssertTrue(ui.preview.details.layer?.animation(forKey: "search.detail") != nil)
        normal.reset(ui.preview)
        normal.close(panel, selecting: false)
        try XCTAssertTrue(panel.animationBehavior == .none && !panel.isVisible && normal.outgoing == nil)
        try XCTAssertTrue(ui.preview.details.layer?.animation(forKey: "search.detail") == nil)
        normal.present(panel)
        normal.close(panel, selecting: true)
        try XCTAssertTrue(panel.animationBehavior == .none)
        reduced.present(panel)
        try XCTAssertTrue(panel.contentView?.layer?.animation(forKey: "search.arrival") == nil)
        reduced.highlight(first, in: table)
        reduced.highlight(next, in: table)
        try XCTAssertTrue(!reduced.isMoving && reduced.selectionFrame == next.insetBy(dx: 1, dy: 1))
        reduced.changePreview(ui.preview)
        try XCTAssertTrue(ui.preview.details.layer?.animation(forKey: "search.detail") == nil)
        reduced.close(panel, selecting: false)
        try XCTAssertTrue(panel.animationBehavior == .none)
        print("PASS Motion timings, immediate target, long jumps, cancellation and Reduce Motion")
    }

    @MainActor
    private static func testSearchDeparture() async throws {
        guard let screen = NSScreen.main else { return }
        let ui = VernierSpotlight()
        let panel = ui.panel
        ui.prepare(source: nil, screen: screen.visibleFrame)
        let original = panel.contentView
        let motion = VernierSearchMotion(reduceMotion: { false })
        var cleanups = 0
        panel.orderFront(nil)
        motion.close(panel, selecting: false) { cleanups += 1 }
        guard let exit = motion.outgoing,
              let fade = exit.contentView?.layer?.animation(forKey: "search.departure") as? CAAnimationGroup else {
            throw TestFailure(message: "Missing departure animation")
        }
        try XCTAssertTrue(!panel.isVisible && exit.isVisible && exit.ignoresMouseEvents && !exit.isKeyWindow)
        try XCTAssertTrue(exit.contentView === original && fade.duration > 0 && fade.duration < 0.2)
        try XCTAssertTrue(fade.animations?.count == 2 && cleanups == 0)
        motion.present(panel)
        panel.orderFront(nil)
        try XCTAssertTrue(!exit.isVisible && panel.contentView === original && motion.outgoing == nil)
        try await Task.sleep(for: .milliseconds(260))
        try XCTAssertTrue(panel.isVisible && cleanups == 0 && panel.contentView?.layer?.opacity == 1)
        motion.close(panel, selecting: false) { cleanups += 1 }
        try await waitFor { cleanups == 1 }
        try XCTAssertTrue(!panel.isVisible && motion.outgoing == nil && panel.contentView === original)
        for selecting in [false, true] {
            let instant = VernierSearchMotion(reduceMotion: { !selecting })
            panel.orderFront(nil)
            instant.close(panel, selecting: selecting) { cleanups += 1 }
            try XCTAssertTrue(!panel.isVisible && instant.outgoing == nil)
        }
        try XCTAssertTrue(cleanups == 3)
        print("PASS Search releases focus, reverses dismissal, preserves content and cleans up once")
    }

    @MainActor
    private static func testSearchAlignment() async throws {
        let ui = VernierSpotlight()
        defer { ui.dismiss() }
        let source = Fixture()
        let screen = NSRect(x: 0, y: 0, width: 1440, height: 900)
        for appearance in [NSAppearance.Name.aqua, .darkAqua] {
            source.appearance = NSAppearance(named: appearance)
            ui.prepare(source: source, screen: screen)
            try await waitFor { ui.rows.count == 2 }
            let root = ui.panel.contentView!
            root.layoutSubtreeIfNeeded()
            guard let list = ui.scroll.documentView as? NSTableView else {
                throw TestFailure(message: "Missing search list")
            }
            try XCTAssertTrue(list.rect(ofRow: 0).height == list.rect(ofRow: 1).height)
            try XCTAssertTrue(ui.scroll.frame.minY == ui.preview.frame.minY && ui.scroll.frame.maxY == ui.preview.frame.maxY)
            try XCTAssertTrue(ui.columnRule.superview === root && ui.columnRule.frame.height == ui.scroll.frame.height)
            try XCTAssertTrue(ui.preview.details.frame.minX > 0 && ui.preview.details.frame.minY > 0)
            let edge = ui.columnRule.frame
            let key = ui.footer.close.keys[0]
            let bounds = key.convert(key.bounds, to: root)
            let fill = try brightness(root, at: NSPoint(x: bounds.minX + 3, y: bounds.midY))
            let background = try brightness(root, at: NSPoint(x: bounds.minX - 4, y: bounds.midY))
            // On headless macOS CI runners, aqua NSVisualEffectView can render near-white (~0.97),
            // capping white(alpha: 0.52) delta below 0.02; verify both live bounds and a fixed backdrop.
            let minDelta: CGFloat = background < 0.94 ? 0.02 : 0.0
            try XCTAssertTrue(fill >= background + minDelta && fill < background + 0.2)
            let sampleHost = NSView(frame: NSRect(x: 0, y: 0, width: 80, height: 40))
            sampleHost.appearance = NSAppearance(named: appearance)
            sampleHost.wantsLayer = true
            let sampleBase: CGFloat = appearance == .darkAqua ? 0.16 : 0.84
            sampleHost.layer?.backgroundColor = NSColor(calibratedWhite: sampleBase, alpha: 1).cgColor
            let sampleKey = SearchKeycap("Esc")
            sampleKey.frame = NSRect(x: 20, y: 10, width: 34, height: SearchKeycap.height)
            sampleHost.addSubview(sampleKey)
            sampleHost.layoutSubtreeIfNeeded()
            let sampleFill = try brightness(sampleHost, at: NSPoint(x: 23, y: 20))
            let sampleBg = try brightness(sampleHost, at: NSPoint(x: 10, y: 20))
            try XCTAssertTrue(sampleFill > sampleBg + 0.02 && sampleFill < sampleBg + 0.2)
            let before = try dividerPixel(root, edge)
            for _ in 0..<3 {
                ui.move(1)
                root.layoutSubtreeIfNeeded()
                try XCTAssertTrue(ui.columnRule.frame == edge)
                try XCTAssertTrue(ui.columnRule.layer?.animationKeys()?.isEmpty != false)
                try XCTAssertTrue(ui.preview.layer?.animation(forKey: "transition") == nil)
                try XCTAssertTrue(ui.footer.action.caption.stringValue == ui.preview.item?.action)
                let after = try dividerPixel(root, edge)
                try XCTAssertTrue(abs(after - before) < 0.02)
            }
            try XCTAssertTrue(ui.footer.action.caption.stringValue == "Открыть документ")
            ui.dismiss()
        }
        let hints = ui.footer
        for width: CGFloat in [351, 700, 900] {
            hints.frame.size = NSSize(width: width, height: SearchHints.height(for: width))
            for locale in VernierL10n.supportedLocales {
                hints.configure(SearchInstructions(locale))
                hints.update(SpotlightItem(id: "3", title: "Run", detail: "", kind: "command", action: "Выполнить команду"))
                hints.layoutSubtreeIfNeeded()
                if locale == "ru" { try XCTAssertTrue(hints.action.caption.stringValue == "Выполнить команду") }
                let groups = [hints.navigation, hints.filters, hints.close, hints.action]
                try XCTAssertTrue(groups.flatMap { $0.keys.map(\.key) } == ["↑", "↓", "Tab", "⇧Tab", "Esc", "↩"])
                for (i, hint) in groups.enumerated() {
                    try XCTAssertTrue(hints.bounds.contains(hint.frame))
                    try XCTAssertTrue(groups.prefix(i).allSatisfy { !$0.frame.intersects(hint.frame) })
                    try XCTAssertTrue(hint.keys.allSatisfy { hint.bounds.contains($0.frame) })
                    try XCTAssertTrue(hint.caption.frame.width >= ceil(hint.caption.intrinsicContentSize.width))
                }
            }
        }
        print("PASS Equal search rows, stable separator pixels, full keyboard labels across themes and locales")
    }

    @MainActor
    private static func dividerPixel(_ view: NSView, _ divider: CGRect) throws -> CGFloat {
        try brightness(view, at: CGPoint(x: divider.midX, y: view.bounds.midY))
    }

    @MainActor
    private static func brightness(_ view: NSView, at point: CGPoint) throws -> CGFloat {
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
            throw TestFailure(message: "Missing search bitmap")
        }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        let x = Int(point.x * CGFloat(bitmap.pixelsWide) / view.bounds.width)
        let y = Int((view.isFlipped ? point.y : view.bounds.height - point.y) * CGFloat(bitmap.pixelsHigh) / view.bounds.height)
        guard let sample = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else {
            throw TestFailure(message: "Missing pixel sample")
        }
        return sample.brightnessComponent
    }

    @MainActor
    private static func testNativeMenu() throws {
        let delegate = VernierAppDelegate()
        let previous = NSApp.mainMenu
        defer {
            delegate.spotlight.dismiss()
            NSApp.mainMenu = previous
        }
        delegate.buildMainMenu(locale: "ru")
        let command = NSApp.mainMenu?.items.compactMap(\.submenu).flatMap(\.items).first {
            $0.action == #selector(VernierAppDelegate.menuOpenSearch)
        }
        try XCTAssertTrue(command?.keyEquivalent == "k" && command?.keyEquivalentModifierMask == .command)
        try XCTAssertTrue(delegate.activeController == nil)
        let allItems = NSApp.mainMenu?.items.compactMap(\.submenu).flatMap(\.items) ?? []
        let windowActions: [Selector] = [
            #selector(VernierAppDelegate.menuRestartServer), #selector(VernierAppDelegate.menuOpenStream),
            #selector(VernierAppDelegate.menuOpenChat), #selector(VernierAppDelegate.menuNewTask),
            #selector(VernierAppDelegate.menuReload), #selector(VernierAppDelegate.menuZoomIn),
            #selector(VernierAppDelegate.menuToggleTheme), #selector(VernierAppDelegate.copyTaskLink),
        ]
        let globalActions: [Selector] = [
            #selector(VernierAppDelegate.menuOpenSearch), #selector(VernierAppDelegate.menuOpenSettings),
            #selector(VernierAppDelegate.menuChooseRepository), #selector(VernierAppDelegate.openRepositoryInNewWindow(_:)),
        ]
        for action in windowActions {
            let item = try XCTUnwrap(allItems.first { $0.action == action })
            try XCTAssertFalse(delegate.validateMenuItem(item))
        }
        for action in globalActions {
            let item = try XCTUnwrap(allItems.first { $0.action == action })
            try XCTAssertTrue(delegate.validateMenuItem(item))
        }
        try XCTAssertTrue(VernierBootScreenRenderer.renderHTML(title: "Boot", subtitle: "Wait", errorLogs: nil)
            .contains("@media (prefers-reduced-motion: reduce)"))
        guard NSScreen.main != nil, let command, let action = command.action else { return }
        let panel = delegate.spotlight.panel
        try XCTAssertTrue(NSApp.sendAction(action, to: delegate, from: command))
        try XCTAssertTrue(panel.isVisible && panel.styleMask.contains(.nonactivatingPanel) && !panel.canBecomeMain)
        try XCTAssertTrue(delegate.spotlight.input.currentEditor() != nil && delegate.activeController == nil)
        try XCTAssertTrue(NSApp.sendAction(action, to: delegate, from: command))
        try XCTAssertTrue(!panel.isVisible && delegate.activeController == nil)
        try XCTAssertTrue(NSApp.sendAction(action, to: delegate, from: command))
        try XCTAssertTrue(panel.isVisible && delegate.spotlight.input.currentEditor() != nil)
        print("PASS Native search menu and Command-K toggle a focused panel without opening the project")
    }

    @MainActor
    private static func testPreviewAndKeyboard() async throws {
        let ui = VernierSpotlight()
        let source = Fixture()
        let editor = NSTextView()
        let wide = NSRect(x: 0, y: 0, width: 1440, height: 900)
        ui.prepare(source: source, screen: wide)
        defer { ui.dismiss() }
        try await waitFor { ui.rows.count == 2 }
        func key(_ command: Selector) throws {
            try XCTAssertTrue(ui.control(ui.input, textView: editor, doCommandBy: command))
        }
        try XCTAssertTrue(!ui.preview.isHidden && ui.preview.item == ui.rows.first)
        try XCTAssertTrue(ui.preview.frame.width > 0 && ui.panel.frame.width == 900)
        let frame = ui.panel.frame
        try key(#selector(NSResponder.scrollToEndOfDocument(_:)))
        try XCTAssertTrue(ui.preview.item?.id == "2" && ui.currentIndex == 1)
        try key(#selector(NSResponder.moveToBeginningOfDocument(_:)))
        try XCTAssertTrue(ui.preview.item?.id == "1" && ui.currentIndex == 0)
        ui.input.stringValue = "#docs"
        ui.update(ui.input.stringValue)
        try key(#selector(NSResponder.insertTab(_:)))
        try await waitFor { ui.preview.item?.title == "@docs" }
        try XCTAssertTrue(ui.tabs.selectedSegment == 2 && ui.input.stringValue == "docs")
        try key(#selector(NSResponder.insertBacktab(_:)))
        try await waitFor { ui.preview.item?.title == "#docs" }
        try XCTAssertTrue(ui.tabs.selectedSegment == 1 && ui.panel.frame == frame)
        try XCTAssertTrue(source.selections.isEmpty && source.reveals == 0)
        let narrow = NSRect(x: 0, y: 0, width: 480, height: 400)
        ui.movePanel(to: .zero, screen: narrow)
        try XCTAssertTrue(ui.preview.isHidden && narrow.contains(ui.panel.frame))
        try key(#selector(NSResponder.cancelOperation(_:)))
        try XCTAssertTrue(ui.preview.item == nil && source.reveals == 0)
        print("PASS Preview, Home/End, Tab/Shift-Tab, narrow display and no reveal before selection")
    }

    @MainActor
    private static func testPages() async throws {
        let entries = (0..<93).map { id in
            ["id": String(id), "kind": "task", "title": "Task", "detail": "", "group": "Tasks",
             "snippet": "Detail", "location": "docs/task.md", "kindLabel": "Task", "action": "Open"]
        }
        var offsets: [Int] = []
        let results = await VernierSpotlightBridge.collect { offset in
            offsets.append(offset)
            let end = min(offset + 48, entries.count)
            return ["items": Array(entries[offset..<end]), "error": false, "more": end < entries.count]
        }
        try XCTAssertTrue(offsets == [0, 48] && results?.items.count == 93)
        try XCTAssertTrue(results?.items.last?.id == "92" && results?.items.last?.snippet == "Detail")
        let repeated = await VernierSpotlightBridge.collect { offset in
            ["items": [entries[0]], "error": false, "more": offset == 0]
        }
        try XCTAssertTrue(repeated == nil)
        try XCTAssertTrue(SpotlightResults.parse(["items": [], "error": false, "more": true]) == nil)
        try XCTAssertTrue(SpotlightResults.parse(["items": entries, "error": false]) == nil)
        print("PASS Long ranked lists, stable page offsets, preview details and malformed pages")
    }

    @MainActor
    private static func testSuggestionsAndDragging() async throws {
        let ui = VernierSpotlight()
        let source = Fixture()
        // Keep synthetic mouse coordinates off every physical display.
        let left = NSScreen.screens.map { $0.frame.minX }.min() ?? 0
        let screen = NSRect(x: left - 910, y: 120, width: 900, height: 685)
        ui.prepare(source: source, screen: screen)
        try await waitFor { ui.rows.first?.title == "Suggestions" }
        try XCTAssertTrue(source.queries == [""] && ui.currentIndex == 0)
        try XCTAssertTrue(ui.tabs.segmentCount == 5 && ui.tabs.selectedSegment == 0)
        let content = ui.panel.contentView!
        let lens = NSPoint(x: 32, y: ui.input.frame.midY)
        let handle = content.hitTest(lens)!
        try XCTAssertTrue(handle === content.hitTest(NSPoint(x: 10, y: lens.y)))
        try XCTAssertTrue(handle !== content.hitTest(NSPoint(x: 100, y: lens.y)))
        try XCTAssertTrue(handle !== content.hitTest(NSPoint(x: 100, y: ui.tabs.frame.midY)))
        try XCTAssertTrue(handle !== content.hitTest(NSPoint(x: 100, y: 20)))

        func selectTab(_ index: Int) throws {
            ui.tabs.selectedSegment = index
            try XCTAssertTrue(NSApp.sendAction(ui.tabs.action!, to: ui.tabs.target, from: ui.tabs))
        }
        for (index, prefix) in ["#", "@", "/", ">"].enumerated() {
            try selectTab(index + 1)
            try await waitFor { source.queries.last == prefix && !ui.rows.isEmpty }
        }
        ui.input.stringValue = "docs"
        try selectTab(2)
        try await waitFor { ui.rows.first?.title == "@docs" }
        ui.move(1)
        let token = source.requested.last
        let oldFrame = ui.panel.frame
        func mouse(_ type: NSEvent.EventType, at location: NSPoint) -> NSEvent {
            NSEvent.mouseEvent(with: type, location: location, modifierFlags: [], timestamp: 0,
                               windowNumber: ui.panel.windowNumber, context: nil,
                               eventNumber: 1, clickCount: 1, pressure: 1)!
        }
        handle.mouseDown(with: mouse(.leftMouseDown, at: lens))
        handle.mouseDragged(with: mouse(.leftMouseDragged, at: NSPoint(x: lens.x + 42, y: lens.y - 30)))
        let moved = ui.panel.frame
        try XCTAssertTrue(moved == oldFrame.offsetBy(dx: 42, dy: -30))
        try XCTAssertTrue(ui.tabs.selectedSegment == 2 && ui.input.stringValue == "docs")
        try XCTAssertTrue(source.requested.last == token && ui.currentIndex == 1)

        ui.update("  #42")
        try XCTAssertTrue(ui.panel.frame.maxY == moved.maxY && ui.panel.frame.minX == moved.minX)
        try await waitFor { ui.rows.first?.title == "#42" }
        try XCTAssertTrue(ui.tabs.selectedSegment == 1)
        ui.update("   ")
        try await waitFor { source.queries.last == "@" && ui.tabs.selectedSegment == 2 }
        ui.dismiss()
        ui.prepare(source: source, screen: screen)
        try await waitFor { ui.rows.first?.title == "Suggestions" }
        try XCTAssertTrue(ui.panel.frame == moved && ui.tabs.selectedSegment == 0)
        ui.update("old")
        try await waitFor { source.deferred != nil }
        ui.update("")
        try await waitFor { ui.rows.first?.title == "Suggestions" }
        source.deferred?.resume(returning: SpotlightResults(items: [], error: false))
        await Task.yield()
        try XCTAssertTrue(ui.rows.first?.title == "Suggestions")
        let small = NSRect(x: 200, y: -100, width: 420, height: 290)
        ui.movePanel(to: NSPoint(x: -999, y: 999), screen: small)
        try XCTAssertTrue(small.contains(ui.panel.frame))
        ui.movePanel(to: NSPoint(x: 999, y: -999), screen: small)
        try XCTAssertTrue(small.contains(ui.panel.frame))
        ui.dismiss()
        ui.prepare(source: source, screen: screen)
        try await waitFor { !ui.rows.isEmpty }
        try XCTAssertTrue(screen.contains(ui.panel.frame))
        ui.dismiss()
        print("PASS Spotlight initial and cleared results, tabs, prefix priority, drag and screen bounds")
    }

    @MainActor
    private static func waitFor(_ predicate: () -> Bool) async throws {
        for _ in 0..<300 {
            if predicate() { return }
            try await Task.sleep(for: .milliseconds(10))
        }
        throw TestFailure(message: "Timed out waiting for Spotlight")
    }

    @MainActor
    private static func testWindowIdentity() throws {
        let suite = "spotlight-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(suite)
        let first = root.appendingPathComponent("first"), second = root.appendingPathComponent("second")
        defer { try? FileManager.default.removeItem(at: root) }
        for path in [first, second] {
            try FileManager.default.createDirectory(at: path, withIntermediateDirectories: true)
        }
        let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
        defer { for item in registry.orderedControllers { registry.closeController(item) } }
        let original = registry.openOrFocus(repoPath: first.path)!
        let source = VernierSpotlightBridge(controller: original, registry: registry)
        _ = registry.openOrFocus(repoPath: second.path)
        try XCTAssertTrue(source.target === original)
        registry.closeController(original)
        _ = registry.openOrFocus(repoPath: first.path)
        try XCTAssertTrue(source.target == nil)
        print("PASS Spotlight binds to one window across focus changes and reopen")
    }

    @MainActor
    private static func testScript() async throws {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        let view = WKWebView(frame: .zero, configuration: config)
        view.loadHTMLString("""
            <script>window.__vernierSpotlight = {
              async search(q,t,offset) { if (offset !== 0) return null; return {items:[{id:t,title:q,detail:"",kind:"task"}],error:false} },
              select(t,id) { return t === "abc" && id === "result-1" },
              cancel(t) { window.cancelled = t }
            }</script>
            """, baseURL: nil)
        try await waitFor { !view.isLoading }
        let origin = try await view.evaluateJavaScript("location.origin") as! String
        func invoke(_ op: String, _ value: String, _ expected: String) async throws -> Any? {
            try await view.callAsyncJavaScript(VernierSpotlightBridge.script, arguments: [
                "operation": op, "value": value, "token": "abc", "expectedOrigin": expected, "offset": 0,
            ], contentWorld: .page)
        }
        let query = "</script> \"' строки 👨‍💻"
        let raw = try await invoke("search", query, origin)
        try XCTAssertTrue(SpotlightResults.parse(raw)?.items.first?.title == query)
        let denied = try await invoke("search", query, "https://invalid.example")
        try XCTAssertTrue(SpotlightResults.parse(denied) == nil)
        try XCTAssertTrue(SpotlightResults.parse(["items": [["id": "missing title"]], "error": false]) == nil)
        let selected = try await invoke("select", "result-1", origin)
        try XCTAssertTrue(selected as? Bool == true)
        _ = try await invoke("cancel", "", origin)
        let cancelled = try await view.evaluateJavaScript("window.cancelled")
        try XCTAssertTrue(cancelled as? String == "abc")
        print("PASS Spotlight WebKit structured text, response validation, wrong origin, selection and cancel")
    }

    @MainActor
    private static func testRedoAppearanceAndCleanup() async throws {
        weak var releasedBackdrop: SearchBackdrop?
        autoreleasepool {
            let transient = SearchBackdrop()
            releasedBackdrop = transient
            transient.setContrast(opaque: true, highContrast: false)
        }
        try XCTAssertNil(releasedBackdrop)
        NSWorkspace.shared.notificationCenter.post(name: NSWorkspace.accessibilityDisplayOptionsDidChangeNotification, object: nil)

        let ui = VernierSpotlight(); defer { ui.dismiss() }
        let recorder = MeetingRecorderWindow(contentRect: .zero, styleMask: [.borderless], backing: .buffered, defer: false)
        VernierProjectWindowController.syncAuxiliaryPanelsAppearance(NSAppearance(named: .darkAqua), in: [ui.panel, recorder])
        try XCTAssertTrue(ui.panel.appearance?.name == .darkAqua)
        try XCTAssertTrue(recorder.appearance?.name == .darkAqua)
        let source = Fixture(); source.appearance = NSAppearance(named: .aqua)
        ui.prepare(source: source, screen: NSRect(x: 0, y: 0, width: 1200, height: 800))
        try XCTAssertTrue(ui.panel.appearance?.name == .aqua)
        try await waitFor { ui.rows.count == 2 }
        let lightColor = try XCTUnwrap(ui.motion.highlightColor)
        VernierProjectWindowController.syncAuxiliaryPanelsAppearance(NSAppearance(named: .darkAqua), in: [ui.panel, recorder])
        try XCTAssertTrue(lightColor != (try XCTUnwrap(ui.motion.highlightColor)))

        ui.panel.makeFirstResponder(ui.input)
        let editor = try XCTUnwrap(ui.panel.firstResponder as? NSTextView)
        let undo = try XCTUnwrap(editor.undoManager)
        var history: [String] = []
        final class UndoBox: NSObject { var run: () -> Void = {} }
        let box = UndoBox()
        box.run = {
            history.append("undo")
            undo.registerUndo(withTarget: box) { _ in history.append("redo") }
        }
        undo.registerUndo(withTarget: box) { $0.run() }
        func keyEvent(_ chars: String, _ flags: NSEvent.ModifierFlags) throws -> NSEvent {
            try XCTUnwrap(NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: flags, timestamp: 0,
                                           windowNumber: ui.panel.windowNumber, context: nil, characters: chars,
                                           charactersIgnoringModifiers: chars, isARepeat: false, keyCode: 6))
        }
        try XCTAssertTrue(ui.panel.performKeyEquivalent(with: try keyEvent("z", .command)))
        try XCTAssertTrue(ui.panel.performKeyEquivalent(with: try keyEvent("Z", [.command, .shift])))
        try XCTAssertEqual(history, ["undo", "redo"])
        print("PASS Spotlight Cmd+Shift+Z redo, SearchBackdrop deinit, and dynamic highlight appearance")
    }
}

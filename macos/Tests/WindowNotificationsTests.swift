import AppKit
import Foundation
import WebKit
import UserNotifications
@testable import VernierShell

@MainActor
private func testNotificationRoutingAndIsolation() throws {
    let main = NotificationWindow.main
    let first = NotificationWindow.project("/demo/a")
    let other = NotificationWindow.project("/demo/b")
    let raw = "VRN-1:req:42"
    let windows = [main, first, other]
    let ids = windows.compactMap { $0.identifier(raw) }
    try XCTAssertEqual(Set(ids).count, windows.count, "distinct notification ids")
    try XCTAssertEqual(ids.first, raw, "main identifier matches raw")
    for (window, id) in zip(windows, ids) {
        try XCTAssertEqual(NotificationWindow.destination(for: id), window, "roundtrip destination")
        try XCTAssertFalse(id.contains("/demo/"), "no raw repo path in id")
        try XCTAssertEqual(window.identifier(" \(raw) "), id, "whitespace trimmed")
        try XCTAssertNil(window.identifier("  "), "blank id rejected")
    }
    try XCTAssertNil(main.identifier(ids[1]), "main rejects secondary prefix")
    try XCTAssertTrue(other.identifier(ids[1]) != ids[1], "project re-namespaces foreign id")
    try XCTAssertNil(NotificationWindow.destination(for: "vrn-secondary:broken"), "malformed id rejected")
    try XCTAssertTrue(first.allowsControl("toggle") && first.allowsControl("status"))
    try XCTAssertTrue(first.allowsControl("test") && first.allowsControl("open-settings"))
    try XCTAssertTrue(main.allowsControl("test") && main.allowsControl("open-settings"))
    try XCTAssertFalse(first.allowsControl("unknown") || main.allowsControl("unknown"))
    try XCTAssertEqual(main.threadIdentifier, "vernier-window:main", "main threadIdentifier")
    try XCTAssertTrue(first.threadIdentifier.hasPrefix("vernier-window:"), "first threadIdentifier prefix")
    try XCTAssertTrue(other.threadIdentifier.hasPrefix("vernier-window:"), "other threadIdentifier prefix")
    try XCTAssertTrue(first.threadIdentifier != other.threadIdentifier, "distinct threadIdentifier per project")
    try XCTAssertTrue(first.threadIdentifier != main.threadIdentifier, "project threadIdentifier differs from main")
    try XCTAssertFalse(first.threadIdentifier.contains("/demo/"), "no raw repo path in threadIdentifier")
    print("PASS notification routing and isolation")
}

@MainActor
private func testNotificationSubtitleFormatting() throws {
    try XCTAssertEqual(
        NotificationWindow.makeSubtitle(
            displayName: "acme-shop",
            menuProjectName: "acme-shop",
            repoPath: "/Users/dev/work/acme-shop",
            duplicateDisplayNames: [],
            branch: "feat/checkout-flow"
        ),
        "acme-shop · feat/checkout-flow",
        "window with branch"
    )
    try XCTAssertEqual(
        NotificationWindow.makeSubtitle(
            displayName: "vernier",
            menuProjectName: "vernier",
            repoPath: "/Users/dev/work/vernier",
            duplicateDisplayNames: [],
            branch: nil
        ),
        "vernier",
        "window without branch"
    )
    try XCTAssertEqual(
        NotificationWindow.makeSubtitle(
            displayName: "vernier",
            menuProjectName: "vernier",
            repoPath: "/Users/dev/work/vernier",
            duplicateDisplayNames: ["vernier"],
            branch: "main"
        ),
        "vernier — work · main",
        "duplicate folder disambiguated with parent"
    )
    try XCTAssertEqual(
        NotificationWindow.makeSubtitle(
            displayName: "acme-shop",
            menuProjectName: "Vernier",
            repoPath: "/Users/dev/work/acme-shop",
            duplicateDisplayNames: [],
            branch: nil
        ),
        "acme-shop",
        "generic menuProjectName falls back to displayName"
    )
    try XCTAssertEqual(
        NotificationWindow.baseName(displayName: "acme-shop", menuProjectName: "Vernier Desk"),
        "acme-shop",
        "Vernier Desk placeholder falls back to displayName"
    )
    try XCTAssertEqual(
        NotificationWindow.makeSubtitle(
            displayName: "acme-shop",
            menuProjectName: " Vernier Desk ",
            repoPath: "/Users/dev/work/acme-shop",
            duplicateDisplayNames: [],
            branch: "main"
        ),
        "acme-shop · main",
        "subtitle ignores Vernier Desk placeholder"
    )
    try XCTAssertEqual(
        NotificationWindow.makeSubtitle(
            displayName: "vernier",
            menuProjectName: "Vernier",
            repoPath: "/vernier",
            duplicateDisplayNames: ["vernier"],
            branch: "   "
        ),
        "vernier",
        "root parent and blank branch omitted"
    )
    try XCTAssertEqual(
        NotificationWindow.makeSubtitle(
            displayName: " ",
            menuProjectName: "",
            repoPath: "",
            duplicateDisplayNames: [],
            branch: nil
        ),
        "Vernier",
        "empty names fall back to Vernier"
    )
    try XCTAssertEqual(
        NotificationWindow.duplicateDisplayNames(in: ["vernier", "acme-shop", "vernier", "  "]),
        Set(["vernier"]),
        "duplicate display names detected"
    )
    print("PASS notification subtitle formatting")
}

@MainActor
private func testProjectDataDirResolutionAndLegacyReuse() throws {
    let fm = FileManager.default
    let tempHome = fm.temporaryDirectory.appendingPathComponent("vrn-peer-data-\(UUID().uuidString)").path
    try fm.createDirectory(atPath: tempHome, withIntermediateDirectories: true)
    defer { try? fm.removeItem(atPath: tempHome) }

    let sampleRepo = "/tmp/vernier-demo-repo"
    let canonical = LegacyDataMigrator.canonicalPath(sampleRepo)
    let expectedIsolated = LegacyDataMigrator.isolatedDataPath(for: canonical, home: tempHome)
    try XCTAssertEqual(
        DeskProcessManager.resolveProjectDataDir(forRepoPath: sampleRepo, home: tempHome, fm: fm),
        expectedIsolated,
        "fresh repo uses isolatedDataPath"
    )

    let legacyDir = DeskProcessManager.legacyProjectDataDir(forCanonicalRepo: canonical, home: tempHome)
    try fm.createDirectory(atPath: legacyDir, withIntermediateDirectories: true)
    try XCTAssertEqual(
        DeskProcessManager.resolveProjectDataDir(forRepoPath: sampleRepo, home: tempHome, fm: fm),
        legacyDir,
        "existing legacy projects dir preserved"
    )

    try fm.createDirectory(atPath: expectedIsolated, withIntermediateDirectories: true)
    try XCTAssertEqual(
        DeskProcessManager.resolveProjectDataDir(forRepoPath: sampleRepo, home: tempHome, fm: fm),
        expectedIsolated,
        "isolatedDataPath wins once present"
    )
    print("PASS project data dir resolution and legacy reuse")
}

@MainActor
private func testPeerWindowWebViewHandlersAndCleanup() async throws {
    let deskManager = DeskProcessManager(repoPath: "/demo/a", port: 8791, serverMode: .managed)
    let controller = VernierProjectWindowController(
        registryKey: "/demo/a",
        repoPath: "/demo/a",
        deskManager: deskManager,
        cascadeIndex: 0
    )
    try XCTAssertEqual(controller.notificationWindow, NotificationWindow.project("/demo/a"))
    try XCTAssertFalse(controller.canReceiveNotifications)

    let probe = """
        ['vernierNotifyControl', 'vernierNotify', 'vernierNotifyDismiss', 'vernierTheme', 'vernierWindow', 'vernierMenuState'].filter(
            name => typeof window.webkit?.messageHandlers?.[name]?.postMessage === 'function'
        ).length
        """
    let installed = try await controller.webView.evaluateJavaScript(probe) as? Int
    try XCTAssertEqual(installed, 6, "all peer script handlers installed")

    controller.windowWillClose(Notification(name: NSWindow.willCloseNotification))
    let removed = try await controller.webView.evaluateJavaScript(probe) as? Int
    try XCTAssertEqual(removed, 0, "all peer script handlers removed on close")
    print("PASS peer WKWebView handlers and close cleanup")
}

@MainActor
private func testPortAllocationPolicy() throws {
    try XCTAssertEqual(ProjectWindowRegistry.pickFreePort(excluding: [], isPortAvailable: { _ in true }), 8791)
    try XCTAssertEqual(ProjectWindowRegistry.pickFreePort(excluding: [8791], isPortAvailable: { _ in true }), 8793)
    try XCTAssertEqual(ProjectWindowRegistry.pickFreePort(excluding: [8791, 8793], isPortAvailable: { _ in true }), 8794)
    try XCTAssertEqual(
        ProjectWindowRegistry.pickFreePort(excluding: [], preferredPort: 8792, isPortAvailable: { _ in true }),
        8791
    )
    try XCTAssertEqual(ProjectWindowRegistry.pickFreePort(excluding: [], isPortAvailable: { $0 != 8791 }), 8793)

    var allBlocked = Set(ProjectWindowRegistry.portPoolRange)
    allBlocked.insert(ProjectWindowRegistry.primaryPort)
    try XCTAssertEqual(ProjectWindowRegistry.pickFreePort(excluding: allBlocked, isPortAvailable: { _ in true }), 0)
    print("PASS peer port allocation policy")
}

@MainActor
private func testEqualPeerRegistryLifecycleAndPersistence() throws {
    let fm = FileManager.default
    let tempRoot = fm.temporaryDirectory.appendingPathComponent("vrn-peer-reg-\(UUID().uuidString)", isDirectory: true)
    let repoA = tempRoot.appendingPathComponent("alpha", isDirectory: true)
    let repoB = tempRoot.appendingPathComponent("beta", isDirectory: true)
    let repoC = tempRoot.appendingPathComponent("gamma", isDirectory: true)
    let linkToA = tempRoot.appendingPathComponent("alpha-link")
    try fm.createDirectory(at: repoA, withIntermediateDirectories: true)
    try fm.createDirectory(at: repoB, withIntermediateDirectories: true)
    try fm.createDirectory(at: repoC, withIntermediateDirectories: true)
    try fm.createSymbolicLink(at: linkToA, withDestinationURL: repoA)
    defer { try? fm.removeItem(at: tempRoot) }

    let canonicalA = LegacyDataMigrator.canonicalPath(repoA.path)
    let canonicalB = LegacyDataMigrator.canonicalPath(repoB.path)
    let canonicalC = LegacyDataMigrator.canonicalPath(repoC.path)

    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }

    let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    let first = try XCTUnwrap(registry.openOrFocus(repoPath: repoA.path), "first peer window")
    try XCTAssertEqual(first.port, 8791)
    try XCTAssertEqual(first.repoPath, canonicalA)
    try XCTAssertTrue(registry.activeController === first)

    let focusedA = registry.openOrFocus(repoPath: linkToA.path + "/.")
    try XCTAssertTrue(focusedA === first, "reopen via symlink focuses existing window")
    try XCTAssertEqual(registry.controllersByRepo.count, 1)

    let second = try XCTUnwrap(registry.openOrFocus(repoPath: repoB.path), "second peer window")
    try XCTAssertEqual(second.port, 8793)
    try XCTAssertEqual(second.repoPath, canonicalB)
    try XCTAssertEqual(registry.controllersByRepo.count, 2)
    try XCTAssertTrue(registry.activeController === second)
    try XCTAssertEqual(defaults.stringArray(forKey: ProjectWindowRegistry.openReposDefaultsKey), [canonicalA, canonicalB])

    try XCTAssertTrue(registry.controller(forNotificationWindow: first.notificationWindow) === first)
    try XCTAssertTrue(registry.controller(forNotificationWindow: second.notificationWindow) === second)
    try XCTAssertTrue(registry.controller(forNotificationWindow: .main) === second)

    // Closing first window leaves second window active and frees port 8791.
    registry.closeController(first)
    try XCTAssertEqual(registry.controllersByRepo.count, 1)
    try XCTAssertNil(registry.controller(forRepoPath: repoA.path))
    try XCTAssertTrue(registry.controller(forRepoPath: repoB.path) === second)
    try XCTAssertTrue(registry.activeController === second)
    try XCTAssertTrue(registry.mostRecentController === second)
    try XCTAssertEqual(defaults.stringArray(forKey: ProjectWindowRegistry.openReposDefaultsKey), [canonicalB])

    let third = try XCTUnwrap(registry.openOrFocus(repoPath: repoC.path), "third peer window")
    try XCTAssertEqual(third.port, 8791, "freed port 8791 reused")
    try XCTAssertEqual(third.repoPath, canonicalC)
    try XCTAssertEqual(defaults.stringArray(forKey: ProjectWindowRegistry.openReposDefaultsKey), [canonicalB, canonicalC])

    registry.stopAllForTermination()
    try XCTAssertTrue(registry.controllersByRepo.isEmpty)
    try XCTAssertEqual(defaults.stringArray(forKey: ProjectWindowRegistry.openReposDefaultsKey), [canonicalB, canonicalC])

    let restoredRegistry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    restoredRegistry.restoreWindowsOnLaunch(envRepo: nil)
    try XCTAssertEqual(restoredRegistry.openRepoPaths, [canonicalB, canonicalC])
    try XCTAssertEqual(restoredRegistry.controller(forRepoPath: repoB.path)?.port, 8791)
    try XCTAssertEqual(restoredRegistry.controller(forRepoPath: repoC.path)?.port, 8793)
    restoredRegistry.stopAllForTermination()

    let (legacyDefaults, legacySuite) = makeIsolatedDefaults()
    defer { legacyDefaults.removePersistentDomain(forName: legacySuite) }
    legacyDefaults.set(repoA.path, forKey: "vrn.desktop.repoPath")
    let upgradedRegistry = ProjectWindowRegistry(defaults: legacyDefaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    upgradedRegistry.restoreWindowsOnLaunch(envRepo: nil)
    try XCTAssertEqual(upgradedRegistry.openRepoPaths, [canonicalA])
    try XCTAssertEqual(upgradedRegistry.controller(forRepoPath: repoA.path)?.port, 8791)
    upgradedRegistry.stopAllForTermination()
    print("PASS equal peer registry lifecycle, port reuse, and persistence")
}

@MainActor
private func testFullScreenChromeDetachesAndRestoresUnifiedToolbar() throws {
    let window = NSWindow(
        contentRect: NSRect(x: 0, y: 0, width: 960, height: 640),
        styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
        backing: .buffered,
        defer: false
    )
    let toolbar = NSToolbar(identifier: "VernierUnifiedToolbar-test")
    toolbar.showsBaselineSeparator = false
    toolbar.displayMode = .iconOnly
    window.toolbar = toolbar
    window.toolbarStyle = .unified

    try XCTAssertTrue(window.toolbar === toolbar, "initial unified toolbar attached")
    try XCTAssertEqual(window.toolbarStyle, .unified, "initial toolbarStyle is unified")

    VernierProjectWindowController.applyFullScreenChrome(
        to: window,
        unifiedToolbar: toolbar,
        enteringFullScreen: true
    )
    try XCTAssertNil(window.toolbar, "toolbar detached on fullscreen enter")

    VernierProjectWindowController.applyFullScreenChrome(
        to: window,
        unifiedToolbar: toolbar,
        enteringFullScreen: true
    )
    try XCTAssertNil(window.toolbar, "repeated fullscreen enter is idempotent")

    VernierProjectWindowController.applyFullScreenChrome(
        to: window,
        unifiedToolbar: toolbar,
        enteringFullScreen: false
    )
    try XCTAssertTrue(window.toolbar === toolbar, "toolbar restored on fullscreen exit")
    try XCTAssertEqual(window.toolbarStyle, .unified, "toolbarStyle restored to unified")

    let deskManager = DeskProcessManager(repoPath: "/demo/fullscreen", port: 8791, serverMode: .managed)
    let controller = VernierProjectWindowController(
        registryKey: "/demo/fullscreen",
        repoPath: "/demo/fullscreen",
        deskManager: deskManager,
        cascadeIndex: 0
    )
    let controllerToolbar = try XCTUnwrap(controller.window.toolbar, "controller starts with unified toolbar")
    try XCTAssertEqual(controller.window.toolbarStyle, .unified)
    try XCTAssertFalse(controller.isFullScreenEffective)

    controller.windowWillEnterFullScreen(Notification(name: NSWindow.willEnterFullScreenNotification))
    try XCTAssertTrue(controller.isFullScreenEffective, "effective fullscreen active during transition")
    try XCTAssertNil(controller.window.toolbar, "controller toolbar detached on willEnterFullScreen")

    controller.windowDidEnterFullScreen(Notification(name: NSWindow.didEnterFullScreenNotification))
    try XCTAssertTrue(controller.isFullScreenEffective, "effective fullscreen remains active after enter")
    try XCTAssertNil(controller.window.toolbar, "controller toolbar stays detached on didEnterFullScreen")

    controller.windowWillExitFullScreen(Notification(name: NSWindow.willExitFullScreenNotification))
    try XCTAssertFalse(controller.isFullScreenEffective, "effective fullscreen cleared on willExitFullScreen")
    try XCTAssertTrue(controller.window.toolbar === controllerToolbar, "controller toolbar restored on willExitFullScreen")
    try XCTAssertEqual(controller.window.toolbarStyle, .unified)

    controller.windowDidExitFullScreen(Notification(name: NSWindow.didExitFullScreenNotification))
    try XCTAssertFalse(controller.isFullScreenEffective, "effective fullscreen stays false after exit")
    try XCTAssertTrue(controller.window.toolbar === controllerToolbar, "controller toolbar stays attached after exit")
    try XCTAssertEqual(controller.window.toolbarStyle, .unified)

    controller.windowWillClose(Notification(name: NSWindow.willCloseNotification))
    print("PASS fullscreen chrome detaches and restores unified toolbar")
}

@MainActor
private func testMarkControllerActiveIdempotency() throws {
    let fm = FileManager.default
    let tempRoot = fm.temporaryDirectory.appendingPathComponent("vrn-active-idem-\(UUID().uuidString)", isDirectory: true)
    let repoA = tempRoot.appendingPathComponent("alpha", isDirectory: true)
    let repoB = tempRoot.appendingPathComponent("beta", isDirectory: true)
    try fm.createDirectory(at: repoA, withIntermediateDirectories: true)
    try fm.createDirectory(at: repoB, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: tempRoot) }

    let canonicalA = LegacyDataMigrator.canonicalPath(repoA.path)
    let canonicalB = LegacyDataMigrator.canonicalPath(repoB.path)
    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }

    let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    let first = try XCTUnwrap(registry.openOrFocus(repoPath: repoA.path), "first controller")
    let second = try XCTUnwrap(registry.openOrFocus(repoPath: repoB.path), "second controller")
    try XCTAssertNil(first.currentBranch, "currentBranch starts nil")
    try XCTAssertTrue(registry.activeController === second)
    try XCTAssertEqual(registry.recentActivationOrder, [canonicalB, canonicalA])

    registry.markControllerActive(second)
    registry.markControllerActive(second)
    try XCTAssertTrue(registry.activeController === second, "repeated activation keeps activeController")
    try XCTAssertEqual(registry.recentActivationOrder, [canonicalB, canonicalA], "repeated activation keeps order")

    registry.markControllerActive(first)
    try XCTAssertTrue(registry.activeController === first, "activation switches activeController")
    try XCTAssertEqual(registry.recentActivationOrder, [canonicalA, canonicalB], "activation promotes key to front")

    registry.markControllerActive(first)
    try XCTAssertTrue(registry.activeController === first, "repeated activation of switched controller is idempotent")
    try XCTAssertEqual(registry.recentActivationOrder, [canonicalA, canonicalB], "order stays unchanged")

    registry.stopAllForTermination()
    print("PASS markControllerActive idempotency")
}

@MainActor
private func testNotificationActions() throws {
    let code = "VRN-17"
    typealias Action = AgentNotification
    let actions = Action.category(locale: "ru").actions
    try XCTAssertEqual(actions.map(\.identifier), [Action.result, Action.changes, Action.remind])
    try XCTAssertEqual(actions.last?.title, "Напомнить через 10 минут")
    try XCTAssertEqual(Action.action(Action.result, code: code), .open(code))
    try XCTAssertEqual(Action.action(Action.changes, code: code), .showChanges(code))
    try XCTAssertEqual(Action.action(Action.remind, code: code), .snooze)
    try XCTAssertEqual(Action.action(UNNotificationDefaultActionIdentifier, code: "coordinator"), .open("coordinator"))
    try XCTAssertNil(Action.action(UNNotificationDismissActionIdentifier, code: code))
    try XCTAssertNil(Action.action("approve", code: code))
    try XCTAssertNil(Action.action(Action.changes, code: "VRN-1:approve"))
    try XCTAssertNil(Action.action(Action.changes, code: "VRN-1\n"))
    let source = NotificationWindow.project("/demo/test")
    let id = try XCTUnwrap(source.identifier("VRN-17:req:51"))
    let content = UNMutableNotificationContent()
    content.userInfo = ["code": code]
    content.categoryIdentifier = Action.categoryID
    let request = UNNotificationRequest(identifier: id, content: content, trigger: nil)
    let reminder = Action.reminder(request)
    try XCTAssertEqual(reminder.identifier, id, "dismissal cancels reminder with same id")
    try XCTAssertEqual(NotificationWindow.destination(for: reminder.identifier), source)
    try XCTAssertEqual(reminder.content.userInfo["code"] as? String, code)
    let trigger = try XCTUnwrap(reminder.trigger as? UNTimeIntervalNotificationTrigger)
    try XCTAssertEqual(trigger.timeInterval, 600)
    try XCTAssertFalse(trigger.repeats)
    print("PASS notification actions, scoped snooze and dismissal")
}

@MainActor
private func testLiveAgents() throws {
    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }
    let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false,
                                         directoryExists: { _ in true }, isPortAvailable: { _ in true })
    defer { registry.stopAllForTermination() }
    let first = try XCTUnwrap(registry.openOrFocus(repoPath: "/demo/first/repo"))
    let second = try XCTUnwrap(registry.openOrFocus(repoPath: "/demo/second/repo"))
    let run = MenuQueueItem(code: "VRN-17", title: "Test", subtitle: "R2 · #43")
    first.menuActiveRunItems = [run]
    second.menuActiveRunItems = [run]
    let menu = VernierAppDelegate().liveAgentMenu(run, project: first.notificationWindow, locale: "en")
    let targets = menu.items.compactMap { $0.representedObject as? LiveAgentTarget }
    try XCTAssertTrue(menu.items.allSatisfy { $0.isSeparatorItem || $0.image != nil })
    try XCTAssertTrue(targets.allSatisfy { $0.project == first.notificationWindow })
    try XCTAssertEqual(targets.map(\.command), [
        "open:VRN-17", "live:changes:VRN-17", "live:editor:VRN-17:R2:43", "live:terminal:VRN-17:R2:43",
    ])
    let heldRun = MenuQueueItem(code: "VRN-17", title: "Test", subtitle: "R2 · #43", holdActive: true)
    let heldMenu = VernierAppDelegate().liveAgentMenu(heldRun, project: first.notificationWindow, locale: "ru")
    let heldTargets = heldMenu.items.compactMap { $0.representedObject as? LiveAgentTarget }
    try XCTAssertEqual(heldTargets.map(\.command), [
        "open:VRN-17", "live:changes:VRN-17", "live:editor:VRN-17:R2:43", "live:terminal:VRN-17:R2:43", "live:hold-release:VRN-17:R2:43",
    ])
    let remoteHeldMenu = VernierAppDelegate().liveAgentMenu(heldRun, project: first.notificationWindow, locale: "en", isRemote: true)
    let remoteHeldTargets = remoteHeldMenu.items.compactMap { $0.representedObject as? LiveAgentTarget }
    try XCTAssertEqual(remoteHeldTargets.map(\.command), [
        "open:VRN-17", "live:changes:VRN-17", "live:hold-release:VRN-17:R2:43",
    ])
    first.applyStatusPayload(["activeRuns": [["code": "VRN-17", "title": "Held", "part": "R2 · #43", "holdActive": true]]])
    try XCTAssertEqual(first.menuActiveRunItems.first?.holdActive, true)
    first.menuActiveRunItems = [run]
    for subtitle in ["", "R2", "R2 · #0", "R2 · #43:accept", "R2 · #4\n"] {
        try XCTAssertNil(LiveAgentCommand.workspaceID(MenuQueueItem(code: run.code, title: run.title, subtitle: subtitle)))
    }
    let agents = VernierAgentPanel(registry: registry, defaults: defaults)
    agents.refresh(locale: "ru")
    try XCTAssertEqual(agents.panel.title, "Панель агентов")
    try XCTAssertEqual(agents.panel.level, .floating)
    agents.setPinned(false)
    try XCTAssertEqual(agents.panel.level, .normal)
    try XCTAssertEqual(agents.target(at: 0)?.project, second.notificationWindow)
    agents.refresh(project: first.registryKey)
    try XCTAssertEqual(agents.target(at: 0)?.project, first.notificationWindow)
    try XCTAssertEqual(agents.target(at: 0)?.command, "open:VRN-17")
    first.menuActiveRunItems = []
    agents.refresh()
    try XCTAssertNil(agents.target(at: 0))
    registry.closeController(first)
    agents.refresh()
    try XCTAssertEqual(agents.target(at: 0)?.project, second.notificationWindow)
    print("PASS status commands and agent panel routing")
}

@MainActor
private func testRepeatedStopAllForTerminationPreservesOpenProjects() throws {
    let fm = FileManager.default
    let tempRoot = fm.temporaryDirectory.appendingPathComponent("vrn-term-idem-\(UUID().uuidString)", isDirectory: true)
    let repoA = tempRoot.appendingPathComponent("alpha", isDirectory: true)
    let repoB = tempRoot.appendingPathComponent("beta", isDirectory: true)
    try fm.createDirectory(at: repoA, withIntermediateDirectories: true)
    try fm.createDirectory(at: repoB, withIntermediateDirectories: true)
    defer { try? fm.removeItem(atPath: tempRoot.path) }

    let canonicalA = LegacyDataMigrator.canonicalPath(repoA.path)
    let canonicalB = LegacyDataMigrator.canonicalPath(repoB.path)
    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }

    let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    _ = try XCTUnwrap(registry.openOrFocus(repoPath: repoA.path), "open alpha")
    _ = try XCTUnwrap(registry.openOrFocus(repoPath: repoB.path), "open beta")
    let expectedRepos = [canonicalA, canonicalB]
    let expectedTargets = try XCTUnwrap(registry.settings.openTargets, "openTargets persisted before termination")
    try XCTAssertEqual(defaults.stringArray(forKey: ProjectWindowRegistry.openReposDefaultsKey), expectedRepos)
    try XCTAssertEqual(expectedTargets.count, 2, "two open targets persisted before termination")

    // Simulates applicationShouldTerminate followed by applicationWillTerminate on /reload or Cmd+Q.
    _ = registry.stopAllForTermination()
    try XCTAssertTrue(registry.isTerminating)
    try XCTAssertTrue(registry.controllersByRepo.isEmpty)
    try XCTAssertEqual(defaults.stringArray(forKey: ProjectWindowRegistry.openReposDefaultsKey), expectedRepos)
    try XCTAssertEqual(registry.settings.openTargets, expectedTargets)

    let secondTask = registry.stopAllForTermination()
    try XCTAssertNil(secondTask, "repeated stopAllForTermination must be a no-op")
    try XCTAssertEqual(defaults.stringArray(forKey: ProjectWindowRegistry.openReposDefaultsKey), expectedRepos, "openRepos must not be wiped")
    try XCTAssertEqual(registry.settings.openTargets, expectedTargets, "openTargets must not be wiped")

    let relaunched = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    relaunched.restoreWindowsOnLaunch(envRepo: nil)
    try XCTAssertEqual(relaunched.openRepoPaths, expectedRepos, "all open projects restored after reload")
    _ = relaunched.stopAllForTermination()
    print("PASS repeated stopAllForTermination preserves open projects")
}

@main
struct WindowNotificationsTests {
    @MainActor
    static func main() async throws {
        _ = NSApplication.shared
        try testNotificationRoutingAndIsolation()
        try testNotificationActions()
        try testLiveAgents()
        try testNotificationSubtitleFormatting()
        try testProjectDataDirResolutionAndLegacyReuse()
        try await testPeerWindowWebViewHandlersAndCleanup()
        try testPortAllocationPolicy()
        try testEqualPeerRegistryLifecycleAndPersistence()
        try testRepeatedStopAllForTerminationPreservesOpenProjects()
        try testFullScreenChromeDetachesAndRestoresUnifiedToolbar()
        try testMarkControllerActiveIdempotency()
    }
}

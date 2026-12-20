import AppKit
import Foundation
@testable import VernierShell

private func testProjectDirectoryConflictSignal() throws {
    try XCTAssertTrue(
        DeskLifecyclePolicy.isProjectDirectoryConflict(
            exitStatus: DeskLifecyclePolicy.projectDirConflictExitCode,
            logs: ""
        ),
        "dedicated exit code detects project conflict even with empty logs"
    )
    let jsonLogs = """
    starting vrn-desk
    {"vrn_error":"project_dir_conflict","message":"bound elsewhere"}
    bound elsewhere
    """
    try XCTAssertTrue(
        DeskLifecyclePolicy.isProjectDirectoryConflict(exitStatus: 1, logs: jsonLogs),
        "structured JSON marker detects project conflict"
    )
    try XCTAssertFalse(
        DeskLifecyclePolicy.isProjectDirectoryConflict(exitStatus: 1, logs: "{\"vrn_error\":\"other\"}\nfailed"),
        "unrelated structured error does not match project conflict"
    )
    try XCTAssertFalse(
        DeskLifecyclePolicy.isProjectDirectoryConflict(exitStatus: 1, logs: "{broken json}\nlisten failed"),
        "malformed JSON line is ignored cleanly"
    )
    try XCTAssertTrue(
        DeskLifecyclePolicy.isProjectDirectoryConflict(
            exitStatus: 1,
            logs: "каталог привязан к другому проекту или режиму"
        ),
        "legacy fallback matches older vrn-desk binaries"
    )
    try XCTAssertFalse(
        DeskLifecyclePolicy.isProjectDirectoryConflict(exitStatus: 1, logs: "address already in use"),
        "ordinary failure does not match conflict"
    )
    print("PASS machine-readable project conflict detection and legacy fallback")
}

@MainActor
private func testSettingsStoreAndIsolatedRegistry() throws {
    let (defaults, suite) = makeIsolatedDefaults(prefix: "com.vernier.tests.settings")
    defer { defaults.removePersistentDomain(forName: suite) }

    let store = VernierSettingsStore(defaults: defaults)
    try XCTAssertTrue(store.notificationsEnabled, "notifications default to enabled")
    store.notificationsEnabled = false
    try XCTAssertFalse(store.notificationsEnabled)
    try XCTAssertEqual(defaults.object(forKey: "vrn.desktop.notificationsEnabled") as? Bool, false)

    store.savedPort = 8911
    store.savedServerModeRaw = DeskLaunchMode.external.rawValue
    store.savedExternalURLRaw = "http://127.0.0.1:8911"
    store.lastThemeDark = true
    store.lastThemeBackgroundHex = "#111215"
    try XCTAssertEqual(store.resolvePort(env: [:]), 8911)
    try XCTAssertEqual(store.resolveServerMode(env: [:]), .external)
    try XCTAssertEqual(store.resolveExternalURL(env: [:]).absoluteString, "http://127.0.0.1:8911")
    try XCTAssertEqual(defaults.object(forKey: "vernier.lastThemeDark") as? Bool, true)
    try XCTAssertEqual(defaults.string(forKey: "vernier.lastThemeBackgroundHex"), "#111215")

    let externalRegistry = ProjectWindowRegistry(
        settings: store,
        environment: [:],
        autoStartOnOpen: false,
        directoryExists: { _ in true },
        isPortAvailable: { _ in true },
        noteOpenedDocument: { _ in },
        syncRecentDocuments: { _ in }
    )
    defer { externalRegistry.stopAllForTermination() }
    externalRegistry.restoreWindowsOnLaunch(envRepo: nil)
    try XCTAssertEqual(externalRegistry.orderedControllers.count, 1)
    try XCTAssertTrue(externalRegistry.orderedControllers[0].isExternal)
    try XCTAssertEqual(externalRegistry.orderedControllers[0].port, 8911)
    print("PASS VernierSettingsStore key compatibility and isolated registry wiring")
}

@MainActor
private func testParallelNonBlockingProcessShutdown() async throws {
    let (defaults, suite) = makeIsolatedDefaults(prefix: "com.vernier.tests.shutdown")
    defer { defaults.removePersistentDomain(forName: suite) }

    let registry = ProjectWindowRegistry(
        defaults: defaults,
        autoStartOnOpen: false,
        directoryExists: { _ in true },
        isPortAvailable: { _ in true }
    )
    let first = try XCTUnwrap(registry.openOrFocus(repoPath: "/demo/shutdown-a"))
    let second = try XCTUnwrap(registry.openOrFocus(repoPath: "/demo/shutdown-b"))

    let p1 = Process()
    p1.executableURL = URL(fileURLWithPath: "/bin/sleep")
    p1.arguments = ["30"]
    try p1.run()
    first.deskManager.childProcess = p1
    first.deskManager.ownsServer = true

    let p2 = Process()
    p2.executableURL = URL(fileURLWithPath: "/bin/sh")
    p2.arguments = ["-c", "trap '' TERM; sleep 30"]
    try p2.run()
    second.deskManager.childProcess = p2
    second.deskManager.ownsServer = true

    let start = ContinuousClock.now
    let task = registry.stopAllForTermination(graceSeconds: 0.25)
    let mainThreadElapsed = start.duration(to: ContinuousClock.now)
    try XCTAssertTrue(task != nil, "parallel shutdown schedules background task")
    try XCTAssertTrue(mainThreadElapsed < .milliseconds(250), "stopAllForTermination must not block @MainActor")
    try XCTAssertTrue(registry.controllersByRepo.isEmpty)

    await DeskProcessShutdown.waitForPending()
    try XCTAssertFalse(p1.isRunning, "SIGTERM child terminated")
    try XCTAssertFalse(p2.isRunning, "SIGKILL fallback terminated stubborn child")
    try XCTAssertFalse(DeskProcessShutdown.hasPendingTasks, "pending shutdown tasks drained")

    let delegate = VernierAppDelegate()
    try XCTAssertEqual(delegate.applicationShouldTerminate(NSApp), .terminateNow)
    print("PASS parallel non-blocking desk shutdown and SIGKILL escalation")
}

@MainActor
private func testTerminationReplyCompletesWhileMainQueueBlockedInNestedRunLoop() throws {
    let proc = Process()
    proc.executableURL = URL(fileURLWithPath: "/bin/sleep")
    proc.arguments = ["30"]
    try proc.run()

    let handle = OwnedDeskShutdownHandle(process: proc, readHandle: nil, legacyImport: nil)
    let task = DeskProcessShutdown.schedule([handle], graceSeconds: 0.5)
    try XCTAssertTrue(task != nil, "scheduled shutdown handle")

    final class ReplyBox: @unchecked Sendable {
        var repliedOnMainThread = false
    }
    let reply = ReplyBox()
    DeskProcessShutdown.notifyOnMainRunLoopWhenIdle {
        reply.repliedOnMainThread = Thread.isMainThread
        CFRunLoopStop(CFRunLoopGetMain())
    }

    // Pump CFRunLoop directly while holding the @MainActor call stack (just like AppKit's
    // nested -[NSApplication _shouldTerminate] modal run loop when NSApp.terminate runs on MainActor).
    let deadline = Date().addingTimeInterval(2.0)
    while !reply.repliedOnMainThread, Date() < deadline {
        CFRunLoopRunInMode(.defaultMode, 0.05, true)
    }

    try XCTAssertTrue(reply.repliedOnMainThread, "termination reply must fire via main CFRunLoop without deadlocking MainActor")
    try XCTAssertFalse(proc.isRunning, "child process exited before termination reply fired")
    try XCTAssertFalse(DeskProcessShutdown.hasPendingTasks, "pending shutdown tasks drained before reply")
    print("PASS termination reply delivers via CFRunLoop without MainActor deadlock")
}

@main
struct RuntimeLifecycleTests {
    @MainActor
    static func main() async throws {
        _ = NSApplication.shared
        try testProjectDirectoryConflictSignal()
        try testSettingsStoreAndIsolatedRegistry()
        try await testParallelNonBlockingProcessShutdown()
        try testTerminationReplyCompletesWhileMainQueueBlockedInNestedRunLoop()
    }
}

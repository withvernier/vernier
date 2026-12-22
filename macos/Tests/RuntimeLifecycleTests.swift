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
    let firstDesk = try XCTUnwrap(first.deskManager)
    firstDesk.childProcess = p1
    firstDesk.ownsServer = true

    let p2 = Process()
    p2.executableURL = URL(fileURLWithPath: "/bin/sh")
    p2.arguments = ["-c", "trap '' TERM; sleep 30"]
    try p2.run()
    let secondDesk = try XCTUnwrap(second.deskManager)
    secondDesk.childProcess = p2
    secondDesk.ownsServer = true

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

private func waitForPendingWithin(seconds: TimeInterval) async -> Bool {
    final class Gate: @unchecked Sendable {
        private let lock = NSLock()
        private var resumed = false

        func claim() -> Bool {
            lock.lock()
            defer { lock.unlock() }
            if resumed { return false }
            resumed = true
            return true
        }
    }

    let gate = Gate()
    return await withCheckedContinuation { continuation in
        let timeoutTask = Task.detached {
            try? await Task.sleep(nanoseconds: UInt64(max(0, seconds) * 1_000_000_000))
            if gate.claim() {
                continuation.resume(returning: false)
            }
        }
        Task.detached {
            await DeskProcessShutdown.waitForPending()
            timeoutTask.cancel()
            if gate.claim() {
                continuation.resume(returning: true)
            }
        }
    }
}

@MainActor
private func testShutdownScheduleRegistrationStress() async throws {
    let exited = Process()
    exited.executableURL = URL(fileURLWithPath: "/usr/bin/true")
    try exited.run()
    exited.waitUntilExit()
    try XCTAssertFalse(exited.isRunning, "instant helper process exited before stress loop")

    let handle = OwnedDeskShutdownHandle(process: exited, readHandle: nil, legacyImport: nil)
    for _ in 0..<200 {
        let task = DeskProcessShutdown.schedule([handle], graceSeconds: 0.05)
        try XCTAssertTrue(task != nil, "schedule returns a tracking task for non-empty handles")
    }

    let drained = await waitForPendingWithin(seconds: 3.0)
    try XCTAssertTrue(drained, "waitForPending must drain without hanging on fast-completing shutdown tasks")
    try XCTAssertFalse(DeskProcessShutdown.hasPendingTasks, "pending shutdown tasks empty after stress run")
    print("PASS DeskProcessShutdown registration stress test (200 iterations)")
}

@MainActor
private func testStopIfOwnedAsyncTrackedAcrossCallerCancellation() async throws {
    let (defaults, suite) = makeIsolatedDefaults(prefix: "com.vernier.tests.restart-stop")
    defer { defaults.removePersistentDomain(forName: suite) }

    let manager = DeskProcessManager(
        repoPath: "/demo/restart-stop",
        settings: VernierSettingsStore(defaults: defaults)
    )

    let readyPipe = Pipe()
    let proc = Process()
    proc.executableURL = URL(fileURLWithPath: "/bin/sh")
    proc.arguments = ["-c", "trap '' TERM; echo ready; exec sleep 5"]
    proc.standardOutput = readyPipe
    try proc.run()
    let readyData = try readyPipe.fileHandleForReading.read(upToCount: 6)
    try? readyPipe.fileHandleForReading.close()
    try XCTAssertEqual(String(data: readyData ?? Data(), encoding: .utf8), "ready\n", "child installed SIGTERM trap")

    manager.childProcess = proc
    manager.ownsServer = true

    let stopTask = Task { @MainActor in
        await manager.stopIfOwnedAsync(graceSeconds: 0.4)
    }

    let detachDeadline = ContinuousClock.now.advanced(by: .milliseconds(500))
    while manager.ownsServer, ContinuousClock.now < detachDeadline {
        try? await Task.sleep(nanoseconds: 5_000_000)
    }
    stopTask.cancel()

    try XCTAssertFalse(manager.ownsServer, "stopIfOwnedAsync detached owned child")
    try XCTAssertTrue(
        DeskProcessShutdown.hasPendingTasks,
        "restart stop remains tracked in DeskProcessShutdown after caller task cancellation"
    )

    let drained = await waitForPendingWithin(seconds: 3.0)
    try XCTAssertTrue(drained, "waitForPending finishes restart stop task")
    await stopTask.value

    try XCTAssertFalse(proc.isRunning, "stubborn child process killed by tracked shutdown task")
    try XCTAssertFalse(DeskProcessShutdown.hasPendingTasks, "pending shutdown tasks drained after restart stop")
    print("PASS stopIfOwnedAsync tracks shutdown in DeskProcessShutdown across caller cancellation")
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
        try await testShutdownScheduleRegistrationStress()
        try await testStopIfOwnedAsyncTrackedAcrossCallerCancellation()
    }
}

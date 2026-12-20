import AppKit
import Darwin
import Foundation

enum DeskLifecyclePolicy {
    /// Coordinated with vrn-desk shutdown order (HTTP/coordinator/runners -> db.Close -> pg_ctl fast stop).
    static let stopGraceSeconds: TimeInterval = 12.0
    /// Reset consecutive crash counter once the child stays healthy for at least this duration.
    static let stableUptimeResetSeconds: TimeInterval = 60.0
    /// Cap rapid consecutive auto-restarts before surfacing an error to the operator.
    static let maxRapidRestarts: Int = 5
    /// Brief settle delay after macOS wake before probing loopback health.
    static let wakeHealthProbeDelayNanoseconds: UInt64 = 800_000_000
    /// Dedicated exit code emitted by vrn-desk when -data is bound to another project or mode.
    static let projectDirConflictExitCode: Int32 = 78
    /// Machine-readable vrn_error code emitted as a JSON line on stderr by vrn-desk.
    static let projectDirConflictErrorCode = "project_dir_conflict"

    private struct StructuredDeskError: Decodable {
        let vrnError: String?

        enum CodingKeys: String, CodingKey {
            case vrnError = "vrn_error"
        }
    }

    static func isProjectDirectoryConflict(exitStatus: Int32, logs: String) -> Bool {
        if exitStatus == projectDirConflictExitCode {
            return true
        }
        for rawLine in logs.split(whereSeparator: \.isNewline) {
            let line = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
            guard line.hasPrefix("{"), line.hasSuffix("}"),
                  let data = line.data(using: .utf8) else { continue }
            do {
                let parsed = try JSONDecoder().decode(StructuredDeskError.self, from: data)
                if parsed.vrnError == projectDirConflictErrorCode {
                    return true
                }
            } catch {
                // Ignore unrelated JSON log lines from vrn-desk or subprocesses.
            }
        }
        // Legacy fallback for older vrn-desk binaries that predate the structured vrn_error marker.
        return logs.contains("каталог привязан к другому проекту")
    }

    static func backoffDelay(forAttempt attempt: Int) -> TimeInterval {
        let clamped = max(1, attempt)
        let seconds = pow(2.0, Double(clamped - 1))
        return min(seconds, 15.0)
    }
}

struct OwnedDeskShutdownHandle: @unchecked Sendable {
    let process: Process
    let readHandle: FileHandle?
    let legacyImport: LegacyImportRecord?
}

enum DeskProcessShutdown {
    private final class PendingState: @unchecked Sendable {
        private let lock = NSLock()
        private var tasks: [UUID: Task<Void, Never>] = [:]

        var hasPending: Bool {
            lock.lock()
            defer { lock.unlock() }
            return !tasks.isEmpty
        }

        func insert(_ id: UUID, task: Task<Void, Never>) {
            lock.lock()
            tasks[id] = task
            lock.unlock()
        }

        func remove(_ id: UUID) {
            lock.lock()
            tasks.removeValue(forKey: id)
            lock.unlock()
        }

        func snapshot() -> [Task<Void, Never>] {
            lock.lock()
            defer { lock.unlock() }
            return Array(tasks.values)
        }
    }

    private static let state = PendingState()

    nonisolated static var hasPendingTasks: Bool { state.hasPending }

    @discardableResult
    nonisolated static func schedule(
        _ handles: [OwnedDeskShutdownHandle],
        graceSeconds: TimeInterval = DeskLifecyclePolicy.stopGraceSeconds,
        pollNanoseconds: UInt64 = 50_000_000
    ) -> Task<Void, Never>? {
        guard !handles.isEmpty else { return nil }
        for handle in handles where handle.process.isRunning {
            handle.process.terminate()
        }
        let id = UUID()
        let task = Task.detached(priority: .userInitiated) {
            await terminateInParallel(
                handles,
                graceSeconds: graceSeconds,
                pollNanoseconds: pollNanoseconds,
                alreadySentTerminate: true
            )
            state.remove(id)
        }
        state.insert(id, task: task)
        return task
    }

    nonisolated static func waitForPending() async {
        while true {
            let snapshot = state.snapshot()
            if snapshot.isEmpty { return }
            for task in snapshot {
                await task.value
            }
        }
    }

    /// Awaits pending shutdown off the main executor and delivers `body` via the main
    /// CFRunLoop in `.commonModes` so AppKit's nested `_shouldTerminate` loop receives it
    /// even when `NSApp.terminate` was invoked from a `@MainActor` task or `DispatchQueue.main`.
    nonisolated static func notifyOnMainRunLoopWhenIdle(_ body: @escaping @Sendable () -> Void) {
        Task.detached(priority: .userInitiated) {
            await waitForPending()
            let mainRunLoop = CFRunLoopGetMain()
            CFRunLoopPerformBlock(mainRunLoop, CFRunLoopMode.commonModes.rawValue) {
                body()
            }
            CFRunLoopWakeUp(mainRunLoop)
        }
    }

    nonisolated static func terminateInParallel(
        _ handles: [OwnedDeskShutdownHandle],
        graceSeconds: TimeInterval = DeskLifecyclePolicy.stopGraceSeconds,
        pollNanoseconds: UInt64 = 50_000_000,
        alreadySentTerminate: Bool = false
    ) async {
        guard !handles.isEmpty else { return }
        await Task.detached(priority: .userInitiated) {
            let running = handles.filter { $0.process.isRunning }
            if !alreadySentTerminate {
                for handle in running {
                    handle.process.terminate()
                }
            }
            if !running.isEmpty {
                let deadline = ContinuousClock.now.advanced(by: .seconds(max(0, graceSeconds)))
                while ContinuousClock.now < deadline, running.contains(where: { $0.process.isRunning }) {
                    try? await Task.sleep(nanoseconds: pollNanoseconds)
                }
                for handle in running where handle.process.isRunning {
                    kill(handle.process.processIdentifier, SIGKILL)
                }
                let killDeadline = ContinuousClock.now.advanced(by: .milliseconds(250))
                while ContinuousClock.now < killDeadline, running.contains(where: { $0.process.isRunning }) {
                    try? await Task.sleep(nanoseconds: 25_000_000)
                }
            }
            for handle in handles {
                try? handle.readHandle?.close()
                if let legacyImport = handle.legacyImport {
                    LegacyDataMigrator.rollback(legacyImport)
                }
            }
        }.value
    }
}

@MainActor
final class DeskLifecycleState {
    var generation: UInt64 = 0
    var isReadyForAutoRestart = false
    var lastStartedAt: Date?
    var consecutiveCrashes = 0
    var restartTask: Task<Void, Never>?
    var pendingLegacyImport: LegacyImportRecord?

    var onChildCrashed: ((_ status: Int32, _ attempt: Int, _ maxAttempts: Int, _ delaySeconds: TimeInterval) -> Void)?
    var onAutoRestartTriggered: (() -> Void)?
    var onAutoRestartExhausted: ((_ status: Int32, _ logs: String) -> Void)?
}

@MainActor
extension DeskProcessManager {
    func resetCrashBackoff() {
        lifecycleState.restartTask?.cancel()
        lifecycleState.restartTask = nil
        lifecycleState.consecutiveCrashes = 0
    }

    func attachTerminationHandler(to proc: Process, generation: UInt64) {
        proc.terminationHandler = { [weak self] terminated in
            let status = terminated.terminationStatus
            let reason = terminated.terminationReason
            Task { @MainActor [weak self] in
                self?.handleChildTermination(generation: generation, status: status, reason: reason)
            }
        }
    }

    func markServerReadyForAutoRestart(generation: UInt64) {
        guard lifecycleState.generation == generation, ownsServer else { return }
        lifecycleState.isReadyForAutoRestart = true
        lifecycleState.lastStartedAt = Date()
    }

    func handleChildTermination(
        generation: UInt64,
        status: Int32,
        reason: Process.TerminationReason
    ) {
        guard lifecycleState.generation == generation else { return }
        guard ownsServer, lifecycleState.isReadyForAutoRestart else { return }

        ownsServer = false
        childProcess = nil
        lifecycleState.isReadyForAutoRestart = false

        let handle = childPipeReadHandle
        childPipeReadHandle = nil
        handle?.readabilityHandler = nil
        try? handle?.close()

        guard serverMode == .managed else { return }

        if let startedAt = lifecycleState.lastStartedAt,
           Date().timeIntervalSince(startedAt) >= DeskLifecyclePolicy.stableUptimeResetSeconds {
            lifecycleState.consecutiveCrashes = 0
        }
        lifecycleState.consecutiveCrashes += 1
        let attempt = lifecycleState.consecutiveCrashes

        let reasonText = reason == .uncaughtSignal ? "signal" : "exit"
        VernierLog.process.warning(
            "Desk child exited unexpectedly (\(reasonText, privacy: .public), code=\(status, privacy: .public), attempt=\(attempt, privacy: .public)/\(DeskLifecyclePolicy.maxRapidRestarts, privacy: .public))"
        )

        if attempt > DeskLifecyclePolicy.maxRapidRestarts {
            lifecycleState.restartTask?.cancel()
            lifecycleState.restartTask = nil
            lifecycleState.onAutoRestartExhausted?(status, logs.dump())
            return
        }

        let delay = DeskLifecyclePolicy.backoffDelay(forAttempt: attempt)
        lifecycleState.onChildCrashed?(status, attempt, DeskLifecyclePolicy.maxRapidRestarts, delay)

        lifecycleState.restartTask?.cancel()
        lifecycleState.restartTask = Task { @MainActor [weak self] in
            let nanos = UInt64((delay * 1_000_000_000.0).rounded())
            try? await Task.sleep(nanoseconds: nanos)
            guard let self, !Task.isCancelled else { return }
            self.lifecycleState.restartTask = nil
            self.lifecycleState.onAutoRestartTriggered?()
        }
    }

    func awaitBundledDeskStartup(
        proc: Process,
        generation: UInt64,
        helperURL: URL,
        targetURL: URL,
        selectedRepo: String,
        usingDefaultDir: Bool,
        preferIsolated: Bool,
        legacyImport: LegacyImportRecord?,
        startupDir: URL?
    ) async -> DeskStartupResult {
        var readiness = DeskStartupReadiness(directory: startupDir)
        while lifecycleState.generation == generation {
            if Task.isCancelled {
                await stopIfOwnedAsync()
                return .cancelled
            }
            if !proc.isRunning {
                let status = proc.terminationStatus
                try? await Task.sleep(nanoseconds: 60_000_000)
                guard lifecycleState.generation == generation else { return .cancelled }
                if Task.isCancelled {
                    await stopIfOwnedAsync()
                    return .cancelled
                }
                let failureLogs = logs.dump()
                await stopIfOwnedAsync()
                let isProjectMismatch = DeskLifecyclePolicy.isProjectDirectoryConflict(
                    exitStatus: status,
                    logs: failureLogs
                )
                if usingDefaultDir && !preferIsolated && isProjectMismatch {
                    let canonical = canonicalRepoPath(selectedRepo)
                    if settings.defaultDataRepo == canonical {
                        settings.defaultDataRepo = nil
                    }
                    return await spawnBundledDesk(
                        helperURL: helperURL,
                        targetURL: targetURL,
                        preferIsolated: true,
                        skipLegacyImport: true
                    )
                }
                if legacyImport != nil && isProjectMismatch {
                    return await spawnBundledDesk(
                        helperURL: helperURL,
                        targetURL: targetURL,
                        preferIsolated: preferIsolated,
                        skipLegacyImport: true
                    )
                }
                return .failed(
                    title: VernierL10n.t("desk.error.exitedTitle", args: ["status": "\(status)"]),
                    detail: VernierL10n.t("desk.error.exitedDetail"),
                    logs: failureLogs
                )
            }
            let serverReady = await Self.probeDesk(baseURL: targetURL)
            guard lifecycleState.generation == generation else { return .cancelled }
            if Task.isCancelled || !proc.isRunning { continue }
            if serverReady {
                if usingDefaultDir {
                    settings.defaultDataRepo = canonicalRepoPath(selectedRepo)
                } else if let legacyImport {
                    LegacyDataMigrator.markMigrated(legacyImport, repoPath: canonicalRepoPath(selectedRepo))
                }
                lifecycleState.pendingLegacyImport = nil
                markServerReadyForAutoRestart(generation: generation)
                return .started(targetURL)
            }
            if readiness.hasTimedOut() { break }
            try? await Task.sleep(nanoseconds: 180_000_000)
        }

        guard lifecycleState.generation == generation else { return .cancelled }
        let timeoutLogs = logs.dump()
        await stopIfOwnedAsync()
        return .failed(
            title: VernierL10n.t("desk.error.timeoutTitle"),
            detail: VernierL10n.t("desk.error.timeoutDetail", args: ["url": targetURL.absoluteString]),
            logs: timeoutLogs
        )
    }

    func detachOwnedProcessForShutdown() -> OwnedDeskShutdownHandle? {
        lifecycleState.restartTask?.cancel()
        lifecycleState.restartTask = nil
        lifecycleState.isReadyForAutoRestart = false
        lifecycleState.generation &+= 1

        let legacyImport = lifecycleState.pendingLegacyImport
        lifecycleState.pendingLegacyImport = nil

        let handle = childPipeReadHandle
        childPipeReadHandle = nil
        handle?.readabilityHandler = nil

        guard ownsServer, let proc = childProcess else {
            try? handle?.close()
            if let legacyImport { LegacyDataMigrator.rollback(legacyImport) }
            return nil
        }
        ownsServer = false
        childProcess = nil
        proc.terminationHandler = nil
        return OwnedDeskShutdownHandle(process: proc, readHandle: handle, legacyImport: legacyImport)
    }

    @discardableResult
    func stopIfOwned(graceSeconds: TimeInterval = DeskLifecyclePolicy.stopGraceSeconds) -> Task<Void, Never>? {
        guard let handle = detachOwnedProcessForShutdown() else { return nil }
        return DeskProcessShutdown.schedule([handle], graceSeconds: graceSeconds)
    }

    func stopIfOwnedAsync(graceSeconds: TimeInterval = DeskLifecyclePolicy.stopGraceSeconds) async {
        guard let handle = detachOwnedProcessForShutdown() else { return }
        if handle.process.isRunning {
            handle.process.terminate()
        }
        await DeskProcessShutdown.terminateInParallel(
            [handle],
            graceSeconds: graceSeconds,
            alreadySentTerminate: true
        )
    }
}

@MainActor
final class DeskWakeObserver {
    private var token: NSObjectProtocol?
    private var wakeTask: Task<Void, Never>?

    func start(onWake: @escaping @MainActor () async -> Void) {
        stop()
        token = NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.didWakeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.scheduleWakeCheck(onWake: onWake)
            }
        }
    }

    func stop() {
        wakeTask?.cancel()
        wakeTask = nil
        if let token {
            NSWorkspace.shared.notificationCenter.removeObserver(token)
            self.token = nil
        }
    }

    private func scheduleWakeCheck(onWake: @escaping @MainActor () async -> Void) {
        wakeTask?.cancel()
        wakeTask = Task { @MainActor [weak self] in
            try? await Task.sleep(nanoseconds: DeskLifecyclePolicy.wakeHealthProbeDelayNanoseconds)
            guard let self, !Task.isCancelled else { return }
            await onWake()
            self.wakeTask = nil
        }
    }
}

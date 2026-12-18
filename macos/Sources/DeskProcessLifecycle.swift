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

    static func backoffDelay(forAttempt attempt: Int) -> TimeInterval {
        let clamped = max(1, attempt)
        let seconds = pow(2.0, Double(clamped - 1))
        return min(seconds, 15.0)
    }
}

@MainActor
final class DeskLifecycleState {
    var generation: UInt64 = 0
    var isReadyForAutoRestart = false
    var lastStartedAt: Date?
    var consecutiveCrashes = 0
    var restartTask: Task<Void, Never>?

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
        NSLog(
            "Vernier desk child exited unexpectedly (%@, code=%d, attempt=%d/%d)",
            reasonText,
            status,
            attempt,
            DeskLifecyclePolicy.maxRapidRestarts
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
        legacyImport: LegacyImportRecord?
    ) async -> DeskStartupResult {
        // Poll up to 25 seconds (allows first-time initdb or portable PG17 bootstrap)
        let deadline = Date().addingTimeInterval(25.0)
        while Date() < deadline {
            if Task.isCancelled {
                stopIfOwned()
                if let legacyImport { LegacyDataMigrator.rollback(legacyImport) }
                return .cancelled
            }
            if !proc.isRunning {
                let status = proc.terminationStatus
                try? await Task.sleep(nanoseconds: 60_000_000)
                if Task.isCancelled {
                    stopIfOwned()
                    if let legacyImport { LegacyDataMigrator.rollback(legacyImport) }
                    return .cancelled
                }
                let failureLogs = logs.dump()
                stopIfOwned()
                let isProjectMismatch = failureLogs.contains("каталог привязан к другому проекту")
                if usingDefaultDir && !preferIsolated && isProjectMismatch {
                    let canonical = canonicalRepoPath(selectedRepo)
                    if UserDefaults.standard.string(forKey: kDeskDefaultDataRepoKey) == canonical {
                        UserDefaults.standard.removeObject(forKey: kDeskDefaultDataRepoKey)
                    }
                    return await spawnBundledDesk(
                        helperURL: helperURL,
                        targetURL: targetURL,
                        preferIsolated: true,
                        skipLegacyImport: true
                    )
                }
                if let legacyImport {
                    LegacyDataMigrator.rollback(legacyImport)
                    if isProjectMismatch {
                        return await spawnBundledDesk(
                            helperURL: helperURL,
                            targetURL: targetURL,
                            preferIsolated: preferIsolated,
                            skipLegacyImport: true
                        )
                    }
                }
                return .failed(
                    title: "Встроенный vrn-desk завершился (код \(status))",
                    detail: "Проверьте выбранный репозиторий или убедитесь, что каталог данных не занят другим процессом Vernier.",
                    logs: failureLogs
                )
            }
            if await Self.probeDesk(baseURL: targetURL) {
                if Task.isCancelled {
                    stopIfOwned()
                    if let legacyImport { LegacyDataMigrator.rollback(legacyImport) }
                    return .cancelled
                }
                if usingDefaultDir {
                    UserDefaults.standard.set(canonicalRepoPath(selectedRepo), forKey: kDeskDefaultDataRepoKey)
                } else if let legacyImport {
                    LegacyDataMigrator.markMigrated(legacyImport, repoPath: canonicalRepoPath(selectedRepo))
                }
                markServerReadyForAutoRestart(generation: generation)
                return .started(targetURL)
            }
            try? await Task.sleep(nanoseconds: 180_000_000)
        }

        let timeoutLogs = logs.dump()
        stopIfOwned()
        if let legacyImport { LegacyDataMigrator.rollback(legacyImport) }
        return .failed(
            title: "Превышено время ожидания запуска vrn-desk",
            detail: "Сервер не ответил на \(targetURL.absoluteString) за 25 секунд. Запущенный процесс был остановлен.",
            logs: timeoutLogs
        )
    }

    func stopIfOwned() {
        lifecycleState.restartTask?.cancel()
        lifecycleState.restartTask = nil
        lifecycleState.isReadyForAutoRestart = false
        lifecycleState.generation &+= 1

        let handle = childPipeReadHandle
        childPipeReadHandle = nil
        handle?.readabilityHandler = nil

        guard ownsServer, let proc = childProcess else {
            try? handle?.close()
            return
        }
        ownsServer = false
        childProcess = nil
        proc.terminationHandler = nil

        if proc.isRunning {
            proc.terminate()
            let deadline = Date().addingTimeInterval(DeskLifecyclePolicy.stopGraceSeconds)
            while proc.isRunning && Date() < deadline {
                Thread.sleep(forTimeInterval: 0.05)
            }
            if proc.isRunning {
                kill(proc.processIdentifier, SIGKILL)
            }
        }
        try? handle?.close()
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

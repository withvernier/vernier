import Foundation

struct DeskStartupReadiness {
    // Newest phase first. The helper publishes a marker only after entering the
    // phase, and updates the backup marker only while the dump is growing.
    private static let phases = ["complete", "migrate", "verify", "backup"]
    private let directory: URL?
    private let readyTimeout: Duration
    private let idleTimeout: Duration
    private var phase = DeskStartupReadiness.phases.count
    private var lastGrowth = Date.distantPast
    private var deadline: SuspendingClock.Instant

    init(
        directory: URL?,
        now: SuspendingClock.Instant = SuspendingClock().now,
        readyTimeout: Duration = .seconds(25),
        idleTimeout: Duration = .seconds(15 * 60)
    ) {
        self.directory = directory
        self.readyTimeout = readyTimeout
        self.idleTimeout = idleTimeout
        deadline = now.advanced(by: readyTimeout)
    }

    static func makeProgressDirectory() -> URL? {
        let fm = FileManager.default
        let directory = fm.temporaryDirectory.appendingPathComponent("vrn-desk-startup-\(UUID().uuidString)")
        do {
            try fm.createDirectory(at: directory, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
            return directory
        } catch {
            return nil
        }
    }

    mutating func hasTimedOut(at now: SuspendingClock.Instant = SuspendingClock().now) -> Bool {
        observeProgress(at: now)
        return now >= deadline
    }

    private func migrationTimeout(_ directory: URL) -> Duration {
        let marker = directory.appendingPathComponent("migration-idle-ms")
        guard let raw = try? String(contentsOf: marker, encoding: .utf8),
              let milliseconds = Int64(raw), (1_000...86_400_000).contains(milliseconds)
        else { return idleTimeout }
        return .milliseconds(milliseconds)
    }

    private mutating func observeProgress(at now: SuspendingClock.Instant) {
        guard let directory else { return }
        for (rank, name) in Self.phases.enumerated() {
            guard rank <= phase else { return }
            let path = directory.appendingPathComponent(name).path
            guard let attributes = try? FileManager.default.attributesOfItem(atPath: path),
                  attributes[.type] as? FileAttributeType == .typeDirectory,
                  let modified = attributes[.modificationDate] as? Date else { continue }
            if rank == phase && (name != "backup" || modified <= lastGrowth) { return }
            phase = rank
            lastGrowth = modified
            deadline = now.advanced(by: name == "complete" ? readyTimeout : migrationTimeout(directory))
            return
        }
    }
}

import Foundation

@main
struct DeskStartupTests {
    static func main() throws {
        let fm = FileManager.default
        guard let directory = DeskStartupReadiness.makeProgressDirectory() else {
            fatalError("Cannot create a private startup directory")
        }
        defer { try? fm.removeItem(at: directory) }
        let now = SuspendingClock().now
        var readiness = DeskStartupReadiness(
            directory: directory, now: now, readyTimeout: .seconds(2), idleTimeout: .seconds(10)
        )
        var quiet = readiness
        precondition(quiet.hasTimedOut(at: now.advanced(by: .seconds(2))), "quiet startup expires")

        let backup = directory.appendingPathComponent("backup")
        try fm.createDirectory(at: backup, withIntermediateDirectories: false)
        precondition(!readiness.hasTimedOut(at: now.advanced(by: .seconds(2))), "backup extends startup")
        try fm.setAttributes([.modificationDate: Date(timeIntervalSinceNow: 10)], ofItemAtPath: backup.path)
        precondition(!readiness.hasTimedOut(at: now.advanced(by: .seconds(11))), "a growing dump extends startup")
        precondition(!readiness.hasTimedOut(at: now.advanced(by: .seconds(12))), "growth extends the previous deadline")
        var stalled = readiness
        precondition(stalled.hasTimedOut(at: now.advanced(by: .seconds(21))), "a stalled dump expires")

        let idle = directory.appendingPathComponent("migration-idle-ms")
        try "31000".write(to: idle, atomically: true, encoding: .utf8)
        var configured = DeskStartupReadiness(directory: directory, now: now)
        precondition(!configured.hasTimedOut(at: now))
        precondition(!configured.hasTimedOut(at: now.advanced(by: .seconds(30))))
        precondition(configured.hasTimedOut(at: now.advanced(by: .seconds(31))))
        let complete = directory.appendingPathComponent("complete")
        try fm.createDirectory(at: complete, withIntermediateDirectories: false)
        precondition(!readiness.hasTimedOut(at: now.advanced(by: .seconds(20))), "HTTP can start after migration")
        precondition(readiness.hasTimedOut(at: now.advanced(by: .seconds(22))), "ordinary HTTP deadline resumes")
        print("DeskStartupTests passed")
    }
}

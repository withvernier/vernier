import Foundation

enum VernierAgentProcessProbe {
    struct DeskProcessRow: Sendable {
        let pid: Int32
        let ppid: Int32
        let stat: String
        let comm: String
    }

    private static let ignoredDeskChildProcessNames: Set<String> = [
        "postgres", "pg_ctl", "initdb", "pg_isready", "pg_config", "pg_dump", "pg_restore", "psql",
        "llama-server",
        "git", "git-remote-https", "git-remote-http", "ssh", "lsof", "ps", "osascript", "open", "afplay",
    ]

    static func parseProcessTable(_ output: String) -> [DeskProcessRow] {
        var rows: [DeskProcessRow] = []
        for rawLine in output.split(whereSeparator: \.isNewline) {
            let trimmed = rawLine.trimmingCharacters(in: .whitespaces)
            guard !trimmed.isEmpty else { continue }
            let parts = trimmed.split(maxSplits: 3, omittingEmptySubsequences: true, whereSeparator: { $0.isWhitespace })
            guard parts.count == 4, let pid = Int32(parts[0]), let ppid = Int32(parts[1]) else { continue }
            rows.append(
                DeskProcessRow(
                    pid: pid,
                    ppid: ppid,
                    stat: String(parts[2]),
                    comm: String(parts[3]).trimmingCharacters(in: .whitespaces)
                )
            )
        }
        return rows
    }

    static func normalizedProcessName(_ comm: String) -> String {
        URL(fileURLWithPath: comm)
            .lastPathComponent
            .lowercased()
            .trimmingCharacters(in: CharacterSet(charactersIn: "()"))
    }

    static func countDeskChildAgentProcesses(
        in rows: [DeskProcessRow],
        appPID: Int32,
        bundlePath: String,
        resolvedBundlePath: String
    ) -> Int {
        let bundledDeskPaths = Set([
            URL(fileURLWithPath: bundlePath).appendingPathComponent("Contents/Helpers/vrn-desk").path,
            URL(fileURLWithPath: resolvedBundlePath).appendingPathComponent("Contents/Helpers/vrn-desk").path,
        ])
        var deskPIDs: Set<Int32> = []
        for row in rows where !row.stat.hasPrefix("Z") {
            let name = normalizedProcessName(row.comm)
            if (row.ppid == appPID && name == "vrn-desk") || bundledDeskPaths.contains(row.comm) {
                deskPIDs.insert(row.pid)
            }
        }
        guard !deskPIDs.isEmpty else { return 0 }

        var count = 0
        for row in rows where deskPIDs.contains(row.ppid) && !row.stat.hasPrefix("Z") {
            if row.comm.lowercased().hasPrefix("postgres:") { continue }
            let name = normalizedProcessName(row.comm)
            if !name.isEmpty && !ignoredDeskChildProcessNames.contains(name) {
                count += 1
            }
        }
        return count
    }

    static func inspectDeskChildAgentProcessCount(
        appPID: Int32,
        bundlePath: String,
        resolvedBundlePath: String
    ) -> Int {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/bin/ps")
        proc.arguments = ["-axo", "pid=,ppid=,stat=,comm="]
        let pipe = Pipe()
        proc.standardOutput = pipe
        proc.standardError = FileHandle.nullDevice
        do {
            try proc.run()
            try? pipe.fileHandleForWriting.close()
            let data = pipe.fileHandleForReading.readDataToEndOfFile()
            try? pipe.fileHandleForReading.close()
            proc.waitUntilExit()
            guard proc.terminationStatus == 0, let output = String(data: data, encoding: .utf8) else { return 0 }
            let rows = parseProcessTable(output)
            return countDeskChildAgentProcesses(
                in: rows,
                appPID: appPID,
                bundlePath: bundlePath,
                resolvedBundlePath: resolvedBundlePath
            )
        } catch {
            try? pipe.fileHandleForWriting.close()
            try? pipe.fileHandleForReading.close()
            return 0
        }
    }
}

extension VernierAppDelegate {
    func uiReportedActiveRunsCount() -> Int {
        windowRegistry.orderedControllers.reduce(0) { sum, controller in
            sum + max(controller.menuActiveRunItems.count, controller.statusReportedActiveRunsCount ?? 0)
        }
    }

    func resolveActiveAgentRunsCount() async -> Int {
        let uiCount = uiReportedActiveRunsCount()
        guard windowRegistry.hasRunningManagedDesk else {
            return uiCount
        }
        let appPID = ProcessInfo.processInfo.processIdentifier
        let bundlePath = Bundle.main.bundlePath
        let resolvedBundlePath = Bundle.main.bundleURL.resolvingSymlinksInPath().path
        let procCount = await Task.detached(priority: .userInitiated) {
            VernierAgentProcessProbe.inspectDeskChildAgentProcessCount(
                appPID: appPID,
                bundlePath: bundlePath,
                resolvedBundlePath: resolvedBundlePath
            )
        }.value
        return max(uiCount, procCount)
    }

    func formatActiveRunsCount(_ count: Int, locale: String? = nil) -> String {
        VernierL10n.formatActiveRunsCount(count, locale: locale)
    }
}

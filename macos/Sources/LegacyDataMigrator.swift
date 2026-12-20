import CryptoKit
import Darwin
import Foundation

struct LegacyImportRecord: Sendable {
    let legacyDir: String
    let targetDir: String
    let copiedItems: [String]
}

enum LegacyDataMigrator {
    static let markerFileName = "desk.v1"
    static let pgDirName = "postgres"
    static let pgVersionRelPath = "postgres/PG_VERSION"
    static let postmasterPIDRelPath = "postgres/postmaster.pid"
    static let lockFileName = "desk.lock"
    static let migrationMarkerName = ".migrated-per-repo"
    static let tokenFileNames = ["operator.token", "connector.token"]
    static let probeArtifactNames = ["postgres.log", "desk.lock"]

    static func canonicalPath(_ path: String) -> String {
        URL(fileURLWithPath: path).standardizedFileURL.resolvingSymlinksInPath().standardizedFileURL.path
    }

    static func sha256HexPrefix(_ value: String, byteCount: Int) -> String {
        SHA256.hash(data: Data(value.utf8))
            .prefix(max(0, byteCount))
            .map { String(format: "%02x", $0) }
            .joined()
    }

    static func isolatedDataPath(for canonicalRepo: String, home: String) -> String {
        let hash12 = sha256HexPrefix(canonicalRepo, byteCount: 6)
        let baseName = URL(fileURLWithPath: canonicalRepo).lastPathComponent
        let cleanSlug = String(baseName.map {
            ($0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-" || $0 == "_")) ? $0 : "-"
        }).trimmingCharacters(in: CharacterSet(charactersIn: "-"))
        let slug = cleanSlug.isEmpty ? "repo" : String(cleanSlug.prefix(16))
        let named = "\(home)/.vernier/repos/\(slug)-\(hash12)"
        // Keep dataDir well below macOS Unix domain socket sun_path limit (104 bytes).
        return named.utf8.count <= 78 ? named : "\(home)/.vernier/r/\(hash12)"
    }

    static func ensurePrivateDirectory(_ path: String, fm: FileManager = .default) throws {
        let url = URL(fileURLWithPath: path, isDirectory: true)
        try fm.createDirectory(at: url, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: path)
    }

    static func isTargetUninitialized(_ targetDir: String, fm: FileManager = .default) -> Bool {
        let markerPath = "\(targetDir)/\(markerFileName)"
        let pgVersionPath = "\(targetDir)/\(pgVersionRelPath)"
        let pgDirPath = "\(targetDir)/\(pgDirName)"
        return !fm.fileExists(atPath: markerPath)
            && !fm.fileExists(atPath: pgVersionPath)
            && !fm.fileExists(atPath: pgDirPath)
    }

    static func hasValidLegacyDB(in legacyDir: String, fm: FileManager = .default) -> Bool {
        isRegularFile("\(legacyDir)/\(markerFileName)", fm: fm)
            && isRealDirectory("\(legacyDir)/\(pgDirName)", fm: fm)
            && isRegularFile("\(legacyDir)/\(pgVersionRelPath)", fm: fm)
    }

    static func hasMigrationMarker(in legacyDir: String, fm: FileManager = .default) -> Bool {
        fm.fileExists(atPath: "\(legacyDir)/\(migrationMarkerName)")
    }

    static func processExecutablePath(pid: pid_t) -> String? {
        guard pid > 0 else { return nil }
        var buffer = [CChar](repeating: 0, count: Int(MAXPATHLEN) * 4)
        let length = Darwin.proc_pidpath(pid, &buffer, UInt32(buffer.count))
        guard length > 0 else { return nil }
        let bytes = buffer.prefix(Int(length)).map { UInt8(bitPattern: $0) }
        return String(decoding: bytes, as: UTF8.self)
    }

    static func isPostgresExecutablePath(_ path: String) -> Bool {
        let name = URL(fileURLWithPath: path).lastPathComponent.lowercased()
        return name == "postgres" || name == "postmaster"
    }

    static func parsePostmasterPID(from raw: String) -> pid_t? {
        guard let firstLine = raw.split(whereSeparator: \.isNewline).first,
              let pid = Int32(firstLine.trimmingCharacters(in: .whitespacesAndNewlines)),
              pid != 0,
              pid != Int32.min else {
            return nil
        }
        let effective: pid_t = pid < 0 ? -pid : pid
        return effective > 0 ? effective : nil
    }

    static func hasLivePostmaster(in legacyDir: String, fm: FileManager = .default) -> Bool {
        let pidPath = "\(legacyDir)/\(postmasterPIDRelPath)"
        if fm.fileExists(atPath: pidPath) {
            guard let raw = try? String(contentsOfFile: pidPath, encoding: .utf8),
                  let effectivePID = parsePostmasterPID(from: raw) else {
                // Fail-closed: if postmaster.pid exists but cannot be parsed, assume live.
                return true
            }
            let alive = Darwin.kill(effectivePID, 0) == 0
            let err = errno
            if alive || err == EPERM {
                // Verify executable path via proc_pidpath to guard against PID recycling.
                if let execPath = processExecutablePath(pid: effectivePID) {
                    if isPostgresExecutablePath(execPath) {
                        return true
                    }
                    // Recycled PID belongs to an unrelated executable; fall through to desk.lock check.
                } else {
                    // Fail-closed when process exists but its path cannot be inspected.
                    return true
                }
            } else if err != ESRCH {
                return true
            }
        }
        return isDeskLockHeld(in: legacyDir, fm: fm)
    }

    static func importLegacyIfNeeded(
        from legacyDir: String,
        to targetDir: String,
        fm: FileManager = .default
    ) throws -> LegacyImportRecord? {
        let canonicalLegacy = canonicalPath(legacyDir)
        let canonicalTarget = canonicalPath(targetDir)
        guard canonicalLegacy != canonicalTarget else { return nil }
        guard isTargetUninitialized(canonicalTarget, fm: fm) else { return nil }
        guard hasValidLegacyDB(in: canonicalLegacy, fm: fm) else { return nil }
        guard !hasMigrationMarker(in: canonicalLegacy, fm: fm) else { return nil }
        guard !hasLivePostmaster(in: canonicalLegacy, fm: fm) else { return nil }

        let parentDir = (canonicalTarget as NSString).deletingLastPathComponent
        let targetName = (canonicalTarget as NSString).lastPathComponent
        try ensurePrivateDirectory(parentDir, fm: fm)

        let stagingDir = "\(parentDir)/.\(targetName).staging-\(UUID().uuidString.prefix(8))"
        try ensurePrivateDirectory(stagingDir, fm: fm)
        var promoted = false
        defer {
            if !promoted, fm.fileExists(atPath: stagingDir) {
                try? fm.removeItem(atPath: stagingDir)
            }
        }

        var copied: [String] = []
        let srcPG = "\(canonicalLegacy)/\(pgDirName)"
        let stagedPG = "\(stagingDir)/\(pgDirName)"
        try fm.copyItem(atPath: srcPG, toPath: stagedPG)
        copied.append(pgDirName)

        // Remove stale postmaster.pid from the staged copy only (never touch legacyDir).
        let stagedPID = "\(stagingDir)/\(postmasterPIDRelPath)"
        if fm.fileExists(atPath: stagedPID) {
            try fm.removeItem(atPath: stagedPID)
        }
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: stagedPG)

        let srcMarker = "\(canonicalLegacy)/\(markerFileName)"
        let stagedMarker = "\(stagingDir)/\(markerFileName)"
        try fm.copyItem(atPath: srcMarker, toPath: stagedMarker)
        copied.append(markerFileName)
        try fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: stagedMarker)
        syncFileDurable(atPath: stagedMarker)

        for tokenName in tokenFileNames {
            let srcToken = "\(canonicalLegacy)/\(tokenName)"
            let stagedToken = "\(stagingDir)/\(tokenName)"
            guard isRegularFile(srcToken, fm: fm), !fm.fileExists(atPath: stagedToken) else {
                continue
            }
            try fm.copyItem(atPath: srcToken, toPath: stagedToken)
            copied.append(tokenName)
            try fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: stagedToken)
            syncFileDurable(atPath: stagedToken)
        }

        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: stagingDir)
        syncDirectory(atPath: stagingDir)

        do {
            try promoteStagingDirectory(stagingDir, to: canonicalTarget, items: copied, fm: fm)
            promoted = true
            try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: canonicalTarget)
            syncDirectory(atPath: canonicalTarget)
            syncDirectory(atPath: parentDir)
            return LegacyImportRecord(
                legacyDir: canonicalLegacy,
                targetDir: canonicalTarget,
                copiedItems: copied
            )
        } catch {
            rollback(
                LegacyImportRecord(legacyDir: canonicalLegacy, targetDir: canonicalTarget, copiedItems: copied),
                fm: fm
            )
            throw error
        }
    }

    static func isSafeRollbackTarget(_ targetDir: String, legacyDir: String, home: String) -> Bool {
        let canonicalTarget = canonicalPath(targetDir)
        let canonicalLegacy = canonicalPath(legacyDir)
        let canonicalHome = canonicalPath(home)
        return !canonicalTarget.isEmpty
            && canonicalTarget != "/"
            && canonicalTarget != canonicalHome
            && canonicalTarget != canonicalLegacy
    }

    static func rollback(_ record: LegacyImportRecord, fm: FileManager = .default) {
        let canonicalTarget = canonicalPath(record.targetDir)
        let home = fm.homeDirectoryForCurrentUser.path
        guard isSafeRollbackTarget(canonicalTarget, legacyDir: record.legacyDir, home: home) else {
            return
        }

        let toRemove = Set(record.copiedItems + probeArtifactNames + tokenFileNames)
        for name in toRemove {
            let path = "\(canonicalTarget)/\(name)"
            if fm.fileExists(atPath: path) || (try? fm.attributesOfItem(atPath: path)) != nil {
                try? fm.removeItem(atPath: path)
            }
        }
    }

    static func markMigrated(_ record: LegacyImportRecord, repoPath: String, fm: FileManager = .default) {
        let markerPath = "\(record.legacyDir)/\(migrationMarkerName)"
        let payload = Data("target=\(record.targetDir)\nrepo=\(repoPath)\n".utf8)
        do {
            try writeFileDurable(payload, toPath: markerPath, permissions: 0o600, fm: fm)
        } catch {
            // Best-effort marker write; do not disrupt an already running server.
        }
    }

    static func promotionOrder(for items: [String]) -> [String] {
        items.filter { $0 != markerFileName } + items.filter { $0 == markerFileName }
    }

    private static func promoteStagingDirectory(
        _ stagingDir: String,
        to targetDir: String,
        items: [String],
        fm: FileManager
    ) throws {
        // Fast path: atomic directory rename replaces missing or empty targetDir in one syscall.
        if Darwin.rename(stagingDir, targetDir) == 0 {
            return
        }
        let renameErr = errno
        guard renameErr == ENOTEMPTY || renameErr == EEXIST else {
            throw NSError(
                domain: NSPOSIXErrorDomain,
                code: Int(renameErr),
                userInfo: [NSLocalizedDescriptionKey: String(cString: strerror(renameErr))]
            )
        }

        // Fallback when targetDir already contains unrelated/probe files: move staged items
        // atomically with desk.v1 last so the marker commits the migration.
        try ensurePrivateDirectory(targetDir, fm: fm)
        for item in promotionOrder(for: items) {
            let src = "\(stagingDir)/\(item)"
            let dst = "\(targetDir)/\(item)"
            guard fm.fileExists(atPath: src) else { continue }
            if Darwin.rename(src, dst) != 0 {
                let err = errno
                throw NSError(
                    domain: NSPOSIXErrorDomain,
                    code: Int(err),
                    userInfo: [NSLocalizedDescriptionKey: String(cString: strerror(err))]
                )
            }
        }
        try? fm.removeItem(atPath: stagingDir)
    }

    static func writeFileDurable(
        _ data: Data,
        toPath path: String,
        permissions: mode_t = 0o600,
        fm: FileManager = .default
    ) throws {
        let parentDir = (path as NSString).deletingLastPathComponent
        let baseName = (path as NSString).lastPathComponent
        let tmpPath = "\(parentDir)/.\(baseName).tmp-\(UUID().uuidString.prefix(8))"

        let fd = Darwin.open(tmpPath, O_WRONLY | O_CREAT | O_EXCL, permissions)
        if fd < 0 {
            let err = errno
            throw NSError(domain: NSPOSIXErrorDomain, code: Int(err), userInfo: [
                NSLocalizedDescriptionKey: String(cString: strerror(err))
            ])
        }

        var fdOpen = true
        var moved = false
        defer {
            if fdOpen {
                _ = Darwin.close(fd)
            }
            if !moved {
                try? fm.removeItem(atPath: tmpPath)
            }
        }

        _ = Darwin.fchmod(fd, permissions)
        try data.withUnsafeBytes { rawBuf in
            guard let base = rawBuf.baseAddress else { return }
            var written = 0
            while written < rawBuf.count {
                let n = Darwin.write(fd, base.advanced(by: written), rawBuf.count - written)
                if n < 0 {
                    let err = errno
                    if err == EINTR { continue }
                    throw NSError(domain: NSPOSIXErrorDomain, code: Int(err), userInfo: [
                        NSLocalizedDescriptionKey: String(cString: strerror(err))
                    ])
                }
                written += n
            }
        }
        if Darwin.fcntl(fd, F_FULLFSYNC) != 0 {
            _ = Darwin.fsync(fd)
        }
        fdOpen = false
        if Darwin.close(fd) != 0 {
            let err = errno
            throw NSError(domain: NSPOSIXErrorDomain, code: Int(err), userInfo: [
                NSLocalizedDescriptionKey: String(cString: strerror(err))
            ])
        }
        if Darwin.rename(tmpPath, path) != 0 {
            let err = errno
            throw NSError(domain: NSPOSIXErrorDomain, code: Int(err), userInfo: [
                NSLocalizedDescriptionKey: String(cString: strerror(err))
            ])
        }
        moved = true
        syncDirectory(atPath: parentDir)
    }

    private static func syncFileDurable(atPath path: String) {
        let fd = Darwin.open(path, O_RDONLY)
        guard fd >= 0 else { return }
        defer { _ = Darwin.close(fd) }
        if Darwin.fcntl(fd, F_FULLFSYNC) != 0 {
            _ = Darwin.fsync(fd)
        }
    }

    private static func syncDirectory(atPath path: String) {
        syncFileDurable(atPath: path)
    }

    private static func isRegularFile(_ path: String, fm: FileManager) -> Bool {
        guard let attrs = try? fm.attributesOfItem(atPath: path),
              let fileType = attrs[.type] as? FileAttributeType else {
            return false
        }
        return fileType == .typeRegular
    }

    private static func isRealDirectory(_ path: String, fm: FileManager) -> Bool {
        guard let attrs = try? fm.attributesOfItem(atPath: path),
              let fileType = attrs[.type] as? FileAttributeType else {
            return false
        }
        return fileType == .typeDirectory
    }

    private static func isDeskLockHeld(in legacyDir: String, fm: FileManager) -> Bool {
        let lockPath = "\(legacyDir)/\(lockFileName)"
        guard fm.fileExists(atPath: lockPath) else { return false }
        let fd = Darwin.open(lockPath, O_RDONLY | O_EXLOCK | O_NONBLOCK)
        if fd < 0 {
            return true
        }
        Darwin.close(fd)
        return false
    }
}

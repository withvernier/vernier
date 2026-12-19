import Darwin
import Foundation

private struct TestFailure: Error, CustomStringConvertible {
    let message: String
    var description: String { message }
}

private final class TestHarness {
    private var passed = 0
    private var failed = 0

    func run(_ name: String, _ body: () throws -> Void) {
        do {
            try body()
            passed += 1
            print("PASS \(name)")
        } catch {
            failed += 1
            fputs("FAIL \(name): \(error)\n", stderr)
        }
    }

    func finish() -> Int32 {
        print("Summary: \(passed) passed, \(failed) failed")
        return failed == 0 ? 0 : 1
    }
}

private func XCTAssertTrue(
    _ condition: Bool,
    _ message: String = "expected true",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if !condition {
        throw TestFailure(message: "\(file):\(line): \(message)")
    }
}

private func XCTAssertFalse(
    _ condition: Bool,
    _ message: String = "expected false",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if condition {
        throw TestFailure(message: "\(file):\(line): \(message)")
    }
}

private func XCTAssertEqual<T: Equatable>(
    _ actual: T,
    _ expected: T,
    _ label: String = "",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if actual != expected {
        let prefix = label.isEmpty ? "" : "\(label): "
        throw TestFailure(message: "\(file):\(line): \(prefix)expected \(expected), got \(actual)")
    }
}

private func XCTAssertNil<T>(
    _ value: T?,
    _ message: String = "expected nil",
    file: StaticString = #fileID,
    line: UInt = #line
) throws {
    if let value {
        throw TestFailure(message: "\(file):\(line): \(message) (got \(value))")
    }
}

private func XCTUnwrap<T>(
    _ value: T?,
    _ message: String = "expected non-nil value",
    file: StaticString = #fileID,
    line: UInt = #line
) throws -> T {
    guard let value else {
        throw TestFailure(message: "\(file):\(line): \(message)")
    }
    return value
}

private func withTempDir(_ body: (URL) throws -> Void) throws {
    let fm = FileManager.default
    let root = fm.temporaryDirectory.appendingPathComponent(
        "vrn-swift-tests-\(UUID().uuidString)",
        isDirectory: true
    )
    try fm.createDirectory(at: root, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: root) }
    try body(root)
}

private func posixPermissions(of path: String) throws -> Int {
    let attrs = try FileManager.default.attributesOfItem(atPath: path)
    let perms = try XCTUnwrap(attrs[.posixPermissions] as? NSNumber, "missing posixPermissions for \(path)")
    return perms.intValue & 0o777
}

private func seedLegacyDB(at dir: URL, withStalePID: Bool = true, withTokens: Bool = true) throws {
    let fm = FileManager.default
    let pgDir = dir.appendingPathComponent("postgres", isDirectory: true)
    try fm.createDirectory(at: pgDir, withIntermediateDirectories: true)
    try Data("17\n".utf8).write(to: pgDir.appendingPathComponent("PG_VERSION"))
    try Data("v1\n".utf8).write(to: dir.appendingPathComponent("desk.v1"))
    if withStalePID {
        try Data("999999\n/tmp/pg\n".utf8).write(to: pgDir.appendingPathComponent("postmaster.pid"))
    }
    if withTokens {
        try Data("op-secret".utf8).write(to: dir.appendingPathComponent("operator.token"))
        try Data("conn-secret".utf8).write(to: dir.appendingPathComponent("connector.token"))
    }
}

private func testLogRingBuffer() throws {
    let ring = LogRingBuffer(limit: 3)
    try XCTAssertEqual(ring.count, 0, "initial count")
    try XCTAssertEqual(ring.dump(), "", "initial dump")

    ring.append("   \r\n\n")
    try XCTAssertEqual(ring.count, 1, "spaces line kept, empty lines dropped")

    ring.clear()
    ring.append("\n\r\n")
    try XCTAssertEqual(ring.count, 0, "empty chunks ignored")

    ring.append("one\r\ntwo\nthree\nfour")
    try XCTAssertEqual(ring.count, 3, "ring truncated to limit")
    try XCTAssertEqual(ring.dump(), "two\nthree\nfour", "oldest line evicted")

    ring.append("five")
    try XCTAssertEqual(ring.dump(), "three\nfour\nfive", "incremental eviction")

    ring.clear()
    try XCTAssertEqual(ring.count, 0, "cleared count")
    try XCTAssertEqual(ring.dump(), "", "cleared dump")

    let zeroRing = LogRingBuffer(limit: -5)
    zeroRing.append("ignored")
    try XCTAssertEqual(zeroRing.count, 0, "negative limit clamped to 0")
}

private func testURLHostAndPortHelpers() throws {
    try XCTAssertEqual(
        DeskProcessHelpers.validatedHTTPURL("http://127.0.0.1:8791")?.absoluteString,
        "http://127.0.0.1:8791"
    )
    try XCTAssertEqual(
        DeskProcessHelpers.validatedHTTPURL("HTTPS://desk.example.com/ui")?.host,
        "desk.example.com"
    )
    try XCTAssertNil(DeskProcessHelpers.validatedHTTPURL("ftp://127.0.0.1:21"), "reject ftp")
    try XCTAssertNil(DeskProcessHelpers.validatedHTTPURL("file:///tmp/x"), "reject file")
    try XCTAssertNil(DeskProcessHelpers.validatedHTTPURL("http://"), "reject missing host")
    try XCTAssertNil(DeskProcessHelpers.validatedHTTPURL("localhost:8791"), "reject bare host")

    try XCTAssertTrue(DeskProcessHelpers.isLoopbackHost("127.0.0.1"), "ipv4 loopback")
    try XCTAssertTrue(DeskProcessHelpers.isLoopbackHost(" LOCALHOST "), "localhost trimmed/cased")
    try XCTAssertTrue(DeskProcessHelpers.isLoopbackHost("::1"), "ipv6 loopback")
    try XCTAssertTrue(DeskProcessHelpers.isLoopbackHost("[::1]"), "bracketed ipv6 loopback")
    try XCTAssertFalse(DeskProcessHelpers.isLoopbackHost(nil), "nil host")
    try XCTAssertFalse(DeskProcessHelpers.isLoopbackHost("0.0.0.0"), "wildcard not loopback")
    try XCTAssertFalse(DeskProcessHelpers.isLoopbackHost("192.168.1.5"), "lan ip not loopback")

    try XCTAssertEqual(DeskProcessHelpers.effectivePort(for: URL(string: "http://127.0.0.1:8791")!), 8791)
    try XCTAssertEqual(DeskProcessHelpers.effectivePort(for: URL(string: "http://example.com")!), 80)
    try XCTAssertEqual(DeskProcessHelpers.effectivePort(for: URL(string: "https://example.com")!), 443)
}

private func testConfigurationResolvers() throws {
    try XCTAssertEqual(
        DeskProcessHelpers.resolveServerMode(envURL: "http://127.0.0.1:9000", savedMode: "managed"),
        .external
    )
    try XCTAssertEqual(
        DeskProcessHelpers.resolveServerMode(envURL: "   ", savedMode: "external"),
        .external
    )
    try XCTAssertEqual(DeskProcessHelpers.resolveServerMode(envURL: nil, savedMode: "unknown"), .managed)

    try XCTAssertEqual(DeskProcessHelpers.resolvePort(envPort: "9001", sharedPort: "9456", savedPort: 8800), 9001)
    try XCTAssertEqual(DeskProcessHelpers.resolvePort(envPort: nil, sharedPort: "9456", savedPort: 8800), 9456)
    try XCTAssertEqual(DeskProcessHelpers.resolvePort(envPort: "bad", sharedPort: "80", savedPort: 8800), 8800)
    try XCTAssertEqual(DeskProcessHelpers.resolvePort(envPort: "9001", savedPort: 8800), 9001)
    try XCTAssertEqual(DeskProcessHelpers.resolvePort(envPort: "80", savedPort: 8800), 8800)
    try XCTAssertEqual(DeskProcessHelpers.resolvePort(envPort: "bad", savedPort: 70000), 8791)
    try XCTAssertEqual(DeskProcessHelpers.resolvePort(envPort: nil, savedPort: 1023), 8791)

    try XCTAssertEqual(
        DeskProcessHelpers.resolveExternalURL(
            envURL: " https://env.local:8443 ",
            savedURL: "http://saved.local:8080",
            fallbackPort: 8791
        ).absoluteString,
        "https://env.local:8443"
    )
    try XCTAssertEqual(
        DeskProcessHelpers.resolveExternalURL(
            envURL: "ftp://invalid",
            savedURL: "http://saved.local:8080",
            fallbackPort: 8791
        ).absoluteString,
        "http://saved.local:8080"
    )
    try XCTAssertEqual(
        DeskProcessHelpers.resolveExternalURL(envURL: nil, savedURL: "bad", fallbackPort: 8899).absoluteString,
        "http://127.0.0.1:8899"
    )

    try XCTAssertEqual(DeskProcessHelpers.resolveRepoPath(envRepo: " /repo/env ", savedRepo: "/repo/saved"), "/repo/env")
    try XCTAssertEqual(DeskProcessHelpers.resolveRepoPath(envRepo: "  ", savedRepo: " /repo/saved "), "/repo/saved")
    try XCTAssertEqual(DeskProcessHelpers.resolveRepoPath(envRepo: nil, savedRepo: nil), "")

    let merged = DeskProcessHelpers.mergeRecentRepos(existing: ["/a", "/b", "/c"], adding: "/b", limit: 3)
    try XCTAssertEqual(merged, ["/b", "/a", "/c"])
    let capped = DeskProcessHelpers.mergeRecentRepos(existing: ["/a", "/b", "/c"], adding: "/d", limit: 2)
    try XCTAssertEqual(capped, ["/d", "/a"])

    try XCTAssertTrue(DeskProcessHelpers.isDiskImagePath(bundlePath: "/Volumes/Vernier/Vernier.app", resolvedPath: "/tmp"))
    try XCTAssertTrue(DeskProcessHelpers.isDiskImagePath(bundlePath: "/tmp/link", resolvedPath: "/Volumes/Vernier/Vernier.app"))
    try XCTAssertFalse(DeskProcessHelpers.isDiskImagePath(bundlePath: "/Applications/Vernier.app", resolvedPath: "/Applications/Vernier.app"))
}

private func testArgumentsEnvironmentAndProbeHelpers() throws {
    let demoArgs = DeskProcessHelpers.buildDeskArguments(
        port: 8791,
        dataDir: "/tmp/demo",
        selectedRepo: "",
        devLiveUIDir: true,
        liveUIIndexExists: { _ in true }
    )
    try XCTAssertEqual(demoArgs, ["-port", "8791", "-data", "/tmp/demo", "-notify=false"])

    let liveUIArgs = DeskProcessHelpers.buildDeskArguments(
        port: 8792,
        dataDir: "/tmp/data",
        selectedRepo: "/work/vernier",
        devLiveUIDir: true,
        liveUIIndexExists: { $0 == "/work/vernier/internal/desk/ui/dist/index.html" }
    )
    try XCTAssertEqual(
        liveUIArgs,
        ["-port", "8792", "-data", "/tmp/data", "-notify=false", "-project", "-repo", "/work/vernier", "-ui-dir", "/work/vernier/internal/desk/ui/dist"]
    )

    let missingUIArgs = DeskProcessHelpers.buildDeskArguments(
        port: 8792,
        dataDir: "/tmp/data",
        selectedRepo: "/work/vernier",
        devLiveUIDir: true,
        liveUIIndexExists: { _ in false }
    )
    try XCTAssertFalse(missingUIArgs.contains("-ui-dir"), "omit -ui-dir when index.html missing")

    let bundledEnv = DeskProcessHelpers.buildChildEnvironment(
        baseEnv: ["PATH": "/custom/bin"],
        home: "/Users/test",
        bundledPostgresBinPath: "/App/Contents/Helpers/postgres/bin"
    )
    try XCTAssertNil(bundledEnv["VRN_PG_BIN"])
    try XCTAssertNil(bundledEnv["VRN_PG_AUTO_DOWNLOAD"], "do not set auto-download with bundled pg")
    try XCTAssertTrue(bundledEnv["PATH"]?.hasPrefix("/App/Contents/Helpers/postgres/bin:/Users/test/.local/bin:") == true)
    try XCTAssertTrue(bundledEnv["PATH"]?.hasSuffix(":/custom/bin") == true)

    let overrideEnv = DeskProcessHelpers.buildChildEnvironment(
        baseEnv: ["VRN_PG_BIN": "/custom/postgres/bin"],
        home: "/Users/test",
        bundledPostgresBinPath: "/App/Contents/Helpers/postgres/bin"
    )
    try XCTAssertEqual(overrideEnv["VRN_PG_BIN"], "/custom/postgres/bin")

    let fallbackEnv = DeskProcessHelpers.buildChildEnvironment(
        baseEnv: ["VRN_PG_AUTO_DOWNLOAD": "0"],
        home: "/Users/test",
        bundledPostgresBinPath: nil
    )
    try XCTAssertEqual(fallbackEnv["VRN_PG_AUTO_DOWNLOAD"], "0")

    let autoDownloadEnv = DeskProcessHelpers.buildChildEnvironment(
        baseEnv: [:],
        home: "/Users/test",
        bundledPostgresBinPath: nil
    )
    try XCTAssertEqual(autoDownloadEnv["VRN_PG_AUTO_DOWNLOAD"], "1")

    let rebuildEnv = DeskProcessHelpers.buildRebuildEnvironment(
        baseEnv: ["PATH": "/extra"],
        home: "/Users/test",
        appBundlePath: "/Applications/Vernier.app",
        appPID: 101,
        deskPID: 202
    )
    try XCTAssertEqual(rebuildEnv["VERNIER_APP_DST"], "/Applications/Vernier.app")
    try XCTAssertEqual(rebuildEnv["VERNIER_WAIT_PID"], "101")
    try XCTAssertEqual(rebuildEnv["VERNIER_WAIT_DESK_PID"], "202")
    try XCTAssertTrue(rebuildEnv["PATH"]?.hasPrefix("/Users/test/.bun/bin:/Users/test/.local/bin:/Users/test/go/bin:") == true)

    let found = DeskProcessHelpers.findRebuildRepo(
        candidates: ["", "/nope", "/ok/repo"],
        hasSyncScript: { $0 == "/ok/repo/macos/sync-app.sh" }
    )
    try XCTAssertEqual(found, "/ok/repo")

    try XCTAssertEqual(DeskProcessHelpers.tailLines("a\nb\nc\nd", maxLines: 2), "c\nd")
    try XCTAssertEqual(DeskProcessHelpers.tailLines("", maxLines: 4), "")

    try XCTAssertTrue(DeskProcessHelpers.isVernierProbeResponse(statusCode: 200, body: "<title>Vernier</title>"))
    try XCTAssertTrue(DeskProcessHelpers.isVernierProbeResponse(statusCode: 204, body: "vrn-boot-splash"))
    try XCTAssertFalse(DeskProcessHelpers.isVernierProbeResponse(statusCode: 500, body: "<title>Vernier</title>"))
    try XCTAssertFalse(DeskProcessHelpers.isVernierProbeResponse(statusCode: 200, body: "<title>Other</title>"))
    try XCTAssertFalse(DeskProcessHelpers.isVernierProbeResponse(statusCode: 200, body: nil))
}

private func testDataDirPlanResolution() throws {
    let home = "/Users/dev"
    let id: (String) -> String = { $0 }

    let demo = DeskProcessHelpers.resolveDataDirPlan(
        repo: "   ",
        home: home,
        preferIsolated: false,
        defaultRepo: nil,
        hasIsolatedPostgres: false,
        hasDefaultPostgres: false,
        canonicalizer: id
    )
    try XCTAssertEqual(demo.path, "/Users/dev/.vernier-demo")
    try XCTAssertEqual(demo.directoriesToEnsure, ["/Users/dev/.vernier-demo"])
    try XCTAssertFalse(demo.isIsolated, "demo is not isolated")

    let freshDefault = DeskProcessHelpers.resolveDataDirPlan(
        repo: "/work/alpha",
        home: home,
        preferIsolated: false,
        defaultRepo: nil,
        hasIsolatedPostgres: false,
        hasDefaultPostgres: false,
        canonicalizer: id
    )
    try XCTAssertEqual(freshDefault.path, "/Users/dev/.vernier")
    try XCTAssertFalse(freshDefault.isIsolated, "first repo uses default dir")

    let mismatch = DeskProcessHelpers.resolveDataDirPlan(
        repo: "/work/beta",
        home: home,
        preferIsolated: false,
        defaultRepo: "/work/alpha",
        hasIsolatedPostgres: false,
        hasDefaultPostgres: true,
        canonicalizer: id
    )
    let expectedBeta = LegacyDataMigrator.isolatedDataPath(for: "/work/beta", home: home)
    try XCTAssertEqual(mismatch.path, expectedBeta)
    try XCTAssertTrue(mismatch.isIsolated, "second repo gets isolated dir")
    try XCTAssertEqual(mismatch.directoriesToEnsure.count, 3)

    let existingIsolated = DeskProcessHelpers.resolveDataDirPlan(
        repo: "/work/beta",
        home: home,
        preferIsolated: false,
        defaultRepo: nil,
        hasIsolatedPostgres: true,
        hasDefaultPostgres: false,
        canonicalizer: id
    )
    try XCTAssertEqual(existingIsolated.path, expectedBeta)
    try XCTAssertTrue(existingIsolated.isIsolated, "existing isolated pg wins when default has none")

    let preferred = DeskProcessHelpers.resolveDataDirPlan(
        repo: "/work/alpha",
        home: home,
        preferIsolated: true,
        defaultRepo: "/work/alpha",
        hasIsolatedPostgres: false,
        hasDefaultPostgres: true,
        canonicalizer: id
    )
    try XCTAssertTrue(preferred.isIsolated, "preferIsolated overrides matching defaultRepo")
}

private func testLegacyPathAndPermissions() throws {
    try withTempDir { root in
        let fm = FileManager.default
        let realRepo = root.appendingPathComponent("real-repo", isDirectory: true)
        try fm.createDirectory(at: realRepo, withIntermediateDirectories: true)
        let linkRepo = root.appendingPathComponent("repo-link")
        try fm.createSymbolicLink(at: linkRepo, withDestinationURL: realRepo)

        let canonicalReal = LegacyDataMigrator.canonicalPath(realRepo.path)
        let canonicalDirectLink = LegacyDataMigrator.canonicalPath(linkRepo.path)
        let canonicalLink = LegacyDataMigrator.canonicalPath(linkRepo.path + "/./sub/..")
        try XCTAssertEqual(canonicalDirectLink, canonicalReal, "direct symlink canonicalized")
        try XCTAssertEqual(canonicalLink, canonicalReal, "symlink with relative segments canonicalized")

        let path1 = LegacyDataMigrator.isolatedDataPath(for: "/work/My Repo!@#", home: "/Users/a")
        let path2 = LegacyDataMigrator.isolatedDataPath(for: "/work/My Repo!@#", home: "/Users/a")
        try XCTAssertEqual(path1, path2, "isolatedDataPath deterministic")
        try XCTAssertTrue(path1.contains("/.vernier/repos/My-Repo-"), "sanitized slug in path")

        let fallbackSlug = LegacyDataMigrator.isolatedDataPath(for: "/work/!!!", home: "/Users/a")
        try XCTAssertTrue(fallbackSlug.contains("/.vernier/repos/repo-"), "empty slug falls back to repo")

        let longHome = "/Users/" + String(repeating: "a", count: 55)
        let shortFallback = LegacyDataMigrator.isolatedDataPath(for: "/work/vernier-long-project-name", home: longHome)
        try XCTAssertTrue(shortFallback.contains("/.vernier/r/"), "sun_path length guard uses /r/ fallback")
        try XCTAssertTrue(shortFallback.utf8.count < 104, "short fallback stays below sun_path limit")

        let privDir = root.appendingPathComponent("nested/private", isDirectory: true)
        try fm.createDirectory(at: privDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o755])
        try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: privDir.path)
        try LegacyDataMigrator.ensurePrivateDirectory(privDir.path, fm: fm)
        try XCTAssertEqual(try posixPermissions(of: privDir.path), 0o700, "tightened existing dir to 0700")

        let freshPriv = root.appendingPathComponent("brand-new/dir", isDirectory: true)
        try LegacyDataMigrator.ensurePrivateDirectory(freshPriv.path, fm: fm)
        try XCTAssertEqual(try posixPermissions(of: freshPriv.path), 0o700, "created fresh dir with 0700")
    }
}

private func testPostmasterAndSafetyHelpers() throws {
    try XCTAssertEqual(LegacyDataMigrator.parsePostmasterPID(from: "4242\n/data/pg\n"), 4242)
    try XCTAssertEqual(LegacyDataMigrator.parsePostmasterPID(from: "  -5120 \n"), 5120)
    try XCTAssertNil(LegacyDataMigrator.parsePostmasterPID(from: "0\n"), "reject zero pid")
    try XCTAssertNil(LegacyDataMigrator.parsePostmasterPID(from: "\(Int32.min)\n"), "reject Int32.min")
    try XCTAssertNil(LegacyDataMigrator.parsePostmasterPID(from: "not-a-pid"), "reject non-numeric")
    try XCTAssertNil(LegacyDataMigrator.parsePostmasterPID(from: ""), "reject empty")

    try XCTAssertTrue(LegacyDataMigrator.isPostgresExecutablePath("/opt/homebrew/bin/postgres"))
    try XCTAssertTrue(LegacyDataMigrator.isPostgresExecutablePath("/usr/local/bin/POSTMASTER"))
    try XCTAssertFalse(LegacyDataMigrator.isPostgresExecutablePath("/usr/bin/swift"))

    try XCTAssertEqual(
        LegacyDataMigrator.promotionOrder(for: ["desk.v1", "postgres", "operator.token"]),
        ["postgres", "operator.token", "desk.v1"]
    )

    try XCTAssertFalse(LegacyDataMigrator.isSafeRollbackTarget("/", legacyDir: "/tmp/leg", home: "/Users/u"))
    try XCTAssertFalse(LegacyDataMigrator.isSafeRollbackTarget("/Users/u", legacyDir: "/tmp/leg", home: "/Users/u"))
    try XCTAssertFalse(LegacyDataMigrator.isSafeRollbackTarget("/tmp/leg", legacyDir: "/tmp/leg", home: "/Users/u"))
    try XCTAssertTrue(LegacyDataMigrator.isSafeRollbackTarget("/tmp/iso", legacyDir: "/tmp/leg", home: "/Users/u"))

    try withTempDir { root in
        let fm = FileManager.default
        let legacy = root.appendingPathComponent("legacy", isDirectory: true)
        try seedLegacyDB(at: legacy, withStalePID: true, withTokens: false)
        try XCTAssertFalse(LegacyDataMigrator.hasLivePostmaster(in: legacy.path, fm: fm), "stale pid not live")

        let pidFile = legacy.appendingPathComponent("postgres/postmaster.pid")
        try Data("\(getpid())\n".utf8).write(to: pidFile)
        try XCTAssertFalse(LegacyDataMigrator.hasLivePostmaster(in: legacy.path, fm: fm), "recycled non-pg pid ignored")

        try Data("corrupt-pid\n".utf8).write(to: pidFile)
        try XCTAssertTrue(LegacyDataMigrator.hasLivePostmaster(in: legacy.path, fm: fm), "corrupt pid fails closed")
        try fm.removeItem(at: pidFile)

        let lockPath = legacy.appendingPathComponent("desk.lock").path
        let fd = Darwin.open(lockPath, O_CREAT | O_RDWR | O_EXLOCK | O_NONBLOCK, 0o600)
        try XCTAssertTrue(fd >= 0, "acquired test desk.lock")
        defer { Darwin.close(fd) }
        try XCTAssertTrue(LegacyDataMigrator.hasLivePostmaster(in: legacy.path, fm: fm), "held desk.lock blocks migration")
    }
}

private func testLegacyMigrationLifecycleAndIdempotency() throws {
    try withTempDir { root in
        let fm = FileManager.default
        let legacy = root.appendingPathComponent("legacy", isDirectory: true)
        let target = root.appendingPathComponent("repos/project-a", isDirectory: true)
        try seedLegacyDB(at: legacy, withStalePID: true, withTokens: true)

        try XCTAssertTrue(LegacyDataMigrator.hasValidLegacyDB(in: legacy.path, fm: fm), "legacy db valid")
        try XCTAssertTrue(LegacyDataMigrator.isTargetUninitialized(target.path, fm: fm), "target uninitialized")

        let selfImport = try LegacyDataMigrator.importLegacyIfNeeded(from: legacy.path, to: legacy.path, fm: fm)
        try XCTAssertNil(selfImport, "same legacy and target is no-op")

        let record = try XCTUnwrap(
            try LegacyDataMigrator.importLegacyIfNeeded(from: legacy.path, to: target.path, fm: fm),
            "expected successful legacy import"
        )

        try XCTAssertFalse(LegacyDataMigrator.isTargetUninitialized(target.path, fm: fm), "target now initialized")
        try XCTAssertTrue(fm.fileExists(atPath: target.appendingPathComponent("postgres/PG_VERSION").path))
        try XCTAssertFalse(fm.fileExists(atPath: target.appendingPathComponent("postgres/postmaster.pid").path))
        try XCTAssertTrue(fm.fileExists(atPath: legacy.appendingPathComponent("postgres/postmaster.pid").path))
        try XCTAssertEqual(try posixPermissions(of: target.path), 0o700, "target dir 0700")
        try XCTAssertEqual(try posixPermissions(of: target.appendingPathComponent("postgres").path), 0o700, "postgres dir 0700")
        try XCTAssertEqual(try posixPermissions(of: target.appendingPathComponent("desk.v1").path), 0o600, "desk.v1 0600")
        try XCTAssertEqual(try posixPermissions(of: target.appendingPathComponent("operator.token").path), 0o600)
        try XCTAssertEqual(try posixPermissions(of: target.appendingPathComponent("connector.token").path), 0o600)

        let second = try LegacyDataMigrator.importLegacyIfNeeded(from: legacy.path, to: target.path, fm: fm)
        try XCTAssertNil(second, "already initialized target skipped")

        LegacyDataMigrator.markMigrated(record, repoPath: "/work/project-a", fm: fm)
        try XCTAssertTrue(LegacyDataMigrator.hasMigrationMarker(in: legacy.path, fm: fm), "migration marker written")
        try XCTAssertEqual(try posixPermissions(of: legacy.appendingPathComponent(".migrated-per-repo").path), 0o600)

        let secondTarget = root.appendingPathComponent("repos/project-b", isDirectory: true)
        let afterMarker = try LegacyDataMigrator.importLegacyIfNeeded(from: legacy.path, to: secondTarget.path, fm: fm)
        try XCTAssertNil(afterMarker, "migration marker prevents repeat import")
    }
}

private func testLegacyFallbackRollbackAndDurableWrite() throws {
    try withTempDir { root in
        let fm = FileManager.default
        let legacy = root.appendingPathComponent("legacy", isDirectory: true)
        let target = root.appendingPathComponent("repos/existing-target", isDirectory: true)
        try seedLegacyDB(at: legacy, withStalePID: false, withTokens: true)

        try fm.createDirectory(at: target, withIntermediateDirectories: true)
        let probeLog = target.appendingPathComponent("postgres.log")
        try Data("probe\n".utf8).write(to: probeLog)

        let record = try XCTUnwrap(
            try LegacyDataMigrator.importLegacyIfNeeded(from: legacy.path, to: target.path, fm: fm),
            "expected fallback promotion to succeed"
        )
        try XCTAssertTrue(fm.fileExists(atPath: probeLog.path), "existing probe file preserved during fallback")
        try XCTAssertTrue(fm.fileExists(atPath: target.appendingPathComponent("desk.v1").path))

        LegacyDataMigrator.rollback(record, fm: fm)
        try XCTAssertFalse(fm.fileExists(atPath: target.appendingPathComponent("desk.v1").path))
        try XCTAssertFalse(fm.fileExists(atPath: target.appendingPathComponent("postgres").path))
        try XCTAssertFalse(fm.fileExists(atPath: probeLog.path))
        try XCTAssertTrue(fm.fileExists(atPath: legacy.appendingPathComponent("desk.v1").path))

        let durablePath = root.appendingPathComponent("state.txt").path
        try LegacyDataMigrator.writeFileDurable(Data("first".utf8), toPath: durablePath, permissions: 0o600, fm: fm)
        try XCTAssertEqual(try String(contentsOfFile: durablePath, encoding: .utf8), "first")
        try XCTAssertEqual(try posixPermissions(of: durablePath), 0o600)

        try LegacyDataMigrator.writeFileDurable(Data("second".utf8), toPath: durablePath, permissions: 0o600, fm: fm)
        try XCTAssertEqual(try String(contentsOfFile: durablePath, encoding: .utf8), "second")
        let leftovers = try fm.contentsOfDirectory(atPath: root.path).filter { $0.contains(".tmp-") }
        try XCTAssertTrue(leftovers.isEmpty, "no temporary files left behind")
    }
}

private func testPeerRepoIsolationDeterminism() throws {
    try withTempDir { root in
        let fm = FileManager.default
        let repoA = root.appendingPathComponent("peer-alpha", isDirectory: true)
        let repoB = root.appendingPathComponent("peer-beta", isDirectory: true)
        let linkA = root.appendingPathComponent("peer-alpha-link")
        try fm.createDirectory(at: repoA, withIntermediateDirectories: true)
        try fm.createDirectory(at: repoB, withIntermediateDirectories: true)
        try fm.createSymbolicLink(at: linkA, withDestinationURL: repoA)

        let canonA = LegacyDataMigrator.canonicalPath(repoA.path)
        let canonLinkA = LegacyDataMigrator.canonicalPath(linkA.path)
        let canonB = LegacyDataMigrator.canonicalPath(repoB.path)
        try XCTAssertEqual(canonLinkA, canonA, "symlink resolves to same peer canonical repo")
        try XCTAssertTrue(canonA != canonB, "distinct peer repos have distinct canonical paths")

        let dataA = LegacyDataMigrator.isolatedDataPath(for: canonA, home: "/Users/dev")
        let dataLinkA = LegacyDataMigrator.isolatedDataPath(for: canonLinkA, home: "/Users/dev")
        let dataB = LegacyDataMigrator.isolatedDataPath(for: canonB, home: "/Users/dev")
        try XCTAssertEqual(dataA, dataLinkA, "peer isolatedDataPath identical via symlink")
        try XCTAssertTrue(dataA != dataB, "distinct peer repos use distinct isolated data dirs")

        let planA = DeskProcessHelpers.resolveDataDirPlan(
            repo: canonA, home: "/Users/dev", preferIsolated: true,
            defaultRepo: nil, hasIsolatedPostgres: false, hasDefaultPostgres: false, canonicalizer: { $0 }
        )
        let planB = DeskProcessHelpers.resolveDataDirPlan(
            repo: canonB, home: "/Users/dev", preferIsolated: true,
            defaultRepo: nil, hasIsolatedPostgres: false, hasDefaultPostgres: false, canonicalizer: { $0 }
        )
        try XCTAssertEqual(planA.path, dataA)
        try XCTAssertEqual(planB.path, dataB)
        try XCTAssertTrue(planA.isIsolated && planB.isIsolated)
    }
}

@main
enum DeskProcessTestRunner {
    static func main() {
        let harness = TestHarness()
        harness.run("LogRingBuffer", testLogRingBuffer)
        harness.run("URLHostAndPortHelpers", testURLHostAndPortHelpers)
        harness.run("ConfigurationResolvers", testConfigurationResolvers)
        harness.run("ArgumentsEnvironmentAndProbeHelpers", testArgumentsEnvironmentAndProbeHelpers)
        harness.run("DataDirPlanResolution", testDataDirPlanResolution)
        harness.run("LegacyPathAndPermissions", testLegacyPathAndPermissions)
        harness.run("PostmasterAndSafetyHelpers", testPostmasterAndSafetyHelpers)
        harness.run("LegacyMigrationLifecycleAndIdempotency", testLegacyMigrationLifecycleAndIdempotency)
        harness.run("LegacyFallbackRollbackAndDurableWrite", testLegacyFallbackRollbackAndDurableWrite)
        harness.run("PeerRepoIsolationDeterminism", testPeerRepoIsolationDeterminism)
        exit(harness.finish())
    }
}

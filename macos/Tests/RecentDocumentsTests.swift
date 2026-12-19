import AppKit
import Darwin
import Foundation
@testable import VernierShell

private struct TestFailure: Error, CustomStringConvertible {
    let message: String
    var description: String { message }
}

private final class TestHarness {
    private var passed = 0
    private var failed = 0

    @MainActor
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
        "vrn-recents-tests-\(UUID().uuidString)",
        isDirectory: true
    )
    try fm.createDirectory(at: root, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: root) }
    try body(root)
}

private func testNormalizeFolderURLs() throws {
    try withTempDir { root in
        let fm = FileManager.default
        let repoA = root.appendingPathComponent("alpha", isDirectory: true)
        let repoB = root.appendingPathComponent("beta", isDirectory: true)
        let linkToA = root.appendingPathComponent("alpha-link")
        let regularFile = root.appendingPathComponent("README.md")
        let missingDir = root.appendingPathComponent("does-not-exist", isDirectory: true)

        try fm.createDirectory(at: repoA, withIntermediateDirectories: true)
        try fm.createDirectory(at: repoB, withIntermediateDirectories: true)
        try fm.createSymbolicLink(at: linkToA, withDestinationURL: repoA)
        try Data("hello".utf8).write(to: regularFile)

        let canonicalA = LegacyDataMigrator.canonicalPath(repoA.path)
        let canonicalB = LegacyDataMigrator.canonicalPath(repoB.path)

        let inputURLs: [URL] = [
            try XCTUnwrap(URL(string: "https://example.com/repo")),
            try XCTUnwrap(URL(string: "vernier://open/alpha")),
            regularFile,
            missingDir,
            repoA,
            linkToA,
            repoA.appendingPathComponent("."),
            repoB,
            repoB,
        ]
        let normalized = VernierRecentDocuments.normalizeFolderURLs(inputURLs)
        try XCTAssertEqual(normalized, [canonicalA, canonicalB], "accepts real dirs, rejects files/non-file/missing, deduplicates")
    }

    let stubbed = VernierRecentDocuments.normalizeFolderURLs(
        [
            URL(fileURLWithPath: "/virtual/a/"),
            URL(fileURLWithPath: "/virtual/missing"),
            URL(fileURLWithPath: "/virtual/a"),
            try XCTUnwrap(URL(string: "ftp://host/dir")),
        ],
        directoryExists: { $0.hasPrefix("/virtual/a") },
        canonicalizer: { $0.hasSuffix("/") ? String($0.dropLast()) : $0 }
    )
    try XCTAssertEqual(stubbed, ["/virtual/a"], "pure headless stubbed normalization")
}

private func testClosedRecentRepos() throws {
    try withTempDir { root in
        let fm = FileManager.default
        let repoA = root.appendingPathComponent("alpha", isDirectory: true)
        let repoB = root.appendingPathComponent("beta", isDirectory: true)
        let repoC = root.appendingPathComponent("gamma", isDirectory: true)
        let linkToA = root.appendingPathComponent("alpha-link")
        let plainFile = root.appendingPathComponent("notes.txt")
        let missing = root.appendingPathComponent("deleted-repo")

        try fm.createDirectory(at: repoA, withIntermediateDirectories: true)
        try fm.createDirectory(at: repoB, withIntermediateDirectories: true)
        try fm.createDirectory(at: repoC, withIntermediateDirectories: true)
        try fm.createSymbolicLink(at: linkToA, withDestinationURL: repoA)
        try Data("note".utf8).write(to: plainFile)

        let canonicalB = LegacyDataMigrator.canonicalPath(repoB.path)
        let canonicalC = LegacyDataMigrator.canonicalPath(repoC.path)

        let closed = VernierRecentDocuments.closedRecentRepos(
            allRecents: [repoC.path, repoA.path, missing.path, plainFile.path, repoB.path, repoC.path],
            openRepos: [linkToA.path]
        )
        try XCTAssertEqual(closed, [canonicalC, canonicalB], "excludes open canonical repos, drops missing/files, preserves recency order")

        let noneClosed = VernierRecentDocuments.closedRecentRepos(
            allRecents: [repoA.path, linkToA.path],
            openRepos: [repoA.path]
        )
        try XCTAssertEqual(noneClosed, [], "returns empty when all recents are open")
    }
}

private func testBuildDockMenuEntries() throws {
    let existing: Set<String> = [
        "/Users/dev/work/alpha",
        "/Users/dev/work/beta",
        "/Users/dev/work/gamma",
    ]
    let canonicalize: (String) -> String = { raw in
        raw == "/Users/dev/work/alpha-alias" ? "/Users/dev/work/alpha" : raw
    }

    let entries = VernierRecentDocuments.buildDockMenuEntries(
        openRepos: ["/Users/dev/work/alpha", "/Users/dev/work/alpha-alias"],
        allRecents: [
            "/Users/dev/work/gamma",
            "/Users/dev/work/alpha-alias",
            "/Users/dev/work/deleted",
            "/Users/dev/work/beta",
            "/Users/dev/work/gamma",
        ],
        directoryExists: { existing.contains(canonicalize($0)) },
        canonicalizer: canonicalize,
        home: "/Users/dev"
    )

    try XCTAssertEqual(entries.openWindows, [
        DockMenuRepoEntry(
            path: "/Users/dev/work/alpha",
            displayName: "alpha",
            displayPath: "~/work/alpha",
            isOpen: true
        ),
    ], "open windows deduplicated with abbreviated display path")

    try XCTAssertEqual(entries.closedRecents, [
        DockMenuRepoEntry(
            path: "/Users/dev/work/gamma",
            displayName: "gamma",
            displayPath: "~/work/gamma",
            isOpen: false
        ),
        DockMenuRepoEntry(
            path: "/Users/dev/work/beta",
            displayName: "beta",
            displayPath: "~/work/beta",
            isOpen: false
        ),
    ], "closed recents exclude open repos and preserve recency order")
}

@MainActor
private func testMakeDockMenuAndEmptyPersistence() throws {
    try withTempDir { root in
        let fm = FileManager.default
        let repoA = root.appendingPathComponent("team-a/service", isDirectory: true)
        let repoB = root.appendingPathComponent("team-b/service", isDirectory: true)
        try fm.createDirectory(at: repoA, withIntermediateDirectories: true)
        try fm.createDirectory(at: repoB, withIntermediateDirectories: true)

        let suite = "com.vernier.tests.recents.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }

        let registry = ProjectWindowRegistry(
            defaults: defaults,
            autoStartOnOpen: false,
            isPortAvailable: { _ in true }
        )
        _ = try XCTUnwrap(registry.openOrFocus(repoPath: repoA.path))
        let second = try XCTUnwrap(registry.openOrFocus(repoPath: repoB.path))
        defer { registry.stopAllForTermination() }

        let delegate = VernierAppDelegate()
        let menu = VernierRecentDocuments.makeDockMenu(registry: registry, target: delegate, locale: "ru")
        let titles = menu.items.map(\.title)
        try XCTAssertTrue(titles.contains("Открытые окна"), "dock menu lists open windows section")
        try XCTAssertTrue(titles.contains("service — team-a"), "disambiguates duplicate folder name A")
        try XCTAssertTrue(titles.contains("service — team-b"), "disambiguates duplicate folder name B")
        try XCTAssertTrue(titles.contains("Открыть репозиторий…"), "dock menu includes open repository action")

        let enMenu = VernierRecentDocuments.makeDockMenu(registry: registry, target: delegate, locale: "en")
        let enTitles = enMenu.items.map(\.title)
        try XCTAssertTrue(enTitles.contains("Open Windows"), "English dock menu lists open windows section")
        try XCTAssertTrue(enTitles.contains("Open Repository…"), "English dock menu includes open repository action")

        for dockMenu in [menu, enMenu] {
            for item in dockMenu.items {
                if item.action == nil {
                    try XCTAssertTrue(item.image == nil, "Dock section headings have no icon")
                } else {
                    try XCTAssertTrue(item.image?.isTemplate == true, "adaptive Dock symbol for \(item.title)")
                }
            }
        }
        let activeItem = try XCTUnwrap(menu.items.first { ($0.representedObject as? String) == second.repoPath })
        try XCTAssertEqual(activeItem.state, .on, "active window marked in dock menu")

        // Explicit empty persisted openRepos list does not resurrect legacy repoPath.
        let (emptyDefaults, emptySuite) = { () -> (UserDefaults, String) in
            let name = "com.vernier.tests.empty.\(UUID().uuidString)"
            let ud = UserDefaults(suiteName: name)!
            ud.removePersistentDomain(forName: name)
            return (ud, name)
        }()
        defer { emptyDefaults.removePersistentDomain(forName: emptySuite) }
        emptyDefaults.set([String](), forKey: ProjectWindowRegistry.openReposDefaultsKey)
        emptyDefaults.set(repoA.path, forKey: "vrn.desktop.repoPath")
        let loaded = ProjectWindowRegistry.loadPersistedOpenRepos(defaults: emptyDefaults, envRepo: nil)
        try XCTAssertEqual(loaded, [], "explicitly closed all windows yields empty persisted list")
    }
}

private func testInfoPlistDocumentTypes(plistPath: String) throws {
    let data = try Data(contentsOf: URL(fileURLWithPath: plistPath))
    let raw = try PropertyListSerialization.propertyList(from: data, options: [], format: nil)
    let dict = try XCTUnwrap(raw as? [String: Any], "Info.plist root must be a dictionary")
    let schemes = try XCTUnwrap(dict["CFBundleURLTypes"] as? [[String: Any]])
    try XCTAssertEqual(schemes.first?["CFBundleURLSchemes"] as? [String], ["vernier"])
    let docTypes = try XCTUnwrap(dict["CFBundleDocumentTypes"] as? [[String: Any]], "CFBundleDocumentTypes missing")
    try XCTAssertFalse(docTypes.isEmpty, "CFBundleDocumentTypes must not be empty")

    let folderEntry = try XCTUnwrap(
        docTypes.first { entry in
            let types = entry["LSItemContentTypes"] as? [String] ?? []
            return types.contains("public.folder")
        },
        "CFBundleDocumentTypes must register public.folder"
    )
    try XCTAssertEqual(folderEntry["CFBundleTypeName"] as? String, "Repository Folder", "CFBundleTypeName")
    try XCTAssertEqual(folderEntry["CFBundleTypeRole"] as? String, "Viewer", "CFBundleTypeRole")
    try XCTAssertEqual(folderEntry["LSHandlerRank"] as? String, "Alternate", "LSHandlerRank")
}

private func testAutomationRoutes() throws {
    let key = VernierRoute.projectKey("/private/alpha")
    let task = VernierRoute(.task(123), project: key)
    try XCTAssertEqual(task.url?.absoluteString, "vernier://task/123?project=\(key)")
    let draft = try XCTUnwrap(VernierDraft(title: "It’s + & # ?", body: "Строка\n🚀 \"' </script>"))
    for route in [task, VernierRoute(.show, project: key), VernierRoute(.search),
                  VernierRoute(.compose(draft)), VernierRoute(.compose(draft), project: key)] {
        let url = try XCTUnwrap(route.url)
        try XCTAssertEqual(VernierRoute.parse(url), route)
        try XCTAssertFalse(url.absoluteString.contains("alpha"))
    }
    for kind in ["entity", "diff", "spec"] {
        try XCTAssertEqual(VernierRoute.sheetTask("\(kind):VRN-123"), 123)
    }
    for invalid in ["doc:VRN-1", "entity:MAIL-1", "entity:VRN-1:VRN-2", "spec:VRN-01", "diff:VRN-0"] {
        try XCTAssertTrue(VernierRoute.sheetTask(invalid) == nil)
    }
    try XCTAssertEqual(VernierRoute.parse(try XCTUnwrap(URL(string: "vernier://task/42"))), VernierRoute(.task(42)))
}

private func testBlockedLinks() throws {
    let key = VernierRoute.projectKey("/private/beta")
    for value in [
        "file:///tmp", "https://task/42", "javascript:alert(1)", "vernier:///task/42",
        "vernier://task/0", "vernier://task/-1", "vernier://task/9007199254740992",
        "vernier://task/42/", "vernier://task/../42", "vernier://task/%34%32",
        "vernier://task/42%2Fetc", "vernier://t%61sk/42", "vernier://task/42#msg-1",
        "vernier://user:pass@task/42", "vernier://task:8791/42", "vernier://task:/42",
        "vernier://task/42?project=/tmp", "vernier://show?project=", "vernier://show?project=\(key)0",
        "vernier://show?project=\(key)&project=\(key)", "vernier://new?title=x&%74itle=y",
        "vernier://new?files=file:///etc", "vernier://new?body=%00", "vernier://new?title=%0A",
        "vernier://new?submit=true", "vernier://new?title=" + String(repeating: "a", count: 161),
        "vernier://open?url=http://localhost", "vernier://search/foo", "vernier://search?cmd=refresh"
    ] {
        let url = try XCTUnwrap(URL(string: value))
        try XCTAssertTrue(VernierRoute.parse(url) == nil, value)
    }
}

private func testSharedAttachments() throws {
    let limit = String(repeating: "🚀", count: 160)
    try XCTAssertTrue(VernierDraft(title: limit, body: "") != nil)
    try XCTAssertTrue(VernierDraft(title: limit + "a", body: "") == nil)
    let source = "a\tb 👩‍💻"
    let shared = try XCTUnwrap(VernierDraft.shared(title: source, body: source, files: []))
    try XCTAssertEqual(shared.title, "a b 👩‍💻")
    try XCTAssertEqual(shared.body, source)
    let long = String(repeating: "👩‍💻", count: 120)
    let fallback = try XCTUnwrap(VernierDraft.shared(title: long, body: long, files: []))
    try XCTAssertEqual(fallback.body, long)
    try XCTAssertEqual(fallback.title, "")
    try XCTAssertTrue(VernierDraft.shared(title: "x", body: "\u{0}", files: []) == nil)
    try withTempDir { root in
        let file = root.appendingPathComponent("пример.txt")
        let symlink = root.appendingPathComponent("alias")
        try Data("Hello".utf8).write(to: file)
        try FileManager.default.createSymbolicLink(at: symlink, withDestinationURL: file)
        func draft(_ files: [URL]) -> VernierDraft? { VernierDraft(title: "Review", body: "", files: files) }
        let eight = try XCTUnwrap(draft(Array(repeating: file, count: 8)))
        let loaded = try eight.attachments()
        try XCTAssertEqual(loaded.count, 8)
        try XCTAssertEqual(loaded.first?.name, "пример.txt")
        try XCTAssertEqual(loaded.first?.base64, "SGVsbG8=")
        try XCTAssertTrue(VernierRoute(.compose(eight)).url == nil, "no files in URL")
        try XCTAssertTrue(draft(Array(repeating: file, count: 9)) == nil)
        try XCTAssertTrue(draft([URL(string: "https://example.test/a")!]) == nil)
        for rejected in [symlink, root] {
            let item = try XCTUnwrap(draft([rejected]))
            try XCTAssertTrue((try? item.attachments()) == nil)
        }
        try Data(count: VernierDraft.maxBytes / 2 + 1).write(to: file)
        let pair = try XCTUnwrap(draft([file, file]))
        try XCTAssertTrue((try? pair.attachments()) == nil, "enforce aggregate limit")
    }
}

@MainActor
private func testAutomationProjectAndWidget() throws {
    try withTempDir { root in
        let suite = "vrn.test.automation.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
        defer { for item in registry.orderedControllers { registry.closeController(item) } }
        let paths = try ["one", "two"].map { name in
            let url = root.appendingPathComponent(name)
            try FileManager.default.createDirectory(at: url, withIntermediateDirectories: false)
            return LegacyDataMigrator.canonicalPath(url.path)
        }
        let search = VernierRoute(.search)
        try XCTAssertTrue(registry.automationTarget(for: search, recents: paths) == nil)
        let first = try XCTUnwrap(registry.automationTarget(for: search, recents: [paths[0]]))
        let second = try XCTUnwrap(registry.openOrFocus(repoPath: paths[1]))
        let key = VernierRoute.projectKey(paths[0])
        let target = VernierRoute(.task(77), project: key)
        try XCTAssertTrue(registry.automationTarget(for: search, recents: []) === second)
        try XCTAssertTrue(registry.automationTarget(for: target, recents: []) === first)
        let unknown = VernierRoute(.show, project: VernierRoute.projectKey(root.path))
        try XCTAssertTrue(registry.automationTarget(for: unknown, recents: paths) == nil)
        first.menuPendingItems = [MenuQueueItem(code: "VRN-77", title: "hidden", subtitle: "")]
        first.statusReportedActiveRunsCount = 4
        first.dockBadgeCount = 17 // Native menus only show the first eight.
        let snapshot = VernierAppDelegate.widgetSnapshot(first)
        try XCTAssertEqual(snapshot["task"] as? Int, 77)
        try XCTAssertEqual(snapshot["active"] as? Int, 4)
        try XCTAssertEqual(snapshot["pending"] as? Int, 17)
        try XCTAssertEqual(snapshot["project"] as? String, key)
        try XCTAssertEqual(VernierAppDelegate.widgetSnapshot(nil)["task"] as? Int, 0)
        registry.closeController(first)
        try XCTAssertTrue(registry.automationTarget(for: target, recents: []) == nil)
        try XCTAssertEqual(registry.automationTarget(for: target, recents: paths)?.repoPath, paths[0])
    }
}

@main
struct RecentDocumentsTests {
    @MainActor
    static func main() {
        _ = NSApplication.shared
        let plistPath: String
        if CommandLine.arguments.count > 1 {
            plistPath = CommandLine.arguments[1]
        } else {
            let testsDir = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
            plistPath = testsDir.deletingLastPathComponent().appendingPathComponent("Info.plist").path
        }

        let harness = TestHarness()
        harness.run("AutomationRoutes") { try testAutomationRoutes() }
        harness.run("BlockedLinks") { try testBlockedLinks() }
        harness.run("SharedAttachments") { try testSharedAttachments() }
        harness.run("AutomationProjectAndWidget") { try testAutomationProjectAndWidget() }
        harness.run("NormalizeFolderURLs") { try testNormalizeFolderURLs() }
        harness.run("ClosedRecentRepos") { try testClosedRecentRepos() }
        harness.run("BuildDockMenuEntries") { try testBuildDockMenuEntries() }
        harness.run("MakeDockMenuAndEmptyPersistence") { try testMakeDockMenuAndEmptyPersistence() }
        harness.run("InfoPlistDocumentTypes") { try testInfoPlistDocumentTypes(plistPath: plistPath) }
        exit(harness.finish())
    }
}

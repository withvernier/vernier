import AppKit
import UniformTypeIdentifiers
#if canImport(VernierShell)
@testable import VernierShell
#endif

private func rejects<T>(_ action: () throws -> T) {
    do {
        _ = try action()
        fatalError("Expected rejection")
    } catch {}
}

private func widget(_ group: VernierGroup) throws {
    let project = String(repeating: "a1", count: 32)
    let snapshot = VernierSnapshot(active: 4, pending: 7, project: project, task: 646)
    let saved = try group.update(snapshot)
    precondition(saved && group.snapshot() == snapshot)
    precondition(group.snapshot()?.destination?.absoluteString == "vernier://task/646?project=\(project)")
    let redundant = try group.update(snapshot)
    precondition(!redundant)
    precondition(VernierSnapshot(active: 0, pending: 0, project: project, task: 0).destination?.absoluteString ==
                 "vernier://show?project=\(project)")
    for bad in ["", "xyz", project.uppercased(), project + "&task=2", String(repeating: "/", count: 64)] {
        let changed = try group.update(.init(active: 1, pending: 2, project: bad, task: 1))
        precondition(!changed && group.snapshot() == snapshot)
    }
    precondition(VernierSnapshot(active: -1, pending: 1, project: project, task: 1).destination == nil)
    let cleared = try group.update(.init(active: 0, pending: 0, project: "", task: 0))
    precondition(cleared && group.snapshot() == nil)
    try Data("broken".utf8).write(to: group.root.appendingPathComponent("widget.json"))
    precondition(group.snapshot() == nil)
}

private func limits(_ group: VernierGroup) throws {
    var material = SharedMaterial()
    rejects { try group.enqueue(material) }
    rejects { try material.append(text: String(repeating: "x", count: 65537)) }
    rejects { try material.append(text: "a\u{1}b") }
    for text in ["one\ttwo", "🧑‍💻", "a" + String(repeating: "\u{301}", count: 600)] {
        var input = SharedMaterial()
        try input.append(text: text)
        let id = try group.enqueue(input)
        let result = try group.draft(id)
        precondition(result.title.unicodeScalars.count <= 160 && !result.title.contains("\t"))
        precondition(result.body == text)
        try group.remove(id)
    }
    for raw in ["file:///etc/hosts", "javascript:alert(1)", "https://user:pw@example.org", "https:///no-host"] {
        rejects { try material.append(link: URL(string: raw)!) }
    }
    precondition(SharedMaterial.validName("🧑‍💻.txt"))
    for name in ["..", "../outside", "a/b", "one\ntwo", "a:b", "a\\b", ""] {
        precondition(!SharedMaterial.validName(name))
    }
    let file = group.root.appendingPathComponent("source.txt")
    try Data([42]).write(to: file)
    let symlink = group.root.appendingPathComponent("linked")
    try FileManager.default.createSymbolicLink(at: symlink, withDestinationURL: file)
    rejects { try material.append(file: symlink) }
    rejects { try material.append(file: group.root) }
    rejects { try material.append(file: URL(string: "https://example.org/a")!) }
    rejects { try group.remove("../outside") }
    for _ in 0..<8 { try material.append(file: file) }
    rejects { try material.append(file: file) }
    let id = try group.enqueue(material)
    let draft = try group.draft(id)
    precondition(Set(draft.files).count == 8)
    let target = draft.files[0]
    try FileManager.default.removeItem(at: target)
    try FileManager.default.createSymbolicLink(at: target, withDestinationURL: file)
    rejects { try group.draft(id) }
    try group.remove(id)
    var large = SharedMaterial()
    try Data(count: 5 * 1024 * 1024).write(to: file)
    try large.append(file: file)
    try large.append(file: file)
    try Data([1]).write(to: file)
    rejects { try large.append(file: file) }
    try Data(count: 10 * 1024 * 1024 + 1).write(to: file)
    var oversized = SharedMaterial()
    rejects { try oversized.append(file: file) }
}

private func invalidPackage(_ group: VernierGroup) throws {
    var contents = SharedMaterial()
    try contents.append(text: "first")
    let first = try group.enqueue(contents)
    let manifest = group.root.appendingPathComponent(first + "/draft.json")
    try Data("broken".utf8).write(to: manifest)
    let second = try group.enqueue(contents)
    let next = try group.next()
    precondition(next?.id == second)
    try group.remove(first)
    try group.remove(second)
}

@MainActor
private final class Recipient: NSObject {
    var drafts: [Notification] = []

    @objc func receive(_ event: Notification) {
        drafts.append(event)
    }
}

@MainActor
private func delivery(_ group: VernierGroup) async throws {
    let source = group.root.appendingPathComponent("отчёт.txt")
    let bytes = Data("example".utf8)
    try bytes.write(to: source)
    let item = NSExtensionItem()
    item.attachments = [
        NSItemProvider(item: "Проверить" as NSString, typeIdentifier: UTType.plainText.identifier),
        NSItemProvider(item: NSURL(string: "https://example.org/a?b=1")!, typeIdentifier: UTType.url.identifier),
        NSItemProvider(item: source as NSURL, typeIdentifier: UTType.fileURL.identifier),
    ]
    let material = try await ShareReader.read([item])
    let id = try group.enqueue(material)
    try FileManager.default.removeItem(at: source)
    let center = NotificationCenter()
    let recipient = Recipient()
    let bridge = VernierExtensions(group: group, center: center)
    defer { withExtendedLifetime(bridge) {} }
    center.addObserver(recipient, selector: #selector(Recipient.receive), name: .init("Vernier.SharedDraft"), object: nil)
    func ready() { center.post(name: .init("Vernier.ExtensionsReady"), object: nil) }
    func handled(_ id: String) {
        center.post(name: .init("Vernier.SharedDraftHandled"), object: nil, userInfo: ["id": id])
    }
    handled(id)
    precondition(recipient.drafts.isEmpty)
    ready()
    ready()
    precondition(recipient.drafts.count == 1)
    let info = recipient.drafts[0].userInfo!
    precondition(info["id"] as? String == id)
    precondition(info["title"] as? String == "Проверить")
    precondition(info["body"] as? String == "Проверить\n\nhttps://example.org/a?b=1")
    let files = info["files"] as! [URL]
    precondition(files.count == 1 && files[0].lastPathComponent == source.lastPathComponent)
    let content = try Data(contentsOf: files[0])
    precondition(content == bytes)
    center.post(name: .init("Vernier.SharedDraftDeferred"), object: nil, userInfo: ["id": id])
    precondition(recipient.drafts.count == 1)
    ready()
    precondition(recipient.drafts.count == 2 && recipient.drafts.last?.userInfo?["id"] as? String == id)
    let second = try group.enqueue(material)
    handled(second)
    _ = try group.draft(second)
    _ = try group.draft(id)
    handled(id)
    rejects { try group.draft(id) }
    ready()
    precondition(recipient.drafts.count == 3)
    handled(second)
    let next = try group.next()
    precondition(next == nil)
}

private func customTaskPrefixes(_ group: VernierGroup) throws {
    let validPattern = #"\A[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,14}\z"#
    for code in ["VRN-12", "RINT-42", "PROJ2-7"] {
        precondition(code.range(of: validPattern, options: .regularExpression) != nil, "expected valid key \(code)")
        var material = SharedMaterial()
        try material.append(text: "\(code): review custom prefix")
        let id = try group.enqueue(material)
        let draft = try group.draft(id)
        precondition(draft.title.hasPrefix(code) && draft.body.contains(code))
        try group.remove(id)
    }
    for invalid in ["A-1", "1ABC-2", "ABCDEFGHIJK-1", "VRN-0", "VRN-01", "rint-42", "BAD_KEY-1"] {
        precondition(invalid.range(of: validPattern, options: .regularExpression) == nil, "expected invalid key \(invalid)")
    }
    #if canImport(VernierShell)
    precondition(VernierRoute.formatTaskKey(12) == "VRN-12")
    precondition(VernierRoute.formatTaskKey(42, prefix: " rint ") == "RINT-42")
    precondition(VernierRoute.formatTaskKey(7, prefix: "PROJ2") == "PROJ2-7")
    for kind in ["entity", "diff", "spec"] {
        precondition(VernierRoute.sheetTask("\(kind):VRN-12") == 12)
        precondition(VernierRoute.sheetTask("\(kind):RINT-42") == 42)
        precondition(VernierRoute.sheetTask("\(kind):PROJ2-7") == 7)
        precondition(VernierRoute.sheetTask("\(kind):RINT-42", prefix: "RINT") == 42)
        precondition(VernierRoute.sheetTask("\(kind):VRN-42", prefix: "RINT") == nil)
    }
    for invalid in ["doc:RINT-1", "entity:MAIL-1", "entity:RINT-0", "entity:RINT-01", "entity:A-1", "entity:1ABC-2"] {
        precondition(VernierRoute.sheetTask(invalid) == nil)
    }
    precondition(LiveAgentCommand.isTask("VRN-12") && LiveAgentCommand.isTask("RINT-42") && LiveAgentCommand.isTask("PROJ2-7"))
    precondition(!LiveAgentCommand.isTask("MAIL-1") && !LiveAgentCommand.isTask("A-1") && !LiveAgentCommand.isTask("RINT-0"))
    precondition(LiveAgentCommand.workspaceID(MenuQueueItem(code: "RINT-42", title: "Custom", subtitle: "R2 · #9")) == "RINT-42:R2:9")
    precondition(LiveAgentCommand.workspaceID(MenuQueueItem(code: "RINT-42", title: "Held", subtitle: "R2 · #9", holdActive: true)) == "RINT-42:R2:9")
    precondition(VernierProjectWindowController.openTaskCommand(12) == "open:VRN-12")
    precondition(VernierProjectWindowController.openTaskCommand(42, prefix: "RINT") == "open:RINT-42")
    precondition(VernierDownloadPolicy.shouldAllowDownload(scheme: "blob", isActiveDeskOrigin: false, isTrustedSource: true))
    precondition(VernierDownloadPolicy.shouldAllowDownload(scheme: "http", isActiveDeskOrigin: true, isTrustedSource: true))
    precondition(!VernierDownloadPolicy.shouldAllowDownload(scheme: "blob", isActiveDeskOrigin: false, isTrustedSource: false))
    precondition(!VernierDownloadPolicy.shouldAllowDownload(scheme: "https", isActiveDeskOrigin: false, isTrustedSource: true))
    precondition(VernierDownloadPolicy.sanitizedFilename("vernier-backup-20261222.vrnbak") == "vernier-backup-20261222.vrnbak")
    precondition(VernierDownloadPolicy.sanitizedFilename("../evil/backup.vrnbak") == "backup.vrnbak")
    precondition(VernierDownloadPolicy.sanitizedFilename("..") == VernierDownloadPolicy.defaultFilename)
    precondition(VernierDownloadPolicy.sanitizedFilename(".hidden") == VernierDownloadPolicy.defaultFilename)
    let dlDir = group.root.appendingPathComponent("downloads-test", isDirectory: true)
    try FileManager.default.createDirectory(at: dlDir, withIntermediateDirectories: true)
    let firstDest = VernierDownloadPolicy.uniqueDestinationURL(in: dlDir, filename: "backup.vrnbak")
    precondition(firstDest.lastPathComponent == "backup.vrnbak")
    try Data([1]).write(to: firstDest)
    let secondDest = VernierDownloadPolicy.uniqueDestinationURL(in: dlDir, filename: "backup.vrnbak")
    precondition(secondDest.lastPathComponent == "backup-2.vrnbak")
    #endif
}

@main
struct ExtensionTests {
    @MainActor static func main() async throws {
        precondition(VernierGroup.current() == nil, "Ad-hoc test must not use a real group")
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: root) }
        let group = VernierGroup(root: root)
        try widget(group)
        try limits(group)
        try invalidPackage(group)
        try await delivery(group)
        try customTaskPrefixes(group)
        print("PASS widget counts and routes, Share providers, file limits, draft delivery, custom task prefixes and acknowledgement")
    }
}

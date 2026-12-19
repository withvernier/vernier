import AppKit
import UniformTypeIdentifiers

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
        print("PASS widget counts and routes, Share providers, file limits, draft delivery and acknowledgement")
    }
}

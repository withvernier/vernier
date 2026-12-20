import Foundation
import OSLog
import Security

nonisolated private let extensionDataLog = Logger(
    subsystem: Bundle.main.bundleIdentifier ?? "dev.vernier.desk",
    category: "extensions"
)

struct VernierSnapshot: Codable, Equatable {
    static let kind = "VernierDesk"
    let active: Int
    let pending: Int
    let project: String
    let task: Int

    var destination: URL? {
        guard project.utf8.count == 64,
              project.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }),
              min(active, pending, task) >= 0, task <= 9_007_199_254_740_991 else { return nil }
        let route = task == 0 ? "show" : "task/\(task)"
        return URL(string: "vernier://\(route)?project=\(project)")
    }
}

enum ShareError: Error {
    case unsupported, invalidFile, tooLarge, unavailable
}

// Read the descriptor we checked, without following a final symlink or blocking on a FIFO.
private func readRegular(_ url: URL, limit: Int, privateCopy: Bool = false) throws -> Data {
    guard url.isFileURL, url.host.map({ $0.isEmpty || $0 == "localhost" }) ?? true,
          !url.path.utf8.contains(0) else { throw ShareError.invalidFile }
    let fd = open(url.path, O_RDONLY | O_NONBLOCK | O_NOFOLLOW)
    guard fd >= 0 else { throw ShareError.invalidFile }
    let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
    defer { try? handle.close() }
    var info = stat()
    guard fstat(fd, &info) == 0, info.st_mode & S_IFMT == S_IFREG,
          !privateCopy || info.st_nlink == 1 else { throw ShareError.invalidFile }
    guard info.st_size <= limit else { throw ShareError.tooLarge }
    let data = try handle.read(upToCount: limit + 1) ?? Data()
    guard data.count == info.st_size else { throw ShareError.invalidFile }
    return data
}

struct SharedMaterial {
    static let byteLimit = 10 * 1024 * 1024
    static let textLimit = 64 * 1024
    static let fileLimit = 8

    private(set) var body = ""
    private(set) var files: [(name: String, data: Data)] = []
    private(set) var remaining = byteLimit

    static func validText(_ text: String) -> Bool {
        text.unicodeScalars.allSatisfy {
            $0.properties.generalCategory != .control || $0 == "\r" || $0 == "\n" || $0 == "\t"
        }
    }

    static func title(_ text: String) -> String {
        var result = ""
        for character in text.prefix(120) {
            let item = character.isNewline || character == "\t" ? " " : String(character)
            guard result.unicodeScalars.count + item.unicodeScalars.count <= 160 else { break }
            result += item
        }
        return result.isEmpty ? "Vernier" : result
    }

    mutating func append(text: String) throws {
        guard text.utf8.count <= Self.textLimit else { throw ShareError.tooLarge }
        guard Self.validText(text) else { throw ShareError.unsupported }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let updated = body.isEmpty ? trimmed : body + "\n\n" + trimmed
        guard updated.utf8.count <= Self.textLimit else { throw ShareError.tooLarge }
        body = updated
    }

    mutating func append(link: URL) throws {
        guard ["http", "https"].contains(link.scheme?.lowercased() ?? ""),
              let host = link.host, !host.isEmpty, link.user == nil, link.password == nil,
              link.port.map({ (1...65535).contains($0) }) ?? true else { throw ShareError.unsupported }
        try append(text: link.absoluteString)
    }

    static func validName(_ name: String) -> Bool {
        !name.isEmpty && name != "." && name != ".." && name.utf8.count <= 255 &&
            name.unicodeScalars.allSatisfy { $0.properties.generalCategory != .control } &&
            name.rangeOfCharacter(from: CharacterSet(charactersIn: "/\\:")) == nil
    }

    mutating func append(file: URL) throws {
        guard files.count < Self.fileLimit else { throw ShareError.tooLarge }
        let name = file.lastPathComponent
        guard Self.validName(name) else { throw ShareError.invalidFile }
        let scoped = file.startAccessingSecurityScopedResource()
        defer { if scoped { file.stopAccessingSecurityScopedResource() } }
        let data = try readRegular(file, limit: remaining)
        files.append((name, data))
        remaining -= data.count
    }
}

struct SharedDraft {
    let id: String
    let title: String
    let body: String
    let files: [URL]
}

struct VernierGroup {
    let root: URL

    static func current() -> Self? {
        guard let task = SecTaskCreateFromSelf(nil),
              let groups = SecTaskCopyValueForEntitlement(
                task, "com.apple.security.application-groups" as CFString, nil
              ) as? [String],
              let group = groups.first(where: { $0.hasSuffix(".dev.vernier.desk.shared") }),
              let root = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: group)
        else { return nil }
        return Self(root: root)
    }

    private var widgetURL: URL { root.appendingPathComponent("widget.json") }

    func snapshot() -> VernierSnapshot? {
        guard manager.fileExists(atPath: widgetURL.path) else { return nil }
        do {
            let data = try readRegular(widgetURL, limit: 1024, privateCopy: true)
            let value = try JSONDecoder().decode(VernierSnapshot.self, from: data)
            return value.destination != nil ? value : nil
        } catch {
            extensionDataLog.error("Failed to read or decode widget snapshot: \(error.localizedDescription, privacy: .public)")
            return nil
        }
    }

    func update(_ value: VernierSnapshot) throws -> Bool {
        if value.project.isEmpty && value.active == 0 && value.pending == 0 && value.task == 0 {
            guard manager.fileExists(atPath: widgetURL.path) else { return false }
            try manager.removeItem(at: widgetURL)
            return true
        }
        guard value.destination != nil, value != snapshot() else { return false }
        try JSONEncoder().encode(value).write(to: widgetURL, options: .atomic)
        return true
    }

    private struct Manifest: Codable {
        let title: String
        let body: String
        let names: [String]
    }

    private let manager = FileManager.default

    private func directory(_ url: URL) throws -> URL {
        let attrs = try manager.attributesOfItem(atPath: url.path)
        guard attrs[.type] as? FileAttributeType == .typeDirectory else { throw ShareError.invalidFile }
        return url
    }

    private func package(_ id: String) throws -> URL {
        guard UUID(uuidString: id)?.uuidString == id else { throw ShareError.invalidFile }
        return try directory(root.appendingPathComponent(id))
    }

    // Only the final rename makes the manifest and all its files visible to the host.
    @discardableResult
    func enqueue(_ material: SharedMaterial) throws -> String {
        guard !material.body.isEmpty || !material.files.isEmpty else { throw ShareError.unsupported }
        let id = UUID().uuidString
        let staging = root.appendingPathComponent(".incoming-\(id)")
        try manager.createDirectory(at: staging, withIntermediateDirectories: false,
                                    attributes: [.posixPermissions: 0o700])
        defer { try? manager.removeItem(at: staging) }
        let names = material.files.map(\.name)
        for (index, file) in material.files.enumerated() {
            let folder = staging.appendingPathComponent(String(index))
            try manager.createDirectory(at: folder, withIntermediateDirectories: false)
            try file.data.write(to: folder.appendingPathComponent(file.name), options: .withoutOverwriting)
        }
        let first = material.body.split(whereSeparator: \.isNewline).first.map(String.init)
        let manifest = Manifest(title: SharedMaterial.title(first ?? names.first ?? ""),
                                body: material.body, names: names)
        try JSONEncoder().encode(manifest).write(to: staging.appendingPathComponent("draft.json"))
        try manager.moveItem(at: staging, to: root.appendingPathComponent(id))
        return id
    }

    func draft(_ id: String) throws -> SharedDraft {
        let folder = try package(id)
        let data = try readRegular(folder.appendingPathComponent("draft.json"), limit: 512 * 1024, privateCopy: true)
        let manifest = try JSONDecoder().decode(Manifest.self, from: data)
        guard !manifest.title.isEmpty, manifest.title.count <= 120,
              manifest.body.utf8.count <= SharedMaterial.textLimit,
              SharedMaterial.validText(manifest.body), SharedMaterial.validText(manifest.title),
              !manifest.body.isEmpty || !manifest.names.isEmpty,
              manifest.names.count <= SharedMaterial.fileLimit else { throw ShareError.unsupported }
        var remaining = SharedMaterial.byteLimit
        var files: [URL] = []
        for (index, name) in manifest.names.enumerated() {
            guard SharedMaterial.validName(name) else { throw ShareError.invalidFile }
            let subdirectory = try directory(folder.appendingPathComponent(String(index)))
            let url = subdirectory.appendingPathComponent(name)
            remaining -= try readRegular(url, limit: remaining, privateCopy: true).count
            files.append(url)
        }
        return SharedDraft(id: id, title: SharedMaterial.title(manifest.title), body: manifest.body, files: files)
    }

    func next() throws -> SharedDraft? {
        let urls = try manager.contentsOfDirectory(at: root, includingPropertiesForKeys: [.creationDateKey],
                                                   options: .skipsHiddenFiles)
        let ids = urls.compactMap { url -> (String, Date)? in
            guard UUID(uuidString: url.lastPathComponent) != nil else { return nil }
            do {
                guard let date = try url.resourceValues(forKeys: [.creationDateKey]).creationDate else { return nil }
                return (url.lastPathComponent, date)
            } catch {
                extensionDataLog.error("Failed to read creation date for shared draft \(url.lastPathComponent, privacy: .public): \(error.localizedDescription, privacy: .public)")
                return nil
            }
        }
        for (id, _) in ids.sorted(by: { $0.1 < $1.1 }) {
            do {
                return try draft(id)
            } catch {
                extensionDataLog.error("Skipping invalid shared draft \(id, privacy: .public): \(error.localizedDescription, privacy: .public)")
            }
        }
        return nil
    }

    func remove(_ id: String) throws {
        try manager.removeItem(at: package(id))
    }
}

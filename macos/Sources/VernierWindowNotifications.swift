import CryptoKit
import Foundation

enum NotificationWindow: Equatable {
    case main
    case secondary(String)

    static let handlers = ["vernierNotifyControl", "vernierNotify", "vernierNotifyDismiss"]
    private static let prefix = "vrn-secondary:"
    private static let threadPrefix = "vernier-window:"

    static func project(_ registryKey: String) -> Self {
        .secondary(SHA256.hash(data: Data(registryKey.utf8)).map { String(format: "%02x", $0) }.joined())
    }

    var threadIdentifier: String {
        switch self {
        case .main: return "\(Self.threadPrefix)main"
        case .secondary(let key): return "\(Self.threadPrefix)\(key)"
        }
    }

    static func isPlaceholderProjectName(_ raw: String) -> Bool {
        let name = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return name.isEmpty || name == "Vernier" || name == "Vernier Desk"
    }

    static func baseName(displayName: String, menuProjectName: String) -> String {
        let menu = menuProjectName.trimmingCharacters(in: .whitespacesAndNewlines)
        if !isPlaceholderProjectName(menu) {
            return menu
        }
        let display = displayName.trimmingCharacters(in: .whitespacesAndNewlines)
        return display.isEmpty ? "Vernier" : display
    }

    static func duplicateDisplayNames(in names: [String]) -> Set<String> {
        var seen: Set<String> = []
        var duplicates: Set<String> = []
        for raw in names {
            let name = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !name.isEmpty else { continue }
            if !seen.insert(name).inserted {
                duplicates.insert(name)
            }
        }
        return duplicates
    }

    static func makeSubtitle(
        displayName: String,
        menuProjectName: String,
        repoPath: String,
        duplicateDisplayNames: Set<String>,
        branch: String?
    ) -> String {
        let base = baseName(displayName: displayName, menuProjectName: menuProjectName)
        let trimmedRepo = repoPath.trimmingCharacters(in: .whitespacesAndNewlines)
        let windowLabel: String
        if duplicateDisplayNames.contains(base), !trimmedRepo.isEmpty {
            let parent = URL(fileURLWithPath: trimmedRepo).deletingLastPathComponent().lastPathComponent
            windowLabel = (!parent.isEmpty && parent != "/") ? "\(base) — \(parent)" : base
        } else {
            windowLabel = base
        }
        if let rawBranch = branch?.trimmingCharacters(in: .whitespacesAndNewlines), !rawBranch.isEmpty {
            return "\(windowLabel) · \(rawBranch)"
        }
        return windowLabel
    }

    func identifier(_ raw: String) -> String? {
        let id = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty else { return nil }
        switch self {
        case .main: return id.hasPrefix(Self.prefix) ? nil : id
        case .secondary(let key): return "\(Self.prefix)\(key):\(id)"
        }
    }

    static func destination(for identifier: String) -> Self? {
        guard identifier.hasPrefix(prefix) else { return .main }
        let parts = identifier.dropFirst(prefix.count).split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)
        guard parts.count == 2, parts[0].count == 64, parts[0].allSatisfy(\.isHexDigit), !parts[1].isEmpty else { return nil }
        return .secondary(String(parts[0]))
    }

    func allowsControl(_ action: String) -> Bool {
        switch action {
        case "status", "toggle", "test", "open-settings":
            return true
        default:
            return false
        }
    }
}

import Foundation

struct VernierRoute: Equatable, Sendable {
    enum Action: Equatable, Sendable {
        case show
        case search
        case task(Int)
        case compose(VernierDraft)
    }

    let action: Action
    let project: String?

    init(_ action: Action, project: String? = nil) {
        self.action = action
        self.project = project
    }

    static func projectKey(_ registryKey: String) -> String {
        guard case .secondary(let key) = NotificationWindow.project(registryKey) else {
            preconditionFailure("Expected project window")
        }
        return key
    }

    static func taskNumber(_ raw: String) -> Int? {
        guard let number = Int(raw), number > 0, number <= 9_007_199_254_740_991,
              String(number) == raw else { return nil }
        return number
    }

    static let defaultTaskPrefix = "VRN"

    static func normalizeTaskPrefix(_ raw: String?) -> String {
        let trimmed = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
        guard trimmed.range(of: #"\A[A-Z][A-Z0-9]{1,9}\z"#, options: .regularExpression) != nil else {
            return defaultTaskPrefix
        }
        return trimmed
    }

    static func formatTaskKey(_ number: Int, prefix: String? = nil) -> String {
        "\(normalizeTaskPrefix(prefix))-\(number)"
    }

    static func extractTaskPrefix(_ code: String) -> String? {
        guard let sep = code.firstIndex(of: "-") else { return nil }
        let rawPrefix = String(code[..<sep])
        let rawNumber = String(code[code.index(after: sep)...])
        guard rawPrefix != "MAIL",
              rawPrefix.range(of: #"\A[A-Z][A-Z0-9]{1,9}\z"#, options: .regularExpression) != nil,
              taskNumber(rawNumber) != nil else { return nil }
        return rawPrefix
    }

    static func parseTaskKey(_ code: String, prefix: String? = nil) -> Int? {
        guard let sep = code.firstIndex(of: "-") else { return nil }
        let rawPrefix = String(code[..<sep])
        let rawNumber = String(code[code.index(after: sep)...])
        guard rawPrefix.range(of: #"\A[A-Z][A-Z0-9]{1,9}\z"#, options: .regularExpression) != nil else {
            return nil
        }
        if let expected = prefix?.trimmingCharacters(in: .whitespacesAndNewlines), !expected.isEmpty {
            guard rawPrefix == normalizeTaskPrefix(expected) else { return nil }
        } else if rawPrefix == "MAIL" {
            return nil
        }
        return taskNumber(rawNumber)
    }

    static func sheetTask(_ sheet: String) -> Int? {
        sheetTask(sheet, prefix: nil)
    }

    static func sheetTask(_ sheet: String, prefix: String?) -> Int? {
        for kind in ["entity:", "diff:", "spec:"] where sheet.hasPrefix(kind) {
            return parseTaskKey(String(sheet.dropFirst(kind.count)), prefix: prefix)
        }
        return nil
    }

    static func parse(_ url: URL) -> Self? {
        guard url.absoluteString.utf8.count <= 64 * 1024, url.baseURL == nil,
              let parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
              parts.scheme?.lowercased() == "vernier", let host = parts.host?.lowercased(),
              parts.fragment == nil, parts.user == nil, parts.password == nil, parts.port == nil,
              parts.percentEncodedHost?.lowercased() == host else { return nil }

        // Match the entire authority and path, including empty ports and encoded separators.
        let address = url.absoluteString.prefix { $0 != "?" }
        guard address.lowercased() == "vernier://" + host + parts.percentEncodedPath else { return nil }
        var values: [String: String] = [:]
        for item in parts.queryItems ?? [] {
            guard let value = item.value, values[item.name] == nil,
                  item.name == "project" || (host == "new" && ["title", "body"].contains(item.name))
            else { return nil }
            values[item.name] = value
        }
        let project = values["project"]
        if let project {
            guard project.utf8.count == 64, project.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) })
            else { return nil }
        }
        let path = parts.percentEncodedPath
        if host == "task", path.hasPrefix("/"), let id = taskNumber(String(path.dropFirst())) {
            return Self(.task(id), project: project)
        }
        guard path.isEmpty else { return nil }
        switch host {
        case "show": return Self(.show, project: project)
        case "search": return Self(.search, project: project)
        case "new":
            guard let draft = VernierDraft(title: values["title"] ?? "", body: values["body"] ?? "")
            else { return nil }
            return Self(.compose(draft), project: project)
        default: return nil
        }
    }

    var url: URL? {
        var parts = URLComponents()
        parts.scheme = "vernier"
        var fields: [URLQueryItem] = []
        if let project { fields.append(URLQueryItem(name: "project", value: project)) }
        switch action {
        case .task(let id):
            parts.host = "task"
            parts.path = "/\(id)"
        case .show: parts.host = "show"
        case .search: parts.host = "search"
        case .compose(let draft):
            guard draft.files.isEmpty else { return nil }
            parts.host = "new"
            fields.append(URLQueryItem(name: "title", value: draft.title))
            fields.append(URLQueryItem(name: "body", value: draft.body))
        }
        if !fields.isEmpty { parts.queryItems = fields }
        guard let url = parts.url, Self.parse(url) == self else { return nil }
        return url
    }
}

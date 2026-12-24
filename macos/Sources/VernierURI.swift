import Foundation

// ADR-0057 syntax and serialization. Resolution and authorization belong to Desk.
enum VernierURI {
    static let maxURIBytes = 8192

    enum Code: String, Error {
        case invalidURI = "invalid_uri"
        case revisionUnavailable = "revision_unavailable"
    }
    struct Authority: Encodable, Equatable {
        enum Kind: String, Encodable { case `self`, local, instance, channel, dns }

        let kind: Kind
        var value: String?
        var port: UInt16?

        var wireValue: String {
            switch kind {
            case .self, .local: return kind.rawValue
            case .instance: return "s-" + (value ?? "")
            case .channel: return "c-" + (value ?? "")
            case .dns: return (value ?? "") + (port.map { ":\($0)" } ?? "")
            }
        }
    }
    enum ResourceKind: String, Codable {
        case task, request, run, wave, letter, signal, file, adr, spec
        case publishedResult = "published_result"
        case knowledgeDocument = "knowledge_document"
        case memoryEntry = "memory_entry"
        case c4Component = "c4_component"

        var isGit: Bool { self == .file || self == .adr || self == .c4Component || self == .spec }
    }
    struct ObjectID: Codable, Equatable {
        var number: Int64?
        var key: String?
        var path: [String]?

        static func == (lhs: Self, rhs: Self) -> Bool {
            lhs.number == rhs.number && lhs.key.map { Array($0.utf8) } == rhs.key.map { Array($0.utf8) } &&
                lhs.path?.map { Array($0.utf8) } == rhs.path?.map { Array($0.utf8) }
        }
    }
    struct Revision: Codable, Equatable {
        enum Kind: String, Codable {
            case gitRef = "git_ref", gitCommit = "git_commit"
            case signalRevision = "signal_revision", resultRevision = "result_revision"
        }

        let kind: Kind
        var value: String?
        var number: Int64?

        static func == (lhs: Self, rhs: Self) -> Bool {
            lhs.kind == rhs.kind && lhs.number == rhs.number &&
                lhs.value.map { Array($0.utf8) } == rhs.value.map { Array($0.utf8) }
        }
    }
    struct ParsedURI: Encodable {
        let authority: Authority
        var project: String?
        var repository: String?
        let kind: ResourceKind
        let objectID: ObjectID
        var taskPrefix: String?
        var revision: Revision?
        var tier: String?
        var view: String?
        var fragment: String?
    }
    struct ResourceRef: Decodable {
        enum CodingKeys: String, CodingKey {
            case instanceID = "instance_id", channelID = "channel_id", projectID = "project_id"
            case repositoryID = "repository_id", kind, objectID = "object_id", revision
        }

        var instanceID: String?
        var channelID: String?
        var projectID: String?
        var repositoryID: String?
        let kind: ResourceKind
        let objectID: ObjectID
        var revision: Revision?
    }
    struct ActionURI: Encodable {
        enum Kind: String, Encodable {
            case show, search, new, open
            case authCallback = "auth-callback"
        }

        let kind: Kind
        var project: String?
        var title: String?
        var body: String?
        var target: ParsedURI?
        var code: String?
        var state: String?
        var error: String?
    }
    struct LegacyAlias: Encodable {
        enum Kind: String, Encodable {
            case vikingResources = "viking_resources", vernierResources = "vernier_resources"
            case rag, task, result
        }

        let kind: Kind
        var scope: String?
        var repoKey: String?
        var scopeOnly: Bool?
        var project: String?
        var objectID: ObjectID?
        var revision: Revision?
        var fragment: String?
    }
    static func parse(_ raw: String) throws -> ParsedURI {
        let wire = try WireURI(raw, limit: maxURIBytes)
        guard wire.scheme == "vernier", let marker = wire.path.firstIndex(of: "-") else { throw Code.invalidURI }
        let authority = try parseAuthority(wire.authority)
        let project = try parseProject(wire.path[..<marker], local: authority.kind == .local)
        var result = try parseResource(wire.path.dropFirst(marker + 1), authority: authority)
        guard authority.kind != .channel || (project == nil && result.kind == .publishedResult) else {
            throw Code.invalidURI
        }
        result.project = project
        if let query = wire.query { try parseQuery(query, into: &result) }
        if let fragment = wire.fragment { result.fragment = try parseFragment(fragment) }
        return result
    }
    static func display(_ uri: ParsedURI) throws -> String {
        var output = "vernier://" + uri.authority.wireValue
        if let project = uri.project { output += "/" + encodePath(splitPath(project)) }
        output += "/-/"
        if let repository = uri.repository { output += "repos/" + encode(repository) + "/" }
        output += formatResource(uri)

        var query: [String] = []
        if let revision = uri.revision {
            switch revision.kind {
            case .gitCommit: query.append("at=" + encode(revision.value ?? ""))
            case .gitRef: query.append("ref=" + encodePath(splitPath(revision.value ?? "")))
            case .signalRevision, .resultRevision: break
            }
        }
        if let tier = uri.tier { query.append("tier=" + encode(tier)) }
        if let view = uri.view { query.append("view=" + encode(view)) }
        if !query.isEmpty { output += "?" + query.joined(separator: "&") }
        if let fragment = uri.fragment {
            let (key, value) = cut(fragment, at: "=")
            if let value, key == "chunk" || key == "sym" {
                output += "#" + key + "=" + encode(value)
            } else {
                output += "#" + encode(fragment)
            }
        }

        let parsed = try parse(output)
        guard parsed.authority == uri.authority, parsed.project == uri.project, parsed.repository == uri.repository,
              parsed.kind == uri.kind, parsed.objectID == uri.objectID, parsed.taskPrefix == uri.taskPrefix,
              parsed.revision == uri.revision, parsed.tier == uri.tier, parsed.view == uri.view,
              parsed.fragment.map({ Array($0.utf8) }) == uri.fragment.map({ Array($0.utf8) }) else {
            throw Code.invalidURI
        }
        return output
    }
    static func canonical(_ ref: ResourceRef) throws -> String {
        let authority: Authority
        var project: String?
        var repository: String?
        if let channel = ref.channelID {
            guard isHex(channel, count: 32), ref.instanceID == nil, ref.projectID == nil, ref.repositoryID == nil else {
                throw Code.invalidURI
            }
            authority = Authority(kind: .channel, value: channel.lowercased())
        } else {
            guard let instance = ref.instanceID, isUUID(instance), let id = ref.projectID, isUUID(id),
                  ref.kind.isGit == (ref.repositoryID != nil) else { throw Code.invalidURI }
            authority = Authority(kind: .instance, value: instance.lowercased())
            project = "id/" + id.lowercased()
            if let repo = ref.repositoryID {
                guard isUUID(repo) else { throw Code.invalidURI }
                repository = repo.lowercased()
            }
        }
        var revision = ref.revision
        if let commit = revision, commit.kind == .gitCommit {
            revision = Revision(kind: .gitCommit, value: commit.value?.lowercased(), number: commit.number)
        }
        return try display(ParsedURI(authority: authority, project: project, repository: repository,
                                     kind: ref.kind, objectID: ref.objectID, revision: revision))
    }

    // The caller confirms the immutable revision is available at its authoritative source.
    static func pinned(_ ref: ResourceRef) throws -> String {
        let output = try canonical(ref)
        switch ref.revision?.kind {
        case .gitCommit, .signalRevision, .resultRevision: return output
        case .gitRef, nil: throw Code.revisionUnavailable
        }
    }

    // The caller treats OAuth code and state as transient transaction data.
    static func parseAction(_ raw: String) throws -> ActionURI {
        let wire = try WireURI(raw, limit: 64 * 1024)
        guard wire.scheme == "vernier", wire.path.isEmpty, wire.fragment == nil,
              let kind = ActionURI.Kind(rawValue: wire.authority.lowercased()) else { throw Code.invalidURI }
        let query = try wire.query.map(pairs) ?? [:]
        var action = ActionURI(kind: kind)
        if kind == .open {
            guard query.count == 1, let target = query["uri"] else { throw Code.invalidURI }
            action.target = try parse(decode(target, clientQuery: true))
            return action
        }
        for (key, rawValue) in query {
            let value = try decode(rawValue, clientQuery: true)
            switch (kind, key) {
            case (.authCallback, "code"), (.authCallback, "state"):
                guard !value.isEmpty, !value.unicodeScalars.contains(where: { $0.properties.isWhitespace }) else {
                    throw Code.invalidURI
                }
                if key == "code" { action.code = value } else { action.state = value }
            case (.authCallback, "error"):
                guard ["invalid_request", "unauthorized_client", "access_denied", "unsupported_response_type",
                       "invalid_scope", "server_error", "temporarily_unavailable"].contains(value) else {
                    throw Code.invalidURI
                }
                action.error = value
            case (.show, "project"), (.search, "project"), (.new, "project"):
                action.project = try projectKey(value)
            case (.new, "title"):
                guard value.unicodeScalars.count <= 160, !value.unicodeScalars.contains(where: isControl) else {
                    throw Code.invalidURI
                }
                action.title = value.isEmpty ? nil : value
            case (.new, "body"):
                action.body = value.isEmpty ? nil : value
            default:
                throw Code.invalidURI
            }
        }
        if kind == .authCallback {
            guard action.state != nil, (action.code != nil) != (action.error != nil) else { throw Code.invalidURI }
        }
        return action
    }
    static func parseLegacy(_ raw: String) throws -> LegacyAlias {
        let wire = try WireURI(raw, limit: maxURIBytes)
        guard let scope = wire.path.first, wire.scheme != "vernier" || !wire.path.contains("-") else {
            throw Code.invalidURI
        }
        let host = wire.authority.lowercased()
        switch (wire.scheme, host) {
        case ("rag", _):
            guard wire.query == nil, let first = wire.authority.utf8.first, isAlnum(first),
                  wire.authority.utf8.allSatisfy(isUnreserved) else { throw Code.invalidURI }
            return LegacyAlias(kind: .rag, objectID: ObjectID(key: wire.authority, path: try wire.path.map(segment)),
                               fragment: try wire.fragment.map(parseFragment))
        case ("vernier", "resources"), ("viking", "resources"):
            return try legacyResources(wire, scope: scope)
        case ("vernier", "task"):
            guard wire.path.count == 1, wire.fragment == nil else { throw Code.invalidURI }
            var alias = LegacyAlias(kind: .task, objectID: ObjectID(number: try number(scope)))
            if let query = wire.query {
                let fields = try pairs(query)
                guard fields.count == 1, let project = fields["project"] else { throw Code.invalidURI }
                alias.project = try projectKey(decode(project, clientQuery: true))
            }
            return alias
        case ("vernier", "results"):
            guard wire.query == nil, wire.fragment == nil else { throw Code.invalidURI }
            let (id, revision) = try revisionResource(wire.path[...], kind: .publishedResult)
            return LegacyAlias(kind: .result, objectID: id, revision: revision)
        default:
            throw Code.invalidURI
        }
    }
}

private extension VernierURI {
    struct WireURI {
        let scheme: String
        let authority: String
        let path: [String]
        let query: String?
        let fragment: String?

        init(_ raw: String, limit: Int) throws {
            guard raw.utf8.count <= limit, raw.utf8.allSatisfy({ $0 > 32 && $0 < 127 && $0 != 92 }),
                  let delimiter = raw.range(of: "://", options: .literal) else { throw Code.invalidURI }
            scheme = raw[..<delimiter.lowerBound].lowercased()
            let (beforeFragment, fragment) = cut(String(raw[delimiter.upperBound...]), at: "#")
            let (address, query) = cut(beforeFragment, at: "?")
            let (authority, path) = cut(address, at: "/")
            guard !authority.isEmpty else { throw Code.invalidURI }
            self.authority = authority
            self.path = path.map(splitPath) ?? []
            self.query = query
            self.fragment = fragment
        }
    }
    static func parseAuthority(_ raw: String) throws -> Authority {
        let (host, rawPort) = cut(raw.lowercased(), at: ":")
        if !host.contains(".") {
            guard rawPort == nil else { throw Code.invalidURI }
            if host == "self" { return Authority(kind: .self) }
            if host == "local" { return Authority(kind: .local) }
            let id = String(host.dropFirst(2))
            if host.hasPrefix("s-"), isUUID(id) { return Authority(kind: .instance, value: id) }
            if host.hasPrefix("c-"), isHex(id, count: 32) { return Authority(kind: .channel, value: id) }
            throw Code.invalidURI
        }
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        guard host.utf8.count <= 253, labels.allSatisfy({ label in
            let bytes = label.utf8
            return bytes.count <= 63 && bytes.first.map(isAlnum) == true && bytes.last.map(isAlnum) == true &&
                bytes.allSatisfy { isAlnum($0) || $0 == 45 }
        }), let last = labels.last, !last.utf8.allSatisfy(isDigit) else { throw Code.invalidURI }
        // Some URL implementations interpret hexadecimal DNS labels as IPv4 addresses.
        if labels.count <= 4 && labels.allSatisfy({ label in
            label.utf8.allSatisfy(isDigit) ||
                (label.hasPrefix("0x") && label.utf8.count > 2 && label.utf8.dropFirst(2).allSatisfy { hex($0) != nil })
        }) { throw Code.invalidURI }
        var port: UInt16?
        if let rawPort {
            let n = try number(rawPort)
            guard let valid = UInt16(exactly: n) else { throw Code.invalidURI }
            port = valid == 443 ? nil : valid
        }
        return Authority(kind: .dns, value: host, port: port)
    }
    static func parseProject(_ parts: ArraySlice<String>, local: Bool) throws -> String? {
        guard let first = parts.first else { return nil }
        if first == "id" {
            guard parts.count == 2, let last = parts.last else { throw Code.invalidURI }
            let id = try segment(last)
            guard isUUID(id) else { throw Code.invalidURI }
            return "id/" + id.lowercased()
        }
        if first == "this", parts.count == 1 { return first }
        let names = try parts.map(segment)
        guard names.first != "this", names.first != "id", names.allSatisfy({ isSlug($0, local: local) }) else {
            throw Code.invalidURI
        }
        return names.joined(separator: "/")
    }
    static func parseResource(_ parts: ArraySlice<String>, authority: Authority) throws -> ParsedURI {
        guard parts.count >= 2, let branch = parts.first else { throw Code.invalidURI }
        let tail = parts.dropFirst()
        let rawID = parts[parts.startIndex + 1]
        switch branch {
        case "repos":
            let repo = try segment(rawID)
            let uuid = uuidShape(repo)
            guard uuid ? isUUID(repo) : isSlug(repo, local: authority.kind == .local) else { throw Code.invalidURI }
            var result = try repoResource(tail.dropFirst(), authority: authority)
            result.repository = uuid ? repo.lowercased() : repo
            return result
        case "tasks", "requests", "runs", "waves", "letters":
            guard parts.count == 2, let kind = ResourceKind(rawValue: String(branch.dropLast())) else {
                throw Code.invalidURI
            }
            let id = try segment(rawID)
            let (prefix, suffix) = kind == .task ? cut(id, at: "-") : (id, nil)
            if suffix != nil {
                let bytes = prefix.utf8
                guard (2...10).contains(bytes.count), prefix != "MAIL", bytes.first.map(isUpper) == true,
                      bytes.allSatisfy({ isUpper($0) || isDigit($0) }) else { throw Code.invalidURI }
            }
            return ParsedURI(authority: authority, kind: kind, objectID: ObjectID(number: try number(suffix ?? id)),
                             taskPrefix: suffix == nil ? nil : prefix)
        case "signals", "results":
            let kind: ResourceKind = branch == "signals" ? .signal : .publishedResult
            let (id, revision) = try revisionResource(tail, kind: kind)
            return ParsedURI(authority: authority, kind: kind, objectID: id, revision: revision)
        case "knowledge", "memory":
            let knowledge = branch == "knowledge"
            let selectors = knowledge ? tail.dropFirst() : tail
            guard (!knowledge || rawID == "sources"), selectors.count >= 2, let source = selectors.first else {
                throw Code.invalidURI
            }
            let key = try segment(source)
            guard isSlug(key) else { throw Code.invalidURI }
            let id = ObjectID(key: key, path: try selectors.dropFirst().map(segment))
            return ParsedURI(authority: authority, kind: knowledge ? .knowledgeDocument : .memoryEntry, objectID: id)
        default:
            return try repoResource(parts, authority: authority)
        }
    }
    static func repoResource(_ parts: ArraySlice<String>, authority: Authority) throws -> ParsedURI {
        guard parts.count >= 2, let branch = parts.first else { throw Code.invalidURI }
        if branch == "files" {
            return ParsedURI(authority: authority, kind: .file, objectID: ObjectID(path: try parts.dropFirst().map(segment)))
        }
        guard parts.count == 2, let rawKey = parts.last else { throw Code.invalidURI }
        let key = try segment(rawKey)
        let kind: ResourceKind
        switch branch {
        case "adr":
            let digits = key.utf8.dropFirst(4)
            guard key.hasPrefix("ADR-"), digits.count == 4, digits.allSatisfy(isDigit) else { throw Code.invalidURI }
            kind = .adr
        case "c4", "specs":
            guard isSlug(key) else { throw Code.invalidURI }
            kind = branch == "c4" ? .c4Component : .spec
        default:
            throw Code.invalidURI
        }
        return ParsedURI(authority: authority, kind: kind, objectID: ObjectID(key: key))
    }
    static func revisionResource(_ parts: ArraySlice<String>, kind: ResourceKind) throws -> (ObjectID, Revision?) {
        guard let rawKey = parts.first else { throw Code.invalidURI }
        let id = ObjectID(key: try segment(rawKey))
        if parts.count == 1 { return (id, nil) }
        guard parts.count == 3, parts[parts.startIndex + 1] == "revisions", let rawNumber = parts.last else {
            throw Code.invalidURI
        }
        return (id, Revision(kind: kind == .signal ? .signalRevision : .resultRevision,
                             number: try number(segment(rawNumber))))
    }
    static func parseQuery(_ query: String, into uri: inout ParsedURI) throws {
        for (key, raw) in try pairs(query) {
            switch key {
            case "at", "ref":
                guard uri.kind.isGit, uri.revision == nil else { throw Code.invalidURI }
                if key == "at" {
                    let oid = try segment(raw)
                    guard isHex(oid, count: 40) || isHex(oid, count: 64) else { throw Code.invalidURI }
                    uri.revision = Revision(kind: .gitCommit, value: oid.lowercased())
                } else {
                    uri.revision = Revision(kind: .gitRef, value: try gitRef(raw))
                }
            case "tier":
                let tier = try segment(raw)
                guard ["l0", "l1", "l2"].contains(tier) else { throw Code.invalidURI }
                uri.tier = tier
            case "view":
                let view = try segment(raw)
                guard isSlug(view) else { throw Code.invalidURI }
                uri.view = view
            default:
                throw Code.invalidURI
            }
        }
    }
    static func gitRef(_ raw: String) throws -> String {
        let parts = splitPath(raw)
        guard parts.count >= 2, parts.first == "refs" else { throw Code.invalidURI }
        let names = try parts.map(segment)
        let forbidden = " ~^:?*[\\".unicodeScalars
        guard names.allSatisfy({ name in
            name.utf8.first != 46 && !name.utf8.suffix(5).elementsEqual(".lock".utf8) &&
                name.range(of: "..", options: .literal) == nil && name.range(of: "@{", options: .literal) == nil &&
                !name.unicodeScalars.contains(where: { forbidden.contains($0) })
        }), names.last?.utf8.last != 46 else { throw Code.invalidURI }
        return names.joined(separator: "/")
    }
    static func parseFragment(_ raw: String) throws -> String {
        let (key, tail) = cut(raw, at: "=")
        if let tail, key == "chunk" || key == "sym" {
            let value = try decode(tail)
            guard !value.isEmpty else { throw Code.invalidURI }
            return key + "=" + value
        }
        let anchor = try decode(raw)
        let bytes = anchor.utf8
        guard !anchor.isEmpty, !bytes.starts(with: "chunk=".utf8), !bytes.starts(with: "sym=".utf8),
              anchor != "s-" else { throw Code.invalidURI }
        if anchor == "L" || (bytes.first == 76 && bytes.dropFirst().first.map(isDigit) == true) {
            let tail = String(decoding: bytes.dropFirst(), as: UTF8.self)
            let range = tail.range(of: "-L", options: .literal)
            let start = try number(range.map { String(tail[..<$0.lowerBound]) } ?? tail)
            if let range, try number(String(tail[range.upperBound...])) < start { throw Code.invalidURI }
        }
        return anchor
    }
    static func legacyResources(_ wire: WireURI, scope: String) throws -> LegacyAlias {
        guard wire.query == nil, wire.fragment == nil, scope == "git" || scope == "local",
              !wire.path.contains(where: { $0.lowercased().contains("%2e") }) else { throw Code.invalidURI }
        let trailingSlash = wire.path.last == ""
        let parts = trailingSlash ? wire.path.dropLast() : wire.path[...]
        var keys = try parts.dropFirst().map(segment)[...]
        let kind: LegacyAlias.Kind = wire.scheme == "viking" ? .vikingResources : .vernierResources
        var alias = LegacyAlias(kind: kind, scope: scope)
        if scope == "git" {
            guard let repo = keys.popFirst() else { throw Code.invalidURI }
            alias.repoKey = repo
        }
        if trailingSlash || (scope == "git" && keys.isEmpty) { alias.scopeOnly = true }
        if !keys.isEmpty { alias.objectID = ObjectID(path: Array(keys)) }
        guard alias.objectID != nil || alias.scopeOnly == true else { throw Code.invalidURI }
        return alias
    }
    static func formatResource(_ uri: ParsedURI) -> String {
        let id = uri.objectID
        let key = encode(id.key ?? "")
        let path = encodePath(id.path ?? [])
        switch uri.kind {
        case .task: return "tasks/" + (uri.taskPrefix.map { encode($0) + "-" } ?? "") + String(id.number ?? 0)
        case .run, .request, .wave, .letter: return uri.kind.rawValue + "s/" + String(id.number ?? 0)
        case .signal, .publishedResult:
            let branch = uri.kind == .signal ? "signals/" : "results/"
            let revision = uri.revision?.number.map { "/revisions/\($0)" } ?? ""
            return branch + key + revision
        case .knowledgeDocument: return "knowledge/sources/" + key + "/" + path
        case .memoryEntry: return "memory/" + key + "/" + path
        case .file: return "files/" + path
        case .adr: return "adr/" + key
        case .c4Component: return "c4/" + key
        case .spec: return "specs/" + key
        }
    }
    static func pairs(_ raw: String) throws -> [String: String] {
        var fields: [String: String] = [:]
        for pair in raw.split(separator: "&", omittingEmptySubsequences: false) {
            let (key, value) = cut(String(pair), at: "=")
            guard let value, fields.updateValue(value, forKey: key) == nil else { throw Code.invalidURI }
        }
        return fields
    }
    static func cut(_ raw: String, at delimiter: Unicode.Scalar) -> (String, String?) {
        let parts = raw.unicodeScalars.split(separator: delimiter, maxSplits: 1, omittingEmptySubsequences: false)
        return (String(parts[0]), parts.count == 2 ? String(parts[1]) : nil)
    }
    static func splitPath(_ raw: String) -> [String] {
        raw.unicodeScalars.split(separator: "/", omittingEmptySubsequences: false).map { String($0) }
    }
    static func segment(_ raw: String) throws -> String {
        let value = try decode(raw)
        guard !value.isEmpty, value != ".", value != "..", !value.utf8.contains(58) else { throw Code.invalidURI }
        return value
    }
    static func decode(_ raw: String, clientQuery: Bool = false) throws -> String {
        let queryBytes = "!$'()*+,;=:@/?".utf8
        var bytes = raw.utf8.makeIterator()
        var output: [UInt8] = []
        while let byte = bytes.next() {
            if byte == 37 {
                guard let high = bytes.next().flatMap(hex), let low = bytes.next().flatMap(hex) else {
                    throw Code.invalidURI
                }
                let decoded = high * 16 + low
                guard clientQuery || !"-/\\%".utf8.contains(decoded) else { throw Code.invalidURI }
                output.append(decoded)
            } else {
                guard isUnreserved(byte) || (clientQuery && queryBytes.contains(byte)) else { throw Code.invalidURI }
                output.append(byte)
            }
        }
        let value = String(decoding: output, as: UTF8.self)
        // Invalid sequences are replaced during decoding and fail the byte comparison.
        guard value.utf8.elementsEqual(output), !value.unicodeScalars.contains(where: {
            isControl($0) && !(clientQuery && [9, 10, 13].contains($0.value))
        }) else { throw Code.invalidURI }
        return value
    }
    static func encodePath(_ path: [String]) -> String { path.map(encode).joined(separator: "/") }
    static func encode(_ value: String) -> String {
        let hexDigits = Array("0123456789ABCDEF".utf8)
        return String(decoding: value.utf8.flatMap { byte in
            isUnreserved(byte) ? [byte] : [37, hexDigits[Int(byte >> 4)], hexDigits[Int(byte & 15)]]
        }, as: UTF8.self)
    }
    static func projectKey(_ value: String) throws -> String {
        guard isHex(value, count: 64), value == value.lowercased() else { throw Code.invalidURI }
        return value
    }
    static func number(_ value: String) throws -> Int64 {
        guard let first = value.utf8.first, first != 48, value.utf8.allSatisfy(isDigit),
              let number = Int64(value), number <= 9_007_199_254_740_991 else { throw Code.invalidURI }
        return number
    }
    static func isSlug(_ value: String, local: Bool = false) -> Bool {
        value.utf8.first.map(isAlnum) == true &&
            value.utf8.allSatisfy { isUnreserved($0) && !isUpper($0) && (local || $0 != 126) }
    }
    static func isUUID(_ value: String) -> Bool {
        uuidShape(value) && value != "00000000-0000-0000-0000-000000000000"
    }
    static func uuidShape(_ value: String) -> Bool {
        let parts = value.utf8.split(separator: 45, omittingEmptySubsequences: false)
        return parts.map(\.count) == [8, 4, 4, 4, 12] && parts.allSatisfy { $0.allSatisfy { hex($0) != nil } }
    }
    static func isHex(_ value: String, count: Int) -> Bool {
        value.utf8.count == count && value.utf8.allSatisfy { hex($0) != nil }
    }
    static func hex(_ byte: UInt8) -> UInt8? {
        switch byte {
        case 48...57: return byte - 48
        case 65...70: return byte - 55
        case 97...102: return byte - 87
        default: return nil
        }
    }
    static func isControl(_ scalar: Unicode.Scalar) -> Bool { scalar.properties.generalCategory == .control }
    static func isDigit(_ byte: UInt8) -> Bool { (48...57).contains(byte) }
    static func isUpper(_ byte: UInt8) -> Bool { (65...90).contains(byte) }
    static func isAlnum(_ byte: UInt8) -> Bool { isDigit(byte) || isUpper(byte) || (97...122).contains(byte) }
    static func isUnreserved(_ byte: UInt8) -> Bool { isAlnum(byte) || "-._~".utf8.contains(byte) }
}

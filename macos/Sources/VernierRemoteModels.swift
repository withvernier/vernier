import CryptoKit
import Foundation

enum RemoteAuthMode: String, Codable, Hashable, CaseIterable, Sendable {
    case oidc
    case sessionCookie
    case bearerToken
    case mtls

    var requiresTokenInKeychain: Bool {
        self == .bearerToken
    }

    var supportsInteractiveSSO: Bool {
        self == .oidc || self == .sessionCookie
    }

    func displayTitle(locale: String? = nil) -> String {
        switch self {
        case .oidc: return VernierL10n.t("remote.auth.oidc", locale: locale)
        case .sessionCookie: return VernierL10n.t("remote.auth.sessionCookie", locale: locale)
        case .bearerToken: return VernierL10n.t("remote.auth.bearerToken", locale: locale)
        case .mtls: return VernierL10n.t("remote.auth.mtls", locale: locale)
        }
    }
}

struct RemoteServerProfile: Codable, Hashable, Identifiable, Sendable {
    let id: UUID
    var name: String
    var baseURL: URL
    var authMode: RemoteAuthMode
    var clientCertPersistentRef: Data?
    var pinnedCertSHA256: String?
    var allowInsecureHTTP: Bool
    var lastProjectID: String?

    init(
        id: UUID = UUID(),
        name: String,
        baseURL: URL,
        authMode: RemoteAuthMode = .oidc,
        clientCertPersistentRef: Data? = nil,
        pinnedCertSHA256: String? = nil,
        allowInsecureHTTP: Bool = false,
        lastProjectID: String? = nil
    ) {
        self.id = id
        self.name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        self.baseURL = baseURL
        self.authMode = authMode
        self.clientCertPersistentRef = clientCertPersistentRef
        self.pinnedCertSHA256 = Self.normalizePinnedSHA256(pinnedCertSHA256)
        self.allowInsecureHTTP = allowInsecureHTTP
        self.lastProjectID = Self.sanitizeProjectID(lastProjectID)
    }

    var isHTTPS: Bool {
        baseURL.scheme?.lowercased() == "https"
    }

    var isTransportAllowed: Bool {
        isHTTPS || (allowInsecureHTTP && baseURL.scheme?.lowercased() == "http")
    }

    var isTrustedForAutomation: Bool {
        isHTTPS
    }

    var hostDisplay: String {
        let host = (baseURL.host ?? "").lowercased()
        guard !host.isEmpty else { return baseURL.absoluteString }
        let port = DeskProcessHelpers.effectivePort(for: baseURL)
        let defaultPort = isHTTPS ? 443 : 80
        return port == defaultPort ? host : "\(host):\(port)"
    }

    var displayName: String {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? hostDisplay : trimmed
    }

    var normalizedOrigin: String {
        let scheme = (baseURL.scheme ?? "https").lowercased()
        return "\(scheme)://\(hostDisplay)"
    }

    func entryURL(projectID: String? = nil) -> URL {
        guard let slug = Self.sanitizeProjectID(projectID ?? lastProjectID) else {
            return baseURL
        }
        guard var parts = URLComponents(url: baseURL, resolvingAgainstBaseURL: false) else {
            return baseURL
        }
        var basePath = parts.path
        while basePath.hasSuffix("/") {
            basePath.removeLast()
        }
        parts.path = "\(basePath)/p/\(slug)/"
        return parts.url ?? baseURL
    }

    private func endpointURL(path: String, queryItems: [URLQueryItem]? = nil) -> URL {
        let normalizedPath = path.hasPrefix("/") ? path : "/\(path)"
        guard var parts = URLComponents(url: baseURL, resolvingAgainstBaseURL: false) else {
            return baseURL.appendingPathComponent(String(normalizedPath.dropFirst()))
        }
        var basePath = parts.path
        while basePath.hasSuffix("/") {
            basePath.removeLast()
        }
        parts.path = "\(basePath)\(normalizedPath)"
        parts.queryItems = queryItems
        parts.fragment = nil
        return parts.url ?? baseURL.appendingPathComponent(String(normalizedPath.dropFirst()))
    }

    func readyzURL() -> URL {
        endpointURL(path: "/readyz")
    }

    func capabilitiesURL() -> URL {
        endpointURL(path: "/api/capabilities")
    }

    func authSessionURL(includeToken: Bool = true) -> URL {
        let query = includeToken ? [URLQueryItem(name: "include_token", value: "1")] : nil
        return endpointURL(path: "/api/auth/session", queryItems: query)
    }

    func healthCheckURL() -> URL {
        readyzURL()
    }

    func isTrustedOrigin(_ url: URL) -> Bool {
        guard isTransportAllowed,
              let scheme = url.scheme?.lowercased(),
              let host = url.host?.lowercased() else {
            return false
        }
        let port = DeskProcessHelpers.effectivePort(for: url)
        return isTrustedSecurityOrigin(protocol: scheme, host: host, port: port)
    }

    func isTrustedSecurityOrigin(protocol rawScheme: String, host rawHost: String, port rawPort: Int) -> Bool {
        guard isTransportAllowed,
              let expectedScheme = baseURL.scheme?.lowercased(),
              let expectedHost = baseURL.host?.lowercased() else {
            return false
        }
        let scheme = rawScheme.lowercased()
        let host = rawHost.lowercased()
        guard !scheme.isEmpty, scheme == expectedScheme, host == expectedHost else {
            return false
        }
        if scheme != "https" && !allowInsecureHTTP {
            return false
        }
        let effectivePort = rawPort == 0 ? (scheme == "https" ? 443 : 80) : rawPort
        return effectivePort == DeskProcessHelpers.effectivePort(for: baseURL)
    }

    static func normalizeBaseURL(_ raw: String, allowInsecureHTTP: Bool) -> URL? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              let url = URL(string: trimmed),
              var parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
              let scheme = parts.scheme?.lowercased(),
              let host = parts.host?.trimmingCharacters(in: .whitespacesAndNewlines),
              !host.isEmpty,
              parts.user == nil,
              parts.password == nil,
              parts.fragment == nil else {
            return nil
        }
        if scheme == "http" {
            guard allowInsecureHTTP else { return nil }
        } else if scheme != "https" {
            return nil
        }
        parts.scheme = scheme
        parts.host = host.lowercased()
        parts.query = nil
        parts.fragment = nil
        var path = parts.path
        while path.count > 1 && path.hasSuffix("/") {
            path.removeLast()
        }
        if path == "/" {
            path = ""
        }
        parts.path = path
        return parts.url
    }

    static func normalizePinnedSHA256(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let cleaned = raw
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: ":", with: "")
            .replacingOccurrences(of: " ", with: "")
            .lowercased()
        guard cleaned.count == 64, cleaned.allSatisfy({ ("0"..."9").contains($0) || ("a"..."f").contains($0) }) else {
            return nil
        }
        return cleaned
    }

    static func sanitizeProjectID(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              trimmed != ".",
              trimmed != "..",
              !trimmed.contains("/"),
              !trimmed.contains("\\"),
              trimmed.unicodeScalars.allSatisfy({ $0.value >= 0x21 && $0.value < 0x7f }) else {
            return nil
        }
        return trimmed
    }

    static func deterministicUUID(seed: String) -> UUID {
        var bytes = Array(SHA256.hash(data: Data(seed.utf8)).prefix(16))
        bytes[6] = (bytes[6] & 0x0f) | 0x50
        bytes[8] = (bytes[8] & 0x3f) | 0x80
        return UUID(uuid: (
            bytes[0], bytes[1], bytes[2], bytes[3], bytes[4], bytes[5], bytes[6], bytes[7],
            bytes[8], bytes[9], bytes[10], bytes[11], bytes[12], bytes[13], bytes[14], bytes[15]
        ))
    }

    static func deterministicProfileID(forURL url: URL) -> UUID {
        deterministicUUID(seed: "vernier-remote-profile:\(url.absoluteString.lowercased())")
    }

    static func migratedFromLegacyExternalURL(_ url: URL) -> RemoteServerProfile {
        let isHTTP = url.scheme?.lowercased() == "http"
        let normalized = normalizeBaseURL(url.absoluteString, allowInsecureHTTP: isHTTP) ?? url
        return RemoteServerProfile(
            id: deterministicProfileID(forURL: normalized),
            name: normalized.host ?? "Remote Server",
            baseURL: normalized,
            authMode: .sessionCookie,
            allowInsecureHTTP: isHTTP
        )
    }
}

enum DeskTarget: Hashable, Codable, Sendable {
    case localProject(canonicalPath: String)
    case remoteProject(profileID: UUID, projectID: String?)
    case demo

    var registryKey: String {
        switch self {
        case .localProject(let canonicalPath):
            return "local:\(canonicalPath)"
        case .remoteProject(let profileID, let projectID):
            let cleanProject = RemoteServerProfile.sanitizeProjectID(projectID) ?? ""
            return "remote:\(profileID.uuidString.lowercased()):\(cleanProject)"
        case .demo:
            return "demo"
        }
    }

    // Preserves legacy canonical-path keys for local windows and demoKey for demo windows.
    var windowRegistryKey: String {
        switch self {
        case .localProject(let canonicalPath):
            return canonicalPath
        case .remoteProject:
            return registryKey
        case .demo:
            return ProjectWindowRegistry.demoKey
        }
    }

    var isLocal: Bool {
        if case .localProject = self { return true }
        return false
    }

    var isRemote: Bool {
        if case .remoteProject = self { return true }
        return false
    }

    var isDemo: Bool {
        if case .demo = self { return true }
        return false
    }

    var canonicalPath: String? {
        if case .localProject(let path) = self { return path }
        return nil
    }

    var remoteProfileID: UUID? {
        if case .remoteProject(let profileID, _) = self { return profileID }
        return nil
    }

    var remoteProjectID: String? {
        if case .remoteProject(_, let projectID) = self { return projectID }
        return nil
    }
}

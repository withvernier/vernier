import AppKit
import AuthenticationServices
import Foundation
import WebKit

struct RemoteAuthProvider: Equatable, Sendable {
    let id: String
    let name: String
    let loginURL: String?
}

struct RemoteSessionCookie: Equatable, Sendable {
    let name: String
    let value: String
}

enum RemoteAuthCallbackResult: Equatable, Sendable {
    case sessionCookie(name: String, value: String)
    case bearerToken(String)
    case authorizationCode(code: String, state: String?, provider: String)
    case completed
    case failed(String)
}

enum VernierRemoteAuthError: Error, LocalizedError, Equatable, Sendable {
    case invalidAuthURL
    case cancelled
    case serverError(String)
    case invalidCallback

    var errorDescription: String? {
        switch self {
        case .invalidAuthURL:
            return "Invalid server authentication URL"
        case .cancelled:
            return "Sign-in was cancelled"
        case .serverError(let detail):
            return detail
        case .invalidCallback:
            return "Invalid authentication callback"
        }
    }
}

@MainActor
final class VernierRemoteAuthCoordinator: NSObject, ASWebAuthenticationPresentationContextProviding {
    nonisolated static let callbackScheme = "vernier"
    nonisolated static let callbackURLString = "vernier://auth-callback"
    nonisolated static let defaultSessionCookieName = "vrn_user_session"
    nonisolated static let defaultOAuthProvider = "github"

    private weak var anchorWindow: NSWindow?
    private var activeSession: ASWebAuthenticationSession?

    nonisolated static func sanitizeProviderID(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let cleaned = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !cleaned.isEmpty,
              cleaned.unicodeScalars.allSatisfy({
                  ("a"..."z").contains(Character($0)) || ("0"..."9").contains(Character($0)) || $0 == "-" || $0 == "_"
              }) else {
            return nil
        }
        return cleaned
    }

    nonisolated static func sanitizedRelativeLoginPath(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.hasPrefix("/"),
              !trimmed.hasPrefix("//"),
              !trimmed.contains("\\"),
              !trimmed.contains("\u{0}"),
              !trimmed.contains("?"),
              !trimmed.contains("#") else {
            return nil
        }
        let segments = trimmed.split(separator: "/", omittingEmptySubsequences: false)
        if segments.contains("..") || segments.contains(".") {
            return nil
        }
        return trimmed
    }

    nonisolated static func parseAuthProviders(from data: Data) -> [RemoteAuthProvider] {
        guard let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let rawList = obj["auth_providers"] as? [Any] else {
            return []
        }
        var seen: Set<String> = []
        var result: [RemoteAuthProvider] = []
        for item in rawList {
            if let rawString = item as? String {
                guard let id = sanitizeProviderID(rawString), !seen.contains(id) else { continue }
                seen.insert(id)
                let label = rawString.trimmingCharacters(in: .whitespacesAndNewlines)
                result.append(RemoteAuthProvider(id: id, name: label, loginURL: nil))
                continue
            }
            if let dict = item as? [String: Any] {
                guard let id = sanitizeProviderID(dict["id"] as? String), !seen.contains(id) else { continue }
                seen.insert(id)
                let rawName = (dict["name"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                let name = rawName.isEmpty ? id : rawName
                let loginURL = sanitizedRelativeLoginPath(dict["login_url"] as? String)
                result.append(RemoteAuthProvider(id: id, name: name, loginURL: loginURL))
            }
        }
        return result
    }

    nonisolated static func selectAuthProvider(
        preferred: String?,
        discovered: [RemoteAuthProvider]
    ) -> RemoteAuthProvider {
        if let clean = sanitizeProviderID(preferred) {
            if let match = discovered.first(where: { $0.id == clean }) {
                return match
            }
            return RemoteAuthProvider(id: clean, name: clean, loginURL: nil)
        }
        if let first = discovered.first {
            return first
        }
        return RemoteAuthProvider(id: defaultOAuthProvider, name: defaultOAuthProvider, loginURL: nil)
    }

    nonisolated static func fetchAuthProviders(
        profile: RemoteServerProfile,
        secretStore: VernierSecretStore = VernierKeychain.shared,
        timeout: TimeInterval = VernierRemoteProbe.defaultTimeout
    ) async -> [RemoteAuthProvider] {
        guard profile.isTransportAllowed else { return [] }
        let session = RemoteTLSSessionDelegate.makeSession(
            profile: profile,
            secretStore: secretStore,
            timeout: timeout
        )
        defer { session.invalidateAndCancel() }

        var request = URLRequest(url: profile.capabilitiesURL())
        request.httpMethod = "GET"
        request.timeoutInterval = timeout
        request.cachePolicy = .reloadIgnoringLocalCacheData
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        do {
            let (data, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse, http.statusCode == 200 else {
                return []
            }
            return parseAuthProviders(from: data)
        } catch {
            return []
        }
    }

    nonisolated static func buildSSOStartURL(
        for profile: RemoteServerProfile,
        provider: String? = nil,
        loginURLPath: String? = nil,
        redirectURI: String = callbackURLString
    ) -> URL? {
        guard profile.isTransportAllowed,
              var parts = URLComponents(url: profile.baseURL, resolvingAgainstBaseURL: false) else {
            return nil
        }
        var basePath = parts.path
        while basePath.hasSuffix("/") {
            basePath.removeLast()
        }
        if let customPath = sanitizedRelativeLoginPath(loginURLPath) {
            if !basePath.isEmpty && !customPath.hasPrefix("\(basePath)/") && customPath != basePath {
                parts.path = "\(basePath)\(customPath)"
            } else {
                parts.path = customPath
            }
        } else {
            let resolvedProvider = sanitizeProviderID(provider) ?? defaultOAuthProvider
            parts.path = "\(basePath)/api/auth/login/\(resolvedProvider)"
        }
        parts.queryItems = [
            URLQueryItem(name: "redirect", value: redirectURI),
        ]
        parts.fragment = nil
        return parts.url
    }

    nonisolated static func parseCallbackURL(
        _ url: URL,
        provider: String = defaultOAuthProvider
    ) -> RemoteAuthCallbackResult {
        guard let parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
              parts.scheme?.lowercased() == callbackScheme,
              parts.host?.lowercased() == "auth-callback" else {
            return .failed("Unexpected callback URL")
        }
        var params: [String: String] = [:]
        for item in parts.queryItems ?? [] {
            if let value = item.value, params[item.name] == nil {
                params[item.name] = value
            }
        }
        if let err = params["error"], !err.isEmpty {
            let desc = params["error_description"]?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return .failed(desc.isEmpty ? err : desc)
        }
        if let session = params["session_token"] ?? params["session"], !session.isEmpty {
            let name = params["cookie_name"].flatMap { $0.isEmpty ? nil : $0 } ?? defaultSessionCookieName
            return .sessionCookie(name: name, value: session)
        }
        if let token = params["token"] ?? params["access_token"], !token.isEmpty {
            return .bearerToken(token)
        }
        if let code = params["code"], !code.isEmpty {
            let resolvedProvider = sanitizeProviderID(params["provider"])
                ?? sanitizeProviderID(provider)
                ?? defaultOAuthProvider
            return .authorizationCode(code: code, state: params["state"], provider: resolvedProvider)
        }
        return .completed
    }

    nonisolated static func makeBearerSessionExchangeRequest(
        for profile: RemoteServerProfile,
        bearerToken: String,
        timeout: TimeInterval = VernierRemoteProbe.defaultTimeout
    ) -> URLRequest? {
        let trimmed = bearerToken.trimmingCharacters(in: .whitespacesAndNewlines)
        guard profile.isTransportAllowed, !trimmed.isEmpty else { return nil }
        var request = URLRequest(url: profile.authSessionURL(includeToken: true))
        request.httpMethod = "POST"
        request.timeoutInterval = timeout
        request.cachePolicy = .reloadIgnoringLocalCacheData
        request.httpShouldHandleCookies = false
        request.setValue("Bearer \(trimmed)", forHTTPHeaderField: "Authorization")
        request.setValue("1", forHTTPHeaderField: "X-VRN-Desk")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        return request
    }

    nonisolated static func parseSessionExchangeResponse(
        data: Data,
        response: HTTPURLResponse?,
        for profile: RemoteServerProfile
    ) -> RemoteSessionCookie? {
        var preferredName = defaultSessionCookieName
        if !data.isEmpty,
           let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] {
            if let rawName = (obj["cookie_name"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
               !rawName.isEmpty {
                preferredName = rawName
            }
            let rawToken = (obj["session_token"] as? String) ?? (obj["session"] as? String)
            if let token = rawToken?.trimmingCharacters(in: .whitespacesAndNewlines), !token.isEmpty {
                return RemoteSessionCookie(name: preferredName, value: token)
            }
        }
        guard let http = response else { return nil }
        var headers: [String: String] = [:]
        for (key, value) in http.allHeaderFields {
            if let k = key as? String, let v = value as? String {
                headers[k] = v
            }
        }
        let cookieURL = http.url ?? profile.baseURL
        let cookies = HTTPCookie.cookies(withResponseHeaderFields: headers, for: cookieURL)
        if let exact = cookies.first(where: { $0.name == preferredName && !$0.value.isEmpty }) {
            return RemoteSessionCookie(name: exact.name, value: exact.value)
        }
        if let first = cookies.first(where: { !$0.value.isEmpty }) {
            return RemoteSessionCookie(name: first.name, value: first.value)
        }
        return nil
    }

    static func exchangeBearerTokenForSessionCookie(
        profile: RemoteServerProfile,
        bearerToken: String,
        websiteDataStore: WKWebsiteDataStore,
        secretStore: VernierSecretStore = VernierKeychain.shared,
        timeout: TimeInterval = VernierRemoteProbe.defaultTimeout
    ) async -> Bool {
        guard let request = makeBearerSessionExchangeRequest(
            for: profile,
            bearerToken: bearerToken,
            timeout: timeout
        ) else {
            return false
        }
        let session = RemoteTLSSessionDelegate.makeSession(
            profile: profile,
            secretStore: secretStore,
            timeout: timeout,
            allowCookies: false
        )
        defer { session.invalidateAndCancel() }

        do {
            let (data, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse else { return false }
            guard (200...299).contains(http.statusCode) else {
                if http.statusCode == 404 {
                    VernierLog.bridge.info("Remote server returned 404 on /api/auth/session; falling back to Bearer header")
                } else {
                    VernierLog.bridge.warning("Remote /api/auth/session exchange returned HTTP \(http.statusCode)")
                }
                return false
            }
            guard let parsed = parseSessionExchangeResponse(data: data, response: http, for: profile),
                  let cookie = makeSessionCookie(name: parsed.name, value: parsed.value, for: profile) else {
                return false
            }
            await websiteDataStore.httpCookieStore.setCookie(cookie)
            return true
        } catch {
            VernierLog.bridge.warning("Remote /api/auth/session exchange failed: \(error.localizedDescription, privacy: .public)")
            return false
        }
    }

    nonisolated static func makeSessionCookie(
        name: String,
        value: String,
        for profile: RemoteServerProfile
    ) -> HTTPCookie? {
        guard let host = profile.baseURL.host, !host.isEmpty else { return nil }
        var props: [HTTPCookiePropertyKey: Any] = [
            .domain: host,
            .path: "/",
            .name: name,
            .value: value,
            .sameSitePolicy: HTTPCookieStringPolicy.sameSiteLax,
        ]
        if profile.isHTTPS {
            props[.secure] = "TRUE"
        }
        return HTTPCookie(properties: props)
    }

    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        anchorWindow ?? NSApp.keyWindow ?? NSApp.windows.first ?? ASPresentationAnchor()
    }

    func signIn(
        profile: RemoteServerProfile,
        provider: String? = nil,
        anchorWindow: NSWindow?,
        websiteDataStore: WKWebsiteDataStore,
        secretStore: VernierSecretStore = VernierKeychain.shared
    ) async -> Result<RemoteAuthCallbackResult, Error> {
        let discovered = await Self.fetchAuthProviders(profile: profile, secretStore: secretStore)
        let selected = Self.selectAuthProvider(preferred: provider, discovered: discovered)
        guard let authURL = Self.buildSSOStartURL(
            for: profile,
            provider: selected.id,
            loginURLPath: selected.loginURL
        ) else {
            return .failure(VernierRemoteAuthError.invalidAuthURL)
        }
        self.anchorWindow = anchorWindow

        let callbackURL: URL
        do {
            callbackURL = try await startSession(url: authURL)
        } catch {
            return .failure(error)
        }

        let parsed = Self.parseCallbackURL(callbackURL, provider: selected.id)
        switch parsed {
        case .failed(let detail):
            return .failure(VernierRemoteAuthError.serverError(detail))
        case .sessionCookie(let name, let value):
            if let cookie = Self.makeSessionCookie(name: name, value: value, for: profile) {
                await websiteDataStore.httpCookieStore.setCookie(cookie)
            }
            return .success(parsed)
        case .bearerToken(let token):
            do {
                try secretStore.saveToken(token, for: profile.id)
            } catch {
                return .failure(error)
            }
            return .success(parsed)
        case .authorizationCode, .completed:
            return .success(parsed)
        }
    }

    func cancelActiveSession() {
        activeSession?.cancel()
        activeSession = nil
    }

    private func startSession(url: URL) async throws -> URL {
        try await withCheckedThrowingContinuation { continuation in
            let session = ASWebAuthenticationSession(
                url: url,
                callbackURLScheme: Self.callbackScheme
            ) { [weak self] callbackURL, error in
                Task { @MainActor in
                    self?.activeSession = nil
                    if let error {
                        let nsErr = error as NSError
                        if nsErr.domain == ASWebAuthenticationSessionErrorDomain,
                           nsErr.code == ASWebAuthenticationSessionError.canceledLogin.rawValue {
                            continuation.resume(throwing: VernierRemoteAuthError.cancelled)
                        } else {
                            continuation.resume(throwing: error)
                        }
                        return
                    }
                    guard let callbackURL else {
                        continuation.resume(throwing: VernierRemoteAuthError.invalidCallback)
                        return
                    }
                    continuation.resume(returning: callbackURL)
                }
            }
            session.presentationContextProvider = self
            session.prefersEphemeralWebBrowserSession = false
            self.activeSession = session
            if !session.start() {
                self.activeSession = nil
                continuation.resume(throwing: VernierRemoteAuthError.invalidAuthURL)
            }
        }
    }
}

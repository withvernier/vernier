import AppKit
import AuthenticationServices
import CryptoKit
import Foundation
import Security
import WebKit

enum VernierTLSValidator {
    static func certificateSHA256(_ certificate: SecCertificate) -> String {
        let data = SecCertificateCopyData(certificate) as Data
        return SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    }

    static func leafCertificateSHA256(from serverTrust: SecTrust) -> String? {
        guard let chain = SecTrustCopyCertificateChain(serverTrust) as? [SecCertificate],
              let leaf = chain.first else {
            return nil
        }
        return certificateSHA256(leaf)
    }

    static func evaluatePinning(leafSHA256: String?, expectedSHA256: String?) -> Bool {
        guard let expected = RemoteServerProfile.normalizePinnedSHA256(expectedSHA256) else {
            return true
        }
        guard let actual = RemoteServerProfile.normalizePinnedSHA256(leafSHA256) else {
            return false
        }
        return actual == expected
    }

    static func handleAuthChallenge(
        _ challenge: URLAuthenticationChallenge,
        profile: RemoteServerProfile?,
        secretStore: VernierSecretStore
    ) -> (URLSession.AuthChallengeDisposition, URLCredential?) {
        let method = challenge.protectionSpace.authenticationMethod
        if method == NSURLAuthenticationMethodClientCertificate {
            guard let ref = profile?.clientCertPersistentRef,
                  !ref.isEmpty,
                  let identity = try? secretStore.copyIdentity(persistentRef: ref) else {
                return (.performDefaultHandling, nil)
            }
            return (.useCredential, URLCredential(identity: identity, certificates: nil, persistence: .forSession))
        }
        if method == NSURLAuthenticationMethodServerTrust {
            guard let expectedPin = RemoteServerProfile.normalizePinnedSHA256(profile?.pinnedCertSHA256) else {
                return (.performDefaultHandling, nil)
            }
            guard let serverTrust = challenge.protectionSpace.serverTrust else {
                return (.cancelAuthenticationChallenge, nil)
            }
            let actualPin = leafCertificateSHA256(from: serverTrust)
            if evaluatePinning(leafSHA256: actualPin, expectedSHA256: expectedPin) {
                return (.useCredential, URLCredential(trust: serverTrust))
            }
            VernierLog.bridge.warning("Security: rejected TLS server certificate due to SHA-256 pin mismatch")
            return (.cancelAuthenticationChallenge, nil)
        }
        return (.performDefaultHandling, nil)
    }
}

enum VernierRemoteProbe {
    static let defaultTimeout: TimeInterval = 8.0

    enum Outcome: Equatable, Sendable {
        case reachable(statusCode: Int)
        case unreachable(reason: String)
    }

    static func isAcceptableStatusCode(_ statusCode: Int) -> Bool {
        if (200...299).contains(statusCode) {
            return true
        }
        switch statusCode {
        case 301, 302, 303, 307, 308, 401:
            return true
        default:
            return false
        }
    }

    private final class ProbeSessionDelegate: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
        let profile: RemoteServerProfile
        let secretStore: VernierSecretStore

        init(profile: RemoteServerProfile, secretStore: VernierSecretStore) {
            self.profile = profile
            self.secretStore = secretStore
        }

        func urlSession(
            _ session: URLSession,
            didReceive challenge: URLAuthenticationChallenge,
            completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
        ) {
            let (disposition, credential) = VernierTLSValidator.handleAuthChallenge(
                challenge,
                profile: profile,
                secretStore: secretStore
            )
            completionHandler(disposition, credential)
        }

        func urlSession(
            _ session: URLSession,
            task: URLSessionTask,
            willPerformHTTPRedirection response: HTTPURLResponse,
            newRequest request: URLRequest,
            completionHandler: @escaping (URLRequest?) -> Void
        ) {
            // Stop at the first redirect so SSO 302 counts as reachable immediately.
            completionHandler(nil)
        }
    }

    static func probe(
        profile: RemoteServerProfile,
        bearerToken: String? = nil,
        secretStore: VernierSecretStore = VernierKeychain.shared,
        timeout: TimeInterval = defaultTimeout
    ) async -> Outcome {
        guard profile.isTransportAllowed else {
            return .unreachable(reason: "Insecure HTTP is disabled for this server profile.")
        }
        let config = URLSessionConfiguration.default
        config.requestCachePolicy = .reloadIgnoringLocalCacheData
        config.timeoutIntervalForRequest = timeout
        config.timeoutIntervalForResource = timeout
        let delegate = ProbeSessionDelegate(profile: profile, secretStore: secretStore)
        let session = URLSession(configuration: config, delegate: delegate, delegateQueue: nil)
        defer { session.invalidateAndCancel() }

        let candidates = [profile.healthCheckURL(), profile.baseURL]
        var lastError = "HTTP error"
        for (index, url) in candidates.enumerated() {
            var request = URLRequest(url: url)
            request.httpMethod = "GET"
            request.timeoutInterval = timeout
            request.cachePolicy = .reloadIgnoringLocalCacheData
            if let token = bearerToken?.trimmingCharacters(in: .whitespacesAndNewlines), !token.isEmpty {
                request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
            }
            do {
                let (_, response) = try await session.data(for: request)
                guard let http = response as? HTTPURLResponse else {
                    lastError = "Unexpected non-HTTP response"
                    continue
                }
                if isAcceptableStatusCode(http.statusCode) {
                    return .reachable(statusCode: http.statusCode)
                }
                lastError = "HTTP \(http.statusCode)"
                if index == 0 && http.statusCode == 404 {
                    continue
                }
                return .unreachable(reason: lastError)
            } catch {
                return .unreachable(reason: error.localizedDescription)
            }
        }
        return .unreachable(reason: lastError)
    }
}

enum RemoteAuthCallbackResult: Equatable, Sendable {
    case sessionCookie(name: String, value: String)
    case bearerToken(String)
    case authorizationCode(code: String, state: String?)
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

    private weak var anchorWindow: NSWindow?
    private var activeSession: ASWebAuthenticationSession?

    nonisolated static func buildSSOStartURL(
        for profile: RemoteServerProfile,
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
        parts.path = "\(basePath)/auth/login"
        parts.queryItems = [
            URLQueryItem(name: "redirect_uri", value: redirectURI),
            URLQueryItem(name: "client", value: "macos"),
        ]
        return parts.url
    }

    nonisolated static func parseCallbackURL(_ url: URL) -> RemoteAuthCallbackResult {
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
            let name = params["cookie_name"].flatMap { $0.isEmpty ? nil : $0 } ?? "ctx_operator_session"
            return .sessionCookie(name: name, value: session)
        }
        if let token = params["token"] ?? params["access_token"], !token.isEmpty {
            return .bearerToken(token)
        }
        if let code = params["code"], !code.isEmpty {
            return .authorizationCode(code: code, state: params["state"])
        }
        return .completed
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
        anchorWindow: NSWindow?,
        websiteDataStore: WKWebsiteDataStore,
        secretStore: VernierSecretStore = VernierKeychain.shared
    ) async -> Result<RemoteAuthCallbackResult, Error> {
        guard let authURL = Self.buildSSOStartURL(for: profile) else {
            return .failure(VernierRemoteAuthError.invalidAuthURL)
        }
        self.anchorWindow = anchorWindow

        let callbackURL: URL
        do {
            callbackURL = try await startSession(url: authURL)
        } catch {
            return .failure(error)
        }

        let parsed = Self.parseCallbackURL(callbackURL)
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

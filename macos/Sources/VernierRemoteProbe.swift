import CryptoKit
import Foundation
import Security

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

    static func isTrustedChallengeOrigin(
        _ protectionSpace: URLProtectionSpace,
        profile: RemoteServerProfile
    ) -> Bool {
        let rawProto = (protectionSpace.protocol ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        let effectiveProto: String
        switch rawProto {
        case "", "https", "wss":
            effectiveProto = "https"
        default:
            effectiveProto = rawProto
        }
        return profile.isTrustedSecurityOrigin(
            protocol: effectiveProto,
            host: protectionSpace.host,
            port: protectionSpace.port
        )
    }

    static func handleAuthChallenge(
        _ challenge: URLAuthenticationChallenge,
        profile: RemoteServerProfile?,
        secretStore: VernierSecretStore
    ) -> (URLSession.AuthChallengeDisposition, URLCredential?) {
        let space = challenge.protectionSpace
        let method = space.authenticationMethod
        if method == NSURLAuthenticationMethodClientCertificate {
            guard let profile,
                  isTrustedChallengeOrigin(space, profile: profile),
                  let ref = profile.clientCertPersistentRef,
                  !ref.isEmpty else {
                return (.performDefaultHandling, nil)
            }
            do {
                guard let identity = try secretStore.copyIdentity(persistentRef: ref) else {
                    return (.performDefaultHandling, nil)
                }
                return (.useCredential, URLCredential(identity: identity, certificates: nil, persistence: .forSession))
            } catch {
                VernierLog.bridge.warning(
                    "Security: failed to load client certificate identity: \(error.localizedDescription, privacy: .public)"
                )
                return (.performDefaultHandling, nil)
            }
        }
        if method == NSURLAuthenticationMethodServerTrust {
            guard let profile,
                  isTrustedChallengeOrigin(space, profile: profile),
                  let expectedPin = RemoteServerProfile.normalizePinnedSHA256(profile.pinnedCertSHA256) else {
                return (.performDefaultHandling, nil)
            }
            guard let serverTrust = space.serverTrust else {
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

final class RemoteTLSSessionDelegate: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
    let profile: RemoteServerProfile
    let secretStore: VernierSecretStore
    let stopOnRedirect: Bool

    init(profile: RemoteServerProfile, secretStore: VernierSecretStore, stopOnRedirect: Bool = true) {
        self.profile = profile
        self.secretStore = secretStore
        self.stopOnRedirect = stopOnRedirect
    }

    static func makeSession(
        profile: RemoteServerProfile,
        secretStore: VernierSecretStore,
        timeout: TimeInterval,
        stopOnRedirect: Bool = true,
        allowCookies: Bool = false
    ) -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.requestCachePolicy = .reloadIgnoringLocalCacheData
        config.timeoutIntervalForRequest = timeout
        config.timeoutIntervalForResource = timeout
        config.httpShouldSetCookies = allowCookies
        if !allowCookies {
            config.httpCookieStorage = nil
            config.httpCookieAcceptPolicy = .never
        }
        let delegate = RemoteTLSSessionDelegate(
            profile: profile,
            secretStore: secretStore,
            stopOnRedirect: stopOnRedirect
        )
        return URLSession(configuration: config, delegate: delegate, delegateQueue: nil)
    }

    // Use the async protocol requirement so Swift 6.1's ClangImporter does not
    // conflict on the auth-challenge block's @MainActor/@Sendable annotation
    // between WKNavigationDelegate (WebKit) and URLSessionDelegate (Foundation).
    func urlSession(
        _ session: URLSession,
        didReceive challenge: URLAuthenticationChallenge
    ) async -> (URLSession.AuthChallengeDisposition, URLCredential?) {
        VernierTLSValidator.handleAuthChallenge(
            challenge,
            profile: profile,
            secretStore: secretStore
        )
    }

    func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest,
        completionHandler: @escaping @Sendable (URLRequest?) -> Void
    ) {
        completionHandler(stopOnRedirect ? nil : request)
    }
}

enum VernierRemoteProbe {
    static let defaultTimeout: TimeInterval = 8.0

    enum Endpoint: Equatable, Sendable {
        case readyz
        case capabilities
        case root
    }

    enum Outcome: Equatable, Sendable {
        case reachable(statusCode: Int)
        case unreachable(reason: String)
    }

    static func probeCandidates(for profile: RemoteServerProfile) -> [(Endpoint, URL)] {
        [
            (.readyz, profile.readyzURL()),
            (.capabilities, profile.capabilitiesURL()),
            (.root, profile.baseURL),
        ]
    }

    static func isAcceptableStatusCode(_ statusCode: Int, for endpoint: Endpoint) -> Bool {
        switch endpoint {
        case .readyz:
            return statusCode == 204 || statusCode == 200
        case .capabilities, .root:
            return isAcceptableStatusCode(statusCode)
        }
    }

    static func shouldFallback(statusCode: Int, for endpoint: Endpoint) -> Bool {
        switch endpoint {
        case .readyz, .capabilities:
            return statusCode == 404 || statusCode == 403
        case .root:
            return false
        }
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

    static func probe(
        profile: RemoteServerProfile,
        bearerToken: String? = nil,
        secretStore: VernierSecretStore = VernierKeychain.shared,
        timeout: TimeInterval = defaultTimeout
    ) async -> Outcome {
        guard profile.isTransportAllowed else {
            return .unreachable(reason: "Insecure HTTP is disabled for this server profile.")
        }
        let session = RemoteTLSSessionDelegate.makeSession(
            profile: profile,
            secretStore: secretStore,
            timeout: timeout
        )
        defer { session.invalidateAndCancel() }

        let candidates = probeCandidates(for: profile)
        var lastError = "HTTP error"
        for (endpoint, url) in candidates {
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
                if isAcceptableStatusCode(http.statusCode, for: endpoint) {
                    return .reachable(statusCode: http.statusCode)
                }
                lastError = "HTTP \(http.statusCode)"
                if shouldFallback(statusCode: http.statusCode, for: endpoint) {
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

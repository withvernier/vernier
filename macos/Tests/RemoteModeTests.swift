import AppKit
import Foundation
import Security
import WebKit
@testable import VernierShell

private func testDeskTargetAndProfileSerialization() throws {
    let profileID = UUID()
    let local = DeskTarget.localProject(canonicalPath: "/Users/dev/acme")
    let remote = DeskTarget.remoteProject(profileID: profileID, projectID: "core-api")
    let remoteDefault = DeskTarget.remoteProject(profileID: profileID, projectID: nil)
    let demo = DeskTarget.demo

    try XCTAssertEqual(local.registryKey, "local:/Users/dev/acme")
    try XCTAssertEqual(local.windowRegistryKey, "/Users/dev/acme")
    try XCTAssertTrue(local.isLocal && !local.isRemote && !local.isDemo)

    try XCTAssertEqual(remote.registryKey, "remote:\(profileID.uuidString.lowercased()):core-api")
    try XCTAssertEqual(remote.windowRegistryKey, remote.registryKey)
    try XCTAssertTrue(!remote.isLocal && remote.isRemote && !remote.isDemo)

    try XCTAssertEqual(remoteDefault.registryKey, "remote:\(profileID.uuidString.lowercased()):")
    try XCTAssertEqual(demo.registryKey, "demo")
    try XCTAssertEqual(demo.windowRegistryKey, ProjectWindowRegistry.demoKey)
    try XCTAssertTrue(!demo.isLocal && !demo.isRemote && demo.isDemo)

    let encodedTargets = try JSONEncoder().encode([local, remote, demo])
    let decodedTargets = try JSONDecoder().decode([DeskTarget].self, from: encodedTargets)
    try XCTAssertEqual(decodedTargets, [local, remote, demo])

    try XCTAssertNil(RemoteServerProfile.normalizeBaseURL("http://vernier.example.com", allowInsecureHTTP: false))
    let httpAllowed = try XCTUnwrap(
        RemoteServerProfile.normalizeBaseURL("http://vernier.internal:8080/", allowInsecureHTTP: true)
    )
    try XCTAssertEqual(httpAllowed.absoluteString, "http://vernier.internal:8080")
    let httpsURL = try XCTUnwrap(
        RemoteServerProfile.normalizeBaseURL("HTTPS://Vernier.Example.COM/", allowInsecureHTTP: false)
    )
    try XCTAssertEqual(httpsURL.absoluteString, "https://vernier.example.com")
    try XCTAssertNil(RemoteServerProfile.normalizeBaseURL("https://user:pass@vernier.example.com", allowInsecureHTTP: false))
    try XCTAssertNil(RemoteServerProfile.normalizeBaseURL("ftp://vernier.example.com", allowInsecureHTTP: true))

    let validPin = String(repeating: "a1", count: 32)
    try XCTAssertEqual(RemoteServerProfile.normalizePinnedSHA256("A1:" + String(repeating: "a1", count: 31)), validPin)
    try XCTAssertNil(RemoteServerProfile.normalizePinnedSHA256("not-a-sha256"))

    let profile = RemoteServerProfile(
        id: profileID,
        name: "Corp Vernier",
        baseURL: httpsURL,
        authMode: .oidc,
        pinnedCertSHA256: validPin,
        allowInsecureHTTP: false,
        lastProjectID: "billing"
    )
    let encodedProfile = try JSONEncoder().encode(profile)
    let decodedProfile = try JSONDecoder().decode(RemoteServerProfile.self, from: encodedProfile)
    try XCTAssertEqual(decodedProfile, profile)
    try XCTAssertEqual(profile.hostDisplay, "vernier.example.com")
    try XCTAssertEqual(profile.entryURL().absoluteString, "https://vernier.example.com/p/billing/")
    try XCTAssertEqual(profile.readyzURL().absoluteString, "https://vernier.example.com/readyz")
    try XCTAssertEqual(profile.capabilitiesURL().absoluteString, "https://vernier.example.com/api/capabilities")
    try XCTAssertEqual(profile.authSessionURL().absoluteString, "https://vernier.example.com/api/auth/session?include_token=1")
    try XCTAssertEqual(profile.healthCheckURL().absoluteString, "https://vernier.example.com/readyz")
    try XCTAssertTrue(profile.isTrustedOrigin(try XCTUnwrap(URL(string: "https://vernier.example.com/p/billing/"))))
    try XCTAssertFalse(profile.isTrustedOrigin(try XCTUnwrap(URL(string: "http://vernier.example.com/p/billing/"))))
    try XCTAssertFalse(profile.isTrustedOrigin(try XCTUnwrap(URL(string: "https://evil.example.com/"))))
    print("PASS DeskTarget and RemoteServerProfile serialization and validation")
}

private func testKeychainErrorMappingAndSecretStore() throws {
    try XCTAssertNil(VernierKeychainError.mapStatus(errSecSuccess))
    try XCTAssertEqual(VernierKeychainError.mapStatus(errSecItemNotFound), .itemNotFound)
    try XCTAssertEqual(VernierKeychainError.mapStatus(errSecDuplicateItem), .duplicateItem)
    try XCTAssertEqual(VernierKeychainError.mapStatus(errSecInteractionNotAllowed), .interactionNotAllowed)
    try XCTAssertEqual(VernierKeychainError.mapStatus(errSecAuthFailed), .authFailed)
    try XCTAssertEqual(VernierKeychainError.mapStatus(errSecUserCanceled), .userCancelled)
    try XCTAssertEqual(VernierKeychainError.mapStatus(-99999), .unexpectedStatus(-99999))

    let store = InMemorySecretStore()
    let id = UUID()
    try XCTAssertNil(store.loadToken(for: id))
    try store.saveToken("  vrn_pat_secret_123  ", for: id)
    try XCTAssertEqual(store.loadToken(for: id), "vrn_pat_secret_123")
    try store.deleteToken(for: id)
    try XCTAssertNil(store.loadToken(for: id))
    do {
        try store.saveToken("   ", for: id)
        throw TestFailure(message: "empty token must throw invalidInput")
    } catch let err as VernierKeychainError {
        try XCTAssertEqual(err, .invalidInput)
    }
    try XCTAssertEqual(VernierKeychain.defaultService, "dev.vernier.desk.remote")
    try XCTAssertEqual(VernierKeychain.accountName(for: id), "profile:\(id.uuidString.lowercased())")
    print("PASS Keychain error mapping and in-memory secret store")
}

private func testLegacyExternalURLMigration() throws {
    let (defaults, suite) = makeIsolatedDefaults(prefix: "com.vernier.tests.remote.migration")
    defer { defaults.removePersistentDomain(forName: suite) }

    let store = VernierSettingsStore(defaults: defaults)
    store.savedExternalURLRaw = "https://desk.corp.example:8443"
    let migrated = store.remoteServerProfiles
    try XCTAssertEqual(migrated.count, 1, "legacy externalURL migrates to a RemoteServerProfile")
    try XCTAssertEqual(migrated[0].baseURL.absoluteString, "https://desk.corp.example:8443")
    try XCTAssertEqual(migrated[0].hostDisplay, "desk.corp.example:8443")
    try XCTAssertFalse(migrated[0].allowInsecureHTTP)

    // Removing the migrated profile must not re-migrate it on subsequent reads.
    store.removeRemoteProfile(id: migrated[0].id)
    try XCTAssertTrue(store.remoteServerProfiles.isEmpty)
    print("PASS legacy vrn.desktop.externalURL migration")
}

private func testNavigationProbeAndAuthHelpers() throws {
    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/", isRemote: false))
    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/index.html", isRemote: false))
    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/p/acme", isRemote: false))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/login", isRemote: false))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/auth/callback", isRemote: false))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/p/acme/tasks", isRemote: false))

    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/login", isRemote: true))
    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/auth/oidc/callback", isRemote: true))
    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/api/auth/login/github", isRemote: true))
    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/api/auth/callback/github", isRemote: true))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/api/auth/login/github", isRemote: false))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/api/auth/callback/github", isRemote: false))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/api/auth/login/../tokens", isRemote: true))
    try XCTAssertTrue(VernierNavigationPolicy.isAllowedMainFramePath("/p/acme/tasks/VRN-1", isRemote: true))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/p/../admin", isRemote: true))
    try XCTAssertFalse(VernierNavigationPolicy.isAllowedMainFramePath("/api/backup/export", isRemote: true))

    for okCode in [200, 204, 302, 307, 401] {
        try XCTAssertTrue(VernierRemoteProbe.isAcceptableStatusCode(okCode), "status \(okCode) is reachable")
    }
    for badCode in [404, 500, 502, 503] {
        try XCTAssertFalse(VernierRemoteProbe.isAcceptableStatusCode(badCode), "status \(badCode) is unreachable")
    }
    try XCTAssertTrue(VernierRemoteProbe.isAcceptableStatusCode(204, for: .readyz))
    try XCTAssertTrue(VernierRemoteProbe.isAcceptableStatusCode(200, for: .readyz))
    try XCTAssertFalse(VernierRemoteProbe.isAcceptableStatusCode(404, for: .readyz))
    try XCTAssertTrue(VernierRemoteProbe.shouldFallback(statusCode: 404, for: .readyz))
    try XCTAssertTrue(VernierRemoteProbe.shouldFallback(statusCode: 403, for: .readyz))
    try XCTAssertFalse(VernierRemoteProbe.shouldFallback(statusCode: 500, for: .readyz))
    try XCTAssertTrue(VernierRemoteProbe.isAcceptableStatusCode(200, for: .capabilities))
    try XCTAssertTrue(VernierRemoteProbe.isAcceptableStatusCode(401, for: .capabilities))
    try XCTAssertTrue(VernierRemoteProbe.isAcceptableStatusCode(302, for: .capabilities))
    try XCTAssertTrue(VernierRemoteProbe.shouldFallback(statusCode: 404, for: .capabilities))
    try XCTAssertFalse(VernierRemoteProbe.shouldFallback(statusCode: 404, for: .root))

    let profile = RemoteServerProfile(
        name: "Prod",
        baseURL: try XCTUnwrap(URL(string: "https://vernier.corp.test")),
        authMode: .oidc
    )
    let candidates = VernierRemoteProbe.probeCandidates(for: profile)
    try XCTAssertEqual(candidates.map(\.0), [.readyz, .capabilities, .root])
    try XCTAssertEqual(
        candidates.map { $0.1.absoluteString },
        [
            "https://vernier.corp.test/readyz",
            "https://vernier.corp.test/api/capabilities",
            "https://vernier.corp.test",
        ]
    )

    let pin = String(repeating: "f0", count: 32)
    try XCTAssertTrue(VernierTLSValidator.evaluatePinning(leafSHA256: pin, expectedSHA256: pin))
    try XCTAssertFalse(VernierTLSValidator.evaluatePinning(leafSHA256: String(repeating: "00", count: 32), expectedSHA256: pin))
    try XCTAssertTrue(VernierTLSValidator.evaluatePinning(leafSHA256: nil, expectedSHA256: nil))
    print("PASS remote navigation policy, probe endpoints and cert pinning")
}

private final class DummyChallengeSender: NSObject, URLAuthenticationChallengeSender {
    func use(_ credential: URLCredential, for challenge: URLAuthenticationChallenge) {}
    func continueWithoutCredential(for challenge: URLAuthenticationChallenge) {}
    func cancel(_ challenge: URLAuthenticationChallenge) {}
}

private final class SpySecretStore: VernierSecretStore, @unchecked Sendable {
    private let lock = NSLock()
    private(set) var copyIdentityCalls = 0
    private(set) var deletedProfileIDs: [UUID] = []

    func saveToken(_ token: String, for profileID: UUID) throws {}
    func loadToken(for profileID: UUID) throws -> String? { nil }
    func deleteToken(for profileID: UUID) throws { lock.lock(); deletedProfileIDs.append(profileID); lock.unlock() }
    func copyIdentity(persistentRef: Data) throws -> SecIdentity? {
        lock.lock(); copyIdentityCalls += 1; lock.unlock()
        return nil
    }
}

private func makeChallenge(host: String, port: Int, proto: String?, method: String) -> URLAuthenticationChallenge {
    let space = URLProtectionSpace(host: host, port: port, protocol: proto, realm: nil, authenticationMethod: method)
    return URLAuthenticationChallenge(
        protectionSpace: space, proposedCredential: nil, previousFailureCount: 0,
        failureResponse: nil, error: nil, sender: DummyChallengeSender()
    )
}

private func testTLSOriginGuardAndEphemeralSession() throws {
    let pin = String(repeating: "f0", count: 32)
    let profile = RemoteServerProfile(
        name: "Prod",
        baseURL: try XCTUnwrap(URL(string: "https://vernier.corp.test")),
        authMode: .mtls,
        clientCertPersistentRef: Data([0x01, 0x02, 0x03]),
        pinnedCertSHA256: pin
    )
    let spy = SpySecretStore()

    // mTLS client certificate must never be offered to foreign hosts or wrong ports.
    let foreignCert = makeChallenge(host: "evil.example.com", port: 443, proto: NSURLProtectionSpaceHTTPS, method: NSURLAuthenticationMethodClientCertificate)
    let (foreignCertDisp, foreignCertCred) = VernierTLSValidator.handleAuthChallenge(foreignCert, profile: profile, secretStore: spy)
    try XCTAssertEqual(foreignCertDisp, .performDefaultHandling)
    try XCTAssertNil(foreignCertCred)
    try XCTAssertEqual(spy.copyIdentityCalls, 0, "mTLS identity must not be fetched for foreign host")

    let wrongPortCert = makeChallenge(host: "vernier.corp.test", port: 8443, proto: NSURLProtectionSpaceHTTPS, method: NSURLAuthenticationMethodClientCertificate)
    let (wrongPortDisp, _) = VernierTLSValidator.handleAuthChallenge(wrongPortCert, profile: profile, secretStore: spy)
    try XCTAssertEqual(wrongPortDisp, .performDefaultHandling)
    try XCTAssertEqual(spy.copyIdentityCalls, 0, "mTLS identity must not be fetched for mismatched port")

    let matchingCert = makeChallenge(host: "vernier.corp.test", port: 443, proto: NSURLProtectionSpaceHTTPS, method: NSURLAuthenticationMethodClientCertificate)
    _ = VernierTLSValidator.handleAuthChallenge(matchingCert, profile: profile, secretStore: spy)
    try XCTAssertEqual(spy.copyIdentityCalls, 1, "mTLS identity lookup runs for profile origin")

    // ServerTrust pinning applies only to profile origin; foreign hosts use default handling.
    let foreignTrust = makeChallenge(host: "cdn.thirdparty.example", port: 443, proto: NSURLProtectionSpaceHTTPS, method: NSURLAuthenticationMethodServerTrust)
    let (foreignTrustDisp, _) = VernierTLSValidator.handleAuthChallenge(foreignTrust, profile: profile, secretStore: spy)
    try XCTAssertEqual(foreignTrustDisp, .performDefaultHandling)

    let matchingTrust = makeChallenge(host: "vernier.corp.test", port: 443, proto: NSURLProtectionSpaceHTTPS, method: NSURLAuthenticationMethodServerTrust)
    let (matchingTrustDisp, _) = VernierTLSValidator.handleAuthChallenge(matchingTrust, profile: profile, secretStore: spy)
    try XCTAssertEqual(matchingTrustDisp, .cancelAuthenticationChallenge, "pinning enforced on profile origin")

    // Probe/auth sessions use ephemeral config and never touch HTTPCookieStorage.shared.
    let session = RemoteTLSSessionDelegate.makeSession(profile: profile, secretStore: spy, timeout: 5)
    defer { session.invalidateAndCancel() }
    try XCTAssertTrue(session.configuration.httpCookieStorage !== HTTPCookieStorage.shared)
    try XCTAssertNil(session.configuration.httpCookieStorage)
    print("PASS TLS origin guard for mTLS/pinning and ephemeral URLSession")
}

private func testOAuthDiscoveryCallbackAndSessionExchange() throws {
    let profile = RemoteServerProfile(
        name: "Prod",
        baseURL: try XCTUnwrap(URL(string: "https://vernier.corp.test")),
        authMode: .oidc
    )

    let stringProvidersJSON = Data(#"{"auth_providers":["gitlab","github"]}"#.utf8)
    let stringProviders = VernierRemoteAuthCoordinator.parseAuthProviders(from: stringProvidersJSON)
    try XCTAssertEqual(
        stringProviders,
        [
            RemoteAuthProvider(id: "gitlab", name: "gitlab", loginURL: nil),
            RemoteAuthProvider(id: "github", name: "github", loginURL: nil),
        ]
    )

    let objectProvidersJSON = Data(
        #"{"auth_providers":[{"id":"gitea","name":"Corp Gitea","login_url":"/api/auth/login/gitea"}]}"#.utf8
    )
    let objectProviders = VernierRemoteAuthCoordinator.parseAuthProviders(from: objectProvidersJSON)
    try XCTAssertEqual(
        objectProviders,
        [RemoteAuthProvider(id: "gitea", name: "Corp Gitea", loginURL: "/api/auth/login/gitea")]
    )
    try XCTAssertEqual(
        VernierRemoteAuthCoordinator.selectAuthProvider(preferred: nil, discovered: objectProviders).id,
        "gitea"
    )
    try XCTAssertEqual(
        VernierRemoteAuthCoordinator.selectAuthProvider(preferred: nil, discovered: []).id,
        "github"
    )

    let startURL = try XCTUnwrap(VernierRemoteAuthCoordinator.buildSSOStartURL(for: profile))
    try XCTAssertEqual(
        startURL.absoluteString,
        "https://vernier.corp.test/api/auth/login/github?redirect=vernier://auth-callback"
    )
    let gitlabStartURL = try XCTUnwrap(
        VernierRemoteAuthCoordinator.buildSSOStartURL(
            for: profile,
            provider: "gitlab",
            loginURLPath: "/api/auth/login/gitlab"
        )
    )
    try XCTAssertEqual(
        gitlabStartURL.absoluteString,
        "https://vernier.corp.test/api/auth/login/gitlab?redirect=vernier://auth-callback"
    )

    let defaultSessionCB = VernierRemoteAuthCoordinator.parseCallbackURL(
        try XCTUnwrap(URL(string: "vernier://auth-callback?session_token=abc123"))
    )
    try XCTAssertEqual(defaultSessionCB, .sessionCookie(name: "vrn_user_session", value: "abc123"))

    let explicitSessionCB = VernierRemoteAuthCoordinator.parseCallbackURL(
        try XCTUnwrap(URL(string: "vernier://auth-callback?session_token=abc123&cookie_name=vrn_user_session"))
    )
    try XCTAssertEqual(explicitSessionCB, .sessionCookie(name: "vrn_user_session", value: "abc123"))

    let codeCB = VernierRemoteAuthCoordinator.parseCallbackURL(
        try XCTUnwrap(URL(string: "vernier://auth-callback?code=xyz&state=s1"))
    )
    try XCTAssertEqual(codeCB, .authorizationCode(code: "xyz", state: "s1", provider: "github"))

    let errCB = VernierRemoteAuthCoordinator.parseCallbackURL(
        try XCTUnwrap(URL(string: "vernier://auth-callback?error=access_denied&error_description=Denied"))
    )
    try XCTAssertEqual(errCB, .failed("Denied"))

    let cookie = try XCTUnwrap(VernierRemoteAuthCoordinator.makeSessionCookie(name: "vrn_user_session", value: "abc", for: profile))
    try XCTAssertEqual(cookie.domain, "vernier.corp.test")
    try XCTAssertEqual(cookie.name, "vrn_user_session")
    try XCTAssertTrue(cookie.isSecure)

    let exchangeReq = try XCTUnwrap(
        VernierRemoteAuthCoordinator.makeBearerSessionExchangeRequest(for: profile, bearerToken: "vrn_pat_demo123")
    )
    try XCTAssertEqual(exchangeReq.httpMethod, "POST")
    try XCTAssertEqual(exchangeReq.url?.absoluteString, "https://vernier.corp.test/api/auth/session?include_token=1")
    try XCTAssertEqual(exchangeReq.value(forHTTPHeaderField: "Authorization"), "Bearer vrn_pat_demo123")
    try XCTAssertEqual(exchangeReq.value(forHTTPHeaderField: "X-VRN-Desk"), "1")

    let exchangeBody = Data(#"{"session_token":"sess_tok_1","cookie_name":"vrn_user_session"}"#.utf8)
    let parsedExchange = try XCTUnwrap(
        VernierRemoteAuthCoordinator.parseSessionExchangeResponse(data: exchangeBody, response: nil, for: profile)
    )
    try XCTAssertEqual(parsedExchange, RemoteSessionCookie(name: "vrn_user_session", value: "sess_tok_1"))

    let defaultNameBody = Data(#"{"session_token":"sess_tok_2"}"#.utf8)
    let parsedDefaultExchange = try XCTUnwrap(
        VernierRemoteAuthCoordinator.parseSessionExchangeResponse(data: defaultNameBody, response: nil, for: profile)
    )
    try XCTAssertEqual(parsedDefaultExchange, RemoteSessionCookie(name: "vrn_user_session", value: "sess_tok_2"))

    let setCookieResp = try XCTUnwrap(
        HTTPURLResponse(
            url: profile.authSessionURL(),
            statusCode: 200,
            httpVersion: "HTTP/1.1",
            headerFields: ["Set-Cookie": "vrn_user_session=cookie_tok_3; Path=/; HttpOnly; Secure"]
        )
    )
    let parsedHeaderExchange = try XCTUnwrap(
        VernierRemoteAuthCoordinator.parseSessionExchangeResponse(data: Data(), response: setCookieResp, for: profile)
    )
    try XCTAssertEqual(parsedHeaderExchange, RemoteSessionCookie(name: "vrn_user_session", value: "cookie_tok_3"))
    print("PASS remote OAuth discovery, SSO callback and PAT session exchange")
}

private func testOAuthCallbackProviderPropagation() throws {
    let profile = RemoteServerProfile(
        name: "Prod",
        baseURL: try XCTUnwrap(URL(string: "https://vernier.corp.test")),
        authMode: .oidc
    )
    for expectedProvider in ["gitlab", "gitea"] {
        let providerCB = VernierRemoteAuthCoordinator.parseCallbackURL(
            try XCTUnwrap(URL(string: "vernier://auth-callback?code=abc&state=st9")),
            provider: expectedProvider
        )
        try XCTAssertEqual(providerCB, .authorizationCode(code: "abc", state: "st9", provider: expectedProvider))
        if case .authorizationCode(let code, let state, let resolvedProvider) = providerCB {
            let cbURL = try XCTUnwrap(
                VernierProjectWindowController.makeServerAuthCallbackURL(
                    for: profile,
                    code: code,
                    state: state,
                    provider: resolvedProvider
                )
            )
            try XCTAssertEqual(
                cbURL.absoluteString,
                "https://vernier.corp.test/api/auth/callback/\(expectedProvider)?code=abc&state=st9"
            )
        }
    }
    print("PASS SSO authorizationCode preserves gitlab and gitea providers in callback URL")
}

@MainActor
private func testSimultaneousLocalAndRemoteWindows() throws {
    let fm = FileManager.default
    let tempRoot = fm.temporaryDirectory.appendingPathComponent("vrn-dual-mode-\(UUID().uuidString)", isDirectory: true)
    let localRepo = tempRoot.appendingPathComponent("local-app", isDirectory: true)
    try fm.createDirectory(at: localRepo, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: tempRoot) }

    let (defaults, suite) = makeIsolatedDefaults(prefix: "com.vernier.tests.dual")
    defer { defaults.removePersistentDomain(forName: suite) }

    let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    defer { registry.stopAllForTermination() }

    let local = try XCTUnwrap(registry.openOrFocus(repoPath: localRepo.path))
    let remoteProfile = RemoteServerProfile(
        name: "Prod Desk",
        baseURL: try XCTUnwrap(URL(string: "https://vernier.prod.example")),
        authMode: .oidc,
        lastProjectID: "payments"
    )
    let remote = try XCTUnwrap(registry.openOrFocusRemote(profile: remoteProfile, projectID: "payments"))

    try XCTAssertTrue(local.deskManager != nil, "local window has DeskProcessManager")
    try XCTAssertNil(remote.deskManager, "remote window does not create DeskProcessManager")
    try XCTAssertTrue(local.isLocalRepo && !local.isRemote)
    try XCTAssertTrue(remote.isRemote && remote.isExternal && !remote.isLocalRepo)
    try XCTAssertEqual(registry.orderedControllers.count, 2)
    try XCTAssertFalse(registry.hasRunningManagedDesk, "no child desk spawned in autoStartOnOpen=false")

    // Remote window uses WKWebsiteDataStore(forIdentifier: profileID) isolated from local.
    let secondRemoteSameServer = try XCTUnwrap(registry.openOrFocusRemote(profile: remoteProfile, projectID: "ledger"))
    try XCTAssertTrue(
        remote.webView.configuration.websiteDataStore === secondRemoteSameServer.webView.configuration.websiteDataStore,
        "remote windows for same server profile share WKWebsiteDataStore"
    )
    try XCTAssertTrue(
        remote.webView.configuration.websiteDataStore !== local.webView.configuration.websiteDataStore,
        "remote and local windows use distinct WKWebsiteDataStore instances"
    )

    // Security origin checks for remote vs local windows.
    remote.activeDeskURL = remoteProfile.entryURL(projectID: "payments")
    try XCTAssertTrue(remote.isTrustedDeskOrigin(try XCTUnwrap(URL(string: "https://vernier.prod.example/p/payments/"))))
    try XCTAssertFalse(remote.isTrustedDeskOrigin(try XCTUnwrap(URL(string: "http://vernier.prod.example/p/payments/"))))
    try XCTAssertFalse(remote.isTrustedDeskOrigin(try XCTUnwrap(URL(string: "https://other.example/"))))
    local.activeDeskURL = URL(string: "http://127.0.0.1:\(local.port)/")
    try XCTAssertTrue(local.isTrustedDeskOrigin(try XCTUnwrap(URL(string: "http://127.0.0.1:\(local.port)/"))))
    try XCTAssertFalse(local.isTrustedDeskOrigin(try XCTUnwrap(URL(string: "https://vernier.prod.example/"))))

    // Spotlight, deep links, widget snapshot unlocked for HTTPS remote windows.
    try XCTAssertTrue(remote.canAcceptDeskAutomation)
    let spotlightBridge = VernierSpotlightBridge(controller: remote, registry: registry)
    try XCTAssertTrue(spotlightBridge.target === remote, "Spotlight accepts HTTPS remote window")

    let httpProfile = RemoteServerProfile(
        name: "HTTP Dev",
        baseURL: try XCTUnwrap(URL(string: "http://dev.internal:8080")),
        authMode: .sessionCookie,
        allowInsecureHTTP: true
    )
    let httpRemote = try XCTUnwrap(registry.openOrFocusRemote(profile: httpProfile))
    try XCTAssertFalse(httpRemote.canAcceptDeskAutomation, "plain HTTP remote does not unlock native automation")
    let httpSpotlight = VernierSpotlightBridge(controller: httpRemote, registry: registry)
    try XCTAssertNil(httpSpotlight.target, "Spotlight rejects plaintext HTTP remote window")

    let remoteKey = VernierRoute.projectKey(remote.registryKey)
    let route = VernierRoute(.task(42), project: remoteKey)
    try XCTAssertTrue(registry.automationTarget(for: route, recents: []) === remote, "deep link routes to HTTPS remote")

    remote.menuPendingItems = [MenuQueueItem(code: "VRN-42", title: "Review", subtitle: "A2")]
    remote.dockBadgeCount = 3
    let snapshot = VernierAppDelegate.widgetSnapshot(remote)
    try XCTAssertEqual(snapshot["project"] as? String, remoteKey)
    try XCTAssertEqual(snapshot["task"] as? Int, 42)
    try XCTAssertEqual(snapshot["pending"] as? Int, 3)

    // Status bar formats remote as "project · host" instead of "(:443)".
    try XCTAssertEqual(
        VernierAppDelegate.formatStatusWindowTitle(controller: remote, label: "payments"),
        "payments · vernier.prod.example"
    )
    try XCTAssertEqual(
        VernierAppDelegate.formatStatusWindowTitle(controller: local, label: "local-app"),
        "local-app (:\(local.port))"
    )

    // Live agent menu omits Editor/Terminal for remote windows.
    let run = MenuQueueItem(code: "VRN-42", title: "Task", subtitle: "R1 · #7")
    let delegate = VernierAppDelegate()
    let remoteAgentMenu = delegate.liveAgentMenu(run, project: remote.notificationWindow, locale: "en", isRemote: true)
    let remoteCmds = remoteAgentMenu.items.compactMap { ($0.representedObject as? LiveAgentTarget)?.command }
    try XCTAssertEqual(remoteCmds, ["open:VRN-42", "live:changes:VRN-42"])

    // Close HTTP window and persist + restore simultaneous Local + Remote windows.
    registry.closeController(httpRemote)
    registry.closeController(secondRemoteSameServer)
    registry.stopAllForTermination()

    let restored = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    defer { restored.stopAllForTermination() }
    restored.restoreWindowsOnLaunch(envRepo: nil)
    try XCTAssertEqual(restored.orderedControllers.count, 2, "restores both Local and Remote windows simultaneously")
    try XCTAssertTrue(restored.orderedControllers[0].isLocalRepo)
    try XCTAssertTrue(restored.orderedControllers[1].isRemote)
    try XCTAssertNil(restored.orderedControllers[1].deskManager)
    print("PASS simultaneous Local + Remote windows, isolation, persistence and native features")
}

@MainActor
private func testRemoteMenuValidationAndLocalCommandsDisabled() async throws {
    let (defaults, suite) = makeIsolatedDefaults(prefix: "com.vernier.tests.remote.menus")
    defer { defaults.removePersistentDomain(forName: suite) }

    let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    defer { registry.stopAllForTermination() }
    let delegate = VernierAppDelegate(windowRegistry: registry)
    registry.attach(to: delegate)
    delegate.buildMainMenu(locale: "en")
    let allItems = NSApp.mainMenu?.items.compactMap(\.submenu).flatMap(\.items) ?? []
    let connectItem = try XCTUnwrap(allItems.first { $0.action == #selector(VernierAppDelegate.menuConnectToServer) })
    try XCTAssertEqual(connectItem.keyEquivalent, "k")
    try XCTAssertTrue(connectItem.keyEquivalentModifierMask.contains([.command, .shift]))

    let remoteProfile = RemoteServerProfile(
        name: "Stage",
        baseURL: try XCTUnwrap(URL(string: "https://stage.vernier.test")),
        authMode: .oidc
    )
    let remote = try XCTUnwrap(registry.openOrFocusRemote(profile: remoteProfile))

    let disabledForRemote: [Selector] = [
        #selector(VernierAppDelegate.menuRebuildAndRelaunch),
        #selector(VernierAppDelegate.menuRestartServer),
        #selector(VernierAppDelegate.menuInstallCLI),
        #selector(VernierAppDelegate.menuRevealProject),
        #selector(VernierAppDelegate.menuOpenTerminal),
        #selector(VernierAppDelegate.menuCopyProjectPath),
    ]
    for sel in disabledForRemote {
        let item = NSMenuItem(title: "test", action: sel, keyEquivalent: "")
        try XCTAssertFalse(delegate.validateMenuItem(item), "selector \(sel) must be disabled for remote window")
    }
    let openLocalItem = NSMenuItem(title: "Open Repo", action: #selector(VernierAppDelegate.menuChooseRepository), keyEquivalent: "o")
    try XCTAssertTrue(delegate.validateMenuItem(openLocalItem), "Open Local Repository (Cmd+O) stays enabled in remote mode")
    let ssoItem = NSMenuItem(title: "SSO", action: #selector(VernierAppDelegate.menuSignInRemoteSSO), keyEquivalent: "")
    try XCTAssertTrue(delegate.validateMenuItem(ssoItem), "SSO sign-in enabled for OIDC remote window")

    // Status action menu keeps Open Local Repository and hides Rebuild when active window is remote.
    let statusMenu = NSMenu()
    delegate.appendStatusActionItems(to: statusMenu, active: remote, locale: "en")
    let statusActions = statusMenu.items.compactMap(\.action)
    try XCTAssertTrue(statusActions.contains(#selector(VernierAppDelegate.menuChooseRepository)))
    try XCTAssertFalse(statusActions.contains(#selector(VernierAppDelegate.menuRebuildAndRelaunch)))
    try XCTAssertTrue(statusActions.contains(#selector(VernierAppDelegate.menuConnectToServer)))

    // Active runs count skips /bin/ps when no managed desk is running and uses UI-reported count.
    remote.statusReportedActiveRunsCount = 2
    let runsCount = await delegate.resolveActiveAgentRunsCount()
    try XCTAssertEqual(runsCount, 2, "remote-only mode reports UI active runs without managed desk")

    // Removing a remote profile closes its open windows and deletes its token.
    let spyStore = SpySecretStore()
    delegate.removeRemoteProfile(id: remoteProfile.id, secretStore: spyStore)
    try XCTAssertFalse(registry.isRemoteProfileOpen(remoteProfile.id))
    try XCTAssertTrue(spyStore.deletedProfileIDs.contains(remoteProfile.id))
    print("PASS remote menu items and local command disabling")
}

@main
struct RemoteModeTests {
    @MainActor
    static func main() async throws {
        _ = NSApplication.shared
        try testDeskTargetAndProfileSerialization()
        try testKeychainErrorMappingAndSecretStore()
        try testLegacyExternalURLMigration()
        try testNavigationProbeAndAuthHelpers()
        try testTLSOriginGuardAndEphemeralSession()
        try testOAuthDiscoveryCallbackAndSessionExchange()
        try testOAuthCallbackProviderPropagation()
        try testSimultaneousLocalAndRemoteWindows()
        try await testRemoteMenuValidationAndLocalCommandsDisabled()
    }
}

import AppKit
import Foundation
import WebKit

extension VernierProjectWindowController {
    func setupDeskLifecycleHandlers() {
        guard let deskManager else { return }
        deskManager.lifecycleState.onChildCrashed = { [weak self] status, attempt, maxAttempts, delay in
            guard let self, self.appDelegate?.isRebuilding != true else { return }
            self.activeDeskURL = nil
            self.menuActiveRunItems = []
            self.statusReportedActiveRunsCount = nil
            self.appDelegate?.rebuildStatusBarMenu()
            let delaySeconds = max(1, Int(delay.rounded()))
            self.renderBootScreen(
                title: VernierL10n.t("boot.crash.restartingTitle"),
                subtitle: VernierL10n.t(
                    "boot.crash.restartingSubtitle",
                    args: ["status": "\(status)", "attempt": "\(attempt)", "max": "\(maxAttempts)", "seconds": "\(delaySeconds)"]
                ),
                errorLogs: nil
            )
        }
        deskManager.lifecycleState.onAutoRestartTriggered = { [weak self] in
            guard let self, self.appDelegate?.isRebuilding != true else { return }
            self.bootDesk(forceRestart: false, preserveCrashCounter: true)
        }
        deskManager.lifecycleState.onAutoRestartExhausted = { [weak self] status, logs in
            guard let self, self.appDelegate?.isRebuilding != true else { return }
            self.activeDeskURL = nil
            self.menuActiveRunItems = []
            self.statusReportedActiveRunsCount = nil
            self.appDelegate?.rebuildStatusBarMenu()
            self.renderBootScreen(
                title: VernierL10n.t("boot.crash.exhaustedTitle", args: ["status": "\(status)"]),
                subtitle: VernierL10n.t("boot.crash.exhaustedSubtitle"),
                errorLogs: logs
            )
        }
    }

    func bootDesk(forceRestart: Bool, preserveCrashCounter: Bool = false) {
        bootTask?.cancel()
        bootGeneration &+= 1
        let gen = bootGeneration
        if isRemote {
            bootRemoteDesk(gen: gen)
            return
        }
        guard let deskManager else { return }
        if !preserveCrashCounter {
            deskManager.resetCrashBackoff()
        }

        let modeText: String
        if deskManager.serverMode == .external {
            modeText = VernierL10n.t("boot.connectingExternal", args: ["url": deskManager.externalURL.absoluteString])
        } else if !repoPath.isEmpty {
            modeText = VernierL10n.t("boot.startingProject", args: ["name": localizedDisplayName()])
        } else {
            modeText = VernierL10n.t("boot.connectingLocal")
        }
        activeDeskURL = nil
        menuActiveRunItems = []
        statusReportedActiveRunsCount = nil
        renderBootScreen(
            title: modeText,
            subtitle: VernierL10n.t("boot.checkingServer"),
            errorLogs: nil
        )

        bootTask = Task { @MainActor [weak self] in
            guard let self else { return }
            let result = await deskManager.ensureServerReady(forceRestart: forceRestart)
            guard !Task.isCancelled, self.bootGeneration == gen else { return }
            self.bootTask = nil
            switch result {
            case .attached(let url), .started(let url):
                self.activeDeskURL = url
                self.isShowingBootScreen = false
                self.appDelegate?.rebuildRecentReposMenu()
                self.appDelegate?.rebuildStatusBarMenu()
                var req = URLRequest(url: url)
                req.cachePolicy = .reloadIgnoringLocalCacheData
                self.webView.load(req)
            case .cancelled:
                return
            case .failed(let title, let detail, let logs):
                self.activeDeskURL = nil
                self.renderBootScreen(title: title, subtitle: detail, errorLogs: logs)
            }
        }
    }

    func handleSystemDidWake() async {
        guard appDelegate?.isRebuilding != true, !didClose else { return }
        if isRemote {
            await handleRemoteSystemDidWake()
            return
        }
        guard let deskManager else { return }
        let targetURL = deskManager.currentBaseURL
        if await DeskProcessManager.probeDesk(baseURL: targetURL) {
            if activeDeskURL == nil || isShowingBootScreen {
                activeDeskURL = targetURL
                isShowingBootScreen = false
                appDelegate?.rebuildRecentReposMenu()
                appDelegate?.rebuildStatusBarMenu()
                var req = URLRequest(url: targetURL)
                req.cachePolicy = .reloadIgnoringLocalCacheData
                webView.load(req)
            } else {
                do {
                    _ = try await webView.evaluateJavaScript(
                        "window.dispatchEvent(new Event('online')); window.dispatchEvent(new CustomEvent('vernier:wake'));"
                    )
                } catch {
                    VernierLog.window.error("Wake JS dispatch failed: \(error.localizedDescription, privacy: .public)")
                }
            }
            return
        }
        VernierLog.window.notice("Wake check: vrn-desk unavailable on \(targetURL.absoluteString, privacy: .private), restarting")
        bootDesk(forceRestart: false)
    }

    func bootRemoteDesk(gen: UInt64) {
        guard let profile = remoteProfile else {
            activeDeskURL = nil
            renderBootScreen(
                title: VernierL10n.t("remote.error.unavailableTitle"),
                subtitle: VernierL10n.t("remote.error.unavailableDetail", args: ["url": "", "reason": "Missing remote server profile."]),
                errorLogs: ""
            )
            return
        }

        let targetURL = profile.entryURL(projectID: target.remoteProjectID)
        activeDeskURL = nil
        menuActiveRunItems = []
        statusReportedActiveRunsCount = nil
        renderBootScreen(
            title: VernierL10n.t("boot.connectingExternal", args: ["url": profile.hostDisplay]),
            subtitle: VernierL10n.t("remote.boot.checking"),
            errorLogs: nil
        )

        let store = secretStore
        let token = loadBearerTokenIfNeeded(for: profile)

        bootTask = Task { @MainActor [weak self] in
            guard let self else { return }
            let outcome = await VernierRemoteProbe.probe(
                profile: profile,
                bearerToken: token,
                secretStore: store
            )
            guard !Task.isCancelled, self.isCurrentBootGeneration(gen) else { return }
            switch outcome {
            case .reachable:
                await self.loadRemoteWithOptionalBearerExchange(
                    profile: profile,
                    url: targetURL,
                    bearerToken: token,
                    bootGeneration: gen
                )
                guard !Task.isCancelled, self.isCurrentBootGeneration(gen) else { return }
                self.clearBootTask()
            case .unreachable(let reason):
                self.clearBootTask()
                self.activeDeskURL = nil
                self.renderBootScreen(
                    title: VernierL10n.t("remote.error.unavailableTitle"),
                    subtitle: VernierL10n.t(
                        "remote.error.unavailableDetail",
                        args: ["url": profile.baseURL.absoluteString, "reason": reason]
                    ),
                    errorLogs: ""
                )
            }
        }
    }

    private func loadRemoteWithOptionalBearerExchange(
        profile: RemoteServerProfile,
        url: URL,
        bearerToken: String?,
        bootGeneration expectedGen: UInt64? = nil
    ) async {
        let trimmedToken = bearerToken?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !trimmedToken.isEmpty {
            let exchanged = await VernierRemoteAuthCoordinator.exchangeBearerTokenForSessionCookie(
                profile: profile,
                bearerToken: trimmedToken,
                websiteDataStore: webView.configuration.websiteDataStore,
                secretStore: secretStore
            )
            if let expectedGen {
                guard !Task.isCancelled, isCurrentBootGeneration(expectedGen) else { return }
            }
            if exchanged {
                loadRemoteEntryURL(url)
                return
            }
            loadRemoteEntryURL(url, bearerToken: trimmedToken)
            return
        }
        loadRemoteEntryURL(url)
    }

    func loadRemoteEntryURL(_ url: URL, bearerToken: String? = nil) {
        activeDeskURL = url
        isShowingBootScreen = false
        appDelegate?.rebuildRecentReposMenu()
        appDelegate?.rebuildRemoteServersMenu()
        appDelegate?.rebuildStatusBarMenu()
        var request = URLRequest(url: url)
        request.cachePolicy = .reloadIgnoringLocalCacheData
        if let token = bearerToken?.trimmingCharacters(in: .whitespacesAndNewlines), !token.isEmpty {
            request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        }
        webView.load(request)
    }

    private func loadBearerTokenIfNeeded(for profile: RemoteServerProfile) -> String? {
        guard profile.authMode == .bearerToken else { return nil }
        do {
            return try secretStore.loadToken(for: profile.id)
        } catch {
            VernierLog.window.error(
                "Failed to load remote bearer token from Keychain: \(error.localizedDescription, privacy: .public)"
            )
            return nil
        }
    }

    func handleRemoteSystemDidWake() async {
        guard let profile = remoteProfile else { return }
        if activeDeskURL != nil && !isShowingBootScreen {
            do {
                _ = try await webView.evaluateJavaScript(
                    "window.dispatchEvent(new Event('online')); window.dispatchEvent(new CustomEvent('vernier:wake'));"
                )
            } catch {
                VernierLog.window.error("Remote wake JS dispatch failed: \(error.localizedDescription, privacy: .public)")
            }
            return
        }
        bootTask?.cancel()
        bootTask = nil
        bootGeneration &+= 1
        let gen = bootGeneration
        let targetURL = profile.entryURL(projectID: target.remoteProjectID)
        let token = loadBearerTokenIfNeeded(for: profile)
        if case .reachable = await VernierRemoteProbe.probe(profile: profile, bearerToken: token, secretStore: secretStore) {
            guard !didClose, !Task.isCancelled, isCurrentBootGeneration(gen) else { return }
            await loadRemoteWithOptionalBearerExchange(
                profile: profile,
                url: targetURL,
                bearerToken: token,
                bootGeneration: gen
            )
        }
    }

    func startRemoteSSOSignIn(provider: String? = nil) async {
        guard let profile = remoteProfile, !didClose else { return }
        guard activeSSOAuthCoordinator == nil else {
            VernierLog.window.info("Ignoring concurrent SSO sign-in request: session already active")
            return
        }
        let coordinator = VernierRemoteAuthCoordinator()
        activeSSOAuthCoordinator = coordinator
        defer {
            if activeSSOAuthCoordinator === coordinator {
                activeSSOAuthCoordinator = nil
            }
        }
        let result = await coordinator.signIn(
            profile: profile,
            provider: provider,
            anchorWindow: window,
            websiteDataStore: webView.configuration.websiteDataStore,
            secretStore: secretStore
        )
        guard !didClose else { return }
        switch result {
        case .success(let outcome):
            switch outcome {
            case .authorizationCode(let code, let state, let callbackProvider):
                if let callbackURL = Self.makeServerAuthCallbackURL(
                    for: profile,
                    code: code,
                    state: state,
                    provider: callbackProvider
                ) {
                    loadRemoteEntryURL(callbackURL)
                    return
                }
                loadRemoteEntryURL(profile.entryURL(projectID: target.remoteProjectID))
            case .bearerToken(let token):
                await loadRemoteWithOptionalBearerExchange(
                    profile: profile,
                    url: profile.entryURL(projectID: target.remoteProjectID),
                    bearerToken: token
                )
            case .sessionCookie, .completed:
                loadRemoteEntryURL(profile.entryURL(projectID: target.remoteProjectID))
            case .failed:
                break
            }
        case .failure(let error):
            if let authErr = error as? VernierRemoteAuthError, authErr == .cancelled {
                return
            }
            let alert = NSAlert()
            alert.alertStyle = .warning
            alert.messageText = VernierL10n.t("remote.error.ssoFailedTitle")
            alert.informativeText = VernierL10n.t(
                "remote.error.ssoFailedDetail",
                args: ["url": profile.baseURL.absoluteString, "reason": error.localizedDescription]
            )
            alert.addButton(withTitle: VernierL10n.t("common.ok"))
            appDelegate?.presentAlert(alert, over: window)
        }
    }

    nonisolated static func makeServerAuthCallbackURL(
        for profile: RemoteServerProfile,
        code: String,
        state: String?,
        provider: String? = nil
    ) -> URL? {
        guard var parts = URLComponents(url: profile.baseURL, resolvingAgainstBaseURL: false) else {
            return nil
        }
        var basePath = parts.path
        while basePath.hasSuffix("/") {
            basePath.removeLast()
        }
        let resolvedProvider = VernierRemoteAuthCoordinator.sanitizeProviderID(provider)
            ?? VernierRemoteAuthCoordinator.defaultOAuthProvider
        parts.path = "\(basePath)/api/auth/callback/\(resolvedProvider)"
        var queryItems = [URLQueryItem(name: "code", value: code)]
        if let state, !state.isEmpty {
            queryItems.append(URLQueryItem(name: "state", value: state))
        }
        parts.queryItems = queryItems
        return parts.url
    }
}

extension ProjectWindowRegistry {
    func isRemoteProfileOpen(_ profileID: UUID) -> Bool {
        controllersByRepo.values.contains { $0.target.remoteProfileID == profileID }
    }

    func closeRemoteWindows(forProfileID profileID: UUID) {
        let matching = orderedControllers.filter { $0.target.remoteProfileID == profileID }
        for controller in matching {
            closeController(controller)
        }
    }

    func existingOrMigratedRemoteProfile(for url: URL) -> RemoteServerProfile {
        if let matched = settings.remoteServerProfiles.first(where: { $0.isTrustedOrigin(url) }) {
            return matched
        }
        return RemoteServerProfile.migratedFromLegacyExternalURL(url)
    }

    func matchingRemoteProfile(forAutomationKey key: String) -> RemoteServerProfile? {
        settings.remoteServerProfiles.first { profile in
            guard profile.isTrustedForAutomation else { return false }
            let target = DeskTarget.remoteProject(profileID: profile.id, projectID: profile.lastProjectID)
            return VernierRoute.projectKey(target.windowRegistryKey) == key
        }
    }

    @discardableResult
    func openOrFocusRemote(
        profile: RemoteServerProfile,
        projectID: String? = nil,
        closeDemoIfPresent: Bool = false,
        persistProfile: Bool = true,
        secretStore: VernierSecretStore = VernierKeychain.shared
    ) -> VernierProjectWindowController? {
        let cleanProject = RemoteServerProfile.sanitizeProjectID(projectID ?? profile.lastProjectID)
        var effectiveProfile = profile
        effectiveProfile.lastProjectID = cleanProject
        let target = DeskTarget.remoteProject(profileID: effectiveProfile.id, projectID: cleanProject)
        let key = target.windowRegistryKey

        if let existing = controllersByRepo[key] {
            existing.remoteProfile = effectiveProfile
            appDelegate?.dismissRecentLauncher()
            if autoStartOnOpen {
                existing.focusWindow()
            } else {
                markControllerActive(existing)
            }
            return existing
        }

        if closeDemoIfPresent, let demo = controllersByRepo[Self.demoKey] {
            closeController(demo)
        }
        if persistProfile {
            settings.upsertRemoteProfile(effectiveProfile)
        }

        return registerAndPresent(
            registryKey: key,
            repoPath: "",
            target: target,
            remoteProfile: effectiveProfile,
            deskManager: nil,
            secretStore: secretStore
        )
    }

    @discardableResult
    func openOrFocus(target: DeskTarget, closeDemoIfPresent: Bool = false) -> VernierProjectWindowController? {
        switch target {
        case .localProject(let canonicalPath):
            return openOrFocus(repoPath: canonicalPath, closeDemoIfPresent: closeDemoIfPresent)
        case .remoteProject(let profileID, let projectID):
            guard let profile = settings.remoteProfile(id: profileID) else { return nil }
            return openOrFocusRemote(profile: profile, projectID: projectID, closeDemoIfPresent: closeDemoIfPresent)
        case .demo:
            return openOrFocusDemo()
        }
    }

    func restorePersistedTargets(_ targets: [DeskTarget]) {
        var openedAny = false
        for target in targets {
            switch target {
            case .localProject(let path):
                if directoryChecker(path), openOrFocus(repoPath: path) != nil {
                    openedAny = true
                }
            case .remoteProject(let profileID, let projectID):
                if let profile = settings.remoteProfile(id: profileID),
                   openOrFocusRemote(profile: profile, projectID: projectID, persistProfile: false) != nil {
                    openedAny = true
                }
            case .demo:
                break
            }
        }
        if !openedAny {
            presentLauncherOrDemo()
        }
    }

    func presentLauncherOrDemo() {
        if let delegate = appDelegate,
           !VernierRecentDocuments.closedRecentRepos(
               allRecents: settings.existingRecentRepos(),
               openRepos: openRepoPaths,
               directoryExists: directoryChecker
           ).isEmpty {
            delegate.presentRecentLauncher()
            return
        }
        _ = openOrFocusDemo()
    }
}

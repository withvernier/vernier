import AppKit
import Foundation

extension VernierAppDelegate {
    func statusModeLabel(for controller: VernierProjectWindowController?, locale: String?) -> String {
        guard let controller else {
            return VernierL10n.t("status.mode.noWindows", locale: locale)
        }
        if controller.isRemote {
            return controller.remoteProfile?.hostDisplay ?? VernierL10n.t("status.mode.connected", locale: locale)
        }
        return VernierL10n.t(
            controller.deskManager?.isOwningChild == true ? "status.mode.embedded" : "status.mode.connected",
            locale: locale
        )
    }

    static func formatStatusWindowTitle(controller: VernierProjectWindowController, label: String) -> String {
        if controller.isRemote {
            let host = controller.remoteProfile?.hostDisplay ?? controller.activeDeskURL?.host ?? ""
            return (!host.isEmpty && label != host) ? "\(label) · \(host)" : label
        }
        return "\(label) (:\(controller.port))"
    }

    func appendStatusActionItems(to menu: NSMenu, active: VernierProjectWindowController?, locale: String?) {
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let isRemoteActive = active?.isRemote == true
        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem(t("status.action.showDesk"), symbol: "macwindow", action: #selector(statusMenuShowDesk)))
        menu.addItem(makeActionMenuItem(LiveAgentLabels.localized(locale).panel, symbol: "rectangle.inset.filled", action: #selector(showAgentPanel)))
        menu.addItem(makeActionMenuItem(t("status.action.openCoordinator"), symbol: "rectangle.3.group", action: #selector(statusMenuOpenCoordinator)))
        menu.addItem(makeActionMenuItem(t("status.action.search"), symbol: "magnifyingglass", action: #selector(menuOpenSearch), key: "k"))

        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem(t("menu.file.openRepo"), symbol: "folder", action: #selector(menuChooseRepository), key: "o"))
        menu.addItem(makeActionMenuItem(t("menu.file.newWindow"), symbol: "macwindow.badge.plus", action: #selector(openRepositoryInNewWindow(_:)), key: "n"))
        menu.addItem(makeActionMenuItem(t("menu.file.connectServer"), symbol: "network", action: #selector(menuConnectToServer), key: "k", mods: [.command, .shift]))
        if !isRemoteActive {
            menu.addItem(makeActionMenuItem(t("menu.file.rebuild"), symbol: "hammer", action: #selector(menuRebuildAndRelaunch), key: "b", mods: [.command, .shift]))
        }
        menu.addItem(makeActionMenuItem(t("menu.app.settings"), symbol: "gearshape", action: #selector(menuOpenSettings), key: ","))

        menu.addItem(.separator())
        menu.addItem(makeActionMenuItem(t("menu.app.quit"), symbol: "power", action: #selector(NSApplication.terminate(_:)), key: "q", target: NSApp))
    }

    @objc func menuConnectToServer() {
        openConnectToServerDialog(editing: nil)
    }

    @objc func menuOpenRemoteProfile(_ sender: NSMenuItem) {
        guard let rawID = sender.representedObject as? String,
              let id = UUID(uuidString: rawID),
              let profile = windowRegistry.settings.remoteProfile(id: id) else {
            return
        }
        _ = windowRegistry.openOrFocusRemote(profile: profile, projectID: profile.lastProjectID, closeDemoIfPresent: true)
        NSApp.activate(ignoringOtherApps: true)
    }

    @objc func menuRemoveRemoteProfile(_ sender: NSMenuItem) {
        guard let rawID = sender.representedObject as? String,
              let id = UUID(uuidString: rawID) else {
            return
        }
        removeRemoteProfile(id: id)
    }

    func removeRemoteProfile(id: UUID, secretStore: VernierSecretStore = VernierKeychain.shared) {
        windowRegistry.closeRemoteWindows(forProfileID: id)
        windowRegistry.settings.removeRemoteProfile(id: id)
        do {
            try secretStore.deleteToken(for: id)
        } catch {
            VernierLog.app.error(
                "Failed to delete remote token from Keychain: \(error.localizedDescription, privacy: .public)"
            )
        }
        rebuildRemoteServersMenu()
        rebuildStatusBarMenu()
    }

    @objc func menuSignInRemoteSSO() {
        guard let controller = activeController, controller.isRemote else { return }
        Task { @MainActor in
            await controller.startRemoteSSOSignIn()
        }
    }

    func rebuildRemoteServersMenu(locale: String? = nil) {
        guard let menu = remoteServersMenu else { return }
        menu.removeAllItems()
        let t: (String) -> String = { VernierL10n.t($0, locale: locale) }
        let profiles = windowRegistry.settings.remoteServerProfiles

        if profiles.isEmpty {
            let empty = NSMenuItem(title: t("menu.file.noRemoteServers"), action: nil, keyEquivalent: "")
            empty.isEnabled = false
            menu.addItem(empty)
        } else {
            for profile in profiles {
                let title = profile.displayName == profile.hostDisplay
                    ? profile.displayName
                    : "\(profile.displayName) — \(profile.hostDisplay)"
                let item = NSMenuItem(title: title, action: #selector(menuOpenRemoteProfile(_:)), keyEquivalent: "")
                item.target = self
                item.representedObject = profile.id.uuidString
                let isOpen = windowRegistry.isRemoteProfileOpen(profile.id)
                item.image = makeMenuSymbol(isOpen ? "macwindow" : "server.rack")
                if isOpen { item.state = .on }
                menu.addItem(item)
            }
        }

        menu.addItem(.separator())
        let connectItem = menu.addCommand(t("menu.file.connectServer"), symbol: "network", action: #selector(menuConnectToServer), key: "k")
        connectItem.keyEquivalentModifierMask = [.command, .shift]
        connectItem.target = self

        let ssoItem = menu.addCommand(t("menu.file.signInSSO"), symbol: "person.badge.key", action: #selector(menuSignInRemoteSSO))
        ssoItem.target = self

        if !profiles.isEmpty {
            menu.addItem(.separator())
            let removeMenu = NSMenu(title: t("menu.file.removeRemoteServer"))
            for profile in profiles {
                let removeItem = NSMenuItem(
                    title: profile.displayName,
                    action: #selector(menuRemoveRemoteProfile(_:)),
                    keyEquivalent: ""
                )
                removeItem.target = self
                removeItem.representedObject = profile.id.uuidString
                removeItem.image = makeMenuSymbol("trash")
                removeMenu.addItem(removeItem)
            }
            let removeParent = NSMenuItem(title: t("menu.file.removeRemoteServer"), action: nil, keyEquivalent: "")
            removeParent.image = makeMenuSymbol("trash")
            removeParent.submenu = removeMenu
            menu.addItem(removeParent)
        }
    }

    func openConnectToServerDialog(editing existing: RemoteServerProfile?) {
        let hostWindow = activeController?.window
        if let hostWindow, hostWindow.isVisible { hostWindow.makeKeyAndOrderFront(nil) }
        NSApp.activate(ignoringOtherApps: true)

        let alert = NSAlert()
        alert.messageText = VernierL10n.t("remote.dialog.title")
        alert.informativeText = VernierL10n.t("remote.dialog.info")
        let connectButton = alert.addButton(withTitle: VernierL10n.t("remote.dialog.connect"))
        alert.addButton(withTitle: VernierL10n.t("common.cancel"))

        let (nameGroup, nameField) = makeRemoteDialogField(
            "remote.dialog.nameLabel",
            value: existing?.name ?? "",
            placeholder: "Corp Vernier"
        )
        let (urlGroup, urlField) = makeRemoteDialogField(
            "remote.dialog.urlLabel",
            value: existing?.baseURL.absoluteString ?? "",
            placeholder: "https://vernier.example.com"
        )
        let (projectGroup, projectField) = makeRemoteDialogField(
            "remote.dialog.projectLabel",
            value: existing?.lastProjectID ?? "",
            placeholder: "acme"
        )

        let authPopup = NSPopUpButton(frame: NSRect(x: 0, y: 0, width: 380, height: 26), pullsDown: false)
        for mode in RemoteAuthMode.allCases {
            authPopup.addItem(withTitle: mode.displayTitle())
        }
        let initialModeIndex = RemoteAuthMode.allCases.firstIndex(of: existing?.authMode ?? .oidc) ?? 0
        authPopup.selectItem(at: initialModeIndex)
        authPopup.widthAnchor.constraint(equalToConstant: 380).isActive = true
        let authCaption = makeRemoteDialogCaption("remote.dialog.authModeLabel")
        let authGroup = NSStackView(views: [authCaption, authPopup])
        authGroup.orientation = .vertical
        authGroup.alignment = .leading
        authGroup.spacing = 2

        let tokenCaption = makeRemoteDialogCaption("remote.dialog.tokenLabel")
        let tokenField = NSSecureTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        tokenField.placeholderString = "vrn_pat_…"
        tokenField.widthAnchor.constraint(equalToConstant: 380).isActive = true
        let tokenGroup = NSStackView(views: [tokenCaption, tokenField])
        tokenGroup.orientation = .vertical
        tokenGroup.alignment = .leading
        tokenGroup.spacing = 2

        let (pinGroup, pinField) = makeRemoteDialogField(
            "remote.dialog.pinLabel",
            value: existing?.pinnedCertSHA256 ?? "",
            placeholder: "64 hex chars"
        )

        let insecureCheck = NSButton(
            checkboxWithTitle: VernierL10n.t("remote.dialog.allowInsecureHTTP"),
            target: nil,
            action: nil
        )
        insecureCheck.state = existing?.allowInsecureHTTP == true ? .on : .off

        let stack = NSStackView(frame: NSRect(x: 0, y: 0, width: 380, height: 332))
        stack.orientation = .vertical
        stack.spacing = 8
        stack.alignment = .leading
        for view in [urlGroup, nameGroup, projectGroup, authGroup, tokenGroup, pinGroup, insecureCheck] as [NSView] {
            stack.addArrangedSubview(view)
        }
        alert.accessoryView = stack

        let validator = ConnectServerDialogValidator(
            urlField: urlField,
            authPopup: authPopup,
            tokenField: tokenField,
            pinField: pinField,
            insecureCheck: insecureCheck,
            connectButton: connectButton
        )

        presentAlert(alert, over: hostWindow) { [weak self] resp in
            _ = validator
            guard let self, resp == .alertFirstButtonReturn else { return }
            let allowHTTP = insecureCheck.state == .on
            guard let baseURL = RemoteServerProfile.normalizeBaseURL(urlField.stringValue, allowInsecureHTTP: allowHTTP) else {
                return
            }
            let modeIndex = max(0, min(RemoteAuthMode.allCases.count - 1, authPopup.indexOfSelectedItem))
            let authMode = RemoteAuthMode.allCases[modeIndex]
            let projectID = RemoteServerProfile.sanitizeProjectID(projectField.stringValue)
            let profile = RemoteServerProfile(
                id: existing?.id ?? UUID(),
                name: nameField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines),
                baseURL: baseURL,
                authMode: authMode,
                clientCertPersistentRef: existing?.clientCertPersistentRef,
                pinnedCertSHA256: pinField.stringValue,
                allowInsecureHTTP: allowHTTP,
                lastProjectID: projectID
            )
            let rawToken = tokenField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            if authMode == .bearerToken, !rawToken.isEmpty {
                do {
                    try VernierKeychain.shared.saveToken(rawToken, for: profile.id)
                } catch {
                    VernierLog.app.error(
                        "Failed to save remote token to Keychain: \(error.localizedDescription, privacy: .public)"
                    )
                    self.presentKeychainSaveFailureAlert(profile: profile, error: error, over: hostWindow)
                    return
                }
            }
            self.windowRegistry.settings.upsertRemoteProfile(profile)
            self.rebuildRemoteServersMenu()
            _ = self.windowRegistry.openOrFocusRemote(profile: profile, projectID: projectID, closeDemoIfPresent: true)
        }
    }

    private func presentKeychainSaveFailureAlert(
        profile: RemoteServerProfile,
        error: Error,
        over hostWindow: NSWindow?
    ) {
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "Failed to Save Access Token"
        alert.informativeText = "Could not save the access token for \(profile.hostDisplay) in macOS Keychain: \(error.localizedDescription)"
        alert.addButton(withTitle: VernierL10n.t("common.ok"))
        presentAlert(alert, over: hostWindow)
    }

    private func makeRemoteDialogCaption(_ key: String) -> NSTextField {
        let caption = NSTextField(labelWithString: VernierL10n.t(key))
        caption.font = .systemFont(ofSize: 11, weight: .medium)
        caption.textColor = .secondaryLabelColor
        return caption
    }

    private func makeRemoteDialogField(_ key: String, value: String, placeholder: String) -> (NSStackView, NSTextField) {
        let caption = makeRemoteDialogCaption(key)
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        field.placeholderString = placeholder
        field.stringValue = value
        field.setAccessibilityLabel(VernierL10n.t(key))
        field.widthAnchor.constraint(equalToConstant: 380).isActive = true
        let group = NSStackView(views: [caption, field])
        group.orientation = .vertical
        group.alignment = .leading
        group.spacing = 2
        return (group, field)
    }
}

@MainActor
private final class ConnectServerDialogValidator: NSObject, NSTextFieldDelegate {
    private let urlField: NSTextField
    private let authPopup: NSPopUpButton
    private let tokenField: NSSecureTextField
    private let pinField: NSTextField
    private let insecureCheck: NSButton
    private let connectButton: NSButton

    init(
        urlField: NSTextField,
        authPopup: NSPopUpButton,
        tokenField: NSSecureTextField,
        pinField: NSTextField,
        insecureCheck: NSButton,
        connectButton: NSButton
    ) {
        self.urlField = urlField
        self.authPopup = authPopup
        self.tokenField = tokenField
        self.pinField = pinField
        self.insecureCheck = insecureCheck
        self.connectButton = connectButton
        super.init()
        urlField.delegate = self
        pinField.delegate = self
        authPopup.target = self
        authPopup.action = #selector(refresh)
        insecureCheck.target = self
        insecureCheck.action = #selector(refresh)
        refresh()
    }

    func controlTextDidChange(_ obj: Notification) {
        refresh()
    }

    @objc private func refresh() {
        let allowHTTP = insecureCheck.state == .on
        let validURL = RemoteServerProfile.normalizeBaseURL(urlField.stringValue, allowInsecureHTTP: allowHTTP) != nil
        let rawPin = pinField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        let validPin = rawPin.isEmpty || RemoteServerProfile.normalizePinnedSHA256(rawPin) != nil
        let modeIndex = max(0, min(RemoteAuthMode.allCases.count - 1, authPopup.indexOfSelectedItem))
        let mode = RemoteAuthMode.allCases[modeIndex]
        tokenField.isEnabled = mode == .bearerToken
        connectButton.isEnabled = validURL && validPin
    }
}

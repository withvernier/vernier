import AppKit
import Foundation
import WebKit
@testable import VernierShell

private func isPlaceholderIdentifier(_ token: String) -> Bool {
    guard let first = token.first, first.isASCII, (first.isLetter || first == "_") else {
        return false
    }
    return token.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "_") }
}

private func placeholders(in template: String) -> Set<String> {
    var found: Set<String> = []
    var idx = template.startIndex
    while idx < template.endIndex {
        if template[idx] == "{",
           let close = template[template.index(after: idx)...].firstIndex(of: "}") {
            let token = String(template[template.index(after: idx)..<close])
            if isPlaceholderIdentifier(token) {
                found.insert(token)
                idx = template.index(after: close)
                continue
            }
        }
        idx = template.index(after: idx)
    }
    return found
}

private func formatSpecifiers(in template: String) -> [String] {
    let stripped = template.replacingOccurrences(of: "%%", with: "")
    guard let regex = try? NSRegularExpression(
        pattern: "%(?:[1-9][0-9]*\\$)?[-+#0 ]*(?:[0-9]+|\\*)?(?:\\.(?:[0-9]+|\\*))?(?:hh|h|ll|l|q|L|z|t|j)?[@dDuUxXoOfeEgGcCsSp]"
    ) else {
        return []
    }
    let range = NSRange(stripped.startIndex..<stripped.endIndex, in: stripped)
    var specs: [String] = []
    for match in regex.matches(in: stripped, range: range) {
        if let swiftRange = Range(match.range, in: stripped) {
            specs.append(String(stripped[swiftRange]))
        }
    }
    return specs.sorted()
}

private func testLocaleNormalizationAndResolution() throws {
    try XCTAssertEqual(VernierL10n.normalizeLocale("en"), "en")
    try XCTAssertEqual(VernierL10n.normalizeLocale("en-US"), "en")
    try XCTAssertEqual(VernierL10n.normalizeLocale("EN_gb"), "en")
    try XCTAssertEqual(VernierL10n.normalizeLocale("ru"), "ru")
    try XCTAssertEqual(VernierL10n.normalizeLocale("ru-RU"), "ru")
    try XCTAssertEqual(VernierL10n.normalizeLocale("  ru_KZ  "), "ru")
    try XCTAssertEqual(VernierL10n.normalizeLocale("zh-Hans"), "zh-CN")
    try XCTAssertEqual(VernierL10n.normalizeLocale("zh-Hans-CN"), "zh-CN")
    try XCTAssertEqual(VernierL10n.normalizeLocale("zh_CN"), "zh-CN")
    try XCTAssertNil(VernierL10n.normalizeLocale("zh-Hant-TW"), "traditional Chinese not in supported list")
    try XCTAssertEqual(VernierL10n.normalizeLocale("ja-JP"), "ja")
    try XCTAssertEqual(VernierL10n.normalizeLocale("de-AT"), "de")
    try XCTAssertEqual(VernierL10n.normalizeLocale("es-419"), "es")
    try XCTAssertEqual(VernierL10n.normalizeLocale("fr-CA"), "fr")
    try XCTAssertEqual(VernierL10n.normalizeLocale("ko-KR"), "ko")
    try XCTAssertEqual(VernierL10n.normalizeLocale("pt-BR"), "pt-BR")
    try XCTAssertEqual(VernierL10n.normalizeLocale("pt-PT"), "pt-BR")
    try XCTAssertNil(VernierL10n.normalizeLocale("it-IT"), "unsupported locale normalizes to nil")
    try XCTAssertNil(VernierL10n.normalizeLocale("   "), "blank locale normalizes to nil")

    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: ["en-US"], storedOverride: nil),
        "en",
        "en preferred language"
    )
    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: ["ru-RU", "en-US"], storedOverride: nil),
        "ru",
        "ru-RU resolves to ru"
    )
    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: ["it-IT", "zh-Hans-CN"], storedOverride: nil),
        "zh-CN",
        "skips unsupported and picks zh-Hans"
    )
    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: ["it-IT", "ar-SA"], storedOverride: nil),
        "en",
        "unsupported preferred languages fall back to en"
    )
    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: [], storedOverride: nil),
        "en",
        "empty preferred languages fall back to en"
    )
    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: ["ru-RU"], storedOverride: "en"),
        "en",
        "UserDefaults override takes precedence over preferredLanguages"
    )
    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: ["en-US"], storedOverride: "ru-RU"),
        "ru",
        "normalized override takes precedence"
    )
    try XCTAssertEqual(
        VernierL10n.currentLocale(preferredLanguages: ["ru-RU"], storedOverride: "xx-YY"),
        "ru",
        "invalid override falls back to preferredLanguages"
    )

    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }

    try XCTAssertEqual(VernierL10n.setLocaleOverride("ru-RU", defaults: defaults, preferredLanguages: ["en-US"]), "ru")
    try XCTAssertEqual(defaults.string(forKey: VernierL10n.localeDefaultsKey), "ru")
    try XCTAssertEqual(VernierL10n.setLocaleOverride("invalid", defaults: defaults, preferredLanguages: ["en-US"]), "ru")
    try XCTAssertEqual(defaults.string(forKey: VernierL10n.localeDefaultsKey), "ru", "invalid value does not clobber")
    try XCTAssertEqual(VernierL10n.setLocaleOverride("auto", defaults: defaults, preferredLanguages: ["en-US"]), "en")
    try XCTAssertNil(defaults.string(forKey: VernierL10n.localeDefaultsKey), "auto clears override")

    print("PASS locale normalization and resolution")
}

private func testCatalogParityAndPlaceholders() throws {
    let tables = VernierL10n.tables
    let en = try XCTUnwrap(tables["en"], "en catalog table loaded from Localizable.xcstrings")
    let enKeys = Set(en.keys)
    let expectedLocales = ["en", "ru", "zh-CN", "ja", "de", "es", "fr", "ko", "pt-BR"]

    try XCTAssertEqual(VernierL10n.supportedLocales, expectedLocales, "all 9 locales registered")
    try XCTAssertEqual(Set(tables.keys), Set(expectedLocales), "all 9 catalog tables loaded")
    try XCTAssertTrue(enKeys.count >= 100, "catalog has full macOS coverage")

    for locale in expectedLocales {
        let table = try XCTUnwrap(tables[locale], "catalog table for \(locale)")
        let localeKeys = Set(table.keys)
        try XCTAssertEqual(enKeys.subtracting(localeKeys), [], "no keys missing from \(locale) catalog")
        try XCTAssertEqual(localeKeys.subtracting(enKeys), [], "no extra keys in \(locale) catalog")

        for key in enKeys.sorted() {
            let enVal = try XCTUnwrap(en[key], "en value for \(key)")
            let locVal = try XCTUnwrap(table[key], "\(locale) value for \(key)")
            try XCTAssertFalse(locVal.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty, "non-empty \(locale): \(key)")
            try XCTAssertEqual(
                placeholders(in: enVal),
                placeholders(in: locVal),
                "placeholder parity for \(locale)::\(key)"
            )
            try XCTAssertEqual(
                formatSpecifiers(in: enVal),
                formatSpecifiers(in: locVal),
                "format specifier parity for \(locale)::\(key)"
            )
        }
    }

    try XCTAssertEqual(
        formatSpecifiers(in: "User %@ ran %d of %lld tasks (100%%)"),
        ["%@", "%d", "%lld"],
        "formatSpecifier detector handles %@, %d, %lld and ignores %%"
    )

    try XCTAssertEqual(VernierL10n.t("menu.file", locale: "en"), "File")
    try XCTAssertEqual(VernierL10n.t("menu.file", locale: "ru"), "Файл")
    for tier2 in ["zh-CN", "ja", "de", "es", "fr", "ko", "pt-BR"] {
        try XCTAssertTrue(
            VernierL10n.t("menu.file", locale: tier2) != "File",
            "\(tier2) menu.file is localized"
        )
        try XCTAssertTrue(
            VernierL10n.t("settings.title", locale: tier2) != "Vernier Settings",
            "\(tier2) settings.title is localized"
        )
    }
    try XCTAssertEqual(VernierL10n.t("unknown.missing.key", locale: "ru"), "unknown.missing.key")

    let interpolated = VernierL10n.interpolate("A={a}, B={b}", args: ["a": "{b}", "b": "done"])
    try XCTAssertEqual(interpolated, "A={b}, B=done", "single-pass interpolation avoids double substitution")

    try XCTAssertEqual(VernierL10n.formatActiveRunsCount(1, locale: "en"), "1 active agent run")
    try XCTAssertEqual(VernierL10n.formatActiveRunsCount(2, locale: "en"), "2 active agent runs")
    try XCTAssertEqual(VernierL10n.formatActiveRunsCount(1, locale: "ru"), "1 активный запуск агента")
    try XCTAssertEqual(VernierL10n.formatActiveRunsCount(3, locale: "ru"), "3 активных запуска агентов")
    try XCTAssertEqual(VernierL10n.formatActiveRunsCount(12, locale: "ru"), "12 активных запусков агентов")
    try XCTAssertEqual(VernierL10n.formatActiveRunsCount(21, locale: "ru"), "21 активный запуск агента")
    for locale in expectedLocales {
        try XCTAssertTrue(VernierL10n.formatActiveRunsCount(2, locale: locale).contains("2"), "plural count interpolated for \(locale)")
    }

    print("PASS catalog parity, placeholders, format specifiers, and plurals for all 9 locales")
}

private func testXCStringsAndInfoPlist(xcstringsPath: String, plistPath: String) throws {
    let xcData = try Data(contentsOf: URL(fileURLWithPath: xcstringsPath))
    let rawJSON = try JSONSerialization.jsonObject(with: xcData)
    let root = try XCTUnwrap(rawJSON as? [String: Any], "Localizable.xcstrings root dictionary")
    try XCTAssertEqual(root["sourceLanguage"] as? String, "en", "xcstrings sourceLanguage")
    try XCTAssertEqual(root["version"] as? String, "1.0", "xcstrings version")

    let resolvedEnvURL = try XCTUnwrap(
        VernierL10n.resolveCatalogURL(
            environment: ["VERNIER_L10N_XCSTRINGS_PATH": xcstringsPath],
            currentDirectory: "/nonexistent"
        ),
        "VERNIER_L10N_XCSTRINGS_PATH fallback resolves"
    )
    try XCTAssertEqual(resolvedEnvURL.path, xcstringsPath, "env fallback points to xcstrings")
    let decodedTables = try VernierL10n.loadTables(from: resolvedEnvURL)

    let strings = try XCTUnwrap(root["strings"] as? [String: [String: Any]], "xcstrings strings map")
    let loadedEn = try XCTUnwrap(VernierL10n.tables["en"], "loaded en catalog table")
    try XCTAssertEqual(Set(strings.keys), Set(loadedEn.keys), "xcstrings key parity with loaded catalog")
    try XCTAssertEqual(decodedTables, VernierL10n.tables, "cached catalog matches decoded xcstrings")

    for (key, entry) in strings {
        let localizations = try XCTUnwrap(entry["localizations"] as? [String: [String: Any]], "localizations for \(key)")
        try XCTAssertEqual(
            Set(localizations.keys),
            Set(VernierL10n.supportedLocales),
            "xcstrings locales parity for \(key)"
        )
        for locale in VernierL10n.supportedLocales {
            let unit = try XCTUnwrap(localizations[locale]?["stringUnit"] as? [String: Any], "\(locale) stringUnit for \(key)")
            try XCTAssertEqual(unit["state"] as? String, "translated", "xcstrings \(locale) state for \(key)")
            let expectedValue = try XCTUnwrap(unit["value"] as? String, "xcstrings \(locale) value for \(key)")
            try XCTAssertEqual(VernierL10n.tables[locale]?[key], expectedValue, "xcstrings \(locale) table match for \(key)")
            try XCTAssertEqual(VernierL10n.t(key, locale: locale), expectedValue, "xcstrings \(locale) lookup match for \(key)")
        }
    }

    let plistData = try Data(contentsOf: URL(fileURLWithPath: plistPath))
    let plistRaw = try PropertyListSerialization.propertyList(from: plistData, options: [], format: nil)
    let plist = try XCTUnwrap(plistRaw as? [String: Any], "Info.plist root dictionary")
    try XCTAssertEqual(plist["CFBundleDevelopmentRegion"] as? String, "en", "CFBundleDevelopmentRegion must be en")
    let bundleLocalizations = try XCTUnwrap(plist["CFBundleLocalizations"] as? [String], "CFBundleLocalizations array")
    try XCTAssertEqual(bundleLocalizations.count, VernierL10n.supportedLocales.count, "CFBundleLocalizations count matches supportedLocales")
    try XCTAssertTrue(bundleLocalizations.contains("en"), "CFBundleLocalizations contains en")
    try XCTAssertTrue(bundleLocalizations.contains("ru"), "CFBundleLocalizations contains ru")
    for locale in VernierL10n.supportedLocales {
        try XCTAssertTrue(bundleLocalizations.contains(locale), "CFBundleLocalizations contains \(locale)")
    }

    print("PASS Localizable.xcstrings parity and Info.plist localization for all 9 locales")
}

@MainActor
private func testNativeMenusAndBootScreenHTML() throws {
    let enHTML = VernierBootScreenRenderer.renderHTML(
        title: "Error",
        subtitle: "Details",
        errorLogs: "boom",
        locale: "en"
    )
    try XCTAssertTrue(enHTML.contains("<html lang=\"en\">"), "English boot HTML lang attribute")
    try XCTAssertTrue(enHTML.contains(">Retry<"), "English Retry button")
    try XCTAssertTrue(enHTML.contains(">Choose Repository…<"), "English Choose Repository button")
    try XCTAssertTrue(enHTML.contains(">Open Demo<"), "English Open Demo button")
    try XCTAssertTrue(enHTML.contains(">Settings<"), "English Settings button")

    let ruHTML = VernierBootScreenRenderer.renderHTML(
        title: "Ошибка",
        subtitle: "Детали",
        errorLogs: "boom",
        locale: "ru"
    )
    try XCTAssertTrue(ruHTML.contains("<html lang=\"ru\">"), "Russian boot HTML lang attribute")
    try XCTAssertTrue(ruHTML.contains(">Повторить<"), "Russian Retry button")
    try XCTAssertTrue(ruHTML.contains(">Выбрать репозиторий…<"), "Russian Choose Repository button")
    try XCTAssertTrue(ruHTML.contains(">Открыть демо<"), "Russian Open Demo button")
    try XCTAssertTrue(ruHTML.contains(">Настройки<"), "Russian Settings button")

    let zhHTML = VernierBootScreenRenderer.renderHTML(
        title: "Loading",
        subtitle: "Checking",
        errorLogs: nil,
        locale: "zh-Hans"
    )
    try XCTAssertTrue(zhHTML.contains("<html lang=\"zh-CN\">"), "Normalized zh-CN lang attribute")
    try XCTAssertTrue(zhHTML.contains("class=\"spinner\""), "Loading HTML renders spinner")

    let delegate = VernierAppDelegate()
    delegate.buildMainMenu(locale: "en")
    let enMenuTitles = (NSApp.mainMenu?.items ?? []).compactMap { $0.submenu?.title }
    try XCTAssertEqual(enMenuTitles, ["Vernier", "File", "Edit", "Desk", "View", "Window"], "English main menu")

    delegate.buildMainMenu(locale: "ru")
    let ruMenuTitles = (NSApp.mainMenu?.items ?? []).compactMap { $0.submenu?.title }
    try XCTAssertEqual(ruMenuTitles, ["Vernier", "Файл", "Правка", "Стол", "Вид", "Окно"], "Russian main menu")

    try XCTAssertEqual(CoordinatorModeKind.armed.displayTitle(locale: "en"), "Auto")
    try XCTAssertEqual(CoordinatorModeKind.armed.displayTitle(locale: "ru"), "Авто")
    let coordState = CoordinatorMenuState(mode: .paused, readyCount: 2, stalledCount: 1, pausedByBreaker: true)
    try XCTAssertTrue(coordState.tooltipText(locale: "en").contains("Coordinator mode: Paused"))
    try XCTAssertTrue(coordState.tooltipText(locale: "en").contains("Ready: 2 · Stalled: 1"))
    try XCTAssertTrue(coordState.tooltipText(locale: "ru").contains("Режим координатора: Пауза"))
    try XCTAssertTrue(coordState.tooltipText(locale: "ru").contains("Готовы: 2 · Зависли: 1"))

    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("A0"), "A0")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("A1"), "A1")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("a2"), "A2")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("A3"), "A3")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("A4"), "A4")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("L0"), "A0")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("L1"), "A1")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("L2"), "A2")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("L3"), "A3")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("L4"), "A4")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel(nil), "A2")
    try XCTAssertEqual(VernierAppDelegate.normalizeGateLevel("  "), "A2")

    print("PASS native menus and boot screen HTML localization")
}

@MainActor
private func testWKWebViewLocaleBridgeAndSync() async throws {
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("ru"), .set("ru"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("en-US"), .set("en"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("auto"), .resetToSystem)
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("get"), .query)
    try XCTAssertEqual(VernierL10n.parseLocaleMessage(["locale": "ru"]), .set("ru"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage(["lang": "zh-Hans"]), .set("zh-CN"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("ja-JP"), .set("ja"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("de-DE"), .set("de"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("es-ES"), .set("es"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("fr-FR"), .set("fr"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("ko-KR"), .set("ko"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage("pt-BR"), .set("pt-BR"))
    try XCTAssertEqual(VernierL10n.parseLocaleMessage(["action": "status"]), .query)
    try XCTAssertEqual(VernierL10n.parseLocaleMessage(["locale": NSNull()]), .resetToSystem)
    try XCTAssertNil(VernierL10n.parseLocaleMessage(["locale": "xx-YY"]))
    try XCTAssertNil(VernierL10n.parseLocaleMessage(42))

    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }

    let delegate = VernierAppDelegate()
    let deskManager = DeskProcessManager(repoPath: "", port: 8791, serverMode: .managed)
    let controller = VernierProjectWindowController(
        registryKey: ProjectWindowRegistry.demoKey,
        repoPath: "",
        deskManager: deskManager,
        cascadeIndex: 0,
        appDelegate: delegate
    )
    defer { controller.windowWillClose(Notification(name: NSWindow.willCloseNotification)) }

    let handlerProbe = """
        ['vernierSetLocale', 'vernierLocale'].filter(
            name => typeof window.webkit?.messageHandlers?.[name]?.postMessage === 'function'
        ).length
        """
    let installed = try await controller.webView.evaluateJavaScript(handlerProbe) as? Int
    try XCTAssertEqual(installed, 2, "locale WKScriptMessageHandlers installed")

    for locale in VernierL10n.supportedLocales {
        let applied = delegate.applyLocaleChange(.set(locale), from: controller, defaults: defaults)
        try XCTAssertEqual(applied, locale, "applyLocaleChange for \(locale)")
        try XCTAssertEqual(defaults.string(forKey: VernierL10n.localeDefaultsKey), locale, "persisted \(locale)")
        let topMenus = (NSApp.mainMenu?.items ?? []).compactMap { $0.submenu?.title }
        try XCTAssertTrue(
            topMenus.contains(VernierL10n.t("menu.file", locale: locale)),
            "applyLocaleChange refreshes main menu to \(locale)"
        )

        controller.refreshLocalizedChrome(locale: locale, notifyWeb: false)
        try XCTAssertEqual(
            controller.window.title,
            "Vernier — \(VernierL10n.t("window.demoName", locale: locale))",
            "demo window title updates to \(locale)"
        )
        let jsLocale = try await controller.webView.evaluateJavaScript("window.__VERNIER_LOCALE__") as? String
        try XCTAssertEqual(jsLocale, locale, "WKWebView window.__VERNIER_LOCALE__ synced to \(locale)")
        let htmlAttr = try await controller.webView.evaluateJavaScript(
            "document.documentElement.getAttribute('data-vrn-macos-locale')"
        ) as? String
        try XCTAssertEqual(htmlAttr, locale, "WKWebView data-vrn-macos-locale synced to \(locale)")

        let bootstrapScript = VernierL10n.makeLocaleBootstrapScript(locale: locale)
        try XCTAssertTrue(bootstrapScript.contains("window.__VERNIER_LOCALE__ = \"\(locale)\""))
        try XCTAssertTrue(bootstrapScript.contains("vrn-macos"))
    }

    print("PASS WKWebView locale bridge and sync for all 9 locales")
}

@MainActor
private func checkCommandSymbols(_ menu: NSMenu) throws {
    for item in menu.items {
        if item.isSeparatorItem {
            try XCTAssertNil(item.image, "separator has no icon")
        } else if item.action != nil || item.submenu != nil {
            let icon = try XCTUnwrap(item.image, "missing symbol for \(item.title)")
            try XCTAssertTrue(icon.isTemplate, "adaptive icon for \(item.title)")
            try XCTAssertTrue(icon.size.width > 0 && icon.size.height > 0, "visible icon for \(item.title)")
        }
    }
}

@MainActor
private func testGlobalShortcutMenu() throws {
    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }
    try XCTAssertEqual(SearchShortcut.saved(in: defaults), .optionSpace)
    try XCTAssertEqual(SearchShortcut.optionSpace.keys?.code, 49)
    try XCTAssertEqual(SearchShortcut.optionSpace.keys?.modifiers, 1 << 11)
    try XCTAssertNil(SearchShortcut.off.keys)
    let combinations = SearchShortcut.allCases.compactMap { choice in
        choice.keys.map { [$0.code, $0.modifiers] }
    }
    try XCTAssertEqual(Set(combinations).count, 3)
    for choice in SearchShortcut.allCases {
        defaults.set(choice.rawValue, forKey: SearchShortcut.preference)
        try XCTAssertEqual(SearchShortcut.saved(in: defaults), choice)
    }
    let delegate = VernierAppDelegate()
    for locale in VernierL10n.supportedLocales {
        delegate.buildMainMenu(locale: locale)
        let menu = try XCTUnwrap(NSApp.mainMenu?.item(at: 3)?.submenu)
        let copy = try XCTUnwrap(menu.items.first { $0.action == #selector(VernierAppDelegate.copyTaskLink) })
        try XCTAssertTrue(copy.target === delegate)
        try XCTAssertEqual(copy.keyEquivalent, "c")
        try XCTAssertEqual(copy.keyEquivalentModifierMask, [.shift, .command])
        let search = try XCTUnwrap(menu.items.first { $0.action == #selector(VernierAppDelegate.menuOpenSearch) })
        try XCTAssertEqual(search.keyEquivalent, "k")
        let choices = try XCTUnwrap(menu.items.compactMap(\.submenu).first {
            $0.items.first?.action == #selector(VernierAppDelegate.selectShortcut(_:))
        })
        try XCTAssertEqual(choices.items.compactMap { $0.representedObject as? String }, SearchShortcut.allCases.map(\.rawValue))
        try XCTAssertTrue(choices.items.allSatisfy { $0.target === delegate })
        try XCTAssertEqual(choices.items.filter { $0.state == .on }.count, 1)
        try XCTAssertEqual(choices.title, VernierL10n.t("menu.desk.globalSearch", locale: locale))
        try XCTAssertEqual(copy.title, VernierL10n.t("menu.desk.copyTaskLink", locale: locale))
        if locale == "ru" {
            try XCTAssertEqual(choices.title, "Глобальный поиск")
            try XCTAssertEqual(copy.title, "Скопировать ссылку на задачу")
        }
    }
    print("PASS global shortcuts, menu and preferences")
}

private func testNativeModuleLocalizationAndProcessProbe() throws {
    let requiredKeys = [
        "automation.warning.globalShortcutUnavailable",
        "automation.warning.shortcutUnavailable",
        "automation.warning.projectUnavailable",
        "automation.warning.commandRejected",
        "automation.warning.selectTaskFirst",
        "automation.draft.failedTitle",
        "automation.draft.failedMessage",
        "automation.draft.keep",
        "automation.draft.discard",
        "menu.desk.copyTaskLink",
        "menu.desk.globalSearch",
        "recorder.error.recordingFailed",
        "recorder.error.lineFormat",
        "recorder.error.emptyLine",
        "recorder.error.logFailed",
        "liveAgents.panel", "liveAgents.pin", "liveAgents.empty", "liveAgents.open",
        "liveAgents.editor", "liveAgents.changes", "liveAgents.result", "liveAgents.remind",
        "liveAgents.holdActive", "liveAgents.releaseHold",
    ]
    for locale in VernierL10n.supportedLocales {
        for key in requiredKeys {
            let value = VernierL10n.t(key, locale: locale)
            try XCTAssertTrue(value != key && !value.isEmpty, "translated \(key) for \(locale)")
            if locale != "en" {
                try XCTAssertTrue(value != VernierL10n.t(key, locale: "en"), "\(key) localized for \(locale)")
            }
        }
        let live = LiveAgentLabels.localized(locale)
        try XCTAssertEqual(live.panel, VernierL10n.t("liveAgents.panel", locale: locale))
        try XCTAssertEqual(live.remind, VernierL10n.t("liveAgents.remind", locale: locale))
        try XCTAssertEqual(live.releaseHold, VernierL10n.t("liveAgents.releaseHold", locale: locale))
        for error in MeetingRecorderError.allCases {
            try XCTAssertEqual(error.localizedDescription(locale: locale), VernierL10n.t(error.localizationKey, locale: locale))
        }
    }
    let ps = "100 10 S /Applications/Vernier.app/Contents/Helpers/vrn-desk\n101 100 S /usr/local/bin/claude\n102 100 Z /usr/local/bin/codex\n103 100 S postgres: writer\n104 100 S /usr/bin/git\n"
    let rows = VernierAgentProcessProbe.parseProcessTable(ps)
    try XCTAssertEqual(rows.count, 5, "parsed process table rows")
    try XCTAssertEqual(VernierAgentProcessProbe.countDeskChildAgentProcesses(in: rows, appPID: 10, bundlePath: "/Applications/Vernier.app", resolvedBundlePath: "/Applications/Vernier.app"), 1)
    print("PASS native module 9-locale coverage and agent process probe")
}

@MainActor
private func testNativeProjectMenu() throws {
    let delegate = VernierAppDelegate()
    for locale in VernierL10n.supportedLocales {
        delegate.buildMainMenu(locale: locale)
        let menus = try XCTUnwrap(NSApp.mainMenu)
        for group in menus.items {
            try XCTAssertNil(group.image, "menu bar titles remain text only")
            try checkCommandSymbols(try XCTUnwrap(group.submenu))
        }
        delegate.rebuildRecentReposMenu(locale: locale)
        try checkCommandSymbols(try XCTUnwrap(delegate.recentReposMenu))
        let file = try XCTUnwrap(menus.item(at: 1)?.submenu)
        for key in ["menu.file.revealProject", "menu.file.openTerminal", "menu.file.copyProjectPath"] {
            let item = try XCTUnwrap(file.item(withTitle: VernierL10n.t(key, locale: locale)))
            try XCTAssertTrue(item.target === delegate)
            try XCTAssertFalse(delegate.validateMenuItem(item), "no active project")
        }
        let importAudio = try XCTUnwrap(file.item(withTitle: VernierL10n.t("menu.audio.openForTranscription", locale: locale)))
        try XCTAssertEqual(importAudio.action, #selector(VernierAppDelegate.menuImportMeetingAudio))
        try XCTAssertTrue(importAudio.target === delegate)
        let desk = try XCTUnwrap(menus.item(at: 3)?.submenu)
        let chat = try XCTUnwrap(desk.item(withTitle: VernierL10n.t("menu.desk.chat", locale: locale)))
        try XCTAssertEqual(chat.action, #selector(VernierAppDelegate.menuOpenChat))
        try XCTAssertEqual(chat.keyEquivalent, "2")
        let branches = try XCTUnwrap(desk.item(withTitle: VernierL10n.t("menu.desk.agentWorkspace", locale: locale)))
        try XCTAssertEqual(branches.action, #selector(VernierAppDelegate.menuOpenAgentWorkspace))
        try XCTAssertEqual(branches.keyEquivalent.lowercased(), "e")
        try XCTAssertEqual(branches.keyEquivalentModifierMask, [.command, .shift])
        try XCTAssertFalse(delegate.validateMenuItem(branches))
    }

    let (defaults, suite) = makeIsolatedDefaults()
    defer { defaults.removePersistentDomain(forName: suite) }
    let registry = ProjectWindowRegistry(defaults: defaults, autoStartOnOpen: false, isPortAvailable: { _ in true })
    let manager = FileManager.default
    let root = manager.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let a = root.appendingPathComponent("Альфа & 'beta' $HOME")
    let b = root.appendingPathComponent("second")
    defer {
        for controller in registry.orderedControllers { registry.closeController(controller) }
        try? manager.removeItem(at: root)
    }
    try manager.createDirectory(at: a, withIntermediateDirectories: true)
    try manager.createDirectory(at: b, withIntermediateDirectories: true)
    let first = try XCTUnwrap(registry.openOrFocus(repoPath: a.path))
    let second = try XCTUnwrap(registry.openOrFocus(repoPath: b.path))
    let folder = try XCTUnwrap(registry.projectForMenu(keyWindow: first.window)?.projectDirectory)
    try XCTAssertEqual(folder.path, a.resolvingSymlinksInPath().path)
    try XCTAssertEqual(first.window.representedURL?.path, folder.path)
    try XCTAssertEqual(registry.projectForMenu(keyWindow: second.window)?.projectDirectory?.path, second.repoPath)
    try XCTAssertNil(registry.projectForMenu(keyWindow: NSWindow()), "unrelated key window")
    let clipboard = NSPasteboard.withUniqueName()
    defer { clipboard.releaseGlobally() }
    try XCTAssertTrue(VernierAppDelegate.copyProjectPath(folder, to: clipboard))
    try XCTAssertEqual(clipboard.string(forType: .string), folder.path)

    let demo = try XCTUnwrap(registry.openOrFocusDemo())
    let remote = try XCTUnwrap(registry.openOrFocusExternal(url: URL(string: "https://example.test")!))
    for other in [demo, remote] {
        try XCTAssertNil(other.window.representedURL)
        try XCTAssertNil(registry.projectForMenu(keyWindow: other.window)?.projectDirectory)
    }
    try manager.removeItem(at: a)
    try XCTAssertNil(first.projectDirectory)
    try manager.createSymbolicLink(at: a, withDestinationURL: b)
    try XCTAssertNil(first.projectDirectory, "a replaced folder must not redirect a command")
    print("PASS macOS project menu, active window, path copying and workspace shortcut")
}

@main
struct LocalizationTests {
    @MainActor
    static func main() async throws {
        _ = NSApplication.shared
        let xcstringsPath: String
        let plistPath: String
        if CommandLine.arguments.count > 2 {
            xcstringsPath = CommandLine.arguments[1]
            plistPath = CommandLine.arguments[2]
        } else {
            let macosDir = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            xcstringsPath = macosDir.appendingPathComponent("Resources/Localizable.xcstrings").path
            plistPath = macosDir.appendingPathComponent("Info.plist").path
        }

        try testLocaleNormalizationAndResolution()
        try testCatalogParityAndPlaceholders()
        try testXCStringsAndInfoPlist(xcstringsPath: xcstringsPath, plistPath: plistPath)
        try testNativeMenusAndBootScreenHTML()
        try testGlobalShortcutMenu()
        try testNativeModuleLocalizationAndProcessProbe()
        if CommandLine.arguments.dropFirst(3).first == "--menus-only" { return }
        try testNativeProjectMenu()
        try await testWKWebViewLocaleBridgeAndSync()
    }
}

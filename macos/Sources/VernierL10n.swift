import AppKit
import Foundation
import WebKit

enum LocaleMessageAction: Equatable, Sendable {
    case set(String)
    case resetToSystem
    case query
}

enum VernierL10n {
    nonisolated static let defaultLocale = "en"
    nonisolated static let localeDefaultsKey = "vrn.desktop.locale"
    nonisolated static let supportedLocales: [String] = [
        "en", "ru", "zh-CN", "ja", "de", "es", "fr", "ko", "pt-BR",
    ]

    private struct XCStringsCatalog: Decodable {
        struct Entry: Decodable {
            struct Localization: Decodable {
                struct StringUnit: Decodable {
                    let state: String?
                    let value: String?
                }
                let stringUnit: StringUnit?
            }
            let localizations: [String: Localization]?
        }
        let strings: [String: Entry]
    }

    nonisolated static func resolveCatalogURL(
        bundle: Bundle = .main,
        environment: [String: String] = ProcessInfo.processInfo.environment,
        currentDirectory: String = FileManager.default.currentDirectoryPath
    ) -> URL? {
        if let bundled = bundle.url(forResource: "Localizable", withExtension: "xcstrings") {
            return bundled
        }
        let fm = FileManager.default
        if let envPath = environment["VERNIER_L10N_XCSTRINGS_PATH"]?
            .trimmingCharacters(in: .whitespacesAndNewlines),
           !envPath.isEmpty,
           fm.fileExists(atPath: envPath) {
            return URL(fileURLWithPath: envPath)
        }
        let cwd = URL(fileURLWithPath: currentDirectory, isDirectory: true)
        for relative in ["macos/Resources/Localizable.xcstrings", "Resources/Localizable.xcstrings"] {
            let candidate = cwd.appendingPathComponent(relative)
            if fm.fileExists(atPath: candidate.path) {
                return candidate
            }
        }
        return nil
    }

    nonisolated static func loadTables(from url: URL) throws -> [String: [String: String]] {
        let data = try Data(contentsOf: url)
        let decoded = try JSONDecoder().decode(XCStringsCatalog.self, from: data)
        var loaded: [String: [String: String]] = [:]
        for (key, entry) in decoded.strings {
            guard let localizations = entry.localizations else { continue }
            for (locale, localization) in localizations {
                if let value = localization.stringUnit?.value {
                    loaded[locale, default: [:]][key] = value
                }
            }
        }
        return loaded
    }

    nonisolated private static let catalogTables: [String: [String: String]] = {
        guard let url = resolveCatalogURL() else {
            VernierLog.app.error("Localizable.xcstrings not found in bundle or fallback paths")
            return [:]
        }
        do {
            return try loadTables(from: url)
        } catch {
            VernierLog.app.error(
                "Failed to decode Localizable.xcstrings: \(error.localizedDescription, privacy: .public)"
            )
            return [:]
        }
    }()

    nonisolated static var tables: [String: [String: String]] {
        catalogTables
    }

    nonisolated static func normalizeLocale(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let trimmed = raw
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: "_", with: "-")
            .lowercased()
        guard !trimmed.isEmpty else { return nil }
        let parts = trimmed.split(separator: "-").map(String.init)
        guard let lang = parts.first else { return nil }

        switch lang {
        case "en":
            return "en"
        case "ru":
            return "ru"
        case "zh":
            if parts.contains("hant") || parts.contains("tw") || parts.contains("hk") || parts.contains("mo") {
                return nil
            }
            return "zh-CN"
        case "ja":
            return "ja"
        case "de":
            return "de"
        case "es":
            return "es"
        case "fr":
            return "fr"
        case "ko":
            return "ko"
        case "pt":
            return "pt-BR"
        default:
            return nil
        }
    }

    nonisolated static func currentLocale(
        preferredLanguages: [String] = Locale.preferredLanguages,
        storedOverride: String? = UserDefaults.standard.string(forKey: localeDefaultsKey)
    ) -> String {
        if let overrideLocale = normalizeLocale(storedOverride) {
            return overrideLocale
        }
        for candidate in preferredLanguages {
            if let matched = normalizeLocale(candidate) {
                return matched
            }
        }
        return defaultLocale
    }

    @discardableResult
    nonisolated static func setLocaleOverride(
        _ rawLocale: String?,
        defaults: UserDefaults = .standard,
        preferredLanguages: [String] = Locale.preferredLanguages
    ) -> String {
        let trimmed = rawLocale?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() ?? ""
        if trimmed.isEmpty || trimmed == "auto" || trimmed == "system" {
            defaults.removeObject(forKey: localeDefaultsKey)
            return currentLocale(preferredLanguages: preferredLanguages, storedOverride: nil)
        }
        if let normalized = normalizeLocale(trimmed) {
            defaults.set(normalized, forKey: localeDefaultsKey)
            return normalized
        }
        return currentLocale(
            preferredLanguages: preferredLanguages,
            storedOverride: defaults.string(forKey: localeDefaultsKey)
        )
    }

    nonisolated static func htmlLang(for locale: String? = nil) -> String {
        if let explicit = locale {
            return normalizeLocale(explicit) ?? defaultLocale
        }
        return currentLocale()
    }

    nonisolated static func t(
        _ key: String,
        locale: String? = nil,
        args: [String: String] = [:]
    ) -> String {
        let resolvedLocale: String
        if let explicit = locale {
            resolvedLocale = normalizeLocale(explicit) ?? defaultLocale
        } else {
            resolvedLocale = currentLocale()
        }
        let template: String
        if let localized = catalogTables[resolvedLocale]?[key], !localized.isEmpty {
            template = localized
        } else if let fallback = catalogTables[defaultLocale]?[key], !fallback.isEmpty {
            template = fallback
        } else {
            return key
        }
        return args.isEmpty ? template : interpolate(template, args: args)
    }

    nonisolated static func interpolate(_ template: String, args: [String: String]) -> String {
        var result = ""
        result.reserveCapacity(template.count)
        var idx = template.startIndex
        while idx < template.endIndex {
            if template[idx] == "{",
               let close = template[template.index(after: idx)...].firstIndex(of: "}") {
                let token = String(template[template.index(after: idx)..<close])
                if isPlaceholderIdentifier(token), let replacement = args[token] {
                    result.append(replacement)
                    idx = template.index(after: close)
                    continue
                }
            }
            result.append(template[idx])
            idx = template.index(after: idx)
        }
        return result
    }

    nonisolated static func placeholders(in template: String) -> Set<String> {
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

    nonisolated static func formatSpecifiers(in template: String) -> [String] {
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

    nonisolated private static func isPlaceholderIdentifier(_ token: String) -> Bool {
        guard let first = token.first, first.isASCII, (first.isLetter || first == "_") else {
            return false
        }
        return token.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "_") }
    }

    nonisolated static func formatActiveRunsCount(_ count: Int, locale: String? = nil) -> String {
        let resolved = locale.flatMap(normalizeLocale) ?? currentLocale()
        let key: String
        if resolved == "ru" {
            let absCount = abs(count)
            let mod100 = absCount % 100
            if (11...14).contains(mod100) {
                key = "runs.active.many"
            } else {
                switch absCount % 10 {
                case 1: key = "runs.active.one"
                case 2, 3, 4: key = "runs.active.few"
                default: key = "runs.active.many"
                }
            }
        } else if resolved == "fr" || resolved == "pt-BR" {
            key = abs(count) <= 1 ? "runs.active.one" : "runs.active.many"
        } else {
            key = abs(count) == 1 ? "runs.active.one" : "runs.active.many"
        }
        return t(key, locale: resolved, args: ["count": "\(count)"])
    }

    nonisolated static func makeLocaleBootstrapScript(locale: String? = nil) -> String {
        let resolved = locale.flatMap(normalizeLocale) ?? currentLocale()
        return """
        document.documentElement.classList.add('vrn-macos');
        window.__VERNIER_LOCALE__ = "\(resolved)";
        document.documentElement.setAttribute('data-vrn-macos-locale', "\(resolved)");
        """
    }

    nonisolated static func makeLocaleSyncScript(locale: String, notifyWeb: Bool) -> String {
        let resolved = normalizeLocale(locale) ?? defaultLocale
        var script = "window.__VERNIER_LOCALE__ = \"\(resolved)\";document.documentElement.setAttribute('data-vrn-macos-locale', \"\(resolved)\");"
        if notifyWeb {
            script += "window.__vernierNativeLocale && window.__vernierNativeLocale(\"\(resolved)\");"
        }
        return script
    }

    nonisolated static func parseLocaleMessage(_ body: Any) -> LocaleMessageAction? {
        if let raw = body as? String {
            return parseLocaleString(raw)
        }
        guard let dict = body as? [String: Any] else { return nil }
        if let action = (dict["action"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
           action == "get" || action == "status" || action == "query" {
            return .query
        }
        if dict["locale"] is NSNull || dict["lang"] is NSNull {
            return .resetToSystem
        }
        if let raw = (dict["locale"] as? String) ?? (dict["lang"] as? String) {
            return parseLocaleString(raw)
        }
        return nil
    }

    nonisolated private static func parseLocaleString(_ raw: String) -> LocaleMessageAction? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if trimmed == "get" || trimmed == "status" || trimmed == "query" {
            return .query
        }
        if trimmed.isEmpty || trimmed == "auto" || trimmed == "system" {
            return .resetToSystem
        }
        guard let normalized = normalizeLocale(trimmed) else { return nil }
        return .set(normalized)
    }
}

@MainActor
extension VernierProjectWindowController {
    func localizedDisplayName(locale: String? = nil) -> String {
        isDemo ? VernierL10n.t("window.demoName", locale: locale) : displayName
    }

    func localizedWindowTitle(locale: String? = nil) -> String {
        let name = localizedDisplayName(locale: locale)
        return name == "Vernier" ? "Vernier" : "Vernier — \(name)"
    }

    func syncLocaleToWebView(_ locale: String, notifyWeb: Bool) {
        let resolved = VernierL10n.normalizeLocale(locale) ?? VernierL10n.defaultLocale
        Self.installBootstrapUserScripts(on: webView.configuration.userContentController, locale: resolved)
        webView.evaluateJavaScript(VernierL10n.makeLocaleSyncScript(locale: resolved, notifyWeb: notifyWeb))
    }

    func refreshLocalizedChrome(locale: String, notifyWeb: Bool) {
        if isDemo {
            menuProjectName = localizedDisplayName(locale: locale)
        }
        window.title = localizedWindowTitle(locale: locale)
        syncLocaleToWebView(locale, notifyWeb: notifyWeb)
    }
}

@MainActor
extension VernierAppDelegate {
    func handleLocaleMessage(_ body: Any, from source: VernierProjectWindowController) {
        guard let action = VernierL10n.parseLocaleMessage(body) else { return }
        applyLocaleChange(action, from: source)
    }

    @discardableResult
    func applyLocaleChange(
        _ action: LocaleMessageAction,
        from source: VernierProjectWindowController? = nil,
        defaults: UserDefaults = .standard
    ) -> String {
        switch action {
        case .query:
            let current = VernierL10n.currentLocale(
                storedOverride: defaults.string(forKey: VernierL10n.localeDefaultsKey)
            )
            source?.syncLocaleToWebView(current, notifyWeb: true)
            return current
        case .set(let rawLocale):
            let resolved = VernierL10n.setLocaleOverride(rawLocale, defaults: defaults)
            refreshLocalizedUI(locale: resolved, source: source)
            return resolved
        case .resetToSystem:
            let resolved = VernierL10n.setLocaleOverride(nil, defaults: defaults)
            refreshLocalizedUI(locale: resolved, source: source)
            return resolved
        }
    }

    func refreshLocalizedUI(locale: String, source: VernierProjectWindowController? = nil) {
        buildMainMenu(locale: locale)
        rebuildStatusBarMenu(locale: locale)
        resetRecentLauncherForLocaleChange()
        for controller in windowRegistry.orderedControllers {
            controller.refreshLocalizedChrome(locale: locale, notifyWeb: controller !== source)
        }
    }
}

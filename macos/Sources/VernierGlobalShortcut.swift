import AppKit
import Carbon.HIToolbox

enum SearchShortcut: String, CaseIterable {
    case optionSpace, controlOptionSpace, commandOptionK, off

    static let preference = VernierSettingsStore.Key.globalSearchShortcut

    static func saved(in defaults: UserDefaults = .standard) -> Self {
        VernierSettingsStore(defaults: defaults).globalSearchShortcutRaw.flatMap(Self.init(rawValue:)) ?? .optionSpace
    }

    var keys: (code: UInt32, modifiers: UInt32)? {
        switch self {
        case .optionSpace: return (UInt32(kVK_Space), UInt32(optionKey))
        case .controlOptionSpace: return (UInt32(kVK_Space), UInt32(controlKey | optionKey))
        case .commandOptionK: return (UInt32(kVK_ANSI_K), UInt32(cmdKey | optionKey))
        case .off: return nil
        }
    }

    func title(locale: String) -> String {
        switch self {
        case .optionSpace: return "⌥ Space"
        case .controlOptionSpace: return "⌃⌥ Space"
        case .commandOptionK: return "⌥⌘ K"
        case .off: return VernierL10n.t("coordinator.mode.off", locale: locale)
        }
    }
}

private let shortcutSignature: OSType = 0x56524E53 // VRNS

private func searchKeyPressed(
    _ next: EventHandlerCallRef?, _ event: EventRef?, _ context: UnsafeMutableRawPointer?
) -> OSStatus {
    var key = EventHotKeyID()
    guard GetEventParameter(event, EventParamName(kEventParamDirectObject), EventParamType(typeEventHotKeyID),
                            nil, MemoryLayout<EventHotKeyID>.size, nil, &key) == noErr,
          key.signature == shortcutSignature, key.id == 1 else { return OSStatus(eventNotHandledErr) }
    DispatchQueue.main.async {
        (NSApp.delegate as? VernierAppDelegate)?.toggleSpotlight()
    }
    return noErr
}

@MainActor
final class VernierGlobalShortcut {
    private var handler: EventHandlerRef?
    private var hotKey: EventHotKeyRef?
    private(set) var current = SearchShortcut.off

    func select(_ shortcut: SearchShortcut) -> Bool {
        guard shortcut != current else { return true }
        var replacement: EventHotKeyRef?
        if let keys = shortcut.keys {
            if handler == nil {
                var event = EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed))
                guard InstallEventHandler(GetApplicationEventTarget(), searchKeyPressed, 1, &event, nil, &handler) == noErr
                else { return false }
            }
            let id = EventHotKeyID(signature: shortcutSignature, id: 1)
            guard RegisterEventHotKey(keys.code, keys.modifiers, id, GetApplicationEventTarget(), 0, &replacement) == noErr
            else { return false }
        }
        if let hotKey { UnregisterEventHotKey(hotKey) }
        hotKey = replacement
        current = shortcut
        return true
    }

    func stop() {
        _ = select(.off)
        if let handler { RemoveEventHandler(handler) }
        handler = nil
    }
}

extension VernierAppDelegate {
    func toggleSpotlight() {
        let source = activeController.map {
            VernierSpotlightBridge(controller: $0, registry: windowRegistry)
        }
        spotlight.toggle(source: source)
    }

    func addAutomationMenu(to menu: NSMenu, locale: String?) {
        let locale = VernierL10n.normalizeLocale(locale) ?? VernierL10n.currentLocale()
        let names = automationMenuTitles(locale)
        let copy = menu.addCommand(names.copy, symbol: "link", action: #selector(copyTaskLink), key: "c")
        copy.keyEquivalentModifierMask = [.command, .shift]
        copy.target = self
        let item = NSMenuItem(title: names.search, action: nil, keyEquivalent: "")
        item.image = makeMenuSymbol("keyboard")
        let choices = NSMenu(title: item.title)
        for shortcut in SearchShortcut.allCases {
            let option = choices.addCommand(shortcut.title(locale: locale), symbol: shortcut == .off ? "power" : "keyboard",
                                            action: #selector(selectShortcut(_:)))
            option.target = self
            option.representedObject = shortcut.rawValue
            option.state = globalShortcut.current == shortcut ? .on : .off
        }
        item.submenu = choices
        menu.addItem(item)
    }

    @objc func selectShortcut(_ sender: NSMenuItem) {
        guard let raw = sender.representedObject as? String, let choice = SearchShortcut(rawValue: raw) else { return }
        guard globalShortcut.select(choice) else {
            automationWarning("This shortcut is unavailable. Try another one.", "Это сочетание недоступно. Выберите другое.")
            return
        }
        VernierSettingsStore.shared.globalSearchShortcutRaw = raw
        for item in sender.menu?.items ?? [] { item.state = item === sender ? .on : .off }
    }

    private func automationMenuTitles(_ locale: String) -> (copy: String, search: String) {
        switch locale {
        case "ru": return ("Скопировать ссылку на задачу", "Глобальный поиск")
        case "zh-CN": return ("复制任务链接", "全局搜索")
        case "ja": return ("タスクのリンクをコピー", "グローバル検索")
        case "de": return ("Aufgabenlink kopieren", "Globale Suche")
        case "es": return ("Copiar enlace de tarea", "Búsqueda global")
        case "fr": return ("Copier le lien de la tâche", "Recherche globale")
        case "ko": return ("작업 링크 복사", "전역 검색")
        case "pt-BR": return ("Copiar link da tarefa", "Pesquisa global")
        default: return ("Copy Task Link", "Global Search")
        }
    }
}

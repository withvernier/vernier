import AppKit
import WebKit

struct SpotlightItem: Decodable, Equatable {
    let id, title, detail, kind: String

    var group, shortcut, kindLabel, status, location, action, snippet: String?
    var stale: Bool?

    var symbol: String {
        switch kind {
        case "task": return "checklist"
        case "command":
            switch shortcut {
            case "H": return "square.3.layers.3d"
            case "O": return "square.grid.2x2"
            case "M": return "bubble.left"
            case "B": return "book"
            case "G": return "point.3.connected.trianglepath.dotted"
            case "T": return "circle.lefthalf.filled"
            case "C": return "plus"
            default: return "command"
            }
        case "ask": return "bubble.left.and.bubble.right"
        case "note": return "note.text"
        case "code": return "chevron.left.forwardslash.chevron.right"
        case "adr", "spec": return "book.closed"
        case "c4": return "rectangle.3.group"
        default: return "doc.text"
        }
    }
}

struct SpotlightResults: Decodable {
    let items: [SpotlightItem]
    let error: Bool
    var more: Bool?

    static func parse(_ raw: Any?) -> Self? {
        guard let raw, JSONSerialization.isValidJSONObject(raw) else { return nil }
        let value: Self
        do {
            let data = try JSONSerialization.data(withJSONObject: raw)
            guard data.count <= 256 * 1024 else { return nil }
            value = try JSONDecoder().decode(Self.self, from: data)
        } catch {
            VernierLog.bridge.error("Spotlight result decode failed: \(error.localizedDescription, privacy: .public)")
            return nil
        }
        guard value.items.count <= 48, value.more != true || !value.items.isEmpty, Set(value.items.map(\.id)).count == value.items.count,
              value.items.allSatisfy({ !$0.id.isEmpty && !$0.title.isEmpty }) else { return nil }
        return value
    }
}

@MainActor
protocol SpotlightSource: AnyObject {
    var projectName: String { get }
    var appearance: NSAppearance? { get }
    func search(_ query: String, token: String) async -> SpotlightResults?
    func select(_ id: String, token: String) async -> Bool
    func cancel(_ token: String)
    func reveal()
}

extension SpotlightSource {
    var appearance: NSAppearance? { nil }
}

/// A search belongs to one open window. Never reroute a late response to the
/// most recent window, even if the same repository has since been reopened.
@MainActor
final class VernierSpotlightBridge: SpotlightSource {
    private weak var controller: VernierProjectWindowController?
    private let registry: ProjectWindowRegistry
    let projectName: String

    init(controller: VernierProjectWindowController, registry: ProjectWindowRegistry) {
        self.controller = controller
        self.registry = registry
        self.projectName = controller.displayName
    }

    var appearance: NSAppearance? {
        guard let controller, registry.controller(forWindow: controller.window) === controller else {
            return nil
        }
        return controller.window.appearance
    }

    var target: VernierProjectWindowController? {
        guard let controller, registry.controller(forWindow: controller.window) === controller else {
            return nil
        }
        if controller.isRemote && controller.remoteProfile?.isTrustedForAutomation != true {
            return nil
        }
        return controller
    }

    // Structured arguments keep query text out of script source. Check the
    // origin again in the page in case a navigation started after dispatch.
    static let script = """
    if (location.origin !== expectedOrigin) return null;
    const search = window.__vernierSpotlight;
    if (!search) return null;
    switch (operation) {
      case 'search': return await search.search(value, token, offset);
      case 'select': return search.select(token, value);
      case 'cancel': search.cancel(token); return true;
      default: return null;
    }
    """

    private func invoke(_ operation: String, _ value: String, token: String, offset: Int = 0) async -> Any? {
        guard !Task.isCancelled, let window = target, let origin = window.automationOrigin,
              !window.webView.isLoading else { return nil }
        let result: Any?
        do {
            result = try await window.webView.callAsyncJavaScript(
                Self.script, arguments: [
                    "expectedOrigin": origin, "operation": operation, "value": value, "token": token, "offset": offset,
                ], contentWorld: .page
            )
        } catch {
            VernierLog.bridge.error("Spotlight JS invoke (\(operation, privacy: .public)) failed: \(error.localizedDescription, privacy: .public)")
            return nil
        }
        guard !Task.isCancelled, target === window, window.automationOrigin == origin else { return nil }
        return result
    }

    func search(_ query: String, token: String) async -> SpotlightResults? {
        await Self.collect { offset in
            await self.invoke("search", query, token: token, offset: offset)
        }
    }

    // One session owns the entire ranked list. Read bounded pages from the
    // same WebView and fail closed on a repeated ID or a cancelled session.
    static func collect(_ fetch: (Int) async -> Any?) async -> SpotlightResults? {
        var items: [SpotlightItem] = []
        var ids = Set<String>()
        var partial = false
        repeat {
            guard !Task.isCancelled,
                  let page = SpotlightResults.parse(await fetch(items.count)),
                  !Task.isCancelled, page.items.allSatisfy({ ids.insert($0.id).inserted }) else { return nil }
            partial = partial || page.error
            items.append(contentsOf: page.items)
            if page.more != true { return SpotlightResults(items: items, error: partial) }
        } while !Task.isCancelled
        return nil
    }

    func select(_ id: String, token: String) async -> Bool {
        await invoke("select", id, token: token) as? Bool == true
    }

    func cancel(_ token: String) {
        Task { _ = await invoke("cancel", "", token: token) }
    }

    func reveal() {
        guard let target else { return }
        if target.window.isMiniaturized { target.window.deminiaturize(nil) }
        target.focusWindow()
    }
}

import AppKit
import WebKit

struct SpotlightItem: Decodable, Equatable {
    let id, title, detail, kind: String

    var symbol: String {
        switch kind {
        case "task": return "checklist"
        case "command": return "command"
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

    static func parse(_ raw: Any?) -> Self? {
        guard let raw, JSONSerialization.isValidJSONObject(raw),
              let data = try? JSONSerialization.data(withJSONObject: raw), data.count <= 256 * 1024,
              let value = try? JSONDecoder().decode(Self.self, from: data),
              value.items.count <= 12, Set(value.items.map(\.id)).count == value.items.count,
              value.items.allSatisfy({ !$0.id.isEmpty && !$0.title.isEmpty }) else { return nil }
        return value
    }
}

@MainActor
protocol SpotlightSource: AnyObject {
    var projectName: String { get }
    func search(_ query: String, token: String) async -> SpotlightResults?
    func select(_ id: String, token: String) async -> Bool
    func cancel(_ token: String)
    func reveal()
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

    var target: VernierProjectWindowController? {
        guard let controller, registry.controller(forWindow: controller.window) === controller,
              !controller.isExternal else { return nil }
        return controller
    }

    // Structured arguments keep query text out of script source. Check the
    // origin again in the page in case a navigation started after dispatch.
    static let script = """
    if (location.origin !== expectedOrigin) return null;
    const search = window.__vernierSpotlight;
    if (!search) return null;
    switch (operation) {
      case 'search': return await search.search(value, token);
      case 'select': return search.select(token, value);
      case 'cancel': search.cancel(token); return true;
      default: return null;
    }
    """

    private func invoke(_ operation: String, _ value: String, token: String) async -> Any? {
        guard !Task.isCancelled, let window = target, let origin = window.automationOrigin,
              !window.webView.isLoading else { return nil }
        let result = try? await window.webView.callAsyncJavaScript(
            Self.script, arguments: [
                "expectedOrigin": origin, "operation": operation, "value": value, "token": token,
            ], contentWorld: .page
        )
        guard !Task.isCancelled, target === window, window.automationOrigin == origin else { return nil }
        return result
    }

    func search(_ query: String, token: String) async -> SpotlightResults? {
        SpotlightResults.parse(await invoke("search", query, token: token))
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

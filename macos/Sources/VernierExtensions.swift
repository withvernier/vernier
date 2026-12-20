import Foundation
import OSLog
import WidgetKit

@MainActor
final class VernierExtensions: NSObject {
    nonisolated private static let logger = Logger(
        subsystem: Bundle.main.bundleIdentifier ?? "dev.vernier.desk",
        category: "extensions"
    )
    private static var instance: VernierExtensions?
    private let group: VernierGroup
    private let center: NotificationCenter
    private var offered: String?

    static func start() {
        guard instance == nil, let group = VernierGroup.current() else { return }
        instance = VernierExtensions(group: group, center: .default)
    }

    init(group: VernierGroup, center: NotificationCenter) {
        self.group = group
        self.center = center
        super.init()
        center.addObserver(self, selector: #selector(publish), name: .init("Vernier.WidgetSnapshot"), object: nil)
        center.addObserver(self, selector: #selector(ready), name: .init("Vernier.ExtensionsReady"), object: nil)
        center.addObserver(self, selector: #selector(deferred), name: .init("Vernier.SharedDraftDeferred"), object: nil)
        center.addObserver(self, selector: #selector(handled), name: .init("Vernier.SharedDraftHandled"), object: nil)
    }

    @objc private func publish(_ event: Notification) {
        guard let values = event.userInfo,
              let active = values["active"] as? Int, let pending = values["pending"] as? Int,
              let project = values["project"] as? String, let task = values["task"] as? Int else { return }
        let snapshot = VernierSnapshot(active: active, pending: pending, project: project, task: task)
        do {
            if try group.update(snapshot) {
                WidgetCenter.shared.reloadTimelines(ofKind: VernierSnapshot.kind)
            }
        } catch {
            Self.logger.error("Could not update widget snapshot: \(error.localizedDescription, privacy: .public)")
        }
    }

    @objc private func ready(_ event: Notification) {
        offerNext()
    }

    private func offerNext() {
        guard offered == nil else { return }
        let draft: SharedDraft?
        do {
            draft = try group.next()
        } catch {
            Self.logger.error("Could not load next shared draft: \(error.localizedDescription, privacy: .public)")
            return
        }
        guard let draft else { return }
        offered = draft.id
        center.post(name: .init("Vernier.SharedDraft"), object: nil, userInfo: [
            "id": draft.id, "title": draft.title, "body": draft.body, "files": draft.files,
        ])
    }

    @objc private func deferred(_ event: Notification) {
        guard let id = event.userInfo?["id"] as? String, id == offered else { return }
        // "Keep" means offer the draft again on the next activation, not immediately.
        offered = nil
    }

    @objc private func handled(_ event: Notification) {
        guard let id = event.userInfo?["id"] as? String, id == offered else { return }
        do {
            try group.remove(id)
            offered = nil
            // Avoid re-entering the host's confirmation UI from its acknowledgement.
            Task { @MainActor in self.offerNext() }
        } catch {
            Self.logger.error("Could not remove handled draft: \(error.localizedDescription, privacy: .public)")
        }
    }
}

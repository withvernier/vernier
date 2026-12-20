import AppKit
import Foundation
import WebKit

enum CoordinatorModeKind: String, CaseIterable {
    case armed
    case suggest
    case paused
    case off

    static let switchable: [CoordinatorModeKind] = [.armed, .suggest, .paused]

    init(rawMode: String?) {
        switch (rawMode ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "armed":
            self = .armed
        case "suggest":
            self = .suggest
        case "paused":
            self = .paused
        default:
            self = .off
        }
    }

    func displayTitle(locale: String? = nil) -> String {
        VernierL10n.t("coordinator.mode.\(rawValue)", locale: locale)
    }

    var displayTitle: String { displayTitle(locale: nil) }

    func detailDescription(locale: String? = nil) -> String {
        VernierL10n.t("coordinator.mode.\(rawValue)Desc", locale: locale)
    }

    var detailDescription: String { detailDescription(locale: nil) }

    var symbolSpec: (name: String, tint: NSColor) {
        switch self {
        case .armed: return ("bolt.circle.fill", .systemGreen)
        case .suggest: return ("sparkles", .systemBlue)
        case .paused: return ("pause.circle.fill", .systemOrange)
        case .off: return ("circle.dotted", .secondaryLabelColor)
        }
    }
}

struct CoordinatorMenuState {
    var mode: CoordinatorModeKind = .off
    var activeCount: Int = 0
    var readyCount: Int = 0
    var stalledCount: Int = 0
    var pausedByBreaker: Bool = false
    var pauseReason: String = ""
    var lastSyncAt: Date?

    func tooltipText(locale: String? = nil) -> String {
        var lines = [
            VernierL10n.t("coordinator.tooltip.mode", locale: locale, args: ["mode": mode.displayTitle(locale: locale)]),
            mode.detailDescription(locale: locale),
        ]
        if pausedByBreaker {
            let reason = pauseReason.isEmpty ? VernierL10n.t("coordinator.tooltip.breakerDefault", locale: locale) : pauseReason
            lines.append(VernierL10n.t("coordinator.tooltip.breaker", locale: locale, args: ["reason": reason]))
        }
        if readyCount > 0 || stalledCount > 0 {
            lines.append(VernierL10n.t("coordinator.tooltip.counts", locale: locale, args: ["ready": "\(readyCount)", "stalled": "\(stalledCount)"]))
        }
        return lines.joined(separator: "\n")
    }

    var tooltipText: String { tooltipText(locale: nil) }
}

extension VernierAppDelegate {
    func refreshCoordinatorStatus(force: Bool = false) {
        activeController?.refreshCoordinatorStatus(force: force)
    }

    func setCoordinatorMode(_ mode: CoordinatorModeKind) {
        activeController?.setCoordinatorMode(mode)
    }

    func stopAllCoordinatorAgents() {
        activeController?.stopAllCoordinatorAgents()
    }
}

extension VernierProjectWindowController {
    var effectiveCoordinatorState: CoordinatorMenuState {
        guard activeDeskURL != nil, !isShowingBootScreen else {
            return CoordinatorMenuState()
        }
        return coordinatorMenuState
    }

    // MARK: - Coordinator Status & Control Bridge

    func applyOptionalCoordinatorPayload(from dict: [String: Any]) -> Bool {
        if let coordDict = dict["coordinator"] as? [String: Any] {
            return updateCoordinatorState(from: coordDict)
        }
        if let rawMode = (dict["coordinatorMode"] as? String) ?? (dict["coordinator_mode"] as? String) {
            coordinatorMenuState.mode = CoordinatorModeKind(rawMode: rawMode)
            coordinatorMenuState.lastSyncAt = Date()
            return true
        }
        return false
    }

    @discardableResult
    private func updateCoordinatorState(from dict: [String: Any]) -> Bool {
        var next = coordinatorMenuState
        if let rawMode = dict["mode"] as? String {
            next.mode = CoordinatorModeKind(rawMode: rawMode)
        }
        if let active = parseNonNegativeInt(dict["active_count"]) ?? parseNonNegativeInt(dict["activeCount"]) {
            next.activeCount = active
        }
        if let ready = parseNonNegativeInt(dict["ready_count"]) ?? parseNonNegativeInt(dict["readyCount"]) {
            next.readyCount = ready
        }
        if let stalled = parseNonNegativeInt(dict["stalled_count"]) ?? parseNonNegativeInt(dict["stalledCount"]) {
            next.stalledCount = stalled
        }
        if let breaker = (dict["paused_by_breaker"] as? Bool) ?? (dict["pausedByBreaker"] as? Bool) {
            next.pausedByBreaker = breaker
        }
        if let reason = (dict["pause_reason"] as? String) ?? (dict["pauseReason"] as? String) {
            next.pauseReason = reason.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        next.lastSyncAt = Date()
        coordinatorMenuState = next
        return true
    }

    func refreshCoordinatorStatus(force: Bool = false) {
        guard activeDeskURL != nil, !isShowingBootScreen else { return }
        if isCoordinatorSyncing { return }
        if !force, let lastSync = coordinatorMenuState.lastSyncAt, Date().timeIntervalSince(lastSync) < 3.0 {
            return
        }
        isCoordinatorSyncing = true
        Task { @MainActor [weak self] in
            guard let self else { return }
            defer { self.isCoordinatorSyncing = false }
            let script = """
            const res = await fetch('/api/coordinator/status', {
              method: 'GET',
              credentials: 'same-origin',
              headers: { 'X-VRN-Desk': '1' }
            });
            if (!res.ok) return { _unavailable: true };
            return await res.json();
            """
            let rawResult: Any?
            do {
                rawResult = try await self.webView.callAsyncJavaScript(
                    script,
                    arguments: [:],
                    in: nil,
                    contentWorld: .page
                )
            } catch {
                VernierLog.bridge.error("Coordinator status JS call failed: \(error.localizedDescription, privacy: .public)")
                return
            }
            guard let raw = rawResult as? [String: Any] else {
                return
            }
            if raw["_unavailable"] != nil {
                self.coordinatorMenuState = CoordinatorMenuState(lastSyncAt: Date())
            } else {
                self.updateCoordinatorState(from: raw)
            }
            self.appDelegate?.rebuildStatusBarMenu()
        }
    }

    func setCoordinatorMode(_ mode: CoordinatorModeKind) {
        guard mode != .off, activeDeskURL != nil, !isShowingBootScreen else { return }
        Task { @MainActor [weak self] in
            guard let self else { return }
            let script = """
            const res = await fetch('/api/coordinator/mode', {
              method: 'POST',
              credentials: 'same-origin',
              headers: { 'X-VRN-Desk': '1', 'Content-Type': 'application/json' },
              body: JSON.stringify({ mode })
            });
            if (!res.ok) return { _error: res.status };
            return await res.json();
            """
            let rawResult: Any?
            do {
                rawResult = try await self.webView.callAsyncJavaScript(
                    script,
                    arguments: ["mode": mode.rawValue],
                    in: nil,
                    contentWorld: .page
                )
            } catch {
                VernierLog.bridge.error("Coordinator setMode JS call failed: \(error.localizedDescription, privacy: .public)")
                rawResult = nil
            }
            guard let raw = rawResult as? [String: Any], raw["_error"] == nil else {
                self.appDelegate?.pushNotifyStatusToWeb(
                    toastMessage: VernierL10n.t("coordinator.toast.modeFailed"),
                    toastKind: "error",
                    source: self.notificationWindow
                )
                return
            }
            self.updateCoordinatorState(from: raw)
            self.appDelegate?.rebuildStatusBarMenu()
            self.appDelegate?.pushNotifyStatusToWeb(
                toastMessage: VernierL10n.t("coordinator.toast.modeChanged", args: ["mode": mode.displayTitle]),
                toastKind: "success",
                source: self.notificationWindow
            )
        }
    }

    func stopAllCoordinatorAgents() {
        guard activeDeskURL != nil, !isShowingBootScreen else { return }
        Task { @MainActor [weak self] in
            guard let self else { return }
            let script = """
            const res = await fetch('/api/coordinator/stop-all', {
              method: 'POST',
              credentials: 'same-origin',
              headers: { 'X-VRN-Desk': '1' }
            });
            if (!res.ok) return { _error: res.status };
            return await res.json();
            """
            let rawResult: Any?
            do {
                rawResult = try await self.webView.callAsyncJavaScript(
                    script,
                    arguments: [:],
                    in: nil,
                    contentWorld: .page
                )
            } catch {
                VernierLog.bridge.error("Coordinator stopAll JS call failed: \(error.localizedDescription, privacy: .public)")
                rawResult = nil
            }
            guard let raw = rawResult as? [String: Any], raw["_error"] == nil else {
                self.appDelegate?.pushNotifyStatusToWeb(
                    toastMessage: VernierL10n.t("coordinator.toast.stopFailed"),
                    toastKind: "error",
                    source: self.notificationWindow
                )
                return
            }
            self.updateCoordinatorState(from: raw)
            if self.coordinatorMenuState.activeCount == 0 {
                self.statusReportedActiveRunsCount = 0
            }
            self.appDelegate?.rebuildStatusBarMenu()
            self.appDelegate?.pushNotifyStatusToWeb(
                toastMessage: VernierL10n.t("coordinator.toast.stopped"),
                toastKind: "warning",
                source: self.notificationWindow
            )
        }
    }
}

import Foundation
@preconcurrency import UserNotifications

enum AgentNotification {
    static let categoryID = "vernier.task"
    static let result = "vernier.task.result"
    static let changes = "vernier.task.changes"
    static let remind = "vernier.task.remind"

    static func category(locale: String? = nil) -> UNNotificationCategory {
        let t = LiveAgentLabels.localized(locale)
        return UNNotificationCategory(identifier: categoryID, actions: [
            UNNotificationAction(identifier: result, title: t.result, options: .foreground),
            UNNotificationAction(identifier: changes, title: t.changes, options: .foreground),
            UNNotificationAction(identifier: remind, title: t.remind, options: []),
        ], intentIdentifiers: [], options: [])
    }

    static func reminder(_ request: UNNotificationRequest) -> UNNotificationRequest {
        // Preserve the scoped identifier so resolving a task cancels its reminder.
        UNNotificationRequest(
            identifier: request.identifier, content: request.content,
            trigger: UNTimeIntervalNotificationTrigger(timeInterval: 10 * 60, repeats: false)
        )
    }

    enum Action: Equatable {
        case open(String?)
        case showChanges(String)
        case snooze
    }

    static func action(_ identifier: String, code: String?) -> Action? {
        if identifier == UNNotificationDefaultActionIdentifier { return .open(code) }
        guard let code, LiveAgentCommand.isTask(code) else { return nil }
        switch identifier {
        case result: return .open(code)
        case changes: return .showChanges(code)
        case remind: return .snooze
        default: return nil
        }
    }
}

extension VernierAppDelegate {
    func handleAgentNotification(
        _ action: AgentNotification.Action,
        request: UNNotificationRequest,
        destination: NotificationWindow,
        center: UNUserNotificationCenter
    ) async {
        switch action {
        case .snooze:
            guard notificationsUserEnabled else { return }
            do {
                try await center.add(AgentNotification.reminder(request))
            } catch {
                VernierLog.notifications.error("Notification reminder failed: \(error.localizedDescription, privacy: .public)")
                pushNotifyStatusToWeb(toastMessage: error.localizedDescription, toastKind: "error", source: destination)
            }
        case .open(let code):
            windowRegistry.openNotification(in: destination, code: code, encodeJSJSON: encodeJSJSON)
        case .showChanges(let code):
            LiveAgentTarget(project: destination, command: "live:changes:\(code)").perform(in: windowRegistry)
        }
    }
}

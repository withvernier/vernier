import AppIntents
import AppKit

private enum AutomationIntentError: LocalizedError {
    case unavailable

    var errorDescription: String? { "Check the task number, project key and draft size in Vernier." }
}

@MainActor
private func openVernier(_ route: VernierRoute) throws {
    guard let url = route.url, let delegate = NSApp.delegate as? VernierAppDelegate else {
        throw AutomationIntentError.unavailable
    }
    delegate.application(NSApp, open: [url])
}

struct SearchVernierIntent: AppIntent {
    static let title: LocalizedStringResource = "Search Vernier"
    static let openAppWhenRun = true

    @Parameter(title: "Project key") var project: String?

    @MainActor
    func perform() async throws -> some IntentResult {
        try openVernier(VernierRoute(.search, project: project))
        return .result()
    }
}

struct OpenVernierTaskIntent: AppIntent {
    static let title: LocalizedStringResource = "Open Vernier Task"
    static let openAppWhenRun = true

    @Parameter(title: "Task number") var number: Int
    @Parameter(title: "Project key") var project: String?

    @MainActor
    func perform() async throws -> some IntentResult {
        try openVernier(VernierRoute(.task(number), project: project))
        return .result()
    }
}

struct DraftVernierTaskIntent: AppIntent {
    static let title: LocalizedStringResource = "Prepare Vernier Task Draft"
    static let openAppWhenRun = true

    @Parameter(title: "Title") var taskTitle: String
    @Parameter(title: "Body") var body: String?
    @Parameter(title: "Project key") var project: String?

    @MainActor
    func perform() async throws -> some IntentResult {
        guard let draft = VernierDraft(title: taskTitle, body: body ?? "") else {
            throw AutomationIntentError.unavailable
        }
        try openVernier(VernierRoute(.compose(draft), project: project))
        return .result()
    }
}

struct VernierShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(intent: SearchVernierIntent(), phrases: ["Search \(.applicationName)"],
                    shortTitle: "Search", systemImageName: "magnifyingglass")
        AppShortcut(intent: OpenVernierTaskIntent(), phrases: ["Open a task in \(.applicationName)"],
                    shortTitle: "Open Task", systemImageName: "link")
        AppShortcut(intent: DraftVernierTaskIntent(), phrases: ["Prepare a draft in \(.applicationName)"],
                    shortTitle: "Prepare Draft", systemImageName: "square.and.pencil")
    }
}

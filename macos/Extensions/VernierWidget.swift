import SwiftUI
import WidgetKit

private struct WidgetStrings {
    let active: String
    let pending: String
    let taskPrefix: String
    let desk: String
    let openProject: String
    let displayName: String
    let description: String

    func taskTitle(_ id: Int) -> String {
        "\(taskPrefix) #\(id)"
    }

    static func normalizeLocale(_ raw: String) -> String? {
        let trimmed = raw
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: "_", with: "-")
            .lowercased()
        let parts = trimmed.split(separator: "-").map(String.init)
        guard let lang = parts.first else { return nil }
        switch lang {
        case "en": return "en"
        case "ru": return "ru"
        case "zh":
            if parts.contains("hant") || parts.contains("tw") || parts.contains("hk") || parts.contains("mo") {
                return nil
            }
            return "zh-CN"
        case "ja": return "ja"
        case "de": return "de"
        case "es": return "es"
        case "fr": return "fr"
        case "ko": return "ko"
        case "pt": return "pt-BR"
        default: return nil
        }
    }

    static func current(preferredLanguages: [String] = Locale.preferredLanguages) -> Self {
        for candidate in preferredLanguages {
            if let resolved = normalizeLocale(candidate) {
                return localized(for: resolved)
            }
        }
        return localized(for: "en")
    }

    static func forLocale(_ locale: Locale) -> Self {
        let resolved = normalizeLocale(locale.identifier) ?? "en"
        return localized(for: resolved)
    }

    static func localized(for locale: String) -> Self {
        switch locale {
        case "ru":
            return Self(
                active: "В работе", pending: "Ожидают", taskPrefix: "Задача", desk: "Стол",
                openProject: "Откройте проект в Vernier", displayName: "Vernier — Стол",
                description: "Активные запуски и ожидающие решения"
            )
        case "zh-CN":
            return Self(
                active: "进行中", pending: "待处理", taskPrefix: "任务", desk: "工作台",
                openProject: "在 Vernier 中打开项目", displayName: "Vernier 工作台",
                description: "活跃运行与待处理决策"
            )
        case "ja":
            return Self(
                active: "実行中", pending: "保留中", taskPrefix: "タスク", desk: "デスク",
                openProject: "Vernier でプロジェクトを開く", displayName: "Vernier デスク",
                description: "実行中のタスクと保留中の判断"
            )
        case "de":
            return Self(
                active: "Aktiv", pending: "Ausstehend", taskPrefix: "Aufgabe", desk: "Desk",
                openProject: "Öffne ein Projekt in Vernier", displayName: "Vernier Desk",
                description: "Aktive Läufe und ausstehende Entscheidungen"
            )
        case "es":
            return Self(
                active: "Activas", pending: "Pendientes", taskPrefix: "Tarea", desk: "Mesa",
                openProject: "Abre un proyecto en Vernier", displayName: "Vernier Mesa",
                description: "Ejecuciones activas y decisiones pendientes"
            )
        case "fr":
            return Self(
                active: "En cours", pending: "En attente", taskPrefix: "Tâche", desk: "Bureau",
                openProject: "Ouvrez un projet dans Vernier", displayName: "Vernier Bureau",
                description: "Exécutions actives et décisions en attente"
            )
        case "ko":
            return Self(
                active: "진행 중", pending: "대기 중", taskPrefix: "작업", desk: "데스크",
                openProject: "Vernier에서 프로젝트 열기", displayName: "Vernier 데스크",
                description: "실행 중인 작업과 대기 중인 결정"
            )
        case "pt-BR":
            return Self(
                active: "Ativas", pending: "Pendentes", taskPrefix: "Tarefa", desk: "Bancada",
                openProject: "Abra um projeto no Vernier", displayName: "Vernier Bancada",
                description: "Execuções ativas e decisões pendentes"
            )
        default:
            return Self(
                active: "Active", pending: "Pending", taskPrefix: "Task", desk: "Desk",
                openProject: "Open a project in Vernier", displayName: "Vernier Desk",
                description: "Active runs and pending decisions"
            )
        }
    }
}

private struct DeskEntry: TimelineEntry {
    let date = Date()
    let snapshot: VernierSnapshot?
}

private struct DeskProvider: TimelineProvider {
    func placeholder(in context: Context) -> DeskEntry {
        DeskEntry(snapshot: VernierSnapshot(active: 3, pending: 2, project: String(repeating: "0", count: 64), task: 123))
    }

    func getSnapshot(in context: Context, completion: @escaping (DeskEntry) -> Void) {
        completion(context.isPreview ? placeholder(in: context) : DeskEntry(snapshot: VernierGroup.current()?.snapshot()))
    }

    func getTimeline(in context: Context, completion: @escaping (Timeline<DeskEntry>) -> Void) {
        let entry = DeskEntry(snapshot: VernierGroup.current()?.snapshot())
        completion(Timeline(entries: [entry], policy: .after(entry.date.addingTimeInterval(1800))))
    }
}

private struct DeskView: View {
    let entry: DeskEntry
    @Environment(\.locale) private var locale

    var body: some View {
        let strings = WidgetStrings.forLocale(locale)
        VStack(alignment: .leading, spacing: 6) {
            Label("Vernier", systemImage: "square.stack.3d.up.fill")
                .font(.headline)
            Spacer(minLength: 0)
            if let value = entry.snapshot {
                HStack {
                    metric(strings.active, value.active, .teal)
                    Spacer(minLength: 6)
                    metric(strings.pending, value.pending, .orange)
                }
                Spacer(minLength: 0)
                HStack {
                    Text(value.task > 0 ? strings.taskTitle(value.task) : strings.desk)
                    Spacer()
                    Image(systemName: "arrow.up.right")
                }.font(.caption.bold())
            } else {
                Text(strings.openProject).font(.caption).lineLimit(3)
            }
        }
        .lineLimit(1)
        .minimumScaleFactor(0.65)
        .widgetURL(entry.snapshot?.destination)
        .containerBackground(.background, for: .widget)
    }

    private func metric(_ label: String, _ count: Int, _ color: Color) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(count, format: .number).font(.title.bold()).foregroundStyle(color)
            Text(label).font(.caption2).foregroundStyle(.secondary)
        }
    }
}

@main
struct VernierWidget: Widget {
    var body: some WidgetConfiguration {
        let strings = WidgetStrings.current()
        return StaticConfiguration(kind: VernierSnapshot.kind, provider: DeskProvider()) { entry in
            DeskView(entry: entry)
        }
        .configurationDisplayName(strings.displayName)
        .description(strings.description)
        .supportedFamilies([.systemSmall, .systemMedium])
    }
}

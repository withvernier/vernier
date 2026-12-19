import SwiftUI
import WidgetKit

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
        let ru = locale.language.languageCode == "ru"
        VStack(alignment: .leading, spacing: 6) {
            Label("Vernier", systemImage: "square.stack.3d.up.fill")
                .font(.headline)
            Spacer(minLength: 0)
            if let value = entry.snapshot {
                HStack {
                    metric(ru ? "В работе" : "Active", value.active, .teal)
                    Spacer(minLength: 6)
                    metric(ru ? "Ожидают" : "Pending", value.pending, .orange)
                }
                Spacer(minLength: 0)
                HStack {
                    Text(value.task > 0 ? (ru ? "Задача #\(value.task)" : "Task #\(value.task)") : "Desk")
                    Spacer()
                    Image(systemName: "arrow.up.right")
                }.font(.caption.bold())
            } else {
                Text(ru ? "Откройте проект в Vernier" : "Open a project in Vernier").font(.caption).lineLimit(3)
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
        StaticConfiguration(kind: VernierSnapshot.kind, provider: DeskProvider()) { entry in
            DeskView(entry: entry)
        }
        .configurationDisplayName("Vernier Desk")
        .description("Active runs and pending decisions")
        .supportedFamilies([.systemSmall, .systemMedium])
    }
}

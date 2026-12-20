import Foundation
import OSLog

enum VernierLog {
    nonisolated static let subsystem = Bundle.main.bundleIdentifier ?? "dev.vernier.desk"

    nonisolated static let app = Logger(subsystem: subsystem, category: "app")
    nonisolated static let process = Logger(subsystem: subsystem, category: "process")
    nonisolated static let bridge = Logger(subsystem: subsystem, category: "bridge")
    nonisolated static let notifications = Logger(subsystem: subsystem, category: "notifications")
    nonisolated static let window = Logger(subsystem: subsystem, category: "window")
    nonisolated static let extensions = Logger(subsystem: subsystem, category: "extensions")
}

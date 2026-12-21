import AppKit

enum MeetingCaptureSource {
    case microphone
    case line
}

final class MeetingRecorderWindow: NSPanel {
    var dismiss: (() -> Void)?
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
    override func cancelOperation(_ sender: Any?) { dismiss?() }
}

@MainActor
final class VernierFloatingRecorder: NSObject {
    let panel = MeetingRecorderWindow(
        contentRect: NSRect(x: 0, y: 0, width: 254, height: 58),
        styleMask: [.borderless, .nonactivatingPanel],
        backing: .buffered,
        defer: false
    )
    private let changeRecording: (MeetingCaptureSource) -> Void
    private var mode: MeetingCaptureSource = .microphone
    private var recording = false
    private var busy = false
    let record = NSButton()
    let source = NSButton()

    init(changeRecording: @escaping (MeetingCaptureSource) -> Void) {
        self.changeRecording = changeRecording
        super.init()
        panel.isReleasedWhenClosed = false
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.level = .floating
        panel.isFloatingPanel = true
        panel.hasShadow = true
        panel.hidesOnDeactivate = false
        panel.isMovableByWindowBackground = true
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .transient, .ignoresCycle]
        panel.title = VernierMeetingRecorder.title()
        syncAppearance()
        let backdrop = SearchBackdrop()
        panel.contentView = backdrop
        for button in [record, source] {
            button.target = self
            button.bezelStyle = .rounded
            button.imagePosition = .imageLeading
            button.font = .systemFont(ofSize: 13, weight: .medium)
            button.controlSize = .large
        }
        record.action = #selector(toggleRecording)
        source.action = #selector(toggleSource)
        let controls = NSStackView(views: [record, source])
        controls.distribution = .fillEqually
        controls.spacing = 8
        controls.translatesAutoresizingMaskIntoConstraints = false
        backdrop.addSubview(controls)
        NSLayoutConstraint.activate([
            controls.leadingAnchor.constraint(equalTo: backdrop.leadingAnchor, constant: 12),
            controls.trailingAnchor.constraint(equalTo: backdrop.trailingAnchor, constant: -12),
            controls.centerYAnchor.constraint(equalTo: backdrop.centerYAnchor),
        ])
        panel.dismiss = { [weak self] in
            guard let self, !self.recording else { return }
            self.panel.orderOut(nil)
        }
        panel.initialFirstResponder = record
        panel.center()
        refresh(recording: false, busy: false)
    }

    func present() {
        syncAppearance()
        panel.title = VernierMeetingRecorder.title()
        refresh(recording: recording, busy: busy)
        panel.makeKeyAndOrderFront(nil)
    }

    func refresh(recording: Bool, busy: Bool) {
        self.recording = recording
        self.busy = busy
        record.title = recording
            ? VernierMeetingRecorder.localized("Стоп", "Stop")
            : VernierMeetingRecorder.localized("Запись", "Record")
        record.image = NSImage(systemSymbolName: recording ? "stop.fill" : "record.circle", accessibilityDescription: nil)
        record.contentTintColor = recording ? .systemRed : .labelColor
        record.isEnabled = recording || !busy
        let microphone = mode == .microphone
        source.title = microphone
            ? VernierMeetingRecorder.localized("Микрофон", "Microphone")
            : VernierMeetingRecorder.localized("Звук Mac", "Line")
        source.image = NSImage(systemSymbolName: microphone ? "mic" : "speaker.wave.2", accessibilityDescription: nil)
        source.toolTip = microphone
            ? VernierMeetingRecorder.localized("Переключить на звук Mac", "Switch to Mac audio")
            : VernierMeetingRecorder.localized("Переключить на микрофон", "Switch to microphone")
        if #available(macOS 14.2, *) {
            source.isEnabled = !recording && !busy
        } else {
            source.isEnabled = false
            source.toolTip = VernierMeetingRecorder.localized(
                "Для записи звука Mac нужна macOS 14.2 или новее",
                "Line recording requires macOS 14.2 or later"
            )
        }
    }

    private func syncAppearance() {
        if let dark = VernierSettingsStore.shared.lastThemeDark {
            panel.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        }
    }

    @objc private func toggleSource() {
        guard source.isEnabled else { return }
        mode = mode == .microphone ? .line : .microphone
        refresh(recording: recording, busy: busy)
    }

    @objc private func toggleRecording() { changeRecording(mode) }
}

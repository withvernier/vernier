import AppKit
import AudioToolbox
import CoreAudio
@preconcurrency import AVFoundation
import UniformTypeIdentifiers
import WebKit

@MainActor
final class VernierMeetingRecorder: NSWindowController, NSWindowDelegate, WKNavigationDelegate, AVAudioRecorderDelegate {
    private static let runnerKey = "vrn.desktop.meetingRunner"
    private let fileManager = FileManager.default
    private let storage: URL
    private let web: WKWebView = {
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        return WKWebView(frame: .zero, configuration: configuration)
    }()
    private let status = NSTextField(labelWithString: "")
    private let speakerCount = NSTextField(string: "")
    private lazy var importButton = NSButton(title: Self.localized("Открыть аудио…", "Open Audio…"), target: self, action: #selector(selectAudio))
    private lazy var retryButton = NSButton(title: Self.localized("Расшифровать снова", "Transcribe Again"), target: self, action: #selector(retry))
    private lazy var settingsButton = NSButton(title: Self.localized("Обработчик…", "Transcription Tool…"), target: self, action: #selector(selectRunner))
    private lazy var revealButton = NSButton(title: Self.localized("Показать файлы", "Show Files"), target: self, action: #selector(revealFiles))
    private lazy var floating = VernierFloatingRecorder { [weak self] source in
        guard let self else { return }
        if isRecording { stopRecording() } else { startRecording(source) }
    }
    private var stopLine: (() throws -> Void)?
    private var recorder: AVAudioRecorder?
    private var recorderURL: URL?
    private var authorizationPending = false
    private var importing = false
    private var process: Process?
    private var input: URL?
    private var session: URL?
    private var reportURL: URL?
    private var runner: URL?
    typealias SignalDelivery = (URL, String) async -> Bool
    var signalDestination: (() -> SignalDelivery?)?
    private var deliverSignal: SignalDelivery?

    static func title(locale: String? = nil) -> String {
        localized("Запись разговора", "Record a Conversation", locale: locale)
    }

    nonisolated static func localized(_ russian: String, _ english: String, locale: String? = nil) -> String {
        (locale ?? VernierL10n.currentLocale()) == "ru" ? russian : english
    }

    init(storage: URL = URL.applicationSupportDirectory.appendingPathComponent("Vernier/Meetings", isDirectory: true),
         runner: URL? = nil) {
        self.storage = storage
        self.runner = runner ?? UserDefaults.standard.string(forKey: Self.runnerKey)
            .map { URL(fileURLWithPath: $0) }
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 850, height: 660),
            styleMask: [.titled, .closable, .resizable, .miniaturizable], backing: .buffered, defer: false
        )
        super.init(window: window)
        window.title = Self.title()
        window.minSize = NSSize(width: 720, height: 380)
        window.isReleasedWhenClosed = false
        window.delegate = self
        window.center()
        web.navigationDelegate = self
        web.isHidden = true
        buildContent(in: window)
        status.stringValue = Self.localized("Запишите разговор или откройте аудиофайл.", "Record a conversation or open an audio file.")
        updateControls()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    private func buildContent(in window: NSWindow) {
        let content = NSView()
        window.contentView = content
        speakerCount.placeholderString = Self.localized("Авто", "Auto")
        speakerCount.setAccessibilityLabel(Self.localized("Число говорящих", "Number of Speakers"))
        speakerCount.widthAnchor.constraint(equalToConstant: 55).isActive = true
        let primary = NSStackView(views: [importButton, retryButton, revealButton])
        primary.spacing = 8
        let settings = NSStackView(views: [
            NSTextField(labelWithString: Self.localized("Число говорящих", "Number of Speakers")), speakerCount, settingsButton,
        ])
        settings.spacing = 8
        status.lineBreakMode = .byTruncatingTail
        status.setAccessibilityRole(.staticText)
        primary.translatesAutoresizingMaskIntoConstraints = false
        settings.translatesAutoresizingMaskIntoConstraints = false
        status.translatesAutoresizingMaskIntoConstraints = false
        web.translatesAutoresizingMaskIntoConstraints = false
        for view in [primary, settings, status, web] as [NSView] { content.addSubview(view) }
        NSLayoutConstraint.activate([
            primary.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 16),
            primary.topAnchor.constraint(equalTo: content.topAnchor, constant: 14),
            settings.leadingAnchor.constraint(equalTo: primary.leadingAnchor),
            settings.topAnchor.constraint(equalTo: primary.bottomAnchor, constant: 7),
            status.leadingAnchor.constraint(equalTo: primary.leadingAnchor),
            status.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -16),
            status.topAnchor.constraint(equalTo: settings.bottomAnchor, constant: 8),
            web.topAnchor.constraint(equalTo: status.bottomAnchor, constant: 12),
            web.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            web.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            web.bottomAnchor.constraint(equalTo: content.bottomAnchor),
        ])
    }

    private var isRecording: Bool { recorder != nil || stopLine != nil }
    private var idle: Bool { process == nil && !isRecording && !authorizationPending && !importing }

    func showFloatingRecorder() { floating.present() }

    func showAudioImporter() {
        showWindow(nil)
        selectAudio()
    }

    private func updateControls() {
        floating.refresh(recording: isRecording, busy: !idle && !isRecording)
        importButton.isEnabled = idle
        retryButton.isEnabled = idle && input != nil
        speakerCount.isEnabled = idle
        settingsButton.isEnabled = idle
        revealButton.isEnabled = session != nil
    }

    private func startRecording(_ source: MeetingCaptureSource) {
        guard idle else { return }
        if source == .line {
            beginLineRecording()
            return
        }
        authorizationPending = true
        updateControls()
        Task { @MainActor in
            let allowed = await AVCaptureDevice.requestAccess(for: .audio)
            authorizationPending = false
            guard allowed else {
                status.stringValue = Self.localized("Разрешите Vernier доступ к микрофону в настройках macOS.", "Allow Vernier to use the microphone in System Settings.")
                showWindow(nil)
                updateControls()
                return
            }
            beginRecording()
        }
    }

    private func beginRecording() {
        do {
            let directory = try makeSession()
            let url = directory.appendingPathComponent("Источник.m4a")
            let audio = try AVAudioRecorder(url: url, settings: [
                AVFormatIDKey: Int(kAudioFormatMPEG4AAC),
                AVSampleRateKey: 44_100,
                AVNumberOfChannelsKey: 1,
                AVEncoderBitRateKey: 96_000,
            ])
            audio.delegate = self
            guard audio.record() else { throw MeetingRecorderError.recordingFailed }
            recorder = audio
            recorderURL = url
            session = directory
            input = nil
            status.stringValue = Self.localized("Идёт запись с микрофона.", "Recording from the microphone.")
        } catch {
            showWindow(nil)
            status.stringValue = error.localizedDescription
        }
        updateControls()
    }

    private func beginLineRecording() {
        guard #available(macOS 14.2, *) else { return }
        do {
            let directory = try makeSession()
            let url = directory.appendingPathComponent("Источник.caf")
            let line = try MeetingLineCapture(fileURL: url)
            stopLine = { try line.stop() }
            recorderURL = url
            session = directory
            input = nil
        } catch {
            showWindow(nil)
            status.stringValue = error.localizedDescription
        }
        updateControls()
    }

    private func stopRecording() {
        guard let url = recorderURL, let session else { return }
        let microphone = recorder
        let line = stopLine
        recorder = nil
        stopLine = nil
        recorderURL = nil
        microphone?.stop()
        input = url
        showWindow(nil)
        do {
            try line?()
            runAnalysis(audio: url, in: session)
        } catch {
            status.stringValue = error.localizedDescription
            updateControls()
        }
    }

    func finishOnTermination() {
        recorder?.delegate = nil
        recorder?.stop()
        try? stopLine?()
    }

    nonisolated func audioRecorderDidFinishRecording(_ recorder: AVAudioRecorder, successfully flag: Bool) {
        let identifier = ObjectIdentifier(recorder)
        Task { @MainActor [weak self] in
            guard let self, let active = self.recorder, ObjectIdentifier(active) == identifier else { return }
            self.recorder = nil
            self.input = self.recorderURL
            self.recorderURL = nil
            self.status.stringValue = Self.localized(
                "Запись завершилась. Доступную часть можно расшифровать.",
                "Recording ended. You can transcribe the audio that was saved."
            )
            self.updateControls()
        }
    }

    @objc private func selectAudio() {
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.audio, .movie]
        panel.allowsMultipleSelection = false
        guard let window else { return }
        panel.beginSheetModal(for: window) { [weak self] response in
            guard response == .OK, let url = panel.url else { return }
            self?.importAudio(url)
        }
    }

    func importAudio(_ source: URL) {
        guard idle else { return }
        importing = true
        status.stringValue = Self.localized("Копирую аудио…", "Copying audio…")
        updateControls()
        Task { @MainActor in
            do {
                let session = try makeSession()
                let input = session.appendingPathComponent("Источник").appendingPathExtension(source.pathExtension)
                try await Task.detached(priority: .userInitiated) {
                    try FileManager.default.copyItem(at: source, to: input)
                }.value
                self.session = session
                self.input = input
                importing = false
                runAnalysis(audio: input, in: session)
            } catch {
                importing = false
                status.stringValue = error.localizedDescription
                updateControls()
            }
        }
    }

    @objc private func retry() {
        guard idle, let input, let session else { return }
        runAnalysis(audio: input, in: session)
    }

    private func runAnalysis(audio: URL, in directory: URL) {
        let count = speakerCount.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        if !count.isEmpty && (Int(count) ?? 0) <= 0 {
            status.stringValue = Self.localized("Введите число говорящих или оставьте поле пустым.", "Enter the number of speakers or leave the field blank.")
            updateControls()
            return
        }
        guard let runner, fileManager.isExecutableFile(atPath: runner.path) else {
            status.stringValue = Self.localized("Выберите локальный run-gigaam.sh через кнопку «Обработчик».", "Choose the local run-gigaam.sh script with Transcription Tool.")
            updateControls()
            return
        }
        let task = Process()
        let name = UUID().uuidString
        let output = directory.appendingPathComponent(name, isDirectory: true)
        let log = directory.appendingPathComponent("\(name).log")
        do {
            guard fileManager.createFile(atPath: log.path, contents: nil) else {
                throw MeetingRecorderError.logFailed
            }
            let destination = try FileHandle(forWritingTo: log)
            defer { try? destination.close() }
            task.executableURL = runner
            task.arguments = [audio.path, output.path]
            var environment = ProcessInfo.processInfo.environment
            let existingPath = environment["PATH"] ?? ""
            environment["PATH"] = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:\(existingPath)"
            environment["VBX_SPEAKERS"] = Int(count).map(String.init)
            task.environment = environment
            task.standardOutput = destination
            task.standardError = destination
            task.terminationHandler = { [weak self] closed in
                let succeeded = closed.terminationReason == .exit && closed.terminationStatus == 0
                Task { @MainActor in self?.analysisFinished(succeeded: succeeded, output: output, log: log) }
            }
            try task.run()
            process = task
            status.stringValue = Self.localized("GigaAM и VBx обрабатывают запись.", "GigaAM and VBx are processing the recording.")
        } catch {
            status.stringValue = error.localizedDescription
        }
        updateControls()
    }

    private func analysisFinished(succeeded: Bool, output: URL, log: URL) {
        process = nil
        let report = output.appendingPathComponent("transcript-vbx-gigaam.html")
        guard succeeded && fileManager.isReadableFile(atPath: report.path) else {
            status.stringValue = Self.localized("Расшифровка не завершилась. Запись и журнал сохранены: \(log.lastPathComponent)", "Transcription failed. The recording and log were saved: \(log.lastPathComponent)")
            updateControls()
            return
        }
        reportURL = report
        web.isHidden = false
        web.loadFileURL(report, allowingReadAccessTo: output)
        if let deliverSignal {
            let transcript = output.appendingPathComponent("transcript-vbx-gigaam.md")
            let id = output.deletingLastPathComponent().lastPathComponent
            Task { @MainActor [weak self] in
                let sent = await deliverSignal(transcript, id)
                guard let self, self.reportURL == report else { return }
                self.status.stringValue = sent
                    ? Self.localized("Текст передан во «Внешние сигналы».", "Transcript sent to External Signals.")
                    : Self.localized("Текст сохранён. Не удалось передать внешний сигнал.", "Transcript saved. Could not send the external signal.")
            }
        }
        status.stringValue = Self.localized("Расшифровка готова. Нажмите на таймкод, чтобы прослушать реплику.", "Transcription is ready. Click a timestamp to play the audio.")
        updateControls()
    }

    @objc private func selectRunner() {
        let panel = NSOpenPanel()
        panel.message = Self.localized("Выберите исполняемый файл run-gigaam.sh локального обработчика.", "Choose the executable run-gigaam.sh script for local transcription.")
        panel.allowedContentTypes = [.shellScript]
        panel.directoryURL = runner?.deletingLastPathComponent()
        guard let window else { return }
        panel.beginSheetModal(for: window) { [weak self] response in
            guard response == .OK, let url = panel.url, let self else { return }
            guard url.lastPathComponent == "run-gigaam.sh", self.fileManager.isExecutableFile(atPath: url.path) else {
                self.status.stringValue = Self.localized("Нужен исполняемый файл run-gigaam.sh.", "Choose an executable run-gigaam.sh file.")
                return
            }
            self.runner = url
            UserDefaults.standard.set(url.path, forKey: Self.runnerKey)
            self.status.stringValue = Self.localized("Локальный обработчик подключён.", "The local transcription tool is ready.")
        }
    }

    @objc private func revealFiles() {
        guard let session else { return }
        NSWorkspace.shared.activateFileViewerSelecting([reportURL ?? session])
    }

    private func makeSession() throws -> URL {
        let directory = storage.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try fileManager.createDirectory(at: storage, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        try fileManager.createDirectory(at: directory, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
        reportURL = nil
        deliverSignal = signalDestination?()
        web.isHidden = true
        return directory
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if isRecording || authorizationPending {
            status.stringValue = Self.localized("Остановите запись перед закрытием окна.", "Stop recording before closing this window.")
            return false
        }
        return true
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping @MainActor @Sendable (WKNavigationActionPolicy) -> Void) {
        let url = navigationAction.request.url
        decisionHandler(url != nil && url == reportURL ? .allow : .cancel)
    }
}

@available(macOS 14.2, *)
final class MeetingLineCapture {
    private var tap = AudioObjectID(kAudioObjectUnknown)
    private var device = AudioObjectID(kAudioObjectUnknown)
    private var callback: AudioDeviceIOProcID?
    private var file: ExtAudioFileRef?
    private var writingError: OSStatus = noErr
    private var receivedSignal = false
    private var bytesPerFrame: UInt32 = 0
    private var running = false

    init(fileURL: URL) throws {
        let description = CATapDescription(monoGlobalTapButExcludeProcesses: [])
        description.name = "Vernier Line"
        description.isPrivate = true
        description.muteBehavior = .unmuted

        do {
            try Self.check(AudioHardwareCreateProcessTap(description, &tap))
            var address = AudioObjectPropertyAddress(
                mSelector: kAudioTapPropertyFormat, mScope: kAudioObjectPropertyScopeGlobal,
                mElement: kAudioObjectPropertyElementMain
            )
            var stream = AudioStreamBasicDescription()
            var size = UInt32(MemoryLayout.size(ofValue: stream))
            try Self.check(AudioObjectGetPropertyData(tap, &address, 0, nil, &size, &stream))
            guard stream.mSampleRate > 0, stream.mChannelsPerFrame == 1, stream.mBytesPerFrame > 0 else {
                throw MeetingRecorderError.lineFormat
            }
            bytesPerFrame = stream.mBytesPerFrame
            try openFile(fileURL, stream: stream)

            let subTap: [String: Any] = [kAudioSubTapUIDKey: description.uuid.uuidString, kAudioSubTapDriftCompensationKey: true]
            let properties: [String: Any] = [
                kAudioAggregateDeviceNameKey: "Vernier Line", kAudioAggregateDeviceUIDKey: UUID().uuidString,
                kAudioAggregateDeviceIsPrivateKey: true,
                kAudioAggregateDeviceTapListKey: [subTap],
            ]
            try Self.check(AudioHardwareCreateAggregateDevice(properties as CFDictionary, &device))
            try Self.check(AudioDeviceCreateIOProcID(device, { _, _, input, _, _, _, data in
                guard let data else { return noErr }
                return Unmanaged<MeetingLineCapture>.fromOpaque(data).takeUnretainedValue().write(input)
            }, Unmanaged.passUnretained(self).toOpaque(), &callback))
            try Self.check(AudioDeviceStart(device, callback))
            running = true
        } catch {
            _ = close()
            throw error
        }
    }

    deinit { _ = close() }

    private func openFile(_ url: URL, stream: AudioStreamBasicDescription) throws {
        var pcm = AudioStreamBasicDescription(
            mSampleRate: stream.mSampleRate, mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
            mBytesPerPacket: 4, mFramesPerPacket: 1, mBytesPerFrame: 4,
            mChannelsPerFrame: 1, mBitsPerChannel: 32, mReserved: 0
        )
        try Self.check(ExtAudioFileCreateWithURL(url as CFURL, kAudioFileCAFType, &pcm, nil, 0, &file))
        guard let file else { throw MeetingRecorderError.lineFormat }
        var input = stream
        try Self.check(ExtAudioFileSetProperty(file, kExtAudioFileProperty_ClientDataFormat,
                                             UInt32(MemoryLayout.size(ofValue: input)), &input))
        try Self.check(ExtAudioFileWriteAsync(file, 0, nil))
    }

    // Only the Core Audio callback touches these counters until AudioDeviceStop returns.
    private func write(_ input: UnsafePointer<AudioBufferList>) -> OSStatus {
        guard writingError == noErr, let file, input.pointee.mNumberBuffers == 1,
              let data = input.pointee.mBuffers.mData else { return noErr }
        let frames = input.pointee.mBuffers.mDataByteSize / bytesPerFrame
        guard frames > 0 else { return noErr }
        writingError = ExtAudioFileWriteAsync(file, frames, input)
        if !receivedSignal {
            receivedSignal = UnsafeRawBufferPointer(start: data, count: Int(input.pointee.mBuffers.mDataByteSize))
                .contains { $0 != 0 }
        }
        return noErr
    }

    func stop() throws {
        try Self.check(close())
        guard receivedSignal else { throw MeetingRecorderError.emptyLine }
    }

    private func close() -> OSStatus {
        if let callback {
            if running { AudioDeviceStop(device, callback) }
            AudioDeviceDestroyIOProcID(device, callback)
            self.callback = nil
        }
        running = false
        if device != kAudioObjectUnknown {
            AudioHardwareDestroyAggregateDevice(device)
            device = AudioObjectID(kAudioObjectUnknown)
        }
        if tap != kAudioObjectUnknown {
            AudioHardwareDestroyProcessTap(tap)
            tap = AudioObjectID(kAudioObjectUnknown)
        }
        if let file {
            let result = ExtAudioFileDispose(file)
            if writingError == noErr { writingError = result }
            self.file = nil
        }
        return writingError
    }

    private static func check(_ code: OSStatus) throws {
        if code != noErr { throw NSError(domain: NSOSStatusErrorDomain, code: Int(code)) }
    }
}

fileprivate enum MeetingCaptureSource { case microphone, line }

final class MeetingRecorderWindow: NSPanel {
    var dismiss: (() -> Void)?
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
    override func cancelOperation(_ sender: Any?) { dismiss?() }
}

@MainActor
final class VernierFloatingRecorder: NSObject {
    let panel = MeetingRecorderWindow(contentRect: NSRect(x: 0, y: 0, width: 254, height: 58),
                                styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
    private let changeRecording: (MeetingCaptureSource) -> Void
    private var mode: MeetingCaptureSource = .microphone
    private var recording = false
    private var busy = false
    let record = NSButton()
    let source = NSButton()

    fileprivate init(changeRecording: @escaping (MeetingCaptureSource) -> Void) {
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

    func present() { panel.makeKeyAndOrderFront(nil) }

    func refresh(recording: Bool, busy: Bool) {
        self.recording = recording
        self.busy = busy
        record.title = recording ? VernierMeetingRecorder.localized("Стоп", "Stop")
                                 : VernierMeetingRecorder.localized("Запись", "Record")
        record.image = NSImage(systemSymbolName: recording ? "stop.fill" : "record.circle", accessibilityDescription: nil)
        record.contentTintColor = recording ? .systemRed : .labelColor
        record.isEnabled = recording || !busy
        let microphone = mode == .microphone
        source.title = microphone ? VernierMeetingRecorder.localized("Микрофон", "Microphone")
                                  : VernierMeetingRecorder.localized("Линия", "Line")
        source.image = NSImage(systemSymbolName: microphone ? "mic" : "speaker.wave.2", accessibilityDescription: nil)
        source.toolTip = microphone ? VernierMeetingRecorder.localized("Переключить на звук Mac", "Switch to Mac audio")
                                    : VernierMeetingRecorder.localized("Переключить на микрофон", "Switch to microphone")
        if #available(macOS 14.2, *) { source.isEnabled = !recording && !busy }
        else {
            source.isEnabled = false
            source.toolTip = VernierMeetingRecorder.localized("Для линии нужна macOS 14.2 или новее", "Line recording requires macOS 14.2 or later")
        }
    }

    @objc private func toggleSource() {
        guard source.isEnabled else { return }
        mode = mode == .microphone ? .line : .microphone
        refresh(recording: recording, busy: busy)
    }

    @objc private func toggleRecording() { changeRecording(mode) }
}

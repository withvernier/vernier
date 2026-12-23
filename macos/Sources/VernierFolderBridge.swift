import AppKit
import WebKit

@MainActor
final class VernierFolderBridge: NSObject, WKScriptMessageHandler {
    nonisolated static let pickerMessageName = "vernierFolderPicker"

    enum Source: String {
        case picker
        case drop
    }

    struct Folder {
        let path: String
        let name: String

        init?(_ url: URL) {
            let host = url.host ?? ""
            let inputPath = url.path
            guard url.isFileURL, host.isEmpty || host.lowercased() == "localhost",
                  inputPath.hasPrefix("/"), !inputPath.contains("\0"),
                  let resolvedPath = realpath(inputPath, nil) else {
                return nil
            }
            defer { free(resolvedPath) }
            var isDirectory: ObjCBool = false
            guard let canonicalPath = String(validatingCString: resolvedPath),
                  FileManager.default.fileExists(atPath: canonicalPath, isDirectory: &isDirectory),
                  isDirectory.boolValue else {
                return nil
            }
            path = canonicalPath
            name = URL(fileURLWithPath: canonicalPath, isDirectory: true).lastPathComponent
        }

        func eventScript(source: Source) -> String? {
            guard let detail = VernierAppDelegate.encodeJSJSON([
                "path": path, "name": name, "source": source.rawValue,
            ]) else { return nil }
            return "window.dispatchEvent(new CustomEvent('vernier:folder-drop', { detail: \(detail) }));"
        }
    }

    private weak var controller: VernierProjectWindowController?

    init(controller: VernierProjectWindowController) {
        self.controller = controller
    }

    private var destinationOrigin: String? {
        guard let controller, !controller.didClose, !controller.isRemote else { return nil }
        return controller.automationOrigin
    }

    var canReceiveFolders: Bool { destinationOrigin != nil }

    func userContentController(
        _ userContentController: WKUserContentController,
        didReceive message: WKScriptMessage
    ) {
        guard message.name == Self.pickerMessageName, let controller,
              controller.isTrustedLocalLoopbackOrigin(message.frameInfo),
              let origin = destinationOrigin, controller.window.attachedSheet == nil else { return }

        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.beginSheetModal(for: controller.window) { [weak self] response in
            guard response == .OK, let self, self.destinationOrigin == origin,
                  let url = panel.url, let folder = Folder(url) else { return }
            _ = self.dispatch([folder], source: .picker)
        }
    }

    func dispatch(_ folders: [Folder], source: Source) -> Bool {
        guard !folders.isEmpty, let controller, let origin = destinationOrigin,
              let encodedOrigin = VernierAppDelegate.encodeJSJSON(origin) else { return false }
        let scripts = folders.compactMap { $0.eventScript(source: source) }
        guard scripts.count == folders.count else { return false }

        // Navigation can occur between scheduling evaluation and running it in the page.
        let events = scripts.joined(separator: "\n")
        controller.webView.evaluateJavaScript("""
        if (window.location.origin === new URL(\(encodedOrigin)).origin) {
            \(events)
        }
        """, completionHandler: nil)
        return true
    }
}

@MainActor
final class VernierFolderWebView: WKWebView {
    weak var folderBridge: VernierFolderBridge?
    private var isFolderDrag = false

    override func draggingEntered(_ sender: any NSDraggingInfo) -> NSDragOperation {
        isFolderDrag = folderBridge?.canReceiveFolders == true && !folders(in: sender).isEmpty
        return isFolderDrag ? folderDragOperation(sender) : super.draggingEntered(sender)
    }

    override func draggingUpdated(_ sender: any NSDraggingInfo) -> NSDragOperation {
        isFolderDrag ? folderDragOperation(sender) : super.draggingUpdated(sender)
    }

    override func draggingExited(_ sender: (any NSDraggingInfo)?) {
        defer { isFolderDrag = false }
        if !isFolderDrag { super.draggingExited(sender) }
    }

    override func prepareForDragOperation(_ sender: any NSDraggingInfo) -> Bool {
        isFolderDrag ? folderDragOperation(sender) == .copy : super.prepareForDragOperation(sender)
    }

    override func performDragOperation(_ sender: any NSDraggingInfo) -> Bool {
        guard isFolderDrag else { return super.performDragOperation(sender) }
        return folderBridge?.dispatch(folders(in: sender), source: .drop) == true
    }

    override func concludeDragOperation(_ sender: (any NSDraggingInfo)?) {
        defer { isFolderDrag = false }
        if !isFolderDrag { super.concludeDragOperation(sender) }
    }

    private func folderDragOperation(_ sender: any NSDraggingInfo) -> NSDragOperation {
        folderBridge?.canReceiveFolders == true && sender.draggingSourceOperationMask.contains(.copy) ? .copy : []
    }

    private func folders(in sender: any NSDraggingInfo) -> [VernierFolderBridge.Folder] {
        let options: [NSPasteboard.ReadingOptionKey: Any] = [.urlReadingFileURLsOnly: true]
        guard let urls = sender.draggingPasteboard.readObjects(forClasses: [NSURL.self], options: options) as? [URL]
        else { return [] }

        // Leave mixed and file-only drops with WebKit so its file handlers still receive them.
        let folders = urls.compactMap(VernierFolderBridge.Folder.init)
        return folders.count == urls.count ? folders : []
    }
}

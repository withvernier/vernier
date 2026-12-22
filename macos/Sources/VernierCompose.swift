import AppKit
import UniformTypeIdentifiers
import WebKit

struct VernierDraft: Equatable, Sendable {
    static let maxBytes = 10 * 1024 * 1024
    let title: String
    let body: String
    let files: [URL]

    init?(title: String, body: String, files: [URL] = []) {
        // Unicode format characters, including joined emoji, are valid text.
        let controls = CharacterSet(charactersIn: "\u{0}"..."\u{1f}").union(CharacterSet(charactersIn: "\u{7f}"..."\u{9f}"))
        let forbidden = controls.subtracting(CharacterSet(charactersIn: "\r\n\t"))
        guard title.unicodeScalars.count <= 160, body.utf8.count <= 64 * 1024,
              title.rangeOfCharacter(from: controls) == nil,
              body.rangeOfCharacter(from: forbidden) == nil,
              files.count <= 8, files.allSatisfy({ $0.isFileURL && ($0.host ?? "").isEmpty })
        else { return nil }
        self.title = title
        self.body = body
        self.files = files
    }

    static func shared(title: String, body: String, files: [URL]) -> Self? {
        // The Share extension derives its title from the first line or a filename.
        // Fall back to the original material if the derived title exceeds its limit.
        let label = title.replacingOccurrences(of: "\t", with: " ")
        if let result = Self(title: label, body: body, files: files) { return result }
        guard !body.isEmpty || !files.isEmpty else { return nil }
        return Self(title: "", body: body, files: files)
    }

    struct Attachment: Sendable {
        let name: String
        let type: String
        let base64: String
    }

    // Only the in-process Share observer can supply files. Check the opened descriptor
    // and bound reads even if a file grows after fstat.
    func attachments() throws -> [Attachment] {
        var remaining = Self.maxBytes
        return try files.map { url in
            let fd = open(url.path, O_RDONLY | O_CLOEXEC | O_NONBLOCK | O_NOFOLLOW)
            guard fd >= 0 else { throw CocoaError(.fileReadNoPermission) }
            let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
            defer { try? handle.close() }
            var info = stat()
            guard fstat(fd, &info) == 0, info.st_mode & S_IFMT == S_IFREG,
                  info.st_size <= remaining else { throw CocoaError(.fileReadTooLarge) }
            var data = Data()
            while let chunk = try handle.read(upToCount: min(remaining + 1, 65536)), !chunk.isEmpty {
                guard chunk.count <= remaining else { throw CocoaError(.fileReadTooLarge) }
                data.append(chunk)
                remaining -= chunk.count
            }
            return Attachment(
                name: url.lastPathComponent,
                type: UTType(filenameExtension: url.pathExtension)?.preferredMIMEType ?? "application/octet-stream",
                base64: data.base64EncodedString()
            )
        }
    }
}

extension VernierProjectWindowController {
    // All dynamic values cross WebKit's structured argument boundary.
    static let composeScript = """
    if (location.origin !== expectedOrigin || typeof window.__vernierNativeCommand !== "function") return "wait";
    const files = attachments.map(({name, type, base64}) => {
        const raw = atob(base64);
        const bytes = new Uint8Array(raw.length);
        for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
        return new File([bytes], name, {type});
    });
    const event = new CustomEvent("vernier:compose", {cancelable: true, detail: {title, body, files}});
    return window.dispatchEvent(event) ? "declined" : "accepted";
    """

    static let commandScript = """
    if (location.origin !== expectedOrigin || typeof window.__vernierNativeCommand !== "function") return "wait";
    const search = document.querySelector('[data-universal-search="true"] input');
    if (command === "search" && search) search.focus();
    else window.__vernierNativeCommand(command);
    return "accepted";
    """

    static func openTaskCommand(_ id: Int, prefix: String? = nil) -> String {
        "open:\(VernierRoute.formatTaskKey(id, prefix: prefix))"
    }

    func resolvedTaskPrefix() -> String {
        for item in menuPendingItems + menuActiveRunItems {
            if let prefix = VernierRoute.extractTaskPrefix(item.code) {
                return prefix
            }
        }
        return VernierRoute.defaultTaskPrefix
    }

    func deliver(_ action: VernierRoute.Action) async throws -> Bool {
        try await deliver(action, taskPrefix: nil)
    }

    func deliver(_ action: VernierRoute.Action, taskPrefix: String?) async throws -> Bool {
        let script: String
        var arguments: [String: Any]
        switch action {
        case .show: return true
        case .search, .task:
            script = Self.commandScript
            if case .task(let id) = action {
                arguments = ["command": Self.openTaskCommand(id, prefix: taskPrefix ?? resolvedTaskPrefix())]
            } else {
                arguments = ["command": "search"]
            }
        case .compose(let draft):
            guard canAcceptDeskAutomation else { return false }
            if draft.files.isEmpty && draft.title.isEmpty && draft.body.isEmpty {
                script = Self.commandScript
                arguments = ["command": "new-task"]
                break
            }
            let attachments = try await Task.detached { try draft.attachments() }.value
            script = Self.composeScript
            arguments = [
                "title": draft.title, "body": draft.body,
                "attachments": attachments.map { ["name": $0.name, "type": $0.type, "base64": $0.base64] }
            ]
        }

        // Cold launch can take several seconds. Never retransmit a dispatched draft.
        for _ in 0..<300 {
            try Task.checkCancellation()
            if let origin = automationOrigin, !webView.isLoading {
                arguments["expectedOrigin"] = origin
                let result = try await webView.callAsyncJavaScript(script, arguments: arguments, contentWorld: .page)
                if result as? String != "wait" { return result as? String == "accepted" }
            }
            try await Task.sleep(for: .milliseconds(150))
        }
        return false
    }

    var automationOrigin: String? {
        guard isDeskReadyForNativeCommands, let url = webView.url else { return nil }
        if isRemote {
            guard let profile = remoteProfile, profile.isTrustedForAutomation, profile.isTrustedOrigin(url) else {
                return nil
            }
        } else {
            guard DeskProcessManager.isLoopbackHost(url.host) else { return nil }
        }
        guard var parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return nil }
        parts.path = ""
        parts.query = nil
        parts.fragment = nil
        parts.user = nil
        parts.password = nil
        return parts.string
    }
}

import AppKit
import UniformTypeIdentifiers

enum ShareReader {
    static func read(_ items: [NSExtensionItem]) async throws -> SharedMaterial {
        var result = SharedMaterial()
        for item in items {
            if let text = item.attributedContentText?.string {
                try result.append(text: text)
            }
            for provider in item.attachments ?? [] {
                result = try await adding(provider, to: result)
            }
        }
        return result
    }

    private static func adding(_ provider: NSItemProvider, to material: SharedMaterial) async throws -> SharedMaterial {
        // A file can also conform to public.url. Never treat a generic URL as permission to read a file.
        let preferred: [UTType] = [.fileURL, .url, .plainText, .text]
        if let type = preferred.first(where: { provider.hasItemConformingToTypeIdentifier($0.identifier) }) {
            return try await withCheckedThrowingContinuation { continuation in
                provider.loadItem(forTypeIdentifier: type.identifier, options: nil) { value, error in
                    continuation.resume(with: Result {
                        if let error { throw error }
                        var result = material
                        if type == .plainText || type == .text {
                            let text = (value as? String) ?? (value as? NSAttributedString)?.string ??
                                (value as? Data).flatMap { String(data: $0, encoding: .utf8) }
                            guard let text else { throw ShareError.unsupported }
                            try result.append(text: text)
                        } else {
                            let url = (value as? URL) ?? (value as? Data).flatMap {
                                URL(dataRepresentation: $0, relativeTo: nil)
                            } ?? (value as? String).flatMap { URL(string: $0) }
                            guard let url else { throw ShareError.unsupported }
                            if type == .fileURL { try result.append(file: url) }
                            else { try result.append(link: url) }
                        }
                        return result
                    })
                }
            }
        }

        guard let type = provider.registeredTypeIdentifiers.first(where: {
            UTType($0)?.conforms(to: .data) == true
        }) else { throw ShareError.unsupported }
        return try await withCheckedThrowingContinuation { continuation in
            provider.loadFileRepresentation(forTypeIdentifier: type) { url, error in
                // The provider may delete this temporary file as soon as the callback returns.
                continuation.resume(with: Result {
                    if let error { throw error }
                    guard let url else { throw ShareError.invalidFile }
                    var result = material
                    try result.append(file: url)
                    return result
                })
            }
        }
    }
}

@objc(VernierShareController)
final class VernierShareController: NSViewController {
    private let message = NSTextField(wrappingLabelWithString: "")
    private let save = NSButton()
    private let cancel = NSButton()
    private let ru = Locale.preferredLanguages.first?.hasPrefix("ru") == true

    override func loadView() {
        let title = NSTextField(labelWithString: "Vernier")
        title.font = .preferredFont(forTextStyle: .headline)
        message.stringValue = ru
            ? "Сохранить материалы в черновик? До 8 файлов общим размером до 10 МиБ."
            : "Save to a draft? Up to 8 files, 10 MiB total."
        save.title = ru ? "Сохранить" : "Save draft"
        save.target = self
        save.action = #selector(store)
        save.keyEquivalent = "\r"
        cancel.title = ru ? "Отмена" : "Cancel"
        cancel.target = self
        cancel.action = #selector(dismissShare)
        cancel.keyEquivalent = "\u{1b}"
        let buttons = NSStackView(views: [cancel, save])
        let content = NSStackView(views: [title, message, buttons])
        content.orientation = .vertical
        content.spacing = 14
        content.edgeInsets = NSEdgeInsets(top: 18, left: 20, bottom: 18, right: 20)
        message.widthAnchor.constraint(equalToConstant: 300).isActive = true
        view = content
        preferredContentSize = content.fittingSize
    }

    @objc private func dismissShare() {
        extensionContext?.cancelRequest(withError: CocoaError(.userCancelled))
    }

    @objc private func store() {
        guard let context = extensionContext, save.isEnabled else { return }
        save.isEnabled = false
        cancel.isEnabled = false
        Task {
            do {
                guard let group = VernierGroup.current(),
                      let items = context.inputItems as? [NSExtensionItem] else { throw ShareError.unavailable }
                let material = try await ShareReader.read(items)
                try group.enqueue(material)
                context.completeRequest(returningItems: nil)
            } catch {
                message.stringValue = ru
                    ? "Не удалось сохранить. Проверьте тип, размер материалов и доступ к файлам."
                    : "Could not save. Check the type, size and file permissions."
                save.isEnabled = true
                cancel.isEnabled = true
                preferredContentSize = view.fittingSize
            }
        }
    }
}

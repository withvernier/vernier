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

struct ShareStrings {
    let prompt: String
    let save: String
    let cancel: String
    let saveError: String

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

    static func localized(for locale: String) -> Self {
        switch locale {
        case "ru":
            return Self(
                prompt: "Сохранить материалы в черновик? До 8 файлов общим размером до 10 МиБ.",
                save: "Сохранить",
                cancel: "Отмена",
                saveError: "Не удалось сохранить. Проверьте тип, размер материалов и доступ к файлам."
            )
        case "zh-CN":
            return Self(
                prompt: "保存为草稿？最多 8 个文件，总计 10 MiB。",
                save: "保存草稿",
                cancel: "取消",
                saveError: "无法保存。请检查文件类型、大小和访问权限。"
            )
        case "ja":
            return Self(
                prompt: "下書きに保存しますか？最大 8 件のファイル、合計 10 MiB まで。",
                save: "下書きを保存",
                cancel: "キャンセル",
                saveError: "保存できませんでした。ファイルの種類、サイズ、アクセス権を確認してください。"
            )
        case "de":
            return Self(
                prompt: "Als Entwurf speichern? Bis zu 8 Dateien, insgesamt 10 MiB.",
                save: "Entwurf speichern",
                cancel: "Abbrechen",
                saveError: "Speichern fehlgeschlagen. Prüfe Dateityp, Größe und Zugriffsrechte."
            )
        case "es":
            return Self(
                prompt: "¿Guardar en un borrador? Hasta 8 archivos, 10 MiB en total.",
                save: "Guardar borrador",
                cancel: "Cancelar",
                saveError: "No se pudo guardar. Comprueba el tipo, el tamaño y los permisos de los archivos."
            )
        case "fr":
            return Self(
                prompt: "Enregistrer dans un brouillon ? Jusqu’à 8 fichiers, 10 Mio au total.",
                save: "Enregistrer",
                cancel: "Annuler",
                saveError: "Impossible d’enregistrer. Vérifiez le type, la taille et les autorisations des fichiers."
            )
        case "ko":
            return Self(
                prompt: "초안으로 저장할까요? 최대 8개 파일, 총 10 MiB까지 가능합니다.",
                save: "초안 저장",
                cancel: "취소",
                saveError: "저장하지 못했습니다. 파일 형식, 크기 및 접근 권한을 확인하세요."
            )
        case "pt-BR":
            return Self(
                prompt: "Salvar como rascunho? Até 8 arquivos, 10 MiB no total.",
                save: "Salvar rascunho",
                cancel: "Cancelar",
                saveError: "Não foi possível salvar. Verifique o tipo, o tamanho e as permissões dos arquivos."
            )
        default:
            return Self(
                prompt: "Save to a draft? Up to 8 files, 10 MiB total.",
                save: "Save draft",
                cancel: "Cancel",
                saveError: "Could not save. Check the type, size and file permissions."
            )
        }
    }
}

@objc(VernierShareController)
final class VernierShareController: NSViewController {
    private let message = NSTextField(wrappingLabelWithString: "")
    private let save = NSButton()
    private let cancel = NSButton()
    private let strings = ShareStrings.current()

    override func loadView() {
        let title = NSTextField(labelWithString: "Vernier")
        title.font = .preferredFont(forTextStyle: .headline)
        message.stringValue = strings.prompt
        save.title = strings.save
        save.target = self
        save.action = #selector(store)
        save.keyEquivalent = "\r"
        cancel.title = strings.cancel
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
                message.stringValue = strings.saveError
                save.isEnabled = true
                cancel.isEnabled = true
                preferredContentSize = view.fittingSize
            }
        }
    }
}

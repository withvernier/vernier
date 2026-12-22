import AppKit
import Foundation
import WebKit

enum VernierNavigationPolicy {
    static func isAllowedMainFramePath(_ rawPath: String, isRemote: Bool) -> Bool {
        if rawPath.contains("\\") || rawPath.contains("\u{0}") {
            return false
        }
        if rawPath.isEmpty || rawPath == "/" || rawPath == "/index.html" {
            return true
        }
        let segments = rawPath.split(separator: "/", omittingEmptySubsequences: false)
        if segments.contains("..") || segments.contains(".") {
            return false
        }
        if rawPath.hasPrefix("/p/") {
            var rest = rawPath.dropFirst(3)
            if rest.hasSuffix("/") { rest = rest.dropLast() }
            if rest.isEmpty { return false }
            if isRemote {
                return !rest.split(separator: "/", omittingEmptySubsequences: false).contains(where: \.isEmpty)
            }
            return !rest.contains("/")
        }
        if isRemote {
            if rawPath == "/login" || rawPath.hasPrefix("/login/") {
                return true
            }
            if rawPath == "/auth" || rawPath.hasPrefix("/auth/") {
                return true
            }
            if rawPath == "/api/auth/login" || rawPath.hasPrefix("/api/auth/login/") {
                return true
            }
            if rawPath == "/api/auth/callback" || rawPath.hasPrefix("/api/auth/callback/") {
                return true
            }
        }
        return false
    }
}

enum VernierDownloadPolicy {
    static let defaultFilename = "vernier-backup.vrnbak"

    static func shouldAllowDownload(
        scheme: String,
        isActiveDeskOrigin: Bool,
        isTrustedSource: Bool
    ) -> Bool {
        guard isTrustedSource else { return false }
        let lower = scheme.lowercased()
        return lower == "blob" || isActiveDeskOrigin
    }

    static func sanitizedFilename(_ raw: String, fallback: String = defaultFilename) -> String {
        let stripped = raw
            .replacingOccurrences(of: "\r", with: "")
            .replacingOccurrences(of: "\n", with: "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let lastSlash = stripped.split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? ""
        let cleaned = lastSlash.trimmingCharacters(in: .whitespacesAndNewlines)
        if cleaned.isEmpty || cleaned == "." || cleaned == ".." || cleaned.hasPrefix(".") {
            return fallback
        }
        return cleaned
    }

    static func uniqueDestinationURL(
        in directory: URL,
        filename: String,
        fileManager: FileManager = .default
    ) -> URL {
        let safe = sanitizedFilename(filename)
        let candidate = directory.appendingPathComponent(safe, isDirectory: false)
        if !fileManager.fileExists(atPath: candidate.path) {
            return candidate
        }
        let nsName = safe as NSString
        let ext = nsName.pathExtension
        let stem = ext.isEmpty ? safe : nsName.deletingPathExtension
        for index in 2...999 {
            let nextName = ext.isEmpty ? "\(stem)-\(index)" : "\(stem)-\(index).\(ext)"
            let nextURL = directory.appendingPathComponent(nextName, isDirectory: false)
            if !fileManager.fileExists(atPath: nextURL.path) {
                return nextURL
            }
        }
        let stamp = UUID().uuidString.prefix(8)
        let fallbackName = ext.isEmpty ? "\(stem)-\(stamp)" : "\(stem)-\(stamp).\(ext)"
        return directory.appendingPathComponent(fallbackName, isDirectory: false)
    }
}

extension VernierProjectWindowController: WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate {
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        syncTitlebarMetrics(isFullScreen: isFullScreenEffective)
        if activeDeskURL != nil, !isShowingBootScreen {
            syncLocaleToWebView(VernierL10n.currentLocale(), notifyWeb: false)
            refreshCoordinatorStatus(force: true)
        }
    }

    // MARK: - WKNavigationDelegate & WKUIDelegate

    private func isAllowedDeskMainFramePath(_ rawPath: String) -> Bool {
        VernierNavigationPolicy.isAllowedMainFramePath(rawPath, isRemote: isRemote)
    }

    func webView(
        _ webView: WKWebView,
        didReceive challenge: URLAuthenticationChallenge,
        completionHandler: @escaping @MainActor @Sendable (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        let (disposition, credential) = VernierTLSValidator.handleAuthChallenge(
            challenge,
            profile: isRemote ? remoteProfile : nil,
            secretStore: secretStore
        )
        completionHandler(disposition, credential)
    }

    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        decisionHandler: @escaping @MainActor @Sendable (WKNavigationActionPolicy) -> Void
    ) {
        guard let url = navigationAction.request.url else {
            decisionHandler(.cancel)
            return
        }
        let scheme = url.scheme?.lowercased() ?? ""
        if navigationAction.shouldPerformDownload {
            let trusted = isTrustedMainFrameOrigin(navigationAction.sourceFrame)
            if VernierDownloadPolicy.shouldAllowDownload(
                scheme: scheme,
                isActiveDeskOrigin: isTrustedDeskOrigin(url),
                isTrustedSource: trusted
            ) {
                decisionHandler(.download)
            } else {
                VernierLog.bridge.warning("Download guard: blocked untrusted download")
                decisionHandler(.cancel)
            }
            return
        }
        if scheme == "about" {
            decisionHandler(.allow)
            return
        }
        if isTrustedDeskOrigin(url) {
            let isMainFrame = navigationAction.targetFrame?.isMainFrame ?? true
            if !isMainFrame || isAllowedDeskMainFramePath(url.path) {
                decisionHandler(.allow)
            } else {
                VernierLog.bridge.warning("Navigation guard: blocked main-frame navigation to \(url.path, privacy: .private)")
                decisionHandler(.cancel)
            }
            return
        }
        if scheme == "http" || scheme == "https" {
            NSWorkspace.shared.open(url)
            decisionHandler(.cancel)
            return
        }
        decisionHandler(.cancel)
    }

    func webView(
        _ webView: WKWebView,
        navigationAction: WKNavigationAction,
        didBecome download: WKDownload
    ) {
        download.delegate = self
    }

    func webView(
        _ webView: WKWebView,
        navigationResponse: WKNavigationResponse,
        didBecome download: WKDownload
    ) {
        download.delegate = self
    }

    // MARK: - WKDownloadDelegate

    func download(
        _ download: WKDownload,
        decideDestinationUsing response: URLResponse,
        suggestedFilename: String,
        completionHandler: @escaping @MainActor @Sendable (URL?) -> Void
    ) {
        let safeName = VernierDownloadPolicy.sanitizedFilename(suggestedFilename)
        let fm = FileManager.default
        if let downloadsDir = fm.urls(for: .downloadsDirectory, in: .userDomainMask).first {
            do {
                try fm.createDirectory(at: downloadsDir, withIntermediateDirectories: true)
                if fm.isWritableFile(atPath: downloadsDir.path) {
                    let destination = VernierDownloadPolicy.uniqueDestinationURL(
                        in: downloadsDir,
                        filename: safeName,
                        fileManager: fm
                    )
                    VernierLog.bridge.info("Saving WebView download to Downloads: \(destination.lastPathComponent, privacy: .public)")
                    completionHandler(destination)
                    return
                }
            } catch {
                VernierLog.bridge.warning("Downloads directory unavailable, falling back to save panel: \(error.localizedDescription, privacy: .public)")
            }
        }
        let panel = NSSavePanel()
        panel.nameFieldStringValue = safeName
        panel.canCreateDirectories = true
        panel.directoryURL = fm.urls(for: .downloadsDirectory, in: .userDomainMask).first
        panel.beginSheetModal(for: window) { response in
            completionHandler(response == .OK ? panel.url : nil)
        }
    }

    func downloadDidFinish(_ download: WKDownload) {
        VernierLog.bridge.info("WebView download finished")
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        VernierLog.bridge.error("WebView download failed: \(error.localizedDescription, privacy: .public)")
    }

    func webView(
        _ webView: WKWebView,
        runOpenPanelWith parameters: WKOpenPanelParameters,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping @MainActor @Sendable ([URL]?) -> Void
    ) {
        guard isTrustedMainFrameOrigin(frame) else {
            completionHandler(nil)
            return
        }
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.beginSheetModal(for: window) { response in
            completionHandler(response == .OK ? panel.urls : nil)
        }
    }

    func webView(
        _ webView: WKWebView,
        createWebViewWith configuration: WKWebViewConfiguration,
        for navigationAction: WKNavigationAction,
        windowFeatures: WKWindowFeatures
    ) -> WKWebView? {
        if let url = navigationAction.request.url,
           let scheme = url.scheme?.lowercased(),
           scheme == "http" || scheme == "https" {
            NSWorkspace.shared.open(url)
        }
        return nil
    }

    func webView(
        _ webView: WKWebView,
        runJavaScriptAlertPanelWithMessage message: String,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping @MainActor @Sendable () -> Void
    ) {
        let alert = NSAlert()
        alert.messageText = localizedWindowTitle()
        alert.informativeText = message
        alert.addButton(withTitle: VernierL10n.t("common.ok"))
        alert.beginSheetModal(for: window) { _ in completionHandler() }
    }

    func webView(
        _ webView: WKWebView,
        runJavaScriptConfirmPanelWithMessage message: String,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping @MainActor @Sendable (Bool) -> Void
    ) {
        let alert = NSAlert()
        alert.messageText = localizedWindowTitle()
        alert.informativeText = message
        alert.addButton(withTitle: VernierL10n.t("common.confirm"))
        alert.addButton(withTitle: VernierL10n.t("common.cancel"))
        alert.beginSheetModal(for: window) { resp in
            completionHandler(resp == .alertFirstButtonReturn)
        }
    }
}

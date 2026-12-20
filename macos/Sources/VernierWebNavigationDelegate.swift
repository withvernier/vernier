import AppKit
import Foundation
import WebKit

extension VernierProjectWindowController: WKNavigationDelegate, WKUIDelegate {
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        syncTitlebarMetrics(isFullScreen: isFullScreenEffective)
        if activeDeskURL != nil, !isShowingBootScreen {
            syncLocaleToWebView(VernierL10n.currentLocale(), notifyWeb: false)
            refreshCoordinatorStatus(force: true)
        }
    }

    // MARK: - WKNavigationDelegate & WKUIDelegate

    private func isAllowedDeskMainFramePath(_ rawPath: String) -> Bool {
        if rawPath.isEmpty || rawPath == "/" || rawPath == "/index.html" {
            return true
        }
        guard rawPath.hasPrefix("/p/") else { return false }
        var rest = rawPath.dropFirst(3)
        if rest.hasSuffix("/") { rest = rest.dropLast() }
        return !rest.isEmpty && !rest.contains("/") && rest != "." && rest != ".."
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
        if scheme == "about" {
            decisionHandler(.allow)
            return
        }
        if isActiveDeskOrigin(url) {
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

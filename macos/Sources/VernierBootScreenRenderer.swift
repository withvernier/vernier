import Foundation

enum VernierBootScreenRenderer {
    static func renderHTML(title: String, subtitle: String, errorLogs: String?, locale: String? = nil) -> String {
        let isError = errorLogs != nil
        let htmlLang = VernierL10n.htmlLang(for: locale)
        let escTitle = htmlEscape(title)
        let escSub = htmlEscape(subtitle)
        let escLogs = htmlEscape(errorLogs ?? "")
        let logBlock = isError && !escLogs.isEmpty
            ? "<pre class=\"logs\">\(escLogs)</pre>"
            : ""
        let retryLabel = htmlEscape(VernierL10n.t("boot.action.retry", locale: locale))
        let chooseRepoLabel = htmlEscape(VernierL10n.t("boot.action.chooseRepo", locale: locale))
        let demoLabel = htmlEscape(VernierL10n.t("boot.action.demo", locale: locale))
        let settingsLabel = htmlEscape(VernierL10n.t("boot.action.settings", locale: locale))
        let actionsBlock = isError
            ? """
              <div class="actions">
                <button class="primary" onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('retry')">\(retryLabel)</button>
                <button onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('choose-repo')">\(chooseRepoLabel)</button>
                <button onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('demo')">\(demoLabel)</button>
                <button onclick="window.webkit.messageHandlers.vernierLauncher.postMessage('settings')">\(settingsLabel)</button>
              </div>
              """
            : "<div class=\"spinner\" aria-hidden=\"true\"></div>"

        return """
        <!doctype html>
        <html lang="\(htmlLang)">
        <head>
        <meta charset="utf-8" />
        <style>
          :root { color-scheme: light dark; --bg:#f8f7f5; --card:#ffffff; --fg:#1d1f24; --muted:#6e717a; --border:rgba(0,0,0,0.09); --sub:rgba(0,0,0,0.04); --accent:#2c7a56; }
          @media (prefers-color-scheme: dark) {
            :root { --bg:#16171b; --card:#1f2126; --fg:#ecebe8; --muted:#9598a2; --border:rgba(255,255,255,0.11); --sub:rgba(255,255,255,0.06); --accent:#6fc499; }
          }
          * { box-sizing: border-box; }
          body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center; padding:32px; background:var(--bg); color:var(--fg); font-family:-apple-system,BlinkMacSystemFont,"Inter",system-ui,sans-serif; -webkit-user-select:none; }
          .card { width:100%; max-width:520px; border-radius:20px; border:1px solid var(--border); background:var(--card); padding:28px; box-shadow:0 20px 50px -24px rgba(0,0,0,0.3); }
          .brand { display:flex; align-items:center; gap:12px; margin-bottom:18px; }
          .mark { width:36px; height:36px; border-radius:10px; background:var(--sub); border:1px solid var(--border); display:grid; place-items:center; }
          .word { font-size:12px; font-weight:600; letter-spacing:0.22em; color:var(--muted); }
          h1 { margin:0 0 8px; font-size:17px; font-weight:600; letter-spacing:-0.015em; }
          p { margin:0; font-size:13px; line-height:1.5; color:var(--muted); word-break:break-word; }
          .spinner { margin-top:20px; width:20px; height:20px; border-radius:999px; border:2px solid var(--border); border-top-color:var(--accent); animation:spin 0.8s linear infinite; }
          @keyframes spin { to { transform:rotate(360deg); } }
          @media (prefers-reduced-motion: reduce) { .spinner { animation:none; } }
          .logs { margin:16px 0 0; max-height:180px; overflow:auto; padding:10px 12px; border-radius:10px; border:1px solid var(--border); background:var(--sub); font-family:ui-monospace,SFMono-Regular,Menlo,monospace; font-size:11px; line-height:1.45; white-space:pre-wrap; word-break:break-word; -webkit-user-select:text; }
          .actions { display:flex; flex-wrap:wrap; gap:8px; margin-top:18px; }
          button { height:32px; padding:0 13px; border-radius:10px; border:1px solid var(--border); background:var(--sub); color:var(--fg); font-size:12.5px; font-weight:500; cursor:pointer; }
          button:hover { filter:brightness(1.06); }
          button.primary { border-color:color-mix(in srgb, var(--accent) 45%, transparent); background:color-mix(in srgb, var(--accent) 16%, transparent); color:var(--accent); }
        </style>
        </head>
        <body>
          <div class="card">
            <div class="brand">
              <div class="mark">
                <svg width="20" height="20" viewBox="0 0 32 32" fill="none">
                  <path d="M5.5 12h21M9 7.8v4.2M14 9.5v2.5M19 7.8v4.2M24 9.5v2.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/>
                  <path d="M5.5 20h21M11 20v4.2M16 20v2.5M19 20v4.2M23 20v2.5" stroke="currentColor" stroke-opacity="0.55" stroke-width="1.7" stroke-linecap="round"/>
                  <path d="M19 7.8v16.4" stroke="var(--accent)" stroke-width="2" stroke-linecap="round"/>
                </svg>
              </div>
              <span class="word">VERNIER</span>
            </div>
            <h1>\(escTitle)</h1>
            <p>\(escSub)</p>
            \(logBlock)
            \(actionsBlock)
          </div>
        </body>
        </html>
        """
    }

    private static func htmlEscape(_ s: String) -> String {
        s.replacingOccurrences(of: "&", with: "&amp;")
            .replacingOccurrences(of: "<", with: "&lt;")
            .replacingOccurrences(of: ">", with: "&gt;")
            .replacingOccurrences(of: "\"", with: "&quot;")
    }
}

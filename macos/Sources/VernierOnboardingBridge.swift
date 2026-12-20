import AppKit
import Foundation
import WebKit

struct MacosCLIInstallStatus: Equatable, Sendable {
    let ok: Bool
    let action: String
    let installed: Bool
    let cliPath: String
    let agentPath: String
    let binDir: String
    let canInstall: Bool
    let fromDmg: Bool
    let message: String
    let error: String

    func toJSONDict() -> [String: Any] {
        var dict: [String: Any] = [
            "ok": ok,
            "action": action,
            "installed": installed,
            "bin_dir": binDir,
            "can_install": canInstall,
            "from_dmg": fromDmg,
        ]
        if !cliPath.isEmpty { dict["cli_path"] = cliPath }
        if !agentPath.isEmpty { dict["agent_path"] = agentPath }
        if !message.isEmpty { dict["message"] = message }
        if !error.isEmpty { dict["error"] = error }
        return dict
    }
}

extension VernierProjectWindowController {
    static func parseInstallCLIAction(_ body: Any) -> String? {
        if let raw = body as? String {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            if trimmed == "install" || trimmed == "status" {
                return trimmed
            }
            return nil
        }
        if let dict = body as? [String: Any], let raw = dict["action"] as? String {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            if trimmed == "install" || trimmed == "status" {
                return trimmed
            }
        }
        return nil
    }

    func inspectLocalBinCLIStatus(
        action: String,
        ok: Bool = true,
        message: String = "",
        error: String = ""
    ) -> MacosCLIInstallStatus {
        let fm = FileManager.default
        let binDirURL = fm.homeDirectoryForCurrentUser.appendingPathComponent(".local/bin", isDirectory: true)
        let cliURL = binDirURL.appendingPathComponent("vrn")
        let agentURL = binDirURL.appendingPathComponent("vrn-agent")
        let cliInstalled = fm.isExecutableFile(atPath: cliURL.path)
        let agentInstalled = fm.isExecutableFile(atPath: agentURL.path)
        let fromDmg = deskManager.isRunningFromDiskImage()
        let hasBundledHelper = deskManager.bundledHelperURL("vrn") != nil

        return MacosCLIInstallStatus(
            ok: ok,
            action: action,
            installed: cliInstalled,
            cliPath: cliInstalled ? cliURL.path : "",
            agentPath: agentInstalled ? agentURL.path : "",
            binDir: binDirURL.path,
            canInstall: !fromDmg && hasBundledHelper,
            fromDmg: fromDmg,
            message: message,
            error: error
        )
    }

    func handleInstallCLIMessage(_ message: WKScriptMessage) {
        guard isTrustedLoopbackDeskMessage(message.frameInfo) else {
            VernierLog.bridge.warning("Security: blocked vernierInstallCLI from untrusted origin")
            return
        }
        guard let action = Self.parseInstallCLIAction(message.body) else {
            return
        }
        if action == "status" {
            let status = inspectLocalBinCLIStatus(action: "status")
            pushCLIInstallStatusToWeb(status)
            return
        }

        switch deskManager.installCLIToLocalBin() {
        case .success(let summary):
            let status = inspectLocalBinCLIStatus(action: "install", ok: true, message: summary)
            pushCLIInstallStatusToWeb(status)
        case .failure(let err):
            let status = inspectLocalBinCLIStatus(
                action: "install",
                ok: false,
                error: err.localizedDescription
            )
            pushCLIInstallStatusToWeb(status)
        }
    }

    func pushCLIInstallStatusToWeb(_ status: MacosCLIInstallStatus) {
        guard activeDeskURL != nil, !isShowingBootScreen else { return }
        let payload = status.toJSONDict()
        let encoded: String?
        if let appEncoded = appDelegate?.encodeJSJSON(payload) {
            encoded = appEncoded
        } else if let data = try? JSONSerialization.data(withJSONObject: payload, options: []),
                  let raw = String(data: data, encoding: .utf8) {
            encoded = raw
                .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
                .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
        } else {
            encoded = nil
        }
        guard let encoded else { return }
        let js = """
        window.__vernierNativeCLIStatus?.(\(encoded));
        window.dispatchEvent(new CustomEvent('vernierCLIStatus', { detail: \(encoded) }));
        """
        webView.evaluateJavaScript(js, completionHandler: nil)
    }
}

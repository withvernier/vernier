import Foundation

struct LiveAgentLabels {
    let panel, pin, empty, open, editor, changes, result, remind, holdActive, releaseHold: String

    static func localized(_ locale: String? = nil) -> Self {
        Self(
            panel: VernierL10n.t("liveAgents.panel", locale: locale),
            pin: VernierL10n.t("liveAgents.pin", locale: locale),
            empty: VernierL10n.t("liveAgents.empty", locale: locale),
            open: VernierL10n.t("liveAgents.open", locale: locale),
            editor: VernierL10n.t("liveAgents.editor", locale: locale),
            changes: VernierL10n.t("liveAgents.changes", locale: locale),
            result: VernierL10n.t("liveAgents.result", locale: locale),
            remind: VernierL10n.t("liveAgents.remind", locale: locale),
            holdActive: VernierL10n.t("liveAgents.holdActive", locale: locale),
            releaseHold: VernierL10n.t("liveAgents.releaseHold", locale: locale)
        )
    }
}

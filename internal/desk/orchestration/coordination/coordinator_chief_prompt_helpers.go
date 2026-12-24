package coordination

import (
	"context"
	"strings"

	"vernier/internal/coordinator"
)

func chiefTurnFailureStatusAndMessage(err error, cancelled, timedOut bool) (string, string) {
	status, message := coordinator.TurnStatusFailed, ""
	if err != nil {
		message = err.Error()
	}
	if cancelled {
		status = coordinator.TurnStatusCancelled
		if strings.TrimSpace(message) == "" {
			message = context.Canceled.Error()
		}
	} else if timedOut {
		status = coordinator.TurnStatusTimedOut
	}
	return status, message
}

func formatChiefCompactionNote(note, reason string) string {
	if r := strings.TrimSpace(reason); r != "" {
		if strings.TrimSpace(note) != "" {
			note += " (" + r + ")"
		} else {
			note = r
		}
	}
	return note
}

func ExtractListenPort(src any) string {
	if src == nil {
		return ""
	}
	if lp, ok := src.(interface{ ListenPort() string }); ok {
		if p := strings.TrimSpace(lp.ListenPort()); p != "" {
			return p
		}
	}
	return ""
}

func (e *ChiefEngine) ChiefListenPort() string {
	if e == nil || e.app == nil {
		return ""
	}
	return ExtractListenPort(e.app)
}

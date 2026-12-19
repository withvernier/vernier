package deskkit

import "strings"

// NormalizeGateStage normalizes canonical A0..A4 and legacy L0..L4 approval gate stages.
func NormalizeGateStage(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "A0", "L0":
		return "A0", true
	case "A1", "L1":
		return "A1", true
	case "A2", "L2":
		return "A2", true
	case "A3", "L3":
		return "A3", true
	case "A4", "L4":
		return "A4", true
	default:
		return "", false
	}
}

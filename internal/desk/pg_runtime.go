package desk

import "vernier/internal/desk/pgops"

// Keep the CLI and embedders on the original Desk API as the runtime moves to pgops.
type (
	PGMode       = pgops.PGMode
	PGResolution = pgops.PGResolution
)

const (
	PGModeAuto    = pgops.PGModeAuto
	PGModeSystem  = pgops.PGModeSystem
	PGModeManaged = pgops.PGModeManaged
)

// ParsePGMode validates a PostgreSQL runtime mode string (empty defaults to auto).
func ParsePGMode(raw string) (PGMode, error) { return pgops.ParsePGMode(raw) }

// PGModeFromEnv parses VRN_PG_MODE (defaults to auto).
func PGModeFromEnv() (PGMode, error) { return pgops.PGModeFromEnv() }

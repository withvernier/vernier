package deskkit

import "regexp"

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func IsUUID(value string) bool { return uuidPattern.MatchString(value) }

// ValidateRevFloor rejects missing or future client revisions while permitting
// unrelated global desk_meta.rev advances when target task revisions and Git pins still match.
func ValidateRevFloor(inputRev, currentRev int64) error {
	if inputRev <= 0 || inputRev > currentRev {
		return Stale
	}
	return nil
}

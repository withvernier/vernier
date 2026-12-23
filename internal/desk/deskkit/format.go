package deskkit

// PluralRu selects the Russian count form for n.
func PluralRu(n int, one, few, many string) string {
	lastTwo := n % 100
	if lastTwo < 0 {
		lastTwo = -lastTwo
	}
	if lastTwo >= 11 && lastTwo <= 14 {
		return many
	}
	switch lastTwo % 10 {
	case 1:
		return one
	case 2, 3, 4:
		return few
	default:
		return many
	}
}

// IsCommitSHA reports whether raw is exactly 40 lowercase hexadecimal digits.
func IsCommitSHA(raw string) bool {
	if len(raw) != 40 {
		return false
	}
	for i := range raw {
		c := raw[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

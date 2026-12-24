package vernieruri

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Parse parses a resource URI according to ADR-0057. The caller supplies any
// context needed for resolution and checks the resource's presentation policy.
func Parse(raw string) (ParsedURI, error) {
	wire, ok := splitURI(raw, MaxURIBytes)
	if !ok || wire.scheme != "vernier" {
		return ParsedURI{}, InvalidURI
	}
	authority, ok := parseAuthority(wire.authority)
	if !ok {
		return ParsedURI{}, InvalidURI
	}

	parts := strings.Split(strings.TrimPrefix(wire.path, "/"), "/")
	marker := slices.Index(parts, "-")
	if marker < 0 {
		return ParsedURI{}, InvalidURI
	}
	project, ok := parseProject(parts[:marker], authority.Kind == AuthorityLocal)
	if !ok {
		return ParsedURI{}, InvalidURI
	}
	parsed := ParsedURI{Authority: authority, Project: project}
	if !parseResource(parts[marker+1:], &parsed) ||
		(authority.Kind == AuthorityChannel && (marker != 0 || parsed.Kind != PublishedResult)) {
		return ParsedURI{}, InvalidURI
	}
	if wire.hasQuery && !parseQuery(wire.query, &parsed) {
		return ParsedURI{}, InvalidURI
	}
	if wire.hasFragment {
		parsed.Fragment, ok = parseFragment(wire.fragment)
		if !ok {
			return ParsedURI{}, InvalidURI
		}
	}
	return parsed, nil
}

type wireURI struct {
	scheme, authority, path, query, fragment string
	hasQuery, hasFragment                    bool
}

func splitURI(raw string, limit int) (wireURI, bool) {
	var wire wireURI
	if len(raw) > limit {
		return wire, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= ' ' || raw[i] >= 0x7f || raw[i] == '\\' {
			return wire, false
		}
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return wire, false
	}
	wire.scheme = strings.ToLower(scheme)
	rest, wire.fragment, wire.hasFragment = strings.Cut(rest, "#")
	rest, wire.query, wire.hasQuery = strings.Cut(rest, "?")
	end := strings.IndexByte(rest, '/')
	if end == -1 {
		wire.authority = rest
	} else {
		wire.authority, wire.path = rest[:end], rest[end:]
	}
	return wire, wire.authority != ""
}

func parseAuthority(raw string) (Authority, bool) {
	host, port, hasPort := strings.Cut(strings.ToLower(raw), ":")
	if !strings.Contains(host, ".") {
		if hasPort {
			return Authority{}, false
		}
		switch {
		case host == "self":
			return Authority{Kind: AuthoritySelf}, true
		case host == "local":
			return Authority{Kind: AuthorityLocal}, true
		case strings.HasPrefix(host, "s-") && isUUID(host[2:]):
			return Authority{Kind: AuthorityInstance, Value: host[2:]}, true
		case strings.HasPrefix(host, "c-") && isHex(host[2:], 32):
			return Authority{Kind: AuthorityChannel, Value: host[2:]}, true
		default:
			return Authority{}, false
		}
	}
	if len(host) > 253 {
		return Authority{}, false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || !isAlnum(label[0]) || !isAlnum(label[len(label)-1]) {
			return Authority{}, false
		}
		for i := 0; i < len(label); i++ {
			if !isAlnum(label[i]) && label[i] != '-' {
				return Authority{}, false
			}
		}
	}
	if isDecimal(labels[len(labels)-1]) || isHexIPv4(labels) {
		return Authority{}, false
	}
	authority := Authority{Kind: AuthorityDNS, Value: host}
	if hasPort {
		n, ok := parseNumber(port)
		if !ok || n > 65535 {
			return Authority{}, false
		}
		if n != 443 {
			authority.Port = uint16(n)
		}
	}
	return authority, true
}

// Hexadecimal IPv4 spellings can pass the DNS label grammar but are
// interpreted as addresses by some URL implementations.
func isHexIPv4(labels []string) bool {
	if len(labels) > 4 {
		return false
	}
	for _, label := range labels {
		if isDecimal(label) {
			continue
		}
		digits, ok := strings.CutPrefix(label, "0x")
		if !ok || digits == "" || !isHex(digits, len(digits)) {
			return false
		}
	}
	return true
}

func parseProject(parts []string, local bool) (string, bool) {
	if len(parts) == 0 {
		return "", true
	}
	switch parts[0] {
	case "this":
		return "this", len(parts) == 1
	case "id":
		if len(parts) != 2 {
			return "", false
		}
		id, ok := decodeSegment(parts[1])
		return "id/" + strings.ToLower(id), ok && isUUID(id)
	}
	names, ok := decodePath(parts)
	if !ok || names[0] == "id" || names[0] == "this" {
		return "", false
	}
	for _, name := range names {
		if !isSlug(name, local) {
			return "", false
		}
	}
	return strings.Join(names, "/"), true
}

func parseResource(parts []string, parsed *ParsedURI) bool {
	if len(parts) < 2 {
		return false
	}
	switch parts[0] {
	case "repos":
		var ok bool
		parsed.Repository, ok = decodeSegment(parts[1])
		if !ok {
			return false
		}
		if hasUUIDShape(parsed.Repository) {
			if !isUUID(parsed.Repository) {
				return false
			}
			parsed.Repository = strings.ToLower(parsed.Repository)
		} else if !isSlug(parsed.Repository, parsed.Authority.Kind == AuthorityLocal) {
			return false
		}
		return parseRepoResource(parts[2:], parsed)
	case "tasks", "requests", "runs", "waves", "letters":
		parsed.Kind = numericResourceKind(parts[0])
		id, ok := decodeSegment(parts[1])
		if len(parts) != 2 || !ok {
			return false
		}
		if parsed.Kind == Task {
			parsed.TaskPrefix, parsed.ObjectID.Number, ok = parseTaskID(id)
		} else {
			parsed.ObjectID.Number, ok = parseNumber(id)
		}
		return ok
	case "signals", "results":
		return parseRevisionResource(parts, parsed)
	case "knowledge", "memory":
		parsed.Kind = MemoryEntry
		rest := parts[1:]
		if parts[0] == "knowledge" {
			if rest[0] != "sources" {
				return false
			}
			parsed.Kind = KnowledgeDocument
			rest = rest[1:]
		}
		if len(rest) < 2 {
			return false
		}
		key, ok := decodeSegment(rest[0])
		if !ok || !isSlug(key, false) {
			return false
		}
		parsed.ObjectID.Key = key
		parsed.ObjectID.Path, ok = decodePath(rest[1:])
		return ok
	default:
		return parseRepoResource(parts, parsed)
	}
}

func numericResourceKind(branch string) ResourceKind {
	switch branch {
	case "tasks":
		return Task
	case "requests":
		return Request
	case "runs":
		return Run
	case "waves":
		return Wave
	case "letters":
		return Letter
	default:
		return ""
	}
}

func parseRevisionResource(parts []string, parsed *ParsedURI) bool {
	if len(parts) != 2 && (len(parts) != 4 || parts[2] != "revisions") {
		return false
	}
	parsed.Kind = Signal
	revisionKind := SignalRevision
	if parts[0] == "results" {
		parsed.Kind = PublishedResult
		revisionKind = ResultRevision
	}
	key, ok := decodeSegment(parts[1])
	if !ok {
		return false
	}
	parsed.ObjectID.Key = key
	if len(parts) == 4 {
		value, ok := decodeSegment(parts[3])
		if !ok {
			return false
		}
		number, ok := parseNumber(value)
		parsed.Revision = Revision{Kind: revisionKind, Number: number}
		return ok
	}
	return true
}

func parseRepoResource(parts []string, parsed *ParsedURI) bool {
	if len(parts) < 2 {
		return false
	}
	if parts[0] == "files" {
		parsed.Kind = File
		var ok bool
		parsed.ObjectID.Path, ok = decodePath(parts[1:])
		return ok
	}
	key, ok := decodeSegment(parts[1])
	if len(parts) != 2 || !ok {
		return false
	}
	parsed.ObjectID.Key = key
	switch parts[0] {
	case "adr":
		parsed.Kind = ADR
		number, ok := strings.CutPrefix(key, "ADR-")
		return ok && len(number) == 4 && isDecimal(number)
	case "c4":
		parsed.Kind = C4Component
	case "specs":
		parsed.Kind = Spec
	default:
		return false
	}
	return isSlug(key, false)
}

func parseQuery(query string, parsed *ParsedURI) bool {
	return eachPair(query, func(key, raw string) bool {
		switch key {
		case "at", "ref":
			if !parsed.Kind.isGit() || parsed.Revision.Kind != Current {
				return false
			}
			if key == "ref" {
				ref, ok := parseGitRef(raw)
				parsed.Revision = Revision{Kind: GitRef, Value: ref}
				return ok
			}
			oid, ok := decodeSegment(raw)
			if !ok || !isOID(oid) {
				return false
			}
			parsed.Revision = Revision{Kind: GitCommit, Value: strings.ToLower(oid)}
			return true
		case "tier":
			tier, ok := decodeSegment(raw)
			parsed.Tier = tier
			return ok && (tier == "l0" || tier == "l1" || tier == "l2")
		case "view":
			view, ok := decodeSegment(raw)
			parsed.View = view
			return ok && isSlug(view, false)
		default:
			return false
		}
	})
}

func eachPair(query string, visit func(key, raw string) bool) bool {
	seen := map[string]bool{}
	for pair := range strings.SplitSeq(query, "&") {
		key, raw, ok := strings.Cut(pair, "=")
		if !ok || seen[key] || !visit(key, raw) {
			return false
		}
		seen[key] = true
	}
	return true
}

func parseGitRef(raw string) (string, bool) {
	parts := strings.Split(raw, "/")
	if len(parts) < 2 || parts[0] != "refs" {
		return "", false
	}
	names, ok := decodePath(parts)
	if !ok {
		return "", false
	}
	for _, name := range names {
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".lock") ||
			strings.Contains(name, "..") || strings.Contains(name, "@{") ||
			strings.ContainsAny(name, " ~^:?*[\\") {
			return "", false
		}
	}
	ref := strings.Join(names, "/")
	return ref, !strings.HasSuffix(ref, ".")
}

func parseFragment(raw string) (string, bool) {
	for _, prefix := range []string{"chunk=", "sym="} {
		if tail, ok := strings.CutPrefix(raw, prefix); ok {
			value, ok := decodeValue(tail, false)
			return prefix + value, ok && value != ""
		}
	}
	anchor, ok := decodeValue(raw, false)
	if !ok || anchor == "" || strings.HasPrefix(anchor, "chunk=") || strings.HasPrefix(anchor, "sym=") {
		return "", false
	}
	if strings.HasPrefix(anchor, "s-") {
		return anchor, len(anchor) > len("s-")
	}
	if anchor == "L" || (len(anchor) > 1 && anchor[0] == 'L' && isDigit(anchor[1])) {
		first, last, hasLast := strings.Cut(anchor[1:], "-L")
		start, valid := parseNumber(first)
		if !hasLast {
			return anchor, valid
		}
		end, endValid := parseNumber(last)
		return anchor, valid && endValid && start <= end
	}
	return anchor, true
}

func decodePath(parts []string) ([]string, bool) {
	var path []string
	if len(parts) != 0 {
		path = make([]string, len(parts))
	}
	for i, raw := range parts {
		part, ok := decodeSegment(raw)
		if !ok {
			return nil, false
		}
		path[i] = part
	}
	return path, true
}

func decodeSegment(raw string) (string, bool) {
	value, ok := decodeValue(raw, false)
	return value, ok && value != "" && value != "." && value != ".." && !strings.Contains(value, ":")
}

// decodeValue expects delimiters to have already been split from the wire value.
// Client query values can contain RFC 3986 query bytes and nested escapes.
func decodeValue(raw string, clientQuery bool) (string, bool) {
	var value strings.Builder
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b == '%' {
			if i+2 >= len(raw) {
				return "", false
			}
			hi, lo := hexDigit(raw[i+1]), hexDigit(raw[i+2])
			if hi < 0 || lo < 0 {
				return "", false
			}
			b = byte(hi<<4 | lo)
			if !clientQuery && (b == '-' || b == '/' || b == '\\' || b == '%') {
				return "", false
			}
			i += 2
		} else if !isUnreserved(b) && !(clientQuery && strings.ContainsRune("!$'()*+,;=:@/?", rune(b))) {
			return "", false
		}
		value.WriteByte(b)
	}
	decoded := value.String()
	if !utf8.ValidString(decoded) {
		return "", false
	}
	for _, r := range decoded {
		if unicode.IsControl(r) && !(clientQuery && (r == '\r' || r == '\n' || r == '\t')) {
			return "", false
		}
	}
	return decoded, true
}

func isSlug(s string, local bool) bool {
	if s == "" || !isAlnum(s[0]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isUnreserved(s[i]) || (s[i] >= 'A' && s[i] <= 'Z') || (s[i] == '~' && !local) {
			return false
		}
	}
	return true
}

func parseNumber(s string) (int64, bool) {
	if !isDecimal(s) || s[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n <= maxNumber
}

func parseTaskID(s string) (string, int64, bool) {
	prefix, raw, hasPrefix := strings.Cut(s, "-")
	if !hasPrefix {
		n, ok := parseNumber(s)
		return "", n, ok
	}
	if len(prefix) < 2 || len(prefix) > 10 || prefix == "MAIL" || prefix[0] < 'A' || prefix[0] > 'Z' {
		return "", 0, false
	}
	for i := 1; i < len(prefix); i++ {
		if !isDigit(prefix[i]) && (prefix[i] < 'A' || prefix[i] > 'Z') {
			return "", 0, false
		}
	}
	n, ok := parseNumber(raw)
	return prefix, n, ok
}

func isOID(s string) bool { return isHex(s, 40) || isHex(s, 64) }

func isUUID(s string) bool {
	return hasUUIDShape(s) && s != "00000000-0000-0000-0000-000000000000"
}

func hasUUIDShape(s string) bool {
	return len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' &&
		isHex(s[:8], 8) && isHex(s[9:13], 4) && isHex(s[14:18], 4) &&
		isHex(s[19:23], 4) && isHex(s[24:], 12)
}

func isHex(s string, size int) bool {
	if len(s) != size {
		return false
	}
	for i := 0; i < len(s); i++ {
		if hexDigit(s[i]) < 0 {
			return false
		}
	}
	return true
}

func hexDigit(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return int(b-'A') + 10
	default:
		return -1
	}
}

func isDecimal(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return false
		}
	}
	return s != ""
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isAlnum(b byte) bool { return isDigit(b) || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
func isUnreserved(b byte) bool {
	return isAlnum(b) || b == '-' || b == '.' || b == '_' || b == '~'
}

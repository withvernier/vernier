package vernieruri

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxActionURIBytes = 64 * 1024

// ParseAction parses a macOS client action. OAuth code and state must be
// handled as transient data by the caller.
func ParseAction(raw string) (ActionURI, error) {
	wire, ok := splitURI(raw, maxActionURIBytes)
	if !ok || wire.scheme != "vernier" || wire.path != "" || wire.hasFragment {
		return ActionURI{}, InvalidURI
	}
	action := ActionURI{Kind: ActionKind(strings.ToLower(wire.authority))}
	switch action.Kind {
	case ActionShow, ActionSearch, ActionNew:
		if wire.hasQuery && !eachPair(wire.query, action.parseField) {
			return ActionURI{}, InvalidURI
		}
	case ActionOpen:
		key, value, ok := strings.Cut(wire.query, "=")
		if !ok || key != "uri" || strings.Contains(value, "&") {
			return ActionURI{}, InvalidURI
		}
		nested, ok := decodeValue(value, true)
		if !ok {
			return ActionURI{}, InvalidURI
		}
		parsed, err := Parse(nested)
		if err != nil {
			return ActionURI{}, err
		}
		action.Target = &parsed
	case ActionAuthCallback:
		if !wire.hasQuery || !eachPair(wire.query, action.parseField) || action.State == "" ||
			((action.Code == "") == (action.Error == "")) {
			return ActionURI{}, InvalidURI
		}
	default:
		return ActionURI{}, InvalidURI
	}
	return action, nil
}

func (action *ActionURI) parseField(key, raw string) bool {
	value, ok := decodeValue(raw, true)
	if !ok {
		return false
	}
	switch action.Kind {
	case ActionAuthCallback:
		if value == "" || strings.ContainsFunc(value, unicode.IsSpace) {
			return false
		}
		switch key {
		case "state":
			action.State = value
		case "code":
			action.Code = value
		case "error":
			if !isOAuthError(value) {
				return false
			}
			action.Error = value
		default:
			return false
		}
	case ActionShow, ActionSearch, ActionNew:
		if key == "project" {
			action.Project = value
			return isProjectKey(value)
		}
		if action.Kind != ActionNew {
			return false
		}
		switch key {
		case "title":
			action.Title = value
			return utf8.RuneCountInString(value) <= 160 && !strings.ContainsFunc(value, unicode.IsControl)
		case "body":
			action.Body = value
		default:
			return false
		}
	}
	return true
}

func isOAuthError(value string) bool {
	switch value {
	case "invalid_request", "unauthorized_client", "access_denied", "unsupported_response_type",
		"invalid_scope", "server_error", "temporarily_unavailable":
		return true
	default:
		return false
	}
}

func isProjectKey(value string) bool {
	return isHex(value, 64) && strings.ToLower(value) == value
}

// ParseLegacy parses supported historical aliases for their original entry
// points. The caller resolves them under the authenticated project or scope.
func ParseLegacy(raw string) (LegacyAlias, error) {
	wire, ok := splitURI(raw, MaxURIBytes)
	if !ok || wire.path == "" {
		return LegacyAlias{}, InvalidURI
	}
	parts := strings.Split(wire.path[1:], "/")
	if wire.scheme == "vernier" && slices.Contains(parts, "-") {
		return LegacyAlias{}, InvalidURI
	}
	var alias LegacyAlias
	host := strings.ToLower(wire.authority)
	switch {
	case wire.scheme == "rag":
		alias, ok = parseLegacyRAG(wire, parts)
	case (wire.scheme == "vernier" || wire.scheme == "viking") && host == "resources":
		alias, ok = parseLegacyResource(wire, parts)
	case wire.scheme == "vernier" && host == "task":
		alias, ok = parseLegacyTask(wire, parts)
	case wire.scheme == "vernier" && host == "results":
		var parsed ParsedURI
		ok = !wire.hasQuery && !wire.hasFragment && parseRevisionResource(append([]string{"results"}, parts...), &parsed)
		alias = LegacyAlias{Kind: LegacyResult, ObjectID: parsed.ObjectID, Revision: parsed.Revision}
	default:
		ok = false
	}
	if !ok {
		return LegacyAlias{}, InvalidURI
	}
	return alias, nil
}

func parseLegacyRAG(wire wireURI, parts []string) (LegacyAlias, bool) {
	alias := LegacyAlias{Kind: LegacyRAG, ObjectID: ObjectID{Key: wire.authority}}
	if wire.hasQuery || !isAlnum(wire.authority[0]) {
		return alias, false
	}
	for i := 0; i < len(wire.authority); i++ {
		if !isUnreserved(wire.authority[i]) {
			return alias, false
		}
	}
	var ok bool
	alias.ObjectID.Path, ok = decodePath(parts)
	if ok && wire.hasFragment {
		alias.Fragment, ok = parseFragment(wire.fragment)
	}
	return alias, ok
}

func parseLegacyResource(wire wireURI, parts []string) (LegacyAlias, bool) {
	alias := LegacyAlias{Kind: LegacyResources, Scope: parts[0]}
	if wire.scheme == "viking" {
		alias.Kind = LegacyViking
	}
	if wire.hasQuery || wire.hasFragment || strings.Contains(strings.ToLower(wire.path), "%2e") {
		return alias, false
	}
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
		alias.ScopeOnly = true
	}
	if len(parts) == 0 || (alias.Scope != "git" && alias.Scope != "local") {
		return alias, false
	}
	keys, ok := decodePath(parts[1:])
	if !ok {
		return alias, false
	}
	if alias.Scope == "git" {
		if len(keys) == 0 {
			return alias, false
		}
		alias.RepoKey, keys = keys[0], keys[1:]
	}
	if len(keys) == 0 {
		// A bare validated git repo key is also used as a tree scope.
		alias.ScopeOnly = alias.ScopeOnly || alias.Scope == "git"
		return alias, alias.ScopeOnly
	}
	alias.ObjectID.Path = keys
	return alias, true
}

func parseLegacyTask(wire wireURI, parts []string) (LegacyAlias, bool) {
	alias := LegacyAlias{Kind: LegacyTask}
	if len(parts) != 1 || wire.hasFragment {
		return alias, false
	}
	var ok bool
	alias.ObjectID.Number, ok = parseNumber(parts[0])
	if !ok {
		return alias, false
	}
	if wire.hasQuery {
		ok = eachPair(wire.query, func(key, raw string) bool {
			project, ok := decodeValue(raw, true)
			alias.Project = project
			return key == "project" && ok && isProjectKey(project)
		})
	}
	return alias, ok
}

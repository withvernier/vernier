package routes

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"vernier/internal/desk/deskkit"
)

func compileACLRule(rule RouteACLRule) (compiledACLRule, error) {
	if !isValidACLMethod(rule.Method) {
		return compiledACLRule{}, fmt.Errorf("invalid ACL HTTP method %q", rule.Method)
	}
	if (rule.Path == "") == (rule.PathPrefix == "") {
		return compiledACLRule{}, errors.New("ACL rule must set exactly one of Path or PathPrefix")
	}
	roles, roleSet, err := validateAllowedRoles(rule.AllowedRoles)
	if err != nil {
		return compiledACLRule{}, err
	}

	compiled := compiledACLRule{
		method:       rule.Method,
		path:         rule.Path,
		prefix:       rule.PathPrefix,
		allowedRoles: roles,
		roleSet:      roleSet,
		minAccess:    rule.MinAccess,
	}
	if rule.Path != "" {
		segs, canonical, err := parseACLPath(rule.Path)
		if err != nil {
			return compiledACLRule{}, err
		}
		compiled.segments = segs
		compiled.canonicalKey = "path:" + canonical
	} else {
		parts, err := parseACLPrefix(rule.PathPrefix)
		if err != nil {
			return compiledACLRule{}, err
		}
		compiled.prefixParts = parts
		compiled.canonicalKey = "prefix:" + rule.PathPrefix
	}
	if err := compileExcludePaths(&compiled, rule.ExcludePaths); err != nil {
		return compiledACLRule{}, err
	}
	if err := checkReservedBoundary(compiled); err != nil {
		return compiledACLRule{}, err
	}
	return compiled, nil
}

func compileExcludePaths(compiled *compiledACLRule, raw []string) error {
	if len(raw) == 0 {
		return nil
	}
	set := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		segs, _, err := parseACLPath(p)
		if err != nil {
			return fmt.Errorf("invalid ExcludePaths entry %q: %w", p, err)
		}
		for _, s := range segs {
			if s.isParam {
				return fmt.Errorf("ExcludePaths entry %q must be a literal path without placeholders", p)
			}
		}
		if !compiled.matches(p) {
			return fmt.Errorf("ExcludePaths entry %q is not matched by rule %s %s", p, compiled.method, compiled.patternDisplay())
		}
		if !set[p] {
			set[p] = true
			out = append(out, p)
		}
	}
	slices.Sort(out)
	compiled.excludePaths = out
	compiled.excludeSet = set
	return nil
}

func isValidACLMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func validateAllowedRoles(roles []deskkit.PrincipalRole) ([]deskkit.PrincipalRole, map[deskkit.PrincipalRole]bool, error) {
	if len(roles) == 0 {
		return nil, nil, errors.New("ACL rule must declare non-empty AllowedRoles")
	}
	roleSet := make(map[deskkit.PrincipalRole]bool, len(roles))
	normalized := make([]deskkit.PrincipalRole, 0, len(roles))
	for _, role := range roles {
		switch role {
		case deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector:
			if !roleSet[role] {
				roleSet[role] = true
				normalized = append(normalized, role)
			}
		default:
			return nil, nil, fmt.Errorf("invalid or disallowed ACL role %q", role)
		}
	}
	slices.Sort(normalized)
	return normalized, roleSet, nil
}

func isSafeAPIRequestPath(reqPath string) bool {
	if !strings.HasPrefix(reqPath, "/api/") {
		return false
	}
	if strings.Contains(reqPath, "..") || strings.Contains(reqPath, "//") {
		return false
	}
	return !strings.ContainsAny(reqPath, " \t\r\n?#\\")
}

func parseACLPath(raw string) ([]routeSegment, string, error) {
	if !isSafeAPIRequestPath(raw) || strings.Contains(raw, "*") {
		return nil, "", fmt.Errorf("invalid ACL path %q", raw)
	}
	if strings.HasSuffix(raw, "/") {
		return nil, "", fmt.Errorf("ACL Path %q must not end with '/'; use PathPrefix for subtrees", raw)
	}
	parts := strings.Split(strings.TrimPrefix(raw, "/"), "/")
	if len(parts) < 2 || parts[0] != "api" || parts[1] == "" {
		return nil, "", fmt.Errorf("ACL path %q must include a feature segment under /api/", raw)
	}
	segs := make([]routeSegment, len(parts))
	canonicalParts := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			return nil, "", fmt.Errorf("ACL path %q contains empty segment", raw)
		}
		if strings.ContainsAny(part, "{}") {
			if i == 1 {
				return nil, "", fmt.Errorf("ACL path %q cannot use placeholder as top-level /api/ segment", raw)
			}
			if !isValidPathParam(part) {
				return nil, "", fmt.Errorf("ACL path %q has invalid placeholder %q", raw, part)
			}
			segs[i] = routeSegment{isParam: true}
			canonicalParts[i] = "{}"
			continue
		}
		segs[i] = routeSegment{literal: part}
		canonicalParts[i] = part
	}
	return segs, "/" + strings.Join(canonicalParts, "/"), nil
}

func parseACLPrefix(raw string) ([]string, error) {
	if !isSafeAPIRequestPath(raw) || strings.ContainsAny(raw, "*{}") {
		return nil, fmt.Errorf("invalid ACL PathPrefix %q", raw)
	}
	if !strings.HasSuffix(raw, "/") || raw == "/api/" {
		return nil, fmt.Errorf("ACL PathPrefix %q must end with '/' and include a feature segment under /api/", raw)
	}
	parts := strings.Split(strings.Trim(raw, "/"), "/")
	if len(parts) < 2 || parts[0] != "api" || parts[1] == "" {
		return nil, fmt.Errorf("ACL PathPrefix %q must include a feature segment under /api/", raw)
	}
	return parts, nil
}

func isValidPathParam(seg string) bool {
	if len(seg) < 3 || seg[0] != '{' || seg[len(seg)-1] != '}' {
		return false
	}
	for _, r := range seg[1 : len(seg)-1] {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func checkReservedBoundary(rule compiledACLRule) error {
	operatorOnlyExact := []string{
		"/api/coordinator",
		"/api/git/merge",
		"/api/git/merge-batch",
		"/api/git/merge-batch/plan",
		"/api/decisions/batch",
		"/api/runners",
		"/api/pair",
		"/api/sync/snapshot",
		"/api/plugins",
		"/api/config/effective",
		"/api/auth/tokens",
		"/api/auth/members",
		"/api/auth/git-secrets",
	}
	operatorOnlyPrefixes := []string{
		"/api/coordinator/",
		"/api/runners/",
		"/api/pair/",
		"/api/plugins/",
		"/api/backup/",
		"/api/auth/tokens/",
		"/api/auth/members/",
	}

	hasNonOperator := rule.roleSet[deskkit.RoleAgent] || rule.roleSet[deskkit.RoleConnector]
	if hasNonOperator {
		for _, exact := range operatorOnlyExact {
			if ruleIntersectsExact(rule, exact) {
				return fmt.Errorf("ACL rule %s %s cannot grant non-operator access to reserved route %s",
					rule.method, rule.patternDisplay(), exact)
			}
		}
		for _, pfx := range operatorOnlyPrefixes {
			if ruleIntersectsPrefix(rule, pfx) {
				return fmt.Errorf("ACL rule %s %s cannot grant non-operator access under reserved prefix %s",
					rule.method, rule.patternDisplay(), pfx)
			}
		}
	}
	if rule.roleSet[deskkit.RoleAgent] && ruleIntersectsExact(rule, "/api/ingest") {
		return fmt.Errorf("ACL rule %s %s cannot grant agent access to /api/ingest",
			rule.method, rule.patternDisplay())
	}
	return nil
}

func ruleIntersectsExact(rule compiledACLRule, exact string) bool {
	return rule.matches(exact)
}

func ruleIntersectsPrefix(rule compiledACLRule, pfx string) bool {
	pfxParts := strings.Split(strings.Trim(pfx, "/"), "/")
	probe := compiledACLRule{method: rule.method, prefix: pfx, prefixParts: pfxParts}
	return aclRulesOverlap(rule, probe)
}

func isExactLiteralRule(r compiledACLRule) bool {
	if r.prefix != "" || r.path == "" {
		return false
	}
	for _, s := range r.segments {
		if s.isParam {
			return false
		}
	}
	return true
}

func aclRulesOverlap(a, b compiledACLRule) bool {
	if a.method != b.method {
		return false
	}
	if isExactLiteralRule(a) && b.excludeSet[a.path] {
		return false
	}
	if isExactLiteralRule(b) && a.excludeSet[b.path] {
		return false
	}
	if a.prefix != "" && b.prefix != "" {
		return strings.HasPrefix(a.prefix, b.prefix) || strings.HasPrefix(b.prefix, a.prefix)
	}
	if a.prefix == "" && b.prefix == "" {
		if len(a.segments) != len(b.segments) {
			return false
		}
		for i := range a.segments {
			if !a.segments[i].isParam && !b.segments[i].isParam && a.segments[i].literal != b.segments[i].literal {
				return false
			}
		}
		return true
	}
	pathRule, prefixRule := a, b
	if a.prefix != "" {
		pathRule, prefixRule = b, a
	}
	if len(pathRule.segments) <= len(prefixRule.prefixParts) {
		return false
	}
	for i, lit := range prefixRule.prefixParts {
		if !pathRule.segments[i].isParam && pathRule.segments[i].literal != lit {
			return false
		}
	}
	return true
}

func (r compiledACLRule) patternDisplay() string {
	if r.path != "" {
		return r.path
	}
	return r.prefix + "*"
}

func (r compiledACLRule) matches(reqPath string) bool {
	if r.excludeSet[reqPath] {
		return false
	}
	if r.prefix != "" {
		return strings.HasPrefix(reqPath, r.prefix)
	}
	if strings.HasSuffix(reqPath, "/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(reqPath, "/"), "/")
	if len(parts) != len(r.segments) {
		return false
	}
	for i, seg := range r.segments {
		if !seg.isParam && parts[i] != seg.literal {
			return false
		}
	}
	return true
}

func operatorSatisfiesAccessLevel(p deskkit.Principal, level OperatorAccessLevel) bool {
	switch level {
	case AccessAdmin:
		return p.CanAdmin()
	case AccessMaintainer:
		return p.CanReviewOrMerge()
	case AccessMember:
		return !p.IsViewer()
	default:
		return true
	}
}

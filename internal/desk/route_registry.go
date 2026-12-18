package desk

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"
)

// FeatureAPIMount mounts typed Huma v2 endpoints for a self-contained feature module.
type FeatureAPIMount func(huma.API, *App)

// FeatureMuxMount mounts raw net/http handlers under /api/ for a feature module.
type FeatureMuxMount func(*http.ServeMux, *App)

// RouteACLRule declares an explicit role allowlist for a registered /api/ route.
// Exactly one of Path or PathPrefix must be set.
// Path matches exact paths (e.g. "/api/demo/items") or single-segment templates
// (e.g. "/api/demo/{id}" or "/api/demo/{id}/status").
// PathPrefix matches a trailing-slash feature subtree (e.g. "/api/demo/").
type RouteACLRule struct {
	Method       string
	Path         string
	PathPrefix   string
	AllowedRoles []PrincipalRole
}

type routeSegment struct {
	literal string
	isParam bool
}

type compiledACLRule struct {
	method       string
	path         string
	prefix       string
	canonicalKey string
	segments     []routeSegment
	prefixParts  []string
	allowedRoles []PrincipalRole
	roleSet      map[PrincipalRole]bool
}

// RouteRegistry stores modular feature HTTP/Huma mounts and explicit deny-by-default ACL rules.
type RouteRegistry struct {
	mu       sync.RWMutex
	apiHooks map[string]FeatureAPIMount
	muxHooks map[string]FeatureMuxMount
	aclRules []compiledACLRule
}

// NewRouteRegistry creates an isolated empty RouteRegistry instance.
func NewRouteRegistry() *RouteRegistry {
	return &RouteRegistry{
		apiHooks: make(map[string]FeatureAPIMount),
		muxHooks: make(map[string]FeatureMuxMount),
	}
}

var defaultRouteRegistry = NewRouteRegistry()

// RegisterFeatureAPI registers a named Huma v2 mount hook in the default registry.
// It panics on invalid or duplicate registrations so startup fails closed.
func RegisterFeatureAPI(name string, mount func(huma.API, *App)) {
	if err := defaultRouteRegistry.RegisterAPI(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

// RegisterFeatureMux registers a named raw http.ServeMux mount hook in the default registry.
// It panics on invalid or duplicate registrations so startup fails closed.
func RegisterFeatureMux(name string, mount func(*http.ServeMux, *App)) {
	if err := defaultRouteRegistry.RegisterMux(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

// RegisterRouteACL registers an explicit role allowlist rule in the default registry.
// It panics on empty roles, invalid paths, boundary violations, or conflicting rules.
func RegisterRouteACL(rule RouteACLRule) {
	if err := defaultRouteRegistry.RegisterACL(rule); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

func applyRegisteredFeatureRoutes(api huma.API, mux *http.ServeMux, a *App) {
	defaultRouteRegistry.ApplyRoutes(api, mux, a)
}

func featureMuxDispatchMiddleware(mux *http.ServeMux) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if mux != nil && strings.HasPrefix(r.URL.Path, "/api/") {
				if _, pattern := mux.Handler(r); isValidFeatureMuxPattern(pattern) {
					mux.ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isValidFeatureMuxPattern(pattern string) bool {
	if pattern == "" {
		return false
	}
	pathPart := pattern
	if _, after, ok := strings.Cut(pattern, " "); ok {
		pathPart = strings.TrimSpace(after)
	}
	if !strings.HasPrefix(pathPart, "/api/") || pathPart == "/api/" {
		return false
	}
	rest := strings.TrimPrefix(pathPart, "/api/")
	first, _, _ := strings.Cut(rest, "/")
	return first != "" && !strings.ContainsAny(first, "{}")
}

// RegisterAPI registers a named Huma v2 feature mount hook.
func (r *RouteRegistry) RegisterAPI(name string, mount FeatureAPIMount) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return errors.New("feature API name must be non-empty without surrounding whitespace")
	}
	if mount == nil {
		return fmt.Errorf("feature API %q mount callback must not be nil", name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.apiHooks[name]; exists {
		return fmt.Errorf("duplicate feature API registration %q", name)
	}
	r.apiHooks[name] = mount
	return nil
}

// RegisterMux registers a named raw http.ServeMux feature mount hook.
func (r *RouteRegistry) RegisterMux(name string, mount FeatureMuxMount) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return errors.New("feature mux name must be non-empty without surrounding whitespace")
	}
	if mount == nil {
		return fmt.Errorf("feature mux %q mount callback must not be nil", name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.muxHooks[name]; exists {
		return fmt.Errorf("duplicate feature mux registration %q", name)
	}
	r.muxHooks[name] = mount
	return nil
}

// RegisterACL validates and registers an explicit role allowlist rule.
func (r *RouteRegistry) RegisterACL(rule RouteACLRule) error {
	compiled, err := compileACLRule(rule)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.aclRules {
		if aclRulesOverlap(existing, compiled) {
			return fmt.Errorf("conflicting ACL rule %s %s overlaps with %s %s",
				compiled.method, compiled.patternDisplay(), existing.method, existing.patternDisplay())
		}
	}
	r.aclRules = append(r.aclRules, compiled)
	slices.SortFunc(r.aclRules, func(a, b compiledACLRule) int {
		if c := strings.Compare(a.method, b.method); c != 0 {
			return c
		}
		return strings.Compare(a.canonicalKey, b.canonicalKey)
	})
	return nil
}

// Authorize checks registered ACL rules for the given role, method, and request path.
// It returns matched=false when no rule matches so callers preserve deny-by-default.
func (r *RouteRegistry) Authorize(role PrincipalRole, method, reqPath string) (allowed bool, matched bool) {
	if !isSafeAPIRequestPath(reqPath) {
		return false, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, rule := range r.aclRules {
		if rule.method != method || !rule.matches(reqPath) {
			continue
		}
		if role == RoleUnknown {
			return false, true
		}
		return rule.roleSet[role], true
	}
	return false, false
}

// ApplyRoutes invokes all registered API and mux mount hooks in deterministic sorted name order.
func (r *RouteRegistry) ApplyRoutes(api huma.API, mux *http.ServeMux, a *App) {
	r.mu.RLock()
	apiNames := make([]string, 0, len(r.apiHooks))
	for name := range r.apiHooks {
		apiNames = append(apiNames, name)
	}
	slices.Sort(apiNames)
	apiMounts := make([]FeatureAPIMount, len(apiNames))
	for i, name := range apiNames {
		apiMounts[i] = r.apiHooks[name]
	}

	muxNames := make([]string, 0, len(r.muxHooks))
	for name := range r.muxHooks {
		muxNames = append(muxNames, name)
	}
	slices.Sort(muxNames)
	muxMounts := make([]FeatureMuxMount, len(muxNames))
	for i, name := range muxNames {
		muxMounts[i] = r.muxHooks[name]
	}
	r.mu.RUnlock()

	if api != nil {
		for _, mount := range apiMounts {
			mount(api, a)
		}
	}
	if mux != nil {
		for _, mount := range muxMounts {
			mount(mux, a)
		}
	}
}

// APINames returns registered Huma feature hook names in sorted order.
func (r *RouteRegistry) APINames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.apiHooks))
	for name := range r.apiHooks {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// MuxNames returns registered ServeMux feature hook names in sorted order.
func (r *RouteRegistry) MuxNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.muxHooks))
	for name := range r.muxHooks {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Rules returns a deterministic copy of all registered ACL rules.
func (r *RouteRegistry) Rules() []RouteACLRule {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RouteACLRule, len(r.aclRules))
	for i, rule := range r.aclRules {
		out[i] = RouteACLRule{
			Method:       rule.method,
			Path:         rule.path,
			PathPrefix:   rule.prefix,
			AllowedRoles: slices.Clone(rule.allowedRoles),
		}
	}
	return out
}

// Reset clears all hooks and ACL rules on this registry instance.
func (r *RouteRegistry) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.apiHooks = make(map[string]FeatureAPIMount)
	r.muxHooks = make(map[string]FeatureMuxMount)
	r.aclRules = nil
}

// resetRouteRegistryForTest snapshots and clears the default registry, returning a restore function.
func resetRouteRegistryForTest() func() {
	defaultRouteRegistry.mu.Lock()
	savedAPI := make(map[string]FeatureAPIMount, len(defaultRouteRegistry.apiHooks))
	for k, v := range defaultRouteRegistry.apiHooks {
		savedAPI[k] = v
	}
	savedMux := make(map[string]FeatureMuxMount, len(defaultRouteRegistry.muxHooks))
	for k, v := range defaultRouteRegistry.muxHooks {
		savedMux[k] = v
	}
	savedACL := slices.Clone(defaultRouteRegistry.aclRules)
	defaultRouteRegistry.apiHooks = make(map[string]FeatureAPIMount)
	defaultRouteRegistry.muxHooks = make(map[string]FeatureMuxMount)
	defaultRouteRegistry.aclRules = nil
	defaultRouteRegistry.mu.Unlock()

	return func() {
		defaultRouteRegistry.mu.Lock()
		defaultRouteRegistry.apiHooks = savedAPI
		defaultRouteRegistry.muxHooks = savedMux
		defaultRouteRegistry.aclRules = savedACL
		defaultRouteRegistry.mu.Unlock()
	}
}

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
	if err := checkReservedBoundary(compiled); err != nil {
		return compiledACLRule{}, err
	}
	return compiled, nil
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

func validateAllowedRoles(roles []PrincipalRole) ([]PrincipalRole, map[PrincipalRole]bool, error) {
	if len(roles) == 0 {
		return nil, nil, errors.New("ACL rule must declare non-empty AllowedRoles")
	}
	roleSet := make(map[PrincipalRole]bool, len(roles))
	normalized := make([]PrincipalRole, 0, len(roles))
	for _, role := range roles {
		switch role {
		case RoleOperator, RoleAgent, RoleConnector:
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
	operatorOnlyExact := []string{"/api/coordinator", "/api/git/merge", "/api/git/merge-batch", "/api/decisions/batch", "/api/runners", "/api/pair", "/api/sync/snapshot"}
	operatorOnlyPrefixes := []string{"/api/coordinator/", "/api/runners/", "/api/pair/"}

	hasNonOperator := rule.roleSet[RoleAgent] || rule.roleSet[RoleConnector]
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
	if rule.roleSet[RoleAgent] && ruleIntersectsExact(rule, "/api/ingest") {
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

func aclRulesOverlap(a, b compiledACLRule) bool {
	if a.method != b.method {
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

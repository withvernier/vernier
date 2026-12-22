package routes

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

// FeatureAPIMount mounts typed Huma v2 endpoints for a self-contained feature module.
type FeatureAPIMount[Host any] func(huma.API, Host)

// FeatureMuxMount mounts raw net/http handlers under /api/ for a feature module.
type FeatureMuxMount[Host any] func(*http.ServeMux, Host)

// OperatorAccessLevel defines the minimum remote project role required for RoleOperator.
type OperatorAccessLevel int

const (
	AccessViewer OperatorAccessLevel = iota
	AccessMember
	AccessMaintainer
	AccessAdmin
)

// RouteACLRule declares an explicit role allowlist for a registered /api/ route.
// Exactly one of Path or PathPrefix must be set.
// Path matches exact paths (e.g. "/api/demo/items") or single-segment templates
// (e.g. "/api/demo/{id}" or "/api/demo/{id}/status").
// PathPrefix matches a trailing-slash feature subtree (e.g. "/api/demo/").
type RouteACLRule struct {
	Method       string
	Path         string
	PathPrefix   string
	ExcludePaths []string
	AllowedRoles []deskkit.PrincipalRole
	MinAccess    OperatorAccessLevel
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
	excludePaths []string
	excludeSet   map[string]bool
	allowedRoles []deskkit.PrincipalRole
	roleSet      map[deskkit.PrincipalRole]bool
	minAccess    OperatorAccessLevel
}

// RouteRegistry stores modular feature HTTP/Huma mounts and explicit deny-by-default ACL rules.
type RouteRegistry[Host any] struct {
	mu       sync.RWMutex
	apiHooks map[string]FeatureAPIMount[Host]
	muxHooks map[string]FeatureMuxMount[Host]
	aclRules []compiledACLRule
}

// NewRouteRegistry creates an isolated empty RouteRegistry[Host] instance.
func NewRouteRegistry[Host any]() *RouteRegistry[Host] {
	return &RouteRegistry[Host]{
		apiHooks: make(map[string]FeatureAPIMount[Host]),
		muxHooks: make(map[string]FeatureMuxMount[Host]),
	}
}

func DispatchMiddleware(mux *http.ServeMux) func(http.Handler) http.Handler {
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
func (r *RouteRegistry[Host]) RegisterAPI(name string, mount FeatureAPIMount[Host]) error {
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
func (r *RouteRegistry[Host]) RegisterMux(name string, mount FeatureMuxMount[Host]) error {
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
func (r *RouteRegistry[Host]) RegisterACL(rule RouteACLRule) error {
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

// MustRegisterAPI registers a named Huma v2 mount hook or panics on invalid config.
func (r *RouteRegistry[Host]) MustRegisterAPI(name string, mount FeatureAPIMount[Host]) {
	if err := r.RegisterAPI(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

// MustRegisterMux registers a named raw http.ServeMux mount hook or panics on invalid config.
func (r *RouteRegistry[Host]) MustRegisterMux(name string, mount FeatureMuxMount[Host]) {
	if err := r.RegisterMux(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

// MustRegisterACL registers an ACL rule or panics on invalid or conflicting config.
func (r *RouteRegistry[Host]) MustRegisterACL(rule RouteACLRule) {
	if err := r.RegisterACL(rule); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

// Authorize checks registered ACL rules for the given role, method, and request path.
// It returns matched=false when no rule matches so callers preserve deny-by-default.
func (r *RouteRegistry[Host]) Authorize(role deskkit.PrincipalRole, method, reqPath string) (allowed bool, matched bool) {
	if !isSafeAPIRequestPath(reqPath) {
		return false, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, rule := range r.aclRules {
		if rule.method != method || !rule.matches(reqPath) {
			continue
		}
		if role == deskkit.RoleUnknown {
			return false, true
		}
		return rule.roleSet[role], true
	}
	return false, false
}

// CanAccess enforces strict deny-by-default authorization for every role, including RoleOperator.
func (r *RouteRegistry[Host]) CanAccess(role deskkit.PrincipalRole, method, reqPath string) bool {
	if r == nil {
		return false
	}
	allowed, matched := r.Authorize(role, method, reqPath)
	return matched && allowed
}

// AuthorizePrincipal checks registered ACL rules and, in remote mode, enforces RBAC
// project role levels (admin/maintainer/member/viewer) for RoleOperator principals.
func (r *RouteRegistry[Host]) AuthorizePrincipal(p deskkit.Principal, method, reqPath string, remote bool) (allowed bool, matched bool) {
	if !isSafeAPIRequestPath(reqPath) {
		return false, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, rule := range r.aclRules {
		if rule.method != method || !rule.matches(reqPath) {
			continue
		}
		if p.Role == deskkit.RoleUnknown || !rule.roleSet[p.Role] {
			return false, true
		}
		if remote && p.IsOperator() {
			return operatorSatisfiesAccessLevel(p, rule.minAccess), true
		}
		return true, true
	}
	return false, false
}

// CanAccessPrincipal enforces deny-by-default route ACL and remote RBAC checks for p.
func (r *RouteRegistry[Host]) CanAccessPrincipal(p deskkit.Principal, method, reqPath string, remote bool) bool {
	if r == nil {
		return false
	}
	allowed, matched := r.AuthorizePrincipal(p, method, reqPath, remote)
	return matched && allowed
}

// ApplyRoutes invokes all registered API and mux mount hooks in deterministic sorted name order.
func (r *RouteRegistry[Host]) ApplyRoutes(api huma.API, mux *http.ServeMux, a Host) {
	r.mu.RLock()
	apiNames := make([]string, 0, len(r.apiHooks))
	for name := range r.apiHooks {
		apiNames = append(apiNames, name)
	}
	slices.Sort(apiNames)
	apiMounts := make([]FeatureAPIMount[Host], len(apiNames))
	for i, name := range apiNames {
		apiMounts[i] = r.apiHooks[name]
	}

	muxNames := make([]string, 0, len(r.muxHooks))
	for name := range r.muxHooks {
		muxNames = append(muxNames, name)
	}
	slices.Sort(muxNames)
	muxMounts := make([]FeatureMuxMount[Host], len(muxNames))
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
func (r *RouteRegistry[Host]) APINames() []string {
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
func (r *RouteRegistry[Host]) MuxNames() []string {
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
func (r *RouteRegistry[Host]) Rules() []RouteACLRule {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RouteACLRule, len(r.aclRules))
	for i, rule := range r.aclRules {
		out[i] = RouteACLRule{
			Method:       rule.method,
			Path:         rule.path,
			PathPrefix:   rule.prefix,
			ExcludePaths: slices.Clone(rule.excludePaths),
			AllowedRoles: slices.Clone(rule.allowedRoles),
			MinAccess:    rule.minAccess,
		}
	}
	return out
}

// Reset clears all hooks and ACL rules on this registry instance.
func (r *RouteRegistry[Host]) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.apiHooks = make(map[string]FeatureAPIMount[Host])
	r.muxHooks = make(map[string]FeatureMuxMount[Host])
	r.aclRules = nil
}

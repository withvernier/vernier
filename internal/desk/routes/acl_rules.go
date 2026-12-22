package routes

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"vernier/internal/desk/deskkit"
)

type aclRuleSpec struct {
	prefix       bool
	excludePaths []string
	roles        []deskkit.PrincipalRole
}

var (
	aclOperatorOnly   = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator}}
	aclOperatorAgent  = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent}}
	aclOperatorConn   = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleConnector}}
	aclAllRoles       = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector}}
	defaultACLRuleMap = map[string]aclRuleSpec{
		// Server mode and thin-client capability discovery (also readable unauthenticated).
		"GET /api/capabilities": aclAllRoles,

		// OpenAPI specification documents served by Huma.
		"GET /api/openapi.json":     aclOperatorAgent,
		"GET /api/openapi.yaml":     aclOperatorAgent,
		"GET /api/openapi-3.0.json": aclOperatorAgent,
		"GET /api/openapi-3.0.yaml": aclOperatorAgent,

		// Core mailbox state, events, actions, and command status.
		"GET /api/revision":         aclOperatorAgent,
		"GET /api/state":            aclOperatorAgent,
		"GET /api/day":              aclOperatorAgent,
		"GET /api/events":           aclOperatorAgent,
		"POST /api/action":          aclOperatorAgent,
		"GET /api/commands/{id}":    aclOperatorAgent,
		"GET /api/tasks/{id}":       aclOperatorAgent,
		"GET /api/letters/{id}":     aclOperatorAgent,
		"GET /api/reviews/{id}":     aclOperatorAgent,
		"POST /api/decisions/batch": aclOperatorOnly,
		"POST /api/ingest":          aclOperatorConn,

		// Git inspection, plan checks, hook checks, and merge endpoints.
		"GET /api/git/diff": aclOperatorAgent,
		"GET /api/git/file": aclOperatorOnly,
		"GET /api/git/{sha}": {
			excludePaths: []string{"/api/git/diff", "/api/git/file", "/api/git/merge", "/api/git/merge-batch"},
			roles:        aclOperatorAgent.roles,
		},
		"POST /api/git/merge":            aclOperatorOnly,
		"POST /api/git/merge-batch":      aclOperatorOnly,
		"POST /api/git/merge-batch/plan": aclOperatorOnly,
		"GET /api/agent/merge-checks":    aclOperatorAgent,
		"GET /api/plan-diff/{id}":        aclOperatorAgent,
		"GET /api/plan-check/{id}":       aclOperatorOnly,
		"POST /api/check-write":          aclOperatorAgent,
		"POST /api/check-outcome":        aclOperatorAgent,
		"GET /api/graph/http":            aclOperatorOnly,

		// Telemetry, optimization metrics, friction reports, and review artifacts.
		"GET /api/telemetry":                     aclOperatorAgent,
		"POST /api/telemetry":                    aclOperatorAgent,
		"POST /api/telemetry/event":              aclOperatorAgent,
		"GET /api/metrics/optimization":          aclOperatorAgent,
		"GET /api/metrics/otel":                  aclOperatorAgent,
		"GET /api/reports/activity-timeline":     aclOperatorAgent,
		"POST /api/agent/friction":               aclOperatorAgent,
		"GET /api/agent/friction":                aclOperatorAgent,
		"POST /api/review-artifacts":             aclOperatorAgent,
		"GET /api/review-artifacts":              aclOperatorAgent,
		"GET /api/review-artifacts/{id}/content": aclOperatorAgent,

		// Search, knowledge catalog, zones, blobs, claims, and sync snapshot.
		"POST /api/search":               aclOperatorAgent,
		"POST /api/find":                 aclOperatorAgent,
		"POST /api/search/universal":     aclOperatorOnly,
		"GET /api/knowledge":             aclOperatorAgent,
		"GET /api/knowledge/doc":         aclOperatorAgent,
		"GET /api/zones":                 aclOperatorAgent,
		"POST /api/zones":                aclOperatorAgent,
		"POST /api/blobs":                aclOperatorAgent,
		"GET /api/blobs/{sha256}":        aclOperatorAgent,
		"GET /api/claims":                aclOperatorAgent,
		"POST /api/claims":               aclOperatorOnly,
		"POST /api/claims/{id}/evidence": aclOperatorOnly,
		"POST /api/claims/{id}/draft":    aclOperatorOnly,
		"GET /api/sync/snapshot":         aclOperatorOnly,

		// Local RAG and scientific research routes.
		"GET /api/rag/sources":            aclOperatorAgent,
		"POST /api/rag/sources":           aclOperatorOnly,
		"DELETE /api/rag/sources/{key}":   aclOperatorOnly,
		"POST /api/rag/reindex":           aclOperatorOnly,
		"GET /api/rag/search":             aclOperatorAgent,
		"GET /api/rag/read":               aclOperatorAgent,
		"POST /api/rag/models/pull":       aclOperatorOnly,
		"POST /api/agent/research/search": aclOperatorAgent,
		"GET /api/agent/research/paper/":  {prefix: true, roles: aclOperatorAgent.roles},

		// Pull request preview, publish, sync, and remote API.
		"GET /api/pr/preview":                 aclOperatorOnly,
		"POST /api/pr/publish":                aclOperatorOnly,
		"POST /api/pr/sync":                   aclOperatorOnly,
		"POST /api/pr/remote/create":          aclOperatorOnly,
		"GET /api/pr/remote/status":           aclOperatorOnly,
		"POST /api/pr/remote/import-comments": aclOperatorOnly,

		// Project branch, workspace, and onboarding.
		"GET /api/project/branch":              aclOperatorAgent,
		"POST /api/project/branch":             aclOperatorOnly,
		"POST /api/workspace":                  aclOperatorOnly,
		"GET /api/onboarding/status":           aclOperatorOnly,
		"POST /api/onboarding/dismiss":         aclOperatorOnly,
		"POST /api/onboarding/init-repo":       aclOperatorOnly,
		"POST /api/onboarding/prepare-project": aclOperatorOnly,
		"POST /api/onboarding/setup-skills":    aclOperatorOnly,

		// Operator-only backup archive export, verification, and live restore.
		"GET /api/backup/export":   aclOperatorOnly,
		"POST /api/backup/verify":  aclOperatorOnly,
		"POST /api/backup/restore": aclOperatorOnly,

		// Hook binding, pair sessions, waves, OOB drift checks, and Desk runners.
		"GET /api/hook/binding":          aclOperatorAgent,
		"POST /api/pair/start":           aclOperatorOnly,
		"POST /api/pair/finish":          aclOperatorOnly,
		"POST /api/pair/abort":           aclOperatorOnly,
		"POST /api/waves/plan":           aclOperatorAgent,
		"POST /api/waves/spawn":          aclOperatorAgent,
		"GET /api/waves/{wave_id}":       aclOperatorAgent,
		"POST /api/oob/{id}/check-drift": aclOperatorAgent,
		"GET /api/runners":               aclOperatorOnly,
		"POST /api/runners/launch":       aclOperatorOnly,
		"POST /api/runners/{id}/stop":    aclOperatorOnly,

		// Agent coordinator views and bounded chronicle writes.
		"GET /api/agent/coordinator/intake":          aclOperatorAgent,
		"GET /api/agent/coordinator/intake/{id}":     aclOperatorAgent,
		"GET /api/agent/coordinator/fleet/status":    aclOperatorAgent,
		"GET /api/agent/coordinator/fleet/logs/{id}": aclOperatorAgent,
		"GET /api/agent/coordinator/journal":         aclOperatorAgent,
		"POST /api/agent/coordinator/journal":        aclOperatorAgent,
		"GET /api/agent/coordinator/journal/{id}":    aclOperatorAgent,

		// Operator-only coordinator control plane, autonomy, cards, chief, dispatches, intake, journal, runners.
		"GET /api/coordinator/status":                   aclOperatorOnly,
		"POST /api/coordinator/mode":                    aclOperatorOnly,
		"POST /api/coordinator/refresh":                 aclOperatorOnly,
		"POST /api/coordinator/stop-all":                aclOperatorOnly,
		"GET /api/coordinator/friction":                 aclOperatorOnly,
		"GET /api/coordinator/autonomy":                 aclOperatorOnly,
		"PUT /api/coordinator/autonomy":                 aclOperatorOnly,
		"POST /api/coordinator/autonomy/override":       aclOperatorOnly,
		"POST /api/coordinator/autonomy/undo":           aclOperatorOnly,
		"POST /api/coordinator/autonomy/veto":           aclOperatorOnly,
		"GET /api/coordinator/cards":                    aclOperatorOnly,
		"POST /api/coordinator/cards/{id}/decide":       aclOperatorOnly,
		"GET /api/coordinator/chief/status":             aclOperatorOnly,
		"GET /api/coordinator/chief/sessions":           aclOperatorOnly,
		"GET /api/coordinator/chief/turns":              aclOperatorOnly,
		"GET /api/coordinator/chief/stream":             aclOperatorOnly,
		"POST /api/coordinator/chief/wake":              aclOperatorOnly,
		"POST /api/coordinator/chief/session/reset":     aclOperatorOnly,
		"POST /api/coordinator/chief/turns/{id}/cancel": aclOperatorOnly,
		"POST /api/coordinator/dispatches/approve":      aclOperatorOnly,
		"POST /api/coordinator/dispatches/skip":         aclOperatorOnly,
		"GET /api/coordinator/dispatches/{id}/logs":     aclOperatorOnly,
		"POST /api/coordinator/dispatches/{id}/resume":  aclOperatorOnly,
		"POST /api/coordinator/dispatches/{id}/retry":   aclOperatorOnly,
		"POST /api/coordinator/dispatches/{id}/stop":    aclOperatorOnly,
		"GET /api/coordinator/intake":                   aclOperatorOnly,
		"GET /api/coordinator/intake/{id}":              aclOperatorOnly,
		"POST /api/coordinator/intake/enqueue":          aclOperatorOnly,
		"GET /api/coordinator/journal":                  aclOperatorOnly,
		"POST /api/coordinator/journal":                 aclOperatorOnly,
		"POST /api/coordinator/journal/digest":          aclOperatorOnly,
		"GET /api/coordinator/journal/{id}":             aclOperatorOnly,
		"POST /api/coordinator/journal/{id}/pin":        aclOperatorOnly,
		"GET /api/coordinator/runners":                  aclOperatorOnly,
		"PUT /api/coordinator/runners":                  aclOperatorOnly,
		"POST /api/coordinator/runners/{id}/dry-run":    aclOperatorOnly,
		"POST /api/coordinator/runs/{id}/exit-interview": aclOperatorOnly,
	}
)

// DefaultACLRules returns the complete declarative role allowlist for every
// Vernier Desk /api/* endpoint. Every role, including RoleOperator, is
// strictly deny-by-default unless explicitly listed here.
func DefaultACLRules() []RouteACLRule {
	keys := make([]string, 0, len(defaultACLRuleMap))
	for k := range defaultACLRuleMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	rules := make([]RouteACLRule, 0, len(keys))
	for _, k := range keys {
		method, target, _ := strings.Cut(k, " ")
		spec := defaultACLRuleMap[k]
		rule := RouteACLRule{
			Method:       method,
			ExcludePaths: slices.Clone(spec.excludePaths),
			AllowedRoles: slices.Clone(spec.roles),
		}
		if spec.prefix {
			rule.PathPrefix = target
		} else {
			rule.Path = target
		}
		rules = append(rules, rule)
	}
	return rules
}

// RegisterDefaultACL registers all default Desk ACL rules into reg.
func RegisterDefaultACL[Host any](reg *RouteRegistry[Host]) error {
	for _, rule := range DefaultACLRules() {
		if err := reg.RegisterACL(rule); err != nil {
			return fmt.Errorf("default ACL rule %s %s%s: %w", rule.Method, rule.Path, rule.PathPrefix, err)
		}
	}
	return nil
}

var (
	sharedDefaultACLOnce sync.Once
	sharedDefaultACL     *RouteRegistry[struct{}]
)

// DefaultACLRegistry returns a read-only compiled RouteRegistry containing DefaultACLRules.
func DefaultACLRegistry() *RouteRegistry[struct{}] {
	sharedDefaultACLOnce.Do(func() {
		reg := NewRouteRegistry[struct{}]()
		if err := RegisterDefaultACL(reg); err != nil {
			panic(fmt.Sprintf("desk default ACL registry: %v", err))
		}
		sharedDefaultACL = reg
	})
	return sharedDefaultACL
}

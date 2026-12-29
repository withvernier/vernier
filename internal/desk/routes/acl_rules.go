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
	minAccess    OperatorAccessLevel
}

var (
	aclOperatorOnly       = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator}}
	aclOperatorAdmin      = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator}, minAccess: AccessAdmin}
	aclOperatorMaintainer = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator}, minAccess: AccessMaintainer}
	aclOperatorAgent      = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent}}
	aclOperatorAgentWrite = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent}, minAccess: AccessMember}
	aclOperatorConn       = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleConnector}, minAccess: AccessMaintainer}
	aclConnectorOnly      = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleConnector}}
	aclAllRoles           = aclRuleSpec{roles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector}}
	defaultACLRuleMap     = map[string]aclRuleSpec{
		// Server mode, thin-client capability discovery, and OAuth2/OIDC auth endpoints.
		"GET /api/capabilities":               aclAllRoles,
		"GET /api/config/effective":           aclOperatorAdmin,
		"GET /api/auth/me":                    aclAllRoles,
		"GET /api/auth/login/{provider}":      aclAllRoles,
		"GET /api/auth/callback/{provider}":   aclAllRoles,
		"POST /api/auth/session":              aclAllRoles,
		"POST /api/auth/logout":               aclAllRoles,
		"GET /api/auth/tokens":                aclOperatorOnly,
		"POST /api/auth/tokens":               aclOperatorOnly,
		"DELETE /api/auth/tokens/{id}":        aclOperatorOnly,
		"GET /api/auth/members":               aclOperatorAdmin,
		"POST /api/auth/members":              aclOperatorAdmin,
		"DELETE /api/auth/members/{actor_id}": aclOperatorAdmin,
		"GET /api/auth/git-secrets":           aclOperatorOnly,
		"PUT /api/auth/git-secrets":           aclOperatorOnly,
		"DELETE /api/auth/git-secrets":        aclOperatorOnly,

		// OpenAPI specification documents served by Huma.
		"GET /api/openapi.json":     aclOperatorAgent,
		"GET /api/openapi.yaml":     aclOperatorAgent,
		"GET /api/openapi-3.0.json": aclOperatorAgent,
		"GET /api/openapi-3.0.yaml": aclOperatorAgent,

		// Core mailbox state, events, actions, and command status.
		"GET /api/revision":                aclOperatorAgent,
		"GET /api/state":                   aclOperatorAgent,
		"GET /api/actionability":           aclOperatorAgent,
		"GET /api/day":                     aclOperatorAgent,
		"GET /api/events":                  aclOperatorAgent,
		"POST /api/action":                 aclOperatorAgentWrite,
		"GET /api/commands/{id}":           aclOperatorAgent,
		"GET /api/tasks/{id}":              aclOperatorAgent,
		"GET /api/tasks/{id}/provenance":   aclOperatorAgent,
		"GET /api/letters/{id}":            aclOperatorAgent,
		"GET /api/reviews/{id}":            aclOperatorAgent,
		"GET /api/reviews/{id}/provenance": aclOperatorAgent,
		"POST /api/decisions/batch":        aclOperatorMaintainer,
		"POST /api/ingest":                 aclOperatorConn,

		// External signal delivery and operator revision history.
		"POST /api/signals":               aclConnectorOnly,
		"GET /api/signals":                aclOperatorOnly,
		"GET /api/signals/{id}/revisions": aclOperatorOnly,

		// Operator-curated shared context.
		"GET /api/shared-context/brief": aclOperatorOnly,
		"PUT /api/shared-context/brief": aclOperatorMaintainer,

		"GET /api/tasks/{id}/attention":                         aclOperatorAgent,
		"POST /api/tasks/{id}/attention/{attention_id}/resolve": aclOperatorAgentWrite,

		// Private operator hunk notes and tree-structured team review threads (ADR-0062, ADR-0063).
		// Enforces 2D IFC private = project-human-only: admin/maintainer in remote mode, local operator in local mode.
		"GET /api/tasks/{id}/hunk-notes":                    aclOperatorMaintainer,
		"POST /api/tasks/{id}/hunk-notes":                   aclOperatorMaintainer,
		"PATCH /api/tasks/{id}/hunk-notes/{note_id}":        aclOperatorMaintainer,
		"DELETE /api/tasks/{id}/hunk-notes/{note_id}":       aclOperatorMaintainer,
		"POST /api/tasks/{id}/hunk-notes/{note_id}/promote": aclOperatorMaintainer,

		// Ephemeral Read-only Review Subthread grounded on server facts (ADR-0063 §5).
		// Strictly operator/reviewer-only (admin/maintainer in remote mode, local operator in local mode).
		"POST /api/tasks/{id}/review-subthread": aclOperatorMaintainer,

		// Git inspection, plan checks, hook checks, and merge endpoints.
		"GET /api/git/diff": aclOperatorAgent,
		"GET /api/git/file": aclOperatorOnly,
		"GET /api/git/{sha}": {
			excludePaths: []string{"/api/git/diff", "/api/git/file", "/api/git/merge", "/api/git/merge-batch"},
			roles:        aclOperatorAgent.roles,
		},
		"POST /api/git/merge":            aclOperatorMaintainer,
		"POST /api/git/merge-batch":      aclOperatorMaintainer,
		"POST /api/git/merge-batch/plan": aclOperatorMaintainer,
		"GET /api/agent/merge-checks":    aclOperatorAgent,
		"GET /api/plan-diff/{id}":        aclOperatorAgent,
		"GET /api/plan-check/{id}":       aclOperatorOnly,
		"POST /api/plan-draft/parse":     aclOperatorAgent,
		"POST /api/check-write":          aclOperatorAgentWrite,
		"POST /api/check-outcome":        aclOperatorAgentWrite,
		"GET /api/graph/http":            aclOperatorOnly,

		// Telemetry, optimization metrics, friction reports, and review artifacts.
		"GET /api/telemetry":                     aclOperatorAgent,
		"POST /api/telemetry":                    aclOperatorAgentWrite,
		"POST /api/telemetry/event":              aclOperatorAgentWrite,
		"GET /api/metrics/optimization":          aclOperatorAgent,
		"GET /api/metrics/otel":                  aclOperatorAgent,
		"GET /api/reports/activity-timeline":     aclOperatorAgent,
		"POST /api/trace/import":                 aclOperatorOnly,
		"POST /api/agent/friction":               aclOperatorAgentWrite,
		"GET /api/agent/friction":                aclOperatorAgent,
		"POST /api/review-artifacts":             aclOperatorAgentWrite,
		"GET /api/review-artifacts":              aclOperatorAgent,
		"GET /api/review-artifacts/{id}/content": aclOperatorAgent,

		// Search, knowledge catalog, zones, blobs, claims, and sync snapshot.
		"POST /api/search":               aclOperatorAgent,
		"POST /api/find":                 aclOperatorAgent,
		"POST /api/search/universal":     aclOperatorOnly,
		"GET /api/knowledge":             aclOperatorAgent,
		"GET /api/knowledge/doc":         aclOperatorAgent,
		"GET /api/zones":                 aclOperatorAgent,
		"POST /api/zones":                aclOperatorAgentWrite,
		"POST /api/blobs":                aclOperatorAgentWrite,
		"GET /api/blobs/{sha256}":        aclOperatorAgent,
		"GET /api/claims":                aclOperatorAgent,
		"POST /api/claims":               aclOperatorMaintainer,
		"POST /api/claims/{id}/evidence": aclOperatorMaintainer,
		"POST /api/claims/{id}/draft":    aclOperatorMaintainer,
		"GET /api/sync/snapshot":         aclOperatorAdmin,

		// Local RAG and scientific research routes.
		"GET /api/rag/sources":            aclOperatorAgent,
		"POST /api/rag/sources":           aclOperatorAdmin,
		"DELETE /api/rag/sources/{key}":   aclOperatorAdmin,
		"POST /api/rag/reindex":           aclOperatorAdmin,
		"GET /api/rag/search":             aclOperatorAgent,
		"GET /api/rag/read":               aclOperatorAgent,
		"POST /api/rag/models/pull":       aclOperatorAdmin,
		"POST /api/agent/research/search": aclOperatorAgent,
		"GET /api/agent/research/paper/":  {prefix: true, roles: aclOperatorAgent.roles},

		// Managed RAG ingest routes.
		"POST /api/rag/ingest/docs":            aclOperatorAdmin,
		"POST /api/rag/ingest/docs/{key}/sync": aclOperatorAdmin,
		"POST /api/rag/ingest/packages":        aclOperatorAdmin,
		"POST /api/rag/ingest/folder":          aclOperatorAdmin,
		"POST /api/rag/ingest/plugin":          aclOperatorAdmin,
		"POST /api/rag/sync/docs":              aclOperatorAdmin,

		// Pull request preview, publish, sync, and remote API.
		"GET /api/pr/preview":                 aclOperatorMaintainer,
		"POST /api/pr/publish":                aclOperatorMaintainer,
		"POST /api/pr/sync":                   aclOperatorMaintainer,
		"POST /api/pr/remote/create":          aclOperatorMaintainer,
		"GET /api/pr/remote/status":           aclOperatorMaintainer,
		"POST /api/pr/remote/import-comments": aclOperatorMaintainer,

		// Project branch, workspace, and onboarding.
		"GET /api/project/branch":              aclOperatorAgent,
		"POST /api/project/branch":             aclOperatorAdmin,
		"POST /api/workspace":                  aclOperatorAdmin,
		"GET /api/onboarding/status":           aclOperatorOnly,
		"POST /api/onboarding/dismiss":         aclOperatorAdmin,
		"POST /api/onboarding/init-repo":       aclOperatorAdmin,
		"POST /api/onboarding/prepare-project": aclOperatorAdmin,
		"POST /api/onboarding/setup-skills":    aclOperatorAdmin,

		// Admin-only backup archive export, verification, and live restore.
		"GET /api/backup/export":   aclOperatorAdmin,
		"POST /api/backup/verify":  aclOperatorAdmin,
		"POST /api/backup/restore": aclOperatorAdmin,

		// Hook binding, pair sessions, waves, OOB drift checks, sub-commit snapshots, and Desk runners.
		"GET /api/hook/binding":                 aclOperatorAgent,
		"POST /api/pair/start":                  aclOperatorMaintainer,
		"POST /api/pair/finish":                 aclOperatorMaintainer,
		"POST /api/pair/abort":                  aclOperatorMaintainer,
		"POST /api/waves/plan":                  aclOperatorAgentWrite,
		"POST /api/waves/spawn":                 aclOperatorAgentWrite,
		"GET /api/waves/{wave_id}":              aclOperatorAgent,
		"GET /api/runs/{id}/snapshots":          aclOperatorAgent,
		"POST /api/runs/{id}/snapshots":         aclOperatorAgentWrite,
		"POST /api/runs/{id}/snapshots/blobs":   aclOperatorAgentWrite,
		"GET /api/runs/{id}/snapshots/diff":     aclOperatorAgent,
		"GET /api/runs/{id}/live-stream":        aclOperatorOnly,
		"GET /api/runs/{id}/live-stream/events": aclOperatorOnly,
		"POST /api/oob/{id}/check-drift":        aclOperatorAgentWrite,
		"GET /api/runners":                      aclOperatorAdmin,
		"POST /api/runners/launch":              aclOperatorAdmin,
		"POST /api/runners/{id}/stop":           aclOperatorAdmin,

		// Agent ToolsBridge plugin tools and sources (ADR-0064 Phase 5.2, 2D IFC quarantined).
		"GET /api/agent/plugins":                     aclOperatorAgent,
		"GET /api/agent/plugins/{id}/tools":          aclOperatorAgent,
		"POST /api/agent/plugins/{id}/tools/call":    aclOperatorAgentWrite,
		"GET /api/agent/plugins/{id}/sources":        aclOperatorAgent,
		"POST /api/agent/plugins/{id}/sources/fetch": aclOperatorAgent,

		// Agent coordinator views and bounded chronicle writes.
		"GET /api/agent/coordinator/intake":          aclOperatorAgent,
		"GET /api/agent/coordinator/intake/{id}":     aclOperatorAgent,
		"GET /api/agent/coordinator/fleet/status":    aclOperatorAgent,
		"GET /api/agent/coordinator/fleet/logs/{id}": aclOperatorAgent,
		"GET /api/agent/coordinator/journal":         aclOperatorAgent,
		"POST /api/agent/coordinator/journal":        aclOperatorAgentWrite,
		"GET /api/agent/coordinator/journal/{id}":    aclOperatorAgent,

		// Operator-only coordinator control plane, autonomy, cards, chief, dispatches, intake, journal, runners.
		"GET /api/coordinator/status":                             aclOperatorOnly,
		"POST /api/coordinator/cleanup":                           aclOperatorAdmin,
		"POST /api/coordinator/mode":                              aclOperatorAdmin,
		"POST /api/coordinator/refresh":                           aclOperatorMaintainer,
		"POST /api/coordinator/stop-all":                          aclOperatorAdmin,
		"GET /api/coordinator/friction":                           aclOperatorOnly,
		"GET /api/coordinator/autonomy":                           aclOperatorOnly,
		"PUT /api/coordinator/autonomy":                           aclOperatorAdmin,
		"POST /api/coordinator/autonomy/override":                 aclOperatorMaintainer,
		"POST /api/coordinator/autonomy/undo":                     aclOperatorMaintainer,
		"POST /api/coordinator/autonomy/veto":                     aclOperatorMaintainer,
		"GET /api/coordinator/cards":                              aclOperatorOnly,
		"POST /api/coordinator/cards/{id}/decide":                 aclOperatorMaintainer,
		"GET /api/coordinator/chief/status":                       aclOperatorOnly,
		"GET /api/coordinator/chief/sessions":                     aclOperatorOnly,
		"GET /api/coordinator/chief/turns":                        aclOperatorOnly,
		"GET /api/coordinator/chief/stream":                       aclOperatorOnly,
		"POST /api/coordinator/chief/wake":                        aclOperatorMaintainer,
		"POST /api/coordinator/chief/session/reset":               aclOperatorMaintainer,
		"POST /api/coordinator/chief/turns/{id}/cancel":           aclOperatorMaintainer,
		"POST /api/coordinator/dispatches/approve":                aclOperatorMaintainer,
		"POST /api/coordinator/dispatches/skip":                   aclOperatorMaintainer,
		"GET /api/coordinator/dispatches/{id}/logs":               aclOperatorOnly,
		"GET /api/coordinator/dispatches/{id}/live-diff":          aclOperatorOnly,
		"GET /api/coordinator/dispatches/{id}/live-stream":        aclOperatorOnly,
		"GET /api/coordinator/dispatches/{id}/live-stream/events": aclOperatorOnly,
		"POST /api/coordinator/dispatches/{id}/resume":            aclOperatorMaintainer,
		"POST /api/coordinator/dispatches/{id}/retry":             aclOperatorMaintainer,
		"POST /api/coordinator/dispatches/{id}/stop":              aclOperatorMaintainer,
		"GET /api/coordinator/intake":                             aclOperatorOnly,
		"GET /api/coordinator/intake/{id}":                        aclOperatorOnly,
		"POST /api/coordinator/intake/enqueue":                    aclOperatorMaintainer,
		"GET /api/coordinator/journal":                            aclOperatorOnly,
		"POST /api/coordinator/journal":                           aclOperatorMaintainer,
		"POST /api/coordinator/journal/digest":                    aclOperatorMaintainer,
		"GET /api/coordinator/journal/{id}":                       aclOperatorOnly,
		"POST /api/coordinator/journal/{id}/pin":                  aclOperatorMaintainer,
		"GET /api/coordinator/runners":                            aclOperatorAdmin,
		"PUT /api/coordinator/runners":                            aclOperatorAdmin,
		"POST /api/coordinator/runners/{id}/dry-run":              aclOperatorAdmin,
		"POST /api/coordinator/runs/{id}/exit-interview":          aclOperatorMaintainer,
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
			MinAccess:    spec.minAccess,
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

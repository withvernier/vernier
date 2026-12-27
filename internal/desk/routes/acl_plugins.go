package routes

// ADR-0064 §4.6: operator-only ACL rules for /api/plugins and /api/plugins/*.
// Read-only listing and inspection allow authenticated operators (aclOperatorOnly),
// while lifecycle mutations, configuration patches, health tests, and write-only
// secret management require admin access in remote mode (aclOperatorAdmin).
// Agents and connectors are strictly denied (403) and additionally blocked at
// registration time by checkReservedBoundary in acl.go.
var pluginACLRuleMap = map[string]aclRuleSpec{
	"GET /api/plugins":                       aclOperatorOnly,
	"GET /api/plugins/{id}":                  aclOperatorOnly,
	"POST /api/plugins/{id}/enable":          aclOperatorAdmin,
	"POST /api/plugins/{id}/disable":         aclOperatorAdmin,
	"POST /api/plugins/{id}/trust":           aclOperatorAdmin,
	"POST /api/plugins/{id}/test":            aclOperatorAdmin,
	"PATCH /api/plugins/{id}/config":         aclOperatorAdmin,
	"PUT /api/plugins/{id}/secrets/{key}":    aclOperatorAdmin,
	"DELETE /api/plugins/{id}/secrets/{key}": aclOperatorAdmin,
	"GET /api/plugins/{id}/tools":            aclOperatorOnly,
	"POST /api/plugins/{id}/tools/call":      aclOperatorMaintainer,
	"GET /api/plugins/{id}/sources":          aclOperatorOnly,
	"POST /api/plugins/{id}/sources/fetch":   aclOperatorOnly,
}

func init() {
	for k, spec := range pluginACLRuleMap {
		defaultACLRuleMap[k] = spec
	}
}

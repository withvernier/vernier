package knowledge

import (
	"context"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
	"vernier/internal/vernieruri"
)

// VernierURIContext is an authorized snapshot of the serving instance. The host
// supplies it from trusted bindings, with only projects, repositories and RAG
// sources visible to the caller. Treat the snapshot as immutable.
type VernierURIContext struct {
	InstanceID           string
	DNSAliases           []vernieruri.Authority // normalized registered host/port pairs
	Local                bool                   // this instance has a verified local registration
	SelectedProjectID    string                 // binds this and the project-local RAG store
	SelectedRepositoryID string                 // binds the Git reader and legacy local checkout
	Projects             []VernierURIProject
}

type VernierURIProject struct {
	ID                  string
	Aliases             []string
	TaskPrefixes        []string
	DefaultRepositoryID string
	Repositories        []VernierURIRepository
	Sources             []VernierURISource
}

type VernierURIRepository struct {
	ID         string
	Aliases    []string
	LegacyKeys []string
}

type VernierURISource struct {
	Slug       string
	StorageKey string // defaults to Slug
	LegacyKeys []string
}

type vernierURIContextKey struct{}

// WithVernierURIContext binds server-verified scope to the existing readers.
func WithVernierURIContext(ctx context.Context, scope VernierURIContext) context.Context {
	return context.WithValue(ctx, vernierURIContextKey{}, scope)
}

func vernierURIContext(ctx context.Context) (VernierURIContext, bool) {
	scope, ok := ctx.Value(vernierURIContextKey{}).(VernierURIContext)
	return scope, ok
}

// ResolvedVernierURI separates address identity from presentation options.
type ResolvedVernierURI struct {
	Ref       vernieruri.ResourceRef
	Canonical string
	Tier      string
	Fragment  string
	sourceKey string
}

// ResolveVernierURI binds a link inside the serving instance without transport
// discovery or a resource read. Publication channels have their own entry point.
func ResolveVernierURI(raw string, scope VernierURIContext) (ResolvedVernierURI, error) {
	parsed, err := vernieruri.Parse(raw)
	if err == nil {
		return scope.resolve(parsed, nil)
	}
	legacy, err := vernieruri.ParseLegacy(raw)
	if err != nil {
		return ResolvedVernierURI{}, err
	}
	return scope.resolveLegacy(legacy)
}

func (scope VernierURIContext) resolveLegacy(legacy vernieruri.LegacyAlias) (ResolvedVernierURI, error) {
	parsed := vernieruri.ParsedURI{
		Authority: vernieruri.Authority{Kind: vernieruri.AuthoritySelf},
		ObjectID:  legacy.ObjectID, Fragment: legacy.Fragment,
	}
	switch legacy.Kind {
	case vernieruri.LegacyResources, vernieruri.LegacyViking:
		if legacy.ScopeOnly {
			return ResolvedVernierURI{}, vernieruri.InvalidURI
		}
		parsed.Kind = vernieruri.File
	case vernieruri.LegacyRAG:
		parsed.Kind = vernieruri.KnowledgeDocument
	default:
		return ResolvedVernierURI{}, vernieruri.InvalidURI
	}
	return scope.resolve(parsed, &legacy)
}

func (scope VernierURIContext) resolve(parsed vernieruri.ParsedURI, legacy *vernieruri.LegacyAlias) (ResolvedVernierURI, error) {
	if err := scope.checkAuthority(parsed.Authority); err != nil {
		return ResolvedVernierURI{}, err
	}
	project, err := scope.resolveProject(parsed.Project)
	if err != nil {
		return ResolvedVernierURI{}, err
	}
	if parsed.TaskPrefix != "" && !slices.Contains(project.TaskPrefixes, parsed.TaskPrefix) {
		return ResolvedVernierURI{}, vernieruri.ResourceNotFound
	}
	if parsed.View != "" || (parsed.Tier != "" && parsed.Kind != vernieruri.File) {
		return ResolvedVernierURI{}, vernieruri.InvalidURI
	}
	resolved := ResolvedVernierURI{
		Ref: vernieruri.ResourceRef{
			InstanceID: strings.ToLower(scope.InstanceID), ProjectID: strings.ToLower(project.ID),
			Kind: parsed.Kind, ObjectID: parsed.ObjectID, Revision: parsed.Revision,
		},
		Tier: parsed.Tier, Fragment: parsed.Fragment,
	}
	switch parsed.Kind {
	case vernieruri.File, vernieruri.ADR, vernieruri.C4Component, vernieruri.Spec:
		resolved.Ref.RepositoryID, err = project.resolveRepository(parsed.Repository, scope.SelectedRepositoryID, legacy)
	case vernieruri.KnowledgeDocument:
		var source VernierURISource
		source, err = project.resolveSource(parsed.ObjectID.Key, legacy != nil)
		resolved.Ref.ObjectID.Key = source.Slug
		resolved.sourceKey = source.storageKey()
	}
	if err != nil {
		return ResolvedVernierURI{}, err
	}
	resolved.Canonical, err = vernieruri.Canonical(resolved.Ref)
	if err != nil {
		return ResolvedVernierURI{}, err
	}
	return resolved, nil
}

func (scope VernierURIContext) checkAuthority(authority vernieruri.Authority) error {
	switch authority.Kind {
	case vernieruri.AuthoritySelf:
		if scope.InstanceID == "" {
			return vernieruri.ContextRequired
		}
		return nil
	case vernieruri.AuthorityLocal:
		if scope.InstanceID != "" && scope.Local {
			return nil
		}
	case vernieruri.AuthorityInstance:
		if strings.EqualFold(authority.Value, scope.InstanceID) {
			return nil
		}
	case vernieruri.AuthorityDNS:
		if scope.InstanceID != "" && slices.Contains(scope.DNSAliases, authority) {
			return nil
		}
	}
	return vernieruri.InstanceUnknown
}

func (scope VernierURIContext) resolveProject(selector string) (VernierURIProject, error) {
	if selector == "" || selector == "this" {
		if scope.SelectedProjectID == "" {
			return VernierURIProject{}, vernieruri.ContextRequired
		}
		selector = "id/" + scope.SelectedProjectID
	}
	if id, explicit := strings.CutPrefix(selector, "id/"); explicit {
		return uniqueURIBinding(scope.Projects, func(project VernierURIProject) bool {
			return strings.EqualFold(project.ID, id)
		})
	}
	return uniqueURIBinding(scope.Projects, func(project VernierURIProject) bool {
		return slices.Contains(project.Aliases, selector)
	})
}

func (project VernierURIProject) resolveRepository(selector, selectedID string, legacy *vernieruri.LegacyAlias) (string, error) {
	var matches func(VernierURIRepository) bool
	switch {
	case legacy != nil && legacy.Scope == "git":
		matches = func(repo VernierURIRepository) bool { return slices.Contains(repo.LegacyKeys, legacy.RepoKey) }
	case legacy != nil:
		if selectedID == "" {
			return "", vernieruri.ContextRequired
		}
		matches = func(repo VernierURIRepository) bool { return strings.EqualFold(repo.ID, selectedID) }
	case selector == "":
		if project.DefaultRepositoryID == "" {
			return "", vernieruri.DefaultRepositoryRequired
		}
		matches = func(repo VernierURIRepository) bool { return strings.EqualFold(repo.ID, project.DefaultRepositoryID) }
	case isURIRepositoryID(selector):
		matches = func(repo VernierURIRepository) bool { return strings.EqualFold(repo.ID, selector) }
	default:
		matches = func(repo VernierURIRepository) bool { return slices.Contains(repo.Aliases, selector) }
	}
	repo, err := uniqueURIBinding(project.Repositories, matches)
	return strings.ToLower(repo.ID), err
}

func (project VernierURIProject) resolveSource(key string, legacy bool) (VernierURISource, error) {
	return uniqueURIBinding(project.Sources, func(source VernierURISource) bool {
		return source.Slug == key || (legacy && (source.storageKey() == key || slices.Contains(source.LegacyKeys, key)))
	})
}

func (source VernierURISource) storageKey() string {
	if source.StorageKey != "" {
		return source.StorageKey
	}
	return source.Slug
}

func uniqueURIBinding[T any](entries []T, matches func(T) bool) (T, error) {
	var result T
	found := false
	for _, entry := range entries {
		if matches(entry) {
			if found {
				var zero T
				return zero, vernieruri.AmbiguousReference
			}
			result, found = entry, true
		}
	}
	if !found {
		return result, vernieruri.ResourceNotFound
	}
	return result, nil
}

func knowledgeURIError(err error) *deskkit.Error {
	switch err {
	case vernieruri.InstanceUnknown, vernieruri.ResourceNotFound, vernieruri.RevisionUnavailable:
		return deskkit.NotFound(err.Error(), err)
	default:
		return deskkit.BadRequest(err.Error(), err)
	}
}

func isURIRepositoryID(selector string) bool {
	if len(selector) != 36 || selector[8] != '-' || selector[13] != '-' ||
		selector[18] != '-' || selector[23] != '-' {
		return false
	}
	id, err := hex.DecodeString(strings.ReplaceAll(selector, "-", ""))
	return err == nil && len(id) == 16
}

func isVernierV3Input(raw string) bool {
	scheme, rest, uri := strings.Cut(raw, "://")
	if !uri || !strings.EqualFold(scheme, "vernier") {
		return false
	}
	if end := strings.IndexAny(rest, "?#"); end >= 0 {
		rest = rest[:end]
	}
	host, path, _ := strings.Cut(rest, "/")
	return !strings.EqualFold(host, "resources") || slices.Contains(strings.Split(path, "/"), "-")
}

func parseLegacyKnowledgeDoc(raw string) (vernieruri.LegacyAlias, error) {
	if len(raw) > maxKnowledgeDocPathBytes || !utf8.ValidString(raw) || rag.ValidateResourceURI(raw, "") != nil {
		return vernieruri.LegacyAlias{}, knowledgeURIError(vernieruri.InvalidURI)
	}
	scheme, rest, _ := strings.Cut(raw, "://resources/")
	scope, path, _ := strings.Cut(rest, "/")
	if scope != "git" && scope != "local" {
		return vernieruri.LegacyAlias{}, deskkit.Forbidden("Доступ к указанному пространству URI запрещён.")
	}
	// Older readers emitted literal spaces and UTF-8 bytes in paths.
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if !strings.Contains(part, "%") {
			parts[i] = strings.ReplaceAll(url.QueryEscape(part), "+", "%20")
		}
	}
	legacy, err := vernieruri.ParseLegacy(scheme + "://resources/" + scope + "/" + strings.Join(parts, "/"))
	if err != nil || legacy.ScopeOnly {
		return vernieruri.LegacyAlias{}, knowledgeURIError(vernieruri.InvalidURI)
	}
	return legacy, nil
}

type ragDocumentAddress struct {
	sourceKey, path, fragment, canonical string
	decodedPath                          string
	legacy                               bool
}

func resolveRAGDocumentAddress(ctx context.Context, raw string) (ragDocumentAddress, error) {
	scope, bound := vernierURIContext(ctx)
	if isVernierV3Input(strings.TrimSpace(raw)) {
		resolved, err := ResolveVernierURI(raw, scope)
		if err != nil {
			return ragDocumentAddress{}, err
		}
		if resolved.Ref.Kind != vernieruri.KnowledgeDocument {
			return ragDocumentAddress{}, vernieruri.ResourceNotFound
		}
		if scope.SelectedProjectID == "" {
			return ragDocumentAddress{}, vernieruri.ContextRequired
		}
		if !strings.EqualFold(resolved.Ref.ProjectID, scope.SelectedProjectID) {
			return ragDocumentAddress{}, vernieruri.ResourceNotFound
		}
		return ragDocumentAddress{
			sourceKey: resolved.sourceKey, path: strings.Join(resolved.Ref.ObjectID.Path, "/"),
			fragment: resolved.Fragment, canonical: resolved.Canonical,
		}, nil
	}

	// The index stores legacy URIs with literal filenames. Validate their
	// scope independently of percent escapes and preserve exact lookup keys.
	raw = strings.TrimSpace(raw)
	rest, ragURI := strings.CutPrefix(raw, "rag://")
	key, path, hasPath := strings.Cut(rest, "/")
	if !ragURI || !hasPath || len(raw) > vernieruri.MaxURIBytes ||
		!ragSourceKeyRe.MatchString(key) || !utf8.ValidString(path) || hasControlByte(path) {
		return ragDocumentAddress{}, vernieruri.InvalidURI
	}
	base, fragment, _ := strings.Cut(path, "#")
	if base == "" || strings.ContainsAny(base, "\\") {
		return ragDocumentAddress{}, vernieruri.InvalidURI
	}
	for part := range strings.SplitSeq(base, "/") {
		if part == "" || part == "." || part == ".." {
			return ragDocumentAddress{}, vernieruri.InvalidURI
		}
	}
	if bound {
		if err := scope.checkAuthority(vernieruri.Authority{Kind: vernieruri.AuthoritySelf}); err != nil {
			return ragDocumentAddress{}, err
		}
		project, err := scope.resolveProject("")
		if err != nil {
			return ragDocumentAddress{}, err
		}
		source, err := project.resolveSource(key, true)
		if err != nil {
			return ragDocumentAddress{}, err
		}
		key = source.storageKey()
	}
	address := ragDocumentAddress{sourceKey: key, path: path, fragment: fragment, legacy: true}
	if legacy, err := vernieruri.ParseLegacy(raw); err == nil {
		if decoded := strings.Join(legacy.ObjectID.Path, "/"); decoded != base {
			address.decodedPath = decoded
		}
		address.fragment = legacy.Fragment
	}
	return address, nil
}

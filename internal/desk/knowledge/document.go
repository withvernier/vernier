package knowledge

import (
	"context"
	"path"
	"strings"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/rag"
	"vernier/internal/vernieruri"
)

const maxKnowledgeDocPathBytes = 1024

// MaxLocalSearchDocBytes limits both the indexer and direct document reads.
const MaxLocalSearchDocBytes = 256 << 10

// IsLocalSearchDocument defines the paths visible to the index and document reader.
func IsLocalSearchDocument(name string) bool {
	if strings.HasPrefix(name, "openspec/changes/archive/") {
		return false
	}
	if openspec.IsDocument(name) || name == "README.md" {
		return true
	}
	if !strings.HasPrefix(name, "openspec/changes/") && !strings.HasPrefix(name, "docs/") {
		return false
	}
	for seg := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	ext := strings.ToLower(path.Ext(name))
	return ext == ".md" || ext == ".yaml" || ext == ".yml"
}

type KnowledgeDocResponse struct {
	Path       string `json:"path"`
	URI        string `json:"uri,omitempty"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	SHA        string `json:"sha"`
	Branch     string `json:"branch"`
	UpdatedAt  string `json:"updated_at,omitempty"`
	UpdatedSHA string `json:"updated_sha,omitempty"`
	Category   string `json:"category"`
	Kind       string `json:"kind"`
}

// ReadDocument only returns committed bytes for a validated path in repo.
func ReadDocument(ctx context.Context, repo gitcheck.Repository, rawPath, rawURI string, checkNoSecrets SecretCheck) (KnowledgeDocResponse, error) {
	request, err := resolveKnowledgeDocRequest(ctx, rawPath, rawURI, repo.Key)
	if err != nil {
		return KnowledgeDocResponse{}, err
	}
	relPath := request.path
	resolvedURI := request.canonical != ""
	sha, err := knowledgeDocumentCommit(ctx, repo, request.revision)
	if err != nil {
		return KnowledgeDocResponse{}, err
	}
	if request.canonical == "" {
		request.canonical = knowledgeDocCanonicalURI(repo.Key, relPath)
	}
	files, err := repo.DocumentsWithLimit(ctx, sha, 1, MaxLocalSearchDocBytes, func(name string) bool {
		return name == relPath && IsLocalSearchDocument(name)
	}, relPath)
	if err != nil {
		return KnowledgeDocResponse{}, deskkit.UnprocessableEntity("Документ недоступен для чтения: проверьте тип, symlink и размер файла в Git.", err)
	}
	body, ok := files[relPath]
	if !ok {
		if resolvedURI {
			return KnowledgeDocResponse{}, knowledgeURIError(vernieruri.ResourceNotFound)
		}
		return KnowledgeDocResponse{}, deskkit.NotFound("Документ не найден в целевой ветке Git.")
	}
	if len(body) > MaxLocalSearchDocBytes || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
		return KnowledgeDocResponse{}, deskkit.UnprocessableEntity("Документ содержит некорректный UTF-8, NUL-байты или превышает допустимый размер.")
	}
	if checkNoSecrets == nil || checkNoSecrets(ctx, body) != nil {
		if resolvedURI {
			return KnowledgeDocResponse{}, knowledgeURIError(vernieruri.ResourceNotFound)
		}
		return KnowledgeDocResponse{}, deskkit.UnprocessableEntity("Документ скрыт политикой безопасности: обнаружены возможные секреты или проверка недоступна.")
	}

	var updatedAt, updatedSHA string
	if fileMeta, merr := repo.FileLastModified(ctx, sha, relPath); merr == nil {
		if meta, exists := fileMeta[relPath]; exists {
			updatedAt = meta.UpdatedAt
			updatedSHA = meta.ShortSHA
		}
	}
	category, kind := classifyKnowledgeDoc(relPath)
	return KnowledgeDocResponse{
		Path:       relPath,
		URI:        request.canonical,
		Title:      extractKnowledgeDocTitle(relPath, body),
		Body:       body,
		SHA:        sha,
		Branch:     repo.Branch,
		UpdatedAt:  updatedAt,
		UpdatedSHA: updatedSHA,
		Category:   category,
		Kind:       kind,
	}, nil
}

func hasControlByte(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

type knowledgeDocRequest struct {
	path, canonical string
	revision        vernieruri.Revision
}

func resolveKnowledgeDocRequestPath(rawPath, rawURI, repoKey string) (string, error) {
	doc, err := resolveKnowledgeDocRequest(context.Background(), rawPath, rawURI, repoKey)
	return doc.path, err
}

func resolveKnowledgeDocRequest(ctx context.Context, rawPath, rawURI, repoKey string) (knowledgeDocRequest, error) {
	var doc knowledgeDocRequest
	for _, raw := range []string{rawPath, rawURI} {
		if strings.Trim(raw, " ") == "" {
			continue
		}
		candidate, err := resolveKnowledgeDocInput(ctx, raw, repoKey)
		if err != nil {
			return knowledgeDocRequest{}, err
		}
		if doc.path != "" && (doc.path != candidate.path ||
			(doc.canonical != "" && candidate.canonical != "" && doc.revision != candidate.revision)) {
			return knowledgeDocRequest{}, deskkit.BadRequest("Параметры path и uri указывают на разные документы.")
		}
		if doc.path == "" || candidate.canonical != "" {
			doc = candidate
		}
	}
	if doc.path == "" {
		return doc, deskkit.BadRequest("Укажите параметр path или uri.")
	}
	return doc, nil
}

func resolveKnowledgeDocInput(ctx context.Context, raw, repoKey string) (knowledgeDocRequest, error) {
	scope, bound := vernierURIContext(ctx)
	trimmed := strings.Trim(raw, " ")
	if isVernierV3Input(trimmed) {
		resolved, err := ResolveVernierURI(raw, scope)
		if err != nil {
			return knowledgeDocRequest{}, knowledgeURIError(err)
		}
		return boundKnowledgeDoc(scope, resolved)
	}
	if !strings.Contains(trimmed, "://") {
		if strings.ContainsAny(trimmed, "?#") {
			return knowledgeDocRequest{}, knowledgeURIError(vernieruri.InvalidURI)
		}
		rel, err := validateKnowledgeDocPath(trimmed)
		return knowledgeDocRequest{path: rel}, err
	}
	legacy, err := parseLegacyKnowledgeDoc(trimmed)
	if err != nil {
		return knowledgeDocRequest{}, err
	}
	if bound {
		resolved, err := scope.resolveLegacy(legacy)
		if err != nil {
			return knowledgeDocRequest{}, knowledgeURIError(err)
		}
		return boundKnowledgeDoc(scope, resolved)
	}
	if legacy.Scope == "git" && (repoKey == "" || legacy.RepoKey != repoKey) {
		return knowledgeDocRequest{}, deskkit.Forbidden("Доступ к документам другого репозитория запрещён.")
	}
	rel, err := validateKnowledgeDocPath(strings.Join(legacy.ObjectID.Path, "/"))
	return knowledgeDocRequest{path: rel}, err
}

func boundKnowledgeDoc(scope VernierURIContext, resolved ResolvedVernierURI) (knowledgeDocRequest, error) {
	if resolved.Ref.Kind != vernieruri.File {
		return knowledgeDocRequest{}, knowledgeURIError(vernieruri.ResourceNotFound)
	}
	if scope.SelectedProjectID == "" || scope.SelectedRepositoryID == "" {
		return knowledgeDocRequest{}, knowledgeURIError(vernieruri.ContextRequired)
	}
	if !strings.EqualFold(resolved.Ref.ProjectID, scope.SelectedProjectID) ||
		!strings.EqualFold(resolved.Ref.RepositoryID, scope.SelectedRepositoryID) {
		return knowledgeDocRequest{}, knowledgeURIError(vernieruri.ResourceNotFound)
	}
	if resolved.Tier != "" {
		return knowledgeDocRequest{}, knowledgeURIError(vernieruri.InvalidURI)
	}
	rel, err := validateKnowledgeDocPath(strings.Join(resolved.Ref.ObjectID.Path, "/"))
	return knowledgeDocRequest{path: rel, canonical: resolved.Canonical, revision: resolved.Ref.Revision}, err
}

func knowledgeDocumentCommit(ctx context.Context, repo gitcheck.Repository, rev vernieruri.Revision) (string, error) {
	if rev.Kind == vernieruri.GitCommit {
		if _, err := repo.Verify(ctx, rev.Value); err != nil {
			return "", knowledgeURIError(vernieruri.RevisionUnavailable)
		}
		return rev.Value, nil
	}
	if rev.Kind == vernieruri.GitRef && rev.Value != "refs/heads/"+repo.Branch {
		return "", knowledgeURIError(vernieruri.RevisionUnavailable)
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		if rev.Kind == vernieruri.GitRef {
			return "", knowledgeURIError(vernieruri.RevisionUnavailable)
		}
		return "", deskkit.ServiceUnavailable("Целевая ветка Git недоступна.", err)
	}
	return sha, nil
}

func validateKnowledgeDocPath(rel string) (string, error) {
	if rel == "" || len(rel) > maxKnowledgeDocPathBytes || hasControlByte(rel) || !utf8.ValidString(rel) ||
		strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "~") || strings.HasSuffix(rel, "/") ||
		strings.ContainsAny(rel, "\\:") {
		return "", deskkit.BadRequest("Некорректный относительный путь документа.")
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return "", deskkit.BadRequest("Недопустимый сегмент пути документа.")
		}
	}
	if path.Clean(rel) != rel {
		return "", deskkit.BadRequest("Неканонический путь документа.")
	}
	if !isAllowedKnowledgeDocRoot(rel) || !IsLocalSearchDocument(rel) {
		return "", deskkit.BadRequest("Путь находится вне разрешённых корней базы знаний.")
	}
	return rel, nil
}

func isAllowedKnowledgeDocRoot(rel string) bool {
	return rel == "openspec/architecture.yaml" ||
		rel == "README.md" ||
		strings.HasPrefix(rel, "openspec/specs/") ||
		(strings.HasPrefix(rel, "openspec/changes/") && !strings.HasPrefix(rel, "openspec/changes/archive/")) ||
		strings.HasPrefix(rel, "docs/")
}

func classifyKnowledgeDoc(rel string) (category, kind string) {
	switch {
	case rel == "openspec/architecture.yaml":
		return "c4", "architecture"
	case strings.HasPrefix(rel, "openspec/specs/"):
		return "spec", "spec"
	case strings.HasPrefix(rel, "docs/adr/") && openspec.IsDocument(rel):
		return "adr", "adr"
	case strings.HasPrefix(rel, "openspec/changes/"):
		return "change", "change"
	case rel == "README.md":
		return "doc", "readme"
	default:
		return "doc", "doc"
	}
}

func extractKnowledgeDocTitle(rel, body string) string {
	if !strings.HasSuffix(strings.ToLower(rel), ".md") {
		return rel
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	i := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for j := 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "---" {
				i = j + 1
				break
			}
		}
	}
	for ; i < len(lines); i++ {
		s := strings.TrimSpace(lines[i])
		if title, ok := strings.CutPrefix(s, "# "); ok && strings.TrimSpace(title) != "" {
			return strings.TrimSpace(title)
		}
	}
	return rel
}

func knowledgeDocCanonicalURI(repoKey, rel string) string {
	if repoKey != "" {
		candidate := "vernier://resources/git/" + repoKey + "/"
		if rag.ValidateResourceURI(candidate, "") == nil {
			return candidate + rel
		}
	}
	return "vernier://resources/local/" + rel
}

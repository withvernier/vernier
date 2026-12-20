package knowledge

import (
	"context"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/rag"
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
	relPath, err := resolveKnowledgeDocRequestPath(rawPath, rawURI, repo.Key)
	if err != nil {
		return KnowledgeDocResponse{}, err
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return KnowledgeDocResponse{}, huma.Error503ServiceUnavailable("Целевая ветка Git недоступна.")
	}
	files, err := repo.DocumentsWithLimit(ctx, sha, 1, MaxLocalSearchDocBytes, func(name string) bool {
		return name == relPath && IsLocalSearchDocument(name)
	}, relPath)
	if err != nil {
		return KnowledgeDocResponse{}, huma.Error422UnprocessableEntity("Документ недоступен для чтения: проверьте тип, symlink и размер файла в Git.")
	}
	body, ok := files[relPath]
	if !ok {
		return KnowledgeDocResponse{}, huma.Error404NotFound("Документ не найден в целевой ветке Git.")
	}
	if len(body) > MaxLocalSearchDocBytes || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
		return KnowledgeDocResponse{}, huma.Error422UnprocessableEntity("Документ содержит некорректный UTF-8, NUL-байты или превышает допустимый размер.")
	}
	if checkNoSecrets == nil || checkNoSecrets(ctx, body) != nil {
		return KnowledgeDocResponse{}, huma.Error422UnprocessableEntity("Документ скрыт политикой безопасности: обнаружены возможные секреты или проверка недоступна.")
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
		URI:        knowledgeDocCanonicalURI(repo.Key, relPath),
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

func resolveKnowledgeDocRequestPath(rawPath, rawURI, repoKey string) (string, error) {
	if hasControlByte(rawPath) || hasControlByte(rawURI) {
		return "", huma.Error400BadRequest("Некорректный путь документа: обнаружены управляющие символы.")
	}
	p := strings.Trim(rawPath, " ")
	u := strings.Trim(rawURI, " ")
	if p == "" && u == "" {
		return "", huma.Error400BadRequest("Укажите параметр path или uri.")
	}
	var normP, normU string
	var err error
	if p != "" {
		normP, err = normalizeKnowledgeDocPath(p, repoKey)
		if err != nil {
			return "", err
		}
	}
	if u != "" {
		normU, err = normalizeKnowledgeDocPath(u, repoKey)
		if err != nil {
			return "", err
		}
	}
	if normP != "" && normU != "" && normP != normU {
		return "", huma.Error400BadRequest("Параметры path и uri указывают на разные документы.")
	}
	if normP != "" {
		return normP, nil
	}
	return normU, nil
}

func normalizeKnowledgeDocPath(raw, repoKey string) (string, error) {
	if raw == "" || len(raw) > maxKnowledgeDocPathBytes || hasControlByte(raw) || !utf8.ValidString(raw) {
		return "", huma.Error400BadRequest("Некорректный путь документа.")
	}
	if strings.ContainsAny(raw, "\\?#") {
		return "", huma.Error400BadRequest("Некорректный путь документа.")
	}

	rel := raw
	if strings.Contains(raw, "://") {
		if rag.ValidateResourceURI(raw, "") != nil {
			return "", huma.Error400BadRequest("Некорректный vernier:// URI документа.")
		}
		resPath, _ := stripKnowledgeResourcePrefix(raw)
		switch {
		case strings.HasPrefix(resPath, "git/"):
			rest := strings.TrimPrefix(resPath, "git/")
			uriRepoKey, docRel, ok := strings.Cut(rest, "/")
			if !ok || uriRepoKey == "" || docRel == "" {
				return "", huma.Error400BadRequest("Некорректный vernier:// URI репозитория.")
			}
			if repoKey == "" || uriRepoKey != repoKey {
				return "", huma.Error403Forbidden("Доступ к документам другого репозитория запрещён.")
			}
			rel = docRel
		case strings.HasPrefix(resPath, "local/"):
			rel = strings.TrimPrefix(resPath, "local/")
			if rel == "" {
				return "", huma.Error400BadRequest("Некорректный локальный vernier:// URI.")
			}
		default:
			return "", huma.Error403Forbidden("Доступ к указанному пространству URI запрещён.")
		}
	} else if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "~") || strings.Contains(raw, ":") {
		return "", huma.Error400BadRequest("Допускаются только относительные пути внутри разрешённых корней документации.")
	}

	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return "", huma.Error400BadRequest("Некорректный относительный путь документа.")
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", huma.Error400BadRequest("Недопустимый сегмент пути документа.")
		}
	}
	if path.Clean(rel) != rel {
		return "", huma.Error400BadRequest("Неканонический путь документа.")
	}
	if !isAllowedKnowledgeDocRoot(rel) || !IsLocalSearchDocument(rel) {
		return "", huma.Error400BadRequest("Путь находится вне разрешённых корней базы знаний.")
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

func stripKnowledgeResourcePrefix(raw string) (string, bool) {
	if rest, ok := strings.CutPrefix(raw, "vernier://resources/"); ok {
		return rest, true
	}
	return strings.CutPrefix(raw, "viking://resources/")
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

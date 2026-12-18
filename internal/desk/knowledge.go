package desk

import (
	"context"
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/sync/singleflight"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/viking"
)

const maxKnowledgeDocPathBytes = 1024

type knowledgeSpecDocument struct {
	openspec.SpecDocument
	UpdatedAt  string `json:"updated_at,omitempty"`
	UpdatedSHA string `json:"updated_sha,omitempty"`
}

type knowledgeDecisionDocument struct {
	openspec.DecisionDocument
	UpdatedAt  string `json:"updated_at,omitempty"`
	UpdatedSHA string `json:"updated_sha,omitempty"`
}

type knowledgeResponse struct {
	Specs          []knowledgeSpecDocument       `json:"specs"`
	ADRs           []knowledgeDecisionDocument   `json:"adrs"`
	Architecture   openspec.Architecture         `json:"architecture"`
	Checklists     map[string]openspec.Checklist `json:"checklists"`
	SHA            string                        `json:"sha"`
	Branch         string                        `json:"branch"`
	Reflexion      *openspec.ReflexionReport     `json:"reflexion,omitempty"`
	ReflexionError string                        `json:"reflexion_error,omitempty"`
}

type knowledgeCache struct {
	mu       sync.Mutex
	key      string
	entry    knowledgeResponse
	hasEntry bool
	group    singleflight.Group
	builds   int64
}

func (c *knowledgeCache) buildCount() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.builds
}

func (c *knowledgeCache) getOrLoad(ctx context.Context, key string, load func(context.Context) (knowledgeResponse, error)) (knowledgeResponse, error) {
	c.mu.Lock()
	if c.hasEntry && c.key == key {
		resp := c.entry
		c.mu.Unlock()
		return resp, nil
	}
	c.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return knowledgeResponse{}, err
	}

	ch := c.group.DoChan(key, func() (any, error) {
		c.mu.Lock()
		if c.hasEntry && c.key == key {
			resp := c.entry
			c.mu.Unlock()
			return resp, nil
		}
		c.mu.Unlock()

		resp, err := load(context.WithoutCancel(ctx))
		if err != nil {
			return resp, err
		}
		c.mu.Lock()
		c.key = key
		c.entry = resp
		c.hasEntry = true
		c.builds++
		c.mu.Unlock()
		return resp, nil
	})
	select {
	case <-ctx.Done():
		return knowledgeResponse{}, ctx.Err()
	case res := <-ch:
		resp, _ := res.Val.(knowledgeResponse)
		return resp, res.Err
	}
}

func isActiveChecklistDocument(name string) bool {
	if strings.HasPrefix(name, "openspec/changes/archive/") {
		return false
	}
	return openspec.IsChecklistDocument(name)
}

func (a *App) knowledgeRepo() (gitcheck.Repository, bool) {
	if a == nil || a.project == "" {
		return gitcheck.Repository{}, false
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := a.activeBranch(); active != "" && (active != a.baseBranch() || repo.Branch == "" || repo.Branch == a.baseBranch()) {
		repo.Branch = active
	}
	return repo, true
}

func (a *App) readKnowledge(ctx context.Context) (knowledgeResponse, error) {
	repo, ok := a.knowledgeRepo()
	if !ok || a.project == "" {
		return knowledgeResponse{}, huma.Error404NotFound("Откройте Почту рабочего проекта.")
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return knowledgeResponse{}, huma.Error503ServiceUnavailable("Целевая ветка Git недоступна.")
	}
	cacheKey := repo.Key + "\x00" + repo.Path + "\x00" + repo.Branch + "\x00" + sha
	if fp := shadowKnowledgeFingerprint(repo.Path); fp != "" {
		cacheKey += "\x00shadow\x00" + fp
	}
	return a.knowledgeCache.getOrLoad(ctx, cacheKey, func(loadCtx context.Context) (knowledgeResponse, error) {
		return buildKnowledgeSnapshot(loadCtx, repo, sha)
	})
}

func buildKnowledgeSnapshot(ctx context.Context, repo gitcheck.Repository, sha string) (knowledgeResponse, error) {
	files, err := repo.Documents(ctx, sha, openspec.IsDocument, "openspec/architecture.yaml", "openspec/specs", "docs/adr")
	if err != nil {
		return knowledgeResponse{}, huma.Error422UnprocessableEntity("Проверьте размер и тип файлов каталога в Git.")
	}
	fromShadow := false
	var fileMeta map[string]gitcheck.FileCommitInfo
	if len(files) == 0 {
		files, fileMeta, err = loadShadowKnowledgeDocuments(repo.Path)
		if err != nil {
			return knowledgeResponse{}, huma.Error422UnprocessableEntity("Проверьте размер и тип локальных файлов OpenSpec.")
		}
		if len(files) == 0 {
			return knowledgeResponse{}, huma.Error404NotFound("В целевой ветке пока нет спецификаций OpenSpec.")
		}
		fromShadow = true
	}
	library, err := openspec.ReadLibrary(files)
	if err != nil {
		return knowledgeResponse{}, huma.Error422UnprocessableEntity("В каталоге есть ошибки. Проверьте спецификации, ADR и карту C4.")
	}

	if !fromShadow {
		fileMeta, _ = repo.FileLastModified(ctx, sha, "docs/adr", "openspec/specs")
	}

	var specs []knowledgeSpecDocument
	if len(library.Specs) > 0 {
		specs = make([]knowledgeSpecDocument, len(library.Specs))
		for i, s := range library.Specs {
			doc := knowledgeSpecDocument{SpecDocument: s}
			if meta, ok := fileMeta[s.Path]; ok {
				doc.UpdatedAt = meta.UpdatedAt
				doc.UpdatedSHA = meta.ShortSHA
			}
			specs[i] = doc
		}
	}
	var adrs []knowledgeDecisionDocument
	if len(library.ADRs) > 0 {
		adrs = make([]knowledgeDecisionDocument, len(library.ADRs))
		for i, adr := range library.ADRs {
			doc := knowledgeDecisionDocument{DecisionDocument: adr}
			if meta, ok := fileMeta[adr.Path]; ok {
				doc.UpdatedAt = meta.UpdatedAt
				doc.UpdatedSHA = meta.ShortSHA
			}
			adrs[i] = doc
		}
	}

	var reflexion *openspec.ReflexionReport
	var reflexionErr string
	if fromShadow {
		if report, rerr := openspec.CheckReflexion(repo.Path, library.Architecture); rerr == nil {
			reflexion = &report
		} else {
			reflexionErr = rerr.Error()
		}
	} else if treeFS, terr := repo.SourceTreeFS(ctx, sha); terr == nil {
		if report, rerr := openspec.CheckReflexionFS(treeFS, library.Architecture); rerr == nil {
			reflexion = &report
		} else {
			reflexionErr = rerr.Error()
		}
	} else if report, rerr := openspec.CheckReflexion(repo.Path, library.Architecture); rerr == nil {
		reflexion = &report
	} else {
		reflexionErr = rerr.Error()
	}

	// A missing or unreadable work list must not block the specification catalog.
	var lists map[string]openspec.Checklist
	var checklistDocs map[string]string
	var checklistErr error
	if fromShadow {
		checklistDocs, checklistErr = loadShadowChecklistDocuments(repo.Path)
	} else {
		checklistDocs, checklistErr = repo.Documents(ctx, sha, isActiveChecklistDocument, "openspec/changes")
	}
	if checklistErr == nil {
		lists = openspec.Checklists(checklistDocs)
		for change, list := range lists {
			if checkNoSecrets(ctx, list.Body) != nil {
				delete(lists, change)
			}
		}
	}
	return knowledgeResponse{
		Specs:          specs,
		ADRs:           adrs,
		Architecture:   library.Architecture,
		Checklists:     lists,
		SHA:            sha,
		Branch:         repo.Branch,
		Reflexion:      reflexion,
		ReflexionError: reflexionErr,
	}, nil
}

type knowledgeDocResponse struct {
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

func (a *App) readKnowledgeDoc(ctx context.Context, rawPath, rawURI string) (knowledgeDocResponse, error) {
	repo, ok := a.knowledgeRepo()
	if !ok || a.project == "" {
		return knowledgeDocResponse{}, huma.Error404NotFound("Откройте Почту рабочего проекта.")
	}
	relPath, err := resolveKnowledgeDocRequestPath(rawPath, rawURI, repo.Key)
	if err != nil {
		return knowledgeDocResponse{}, err
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return knowledgeDocResponse{}, huma.Error503ServiceUnavailable("Целевая ветка Git недоступна.")
	}
	files, err := repo.DocumentsWithLimit(ctx, sha, 1, maxLocalSearchDocBytes, func(name string) bool {
		return name == relPath && isLocalSearchDocument(name)
	}, relPath)
	if err != nil {
		return knowledgeDocResponse{}, huma.Error422UnprocessableEntity("Документ недоступен для чтения: проверьте тип, symlink и размер файла в Git.")
	}
	body, ok := files[relPath]
	if !ok {
		return knowledgeDocResponse{}, huma.Error404NotFound("Документ не найден в целевой ветке Git.")
	}
	if len(body) > maxLocalSearchDocBytes || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
		return knowledgeDocResponse{}, huma.Error422UnprocessableEntity("Документ содержит некорректный UTF-8, NUL-байты или превышает допустимый размер.")
	}
	if err := checkNoSecrets(ctx, body); err != nil {
		return knowledgeDocResponse{}, huma.Error422UnprocessableEntity("Документ скрыт политикой безопасности: обнаружены возможные секреты или проверка недоступна.")
	}

	var updatedAt, updatedSHA string
	if fileMeta, merr := repo.FileLastModified(ctx, sha, relPath); merr == nil {
		if meta, exists := fileMeta[relPath]; exists {
			updatedAt = meta.UpdatedAt
			updatedSHA = meta.ShortSHA
		}
	}
	category, kind := classifyKnowledgeDoc(relPath)
	return knowledgeDocResponse{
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
		if viking.ValidateResourceURI(raw, "") != nil {
			return "", huma.Error400BadRequest("Некорректный viking:// URI документа.")
		}
		switch {
		case strings.HasPrefix(raw, "viking://resources/git/"):
			rest := strings.TrimPrefix(raw, "viking://resources/git/")
			uriRepoKey, docRel, ok := strings.Cut(rest, "/")
			if !ok || uriRepoKey == "" || docRel == "" {
				return "", huma.Error400BadRequest("Некорректный viking:// URI репозитория.")
			}
			if repoKey == "" || uriRepoKey != repoKey {
				return "", huma.Error403Forbidden("Доступ к документам другого репозитория запрещён.")
			}
			rel = docRel
		case strings.HasPrefix(raw, "viking://resources/local/"):
			rel = strings.TrimPrefix(raw, "viking://resources/local/")
			if rel == "" {
				return "", huma.Error400BadRequest("Некорректный локальный viking:// URI.")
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
	if !isAllowedKnowledgeDocRoot(rel) || !isLocalSearchDocument(rel) {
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

func knowledgeDocCanonicalURI(repoKey, rel string) string {
	if repoKey != "" {
		candidate := "viking://resources/git/" + repoKey + "/"
		if viking.ValidateResourceURI(candidate, "") == nil {
			return candidate + rel
		}
	}
	return "viking://resources/local/" + rel
}

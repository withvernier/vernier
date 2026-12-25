// Package knowledge reads OpenSpec catalogs and documents from Git.
// The host chooses the repository and branch and supplies the secret policy.
package knowledge

import (
	"context"
	"strings"
	"sync"

	"golang.org/x/sync/singleflight"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

// SecretCheck applies Desk's ingress policy to checklist and document bodies.
type SecretCheck func(context.Context, ...string) error

type KnowledgeSpecDocument struct {
	openspec.SpecDocument
	UpdatedAt  string `json:"updated_at,omitempty"`
	UpdatedSHA string `json:"updated_sha,omitempty"`
}

type KnowledgeDecisionDocument struct {
	openspec.DecisionDocument
	UpdatedAt  string `json:"updated_at,omitempty"`
	UpdatedSHA string `json:"updated_sha,omitempty"`
}

type KnowledgeResponse struct {
	Specs          []KnowledgeSpecDocument       `json:"specs"`
	ADRs           []KnowledgeDecisionDocument   `json:"adrs"`
	Architecture   openspec.Architecture         `json:"architecture"`
	Checklists     map[string]openspec.Checklist `json:"checklists"`
	SHA            string                        `json:"sha"`
	Branch         string                        `json:"branch"`
	Reflexion      *openspec.ReflexionReport     `json:"reflexion,omitempty"`
	ReflexionError string                        `json:"reflexion_error,omitempty"`
}

// Cache coalesces concurrent readers for a single project and policy.
// Its zero value is ready to use.
type Cache struct {
	mu       sync.Mutex
	key      string
	entry    KnowledgeResponse
	bm25     bm25Entry
	hasEntry bool
	group    singleflight.Group
	builds   int64
}

func (c *Cache) BuildCount() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.builds
}

// Read resolves the selected branch once so the cache key and snapshot
// always refer to the same commit, even if the branch moves during a load.
func (c *Cache) Read(ctx context.Context, repo gitcheck.Repository, checkNoSecrets SecretCheck) (KnowledgeResponse, error) {
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return KnowledgeResponse{}, deskkit.ServiceUnavailable("Целевая ветка Git недоступна.", err)
	}
	return c.GetOrLoad(ctx, repo, sha, func(loadCtx context.Context) (KnowledgeResponse, error) {
		return BuildSnapshot(loadCtx, repo, sha, checkNoSecrets)
	})
}

// GetOrLoad coalesces readers for the same repository, branch and commit.
// Local shadow files also invalidate the key. A canceled caller stops waiting
// without interrupting the load shared by other readers.
func (c *Cache) GetOrLoad(ctx context.Context, repo gitcheck.Repository, sha string, load func(context.Context) (KnowledgeResponse, error)) (KnowledgeResponse, error) {
	key := repo.Key + "\x00" + repo.Path + "\x00" + repo.Branch + "\x00" + sha
	if fp := shadowKnowledgeFingerprint(repo.Path); fp != "" {
		key += "\x00shadow\x00" + fp
	}

	c.mu.Lock()
	if c.hasEntry && c.key == key {
		resp := c.entry
		c.mu.Unlock()
		return resp, nil
	}
	c.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return KnowledgeResponse{}, err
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
		return KnowledgeResponse{}, ctx.Err()
	case res := <-ch:
		resp, _ := res.Val.(KnowledgeResponse)
		return resp, res.Err
	}
}

func isActiveChecklistDocument(name string) bool {
	if strings.HasPrefix(name, "openspec/changes/archive/") {
		return false
	}
	return openspec.IsChecklistDocument(name)
}

// BuildSnapshot reads a specific commit without resolving the branch again.
// Drift checks use an explicit SHA even if the active branch changes.
func BuildSnapshot(ctx context.Context, repo gitcheck.Repository, sha string, checkNoSecrets SecretCheck) (KnowledgeResponse, error) {
	files, err := repo.Documents(ctx, sha, openspec.IsDocument, "openspec/architecture.yaml", "openspec/specs", "docs/adr")
	if err != nil {
		return KnowledgeResponse{}, deskkit.UnprocessableEntity("Проверьте размер и тип файлов каталога в Git.", err)
	}
	fromShadow := false
	var fileMeta map[string]gitcheck.FileCommitInfo
	if len(files) == 0 {
		files, fileMeta, err = loadShadowKnowledgeDocuments(repo.Path)
		if err != nil {
			return KnowledgeResponse{}, deskkit.UnprocessableEntity("Проверьте размер и тип локальных файлов OpenSpec.", err)
		}
		if len(files) == 0 {
			return KnowledgeResponse{}, deskkit.NotFound("В целевой ветке пока нет спецификаций OpenSpec.")
		}
		fromShadow = true
	}
	library, err := openspec.ReadLibrary(files)
	if err != nil {
		return KnowledgeResponse{}, deskkit.UnprocessableEntity("В каталоге есть ошибки. Проверьте спецификации, ADR и карту C4.", err)
	}

	var reflexion *openspec.ReflexionReport
	var reflexionErr string
	var checklistDocs map[string]string
	var checklistErr error
	if fromShadow {
		reflexion, reflexionErr = checkPathReflexion(repo.Path, library.Architecture)
		checklistDocs, checklistErr = loadShadowChecklistDocuments(repo.Path)
	} else {
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			fileMeta, _ = repo.FileLastModified(ctx, sha, "docs/adr", "openspec/specs")
		}()
		go func() {
			defer wg.Done()
			reflexion, reflexionErr = checkCommitReflexion(ctx, repo, sha, library.Architecture)
		}()
		go func() {
			defer wg.Done()
			checklistDocs, checklistErr = repo.Documents(ctx, sha, isActiveChecklistDocument, "openspec/changes")
		}()
		wg.Wait()
	}

	var specs []KnowledgeSpecDocument
	if len(library.Specs) > 0 {
		specs = make([]KnowledgeSpecDocument, len(library.Specs))
		for i, s := range library.Specs {
			doc := KnowledgeSpecDocument{SpecDocument: s}
			if meta, ok := fileMeta[s.Path]; ok {
				doc.UpdatedAt = meta.UpdatedAt
				doc.UpdatedSHA = meta.ShortSHA
			}
			specs[i] = doc
		}
	}
	var adrs []KnowledgeDecisionDocument
	if len(library.ADRs) > 0 {
		adrs = make([]KnowledgeDecisionDocument, len(library.ADRs))
		for i, adr := range library.ADRs {
			doc := KnowledgeDecisionDocument{DecisionDocument: adr}
			if meta, ok := fileMeta[adr.Path]; ok {
				doc.UpdatedAt = meta.UpdatedAt
				doc.UpdatedSHA = meta.ShortSHA
			}
			adrs[i] = doc
		}
	}

	// A missing or unreadable work list must not block the specification catalog.
	var lists map[string]openspec.Checklist
	if checklistErr == nil {
		lists = openspec.Checklists(checklistDocs)
		for change, list := range lists {
			if checkNoSecrets == nil || checkNoSecrets(ctx, list.Body) != nil {
				delete(lists, change)
			}
		}
	}
	return KnowledgeResponse{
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

func checkCommitReflexion(ctx context.Context, repo gitcheck.Repository, sha string, arch openspec.Architecture) (*openspec.ReflexionReport, string) {
	if treeFS, err := repo.SourceTreeFS(ctx, sha); err == nil {
		report, rerr := openspec.CheckReflexionFS(treeFS, arch)
		if rerr != nil {
			return nil, rerr.Error()
		}
		return &report, ""
	}
	return checkPathReflexion(repo.Path, arch)
}

func checkPathReflexion(root string, arch openspec.Architecture) (*openspec.ReflexionReport, string) {
	report, err := openspec.CheckReflexion(root, arch)
	if err != nil {
		return nil, err.Error()
	}
	return &report, ""
}

package knowledge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/runtimeconfig"
)

const (
	ragIngestMaxFiles = 1000
	ragIngestMaxFile  = int(rag.DefaultMaxFileSize)
	ragIngestMaxTotal = 32 << 20
	ragIngestMaxBody  = (ragIngestMaxTotal*4)/3 + 1<<20
	ragDocsManifest   = "manifest.json"
)

var (
	ragIngestLocks  [32]sync.Mutex
	ragIngestSlugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,58}$`)
	ragSlugUnsafe   = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// RAGIngestHandler materializes and indexes managed sources for one Desk project.
type RAGIngestHandler struct {
	*RAGHandler
	DataDir    string
	ActiveRepo func() (gitcheck.Repository, bool)
	crawlWeb   func(context.Context, string, rag.WebIngestOptions) (*rag.WebManifest, error)
}

type ragIngestIdentity struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

type ragDocsIngestRequest struct {
	ragIngestIdentity
	URL    string `json:"url"`
	Prefix string `json:"prefix"`
	Trust  string `json:"trust"`
}

type ragFolderIngestRequest struct {
	ragIngestIdentity
	RootPath string          `json:"root_path"`
	Files    []ragUploadFile `json:"files"`
}

type ragUploadFile struct {
	RelativePath  string  `json:"relative_path"`
	Path          string  `json:"path"`
	ContentBase64 *string `json:"content_base64"`
}

type ragIngestError struct {
	status  int
	message string
}

func (e ragIngestError) Error() string { return e.message }

func decodeRAGIngest(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		if err = dec.Decode(new(json.RawMessage)); err == io.EOF {
			return nil
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return ragIngestError{http.StatusRequestEntityTooLarge, "Ingest request body exceeds the byte limit."}
	}
	return ragIngestError{http.StatusBadRequest, "Expected a single JSON request object."}
}

func writeRAGIngestError(w http.ResponseWriter, r *http.Request, err error) {
	var requestErr ragIngestError
	if errors.As(err, &requestErr) {
		deskkit.WriteSecurityError(w, r, requestErr.status, requestErr.message)
		return
	}
	log.Printf("RAG ingest: %v", err)
	deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
}

func (id *ragIngestIdentity) setDefaults(slug, title string) error {
	id.Slug = strings.TrimSpace(id.Slug)
	id.Title = strings.TrimSpace(id.Title)
	if id.Slug == "" {
		id.Slug = slug
	}
	if id.Title == "" {
		id.Title = title
	}
	if !ragIngestSlugRE.MatchString(id.Slug) {
		return ragIngestError{http.StatusBadRequest, "Use a slug of 1–59 lowercase letters, digits, dots, underscores or hyphens, starting with a letter or digit."}
	}
	if len(id.Title) > 512 || strings.ContainsRune(id.Title, 0) {
		return ragIngestError{http.StatusBadRequest, "Invalid source title."}
	}
	return nil
}

func ragIngestSlug(label, identity string) string {
	label = strings.Trim(ragSlugUnsafe.ReplaceAllString(strings.ToLower(label), "-"), "-._")
	if label == "" {
		label = "source"
	}
	digest := sha256.Sum256([]byte(identity))
	return fmt.Sprintf("%.42s-%x", label, digest[:8])
}

func (h *RAGIngestHandler) IngestDocs(w http.ResponseWriter, r *http.Request) {
	var req ragDocsIngestRequest
	if err := decodeRAGIngest(w, r, &req, 64<<10); err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	if req.Trust != "" && req.Trust != "untrusted" {
		writeRAGIngestError(w, r, ragIngestError{http.StatusBadRequest, "Documentation sources require untrusted indexing."})
		return
	}
	entry, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || entry.Hostname() == "" || entry.User != nil || (entry.Scheme != "https" && entry.Scheme != "http") {
		writeRAGIngestError(w, r, ragIngestError{http.StatusBadRequest, "Provide an HTTP(S) documentation URL without credentials."})
		return
	}
	entry.Fragment, entry.RawFragment = "", ""
	req.Prefix = strings.TrimSpace(req.Prefix)
	prefix := path.Clean("/" + req.Prefix)
	entryPath := path.Clean("/" + entry.Path)
	if (req.Prefix != "" && (!strings.HasPrefix(req.Prefix, "/") || strings.ContainsAny(req.Prefix, "?#\\%"))) ||
		(prefix != "/" && entryPath != prefix && !strings.HasPrefix(entryPath, prefix+"/")) {
		writeRAGIngestError(w, r, ragIngestError{http.StatusBadRequest, "Provide a URL path prefix containing the entry URL."})
		return
	}
	if err := req.setDefaults(ragIngestSlug(entry.Hostname(), entry.String()+"\n"+prefix), entry.Hostname()); err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	h.ingest(w, r, "docs-"+req.Slug, req.Title, false, func(ctx context.Context, stage string) error {
		return h.crawlDocumentation(ctx, stage, entry.String(), prefix)
	})
}

func (h *RAGIngestHandler) SyncDocs(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if slug, ok := strings.CutPrefix(key, "docs-"); !ok || !ragIngestSlugRE.MatchString(slug) {
		writeRAGIngestError(w, r, ragIngestError{http.StatusBadRequest, "Invalid documentation source key."})
		return
	}
	h.ingest(w, r, key, "", true, func(ctx context.Context, stage string) error {
		var manifest rag.WebManifest
		data, err := os.ReadFile(filepath.Join(stage, ragDocsManifest))
		if errors.Is(err, fs.ErrNotExist) {
			return ragIngestError{http.StatusNotFound, "Documentation source has no crawl manifest."}
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &manifest); err != nil {
			return err
		}
		return h.crawlDocumentation(ctx, stage, manifest.EntryURL, manifest.Prefix)
	})
}

func (h *RAGIngestHandler) crawlDocumentation(ctx context.Context, stage, entryURL, prefix string) error {
	crawl := h.crawlWeb
	if crawl == nil {
		crawl = rag.IngestWeb
	}
	if _, err := crawl(ctx, entryURL, rag.WebIngestOptions{OutputDir: stage, Prefix: prefix}); err != nil {
		return ragIngestError{http.StatusBadGateway, "Documentation crawl failed. Check the URL, crawl scope and source slug."}
	}
	return nil
}

func (h *RAGIngestHandler) IngestPackages(w http.ResponseWriter, r *http.Request) {
	if h.ActiveRepo == nil {
		writeRAGIngestError(w, r, ragIngestError{http.StatusConflict, "No active repository."})
		return
	}
	repo, ok := h.ActiveRepo()
	if !ok || !filepath.IsAbs(repo.Path) {
		writeRAGIngestError(w, r, ragIngestError{http.StatusConflict, "No active repository."})
		return
	}
	slug := strings.ToLower(repo.Key)
	if !ragIngestSlugRE.MatchString(slug) {
		slug = ragIngestSlug(filepath.Base(repo.Path), repo.Path)
	}
	h.ingest(w, r, "pkg-"+slug, "Packages for "+slug, false, func(ctx context.Context, stage string) error {
		docs, err := rag.IngestPackages(ctx, repo.Path, rag.PackageIngestOptions{})
		if err != nil {
			return err
		}
		if len(docs) == 0 {
			return ragIngestError{http.StatusUnprocessableEntity, "No installed dependency documentation was found."}
		}
		for _, doc := range docs {
			id := strings.Join([]string{doc.Ecosystem, doc.Package, doc.Version, doc.SourcePath}, "\x00")
			name := fmt.Sprintf("%x.md", sha256.Sum256([]byte(id)))
			if err := os.WriteFile(filepath.Join(stage, name), []byte(doc.Markdown), 0600); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
}

func (h *RAGIngestHandler) IngestFolder(w http.ResponseWriter, r *http.Request) {
	var req ragFolderIngestRequest
	if err := decodeRAGIngest(w, r, &req, ragIngestMaxBody); err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	root := strings.TrimSpace(req.RootPath)
	if (root == "" && len(req.Files) == 0) || (root != "" && req.Files != nil) {
		writeRAGIngestError(w, r, ragIngestError{http.StatusBadRequest, "Provide either a root_path or a nonempty files array."})
		return
	}
	var slug, title string
	if root != "" {
		resolved, err := h.resolveIngestFolder(r.Context(), root)
		if err != nil {
			writeRAGIngestError(w, r, err)
			return
		}
		root = resolved
		title = filepath.Base(root)
		slug = ragIngestSlug(title, root)
	} else {
		if err := normalizeRAGUploads(req.Files); err != nil {
			writeRAGIngestError(w, r, err)
			return
		}
		slug = strings.ToLower(rand.Text())
		title = "Uploaded folder"
	}
	if err := req.setDefaults(slug, title); err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	h.ingest(w, r, "drop-"+req.Slug, req.Title, false, func(ctx context.Context, stage string) error {
		if root != "" {
			return copyRAGFolder(ctx, root, stage)
		}
		return writeRAGUploads(ctx, stage, req.Files)
	})
}

func (h *RAGIngestHandler) resolveIngestFolder(ctx context.Context, root string) (string, error) {
	badRoot := ragIngestError{http.StatusBadRequest, "Provide an absolute directory or a directory within the active repository."}
	if !filepath.IsAbs(root) {
		if h.ActiveRepo == nil || !filepath.IsLocal(root) {
			return "", badRoot
		}
		repo, ok := h.ActiveRepo()
		if !ok {
			return "", badRoot
		}
		root, ok = resolveAllowedRAGRoot(filepath.Join(repo.Path, root), RAGPathPolicy{RepoRoot: repo.Path})
		if !ok {
			return "", badRoot
		}
	}
	root = filepath.Clean(root)
	if policy := h.effectivePathPolicy(ctx); policy.Remote {
		resolved, ok := resolveAllowedRAGRoot(root, policy)
		if !ok {
			return "", ragIngestError{http.StatusForbidden, "root_path is outside the allowed directories."}
		}
		root = resolved
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", badRoot
	}
	return root, nil
}

func normalizeRAGUploads(files []ragUploadFile) error {
	if len(files) > ragIngestMaxFiles {
		return ragIngestError{http.StatusRequestEntityTooLarge, "Folder exceeds the file count limit."}
	}
	seen := make(map[string]bool, len(files))
	for i := range files {
		file := &files[i]
		if file.Path != "" {
			if file.RelativePath != "" && file.RelativePath != file.Path {
				return ragIngestError{http.StatusBadRequest, "Uploaded path fields disagree."}
			}
			file.RelativePath = file.Path
		}
		name := file.RelativePath
		if _, err := filepath.Localize(name); err != nil || name == "." || len(name) > 1024 ||
			strings.ContainsAny(name, "\\:") || strings.ContainsFunc(name, unicode.IsControl) {
			return ragIngestError{http.StatusBadRequest, "Invalid relative_path in uploaded folder."}
		}
		for _, part := range strings.Split(name, "/") {
			if strings.TrimRight(part, " .") != part {
				return ragIngestError{http.StatusBadRequest, "Invalid relative_path in uploaded folder."}
			}
		}
		if seen[name] || file.ContentBase64 == nil {
			return ragIngestError{http.StatusBadRequest, "Provide unique relative paths and content_base64 for all files."}
		}
		if len(*file.ContentBase64) > base64.StdEncoding.EncodedLen(ragIngestMaxFile) {
			return ragIngestError{http.StatusRequestEntityTooLarge, "Uploaded file exceeds the byte limit."}
		}
		seen[name] = true
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return ragIngestError{http.StatusBadRequest, "Uploaded paths collide."}
			}
		}
	}
	return nil
}

func writeRAGUploads(ctx context.Context, stage string, files []ragUploadFile) error {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	total := 0
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := base64.StdEncoding.Strict().DecodeString(*file.ContentBase64)
		if err != nil {
			return ragIngestError{http.StatusBadRequest, "Invalid content_base64 in uploaded folder."}
		}
		total += len(data)
		if len(data) > ragIngestMaxFile || total > ragIngestMaxTotal {
			return ragIngestError{http.StatusRequestEntityTooLarge, "Uploaded folder exceeds the byte limit."}
		}
		if err := writeRAGSnapshotFile(root, filepath.FromSlash(file.RelativePath), data); err != nil {
			if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
				return ragIngestError{http.StatusBadRequest, "Uploaded paths collide or are invalid."}
			}
			return err
		}
	}
	return nil
}

func writeRAGSnapshotFile(root *os.Root, name string, data []byte) error {
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func copyRAGFolder(ctx context.Context, source, stage string) error {
	scan, err := rag.ScanDir(ctx, source, rag.ScanOptions{MaxFileSize: rag.DefaultMaxFileSize})
	if err != nil {
		return err
	}
	if len(scan.Files) > ragIngestMaxFiles || scan.SkippedTooLarge != 0 {
		return ragIngestError{http.StatusRequestEntityTooLarge, "Local folder exceeds the file count or size limit."}
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	total := 0
	for _, file := range scan.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := rag.ReadFileSafe(source, file.RelPath, rag.DefaultMaxFileSize)
		if err != nil {
			return err
		}
		total += len(data)
		if total > ragIngestMaxTotal {
			return ragIngestError{http.StatusRequestEntityTooLarge, "Local folder exceeds the byte limit."}
		}
		if err := writeRAGSnapshotFile(root, filepath.FromSlash(file.RelPath), data); err != nil {
			return err
		}
	}
	return nil
}

func (h *RAGIngestHandler) ingest(w http.ResponseWriter, r *http.Request, key, title string, syncDocs bool, populate func(context.Context, string) error) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(ragReindexWriteTimeout))
	ctx, cancel := context.WithTimeout(r.Context(), ragReindexWriteTimeout)
	defer cancel()
	src, stats, err := h.ingestSource(ctx, key, title, syncDocs, populate)
	if err != nil {
		writeRAGIngestError(w, r, err)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, struct {
		Source map[string]any `json:"source"`
		RAGReindexResponse
	}{Source: ragSourceToMap(src), RAGReindexResponse: stats})
}

func (h *RAGIngestHandler) ingestSource(ctx context.Context, key, title string, syncDocs bool, populate func(context.Context, string) error) (dbgen.RagListSourcesRow, RAGReindexResponse, error) {
	var result dbgen.RagListSourcesRow
	stats := RAGReindexResponse{Mode: "lexical_only"}
	if !filepath.IsAbs(h.DataDir) || h.RAGHandler == nil || h.Service == nil || h.Service.db == nil {
		return result, stats, errors.New("RAG ingest storage is unavailable")
	}
	cache := filepath.Join(h.DataDir, "rag-cache")
	dest := filepath.Join(cache, key)
	lock := &ragIngestLocks[int(sha256.Sum256([]byte(dest))[0])%len(ragIngestLocks)]
	lock.Lock()
	defer lock.Unlock()
	q := dbgen.New(h.Service.db)
	src, err := q.RagGetSource(ctx, key)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return result, stats, err
	}
	if syncDocs && errors.Is(err, pgx.ErrNoRows) {
		return result, stats, ragIngestError{http.StatusNotFound, "Documentation source was not found."}
	}
	if err == nil && src.RootPath != dest {
		return result, stats, ragIngestError{http.StatusConflict, "Source key is already registered for another directory."}
	}
	if syncDocs {
		title = src.Title
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		return result, stats, err
	}

	docs := strings.HasPrefix(key, "docs-")
	globs := json.RawMessage(`[]`)
	if docs {
		globs = json.RawMessage(`["*.md"]`)
	}
	params := dbgen.RagUpsertSourceParams{
		SourceKey: key, Title: title, RootPath: dest, Authority: rag.AuthorityProduct,
		Trust: "untrusted", IncludeGlobs: globs,
	}
	err = publishRAGSnapshot(cache, dest, docs, func(stage string) error {
		return populate(ctx, stage)
	}, func() error {
		_, err := q.RagUpsertSource(ctx, params)
		return err
	})
	if err != nil {
		return result, stats, err
	}

	// ReindexSource commits documents incrementally. Keep the published snapshot
	// available for retries if indexing is interrupted.
	defer h.Service.ResetVectorCache()
	emb := h.Service.Embedder()
	available := emb != nil && emb.Available(ctx)
	pdf := rag.DefaultPDFToTextConverter()
	pdf.Timeout = profile.Integrations.PDFTimeout
	opts := rag.ExtractOptions{PDFConverter: pdf, MaxFileBytes: int64(profile.Integrations.MaxFileBytes)}
	force := src.SourceKey != "" && (src.Trust != params.Trust || src.Authority != params.Authority)
	result = dbgen.RagListSourcesRow{
		SourceKey: key, Title: title, RootPath: dest, Trust: params.Trust, Authority: params.Authority, IncludeGlobs: globs,
	}
	if err := h.Service.ReindexSource(ctx, result, force, emb, &available, &stats, opts); err != nil {
		return result, stats, err
	}
	if available {
		stats.Mode = "hybrid"
	}
	row, err := q.RagGetSource(ctx, key)
	return dbgen.RagListSourcesRow(row), stats, err
}

func publishRAGSnapshot(cache, dest string, seed bool, populate func(string) error, register func() error) error {
	if err := os.Mkdir(cache, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if info, err := os.Lstat(cache); err != nil || !info.IsDir() {
		return fmt.Errorf("invalid RAG cache directory: %s", cache)
	}
	info, err := os.Lstat(dest)
	exists := err == nil
	if exists && !info.IsDir() || !exists && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("invalid RAG cache source: %s", dest)
	}
	tmp, err := os.MkdirTemp(cache, ".ingest-")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()
	next, previous := filepath.Join(tmp, "next"), filepath.Join(tmp, "previous")
	if err := os.Mkdir(next, 0700); err != nil {
		return err
	}
	if seed && exists {
		if err := copyRAGDocsCache(dest, next); err != nil {
			return err
		}
	}
	if err := populate(next); err != nil {
		return err
	}
	if exists {
		if err := os.Rename(dest, previous); err != nil {
			return err
		}
	}
	restore := func(cause error) error {
		if !exists {
			return cause
		}
		if err := os.Rename(previous, dest); err != nil {
			cleanup = false
			return errors.Join(cause, err)
		}
		return cause
	}
	if err := os.Rename(next, dest); err != nil {
		return restore(err)
	}
	if err := register(); err != nil {
		if moveErr := os.Rename(dest, next); moveErr != nil {
			cleanup = false
			return errors.Join(err, moveErr)
		}
		return restore(err)
	}
	return nil
}

func copyRAGDocsCache(source, stage string) error {
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != ragDocsManifest && filepath.Ext(name) != ".md" {
			continue
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("invalid documentation cache file: %s", name)
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, name), data, 0600); err != nil {
			return err
		}
	}
	return nil
}

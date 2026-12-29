package traceimport

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	gitcheck "vernier/plugins/trace-import/internal/gitcmd"
	"vernier/plugins/trace-import/internal/projectid"
)

const (
	maxTraceImportMetadataBytes = 64 << 10
	maxTraceImportOwnerPaths    = 16
	maxTraceImportOwnerPath     = maxTraceImportMetadataBytes / maxTraceImportOwnerPaths
)

type traceImportSkip string

func (s traceImportSkip) Error() string { return string(s) }

const (
	traceImportCheckoutUnverified traceImportSkip = "checkout_unverified"
	traceImportSourceUnavailable  traceImportSkip = "source_unavailable"
	traceImportOwnershipMissing   traceImportSkip = "ownership_missing"
	traceImportOwnershipMalformed traceImportSkip = "ownership_malformed"
	traceImportOwnershipOversized traceImportSkip = "ownership_oversized"
	traceImportOwnershipConflict  traceImportSkip = "ownership_conflict"
	traceImportRepositoryMismatch traceImportSkip = "repository_mismatch"
	traceImportPayloadUnavailable traceImportSkip = "payload_unavailable"
)

type traceImportScope struct {
	repo traceImportRepository
}

type traceImportRepository struct {
	projectRoot string
	commonDir   string
}

func newTraceImportScope(ctx context.Context, checkout string) (traceImportScope, error) {
	repo, ok := resolveTraceImportRepository(ctx, checkout)
	if !ok {
		return traceImportScope{}, traceImportCheckoutUnverified
	}
	return traceImportScope{repo: repo}, nil
}

func resolveTraceImportRepository(ctx context.Context, path string) (traceImportRepository, bool) {
	if !validTraceImportOwnerPath(path) {
		return traceImportRepository{}, false
	}
	dir, err := filepath.EvalSymlinks(path)
	if err != nil || !validTraceImportOwnerPath(dir) {
		return traceImportRepository{}, false
	}
	projectRoot, ok := projectid.Resolve(dir)
	if !ok {
		return traceImportRepository{}, false
	}

	// projectid maps a common directory named .git to its parent for Desk lookup.
	// Keep the exact common directory too, since distinct Git directories can map to the same parent.
	out, err := gitcheck.DirRaw(ctx, dir, "rev-parse", "--path-format=absolute", "--is-inside-work-tree", "--git-common-dir")
	inside, common, found := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	if err != nil || !found || inside != "true" || !validTraceImportOwnerPath(common) {
		return traceImportRepository{}, false
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil || !validTraceImportOwnerPath(common) {
		return traceImportRepository{}, false
	}
	return traceImportRepository{projectRoot: projectRoot, commonDir: common}, true
}

func validTraceImportOwnerPath(path string) bool {
	return len(path) <= maxTraceImportOwnerPath && utf8.ValidString(path) &&
		filepath.IsAbs(path) && filepath.Clean(path) == path && strings.TrimSpace(path) == path &&
		strings.IndexFunc(path, unicode.IsControl) == -1
}

// readPayload gates a single session. Database adapters must acquire all owner
// paths and run the payload query for that session in the same read-only snapshot.
func (s traceImportScope) readPayload(ctx context.Context, owners []string, openPayload func() error) error {
	if s.repo.commonDir == "" {
		return traceImportCheckoutUnverified
	}
	if len(owners) == 0 {
		return traceImportOwnershipMissing
	}
	if len(owners) > maxTraceImportOwnerPaths {
		return traceImportOwnershipOversized
	}
	for _, owner := range owners {
		if len(owner) > maxTraceImportOwnerPath {
			return traceImportOwnershipOversized
		}
		if !validTraceImportOwnerPath(owner) {
			return traceImportOwnershipMalformed
		}
	}

	var first traceImportRepository
	for i, owner := range owners {
		repo, ok := resolveTraceImportRepository(ctx, owner)
		if !ok {
			return traceImportOwnershipMalformed
		}
		if i == 0 {
			first = repo
		} else if repo != first {
			return traceImportOwnershipConflict
		}
	}
	if first != s.repo {
		return traceImportRepositoryMismatch
	}
	if ctx.Err() != nil || openPayload == nil || openPayload() != nil {
		return traceImportPayloadUnavailable
	}
	return nil
}

// withFilePayload confines a relative session path to an adapter-selected
// source root. The metadata reader must stop at the adapter's ownership
// boundary and report all ownership claims for the session. The payload
// callback borrows the same file at offset zero after admission.
func (s traceImportScope) withFilePayload(ctx context.Context, sourceRoot, name string,
	readOwnership func(io.Reader) ([]string, error), openPayload func(*os.File) error,
) error {
	if s.repo.commonDir == "" {
		return traceImportCheckoutUnverified
	}
	if readOwnership == nil {
		return traceImportOwnershipMissing
	}
	file, err := openTraceImportSource(sourceRoot, name)
	if err != nil {
		return err
	}
	defer file.Close()

	metadata := &io.LimitedReader{
		R: io.NewSectionReader(file, 0, maxTraceImportMetadataBytes+1),
		N: maxTraceImportMetadataBytes + 1,
	}
	owners, err := readOwnership(metadata)
	if metadata.N == 0 {
		return traceImportOwnershipOversized
	}
	if err != nil {
		for _, reason := range []traceImportSkip{
			traceImportOwnershipMissing, traceImportOwnershipConflict, traceImportOwnershipOversized,
		} {
			if errors.Is(err, reason) {
				return reason
			}
		}
		return traceImportOwnershipMalformed
	}
	return s.readPayload(ctx, owners, func() error {
		if openPayload == nil {
			return traceImportPayloadUnavailable
		}
		return openPayload(file)
	})
}

// openTraceImportSource keeps source path resolution inside the trusted root,
// including when an alias changes during lookup.
func openTraceImportSource(sourceRoot, name string) (*os.File, error) {
	if !filepath.IsAbs(sourceRoot) || !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return nil, traceImportSourceUnavailable
	}
	root, err := os.OpenRoot(sourceRoot)
	if err != nil {
		return nil, traceImportSourceUnavailable
	}
	defer root.Close()
	before, err := root.Stat(name)
	if err != nil || !before.Mode().IsRegular() {
		return nil, traceImportSourceUnavailable
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, traceImportSourceUnavailable
	}
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		file.Close()
		return nil, traceImportSourceUnavailable
	}
	return file, nil
}

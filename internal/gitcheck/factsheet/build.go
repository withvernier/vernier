package factsheet

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/modfile"

	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/langast"
)

const (
	maxOutlineFileBytes = 1024 * 1024
	grepBatchSize       = 64
)

type rawDiffEntry struct {
	oldMode string
	newMode string
	oldOID  string
	newOID  string
	status  string
	path    string
}

type changedFile struct {
	path             string
	status           string
	lang             langast.Language
	isTest           bool
	isGenerated      bool
	beforeSrc        []byte
	afterSrc         []byte
	beforeOutline    langast.FileOutline
	afterOutline     langast.FileOutline
	hasBeforeOutline bool
	hasAfterOutline  bool
}

type diffState struct {
	files          []changedFile
	fileByPath     map[string]*changedFile
	goModule       string
	manifestDeltas []ManifestDelta
}

// Build constructs a diff-first Commit Fact Sheet for BaseSHA..HeadSHA.
// On timeout it fails open with Incomplete=true and partial findings.
func Build(ctx context.Context, in Input) (FactSheet, error) {
	started := time.Now()
	sheet := FactSheet{
		BaseSHA: strings.TrimSpace(in.BaseSHA),
		HeadSHA: strings.TrimSpace(in.HeadSHA),
	}
	if strings.TrimSpace(in.RepoDir) == "" {
		return sheet, errors.New("factsheet: repo_dir is required")
	}
	if sheet.BaseSHA == "" || sheet.HeadSHA == "" {
		return sheet, errors.New("factsheet: base_sha and head_sha are required")
	}

	timeout := in.Timeout
	if timeout <= 0 || timeout > DefaultTimeout {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	repo := gitcmd.Repo{Path: in.RepoDir, Timeout: timeout}
	entries, err := loadDiffEntries(ctx, repo, sheet.BaseSHA, sheet.HeadSHA)
	if err != nil {
		if isTimeoutErr(ctx, err) {
			return markIncomplete(sheet, started, "timeout"), nil
		}
		return sheet, err
	}

	state, err := loadDiffState(ctx, repo, sheet.HeadSHA, entries, &sheet)
	if err != nil {
		if isTimeoutErr(ctx, err) {
			return markIncomplete(sheet, started, "timeout"), nil
		}
		return sheet, err
	}

	// Stage 1: prepare candidates and manifest deltas in memory.
	unwiredPlan := planUnwiredChecks(state)
	impactPlan := planImpactChecks(state)

	if ctx.Err() != nil {
		return markIncomplete(sheet, started, "timeout"), nil
	}

	// Stage 2: run at most 2 batched git grep queries over head.
	wordHits, err := runBatchedGrep(ctx, repo, sheet.HeadSHA, unwiredPlan.wordTokens, true, sourceAndSQLPathspecs)
	if err != nil {
		if isTimeoutErr(ctx, err) {
			return markIncomplete(sheet, started, "timeout"), nil
		}
		return sheet, err
	}

	litTokens := mergeUniqueStrings(unwiredPlan.literalTokens, impactPlan.literalTokens)
	literalHits, err := runBatchedGrep(ctx, repo, sheet.HeadSHA, litTokens, false, sourcePathspecs)
	if err != nil {
		if isTimeoutErr(ctx, err) {
			return markIncomplete(sheet, started, "timeout"), nil
		}
		return sheet, err
	}

	// Stage 3: populate all 4 sections from cached outlines and batched grep hits.
	if err := resolveUnwired(ctx, repo, sheet.HeadSHA, state, unwiredPlan, wordHits, literalHits, &sheet); err != nil {
		if isTimeoutErr(ctx, err) {
			return markIncomplete(sheet, started, "timeout"), nil
		}
		return sheet, err
	}
	resolveImpactAndEval(state, impactPlan, literalHits, in.EvalOutcomes, &sheet)
	analyzeSurfaceAndSideEffects(state, &sheet)

	if ctx.Err() != nil {
		return markIncomplete(sheet, started, "timeout"), nil
	}
	if err := analyzeClaims(ctx, repo, sheet.HeadSHA, in.Body, state, in.EvalOutcomes, &sheet); err != nil {
		if isTimeoutErr(ctx, err) {
			return markIncomplete(sheet, started, "timeout"), nil
		}
		return sheet, err
	}
	if in.Provenance != nil {
		rep := computeFactSheetProvenance(ctx, repo, sheet.BaseSHA, sheet.HeadSHA, entries, *in.Provenance)
		sheet.Provenance = &rep
	}

	finalizeSummary(&sheet, started)
	return sheet, nil
}

func markIncomplete(sheet FactSheet, started time.Time, reason string) FactSheet {
	sheet.Incomplete = true
	sheet.IncompleteReason = reason
	finalizeSummary(&sheet, started)
	return sheet
}

func isTimeoutErr(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx.Err() != nil
}

func finalizeSummary(sheet *FactSheet, started time.Time) {
	sheet.DurationMs = time.Since(started).Milliseconds()
	unwiredCount := 0
	testOnlyCount := 0
	for _, u := range sheet.UnwiredExports {
		if u.Status == "test_only" {
			testOnlyCount++
		} else {
			unwiredCount++
		}
	}
	sheet.Summary.UnwiredExports = unwiredCount
	sheet.Summary.TestOnlyExports = testOnlyCount
	sheet.Summary.UnwiredRoutes = len(sheet.UnwiredRoutes)
	sheet.Summary.UnwiredSQL = len(sheet.UnwiredSQL)
	sheet.Summary.UnevaluatedPkgs = len(sheet.ImpactEval.UnevaluatedChangedPackages) + len(sheet.ImpactEval.UnevaluatedDownstreamPackages)
	sheet.Summary.SurfaceChanges = sheet.Surface.TotalChanges
	sheet.Summary.SideEffectHits = len(sheet.SideEffects)
	sheet.Summary.ClaimMismatches = len(sheet.Claims)
	if sheet.Provenance != nil {
		sheet.Summary.UnobservedDiffFiles = len(sheet.Provenance.UnobservedPaths)
	}
}

func loadDiffEntries(ctx context.Context, repo gitcmd.Repo, base, head string) ([]rawDiffEntry, error) {
	raw, err := gitCommandBytes(ctx, repo, "diff", "--raw", "--no-abbrev", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		base, head, "--")
	if err != nil {
		return nil, fmt.Errorf("factsheet: git diff failed: %w", err)
	}
	var entries []rawDiffEntry
	for rest := string(raw); rest != ""; {
		header, tail, okHeader := strings.Cut(rest, "\x00")
		name, next, okPath := strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if !okHeader || !okPath || len(fields) != 5 || !strings.HasPrefix(header, ":") {
			return nil, errors.New("factsheet: malformed git diff --raw -z output")
		}
		entries = append(entries, rawDiffEntry{
			oldMode: strings.TrimPrefix(fields[0], ":"),
			newMode: fields[1],
			oldOID:  fields[2],
			newOID:  fields[3],
			status:  fields[4],
			path:    name,
		})
		rest = next
	}
	return entries, nil
}

func loadDiffState(ctx context.Context, repo gitcmd.Repo, head string, entries []rawDiffEntry, sheet *FactSheet) (*diffState, error) {
	goModSpec := head + ":go.mod"
	specs := collectBatchBlobSpecs(entries, goModSpec)
	blobs, err := loadBlobsBatch(ctx, repo, specs)
	if err != nil {
		return nil, err
	}

	state := &diffState{
		files:      make([]changedFile, 0, len(entries)),
		fileByPath: make(map[string]*changedFile, len(entries)),
	}
	if modData := blobs[goModSpec]; len(modData) > 0 {
		state.goModule = modfile.ModulePath(modData)
	}

	cache := langast.DefaultBlobCache()
	for _, e := range entries {
		countDiffStatus(&sheet.Summary, e.status)
		if !gitcmd.ValidPath(e.path) || e.newMode == "120000" {
			continue
		}
		cf := buildChangedFile(e, blobs, cache)
		state.files = append(state.files, cf)
	}
	for i := range state.files {
		state.fileByPath[state.files[i].path] = &state.files[i]
		if state.files[i].path == "go.mod" && len(state.files[i].afterSrc) > 0 {
			if m := modfile.ModulePath(state.files[i].afterSrc); m != "" {
				state.goModule = m
			}
		}
	}
	state.manifestDeltas = computeManifestDeltas(state.files)
	return state, nil
}

func countDiffStatus(s *Summary, status string) {
	s.FilesChanged++
	switch status {
	case "A":
		s.FilesAdded++
	case "D":
		s.FilesDeleted++
	default:
		s.FilesModified++
	}
}

func buildChangedFile(e rawDiffEntry, blobs map[string][]byte, cache *langast.BlobOutlineCache) changedFile {
	cf := changedFile{
		path:        e.path,
		status:      e.status,
		lang:        langast.DetectByPath(e.path),
		isTest:      langast.IsTestPath(e.path) || langast.HTTPTestFile(e.path),
		isGenerated: langast.IsGeneratedPath(e.path),
	}
	if e.status != "A" && !isZeroOID(e.oldOID) {
		cf.beforeSrc = blobs[e.oldOID]
	}
	if e.status != "D" && !isZeroOID(e.newOID) {
		cf.afterSrc = blobs[e.newOID]
	}
	if !cf.isGenerated && (langast.HasGeneratedHeader(cf.afterSrc) || langast.HasGeneratedHeader(cf.beforeSrc)) {
		cf.isGenerated = true
	}
	if cf.lang == langast.LangUnknown || cf.isGenerated {
		return cf
	}
	if len(cf.beforeSrc) > 0 && len(cf.beforeSrc) <= maxOutlineFileBytes && !isBinaryBytes(cf.beforeSrc) {
		if out, err := langast.OutlineFileWithCache(cf.path, cf.beforeSrc, cache); err == nil {
			cf.beforeOutline = out
			cf.hasBeforeOutline = true
		}
	}
	if len(cf.afterSrc) > 0 && len(cf.afterSrc) <= maxOutlineFileBytes && !isBinaryBytes(cf.afterSrc) {
		if out, err := langast.OutlineFileWithCache(cf.path, cf.afterSrc, cache); err == nil {
			cf.afterOutline = out
			cf.hasAfterOutline = true
		}
	}
	return cf
}

func collectBatchBlobSpecs(entries []rawDiffEntry, extra ...string) []string {
	seen := make(map[string]bool, len(entries)*2+len(extra))
	specs := make([]string, 0, len(entries)*2+len(extra))
	add := func(spec string) {
		if spec == "" || isZeroOID(spec) || seen[spec] {
			return
		}
		seen[spec] = true
		specs = append(specs, spec)
	}
	for _, s := range extra {
		add(s)
	}
	for _, e := range entries {
		if !gitcmd.ValidPath(e.path) {
			continue
		}
		if e.status != "A" && e.oldMode != "120000" {
			add(e.oldOID)
		}
		if e.status != "D" && e.newMode != "120000" {
			add(e.newOID)
		}
	}
	return specs
}

func loadBlobsBatch(ctx context.Context, repo gitcmd.Repo, specs []string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(specs))
	if len(specs) == 0 {
		return out, nil
	}
	cmd := repo.IsolatedCommand(ctx, "cat-file", "--batch")
	var stdinBuf bytes.Buffer
	for _, s := range specs {
		stdinBuf.WriteString(s)
		stdinBuf.WriteByte('\n')
	}
	cmd.Stdin = &stdinBuf
	raw, err := gitcmd.CommandOutput(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("factsheet: git cat-file --batch failed: %w", err)
	}
	rd := bufio.NewReader(bytes.NewReader(raw))
	for _, spec := range specs {
		header, rerr := rd.ReadString('\n')
		if rerr != nil {
			break
		}
		header = strings.TrimRight(header, "\r\n")
		parts := strings.Fields(header)
		if len(parts) < 2 || parts[1] == "missing" || len(parts) < 3 {
			continue
		}
		size, perr := strconv.Atoi(parts[2])
		if perr != nil || size < 0 {
			continue
		}
		body := make([]byte, size)
		if _, rerr := io.ReadFull(rd, body); rerr != nil {
			break
		}
		_, _ = rd.ReadByte() // trailing newline after object body
		if parts[1] == "blob" {
			out[spec] = body
		}
	}
	return out, nil
}

var (
	sourcePathspecs       = []string{"*.go", "*.ts", "*.tsx", "*.js", "*.jsx", "*.mjs", "*.cjs"}
	sourceAndSQLPathspecs = []string{"*.go", "*.ts", "*.tsx", "*.js", "*.jsx", "*.mjs", "*.cjs", "*.sql"}
)

// runBatchedGrep returns token -> set of matching repo-relative files in head.
func runBatchedGrep(
	ctx context.Context,
	repo gitcmd.Repo,
	head string,
	tokens []string,
	wholeWord bool,
	pathspecs []string,
) (map[string]map[string]int, error) {
	hits := make(map[string]map[string]int, len(tokens))
	unique := mergeUniqueStrings(tokens)
	if len(unique) == 0 {
		return hits, nil
	}
	prefix := head + ":"
	for i := 0; i < len(unique); i += grepBatchSize {
		end := min(i+grepBatchSize, len(unique))
		batch := unique[i:end]
		args := []string{"grep", "-I", "-F", "-o", "-z", "--no-color"}
		if wholeWord {
			args = append(args, "-w")
		}
		for _, tok := range batch {
			args = append(args, "-e", tok)
		}
		args = append(args, head, "--")
		args = append(args, pathspecs...)

		raw, err := gitCommandBytes(ctx, repo, args...)
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				continue
			}
			return nil, fmt.Errorf("factsheet: git grep failed: %w", err)
		}
		parseGrepZOutput(raw, prefix, hits)
	}
	return hits, nil
}

func parseGrepZOutput(raw []byte, revPrefix string, hits map[string]map[string]int) {
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line == "" {
			continue
		}
		filePart, tok, ok := strings.Cut(line, "\x00")
		if !ok || tok == "" {
			continue
		}
		file := strings.TrimPrefix(filePart, revPrefix)
		if file == "" {
			continue
		}
		m := hits[tok]
		if m == nil {
			m = map[string]int{}
			hits[tok] = m
		}
		m[file]++
	}
}

func gitCommandBytes(ctx context.Context, repo gitcmd.Repo, args ...string) ([]byte, error) {
	cmd := repo.IsolatedCommand(ctx, args...)
	return gitcmd.CommandOutput(ctx, cmd)
}

func isZeroOID(oid string) bool {
	if oid == "" {
		return true
	}
	for i := range len(oid) {
		if oid[i] != '0' {
			return false
		}
	}
	return true
}

func isBinaryBytes(data []byte) bool {
	check := data[:min(len(data), 512)]
	return bytes.IndexByte(check, 0) >= 0
}

func mergeUniqueStrings(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, s := range list {
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

func isGoOrTS(lang langast.Language) bool {
	switch lang {
	case langast.LangGo, langast.LangTS, langast.LangTSX, langast.LangJS, langast.LangJSX:
		return true
	default:
		return false
	}
}

func isTSLang(lang langast.Language) bool {
	switch lang {
	case langast.LangTS, langast.LangTSX, langast.LangJS, langast.LangJSX:
		return true
	default:
		return false
	}
}

func isBarrelFile(rel string) bool {
	switch strings.ToLower(path.Base(rel)) {
	case "index.ts", "index.tsx", "index.js", "index.jsx", "index.mts", "index.mjs":
		return true
	default:
		return false
	}
}

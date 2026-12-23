package coord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/openspec"
)

// JournalRetrospectiveQuery selects ranked public candidates through the journal's q parameter.
const JournalRetrospectiveQuery = "retrospective:candidates"

const retrospectiveTTL = ChronicleTTLDays * 24 * time.Hour

// RetrospectiveObservation is supplied by the server's evidence processor. The
// commit and time identify the evidence itself, even when processing it later.
type RetrospectiveObservation struct {
	Hotspot    RetrospectiveHotspotProposal
	CommitSHA  string
	ObservedAt time.Time
	Refs       []string
}

type retrospectiveFacts struct {
	Component    string           `json:"component"`
	Signature    HotspotSignature `json:"signature"`
	FollowUp     HotspotFollowUp  `json:"follow_up"`
	Verification string           `json:"verification"`
	CandidateKey string           `json:"candidate_key"`
	Score        int32            `json:"score"`
	Paths        []string         `json:"paths"`
	CommitSHA    string           `json:"commit_sha"`
}

// RecordRetrospectiveObservation upserts a public Chronicle candidate under its
// stable hotspot key. Journal write requests cannot set the ranking columns.
func (e Journal) RecordRetrospectiveObservation(ctx context.Context, obs RetrospectiveObservation) (CoordinatorJournalEntryView, error) {
	if e.Queries == nil || strings.TrimSpace(e.Project) == "" || strings.TrimSpace(e.WorkDir) == "" {
		return CoordinatorJournalEntryView{}, errors.New("retrospective journal requires a repository binding")
	}
	scope, err := e.Queries.GetProjectIdentity(ctx, e.Project)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	p := obs.Hotspot
	name := normalizeHotspotPath(p.Path)
	if !gitcmd.ValidPath(name) || !validHotspotSignature(p.Signature) || p.IncidentCount < 2 || p.IncidentCount > 1<<31-1 {
		return CoordinatorJournalEntryView{}, deskkit.Problem("invalid retrospective hotspot")
	}
	if obs.ObservedAt.IsZero() || obs.ObservedAt.After(time.Now()) {
		return CoordinatorJournalEntryView{}, deskkit.Problem("invalid retrospective observation time")
	}
	sha := strings.ToLower(strings.TrimSpace(obs.CommitSHA))
	repo := gitcmd.Repo{Path: e.WorkDir}
	if err := repo.CheckCommit(ctx, sha); err != nil {
		return CoordinatorJournalEntryView{}, fmt.Errorf("resolve retrospective code anchor: %w", err)
	}
	component, digest, err := retrospectiveCodeAnchor(ctx, repo, sha, name)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	key := (hotspotGroup{component, name, p.Signature}).key()
	if p.Component != component || p.Key != key {
		return CoordinatorJournalEntryView{}, deskkit.Problem("retrospective hotspot does not match the observed C4 scope")
	}
	followUp, verification := hotspotFollowUp(p.Signature.Kind)
	if p.Signature.Kind == HotspotC4Boundary {
		verification = "A strict C4 reflexion fixture can check a dependency outside the owning component's allowed relations."
	}
	body := fmt.Sprintf("Observed %d independent incidents in %s (%s). Suggested follow-up: %s. %s",
		p.IncidentCount, name, component, followUp, verification)
	if p.Signature.Test != "" {
		body += fmt.Sprintf(" Test %s in %s.", p.Signature.Test, p.Signature.Package)
	}

	note, err := e.prepareChronicleNote(ctx, ChronicleEntryInput{
		Title:        "Recurring " + strings.ReplaceAll(string(p.Signature.Kind), "_", " "),
		BodyMarkdown: body, AuthorRole: AuthorRoleChief, EpistemicClass: EpistemicAgentHypothesis,
		Paths: []string{name}, CommitSHA: sha, Refs: obs.Refs,
	})
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	// Scope and signature also appear as structured facts. Reject values that
	// require redaction so those facts cannot bypass the Chronicle boundary.
	if body != note.BodyMarkdown {
		return CoordinatorJournalEntryView{}, deskkit.Problem("retrospective scope contains unsafe journal content")
	}
	facts := retrospectiveFacts{
		Component: component, Signature: p.Signature, FollowUp: followUp, Verification: verification,
		CandidateKey: key, Score: int32(p.IncidentCount), Paths: note.Paths,
		CommitSHA: note.CommitSHA,
	}
	factsRaw, err := json.Marshal(facts)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	refsRaw, err := json.Marshal(append([]string{}, note.Refs...))
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	pathsRaw, err := json.Marshal(note.Paths)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	stored, err := e.Queries.RetrospectiveUpsertCandidate(ctx, dbgen.RetrospectiveUpsertCandidateParams{
		ProjectID: scope.ProjectID, RepositoryID: scope.RepositoryID, CandidateKey: key,
		Score: facts.Score, ObservedAt: obs.ObservedAt.UTC(), EvidenceDigest: digest, CommitSha: note.CommitSHA,
		Title: note.Title, BodyMarkdown: note.BodyMarkdown, Facts: factsRaw, Refs: refsRaw, Paths: pathsRaw,
	})
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	return e.Get(ctx, stored.ID)
}

func (e Journal) listRetrospectiveCandidates(ctx context.Context, f JournalListFilter, now time.Time) (CoordinatorJournalListResponse, error) {
	res := CoordinatorJournalListResponse{Entries: []CoordinatorJournalEntryView{}}
	focus, err := NormalizeChroniclePaths(f.Paths)
	if err != nil {
		return res, err
	}
	if f.Kind != "" && f.Kind != JournalKindChronicleNote || strings.TrimSpace(e.WorkDir) == "" || strings.TrimSpace(e.Project) == "" {
		return res, nil
	}
	scope, err := e.Queries.GetProjectIdentity(ctx, e.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultJournalListLimit
	}
	limit = min(limit, maxJournalListLimit)
	rows, err := e.Queries.RetrospectiveListRankedCandidates(ctx, dbgen.RetrospectiveListRankedCandidatesParams{
		ProjectID: scope.ProjectID, RepositoryID: scope.RepositoryID,
		Since: now.Add(-retrospectiveTTL), Until: now, RowLimit: 250,
	})
	if err != nil {
		return res, err
	}
	for _, row := range rows {
		view, err := e.rankedRetrospectiveEntry(ctx, f, focus, row, now)
		if err != nil {
			return CoordinatorJournalListResponse{}, err
		}
		if view.ID == 0 {
			continue
		}
		res.Entries = append(res.Entries, view)
		if len(res.Entries) == limit {
			break
		}
	}
	res.Total = len(res.Entries)
	return res, nil
}

func (e Journal) rankedRetrospectiveEntry(ctx context.Context, f JournalListFilter, focus []string, r dbgen.RetrospectiveListRankedCandidatesRow, now time.Time) (CoordinatorJournalEntryView, error) {
	paths := decodeChroniclePaths(r.PathsJson)
	var facts retrospectiveFacts
	direct, hop, digestOK := parseChronicleDigestV1(r.SourceInputsDigest)
	if len(paths) != 1 || !gitcmd.ValidPath(paths[0]) || r.Score < 2 || r.ObservedAt.IsZero() ||
		r.ObservedAt.After(now) || now.Sub(r.ObservedAt) > retrospectiveTTL ||
		!digestOK || !chronicleBlobSHARe.MatchString(direct) || hop != "" && !chronicleBlobSHARe.MatchString(hop) ||
		json.Unmarshal(r.FactsJson, &facts) != nil || facts.Component == "" || !validHotspotSignature(facts.Signature) ||
		r.CandidateKey != (hotspotGroup{facts.Component, paths[0], facts.Signature}).key() {
		return CoordinatorJournalEntryView{}, nil
	}
	if len(focus) > 0 && !chroniclePathsOverlap(paths, focus) ||
		f.Task != "" && !slices.Contains(decodeJournalRefs(r.RefsJson), normalizeChronicleTaskKey(f.Task)) {
		return CoordinatorJournalEntryView{}, nil
	}
	repo := gitcmd.Repo{Path: e.WorkDir}
	if repo.CheckCommit(ctx, r.CommitSha) != nil {
		return CoordinatorJournalEntryView{}, ctx.Err()
	}
	if ComputeChronicleSourceInputsDigest(e.WorkDir, paths) != r.SourceInputsDigest {
		return CoordinatorJournalEntryView{}, nil
	}
	entry, err := e.Get(ctx, r.ID)
	if errors.Is(err, ErrJournalEntryNotFound) {
		return CoordinatorJournalEntryView{}, nil
	}
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	if entry.Kind != JournalKindChronicleNote || f.PinnedOnly && !entry.Pinned ||
		f.EntryDate != "" && entry.EntryDate != f.EntryDate ||
		f.DateFrom != "" && entry.EntryDate < f.DateFrom || f.DateTo != "" && entry.EntryDate > f.DateTo {
		return CoordinatorJournalEntryView{}, nil
	}
	// Keep the checked payload from the ranked query's snapshot if an upsert
	// changed the same journal row between that query and the public lookup.
	entry = mapJournalRow(entry.ID, entry.EntryDate, entry.Kind, r.Title, r.BodyMarkdown, r.FactsJson, r.RefsJson,
		entry.SkillSHA, entry.TurnID, entry.Confidentiality, entry.Pinned, entry.CreatedAt, entry.UpdatedAt)
	entry.FactsJSON["candidate_key"] = r.CandidateKey
	entry.FactsJSON["score"] = r.Score
	entry.FactsJSON["observed_at"] = r.ObservedAt
	entry.FactsJSON["paths"] = paths
	entry.FactsJSON["commit_sha"] = r.CommitSha
	entry.FactsJSON["author_role"] = AuthorRoleChief
	entry.FactsJSON["epistemic_class"] = EpistemicAgentHypothesis
	entry.FactsJSON["freshness"] = FreshnessFresh
	return entry, nil
}

// retrospectiveCodeAnchor builds the Chronicle v1 digest from committed blobs.
// The working tree is deliberately consulted only by the reader.
func retrospectiveCodeAnchor(ctx context.Context, repo gitcmd.Repo, sha, name string) (string, string, error) {
	const architecture = "openspec/architecture.yaml"
	manifests := []string{"go.mod", "package.json", "web/package.json"}
	objs, err := retrospectiveTree(ctx, repo, sha, append(slices.Clone(manifests), name, architecture))
	if err != nil {
		return "", "", err
	}
	if objs[name] == "" || objs[architecture] == "" {
		return "", "", deskkit.Problem("retrospective path or C4 architecture is absent at the observed commit")
	}
	archRaw, err := repo.Raw(ctx, "cat-file", "blob", objs[architecture])
	if err != nil {
		return "", "", err
	}
	arch, err := openspec.ParseArchitecture(string(archRaw))
	if err != nil {
		return "", "", err
	}
	component := hotspotOwners(arch, []string{name})[name]
	if component == "" {
		return "", "", deskkit.Problem("retrospective path requires an unambiguous C4 owner")
	}
	source, err := repo.Raw(ctx, "cat-file", "blob", objs[name])
	if err != nil {
		return "", "", err
	}
	deps, err := retrospectiveHop1(ctx, repo, sha, name, source, objs["go.mod"])
	if err != nil {
		return "", "", err
	}
	for _, manifest := range manifests {
		if oid := objs[manifest]; oid != "" {
			deps[manifest] = oid
		}
	}
	delete(deps, name)
	hop := sha256.New()
	names := make([]string, 0, len(deps))
	for filename := range deps {
		names = append(names, filename)
	}
	slices.Sort(names)
	for _, filename := range names {
		content, err := repo.Raw(ctx, "cat-file", "blob", deps[filename])
		if err != nil {
			return "", "", err
		}
		sum := sha256.Sum256(content)
		fmt.Fprintf(hop, "%s\x00%s\n", filename, sum[:])
	}
	hopHex := ""
	if len(names) != 0 {
		hopHex = hex.EncodeToString(hop.Sum(nil))
	}
	sum := sha256.Sum256(source)
	direct := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\n", name, sum[:]))
	return component, fmt.Sprintf("v1:direct=%x:hop1=%s", direct, hopHex), nil
}

func retrospectiveTree(ctx context.Context, repo gitcmd.Repo, sha string, paths []string) (map[string]string, error) {
	blobs := make(map[string]string)
	if len(paths) == 0 {
		return blobs, nil
	}
	raw, err := repo.Raw(ctx, append([]string{"--literal-pathspecs", "ls-tree", "-z", "--full-tree", sha, "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(string(raw), "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 3 && (fields[0] == "100644" || fields[0] == "100755") {
			blobs[name] = fields[2]
		}
	}
	return blobs, nil
}

// Discover the same immediate imports and manifests as Chronicle, but use the
// observed tree to find dependencies that have since been removed or renamed.
func retrospectiveHop1(ctx context.Context, repo gitcmd.Repo, sha, name string, source []byte, goModOID string) (map[string]string, error) {
	var paths []string
	ext := path.Ext(name)
	switch ext {
	case ".go":
		if goModOID != "" {
			mod, err := repo.Raw(ctx, "cat-file", "blob", goModOID)
			if err != nil {
				return nil, err
			}
			paths = retrospectiveGoImportDirs(name, source, string(mod))
		}
	case ".ts", ".tsx", ".js", ".jsx":
		for _, match := range chronicleTSImportRe.FindAllStringSubmatch(string(source), -1) {
			target := path.Join(path.Dir(name), match[1])
			if target == "." || !gitcmd.ValidPath(target) {
				continue
			}
			paths = append(paths, target, target+".ts", target+".tsx", target+".js", target+"/index.ts", target+"/index.tsx")
		}
	}
	blobs, err := retrospectiveTree(ctx, repo, sha, paths)
	for filename := range blobs {
		matchesImport := slices.Contains(paths, filename)
		if ext == ".go" {
			matchesImport = strings.HasSuffix(filename, ".go") && !strings.HasSuffix(filename, "_test.go") &&
				slices.Contains(paths, path.Dir(filename)+"/")
		}
		if !matchesImport {
			delete(blobs, filename)
		}
	}
	return blobs, err
}

func retrospectiveGoImportDirs(name string, source []byte, goMod string) []string {
	var module string
	for line := range strings.SplitSeq(goMod, "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "module" {
			module = strings.Trim(fields[1], `"`)
			break
		}
	}
	if module == "" {
		return nil
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, source, parser.ImportsOnly)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, imp := range f.Imports {
		value, err := strconv.Unquote(imp.Path.Value)
		dir, local := strings.CutPrefix(value, module+"/")
		if err == nil && local && gitcmd.ValidPath(dir) {
			dirs = append(dirs, dir+"/")
		}
	}
	return dirs
}

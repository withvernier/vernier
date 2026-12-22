package coord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/security"
)

const (
	JournalKindChronicleNote = "chronicle_note"
	MaxChronicleBodyBytes    = 1536
	MaxChronicleTitleBytes   = 160
	ChronicleTTLDays         = 30

	AuthorRoleChief    = "chief"
	AuthorRoleWorker   = "worker"
	AuthorRoleOperator = "operator"

	EpistemicObservedFact    = "observed_fact"
	EpistemicAgentHypothesis = "agent_hypothesis"
	EpistemicPromotedNorm    = "promoted_norm"

	FreshnessFresh           = "fresh"
	FreshnessIndirectlyStale = "indirectly_stale"
	FreshnessDirectlyStale   = "directly_stale"
	FreshnessExpired         = "expired"
)

var (
	// ErrChronicleNormativeViolation signals an imperative directive lacking an ADR/INV reference.
	ErrChronicleNormativeViolation = errors.New("нормативный файрвол хроники")
	// ErrChronicleEpistemicViolation signals a disallowed epistemic_class for the author role.
	ErrChronicleEpistemicViolation = errors.New("недопустимый epistemic_class для роли автора")

	chronicleImperativeRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(никогда\s+не|всегда\s+(?:используй|используйте|применяй|применяйте|делай|делайте|запускай|запускайте|пиши|пишите)|запрещено|must\s+never|always\s+use|never\s+use|forbidden)(?:$|[^\p{L}\p{N}_])`)
	chronicleNormRefRe    = regexp.MustCompile(`(?i)\b(?:ADR-\d{4}|INV-\d{3,4})\b`)
	chronicleCommitSHARe  = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	chronicleBlobSHARe    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	chronicleTSImportRe   = regexp.MustCompile(`(?:from\s+|import\s*\(\s*)['"](\.\.?/[^'"]+)['"]`)
)

// ChronicleEntryInput holds a chronicle_note submission before validation and persistence.
type ChronicleEntryInput struct {
	TaskKey            string         `json:"task_key,omitempty"`
	PartKey            string         `json:"part_key,omitempty"`
	RunID              int64          `json:"run_id,omitempty"`
	Title              string         `json:"title,omitempty"`
	BodyMarkdown       string         `json:"body_markdown"`
	Paths              []string       `json:"paths,omitempty"`
	CommitSHA          string         `json:"commit_sha,omitempty"`
	SourceInputsDigest string         `json:"source_inputs_digest,omitempty"`
	FactsJSON          map[string]any `json:"facts_json,omitempty"`
	Refs               []string       `json:"refs,omitempty"`
	BlobSHA256         string         `json:"blob_sha256,omitempty"`
	AuthorRole         string         `json:"author_role,omitempty"`
	EpistemicClass     string         `json:"epistemic_class,omitempty"`
	EntryDate          string         `json:"entry_date,omitempty"`
	Pinned             bool           `json:"pinned,omitempty"`
}

// ChronicleWriteRequest aliases ChronicleEntryInput for HTTP API contracts.
type ChronicleWriteRequest = ChronicleEntryInput

// ChronicleEntryView is the persisted chronicle_note representation with computed freshness.
type ChronicleEntryView struct {
	ID                 int64          `json:"id"`
	EntryDate          string         `json:"entry_date"`
	Kind               string         `json:"kind"`
	Title              string         `json:"title"`
	BodyMarkdown       string         `json:"body_markdown"`
	TaskKey            string         `json:"task_key,omitempty"`
	PartKey            string         `json:"part_key,omitempty"`
	RunID              int64          `json:"run_id,omitempty"`
	AuthorRole         string         `json:"author_role"`
	Paths              []string       `json:"paths,omitempty"`
	CommitSHA          string         `json:"commit_sha,omitempty"`
	SourceInputsDigest string         `json:"source_inputs_digest,omitempty"`
	BlobSHA256         string         `json:"blob_sha256,omitempty"`
	EpistemicClass     string         `json:"epistemic_class"`
	Freshness          string         `json:"freshness"`
	FactsJSON          map[string]any `json:"facts_json,omitempty"`
	RefsJSON           []string       `json:"refs_json,omitempty"`
	SkillSHA           string         `json:"skill_sha,omitempty"`
	Confidentiality    string         `json:"confidentiality"`
	Pinned             bool           `json:"pinned"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

// ChronicleFreshnessInput provides inputs for 1-hop freshness evaluation of a chronicle entry.
type ChronicleFreshnessInput struct {
	WorkDir            string
	Paths              []string
	CommitSHA          string
	SourceInputsDigest string
	CreatedAt          time.Time
	Pinned             bool
	Now                time.Time
}

func validDeskJournalKind(kind string) bool {
	return coordinator.ValidJournalKind(kind) || strings.EqualFold(strings.TrimSpace(kind), JournalKindChronicleNote)
}

// ValidateChronicleNoImperatives rejects normative imperatives unless an ADR-NNNN or INV-NNN reference appears nearby.
func ValidateChronicleNoImperatives(text string) error {
	for line := range strings.SplitSeq(text, "\n") {
		loc := chronicleImperativeRe.FindStringSubmatchIndex(line)
		if loc == nil {
			continue
		}
		if chronicleNormRefRe.MatchString(line) {
			continue
		}
		phrase := strings.TrimSpace(line[loc[2]:loc[3]])
		return fmt.Errorf("%w: императивная формулировка %q запрещена без ссылки на принятый ADR-NNNN или INV-NNN", ErrChronicleNormativeViolation, phrase)
	}
	return nil
}

// NormalizeChroniclePaths validates and normalizes repo-relative file paths for chronicle entries.
func NormalizeChroniclePaths(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		p := strings.TrimSpace(strings.ReplaceAll(item, "\\", "/"))
		if p == "" {
			continue
		}
		p = strings.TrimPrefix(p, "./")
		if err := validateChronicleRelPath(p); err != nil {
			return nil, err
		}
		clean := filepath.ToSlash(filepath.Clean(p))
		if err := validateChronicleRelPath(clean); err != nil {
			return nil, err
		}
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	slices.Sort(out)
	return out, nil
}

func validateChronicleRelPath(p string) error {
	if p == "" || p == "." || strings.ContainsRune(p, 0) {
		return deskkit.Problem(fmt.Sprintf("Некорректный путь %q в chronicle_note", p))
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || (len(p) >= 2 && p[1] == ':') {
		return deskkit.Problem(fmt.Sprintf("Абсолютный путь %q запрещён в chronicle_note", p))
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return deskkit.Problem(fmt.Sprintf("Путь с обходом каталогов (%q) запрещён в chronicle_note", p))
		}
	}
	return nil
}

// SanitizeChronicleInput validates, audits, redacts, and normalizes a ChronicleEntryInput.
func SanitizeChronicleInput(ctx context.Context, in ChronicleEntryInput) (ChronicleEntryInput, error) {
	role, epistemic, err := normalizeChronicleIdentity(in.AuthorRole, in.EpistemicClass)
	if err != nil {
		return ChronicleEntryInput{}, err
	}
	cleanTitle, _ := security.StripIngressUnicode(strings.TrimSpace(in.Title))
	cleanBody, _ := security.StripIngressUnicode(strings.TrimSpace(in.BodyMarkdown))
	if cleanBody == "" {
		return ChronicleEntryInput{}, deskkit.Problem("Текст chronicle_note (body_markdown) не может быть пустым")
	}
	if len(cleanBody) > MaxChronicleBodyBytes {
		return ChronicleEntryInput{}, deskkit.Problem(fmt.Sprintf("Текст chronicle_note превышает лимит %d байт (получено %d)", MaxChronicleBodyBytes, len(cleanBody)))
	}
	if cleanTitle == "" {
		cleanTitle = deriveChronicleTitle(cleanBody)
	}
	if len(cleanTitle) > MaxChronicleTitleBytes {
		cleanTitle = truncateChronicleUTF8(cleanTitle, MaxChronicleTitleBytes)
	}
	redTitle, redBody, err := auditAndRedactChronicleText(ctx, cleanTitle, cleanBody)
	if err != nil {
		return ChronicleEntryInput{}, err
	}
	paths, err := NormalizeChroniclePaths(in.Paths)
	if err != nil {
		return ChronicleEntryInput{}, err
	}
	commitSHA, blobSHA, err := validateChronicleHashes(in.CommitSHA, in.BlobSHA256)
	if err != nil {
		return ChronicleEntryInput{}, err
	}
	out := in
	out.AuthorRole = role
	out.EpistemicClass = epistemic
	out.Title = redTitle
	out.BodyMarkdown = redBody
	out.Paths = paths
	out.CommitSHA = commitSHA
	out.BlobSHA256 = blobSHA
	out.TaskKey = normalizeChronicleTaskKey(in.TaskKey)
	out.PartKey = strings.ToUpper(strings.TrimSpace(in.PartKey))
	out.SourceInputsDigest = strings.TrimSpace(in.SourceInputsDigest)
	if role == AuthorRoleWorker {
		out.Pinned = false
	}
	return out, nil
}

func normalizeChronicleIdentity(rawRole, rawEpistemic string) (string, string, error) {
	role := strings.ToLower(strings.TrimSpace(rawRole))
	if role == "" {
		role = AuthorRoleWorker
	}
	switch role {
	case AuthorRoleChief, AuthorRoleWorker, AuthorRoleOperator:
	default:
		return "", "", deskkit.Problem(fmt.Sprintf("Недопустимая роль автора %q", role))
	}
	epistemic := strings.ToLower(strings.TrimSpace(rawEpistemic))
	if role == AuthorRoleWorker {
		if epistemic == EpistemicPromotedNorm {
			return "", "", fmt.Errorf("%w: воркер не может записывать promoted_norm", ErrChronicleEpistemicViolation)
		}
		return role, EpistemicAgentHypothesis, nil
	}
	if epistemic == "" {
		return role, EpistemicObservedFact, nil
	}
	switch epistemic {
	case EpistemicObservedFact, EpistemicAgentHypothesis, EpistemicPromotedNorm:
		return role, epistemic, nil
	default:
		return "", "", fmt.Errorf("%w: неизвестный класс %q", ErrChronicleEpistemicViolation, epistemic)
	}
}

func auditAndRedactChronicleText(ctx context.Context, cleanTitle, cleanBody string) (string, string, error) {
	rep, err := security.AuditText(ctx, "coordinator_journal", cleanTitle+"\n"+cleanBody)
	if err != nil {
		return "", "", deskkit.Problem("Ошибка IFC-аудита chronicle_note (fail-closed)")
	}
	if rep.HighCount > 0 {
		rules := make([]string, 0, rep.HighCount)
		for _, f := range rep.Findings {
			if f.Severity == security.SeverityHigh {
				rules = append(rules, f.RuleID)
			}
		}
		return "", "", deskkit.Problem(fmt.Sprintf("Запись chronicle_note отклонена IFC-аудитом (%s)", strings.Join(rules, ", ")))
	}
	redTitle, _, err := security.Redact(ctx, cleanTitle)
	if err != nil {
		return "", "", deskkit.Problem("Ошибка очистки секретов заголовка chronicle_note (fail-closed)")
	}
	redBody, _, err := security.Redact(ctx, cleanBody)
	if err != nil {
		return "", "", deskkit.Problem("Ошибка очистки секретов текста chronicle_note (fail-closed)")
	}
	if coordinator.ContainsLLMConfidencePct(redTitle + "\n" + redBody) {
		return "", "", deskkit.Problem("Запись chronicle_note содержит запрещённые проценты уверенности LLM")
	}
	if err := ValidateChronicleNoImperatives(redTitle + "\n" + redBody); err != nil {
		return "", "", err
	}
	return redTitle, redBody, nil
}

func validateChronicleHashes(rawCommit, rawBlob string) (string, string, error) {
	commit := strings.ToLower(strings.TrimSpace(rawCommit))
	if commit != "" && !chronicleCommitSHARe.MatchString(commit) {
		return "", "", deskkit.Problem(fmt.Sprintf("Некорректный commit_sha %q", rawCommit))
	}
	blob := strings.ToLower(strings.TrimSpace(rawBlob))
	if blob != "" && !chronicleBlobSHARe.MatchString(blob) {
		return "", "", deskkit.Problem(fmt.Sprintf("Некорректный blob_sha256 %q", rawBlob))
	}
	return commit, blob, nil
}

func normalizeChronicleTaskKey(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToUpper(s), "VRN-") {
		return strings.ToUpper(s)
	}
	return s
}

func deriveChronicleTitle(body string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	line = strings.TrimLeft(strings.TrimSpace(line), "#*-• \t")
	if line == "" {
		return "Хроника воркера"
	}
	return truncateChronicleUTF8(line, 100)
}

func truncateChronicleUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	out := s[:maxBytes]
	for len(out) > 0 && (out[len(out)-1]&0xC0) == 0x80 {
		out = out[:len(out)-1]
	}
	if len(out) > 0 && (out[len(out)-1]&0x80) != 0 {
		out = out[:len(out)-1]
	}
	return strings.TrimSpace(out)
}

// ComputeChronicleSourceInputsDigest hashes direct paths and their 1-hop imports/manifests.
func ComputeChronicleSourceInputsDigest(workDir string, paths []string) string {
	dir := strings.TrimSpace(workDir)
	norm, err := NormalizeChroniclePaths(paths)
	if dir == "" || err != nil || len(norm) == 0 {
		return ""
	}
	direct, hop1 := computeDirectAndHop1Digests(dir, norm)
	return fmt.Sprintf("v1:direct=%s:hop1=%s", direct, hop1)
}

// EvaluateChronicleFreshness determines fresh, indirectly_stale, directly_stale, or expired status.
func EvaluateChronicleFreshness(in ChronicleFreshnessInput) string {
	return EvaluateChronicleFreshnessContext(context.Background(), in)
}

// EvaluateChronicleFreshnessContext evaluates freshness using the caller's context for git checks.
func EvaluateChronicleFreshnessContext(ctx context.Context, in ChronicleFreshnessInput) string {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !in.Pinned && !in.CreatedAt.IsZero() && now.Sub(in.CreatedAt) > time.Duration(ChronicleTTLDays)*24*time.Hour {
		return FreshnessExpired
	}
	dir := strings.TrimSpace(in.WorkDir)
	norm, err := NormalizeChroniclePaths(in.Paths)
	if dir == "" || err != nil || len(norm) == 0 {
		return FreshnessFresh
	}
	if savedDirect, savedHop1, ok := parseChronicleDigestV1(in.SourceInputsDigest); ok {
		curDirect, curHop1 := computeDirectAndHop1Digests(dir, norm)
		if curDirect != savedDirect {
			return FreshnessDirectlyStale
		}
		if savedHop1 != "" && curHop1 != savedHop1 {
			return FreshnessIndirectlyStale
		}
		return FreshnessFresh
	}
	if digest := strings.TrimSpace(in.SourceInputsDigest); digest != "" {
		curDirect, _ := computeDirectAndHop1Digests(dir, norm)
		if !strings.EqualFold(digest, curDirect) {
			return FreshnessDirectlyStale
		}
		return FreshnessFresh
	}
	if commit := strings.TrimSpace(in.CommitSHA); commit != "" {
		return evaluateChronicleGitFreshness(ctx, dir, commit, norm)
	}
	return FreshnessFresh
}

func parseChronicleDigestV1(raw string) (string, string, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "v1:direct=") {
		return "", "", false
	}
	rest := strings.TrimPrefix(s, "v1:direct=")
	direct, hop1, ok := strings.Cut(rest, ":hop1=")
	if !ok || direct == "" {
		return "", "", false
	}
	return strings.ToLower(direct), strings.ToLower(hop1), true
}

func computeDirectAndHop1Digests(workDir string, directPaths []string) (string, string) {
	direct := hashChroniclePathSet(workDir, directPaths)
	hop1Paths := collectHop1Dependencies(workDir, directPaths)
	if len(hop1Paths) == 0 {
		return direct, ""
	}
	return direct, hashChroniclePathSet(workDir, hop1Paths)
}

func hashChroniclePathSet(workDir string, paths []string) string {
	h := sha256.New()
	for _, rel := range paths {
		data, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(rel)))
		h.Write([]byte(rel))
		h.Write([]byte{0})
		if err != nil {
			h.Write([]byte("MISSING"))
		} else {
			sum := sha256.Sum256(data)
			h.Write(sum[:])
		}
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func collectHop1Dependencies(workDir string, directPaths []string) []string {
	directSet := make(map[string]bool, len(directPaths))
	for _, p := range directPaths {
		directSet[p] = true
	}
	seen := make(map[string]bool)
	add := func(rel string) {
		rel = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "../") || directSet[rel] || seen[rel] {
			return
		}
		if info, err := os.Stat(filepath.Join(workDir, filepath.FromSlash(rel))); err == nil && !info.IsDir() {
			seen[rel] = true
		}
	}
	for _, manifest := range []string{"go.mod", "package.json", "web/package.json"} {
		add(manifest)
	}
	modPath := readGoModulePath(filepath.Join(workDir, "go.mod"))
	for _, p := range directPaths {
		switch {
		case strings.HasSuffix(p, ".go") && modPath != "":
			collectGoHop1Imports(workDir, p, modPath, add)
		case strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx") || strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".jsx"):
			collectTSHop1Imports(workDir, p, add)
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func readGoModulePath(goModPath string) string {
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && fields[0] == "module" {
			return strings.Trim(fields[1], `"`)
		}
	}
	return ""
}

func collectGoHop1Imports(workDir, relPath, modPath string, add func(string)) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(workDir, filepath.FromSlash(relPath)), nil, parser.ImportsOnly)
	if err != nil {
		return
	}
	prefix := modPath + "/"
	for _, imp := range file.Imports {
		pkgPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !strings.HasPrefix(pkgPath, prefix) {
			continue
		}
		relDir := strings.TrimPrefix(pkgPath, prefix)
		entries, err := os.ReadDir(filepath.Join(workDir, filepath.FromSlash(relDir)))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
				add(relDir + "/" + name)
			}
		}
	}
}

func collectTSHop1Imports(workDir, relPath string, add func(string)) {
	data, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(relPath)))
	if err != nil {
		return
	}
	baseDir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(relPath)))
	for _, m := range chronicleTSImportRe.FindAllStringSubmatch(string(data), -1) {
		target := filepath.ToSlash(filepath.Join(baseDir, m[1]))
		for _, cand := range []string{target, target + ".ts", target + ".tsx", target + ".js", target + "/index.ts", target + "/index.tsx"} {
			add(cand)
		}
	}
}

func evaluateChronicleGitFreshness(ctx context.Context, workDir, commitSHA string, directPaths []string) string {
	repo := gitcmd.Repo{Path: workDir, Timeout: 3 * time.Second}
	args := append([]string{"diff", "--name-only", commitSHA, "HEAD", "--"}, directPaths...)
	if out, err := repo.Run(ctx, args...); err == nil && strings.TrimSpace(out) != "" {
		return FreshnessDirectlyStale
	}
	hop1 := collectHop1Dependencies(workDir, directPaths)
	if len(hop1) == 0 {
		return FreshnessFresh
	}
	hopArgs := append([]string{"diff", "--name-only", commitSHA, "HEAD", "--"}, hop1...)
	if out, err := repo.Run(ctx, hopArgs...); err == nil && strings.TrimSpace(out) != "" {
		return FreshnessIndirectlyStale
	}
	return FreshnessFresh
}

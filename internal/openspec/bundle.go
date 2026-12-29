// Package openspec reads the versioned specification catalog and freezes review inputs.
package openspec

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"go.yaml.in/yaml/v3"
)

type Bundle struct {
	Change      string            `json:"change"`
	Files       []File            `json:"files"`
	FileDigests map[string]string `json:"-"`
}
type File struct {
	Path string `json:"path"`
	Body string `json:"body"`
}

type wireBundleFile struct {
	Path       string `json:"path"`
	Body       string `json:"body"`
	BodySHA256 string `json:"body_sha256,omitempty"`
}

type wireBundle struct {
	Change string           `json:"change"`
	Files  []wireBundleFile `json:"files"`
}

// SHA256Hex returns the lowercase hexadecimal SHA-256 digest of body.
func SHA256Hex(body string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
}

// FileBodySHA256 returns the recorded SHA-256 hex digest for filePath, if any.
func (b *Bundle) FileBodySHA256(filePath string) string {
	if b == nil || len(b.FileDigests) == 0 {
		return ""
	}
	return strings.TrimSpace(b.FileDigests[filePath])
}

// MatchesFileBody reports whether actual matches the pinned file body or its recorded SHA-256 digest.
func (b *Bundle) MatchesFileBody(f File, actual string) bool {
	if f.Body != "" {
		return actual == f.Body
	}
	if digest := b.FileBodySHA256(f.Path); digest != "" {
		return strings.EqualFold(SHA256Hex(actual), digest)
	}
	return actual == f.Body
}

// MarshalJSON encodes the bundle wire form, preserving per-file body_sha256 digests when present.
func (b Bundle) MarshalJSON() ([]byte, error) {
	wb := wireBundle{Change: b.Change}
	if b.Files != nil {
		wb.Files = make([]wireBundleFile, len(b.Files))
		for i, f := range b.Files {
			wb.Files[i] = wireBundleFile{
				Path:       f.Path,
				Body:       f.Body,
				BodySHA256: b.FileBodySHA256(f.Path),
			}
		}
	}
	return json.Marshal(wb)
}

// UnmarshalJSON decodes a full or slim bundle wire form and stores per-file body_sha256 digests.
func (b *Bundle) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var wb wireBundle
	if err := json.Unmarshal(data, &wb); err != nil {
		return err
	}
	b.Change = wb.Change
	b.FileDigests = nil
	if wb.Files == nil {
		b.Files = nil
		return nil
	}
	b.Files = make([]File, len(wb.Files))
	for i, wf := range wb.Files {
		b.Files[i] = File{Path: wf.Path, Body: wf.Body}
		if digest := strings.TrimSpace(wf.BodySHA256); digest != "" {
			if b.FileDigests == nil {
				b.FileDigests = make(map[string]string, len(wb.Files))
			}
			b.FileDigests[wf.Path] = digest
		}
	}
	return nil
}

type ADR struct {
	ID           string   `json:"id" yaml:"-"`
	Title        string   `json:"title" yaml:"-"`
	Path         string   `json:"path" yaml:"-"`
	Status       string   `json:"status" yaml:"status"`
	Affects      []string `json:"affects_c4" yaml:"affects_c4"`
	Capabilities []string `json:"capabilities" yaml:"capabilities"`
}
type proposal struct {
	Task string   `yaml:"task"`
	ADRs []string `yaml:"adrs"`
}

const manifest = "openspec/architecture.yaml"

var slug = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")
var decisionPath = regexp.MustCompile(`^docs/adr/(ADR-[0-9]{4})-[a-z0-9]+(-[a-z0-9]+)*\.md$`)
var ticket = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$`)
var adrRepoPrefixes = []string{"cmd/", "internal/", "web/", "docs/", "openspec/"}

func decode(text string, out any) error {
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return fmt.Errorf("ожидался один документ YAML")
	}
	return nil
}

func front(text string, out any) (string, error) {
	body, ok := strings.CutPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "---\n")
	head, rest, end := strings.Cut(body, "\n---\n")
	if !ok || !end || !strings.HasPrefix(strings.TrimSpace(rest), "# ") {
		return "", fmt.Errorf("нужны метаданные YAML и заголовок")
	}
	return strings.TrimSpace(rest), decode(head, out)
}

func parseADR(f File) (ADR, error) {
	var a ADR
	m := decisionPath.FindStringSubmatch(f.Path)
	if m == nil {
		return a, fmt.Errorf("некорректное имя ADR %q", f.Path)
	}
	body, err := front(f.Body, &a)
	if err != nil {
		return a, fmt.Errorf("%s: %w", f.Path, err)
	}
	a.ID, a.Path = m[1], f.Path
	line, _, _ := strings.Cut(body, "\n")
	title, ok := strings.CutPrefix(line, "# "+a.ID+": ")
	if !ok || strings.TrimSpace(title) == "" || len(a.Affects) == 0 || len(a.Capabilities) == 0 ||
		!isValidADRStatus(a.Status) {
		return a, fmt.Errorf("%s: проверьте номер, заголовок, статус и связи с C4 и OpenSpec", f.Path)
	}
	a.Title = title
	return a, nil
}

func (a ADR) check(components, caps map[string]bool) error {
	for _, id := range a.Affects {
		if !components[id] {
			return fmt.Errorf("%s: неизвестный компонент C4 %s", a.ID, id)
		}
	}
	for _, id := range a.Capabilities {
		if !caps[id] {
			return fmt.Errorf("%s: неизвестная спецификация %s", a.ID, id)
		}
	}
	return nil
}

// ADRReferenceWarning describes a non-blocking missing backticked repository path
// referenced in an accepted ADR (for example, historical pre-rebrand paths).
type ADRReferenceWarning struct {
	Code    string `json:"code"`
	ADR     string `json:"adr"`
	File    string `json:"file"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidateADRReferences verifies an accepted ADR's backticked repo paths
// (cmd/, internal/, web/, docs/, openspec/) and relative .md links under root.
// Broken relative .md links and path traversal return an error; missing
// backticked repository paths are returned as non-blocking structured warnings.
func ValidateADRReferences(root *os.Root, f File) ([]ADRReferenceWarning, error) {
	a, err := parseADR(f)
	if err != nil {
		return nil, err
	}
	if ClassifyADRStatus(a.Status) != ADRStatusAccepted || root == nil {
		return nil, nil
	}
	body, err := front(f.Body, &ADR{})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.Path, err)
	}
	mask := newMarkdownBlockMask(body)
	warnings, err := bundleCheckADRCodeSpans(root, a, mask.CodeSpans)
	if err != nil {
		return nil, err
	}
	for _, target := range bundleExtractADRLinkTargets(body) {
		if err := bundleCheckADRRelativeLink(root, f.Path, target); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

// ValidateAcceptedADRPaths validates backticked repository paths and relative .md links
// for all accepted ADRs in adrs under dir.
func ValidateAcceptedADRPaths(dir string, adrs []ADR) ([]ADRReferenceWarning, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var warnings []ADRReferenceWarning
	for _, a := range adrs {
		if ClassifyADRStatus(a.Status) != ADRStatusAccepted {
			continue
		}
		f, err := read(root, a.Path)
		if err != nil {
			return nil, err
		}
		adrWarnings, err := ValidateADRReferences(root, f)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, adrWarnings...)
	}
	return warnings, nil
}

func bundleCheckADRCodeSpans(root *os.Root, a ADR, spans []markdownCodeSpanAST) ([]ADRReferenceWarning, error) {
	var warnings []ADRReferenceWarning
	seen := map[string]bool{}
	for _, sp := range spans {
		if strings.ContainsRune(sp.Text, '\n') {
			continue
		}
		raw := strings.TrimSpace(sp.Text)
		if !hasADRRepoPrefix(raw) || isADRPathPattern(raw) {
			continue
		}
		candidate, _, _ := strings.Cut(raw, "#")
		clean := path.Clean(strings.TrimSuffix(candidate, "/"))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			return nil, fmt.Errorf("%s: некорректный путь в accepted ADR: %s", a.Path, raw)
		}
		if _, err := sourceInfo(root, clean); err != nil && !seen[raw] {
			seen[raw] = true
			warnings = append(warnings, ADRReferenceWarning{
				Code:    "adr.missing-path",
				ADR:     a.ID,
				File:    a.Path,
				Path:    raw,
				Message: fmt.Sprintf("%s: отсутствующий путь в accepted ADR: %s", a.Path, raw),
			})
		}
	}
	return warnings, nil
}

func bundleExtractADRLinkTargets(body string) []string {
	norm := strings.TrimSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\r")
	doc := markdownASTParser.Parse(text.NewReader([]byte(norm)))
	var targets []string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if link, ok := n.(*ast.Link); ok {
			targets = append(targets, string(link.Destination))
		}
		return ast.WalkContinue, nil
	})
	return targets
}

func bundleCheckADRRelativeLink(root *os.Root, adrPath, rawTarget string) error {
	target := strings.TrimSpace(rawTarget)
	if target == "" || strings.HasPrefix(target, "#") || strings.Contains(target, "://") || strings.HasPrefix(strings.ToLower(target), "mailto:") {
		return nil
	}
	linkPath, _, _ := strings.Cut(target, "#")
	linkPath, _, _ = strings.Cut(linkPath, "?")
	if unescaped, err := url.PathUnescape(linkPath); err == nil {
		linkPath = unescaped
	}
	if !strings.HasSuffix(strings.ToLower(linkPath), ".md") {
		return nil
	}
	if strings.HasPrefix(linkPath, "/") {
		return fmt.Errorf("%s: некорректная относительная ссылка в accepted ADR: %s", adrPath, target)
	}
	resolved := path.Clean(path.Join(path.Dir(adrPath), linkPath))
	if resolved == "." || resolved == ".." || strings.HasPrefix(resolved, "../") {
		return fmt.Errorf("%s: некорректная относительная ссылка в accepted ADR: %s", adrPath, target)
	}
	if _, err := sourceInfo(root, resolved); err != nil {
		return fmt.Errorf("%s: мёртвая ссылка в accepted ADR: %s", adrPath, target)
	}
	return nil
}

func hasADRRepoPrefix(s string) bool {
	for _, p := range adrRepoPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func isADRPathPattern(s string) bool {
	return strings.ContainsAny(s, " \t*?{}<>[]()|\"'$,;:") || strings.Contains(s, "...")
}

// BundleValidationReport summarizes the validated contract elements of one change bundle.
type BundleValidationReport struct {
	Specs      int `json:"specs"`
	Invariants int `json:"invariants"`
	ADRs       int `json:"adrs"`
}

// Validate accepts only the contract zone of one change, referenced ADRs and the C4 manifest.
func (b *Bundle) Validate(task string) error {
	_, err := b.ValidateFS(task, nil)
	return err
}

// ValidateFS validates the contract zone of one change, referenced ADRs and the C4 manifest,
// and when fsys is non-nil verifies INV-* verification paths against fsys.
func (b *Bundle) ValidateFS(task string, fsys fs.FS) (BundleValidationReport, error) {
	if b == nil || !slug.MatchString(b.Change) || b.Change == "archive" || !ticket.MatchString(task) {
		return BundleValidationReport{}, fmt.Errorf("проверьте имя изменения и номер задачи")
	}
	prefix := "openspec/changes/" + b.Change + "/"
	var p proposal
	var arch Architecture
	var hasManifest, hasProposal bool
	decisions := map[string]ADR{}
	specBodies := map[string]string{}
	var deltas []string
	last := ""
	for _, f := range b.Files {
		if f.Path <= last || !utf8.ValidString(f.Body) || strings.ContainsRune(f.Body, 0) || strings.TrimSpace(f.Body) == "" {
			return BundleValidationReport{}, fmt.Errorf("проверьте порядок, уникальность и текст файлов OpenSpec: %q", f.Path)
		}
		last = f.Path
		switch {
		case f.Path == manifest:
			if err := decode(f.Body, &arch); err != nil {
				return BundleValidationReport{}, fmt.Errorf("%s: %w", manifest, err)
			}
			hasManifest = true
		case f.Path == prefix+"proposal.md":
			if _, err := front(f.Body, &p); err != nil {
				return BundleValidationReport{}, fmt.Errorf("%s: %w", f.Path, err)
			}
			hasProposal = true
		case decisionPath.MatchString(f.Path):
			a, err := parseADR(f)
			if err != nil {
				return BundleValidationReport{}, err
			}
			if _, dup := decisions[a.ID]; dup {
				return BundleValidationReport{}, fmt.Errorf("повтор %s", a.ID)
			}
			decisions[a.ID] = a
		default:
			cap := path.Base(path.Dir(f.Path))
			if !slug.MatchString(cap) || f.Path != prefix+"specs/"+cap+"/spec.md" {
				return BundleValidationReport{}, fmt.Errorf("посторонний файл %q", f.Path)
			}
			if _, err := requirements(f, true, nil); err != nil {
				return BundleValidationReport{}, err
			}
			deltas = append(deltas, cap)
			specBodies[f.Path] = f.Body
		}
	}
	invs, issues := ValidateInvariantsInFS(specBodies, fsys)
	if len(issues) > 0 {
		return BundleValidationReport{}, formatInvariantIssueError(issues[0])
	}
	if !hasManifest || !hasProposal || p.Task != task || len(deltas) == 0 || len(decisions) != len(p.ADRs) {
		return BundleValidationReport{}, fmt.Errorf("ожидались %s, предложение для %s, требования и все указанные ADR", manifest, task)
	}
	if err := validateBundleC4AndADRs(arch, deltas, p.ADRs, decisions); err != nil {
		return BundleValidationReport{}, err
	}
	if len(b.Markdown()) > 96<<10 {
		return BundleValidationReport{}, fmt.Errorf("материалы OpenSpec превышают 96 КиБ")
	}
	return BundleValidationReport{
		Specs:      len(deltas),
		Invariants: len(invs),
		ADRs:       len(p.ADRs),
	}, nil
}

func validateBundleC4AndADRs(arch Architecture, deltas, proposalADRs []string, decisions map[string]ADR) error {
	components, caps := map[string]bool{}, map[string]bool{}
	for _, c := range arch.Components {
		if components[c.ID] || c.ID == "" {
			return fmt.Errorf("некорректный компонент C4 %q", c.ID)
		}
		components[c.ID] = true
		for _, cap := range c.Capabilities {
			caps[cap] = true
		}
	}
	for _, cap := range deltas {
		if !caps[cap] {
			return fmt.Errorf("нет компонента C4 для %s", cap)
		}
	}
	for _, id := range proposalADRs {
		a, ok := decisions[id]
		if !ok {
			return fmt.Errorf("нет ADR или повтор %s", id)
		}
		if err := a.check(components, caps); err != nil {
			return err
		}
		delete(decisions, id)
	}
	return nil
}

// ValidateCatalogInvariants validates INV-* declarations across baseline specs and active change bundles
// against the repository filesystem rooted at dir, returning validated baseline invariants.
func ValidateCatalogInvariants(dir string, catalog Catalog, bundles []Bundle) ([]SpecInvariant, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	repoFS := root.FS()

	baselineSpecs := make(map[string]string, len(catalog.Specs))
	for _, s := range catalog.Specs {
		f, err := read(root, s.Path)
		if err != nil {
			return nil, err
		}
		baselineSpecs[f.Path] = f.Body
	}
	invs, issues := ValidateInvariantsInFS(baselineSpecs, repoFS)
	if len(issues) > 0 {
		return nil, formatInvariantIssueError(issues[0])
	}
	for _, b := range bundles {
		prefix := "openspec/changes/" + b.Change + "/specs/"
		bundleSpecs := make(map[string]string)
		for _, f := range b.Files {
			if strings.HasPrefix(f.Path, prefix) && strings.HasSuffix(f.Path, "/spec.md") {
				bundleSpecs[f.Path] = f.Body
			}
		}
		if _, bundleIssues := ValidateInvariantsInFS(bundleSpecs, repoFS); len(bundleIssues) > 0 {
			return nil, fmt.Errorf("%s: %w", b.Change, formatInvariantIssueError(bundleIssues[0]))
		}
	}
	return invs, nil
}

func formatInvariantIssueError(issue InvariantValidationIssue) error {
	return fmt.Errorf("%s:%d: invariant %s [%s]: %s", issue.Spec, issue.Line, issue.ID, issue.Code, issue.Message)
}

func (b *Bundle) Markdown() string {
	var out strings.Builder
	fmt.Fprintf(&out, "# OpenSpec %s\n", b.Change)
	for _, f := range b.Files {
		fmt.Fprintf(&out, "\n## %s\nSHA-256 %x\n\n%s\n", f.Path, sha256.Sum256([]byte(f.Body)), f.Body)
	}
	return out.String()
}

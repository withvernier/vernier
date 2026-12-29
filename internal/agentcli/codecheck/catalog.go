package codecheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing/fstest"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/langast"
	"vernier/internal/openspec"
)

func RunSpecList(full bool) (object, error) {
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	if full {
		return object{"specs": catalog.Specs, "changes": catalog.Changes}, nil
	}
	return object{"compact": true, "specs": CompactSpecs(catalog.Specs, true), "changes": catalog.Changes}, nil
}

func RunSpecShow(key string) (object, error) {
	if key == "" {
		return nil, fmt.Errorf("укажите имя документа")
	}
	if strings.HasPrefix(key, "ADR-") {
		return nil, fmt.Errorf("%s", deskclient.UsageText)
	}
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	doc, err := catalog.Document(".", key)
	if err != nil {
		return nil, err
	}
	return object{"path": doc.Path, "body": doc.Body}, nil
}

func RunADRList() (object, error) {
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	return object{"adrs": catalog.ADRs}, nil
}

func RunADRShow(key string) (object, error) {
	if key == "" {
		return nil, fmt.Errorf("укажите имя документа")
	}
	if !strings.HasPrefix(key, "ADR-") {
		return nil, fmt.Errorf("%s", deskclient.UsageText)
	}
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	doc, err := catalog.Document(".", key)
	if err != nil {
		return nil, err
	}
	return object{"path": doc.Path, "body": doc.Body}, nil
}

func RunSpecArchive(slug, dir string, dryRun bool) (object, error) {
	if dir == "" {
		dir = "."
	}
	if slug == "" {
		baseErr := errors.New("укажите имя изменения (SLUG)")
		rem := openspec.Remediation{
			Violation: baseErr.Error(), RuleID: "spec.archive-missing-slug", AllowedBoundary: "vrn agent spec archive SLUG [--dry-run] [--dir DIR]",
			RemediationHint: "List active OpenSpec changes and pass a valid SLUG to `vrn agent spec archive SLUG --dry-run`.", NextCmd: "vrn agent spec list",
		}
		return object{"dry_run": dryRun, "ready": false, "archived": false, "error": baseErr.Error(), "remediation": rem}, openspec.WrapRemediation(baseErr, rem)
	}
	report, err := openspec.ArchiveChange(dir, slug, dryRun)
	out := object{"change": report.Change, "dry_run": report.DryRun, "ready": report.Ready, "archived": report.Archived, "source": report.Source, "destination": report.Destination}
	if report.TasksDone > 0 || report.TasksPending > 0 {
		out["tasks_done"], out["tasks_pending"] = report.TasksDone, report.TasksPending
	}
	for k, v := range map[string]any{"gaps": report.Gaps, "reasons": report.Reasons} {
		if list, ok := v.([]string); ok && len(list) > 0 {
			out[k] = list
		}
	}
	if report.Remediation != nil {
		out["remediation"] = report.Remediation
	}
	if err != nil {
		out["error"] = err.Error()
	}
	return out, err
}

func RunArchTrace(full, includeTrace bool, key string) (object, error) {
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	if key == "" {
		if full {
			return object{"architecture": catalog.Architecture}, nil
		}
		return object{"compact": true, "architecture": CompactArchitectureView(catalog.Architecture)}, nil
	}
	return traceViewWithOptions(catalog, key, full, includeTrace)
}

func traceViewWithOptions(c openspec.Catalog, key string, full, includeTrace bool) (object, error) {
	selected, query := map[string]bool{}, strings.TrimSuffix(key, "/")
	if strings.Contains(key, "/") {
		if !fs.ValidPath(query) || strings.Contains("/"+query+"/", "/.worktrees/") {
			return nil, fmt.Errorf("проверьте путь проекта %q", key)
		}
		if _, err := os.Lstat(query); err != nil {
			return nil, err
		}
	}
	var selectedADR *openspec.ADR
	var components []openspec.Component
	var traces []openspec.Trace
	var decisions []openspec.ADR
	var specs []openspec.Spec
	var containers []openspec.Entity
	for _, a := range c.ADRs {
		if a.ID == query {
			selectedADR = &a
			for _, id := range a.Affects {
				selected[id] = true
			}
		}
	}
	byCap := slices.ContainsFunc(c.Specs, func(s openspec.Spec) bool { return s.Name == query })
	for _, item := range c.Architecture.Components {
		owns := slices.ContainsFunc(item.Code, func(p string) bool {
			clean := strings.TrimSuffix(p, "/")
			return query == clean || strings.HasPrefix(query, clean+"/")
		})
		if item.ID == query || selected[item.ID] || owns || slices.Contains(item.Capabilities, query) {
			selected[item.ID] = true
			components = append(components, item)
		}
	}
	if len(components) == 0 {
		return nil, fmt.Errorf("нет компонента для %q", key)
	}
	for _, t := range c.Architecture.Traces {
		if selected[t.Component] {
			traces = append(traces, t)
		}
	}
	for _, a := range c.ADRs {
		if (selectedADR == nil || a.ID == query) && (!byCap || slices.Contains(a.Capabilities, query)) && slices.ContainsFunc(a.Affects, func(id string) bool { return selected[id] }) {
			decisions = append(decisions, a)
		}
	}
	for _, s := range c.Specs {
		if (!byCap || s.Name == query) && (selectedADR == nil || slices.Contains(selectedADR.Capabilities, s.Name)) && slices.ContainsFunc(components, func(item openspec.Component) bool { return slices.Contains(item.Capabilities, s.Name) }) {
			specs = append(specs, s)
		}
	}
	for _, e := range c.Architecture.Containers {
		if slices.ContainsFunc(components, func(item openspec.Component) bool { return item.Container == e.ID }) {
			containers = append(containers, e)
		}
	}
	out := traceViewWithRequestTrace(object{"query": query, "system": c.Architecture.System, "containers": containers, "components": components, "component_traces": traces}, c.Architecture, key, query, full || includeTrace)
	if full {
		out["adrs"], out["specs"] = decisions, specs
	} else {
		out["compact"], out["adrs"], out["specs"] = true, CompactTraceADRs(decisions), CompactSpecs(specs, false)
	}
	return out, nil
}

type ArchCheckOptions struct {
	Erosion         bool
	Reflexion       bool
	Strict          bool
	ReportOnly      bool
	IncludeBaseline bool
	Full            bool
	Verbose         bool
	BaseRef         string
	Dir             string
	MaxFuncLines    int
	MaxFileLines    int
	MaxCloneRatio   float64
	HasMaxFunc      bool
	HasMaxFile      bool
	HasMaxClone     bool
	RequestTrace    bool
	Materials       bool
	Paths           []string
	Stack           string
	CmdPaths        []string
	ExposedSlugs    []string
}

func RunArchCheck(opts ArchCheckOptions) (object, error) {
	if opts.Dir == "" {
		opts.Dir = "."
	}
	if !opts.HasMaxFunc && opts.MaxFuncLines == 0 {
		opts.MaxFuncLines = openspec.DefaultMaxFuncLines
	}
	if !opts.HasMaxFile && opts.MaxFileLines == 0 {
		opts.MaxFileLines = openspec.DefaultMaxFileLines
	}
	if !opts.HasMaxClone && opts.MaxCloneRatio == 0 {
		opts.MaxCloneRatio = openspec.DefaultMaxCloneRatio
	}
	rt := archRequestTraceFlags{
		enabled:      opts.RequestTrace,
		materials:    opts.Materials,
		paths:        opts.Paths,
		stack:        opts.Stack,
		cmdPaths:     opts.CmdPaths,
		exposedSlugs: opts.ExposedSlugs,
	}
	if rt.active() {
		return runArchCheckRequestTrace(opts, rt)
	}
	if err := validateArchCheckFlags(opts.Erosion, opts.Reflexion, opts.BaseRef); err != nil {
		return nil, err
	}
	if opts.Strict && opts.ReportOnly {
		return nil, fmt.Errorf("флаги -strict и -report-only взаимоисключающие")
	}
	if opts.MaxFuncLines <= 0 || opts.MaxFileLines <= 0 || opts.MaxCloneRatio <= 0 || opts.MaxCloneRatio > 1 {
		return nil, fmt.Errorf("проверьте лимиты erosion: -max-func-lines > 0, -max-file-lines > 0, 0 < -max-clone-ratio <= 1")
	}
	if opts.Reflexion {
		return runArchCheckReflexion(opts)
	}
	if !opts.Erosion {
		if out, skipped, err := skipArchCheckIfNoOpenSpec(opts.Dir, "catalog"); err != nil || skipped {
			return out, err
		}
		catalog, failPayload, err := loadCatalogOrRemediation(opts.Dir, "", "ok")
		if err != nil {
			return failPayload, err
		}
		return object{"ok": true, "components": len(catalog.Architecture.Components), "traces": len(catalog.Architecture.Traces)}, nil
	}
	return runArchCheckErosion(opts)
}

func runArchCheckRequestTrace(opts ArchCheckOptions, rt archRequestTraceFlags) (object, error) {
	if opts.Erosion {
		return nil, fmt.Errorf("используйте -erosion и -request-trace раздельно")
	}
	if strings.TrimSpace(opts.BaseRef) != "" {
		return nil, fmt.Errorf("флаг -base поддерживается только вместе с -erosion")
	}
	if opts.MaxFuncLines <= 0 || opts.MaxFileLines <= 0 || opts.MaxCloneRatio <= 0 || opts.MaxCloneRatio > 1 {
		return nil, fmt.Errorf("проверьте лимиты erosion: -max-func-lines > 0, -max-file-lines > 0, 0 < -max-clone-ratio <= 1")
	}
	if opts.Reflexion {
		return archCheckReflexionWithTrace(opts.Dir, opts.Strict, rt)
	}
	return archCheckRequestTrace(opts.Dir, opts.Strict, rt)
}

func runArchCheckReflexion(opts ArchCheckOptions) (object, error) {
	if out, skipped, err := skipArchCheckIfNoOpenSpec(opts.Dir, "reflexion"); err != nil || skipped {
		return out, err
	}
	catalog, failPayload, err := loadCatalogOrRemediation(opts.Dir, "", "ok")
	if err != nil {
		return failPayload, err
	}
	report, err := openspec.CheckReflexion(opts.Dir, catalog.Architecture)
	if err != nil {
		return nil, err
	}
	ratchet, err := checkNewComponentADRRatchetGit(context.Background(), opts.Dir, opts.BaseRef, catalog)
	if err != nil {
		return nil, err
	}
	deskSQL, err := checkDeskInlineSQLGit(context.Background(), opts.Dir, opts.BaseRef)
	if err != nil {
		return nil, err
	}
	envHygiene, err := checkEnvHygieneGit(context.Background(), opts.Dir, opts.BaseRef)
	if err != nil {
		return nil, err
	}
	vendorHygiene, err := checkDeskVendorHygieneGit(context.Background(), opts.Dir, opts.BaseRef)
	if err != nil {
		return nil, err
	}
	errorHygiene, err := checkErrorHygieneGit(context.Background(), opts.Dir, opts.BaseRef)
	if err != nil {
		return nil, err
	}
	out := FormatReflexionOutput(catalog.Architecture, report, opts.Strict, opts.Full || opts.Verbose)
	if !ratchet.OK {
		out["adr_mediation_ratchet"] = ratchet
	}
	if !deskSQL.OK {
		out["desk_inline_sql"] = deskSQL
	}
	if !envHygiene.OK {
		out["env_hygiene"] = envHygiene
	}
	if !vendorHygiene.OK {
		out["desk_vendor_hygiene"] = vendorHygiene
	}
	if !errorHygiene.OK {
		out["error_hygiene"] = errorHygiene
	}
	if !opts.ReportOnly && !report.OK {
		return out, fmt.Errorf("обнаружены расхождения архитектуры (divergences): %d", len(report.Divergences))
	}
	if opts.Strict && !opts.ReportOnly && !ratchet.OK {
		out["ok"] = false
		if out["remediation"] == nil && ratchet.Remediation != nil {
			out["remediation"] = ratchet.Remediation
		}
		return out, fmt.Errorf("нарушение ADR-медиации (brownfield ratchet): новые C4-компоненты без активного ADR: %s", strings.Join(ratchet.NewUnmediatedComponents, ", "))
	}
	if opts.Strict && !opts.ReportOnly && !deskSQL.OK {
		out["ok"] = false
		if out["remediation"] == nil && deskSQL.Remediation != nil {
			out["remediation"] = deskSQL.Remediation
		}
		return out, formatDeskInlineSQLError(deskSQL)
	}
	if opts.Strict && !opts.ReportOnly && !envHygiene.OK {
		out["ok"] = false
		if out["remediation"] == nil && envHygiene.Remediation != nil {
			out["remediation"] = envHygiene.Remediation
		}
		return out, formatEnvHygieneError(envHygiene)
	}
	if opts.Strict && !opts.ReportOnly && !vendorHygiene.OK {
		out["ok"] = false
		if out["remediation"] == nil && vendorHygiene.Remediation != nil {
			out["remediation"] = vendorHygiene.Remediation
		}
		return out, formatDeskVendorHygieneError(vendorHygiene)
	}
	return applyErrorHygieneStrict(out, errorHygiene, opts.Strict && !opts.ReportOnly)
}

func runArchCheckErosion(opts ArchCheckOptions) (object, error) {
	ref := strings.TrimSpace(opts.BaseRef)
	budget, err := openspec.ProjectErosionBudget(opts.Dir)
	if err != nil {
		return nil, err
	}
	if opts.HasMaxFunc {
		budget.MaxFuncLines = opts.MaxFuncLines
	}
	if opts.HasMaxFile {
		budget.MaxFileLines = opts.MaxFileLines
	}
	if opts.HasMaxClone {
		budget.MaxCloneRatio = opts.MaxCloneRatio
	}
	report, err := openspec.CheckErosion(opts.Dir, budget)
	if ref != "" {
		report, err = checkErosionAgainstBase(context.Background(), opts.Dir, ref, budget)
	}
	if err != nil {
		return nil, err
	}
	out := FormatErosionOutput(report, opts.IncludeBaseline, opts.Full || opts.Verbose)
	if !report.OK {
		return out, formatErosionError(report, ref != "")
	}
	return out, nil
}

func formatErosionError(report openspec.ErosionReport, hasBase bool) error {
	prefix := fmt.Sprintf("нарушен erosion-бюджет: %d нарушений", len(report.Violations))
	if hasBase {
		prefix = fmt.Sprintf("нарушен erosion-бюджет относительно базы: %d новых/выросших нарушений", len(report.Violations))
	}
	if len(report.Violations) == 0 {
		return errors.New(prefix)
	}
	v, target := report.Violations[0], report.Violations[0].File
	if v.Symbol != "" {
		target += "#" + v.Symbol
	}
	if v.Metric == "clone_ratio" {
		return fmt.Errorf("%s (%s: %s=%.4f > %.4f)", prefix, target, v.Metric, v.Actual, v.Limit)
	} else if v.Metric == "parse_error" {
		return fmt.Errorf("%s (%s: %s)", prefix, target, v.Metric)
	}
	return fmt.Errorf("%s (%s: %s=%.0f > %.0f)", prefix, target, v.Metric, v.Actual, v.Limit)
}

func checkErosionAgainstBase(ctx context.Context, dir, baseRef string, budget openspec.ErosionBudget) (openspec.ErosionReport, error) {
	if baseRef == "" || (strings.Trim(baseRef, "0") == "" && len(baseRef) >= 40) {
		return openspec.ErosionReport{}, fmt.Errorf("базовый коммит %q недоступен (нулевой SHA)", baseRef)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return openspec.ErosionReport{}, err
	}
	if physical, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = physical
	}
	root, err := deskclient.GitResolveTopLevel(ctx, absDir)
	if err != nil {
		return openspec.ErosionReport{}, fmt.Errorf("базовое сравнение erosion недоступно: %w", err)
	}
	baseSHA, err := deskclient.GitResolveCommit(ctx, root, baseRef)
	if err != nil {
		return openspec.ErosionReport{}, fmt.Errorf("базовый коммит %q недоступен: %w", baseRef, err)
	}
	baseFS, err := gitTreeFSForErosion(ctx, root, baseSHA)
	if err != nil {
		return openspec.ErosionReport{}, fmt.Errorf("не удалось прочитать базовое дерево %s: %w", baseSHA, err)
	}
	if relSub, err := filepath.Rel(root, absDir); err != nil {
		return openspec.ErosionReport{}, err
	} else if relSub = filepath.ToSlash(relSub); relSub != "." && !strings.HasPrefix(relSub, "..") {
		if baseFS, err = fs.Sub(baseFS, relSub); err != nil {
			return openspec.ErosionReport{}, fmt.Errorf("подкаталог %q отсутствует в базовом коммите %s", relSub, baseSHA)
		}
	}
	report, err := openspec.CompareErosionFS(baseFS, os.DirFS(absDir), budget)
	if err == nil && report.Base != nil {
		report.Base.Ref, report.Base.SHA = baseRef, baseSHA
	}
	return report, err
}

func checkEnvHygieneGit(ctx context.Context, dir, explicitBase string) (openspec.EnvHygieneReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	explicitBase = strings.TrimSpace(explicitBase)
	if explicitBase != "" && strings.Trim(explicitBase, "0") == "" && len(explicitBase) >= 40 {
		return openspec.EnvHygieneReport{}, fmt.Errorf("базовый коммит %q недоступен (нулевой SHA)", explicitBase)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return openspec.EnvHygieneReport{}, err
	}
	if physical, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = physical
	}
	headReport, err := openspec.CheckEnvHygiene(absDir)
	if err != nil || (headReport.OK && explicitBase == "") {
		return headReport, err
	}
	root, err := deskclient.GitResolveTopLevel(ctx, absDir)
	if err != nil {
		if explicitBase != "" {
			return openspec.EnvHygieneReport{}, fmt.Errorf("базовое сравнение env-hygiene недоступно: %w", err)
		}
		return headReport, nil
	}
	ref, baseSHA, err := resolveRatchetBaseRef(ctx, root, explicitBase)
	if err != nil {
		if explicitBase != "" {
			return openspec.EnvHygieneReport{}, fmt.Errorf("базовый коммит %q недоступен: %w", explicitBase, err)
		}
		return headReport, nil
	}
	if baseSHA == "" || headReport.OK {
		headReport.BaseRef, headReport.BaseSHA = ref, baseSHA
		return headReport, nil
	}
	relSub := "."
	if rel, rerr := filepath.Rel(root, absDir); rerr == nil {
		if rel = filepath.ToSlash(rel); rel != "." && !strings.HasPrefix(rel, "..") {
			relSub = rel
		}
	}
	baseFS, err := gitTreeFSFiltered(ctx, root, baseSHA, "internal", relSub, openspec.IsEnvHygieneCheckedPath)
	if err != nil {
		return openspec.EnvHygieneReport{}, fmt.Errorf("не удалось прочитать базовое дерево %s для проверки env-hygiene: %w", baseSHA, err)
	}
	baseReport, err := openspec.CheckEnvHygieneFS(baseFS)
	if err != nil {
		return openspec.EnvHygieneReport{}, fmt.Errorf("проверка env-hygiene базового коммита %s: %w", baseSHA, err)
	}
	report := openspec.CompareEnvHygieneReports(&baseReport, headReport)
	report.BaseRef, report.BaseSHA = ref, baseSHA
	return report, nil
}

func formatEnvHygieneError(report openspec.EnvHygieneReport) error {
	if len(report.Violations) == 0 {
		return fmt.Errorf("нарушение ADR-0065 (arch.env-hygiene): прямой доступ к env в доменном пакете")
	}
	first := report.Violations[0]
	return fmt.Errorf("нарушение ADR-0065 (arch.env-hygiene): %d нарушений, первое: %s:%d %s", len(report.Violations), first.File, first.Line, first.Snippet)
}

func gitTreeFSForErosion(ctx context.Context, root, sha string) (fs.FS, error) {
	return gitTreeFSFiltered(ctx, root, sha, "", "", IncludeInErosionTree)
}

func gitTreeFSFiltered(ctx context.Context, root, sha, pathSpec, relSub string, include func(rel string) bool) (fs.FS, error) {
	const maxFiles, maxBytes = 16384, 64 << 20
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	gitEnv := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	runGit := func(stdin io.Reader, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env, cmd.Stdin = gitEnv, stdin
		return cmd.Output()
	}
	prefix := ""
	if relSub != "" && relSub != "." {
		prefix = strings.TrimSuffix(relSub, "/") + "/"
	}
	lsArgs := []string{"--literal-pathspecs", "ls-tree", "-rlz", "--full-tree", sha}
	if pathSpec != "" {
		lsArgs = append(lsArgs, "--", prefix+pathSpec)
	}
	listRaw, err := runGit(nil, lsArgs...)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", sha, err)
	}
	type blobEntry struct {
		path, oid string
		size      int
	}
	entries, batchInput, total := []blobEntry(nil), strings.Builder{}, 0
	for line := range strings.SplitSeq(string(listRaw), "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		rel := name
		if prefix != "" {
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			rel = strings.TrimPrefix(name, prefix)
		}
		if !include(rel) {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" {
			continue
		}
		sz, err := strconv.Atoi(fields[3])
		if err != nil || sz < 0 || sz > maxBytes-total || len(entries) >= maxFiles {
			return nil, errors.New("превышен лимит чтения дерева Git")
		}
		total += sz
		entries = append(entries, blobEntry{path: rel, oid: fields[2], size: sz})
		batchInput.WriteString(fields[2] + "\n")
	}
	mapFS := make(fstest.MapFS, len(entries))
	if len(entries) == 0 {
		return mapFS, nil
	}
	data, err := runGit(strings.NewReader(batchInput.String()), "cat-file", "--batch")
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	for _, entry := range entries {
		header, rest, ok := bytes.Cut(data, []byte("\n"))
		if !ok || string(header) != entry.oid+" blob "+strconv.Itoa(entry.size) || len(rest) <= entry.size || rest[entry.size] != '\n' {
			return nil, errors.New("некорректный ответ git cat-file")
		}
		mapFS[entry.path] = &fstest.MapFile{Data: rest[:entry.size:entry.size], Mode: 0o644}
		data = rest[entry.size+1:]
	}
	return mapFS, nil
}

func IncludeInErosionTree(rel string) bool {
	if rel == "" || slices.ContainsFunc(strings.Split(rel, "/"), langast.IsExcludedDir) {
		return false
	}
	return rel == openspec.CtxIgnoreFile || langast.DetectByPath(rel) != langast.LangUnknown
}

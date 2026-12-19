package agentcli

import (
	"bytes"
	"context"
	"errors"
	"flag"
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

	"vernier/internal/langast"
	"vernier/internal/openspec"
)

// Catalog commands read the current repository without requiring a running desk.
func catalogCommand(cmd string, args []string) (object, error) {
	if len(args) >= 1 {
		switch cmd + " " + args[0] {
		case "arch check":
			return archCheckCommand(args[1:])
		case "arch bootstrap":
			return archBootstrapCommand(args[1:])
		case "arch trace":
			return archTraceCompactCommand(args[1:])
		case "spec archive":
			return specArchiveCommand(args[1:])
		case "spec list":
			return specListCommand(args[1:])
		}
		if cmd == "spec" && (args[0] == "browse" || slices.Contains(vikingBrowseModes, args[0])) {
			return vikingBrowseCommand(args)
		}
	}
	if len(args) < 1 || len(args) > 2 {
		return nil, fmt.Errorf("%s", usage)
	}
	key := ""
	if len(args) == 2 {
		if args[1] == "" {
			return nil, fmt.Errorf("укажите имя документа")
		}
		key = args[1]
	}
	if cmd == "spec" && args[0] == "validate" {
		return specValidateCommand(".", key)
	}
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	if cmd == "adr" && args[0] == "list" && key == "" {
		return object{"adrs": catalog.ADRs}, nil
	}
	if args[0] == "show" && (cmd == "spec" || cmd == "adr") && key != "" && (cmd == "adr") == strings.HasPrefix(key, "ADR-") {
		doc, err := catalog.Document(".", key)
		if err != nil {
			return nil, err
		}
		return object{"path": doc.Path, "body": doc.Body}, nil
	}
	return nil, fmt.Errorf("%s", usage)
}

func specArchiveCommand(args []string) (object, error) {
	slug, dir, dryRun, err := parseSpecArchiveArgs(args)
	if err != nil {
		return nil, err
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

func parseSpecArchiveArgs(args []string) (slug, dir string, dryRun bool, err error) {
	dir, pos := ".", false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !pos && arg == "--" {
			pos = true
		} else if !pos && strings.HasPrefix(arg, "-") {
			name, val, hasEq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "--"), "-"), "=")
			if name == "dry-run" && !hasEq {
				dryRun = true
			} else if name == "dry-run" {
				if dryRun, err = strconv.ParseBool(val); err != nil {
					return "", "", false, fmt.Errorf("%s", usage)
				}
			} else if name == "dir" {
				if !hasEq {
					if i++; i >= len(args) {
						return "", "", false, fmt.Errorf("%s", usage)
					}
					val = args[i]
				}
				dir = val
			} else {
				return "", "", false, fmt.Errorf("%s", usage)
			}
		} else if slug != "" {
			return "", "", false, fmt.Errorf("%s", usage)
		} else {
			slug = arg
		}
	}
	return slug, dir, dryRun, nil
}

func archTraceCompactCommand(args []string) (object, error) {
	full, includeTrace, key, err := parseArchTraceArgs(args)
	if err != nil {
		return nil, err
	}
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	if key == "" {
		if full {
			return object{"architecture": catalog.Architecture}, nil
		}
		return object{"compact": true, "architecture": compactArchitectureView(catalog.Architecture)}, nil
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
		out["compact"], out["adrs"], out["specs"] = true, compactTraceADRs(decisions), compactSpecs(specs, false)
	}
	return out, nil
}

func archCheckCommand(args []string) (object, error) {
	if out, ok, err := maybeArchCheckRequestTrace(args); ok {
		return out, err
	}
	f := flags("arch check")
	erosion, reflexion, strict, reportOnly := f.Bool("erosion", false, ""), f.Bool("reflexion", false, ""), f.Bool("strict", false, ""), f.Bool("report-only", false, "")
	includeBaseline, full, verbose := f.Bool("include-baseline", false, ""), f.Bool("full", false, ""), f.Bool("verbose", false, "")
	baseRef, dir := f.String("base", "", ""), f.String("dir", ".", "")
	maxFunc, maxFile, maxClone := f.Int("max-func-lines", openspec.DefaultMaxFuncLines, ""), f.Int("max-file-lines", openspec.DefaultMaxFileLines, ""), f.Float64("max-clone-ratio", openspec.DefaultMaxCloneRatio, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, fmt.Errorf("%s", usage)
	}
	if err := validateArchCheckFlags(*erosion, *reflexion, *baseRef); err != nil {
		return nil, err
	}
	if *strict && *reportOnly {
		return nil, fmt.Errorf("флаги -strict и -report-only взаимоисключающие")
	}
	if *maxFunc <= 0 || *maxFile <= 0 || *maxClone <= 0 || *maxClone > 1 {
		return nil, fmt.Errorf("проверьте лимиты erosion: -max-func-lines > 0, -max-file-lines > 0, 0 < -max-clone-ratio <= 1")
	}
	if *reflexion {
		catalog, failPayload, err := loadCatalogOrRemediation(*dir, "", "ok")
		if err != nil {
			return failPayload, err
		}
		report, err := openspec.CheckReflexion(*dir, catalog.Architecture)
		if err != nil {
			return nil, err
		}
		ratchet, err := checkNewComponentADRRatchetGit(context.Background(), *dir, *baseRef, catalog)
		if err != nil {
			return nil, err
		}
		out := formatReflexionOutput(catalog.Architecture, report, *strict, *full || *verbose)
		if !ratchet.OK {
			out["adr_mediation_ratchet"] = ratchet
		}
		if !*reportOnly && !report.OK {
			return out, fmt.Errorf("обнаружены расхождения архитектуры (divergences): %d", len(report.Divergences))
		}
		if *strict && !*reportOnly && !ratchet.OK {
			out["ok"] = false
			if out["remediation"] == nil && ratchet.Remediation != nil {
				out["remediation"] = ratchet.Remediation
			}
			return out, fmt.Errorf("нарушение ADR-медиации (brownfield ratchet): новые C4-компоненты без активного ADR: %s", strings.Join(ratchet.NewUnmediatedComponents, ", "))
		}
		return out, nil
	}
	if !*erosion {
		catalog, failPayload, err := loadCatalogOrRemediation(*dir, "", "ok")
		if err != nil {
			return failPayload, err
		}
		return object{"ok": true, "components": len(catalog.Architecture.Components), "traces": len(catalog.Architecture.Traces)}, nil
	}
	ref := strings.TrimSpace(*baseRef)
	budget, err := openspec.ProjectErosionBudget(*dir)
	if err != nil {
		return nil, err
	}
	f.Visit(func(flag *flag.Flag) {
		switch flag.Name {
		case "max-func-lines":
			budget.MaxFuncLines = *maxFunc
		case "max-file-lines":
			budget.MaxFileLines = *maxFile
		case "max-clone-ratio":
			budget.MaxCloneRatio = *maxClone
		}
	})
	report, err := openspec.CheckErosion(*dir, budget)
	if ref != "" {
		report, err = checkErosionAgainstBase(context.Background(), *dir, ref, budget)
	}
	if err != nil {
		return nil, err
	}
	out := formatErosionOutput(report, *includeBaseline, *full || *verbose)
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
	root, err := gitResolveTopLevel(ctx, absDir)
	if err != nil {
		return openspec.ErosionReport{}, fmt.Errorf("базовое сравнение erosion недоступно: %w", err)
	}
	baseSHA, err := gitResolveCommit(ctx, root, baseRef)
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

func gitTreeFSForErosion(ctx context.Context, root, sha string) (fs.FS, error) {
	const maxFiles, maxBytes = 16384, 64 << 20
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	gitEnv := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	runGit := func(stdin io.Reader, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env, cmd.Stdin = gitEnv, stdin
		return cmd.Output()
	}
	listRaw, err := runGit(nil, "--literal-pathspecs", "ls-tree", "-rlz", "--full-tree", sha)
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
		if !ok || !includeInErosionTree(name) {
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
		entries = append(entries, blobEntry{path: name, oid: fields[2], size: sz})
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

func includeInErosionTree(rel string) bool {
	if rel == "" || slices.ContainsFunc(strings.Split(rel, "/"), langast.IsExcludedDir) {
		return false
	}
	return rel == openspec.CtxIgnoreFile || langast.DetectByPath(rel) != langast.LangUnknown
}

var vikingBrowseModes = []string{"abstract", "overview", "read", "ls", "tree", "relations"}

type vikingBrowseEntry struct {
	URI   string `json:"uri"`
	Name  string `json:"name,omitempty"`
	IsDir bool   `json:"is_dir,omitempty"`
}

func parseVikingBrowseArgs(args []string) (string, string, error) {
	const needURI = "укажите режим навигации и URI ресурса viking://resources/..."
	if len(args) > 0 && args[0] == "browse" {
		args = args[1:]
	}
	if len(args) == 0 || len(args) > 2 {
		return "", "", errors.New(needURI)
	}
	raw, val, hasEq := strings.Cut(args[0], "=")
	mode := strings.TrimPrefix(strings.TrimPrefix(raw, "--"), "-")
	if !slices.Contains(vikingBrowseModes, mode) || (hasEq && !strings.HasPrefix(args[0], "-")) {
		return "", "", fmt.Errorf("%s", usage)
	}
	if !hasEq && len(args) == 2 {
		val = args[1]
	}
	if (hasEq && len(args) != 1) || (!hasEq && len(args) != 2) || strings.TrimSpace(val) == "" {
		return "", "", errors.New(needURI)
	}
	return mode, val, nil
}

func vikingBrowseCommand(args []string) (object, error) {
	mode, uri, err := parseVikingBrowseArgs(args)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	if mode == "overview" || mode == "read" {
		return vikingResourceCommand(ctx, []string{"-" + mode, uri})
	}
	if err := validateVikingResourceURI(uri, ""); err != nil {
		return nil, err
	}
	if mode == "relations" {
		return nil, errors.New("внешний OpenViking удалён (ADR-0026): режим relations не поддерживается; используйте локальные режимы abstract/overview/read/ls/tree или vrn agent rag")
	}
	if res, handled, lerr := localVikingResource(ctx, mode, uri); handled {
		return res, lerr
	}
	return nil, errors.New("поддерживается только локальная навигация по ресурсам текущего репозитория viking://resources/git/local-.../")
}

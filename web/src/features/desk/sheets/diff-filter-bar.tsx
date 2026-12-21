import { Bug, Code2, Filter, Layers, ShieldAlert } from "lucide-react";
import * as React from "react";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import {
  type DiffFileLike,
  isHighRiskPath,
  normalizeDiffPath,
  type OrderedDiffFile,
} from "./diff-flow-order";

export type DiffQuickFilter =
  | "all"
  | "out_of_plan"
  | "high_risk"
  | "code_only"
  | "mutants";

export interface DiffFilterContext {
  outOfPlanSet: ReadonlySet<string>;
  highRiskOutOfPlanSet: ReadonlySet<string>;
  mutantFileSet: ReadonlySet<string>;
}

export type DiffFilterCounts = Record<DiffQuickFilter, number>;

export interface DiffFilterLabels {
  toolbarAriaLabel: string;
  all: string;
  outOfPlan: string;
  highRisk: string;
  codeOnly: string;
  mutants: string;
  navShortcutHint: string;
  navShortcutTitle: string;
}

export const DIFF_FILTER_LABELS: Record<Locale, DiffFilterLabels> = {
  en: {
    toolbarAriaLabel: "Diff quick filters",
    all: "All",
    outOfPlan: "Out of plan",
    highRisk: "High risk",
    codeOnly: "Code only",
    mutants: "Surviving mutants",
    navShortcutHint: "Alt+[ / ] files",
    navShortcutTitle: "Navigate visible files with Alt+[ (previous) and Alt+] (next)",
  },
  ru: {
    toolbarAriaLabel: "Быстрые фильтры диффа",
    all: "Все",
    outOfPlan: "Вне плана",
    highRisk: "Высокий риск",
    codeOnly: "Только код",
    mutants: "Выжившие мутанты",
    navShortcutHint: "Alt+[ / ] файлы",
    navShortcutTitle: "Навигация по видимым файлам: Alt+[ (предыдущий) и Alt+] (следующий)",
  },
  de: {
    toolbarAriaLabel: "Schnellfilter für Diff",
    all: "Alle",
    outOfPlan: "Außerhalb Plan",
    highRisk: "Hohes Risiko",
    codeOnly: "Nur Code",
    mutants: "Überlebende Mutanten",
    navShortcutHint: "Alt+[ / ] Dateien",
    navShortcutTitle: "Sichtbare Dateien mit Alt+[ (zurück) und Alt+] (weiter) wechseln",
  },
  es: {
    toolbarAriaLabel: "Filtros rápidos del diff",
    all: "Todos",
    outOfPlan: "Fuera de plan",
    highRisk: "Alto riesgo",
    codeOnly: "Solo código",
    mutants: "Mutantes vivos",
    navShortcutHint: "Alt+[ / ] archivos",
    navShortcutTitle: "Navegar archivos visibles con Alt+[ (anterior) y Alt+] (siguiente)",
  },
  fr: {
    toolbarAriaLabel: "Filtres rapides du diff",
    all: "Tous",
    outOfPlan: "Hors plan",
    highRisk: "Haut risque",
    codeOnly: "Code seul",
    mutants: "Mutants survivants",
    navShortcutHint: "Alt+[ / ] fichiers",
    navShortcutTitle: "Naviguer entre les fichiers visibles avec Alt+[ (précédent) et Alt+] (suivant)",
  },
  ja: {
    toolbarAriaLabel: "差分のクイックフィルター",
    all: "すべて",
    outOfPlan: "計画外",
    highRisk: "高リスク",
    codeOnly: "コードのみ",
    mutants: "生存ミュータント",
    navShortcutHint: "Alt+[ / ] ファイル",
    navShortcutTitle: "Alt+[ (前) と Alt+] (次) で表示中のファイルを移動",
  },
  ko: {
    toolbarAriaLabel: "Diff 빠른 필터",
    all: "전체",
    outOfPlan: "계획 외",
    highRisk: "고위험",
    codeOnly: "코드만",
    mutants: "생존 뮤턴트",
    navShortcutHint: "Alt+[ / ] 파일",
    navShortcutTitle: "Alt+[ (이전) 및 Alt+] (다음) 키로 표시된 파일 이동",
  },
  "pt-BR": {
    toolbarAriaLabel: "Filtros rápidos do diff",
    all: "Todos",
    outOfPlan: "Fora do plano",
    highRisk: "Alto risco",
    codeOnly: "Somente código",
    mutants: "Mutantes vivos",
    navShortcutHint: "Alt+[ / ] arquivos",
    navShortcutTitle: "Navegar pelos arquivos visíveis com Alt+[ (anterior) e Alt+] (próximo)",
  },
  "zh-CN": {
    toolbarAriaLabel: "差异快速筛选",
    all: "全部",
    outOfPlan: "计划外",
    highRisk: "高风险",
    codeOnly: "仅代码",
    mutants: "存活变异体",
    navShortcutHint: "Alt+[ / ] 文件",
    navShortcutTitle: "使用 Alt+[（上一个）和 Alt+]（下一个）切换可见文件",
  },
};

export function getDiffFilterLabels(locale: Locale): DiffFilterLabels {
  return DIFF_FILTER_LABELS[locale] ?? DIFF_FILTER_LABELS.en;
}

const SENSITIVE_FILTER_PATH_RE =
  /(^|[/_.-])(auth|security|policy|policies|migrations?|hooks?|specs?|openspec)([/_.-]|$)/i;

export function isSensitiveReviewPath(filePath: string): boolean {
  const normalized = normalizeDiffPath(filePath);
  if (!normalized) return false;
  return isHighRiskPath(normalized) || SENSITIVE_FILTER_PATH_RE.test(normalized);
}

export function matchesDiffQuickFilter<T extends DiffFileLike>(
  item: OrderedDiffFile<T>,
  filter: DiffQuickFilter,
  ctx: DiffFilterContext,
): boolean {
  if (filter === "all") return true;
  if (filter === "out_of_plan") return ctx.outOfPlanSet.has(item.path);
  if (filter === "high_risk") {
    return ctx.highRiskOutOfPlanSet.has(item.path) || isSensitiveReviewPath(item.path);
  }
  if (filter === "code_only") {
    return item.layer !== "tests" && !item.isGenerated;
  }
  return ctx.mutantFileSet.has(item.path);
}

export function filterOrderedDiffFiles<T extends DiffFileLike>(
  orderedFiles: readonly OrderedDiffFile<T>[],
  filter: DiffQuickFilter,
  ctx: DiffFilterContext,
): OrderedDiffFile<T>[] {
  if (filter === "all") return [...orderedFiles];
  return orderedFiles.filter((item) => matchesDiffQuickFilter(item, filter, ctx));
}

export function computeDiffFilterCounts<T extends DiffFileLike>(
  orderedFiles: readonly OrderedDiffFile<T>[],
  ctx: DiffFilterContext,
): DiffFilterCounts {
  let outOfPlan = 0;
  let highRisk = 0;
  let codeOnly = 0;
  let mutants = 0;

  for (const item of orderedFiles) {
    if (ctx.outOfPlanSet.has(item.path)) outOfPlan += 1;
    if (ctx.highRiskOutOfPlanSet.has(item.path) || isSensitiveReviewPath(item.path)) highRisk += 1;
    if (item.layer !== "tests" && !item.isGenerated) codeOnly += 1;
    if (ctx.mutantFileSet.has(item.path)) mutants += 1;
  }

  return {
    all: orderedFiles.length,
    out_of_plan: outOfPlan,
    high_risk: highRisk,
    code_only: codeOnly,
    mutants,
  };
}

export function isEditableKeyboardTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null;
  if (!el || typeof el.tagName !== "string") return false;
  const tag = el.tagName.toUpperCase();
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
  if (el.isContentEditable) return true;
  const contentEditableAttr = el.getAttribute?.("contenteditable");
  if (contentEditableAttr === "" || contentEditableAttr === "true") return true;
  return Boolean(el.closest?.('[contenteditable="true"], [contenteditable=""], [role="textbox"]'));
}

function isDiffSheetActiveElement(sheetEl: HTMLElement | null): boolean {
  if (!sheetEl || !sheetEl.isConnected) return false;
  const hostSheet = sheetEl.closest<HTMLElement>("[data-sheet-id]");
  if (!hostSheet) return true;
  if (hostSheet.getAttribute("data-focused") === "true") return true;
  const activeEl = sheetEl.ownerDocument?.activeElement;
  return Boolean(activeEl && sheetEl.contains(activeEl));
}

export function useDiffSheetQuickFilter<T extends DiffFileLike>(
  orderedFiles: readonly OrderedDiffFile<T>[],
  outOfPlanSet: ReadonlySet<string>,
  highRiskSet: ReadonlySet<string>,
  mutantFileSet: ReadonlySet<string>,
  hideGenerated: boolean,
  defaultQuickFilter: DiffQuickFilter,
) {
  const [activeFilter, setActiveFilter] = React.useState<DiffQuickFilter>(defaultQuickFilter);
  const filterContext = React.useMemo(
    () => ({ outOfPlanSet, highRiskOutOfPlanSet: highRiskSet, mutantFileSet }),
    [outOfPlanSet, highRiskSet, mutantFileSet],
  );
  const filterCounts = React.useMemo(
    () => computeDiffFilterCounts(orderedFiles, filterContext),
    [orderedFiles, filterContext],
  );
  const effectiveFilter: DiffQuickFilter =
    activeFilter !== "all" && filterCounts[activeFilter] === 0 ? "all" : activeFilter;
  const filteredOrderedFiles = React.useMemo(
    () => filterOrderedDiffFiles(orderedFiles, effectiveFilter, filterContext),
    [orderedFiles, effectiveFilter, filterContext],
  );
  const visibleNavPaths = React.useMemo(
    () =>
      (hideGenerated && effectiveFilter !== "code_only"
        ? filteredOrderedFiles.filter((item) => !item.isGenerated)
        : filteredOrderedFiles
      ).map((item) => item.path),
    [filteredOrderedFiles, hideGenerated, effectiveFilter],
  );

  return { effectiveFilter, setActiveFilter, filterCounts, filteredOrderedFiles, visibleNavPaths };
}

export function useDiffBracketFileNav({
  sheetRef,
  visiblePaths,
  activeFilePath,
  onSelectFile,
}: {
  sheetRef: React.RefObject<HTMLDivElement | null>;
  visiblePaths: readonly string[];
  activeFilePath?: string;
  onSelectFile: (filePath: string) => void;
}) {
  const latestRef = React.useRef({ visiblePaths, activeFilePath, onSelectFile });
  latestRef.current = { visiblePaths, activeFilePath, onSelectFile };

  React.useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || !e.altKey) return;
      const isPrev = e.key === "[" || e.code === "BracketLeft";
      const isNext = e.key === "]" || e.code === "BracketRight";
      if (!isPrev && !isNext) return;
      if (isEditableKeyboardTarget(e.target) || isEditableKeyboardTarget(document.activeElement)) {
        return;
      }
      const sheetEl = sheetRef.current;
      if (!isDiffSheetActiveElement(sheetEl)) return;

      const { visiblePaths: paths, activeFilePath: currentPath, onSelectFile: select } =
        latestRef.current;
      if (paths.length === 0) return;

      const normalizedCurrent = currentPath ? normalizeDiffPath(currentPath) : "";
      const currentIdx = normalizedCurrent ? paths.indexOf(normalizedCurrent) : -1;
      const nextIdx =
        isNext
          ? currentIdx < 0
            ? 0
            : (currentIdx + 1) % paths.length
          : currentIdx <= 0
            ? paths.length - 1
            : currentIdx - 1;

      const nextPath = paths[nextIdx];
      if (!nextPath) return;
      e.preventDefault();
      e.stopPropagation();
      select(nextPath);

      const escapedPath =
        typeof CSS !== "undefined" && typeof CSS.escape === "function"
          ? CSS.escape(nextPath)
          : nextPath.replace(/["\\]/g, "\\$&");
      const btn = sheetEl?.querySelector<HTMLButtonElement>(
        `[data-flow-file="${escapedPath}"]`,
      );
      btn?.scrollIntoView?.({ behavior: "smooth", block: "nearest", inline: "nearest" });
    };

    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [sheetRef]);
}

interface FilterChipSpec {
  id: DiffQuickFilter;
  label: string;
  count: number;
  tone: "neutral" | "warning" | "danger" | "info";
  icon: React.ReactNode;
}

function getChipToneClasses(tone: FilterChipSpec["tone"], active: boolean, disabled: boolean): string {
  if (disabled) {
    return "border-[var(--border)]/60 bg-[var(--surface-subtle)]/40 text-[var(--muted-foreground)]/60 cursor-not-allowed";
  }
  if (!active) {
    return "border-[var(--border)] bg-[var(--surface)] text-[var(--muted-foreground)] hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)] cursor-pointer";
  }
  if (tone === "danger") {
    return "border-[var(--danger-border)] bg-[var(--danger-bg)] text-[var(--danger-fg)] cursor-pointer";
  }
  if (tone === "warning") {
    return "border-[var(--warning-border)] bg-[var(--warning-bg)] text-[var(--warning-fg)] cursor-pointer";
  }
  return "border-[var(--info-border)] bg-[var(--info-bg)] text-[var(--info-fg)] cursor-pointer";
}

export interface DiffFilterBarProps {
  activeFilter: DiffQuickFilter;
  counts: DiffFilterCounts;
  onChangeFilter: (filter: DiffQuickFilter) => void;
  locale?: Locale;
  className?: string;
}

export function DiffFilterBar({
  activeFilter,
  counts,
  onChangeFilter,
  locale: localeProp,
  className,
}: DiffFilterBarProps) {
  const [activeLocale] = useLocale();
  const labels = getDiffFilterLabels(localeProp ?? activeLocale);

  if (counts.all === 0) return null;

  const chips: FilterChipSpec[] = [
    {
      id: "all",
      label: labels.all,
      count: counts.all,
      tone: "info",
      icon: <Layers className="size-3 shrink-0" aria-hidden="true" />,
    },
    {
      id: "out_of_plan",
      label: labels.outOfPlan,
      count: counts.out_of_plan,
      tone: "warning",
      icon: <Filter className="size-3 shrink-0" aria-hidden="true" />,
    },
    {
      id: "high_risk",
      label: labels.highRisk,
      count: counts.high_risk,
      tone: "danger",
      icon: <ShieldAlert className="size-3 shrink-0" aria-hidden="true" />,
    },
    {
      id: "code_only",
      label: labels.codeOnly,
      count: counts.code_only,
      tone: "info",
      icon: <Code2 className="size-3 shrink-0" aria-hidden="true" />,
    },
  ];

  if (counts.mutants > 0) {
    chips.push({
      id: "mutants",
      label: labels.mutants,
      count: counts.mutants,
      tone: "danger",
      icon: <Bug className="size-3 shrink-0" aria-hidden="true" />,
    });
  }

  return (
    <div
      data-diff-filter-bar="true"
      data-diff-active-filter={activeFilter}
      role="toolbar"
      aria-label={labels.toolbarAriaLabel}
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border)] bg-[var(--surface-subtle)]/40 px-3 sm:px-5 py-1.5",
        className,
      )}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        {chips.map((chip) => {
          const isActive = activeFilter === chip.id;
          const isDisabled = chip.id !== "all" && chip.count === 0;
          return (
            <button
              key={chip.id}
              type="button"
              data-diff-filter={chip.id}
              data-diff-filter-count={chip.count}
              aria-pressed={isActive}
              disabled={isDisabled}
              onClick={() => onChangeFilter(chip.id)}
              className={cn(
                "inline-flex h-6 items-center gap-1.5 rounded-md border px-2 text-[11px] font-medium transition-colors outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
                getChipToneClasses(chip.tone, isActive, isDisabled),
              )}
            >
              {chip.icon}
              <span>{chip.label}</span>
              <span className="rounded bg-[var(--surface-subtle)]/80 px-1 py-0 font-mono text-[10px] tabular-nums">
                {chip.count}
              </span>
            </button>
          );
        })}
      </div>

      <span
        data-diff-keynav-hint="true"
        title={labels.navShortcutTitle}
        className="hidden sm:inline-flex shrink-0 items-center gap-1 font-mono text-[10.5px] text-[var(--muted-foreground)] select-none"
      >
        {labels.navShortcutHint}
      </span>
    </div>
  );
}

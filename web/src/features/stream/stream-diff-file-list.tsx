import { GitBranch, Layers, Loader2 } from "lucide-react";
import * as React from "react";
import { CodeDiffCard, type InlineComment } from "@/components/ui/code-diff";
import { EmptyState } from "@/components/ui/empty-state";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { normalizeDiffPath } from "@/features/desk/sheets/diff-flow-order";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import type { classifyAndSortDiffFiles } from "@/lib/vernier-insights";
import type { DiffFocusTarget } from "./stream-diff-comments";
import { DiffFileCardBadge } from "./stream-diff-file-ribbon";
import type { DiffSubTab } from "./stream-diff-toolbar";

export type AnnotatedDiffFile = ReturnType<typeof classifyAndSortDiffFiles>[number];

export function useDiffFileListState(
  entityCode: string,
  activeTargetId: string | undefined,
  annotatedFiles: AnnotatedDiffFile[],
  diffFiles: MockDiffFile[],
) {
  const [viewedFiles, setViewedFiles] = React.useState<Set<string>>(() => new Set());
  const [collapsedFiles, setCollapsedFiles] = React.useState<Set<string>>(() => new Set());

  const fileCardRefs = React.useRef<Map<string, HTMLDivElement>>(new Map());
  const activeFileIndexRef = React.useRef<number>(-1);

  const autoCollapseKey = `${entityCode}:${activeTargetId ?? ""}:${annotatedFiles.length}`;
  const lastAutoCollapseKeyRef = React.useRef<string>("");
  React.useEffect(() => {
    if (annotatedFiles.length === 0 || lastAutoCollapseKeyRef.current === autoCollapseKey) return;
    lastAutoCollapseKeyRef.current = autoCollapseKey;
    const auto = new Set<string>();
    annotatedFiles.forEach((item, idx) => {
      if (
        item.isGenerated ||
        (item.bucket === 3 && item.file.lines.length > 140) ||
        (annotatedFiles.length > 4 && idx >= 3)
      ) {
        auto.add(item.file.filePath);
      }
    });
    setCollapsedFiles(auto);
  }, [autoCollapseKey, annotatedFiles]);

  const toggleViewed = React.useCallback(
    (path: string, meta?: { hasDraft?: boolean }) => {
      const willBeViewed = !viewedFiles.has(path);
      setViewedFiles((prev) => {
        const next = new Set(prev);
        if (willBeViewed) next.add(path);
        else next.delete(path);
        return next;
      });
      if (willBeViewed && !meta?.hasDraft) {
        setCollapsedFiles((prev) => {
          if (prev.has(path)) return prev;
          const next = new Set(prev);
          next.add(path);
          return next;
        });
      }
    },
    [viewedFiles],
  );

  const toggleCollapsed = React.useCallback((path: string) => {
    setCollapsedFiles((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  }, []);

  const allCollapsed =
    diffFiles.length > 0 && diffFiles.every((f) => collapsedFiles.has(f.filePath));

  const toggleCollapseAll = () => {
    setCollapsedFiles(allCollapsed ? new Set() : new Set(diffFiles.map((f) => f.filePath)));
  };

  const scrollToFile = React.useCallback(
    (path: string) => {
      const idx = diffFiles.findIndex((f) => f.filePath === path);
      if (idx >= 0) activeFileIndexRef.current = idx;
      setCollapsedFiles((prev) => {
        if (!prev.has(path)) return prev;
        const next = new Set(prev);
        next.delete(path);
        return next;
      });
      requestAnimationFrame(() => {
        const el = fileCardRefs.current.get(path);
        if (el) el.scrollIntoView({ behavior: "smooth", block: "start" });
      });
    },
    [diffFiles],
  );

  return {
    viewedFiles,
    collapsedFiles,
    setCollapsedFiles,
    fileCardRefs,
    activeFileIndexRef,
    toggleViewed,
    toggleCollapsed,
    allCollapsed,
    toggleCollapseAll,
    scrollToFile,
    totalAdd: diffFiles.reduce((s, f) => s + f.additions, 0),
    totalDel: diffFiles.reduce((s, f) => s + f.deletions, 0),
  };
}

export function useDiffFileKeyNav(
  paneRef: React.RefObject<HTMLDivElement | null>,
  subTab: DiffSubTab,
  diffFiles: MockDiffFile[],
  viewedFiles: Set<string>,
  activeFileIndexRef: React.MutableRefObject<number>,
  scrollToFile: (path: string) => void,
) {
  React.useEffect(() => {
    const pane = paneRef.current;
    if (!pane) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (subTab !== "files" || diffFiles.length === 0) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      const key = e.key.toLowerCase();
      if (key !== "n" && key !== "p") return;
      e.preventDefault();
      e.stopPropagation();

      const cur = activeFileIndexRef.current;
      let nextIdx: number;
      if (key === "n") {
        let found = -1;
        for (let offset = 1; offset <= diffFiles.length; offset++) {
          const cand = (cur + offset + diffFiles.length) % diffFiles.length;
          if (!viewedFiles.has(diffFiles[cand].filePath)) {
            found = cand;
            break;
          }
        }
        nextIdx = found >= 0 ? found : (cur + 1) % diffFiles.length;
      } else {
        nextIdx = cur <= 0 ? diffFiles.length - 1 : cur - 1;
      }
      const nextFile = diffFiles[nextIdx];
      if (nextFile) scrollToFile(nextFile.filePath);
    };
    pane.addEventListener("keydown", handleKeyDown);
    return () => pane.removeEventListener("keydown", handleKeyDown);
  }, [paneRef, subTab, diffFiles, viewedFiles, activeFileIndexRef, scrollToFile]);
}

export function findFocusedDiffFile(
  diffFiles: readonly MockDiffFile[],
  targetPath: string,
): MockDiffFile | undefined {
  const clean = normalizeDiffPath(targetPath).replace(/\/+$/, "");
  if (!clean) return undefined;
  return (
    diffFiles.find((f) => normalizeDiffPath(f.filePath) === clean) ??
    diffFiles.find((f) => {
      const normalized = normalizeDiffPath(f.filePath);
      return normalized.startsWith(`${clean}/`) || normalized.endsWith(`/${clean}`);
    })
  );
}

interface ResolvedFocusLine {
  filePath: string;
  lineNum: number;
  seq?: number;
}

const focusLineByCardRefs = new WeakMap<
  React.MutableRefObject<Map<string, HTMLDivElement>>,
  ResolvedFocusLine | null
>();

function resolveFocusLineTarget(
  focusTarget: DiffFocusTarget | undefined,
  diffFiles: readonly MockDiffFile[],
): ResolvedFocusLine | null {
  const targetPath = focusTarget?.filePath?.trim();
  if (!targetPath || diffFiles.length === 0) return null;
  if (typeof focusTarget?.lineNum !== "number" || focusTarget.lineNum <= 0) return null;
  const match = findFocusedDiffFile(diffFiles, targetPath);
  if (!match) return null;
  return {
    filePath: match.filePath,
    lineNum: focusTarget.lineNum,
    seq: focusTarget.seq,
  };
}

export function useDiffFocusScroll(
  focusTarget: DiffFocusTarget | undefined,
  diffFiles: MockDiffFile[],
  fileCardRefs: React.MutableRefObject<Map<string, HTMLDivElement>>,
  setSubTab: (tab: DiffSubTab) => void,
  scrollToFile: (path: string) => void,
) {
  focusLineByCardRefs.set(fileCardRefs, resolveFocusLineTarget(focusTarget, diffFiles));
  const lastScrolledFileSeqRef = React.useRef<number | undefined>(undefined);
  React.useEffect(() => {
    const targetPath = focusTarget?.filePath?.trim();
    if (!targetPath || diffFiles.length === 0) return;
    if (lastScrolledFileSeqRef.current === focusTarget?.seq && focusTarget?.seq !== undefined) {
      return;
    }
    const match = findFocusedDiffFile(diffFiles, targetPath);
    if (match) {
      lastScrolledFileSeqRef.current = focusTarget?.seq;
      setSubTab("files");
      scrollToFile(match.filePath);
      if (typeof focusTarget?.lineNum === "number" && focusTarget.lineNum > 0) {
        const wantedLine = focusTarget.lineNum;
        const timerId = window.setTimeout(() => {
          const card = fileCardRefs.current.get(match.filePath);
          const row = card?.querySelector<HTMLElement>(`tr[data-line-num="${wantedLine}"]`);
          row?.scrollIntoView({ behavior: "smooth", block: "center" });
        }, 120);
        return () => window.clearTimeout(timerId);
      }
    }
  }, [focusTarget?.filePath, focusTarget?.lineNum, focusTarget?.seq, diffFiles, fileCardRefs, setSubTab, scrollToFile]);
}

export function useViewedCheckboxLabels(
  fileCardRefs: React.MutableRefObject<Map<string, HTMLDivElement>>,
  annotatedFiles: AnnotatedDiffFile[],
  viewedFiles: Set<string>,
  subTab: DiffSubTab,
) {
  React.useEffect(() => {
    for (const [filePath, el] of fileCardRefs.current.entries()) {
      const btn = el.querySelector<HTMLButtonElement>('button[role="checkbox"]');
      if (btn) {
        btn.setAttribute(
          "aria-label",
          viewedFiles.has(filePath)
            ? `Снять отметку просмотра: ${filePath}`
            : `Отметить файл просмотренным: ${filePath}`,
        );
      }
    }
  }, [fileCardRefs, annotatedFiles, viewedFiles, subTab]);
}

export interface StreamDiffFileListProps {
  scrollKey?: string;
  activePart: StreamEntity["parts"][number] | null;
  annotatedFiles: AnnotatedDiffFile[];
  viewedFiles: Set<string>;
  collapsedFiles: Set<string>;
  codeCommentsByFile: Record<string, InlineComment[]>;
  fileCardRefs: React.MutableRefObject<Map<string, HTMLDivElement>>;
  viewMode: "unified" | "split";
  wrapLines: boolean;
  isGitDiffLoading: boolean;
  isPlanDiffFetching: boolean;
  entityPaths: string[];
  activeTargetHead?: string;
  focusTarget?: DiffFocusTarget;
  onToggleViewed: (path: string, meta?: { hasDraft?: boolean }) => void;
  onToggleCollapsed: (path: string) => void;
  onOpenInEditor?: (filePath: string, line?: number) => void;
  onAddCodeRemark: (filePath: string, lineKey: string, lineNum: number, note: string, commitSha?: string) => void;
  onDeleteRemark: (id: string) => void;
  onOpenC4Node?: (nodeId: string) => void;
}

export function StreamDiffFileList(props: StreamDiffFileListProps) {
  const {
    scrollKey = "", activePart, annotatedFiles, viewedFiles, collapsedFiles,
    codeCommentsByFile, fileCardRefs, viewMode, wrapLines, isGitDiffLoading,
    isPlanDiffFetching, entityPaths, activeTargetHead, focusTarget,
    onToggleViewed, onToggleCollapsed, onOpenInEditor, onAddCodeRemark, onDeleteRemark, onOpenC4Node,
  } = props;
  const tr = useT();
  const openInEditorLabel = tr("diff.hold.openFileInEditor");
  const openLineInEditorLabel = React.useCallback(
    (line: number) => tr("diff.hold.openLineInEditor", { line }),
    [tr],
  );
  const activeFocusLine =
    focusTarget !== undefined
      ? resolveFocusLineTarget(focusTarget, annotatedFiles.map((item) => item.file))
      : (focusLineByCardRefs.get(fileCardRefs) ?? null);
  const scrollContainerRef = React.useRef<HTMLDivElement | null>(null);
  const bindScrollContainer = React.useCallback((inner: HTMLDivElement | null) => {
    scrollContainerRef.current = (inner?.parentElement as HTMLDivElement | null) ?? null;
  }, []);
  usePreserveSheetScroll(scrollKey, scrollContainerRef, { disabled: !scrollKey });

  return (
    <ScrollFade
      axis="y"
      fadeSize={26}
      data-diff-scroll="true"
      className="min-h-0 flex-1 overflow-y-auto px-3 sm:px-5"
    >
      <div ref={bindScrollContainer} className="mx-auto max-w-[760px] space-y-4 pt-3.5 sm:pt-4 pb-28">
        {activePart && activePart.text && (
          <div className="flex items-center gap-2 rounded-xl border border-border-subtle bg-surface-subtle/40 px-3 py-2 text-[12px]">
            <Layers className="size-3.5 shrink-0 text-l2-fg" />
            <span className="shrink-0 font-mono text-[11px] font-semibold text-foreground">{activePart.key}</span>
            <span className="min-w-0 truncate text-foreground-secondary" title={activePart.text}>{activePart.text}</span>
          </div>
        )}

        {isGitDiffLoading && annotatedFiles.length === 0 ? (
          <EmptyState size="lg" className="flex items-center justify-center gap-2 space-y-0">
            <Loader2 className="size-4 animate-spin" />
            Загрузка диффа из Git…
          </EmptyState>
        ) : annotatedFiles.length > 0 ? (
          annotatedFiles.map((item) => {
            const isFocusedFile = activeFocusLine?.filePath === item.file.filePath;
            return (
              <div
                key={item.file.filePath}
                ref={(el) => {
                  if (el) fileCardRefs.current.set(item.file.filePath, el);
                  else fileCardRefs.current.delete(item.file.filePath);
                }}
                className="scroll-mt-3"
              >
                <CodeDiffCard
                  filePath={item.file.filePath} additions={item.file.additions} deletions={item.file.deletions}
                  lines={item.file.lines} isGenerated={item.isGenerated}
                  badge={<DiffFileCardBadge item={item} onOpenC4Node={onOpenC4Node} />}
                  mode={viewMode} wrap={wrapLines} viewed={viewedFiles.has(item.file.filePath)}
                  onToggleViewed={(meta) => onToggleViewed(item.file.filePath, meta)}
                  collapsed={collapsedFiles.has(item.file.filePath)}
                  onToggleCollapsed={() => onToggleCollapsed(item.file.filePath)}
                  comments={codeCommentsByFile[item.file.filePath] ?? []}
                  activeLineNumber={isFocusedFile ? activeFocusLine.lineNum : undefined}
                  focusLineSeq={isFocusedFile ? activeFocusLine.seq : undefined}
                  onAddComment={(lineKey, lineNum, text) =>
                    onAddCodeRemark(item.file.filePath, lineKey, lineNum, text, activeTargetHead)
                  }
                  onOpenInEditor={onOpenInEditor}
                  openInEditorLabel={openInEditorLabel}
                  openLineInEditorLabel={openLineInEditorLabel}
                  onDeleteComment={onDeleteRemark}
                />
              </div>
            );
          })
        ) : (
          <EmptyState
            size="lg"
            icon={<GitBranch className="size-5" />}
            title={isPlanDiffFetching ? "Загружаем дифф из vrn-desk…" : "Для этой задачи пока нет патча"}
            description={
              entityPaths.length > 0
                ? `Область записи: ${entityPaths.slice(0, 4).join(", ")}${entityPaths.length > 4 ? ` (+${entityPaths.length - 4})` : ""}`
                : "Дифф появится здесь автоматически после подачи плана OpenSpec или сдачи части."
            }
            className="mx-auto max-w-[540px]"
          />
        )}
      </div>
    </ScrollFade>
  );
}

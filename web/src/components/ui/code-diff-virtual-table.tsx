import * as React from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { cn } from "@/lib/cn";
import type { DiffLine, DiffLineAnnotation } from "./code-diff";
import {
  findSplitActiveRowIndex, findUnifiedActiveLineIndex, type DiffLineSide, type SplitRow,
} from "./code-diff-helpers";
import {
  buildVirtualDiffSlice, DIFF_ROW_ESTIMATE_PX, SplitDiffRowContent,
  UnifiedDiffRowContent, VirtualDiffSpacer, type DiffCommentHandlers,
} from "./code-diff-rows";

export type { DiffLineSide };

export const DIFF_VIRTUAL_THRESHOLD = 120;
const DIFF_VIRTUAL_OVERSCAN = 25;
const useIsomorphicLayoutEffect =
  typeof window !== "undefined" ? React.useLayoutEffect : React.useEffect;

function useDiffScrollMargin(
  scrollContainerRef: React.RefObject<HTMLElement | null> | undefined,
  containerRef: React.RefObject<HTMLDivElement | null>,
): number {
  const [scrollMargin, setScrollMargin] = React.useState(0);
  useIsomorphicLayoutEffect(() => {
    if (!scrollContainerRef) {
      setScrollMargin(0);
      return;
    }
    const updateMargin = () => {
      const scrollEl = scrollContainerRef.current;
      const listEl = containerRef.current;
      if (!scrollEl || !listEl) return;
      const delta = listEl.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top + scrollEl.scrollTop;
      const next = Math.max(0, Math.round(delta));
      setScrollMargin((prev) => (prev === next ? prev : next));
    };
    updateMargin();
    if (typeof ResizeObserver === "undefined" || !scrollContainerRef.current) return;
    const ro = new ResizeObserver(updateMargin);
    ro.observe(scrollContainerRef.current);
    if (containerRef.current) ro.observe(containerRef.current);
    return () => ro.disconnect();
  }, [scrollContainerRef, containerRef]);
  return scrollMargin;
}

export function findLineRowIndex(
  mode: "unified" | "split",
  visibleLines: DiffLine[],
  splitRows: SplitRow[],
  lineNumber: number | null | undefined,
  side: DiffLineSide = "new",
): number {
  return mode === "unified"
    ? findUnifiedActiveLineIndex(visibleLines, lineNumber, side)
    : findSplitActiveRowIndex(splitRows, lineNumber, side);
}

export function DiffColumns({ mode, wrap }: { mode: "unified" | "split"; wrap: boolean }) {
  if (mode === "split") {
    const codeWidth = wrap ? undefined : "w-[45%]";
    return (
      <colgroup>
        <col className="w-10" />
        <col className={codeWidth} />
        <col className="w-11" />
        <col className={codeWidth} />
      </colgroup>
    );
  }
  return (
    <colgroup>
      <col className="w-11" />
      <col className="w-10" />
      <col />
    </colgroup>
  );
}

export interface VirtualizedDiffTableProps {
  filePath: string;
  activeMode: "unified" | "split";
  activeWrap: boolean;
  codeCellWrap: string;
  visibleLines: DiffLine[];
  splitRows: SplitRow[];
  handlers: DiffCommentHandlers;
  commentsCount: number;
  activeLineNumber?: number | null;
  initialTargetIndex: number;
  scrollContainerRef?: React.RefObject<HTMLElement | null>;
  maxHeightClassName?: string;
  scrollToIndexRef: React.MutableRefObject<((index: number, align?: "start" | "center") => void) | null>;
  lineAnnotations?: ReadonlyMap<number, readonly DiffLineAnnotation[]>;
}

export function VirtualizedDiffTable({
  filePath, activeMode, activeWrap, codeCellWrap, visibleLines, splitRows,
  handlers, commentsCount, activeLineNumber, initialTargetIndex,
  scrollContainerRef, maxHeightClassName, scrollToIndexRef, lineAnnotations,
}: VirtualizedDiffTableProps) {
  const internalScrollRef = React.useRef<HTMLDivElement | null>(null);
  const listContainerRef = React.useRef<HTMLDivElement | null>(null);
  const totalRows = activeMode === "unified" ? visibleLines.length : splitRows.length;
  const scrollMargin = useDiffScrollMargin(scrollContainerRef, listContainerRef);

  const getItemKey = React.useCallback(
    (index: number) => {
      if (activeMode === "unified") return `${filePath}:u:${index}`;
      const row = splitRows[index];
      return row?.kind === "hunk" ? `${filePath}:sh:${row.hunkIdx ?? index}` : `${filePath}:sp:${index}`;
    },
    [activeMode, filePath, splitRows],
  );

  const virtualizer = useVirtualizer({
    count: totalRows,
    getScrollElement: () => (scrollContainerRef ? scrollContainerRef.current : internalScrollRef.current),
    estimateSize: () => DIFF_ROW_ESTIMATE_PX,
    overscan: DIFF_VIRTUAL_OVERSCAN,
    scrollMargin,
    initialRect: { width: 0, height: 660 },
    getItemKey,
  });

  React.useEffect(() => {
    scrollToIndexRef.current = (index: number, align: "start" | "center" = "start") => {
      virtualizer.scrollToIndex(index, { align, behavior: "smooth" });
    };
    return () => { scrollToIndexRef.current = null; };
  }, [virtualizer, scrollToIndexRef]);

  React.useEffect(() => {
    virtualizer.measure();
  }, [virtualizer, handlers.draftLineKey, commentsCount, activeWrap, activeMode]);

  const setContainerRef = React.useCallback(
    (node: HTMLDivElement | null) => {
      listContainerRef.current = node;
      if (!scrollContainerRef) internalScrollRef.current = node;
    },
    [scrollContainerRef],
  );

  const activeRowIndex = React.useMemo(
    () => findLineRowIndex(activeMode, visibleLines, splitRows, activeLineNumber),
    [activeMode, visibleLines, splitRows, activeLineNumber],
  );
  const slice = buildVirtualDiffSlice(
    virtualizer.getVirtualItems(), totalRows, virtualizer.getTotalSize(),
    virtualizer.options.scrollMargin, getItemKey, initialTargetIndex,
  );
  const colSpan = activeMode === "unified" ? 3 : 4;

  return (
    <div
      ref={setContainerRef}
      data-diff-virtualized="true"
      data-diff-total-rows={totalRows}
      className={cn(
        "w-full font-mono text-[12px] leading-[1.65]",
        scrollContainerRef ? "overflow-x-auto" : cn("overflow-auto", maxHeightClassName ?? "max-h-[70vh]"),
      )}
    >
      <table className={cn("w-full border-collapse", activeWrap && "table-fixed")}>
        <DiffColumns mode={activeMode} wrap={activeWrap} />
        <VirtualDiffSpacer side="top" colSpan={colSpan} height={slice.paddingTop} />
        {slice.items.map((item) => (
          <tbody
            key={item.key}
            data-index={item.index}
            data-diff-virtual-row={item.index}
            ref={slice.useFallback ? undefined : virtualizer.measureElement}
          >
            {activeMode === "unified" ? (
              <UnifiedDiffRowContent
                filePath={filePath} line={visibleLines[item.index]} index={item.index}
                codeCellWrap={codeCellWrap} handlers={handlers} activeLineNumber={activeLineNumber}
                isActiveRow={activeRowIndex === item.index} lineAnnotations={lineAnnotations}
              />
            ) : (
              <SplitDiffRowContent
                filePath={filePath} row={splitRows[item.index]} rowIdx={item.index}
                codeCellWrap={codeCellWrap} handlers={handlers} activeLineNumber={activeLineNumber}
                isActiveRow={activeRowIndex === item.index} lineAnnotations={lineAnnotations}
              />
            )}
          </tbody>
        ))}
        <VirtualDiffSpacer side="bottom" colSpan={colSpan} height={slice.paddingBottom} />
      </table>
    </div>
  );
}

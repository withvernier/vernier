import * as React from "react";
import { ArrowLeft, ArrowRight, BookOpen, FileCode2, FileText, Layers, LayoutGrid, X } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import {
  type DeskSheet,
  findKnowledgeDoc,
  normalizeKnowledgeDocQuery,
  sheetShortLabel,
} from "@/features/desk/sliding-desk";
import { cn } from "@/lib/cn";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { useT } from "@/lib/i18n";
import { normalizeShortcutKey } from "@/lib/keyboard";
import { EASE, SPRING, staggerDelay, TRANSITION } from "@/lib/motion";
import type { RealityGraph } from "@/lib/reality-graph";
import { entityStateMeta, parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";

type TranslateFn = ReturnType<typeof useT>;

interface OverlaySheetMeta {
  kindLabel: string;
  title: string;
  summary: string;
  footerMeta: string;
  dotClass: string;
}

function findEntityAndTitle(entities: StreamEntity[], code: string) {
  const ent = entities.find((e) => e.code === code);
  const title = ent
    ? parsePriorityPrefix(ent.taskItem?.title || ent.title).cleanTitle
    : code;
  return { ent, title };
}

function describeDiffSheet(
  code: string,
  entities: StreamEntity[],
  tr: TranslateFn,
): OverlaySheetMeta {
  const { ent, title } = findEntityAndTitle(entities, code);
  const fileCount = ent ? ent.paths.length || ent.openspecFiles.length : 0;
  const prefix = fileCount > 0 ? tr("overlay.diffPathsPrefix", { count: fileCount }) : "";
  return {
    kindLabel: tr("nav.diffShort", { code }),
    title,
    summary: `${prefix}${ent?.branch || "main"}`,
    footerMeta: ent?.branch || tr("overlay.codeChanges"),
    dotClass: "bg-l1-bar",
  };
}

function describeSpecSheet(
  code: string,
  entities: StreamEntity[],
  tr: TranslateFn,
): OverlaySheetMeta {
  const { ent, title } = findEntityAndTitle(entities, code);
  return {
    kindLabel: tr("nav.planShort", { code }),
    title,
    summary: tr("overlay.specSummary", {
      count: ent?.parts.length ?? 0,
      change: ent?.openspecChange || "OpenSpec",
    }),
    footerMeta: ent?.openspecChange || tr("overlay.specFallback"),
    dotClass: "bg-l2-bar",
  };
}

function describeEntitySheet(
  code: string,
  entities: StreamEntity[],
  tr: TranslateFn,
): OverlaySheetMeta {
  const { ent, title } = findEntityAndTitle(entities, code);
  const stateLabel = ent ? entityStateMeta(ent).label : "";
  const messagesSuffix = ent?.letters.length
    ? tr("overlay.entityMessagesSuffix", { count: ent.letters.length })
    : "";
  const levelColor = ent?.isPending ? LEVEL_COLOR[ent.level] : undefined;
  return {
    kindLabel: code,
    title,
    summary: `${stateLabel}${messagesSuffix}`,
    footerMeta: levelColor
      ? `${levelColor.gateCode} · ${levelColor.short}`
      : ent?.branch || tr("overlay.taskFallback"),
    dotClass: levelColor ? levelColor.dot : "bg-muted-foreground/75",
  };
}

function describeC4Sheet(
  nodeId: string,
  realityGraph: RealityGraph,
  tr: TranslateFn,
): OverlaySheetMeta {
  const c4 = realityGraph.nodesById.get(`c4:${nodeId}`)?.meta?.c4Node;
  return {
    kindLabel: `C4 · ${nodeId}`,
    title: c4?.label ?? nodeId,
    summary: c4?.tech || tr("overlay.c4SummaryFallback"),
    footerMeta: c4?.layer || tr("overlay.c4FooterFallback"),
    dotClass: "bg-c4-bar",
  };
}

function describeDocSheet(
  sheet: Extract<DeskSheet, { kind: "doc" }>,
  docs: KnowledgeDoc[],
  tr: TranslateFn,
): OverlaySheetMeta {
  const doc = findKnowledgeDoc(docs, sheet.docQuery);
  const normalized = normalizeKnowledgeDocQuery(sheet.docQuery) || sheet.docQuery;
  return {
    kindLabel: doc?.code ?? sheetShortLabel(sheet),
    title: doc?.title ?? normalized,
    summary: doc?.summary || tr("overlay.docSummaryFallback"),
    footerMeta: doc?.category === "adr" ? doc.status || "ADR" : "OpenSpec",
    dotClass: "bg-l2-bar",
  };
}

function describeFileSheet(
  sheet: Extract<DeskSheet, { kind: "file" }>,
): OverlaySheetMeta {
  const { source } = sheet;
  const label = sheetShortLabel(sheet);
  const parts = label.split("/");
  const baseName = parts[parts.length - 1] || label;
  if (source.kind === "repository") {
    const lineSuffix = source.line ? ` · L${source.line}` : "";
    const refMeta = source.head ? source.head.slice(0, 7) : source.repo || "git";
    return {
      kindLabel: baseName,
      title: source.path,
      summary: `${source.path}${lineSuffix}`,
      footerMeta: `${refMeta}${lineSuffix}`,
      dotClass: "bg-l1-bar",
    };
  }
  return {
    kindLabel: baseName,
    title: label,
    summary: source.id,
    footerMeta: source.kind,
    dotClass: "bg-l1-bar",
  };
}

function describeOverlaySheet(
  sheet: DeskSheet,
  entities: StreamEntity[],
  docs: KnowledgeDoc[],
  realityGraph: RealityGraph,
  tr: TranslateFn,
): OverlaySheetMeta {
  switch (sheet.kind) {
    case "stream": {
      const pending = entities.filter((e) => e.isPending).length;
      return {
        kindLabel: tr("nav.stream"),
        title: tr("overlay.streamTitle"),
        summary: tr("overlay.streamSummary", { total: entities.length, pending }),
        footerMeta: tr("overlay.streamFooter"),
        dotClass: "bg-info-fg",
      };
    }
    case "diff":
      return describeDiffSheet(sheet.code, entities, tr);
    case "file":
      return describeFileSheet(sheet);
    case "spec":
      return describeSpecSheet(sheet.code, entities, tr);
    case "entity":
      return describeEntitySheet(sheet.code, entities, tr);
    case "c4":
      return describeC4Sheet(sheet.nodeId, realityGraph, tr);
    case "doc":
      return describeDocSheet(sheet, docs, tr);
    default:
      return {
        kindLabel: tr("nav.knowledge"),
        title: tr("overlay.knowledgeTitle"),
        summary: tr("overlay.knowledgeSummary", { count: docs.length }),
        footerMeta: tr("nav.knowledgeBase"),
        dotClass: "bg-l1-bar",
      };
  }
}

function ExposeSheetIcon({ kind }: { kind: DeskSheet["kind"] }) {
  if (kind === "diff") return <FileCode2 className="size-3 shrink-0 text-l1-fg" />;
  if (kind === "file") return <FileText className="size-3 shrink-0 text-muted-foreground" />;
  if (kind === "doc" || kind === "knowledge") return <BookOpen className="size-3 shrink-0 text-l2-fg" />;
  return <Layers className="size-3 shrink-0" />;
}

function ExposeCardIndexBadge({ idx, isFocused }: { idx: number; isFocused: boolean }) {
  if (idx < 9) {
    return (
      <kbd
        data-expose-hotkey={idx + 1}
        className={cn(
          "flex size-5 items-center justify-center rounded-md border font-mono text-[10px] font-semibold leading-none shrink-0 select-none",
          isFocused
            ? "border-border-strong bg-surface-subtle text-foreground shadow-[0_1px_0_var(--border)]"
            : "border-border bg-surface-subtle text-muted-foreground shadow-[0_1px_0_var(--border-subtle)]",
        )}
      >
        {idx + 1}
      </kbd>
    );
  }
  return (
    <span className="flex size-5 items-center justify-center rounded-md border border-border-subtle font-mono text-[10px] font-semibold shrink-0 text-muted-foreground">
      {idx + 1}
    </span>
  );
}

function ExposeSheetCard(props: {
  sheet: DeskSheet;
  idx: number;
  total: number;
  isFocused: boolean;
  meta: ReturnType<typeof describeOverlaySheet>;
  onSelect: () => void;
  onCloseSheet: (sheetId: string) => void;
  onReorderSheet: (fromIdx: number, toIdx: number) => void;
}) {
  const tr = useT();
  const { sheet, idx, total, isFocused, meta, onSelect, onCloseSheet, onReorderSheet } = props;
  return (
    <motion.div
      layout
      initial={{ opacity: 0, scale: 0.94, y: 10 }}
      animate={{ opacity: 1, scale: 1, y: 0 }}
      exit={{ opacity: 0, scale: 0.92, transition: TRANSITION.exitFast }}
      whileHover={{ y: -2 }}
      whileTap={{ scale: 0.985 }}
      transition={{
        layout: SPRING.snap,
        opacity: { duration: 0.2, delay: staggerDelay(idx, 0.025, 6), ease: EASE.silk },
        scale: { ...SPRING.overlay, delay: staggerDelay(idx, 0.025, 6) },
        y: { ...SPRING.overlay, delay: staggerDelay(idx, 0.025, 6) },
      }}
      role="button"
      tabIndex={0}
      onClick={onSelect}
      onKeyDown={(e) => {
        if (e.target === e.currentTarget && (e.key === "Enter" || e.key === " ")) {
          e.preventDefault();
          onSelect();
        }
      }}
      className={cn(
        "group relative flex min-h-[164px] flex-col justify-between overflow-hidden rounded-2xl border p-4 text-left transition-[background-color,border-color,box-shadow] duration-150 cursor-pointer",
        isFocused ? "desk-sheet-active" : "desk-sheet-idle hover:bg-surface",
      )}
    >
      <div className="space-y-2">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <ExposeCardIndexBadge idx={idx} isFocused={isFocused} />
            <span className={cn("size-1.5 rounded-full shrink-0", meta.dotClass)} />
            <span className="truncate font-mono text-[11.5px] font-semibold text-foreground">
              {meta.kindLabel}
            </span>
          </div>
          {total > 1 && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation();
                onCloseSheet(sheet.id);
              }}
              aria-label={tr("nav.closeSheet")}
              className="rounded-md p-1 text-muted-foreground opacity-50 hover:bg-surface-hover hover:text-foreground hover:opacity-100 cursor-pointer"
            >
              <X className="size-3.5" />
            </button>
          )}
        </div>
        <div className="text-[14px] font-semibold leading-snug text-foreground line-clamp-2 break-words [overflow-wrap:anywhere]">
          {meta.title}
        </div>
        <div className="text-[12px] text-muted-foreground line-clamp-2 break-words [overflow-wrap:anywhere]">
          {meta.summary}
        </div>
      </div>
      <div className="mt-4 flex items-center justify-between gap-2 border-t border-border-subtle pt-2.5">
        <span className="inline-flex min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
          <ExposeSheetIcon kind={sheet.kind} />
          <span className="truncate font-mono text-[10.5px]">{meta.footerMeta}</span>
          {isFocused && (
            <span className="shrink-0 rounded-md border border-info-border bg-info-bg px-1.5 py-0 font-mono text-[9.5px] font-medium text-info-fg">
              {tr("overlay.focusBadge")}
            </span>
          )}
        </span>
        {total > 1 && (
          <div className="inline-flex items-center gap-0.5" onClick={(e) => e.stopPropagation()}>
            <button
              type="button"
              disabled={idx === 0}
              onClick={() => onReorderSheet(idx, idx - 1)}
              title={tr("overlay.moveLeft")}
              className="rounded-md p-1 text-muted-foreground hover:bg-surface-hover hover:text-foreground disabled:opacity-25 cursor-pointer disabled:cursor-default"
            >
              <ArrowLeft className="size-3" />
            </button>
            <button
              type="button"
              disabled={idx === total - 1}
              onClick={() => onReorderSheet(idx, idx + 1)}
              title={tr("overlay.moveRight")}
              className="rounded-md p-1 text-muted-foreground hover:bg-surface-hover hover:text-foreground disabled:opacity-25 cursor-pointer disabled:cursor-default"
            >
              <ArrowRight className="size-3" />
            </button>
          </div>
        )}
      </div>
    </motion.div>
  );
}

export interface ExposeOverlayProps {
  sheets: DeskSheet[];
  focusedSheetId: string;
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  realityGraph: RealityGraph;
  onFocusSheet: (sheetId: string) => void;
  onCloseSheet: (sheetId: string) => void;
  onReorderSheet: (fromIdx: number, toIdx: number) => void;
  onClose: () => void;
}

const EDITABLE_TAGS = new Set(["INPUT", "TEXTAREA", "SELECT"]);

function isEditableEventTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  if (!element) return false;
  return EDITABLE_TAGS.has(element.tagName) || element.isContentEditable;
}

function hasBlockingOverlayOpen(): boolean {
  if (typeof document === "undefined" || typeof document.querySelector !== "function") {
    return false;
  }
  return Boolean(
    document.querySelector('[data-slot="dialog-content"], [data-popup-open], [role="menu"]'),
  );
}

function resolveExposeHotkeySheet(event: KeyboardEvent, sheets: DeskSheet[]): DeskSheet | null {
  if (event.defaultPrevented || event.isComposing || event.repeat) return null;
  if (event.metaKey || event.ctrlKey || event.altKey) return null;
  if (isEditableEventTarget(event.target) || hasBlockingOverlayOpen()) return null;
  const key = normalizeShortcutKey(event);
  if (!/^[1-9]$/.test(key)) return null;
  return sheets[Number(key) - 1] ?? null;
}

export function ExposeOverlay(props: ExposeOverlayProps) {
  const tr = useT();
  const {
    sheets,
    focusedSheetId,
    entities,
    docs,
    realityGraph,
    onFocusSheet,
    onCloseSheet,
    onReorderSheet,
    onClose,
  } = props;

  React.useEffect(() => {
    if (typeof window === "undefined") return;
    const onKeyDown = (event: KeyboardEvent) => {
      const sheet = resolveExposeHotkeySheet(event, sheets);
      if (!sheet) return;
      event.preventDefault();
      event.stopPropagation();
      onFocusSheet(sheet.id);
      onClose();
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [sheets, onFocusSheet, onClose]);

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={tr("overlay.exposeTitle")}
      className="flex h-full w-full flex-col overflow-hidden"
    >
      <OverlayHeader
        icon={<LayoutGrid className="size-4 text-muted-foreground" />}
        title={tr("overlay.exposeTitle")}
        meta={<span className="font-mono text-[11px] text-muted-foreground">{sheets.length}</span>}
        hint={tr("overlay.exposeHint")}
        onClose={onClose}
      />
      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar px-1 py-1 pb-8">
        <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
          <AnimatePresence mode="popLayout">
            {sheets.map((sheet, idx) => (
              <ExposeSheetCard
                key={sheet.id}
                sheet={sheet}
                idx={idx}
                total={sheets.length}
                isFocused={sheet.id === focusedSheetId}
                meta={describeOverlaySheet(sheet, entities, docs, realityGraph, tr)}
                onSelect={() => {
                  onFocusSheet(sheet.id);
                  onClose();
                }}
                onCloseSheet={onCloseSheet}
                onReorderSheet={onReorderSheet}
              />
            ))}
          </AnimatePresence>
        </div>
      </ScrollFade>
    </div>
  );
}

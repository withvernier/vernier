import { canApprove } from "@/features/task-timeline/decision";
import {
  BookOpen,
  Check,
  Copy,
  FileCode2,
  Layers,
  MessageSquare,
  MessageSquareQuote,
  Plus,
  RefreshCw,
  RotateCcw,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";
import type { DeskPaneProps, DeskPaneActionProps } from "./pane-props";
import { DeskTaskFooter } from "./desk-task-footer";

function AuxSheetFooter({
  kind,
  docsCount,
  isLive,
  onRefresh,
}: {
  kind: "knowledge" | "today";
  docsCount: number;
  isLive: boolean;
  onRefresh: () => void;
}) {
  const t = useT();
  if (kind === "knowledge") {
    return (
      <>
        <span className="truncate font-mono text-[11px] text-muted-foreground">
          {t("sheet.docsCount", { count: docsCount })}
        </span>
        <Button variant="ghost" size="xs" onClick={onRefresh}>
          <RefreshCw className="size-3" />
          {t("common.refresh")}
        </Button>
      </>
    );
  }
  return (
    <>
      <span className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground">
        <span className={cn("size-1.5 rounded-full", isLive ? "bg-success-fg" : "bg-warning-fg")} />
        {isLive ? t("sheet.liveStatus") : t("sheet.demoData")}
      </span>
      <Button variant="outline" size="xs" onClick={onRefresh}>
        <RefreshCw className="size-3" />
        {t("common.refresh")}
      </Button>
    </>
  );
}

type PaneFooterProps = {
  props: SlidingDeskProps;
  state: SlidingDeskState;
  pane: DeskPaneProps;
  actions: DeskPaneActionProps;
};

function StreamPaneFooter({ props, state }: Pick<PaneFooterProps, "props" | "state">) {
  const t = useT();
  const { streamStats } = state;
  return (
    <>
      <span className="truncate text-[11px] text-muted-foreground">
        {streamStats.waiting > 0 && streamStats.external > 0
          ? t("stream.waitingAndExternal", {
              waiting: streamStats.waiting,
              external: streamStats.external,
            })
          : streamStats.waiting > 0
            ? t("stream.waitingAndActive", {
                waiting: streamStats.waiting,
                active: streamStats.active,
              })
            : streamStats.active > 0
              ? t("stream.activeAndArchived", {
                  active: streamStats.active,
                  archived: streamStats.archived,
                })
              : t("stream.archivedOnly", { archived: streamStats.archived })}
      </span>
      {props.onOpenNewTask && (
        <Button
          variant="outline"
          size="xs"
          onClick={props.onOpenNewTask}
        >
          <Plus className="size-3" />
          {t("header.newTaskShort")}
        </Button>
      )}
    </>
  );
}

function ReviewPaneFooter({ props, state, pane, actions, sheetEntity, kind }:
  PaneFooterProps & { sheetEntity: NonNullable<DeskPaneProps["sheetEntity"]>; kind: "diff" | "spec" },
) {
  const t = useT();
  const { sheet } = pane;
  const isDiff = kind === "diff";
  const { sheetRemarks, hasSpecContent, specAlreadyOpen, diffAlreadyOpen } = actions;
  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        {sheetEntity.isPending && sheetEntity.inboxItem ? (
          <>
            <Button
              variant="primary"
              size="xs"
              disabled={props.isMutating || !canApprove(sheetEntity)}
              onClick={() => state.requestApprove(sheetEntity)}
            >
              <Check className="size-3" />
              {isDiff ? t("sheet.approve") : t("sheet.approvePlan")}
            </Button>
            <Button
              variant="outline"
              size="xs"
              disabled={props.isMutating}
              onClick={() =>
                state.setReturnTargetCode(sheetEntity.code)
              }
            >
              <RotateCcw className="size-3" />
              {t("sheet.returnForRevision")}
            </Button>
          </>
        ) : (
          <Button
            variant="outline"
            size="xs"
            onClick={() => state.openComposerFor(sheet.id)}
          >
            <MessageSquare className="size-3" />
            {t("sheet.reply")}
          </Button>
        )}
        {(isDiff ? hasSpecContent && !specAlreadyOpen : sheetEntity.hasDiff && !diffAlreadyOpen) && (
          <Button
            variant="ghost"
            size="xs"
            onClick={() =>
              (isDiff ? props.onStackSpecSheet : props.onStackDiffSheet)(sheetEntity.code, sheet.id)
            }
          >
            {isDiff ? <Layers className="size-3 text-l2-fg" /> : <FileCode2 className="size-3 text-l1-fg" />}
            {isDiff ? t("nav.plan") : t("nav.diff")}
          </Button>
        )}
      </div>
      <div className="flex items-center gap-1.5 shrink-0">
        {sheetRemarks.length > 0 && (
          <Button
            variant={
              state.remarksSheetId === sheet.id
                ? "secondary"
                : "outline"
            }
            size="xs"
            onClick={() =>
              state.setRemarksSheetId((cur) =>
                cur === sheet.id ? null : sheet.id,
              )
            }
            className="border-info-border bg-info-bg/70 text-info-fg hover:bg-info-bg"
          >
            <MessageSquareQuote className="size-3" />
            {t("sheet.remarksShort", { count: sheetRemarks.length })}
          </Button>
        )}
        <span className="font-mono text-[11px] text-muted-foreground">
          {isDiff
            ? sheetEntity.branch || "main"
            : t("sheet.criteriaCount", { count: sheetEntity.parts.length })}
        </span>
      </div>
    </>
  );
}

function C4PaneFooter({ props, sheet }: {
  props: SlidingDeskProps;
  sheet: Extract<DeskPaneProps["sheet"], { kind: "c4" }>;
}) {
  const t = useT();
  const c4Meta = props.realityGraph.nodesById.get(`c4:${sheet.nodeId}`)?.meta?.c4Node;
  return (
    <>
      <span
        className="truncate font-mono text-[11px] text-muted-foreground"
        title={c4Meta?.codePaths?.join(", ") || sheet.nodeId}
      >
        C4 · {sheet.nodeId}
        {c4Meta?.container ? ` · ${c4Meta.container}` : ""}
      </span>
      <div className="flex items-center gap-1 shrink-0">
        <Button
          variant="ghost"
          size="xs"
          onClick={() => {
            navigator.clipboard?.writeText(`c4:${sheet.nodeId}`);
            toast.success(t("sheet.componentIdCopied"));
          }}
        >
          <Copy className="size-3" />
          {t("sheet.copy")}
        </Button>
        {!props.sheets.some((s) => s.kind === "knowledge") && (
          <Button
            variant="outline"
            size="xs"
            onClick={() => props.onOpenZones(sheet.id)}
          >
            <BookOpen className="size-3 text-c4-fg" />
            {t("nav.knowledge")}
          </Button>
        )}
      </div>
    </>
  );
}

function DocumentPaneFooter({ props, pane }: Pick<PaneFooterProps, "props" | "pane">) {
  const t = useT();
  const { sheet, matchedDoc } = pane;
  if (!matchedDoc) return null;
  return (
    <>
      <span
        className="truncate font-mono text-[11px] text-muted-foreground"
        title={matchedDoc.code}
      >
        {matchedDoc.code} · {matchedDoc.updated}
      </span>
      <div className="flex items-center gap-1 shrink-0">
        <Button
          variant="ghost"
          size="xs"
          onClick={() => {
            navigator.clipboard?.writeText(matchedDoc.code);
            toast.success(t("sheet.idCopied"));
          }}
        >
          <Copy className="size-3" />
          {t("sheet.copy")}
        </Button>
        {!props.sheets.some((s) => s.kind === "knowledge") && (
          <Button
            variant="outline"
            size="xs"
            onClick={() => props.onOpenZones(sheet.id)}
          >
            <BookOpen className="size-3 text-l2-fg" />
            {t("nav.knowledge")}
          </Button>
        )}
      </div>
    </>
  );
}

export function DeskPaneFooter({ props, state, pane, actions }: PaneFooterProps) {
  const { sheet, sheetEntity } = pane;
  if (actions.showComposer) return null;
  return (
    <footer
      data-sheet-footer={sheet.kind}
      className="shrink-0 flex min-h-[48px] h-auto flex-wrap items-center justify-between gap-2 gap-y-1.5 border-t border-border-subtle bg-transparent px-3.5 py-1.5"
    >
      {sheet.kind === "stream" && <StreamPaneFooter props={props} state={state} />}
      <DeskTaskFooter props={props} state={state} pane={pane} actions={actions} />
      {(sheet.kind === "diff" || sheet.kind === "spec") && sheetEntity && (
        <ReviewPaneFooter props={props} state={state} pane={pane} actions={actions} sheetEntity={sheetEntity} kind={sheet.kind} />
      )}
      {sheet.kind === "c4" && <C4PaneFooter props={props} sheet={sheet} />}
      {sheet.kind === "doc" && <DocumentPaneFooter props={props} pane={pane} />}
      {(sheet.kind === "knowledge" || sheet.kind === "today") && (
        <AuxSheetFooter kind={sheet.kind} docsCount={props.docs.length} isLive={props.isLive} onRefresh={props.onRefresh} />
      )}
    </footer>
  );
}

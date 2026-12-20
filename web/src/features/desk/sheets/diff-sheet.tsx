import * as React from "react";
import { FileCode2 } from "lucide-react";
import { useHydratedSheetEntity } from "@/api/desk/detail";
import { useGetGitDiff, useGetPlanDiff } from "@/api/generated/desk";
import { Badge } from "@/components/ui/badge";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { buildRawDiffFiles } from "@/features/stream/stream-diff-data";
import {
  collectEntityDiffTargets,
  StreamDiffPane,
  type DiffFocusTarget,
  type UnifiedRemark,
} from "@/features/stream/stream-diff-pane";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { SheetActions } from "./sheet-actions";
import { RiskEvidenceChip } from "./sheet-labels";

function useDiffSheetStats(entity: StreamEntity, isLive: boolean) {
  // Share the exact same React Query cache key as StreamDiffPane for zero duplicate fetches.
  const diffTargets = React.useMemo(
    () => collectEntityDiffTargets(entity),
    [entity],
  );
  const primaryTarget = diffTargets[0] ?? null;
  const fallbackRequestId =
    primaryTarget?.requestId ??
    entity.reviewItem?.requestId ??
    entity.liveRef?.requestId ??
    entity.history[0]?.id ??
    0;

  const gitDiffQuery = useGetGitDiff(
    {
      repo: primaryTarget?.repo,
      base: primaryTarget?.base,
      head: primaryTarget?.head ?? "",
    },
    {
      query: {
        enabled: isLive && Boolean(primaryTarget?.head),
        retry: false,
        staleTime: 60_000,
      },
    },
  );
  const planDiffQuery = useGetPlanDiff(String(fallbackRequestId), {
    query: {
      enabled: isLive && fallbackRequestId > 0 && !primaryTarget?.head,
      retry: false,
      staleTime: 60_000,
    },
  });

  const diffFiles = React.useMemo(
    () =>
      buildRawDiffFiles({
        gitDiff: gitDiffQuery.data,
        planDiff: planDiffQuery.data,
        openspecFiles: entity.openspecFiles,
        entityCode: entity.code,
        isLive,
        demoDiffFixtures: null,
      }),
    [
      gitDiffQuery.data,
      planDiffQuery.data,
      entity.openspecFiles,
      entity.code,
      isLive,
    ],
  );

  const { totalAdd, totalDel } = React.useMemo(() => {
    let add = 0;
    let del = 0;
    for (const f of diffFiles) {
      add += f.additions;
      del += f.deletions;
    }
    return { totalAdd: add, totalDel: del };
  }, [diffFiles]);

  return { diffFilesCount: diffFiles.length, totalAdd, totalDel };
}

function DiffSheetHeader({
  entity,
  diffFilesCount,
  totalAdd,
  totalDel,
  codeRemarksCount,
  onFoldSheet,
  onCloseSheet,
}: {
  entity: StreamEntity;
  diffFilesCount: number;
  totalAdd: number;
  totalDel: number;
  codeRemarksCount: number;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const t = useT();
  return (
    <header className="shrink-0 flex h-11 flex-nowrap items-center justify-between gap-2 border-b border-border-subtle px-4 sm:px-5">
      <div className="flex min-w-0 items-center gap-2 overflow-hidden">
        <span className="inline-flex size-6 shrink-0 items-center justify-center rounded-md border border-l1-border bg-l1-bg text-l1-fg">
          <FileCode2 className="size-3.5" />
        </span>
        <span className="truncate font-mono text-[12.5px] font-semibold text-foreground">
          {t("nav.diffShort", { code: entity.code })}
        </span>
        {diffFilesCount > 0 && (
          <span className="inline-flex h-5 shrink-0 items-center rounded-md bg-surface-subtle px-1.5 font-mono text-[11px] font-medium leading-none tabular-nums text-muted-foreground">
            {diffFilesCount}
          </span>
        )}
        {(totalAdd > 0 || totalDel > 0) && (
          <span className="hidden sm:inline-flex shrink-0 items-center gap-1 font-mono text-[11.5px] font-medium tabular-nums">
            <span className="text-success-fg">+{totalAdd}</span>
            <span className="text-danger-fg">−{totalDel}</span>
          </span>
        )}
        <div className="hidden md:inline-flex shrink-0">
          <RiskEvidenceChip entity={entity} />
        </div>
        {codeRemarksCount > 0 && (
          <Badge variant="info" mono>
            {t("sheet.diffCommentsCount", { count: codeRemarksCount })}
          </Badge>
        )}
      </div>

      <div className="ml-auto flex items-center gap-1.5 shrink-0">
        <SheetActions
          onFoldSheet={onFoldSheet}
          onCloseSheet={onCloseSheet}
          t={t}
        />
      </div>
    </header>
  );
}

export const DiffSheet = React.memo(function DiffSheet({
  entity: rawEntity,
  docs,
  isLive,
  remarks,
  focusTarget,
  onAddCodeRemark,
  onDeleteRemark,
  onOpenC4Node,
  onFoldSheet,
  onCloseSheet,
}: {
  entity: StreamEntity;
  docs?: KnowledgeDoc[];
  isLive: boolean;
  remarks: UnifiedRemark[];
  focusTarget?: DiffFocusTarget;
  onAddCodeRemark: (
    filePath: string,
    lineKey: string,
    lineNum: number,
    note: string,
    commitSha?: string,
  ) => void;
  onDeleteRemark: (id: string) => void;
  onOpenSpecSheet: () => void;
  onOpenC4Node?: (nodeId: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const entity = useHydratedSheetEntity(rawEntity, { enabled: isLive });
  const { diffFilesCount, totalAdd, totalDel } = useDiffSheetStats(
    entity,
    isLive,
  );
  const persistedCount = entity.history.reduce(
    (sum, h) => sum + (h.diffComments?.length ?? 0),
    0,
  );
  const codeRemarksCount =
    remarks.filter((r) => r.source === "code").length + persistedCount;

  return (
    <div
      data-diff-sheet={entity.code}
      className="flex h-full min-h-0 flex-col overflow-hidden"
    >
      <DiffSheetHeader
        entity={entity}
        diffFilesCount={diffFilesCount}
        totalAdd={totalAdd}
        totalDel={totalDel}
        codeRemarksCount={codeRemarksCount}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />

      <StreamDiffPane
        entity={entity}
        docs={docs}
        isLive={isLive}
        remarks={remarks}
        focusTarget={focusTarget}
        onAddCodeRemark={onAddCodeRemark}
        onDeleteRemark={onDeleteRemark}
        onOpenC4Node={onOpenC4Node}
      />
    </div>
  );
});

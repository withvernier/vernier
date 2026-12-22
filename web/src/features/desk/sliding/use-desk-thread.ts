import { canApprove } from "@/features/task-timeline/decision";
import * as React from "react";
import { toast } from "sonner";
import { getGetClaimsQueryKey } from "@/api/generated/desk";
import { type EntityResultRisk } from "@/features/desk/sheets/sheet-labels";
import type { UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { saveReplyDrafts } from "@/lib/ergonomics";
import { type StreamEntity } from "@/lib/stream-items";
import type { LetterDiscrepancy } from "@/lib/thread-tree";
import type { SlidingDeskProps } from "./desk-props";
import {
  isEntityMergeInFlight,
  resolveEntityMergeTargets,
} from "./desk-task-footer-logic";
import type { DeskDraftsState } from "./use-desk-drafts";
import type { DeskPointerState } from "./use-desk-pointer";

function collectApproveConfirmReasons(
  entity: StreamEntity,
  remarksByCode: Record<string, UnifiedRemark[]>,
): string[] {
  const ext = entity as StreamEntity & { resultRisk?: EntityResultRisk | null };
  const reasons: string[] = [];
  const count = remarksByCode[entity.code]?.length;
  if (count) {
    reasons.push(
      `Неотправленных замечаний: ${count}. При утверждении они останутся в черновиках этой версии.`,
    );
  }
  const failedGuardParts = entity.parts
    .filter((p) => p.testGuardPassed === false)
    .map((p) => p.key);
  if (failedGuardParts.length > 0) {
    reasons.push(`Проверка test-guard не пройдена (${failedGuardParts.join(", ")})`);
  }
  if (entity.risk === "high" || ext.resultRisk?.tier === "high") {
    reasons.push(
      ext.resultRisk?.reason ||
        entity.riskReason ||
        "Высокий уровень риска изменений — требуется явное подтверждение",
    );
  }
  return reasons;
}

function notifyNextPendingEntity(
  entities: StreamEntity[],
  currentCode: string,
  onStackEntitySheet: (code: string) => void,
) {
  const nextPending = entities.find(
    (e) =>
      e.code !== currentCode &&
      e.isPending &&
      !e.closedStatus &&
      e.origin === "internal",
  );
  if (nextPending) {
    toast.message(`Далее в очереди: ${nextPending.code}`, {
      description: nextPending.taskItem?.title || nextPending.title,
      action: {
        label: `Открыть ${nextPending.code}`,
        onClick: () => onStackEntitySheet(nextPending.code),
      },
    });
  }
}

type DeskThreadOptions = Pick<
  SlidingDeskProps,
     | "projectKey" | "isMutating" | "isTaskMerging" | "mergingTaskKeys" | "entities" | "sheets" | "focusedSheetId" | "onStackEntitySheet"
     | "onStackDiffSheet" | "onStackSpecSheet" | "onStackDocSheet" | "onDecide"
> & Pick<
  DeskDraftsState,
     | "queryClient" | "setComposerSheetId" | "setRemarksSheetId"
     | "setApproveConfirmTarget" | "setReplyTargetId" | "setReplyDrafts"
     | "setRemarksByCode" | "remarksByCode" | "isCleanupWorktree"
> & Pick<DeskPointerState, "composerRef">;

function useThreadComposer({
  sheets,
  setComposerSheetId,
  setRemarksSheetId,
  setReplyDrafts,
  projectKey,
  setReplyTargetId,
  composerRef,
}: Pick<DeskThreadOptions, "sheets" | "setComposerSheetId" | "setRemarksSheetId" | "setReplyDrafts" | "projectKey" | "setReplyTargetId" | "composerRef">) {
  React.useEffect(() => {
    setComposerSheetId((cur) => (cur && sheets.some((s) => s.id === cur) ? cur : null));
    setRemarksSheetId((cur) => (cur && sheets.some((s) => s.id === cur) ? cur : null));
  }, [sheets, setComposerSheetId, setRemarksSheetId]);

  const setReplyTextFor = React.useCallback(
    (code: string, next: string | ((prev: string) => string)) => {
      setReplyDrafts((prev) => {
        const cur = prev[code] ?? "";
        const val = typeof next === "function" ? next(cur) : next;
        const updated = { ...prev, [code]: val };
        saveReplyDrafts(`desk-${projectKey}`, updated);
        return updated;
      });
    },
    [projectKey, setReplyDrafts],
  );

  const openComposerFor = React.useCallback((sheetId: string, targetId?: number | null) => {
    if (targetId !== undefined) setReplyTargetId(targetId);
    setRemarksSheetId(null);
    setComposerSheetId(sheetId);
    requestAnimationFrame(() => composerRef.current?.focus());
  }, [setReplyTargetId, setRemarksSheetId, setComposerSheetId, composerRef]);

  return { setReplyTextFor, openComposerFor };
}

function useThreadRemarks({
  setRemarksByCode,
}: Pick<DeskThreadOptions, "setRemarksByCode">) {
  const addTextRemark = React.useCallback((code: string, quote: string, note: string) => {
    const entry: UnifiedRemark = {
      id: `txt-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
      source: "text",
      anchor: quote,
      note,
    };
    setRemarksByCode((prev) => ({ ...prev, [code]: [...(prev[code] ?? []), entry] }));
    toast.success("Замечание добавлено", { description: `${note} — «${quote.slice(0, 48)}»` });
  }, [setRemarksByCode]);

  const addCodeRemark = React.useCallback(
    (code: string, filePath: string, lineKey: string, lineNum: number, note: string, commitSha?: string) => {
      const entry: UnifiedRemark = {
        id: `code-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
        source: "code", anchor: `${filePath}:${lineNum}`, note, filePath, lineNum, lineKey, commitSha,
      };
      setRemarksByCode((prev) => ({ ...prev, [code]: [...(prev[code] ?? []), entry] }));
      toast.success(`Замечание к ${filePath}:${lineNum}`);
    },
    [setRemarksByCode],
  );

  const updateRemark = (code: string, id: string, nextNote: string) => {
    setRemarksByCode((prev) => ({
      ...prev,
      [code]: (prev[code] ?? []).map((r) => (r.id === id ? { ...r, note: nextNote } : r)),
    }));
  };

  const removeRemark = (code: string, id: string) => {
    setRemarksByCode((prev) => ({
      ...prev,
      [code]: (prev[code] ?? []).filter((r) => r.id !== id),
    }));
  };

  return { addTextRemark, addCodeRemark, updateRemark, removeRemark };
}

export function useDeskThread(options: DeskThreadOptions) {
  const {
    sheets, focusedSheetId, entities, onStackDiffSheet, onStackSpecSheet, onStackDocSheet,
    onStackEntitySheet, queryClient, isMutating, isTaskMerging, mergingTaskKeys, remarksByCode, setApproveConfirmTarget,
    onDecide, isCleanupWorktree,
  } = options;
  const focusedSheet =
    sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];

  const focusedCode =
    focusedSheet &&
    (focusedSheet.kind === "entity" ||
      focusedSheet.kind === "diff" ||
      focusedSheet.kind === "spec")
      ? focusedSheet.code
      : undefined;

  const focusedEntity = focusedCode
    ? entities.find((e) => e.code === focusedCode)
    : undefined;

  const composer = useThreadComposer(options);
  const remarks = useThreadRemarks(options);

  const handleOpenDiscrepancy = React.useCallback(
    (d: LetterDiscrepancy, afterSheetId: string) => {
      if (d.targetKind === "diff") onStackDiffSheet(d.targetId, afterSheetId);
      else if (d.targetKind === "spec") onStackSpecSheet(d.targetId, afterSheetId);
      else if (d.targetKind === "doc") onStackDocSheet(d.targetId, afterSheetId);
      else onStackEntitySheet(d.targetId, afterSheetId);
    },
    [onStackDiffSheet, onStackSpecSheet, onStackDocSheet, onStackEntitySheet],
  );

  const invalidateClaimsCache = React.useCallback(async () => {
    await queryClient.invalidateQueries({ queryKey: getGetClaimsQueryKey() });
  }, [queryClient]);

  const requestApprove = React.useCallback<(entity: StreamEntity) => void>(
    async (entity: StreamEntity) => {
      const targets = resolveEntityMergeTargets(entity);
      if (
        targets.length === 0 ||
        isMutating ||
        isEntityMergeInFlight(entity, { isMutating, isTaskMerging, mergingTaskKeys }) ||
        !canApprove(entity)
      ) {
        return;
      }
      const reasons = collectApproveConfirmReasons(entity, remarksByCode);
      if (reasons.length > 0) {
        setApproveConfirmTarget({ entity, reasons });
        return;
      }
      const accepted = await onDecide(
        targets,
        "approved",
        undefined,
        entity.kind === "merge"
          ? { cleanupWorktree: isCleanupWorktree(entity.code) }
          : undefined,
      );
      if (accepted !== false) notifyNextPendingEntity(entities, entity.code, onStackEntitySheet);
    },
    [entities, onDecide, onStackEntitySheet, isCleanupWorktree, isMutating, isTaskMerging, mergingTaskKeys, remarksByCode, setApproveConfirmTarget],
  );

  return {
    focusedSheet,
    focusedEntity,
    ...composer,
    ...remarks,
    handleOpenDiscrepancy,
    invalidateClaimsCache,
    requestApprove,
  };
}

export type DeskThreadState = ReturnType<typeof useDeskThread>;

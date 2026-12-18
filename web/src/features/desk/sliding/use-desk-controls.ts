import * as React from "react";
import { toast } from "sonner";
import type { DiffCommentInput } from "@/api/generated/model";
import { resolveEntityGitDiffTarget, type UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { isProposal } from "@/features/task-timeline/timeline";
import { normalizeShortcutKey } from "@/lib/keyboard";
import { computeEntityProgress, type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import { canUseStandardDecisionFooter } from "./desk-task-footer";
import type { DeskDraftsState } from "./use-desk-drafts";
import type { DeskPointerState } from "./use-desk-pointer";
import type { DeskThreadState } from "./use-desk-thread";

export function buildReturnDiffComments(remarks: UnifiedRemark[], entity: StreamEntity): DiffCommentInput[] {
  const fallbackSha =
    resolveEntityGitDiffTarget(entity)?.head ??
    entity.inboxItem?.liveRef?.merge?.sha ??
    "";
  return remarks
    .filter((r) => r.source === "code" && Boolean(r.filePath) && Boolean(r.note.trim()))
    .map((r) => ({
      file_path: r.filePath!,
      line_number: Math.max(1, r.lineNum ?? 1),
      line_key: r.lineKey || undefined,
      commit_sha: (r.commitSha || fallbackSha) || undefined,
      body: r.note.trim(),
    }));
}

export async function submitReturnWithRemarks(params: {
  entity: StreamEntity;
  remarks: UnifiedRemark[];
  reason: string;
  onDecide: SlidingDeskProps["onDecide"];
  onSuccess: () => void;
  onError?: (err: unknown) => void;
}): Promise<boolean> {
  const { entity, remarks, reason, onDecide, onSuccess, onError } = params;
  if (!entity.inboxItem || !entity.isPending || entity.closedStatus) return false;
  const diffComments = buildReturnDiffComments(remarks, entity);
  const notesMd = remarks
    .map((r) =>
      r.source === "code"
        ? `- \`${r.anchor}\`${r.commitSha ? ` (\`${r.commitSha.slice(0, 7)}\`)` : ""}: ${r.note}`
        : `> ${r.anchor}\n\nЗамечание: ${r.note}`,
    )
    .join("\n\n");
  const body = [reason.trim(), notesMd].filter(Boolean).join("\n\n");
  try {
    const result = await onDecide(
      [entity.inboxItem],
      "returned",
      body,
      diffComments.length > 0 ? { diffComments } : undefined,
    );
    if ((result as unknown) === false) return false;
    onSuccess();
    return true;
  } catch (err) {
    onError?.(err);
    return false;
  }
}

export function submitCloseEntity(params: {
  entity: StreamEntity;
  reason: string;
  onCloseTask: SlidingDeskProps["onCloseTask"];
  onBulkCloseTasks: SlidingDeskProps["onBulkCloseTasks"];
  onDecide: SlidingDeskProps["onDecide"];
}): "close_task" | "bulk_close" | "dismiss" | "noop" {
  const { entity, reason, onCloseTask, onBulkCloseTasks, onDecide } = params;
  const trimmed = reason.trim();
  const hasTaskBacking = Boolean(
    entity.taskItem || entity.liveRef?.taskId || entity.inboxItem?.liveRef?.taskId,
  );
  if (!hasTaskBacking) {
    if (entity.inboxItem && (entity.liveRef?.letterId || entity.inboxItem.liveRef?.letterId)) {
      void onDecide([entity.inboxItem], "returned", trimmed || "Отклонено с рабочего стола");
      return "dismiss";
    }
    return "noop";
  }
  if (entity.inboxItem) {
    void onCloseTask(entity.inboxItem, trimmed || "Закрыто с рабочего стола");
    return "close_task";
  }
  if (entity.taskItem) {
    void onBulkCloseTasks([entity.taskItem.id], trimmed || "Закрыто с рабочего стола");
    return "bulk_close";
  }
  return "noop";
}

type DeskControlOptions = Pick<
  SlidingDeskProps,
     | "entities" | "sheets" | "overlayMode" | "onFocusSheet" | "onExposeChange"
     | "onOpenEntitySheet" | "onStackDiffSheet" | "onStackSpecSheet" | "onCloseSheet"
     | "onDecide" | "onReplyInbox" | "onReplyTask" | "onCloseTask" | "onBulkCloseTasks"
> & Pick<
  DeskDraftsState,
     | "setComposerSheetId" | "remarksByCode" | "setRemarksByCode" | "returnTargetCode"
     | "setReturnTargetCode" | "returnReason" | "setReturnReason" | "closeTargetCode"
     | "setCloseTargetCode" | "closeReason" | "setCloseReason"
> & Pick<DeskPointerState, "unfoldSheet"> & Pick<
  DeskThreadState,
     | "focusedSheet" | "focusedEntity" | "openComposerFor" | "requestApprove"
>;

type DeskShortcutOptions = Pick<
  DeskControlOptions,
  | "entities" | "focusedEntity" | "focusedSheet" | "sheets" | "overlayMode"
  | "onFocusSheet" | "onExposeChange" | "onOpenEntitySheet" | "onCloseSheet"
  | "onStackDiffSheet" | "onStackSpecSheet" | "unfoldSheet" | "openComposerFor"
  | "requestApprove" | "setReturnTargetCode"
> & { overlayOpen: boolean };

// Dialogs and overlays take precedence over desk keyboard shortcuts.
export function listenDeskShortcuts({
  entities,
  focusedEntity,
  focusedSheet,
  sheets,
  overlayMode,
  onFocusSheet,
  onExposeChange,
  onOpenEntitySheet,
  onCloseSheet,
  onStackDiffSheet,
  onStackSpecSheet,
  unfoldSheet,
  openComposerFor,
  requestApprove,
  setReturnTargetCode,
  overlayOpen,
}: DeskShortcutOptions) {
  const onKeyDown = (e: KeyboardEvent) => {
    if (document.querySelector('[data-slot="dialog-content"]')) return;
    const target = e.target as HTMLElement | null;
    const inField =
      target?.tagName === "INPUT" ||
      target?.tagName === "TEXTAREA" ||
      target?.tagName === "SELECT" ||
      target?.isContentEditable;
    if (inField || e.metaKey || e.ctrlKey || e.altKey) return;

    const key = normalizeShortcutKey(e);
    // When any blurred overlay is open, block all desk actions except 1-9 jump inside Exposé
    if (overlayOpen) {
      if (overlayMode === "expose" && /^[1-9]$/.test(key)) {
        const idx = Number(key) - 1;
        if (idx >= 0 && idx < sheets.length) {
          e.preventDefault();
          onExposeChange(false);
          onFocusSheet(sheets[idx].id);
        }
      }
      return;
    }
    if (/^[1-9]$/.test(key)) {
      const idx = Number(key) - 1;
      if (idx >= 0 && idx < sheets.length) {
        e.preventDefault();
        onExposeChange(false);
        onFocusSheet(sheets[idx].id);
      }
      return;
    }
    if (key === "j" && entities.length > 0) {
      e.preventDefault();
      const idx = focusedEntity ? entities.findIndex((x) => x.code === focusedEntity.code) : -1;
      const next = entities[Math.min(entities.length - 1, idx + 1)];
      if (next) onOpenEntitySheet(next.code);
    } else if (key === "k" && entities.length > 0) {
      e.preventDefault();
      const idx = focusedEntity ? entities.findIndex((x) => x.code === focusedEntity.code) : 1;
      const prev = entities[Math.max(0, idx - 1)];
      if (prev) onOpenEntitySheet(prev.code);
    } else if (key === "[" && focusedSheet && sheets.length > 1) {
      e.preventDefault();
      const curIdx = sheets.findIndex((s) => s.id === focusedSheet.id);
      if (curIdx > 0) onFocusSheet(sheets[curIdx - 1].id);
    } else if (key === "]" && focusedSheet && sheets.length > 1) {
      e.preventDefault();
      const curIdx = sheets.findIndex((s) => s.id === focusedSheet.id);
      if (curIdx >= 0 && curIdx < sheets.length - 1) onFocusSheet(sheets[curIdx + 1].id);
    } else if (key === "w" && focusedSheet && sheets.length > 1) {
      e.preventDefault();
      onCloseSheet(focusedSheet.id);
    } else if (key === "d" && focusedEntity?.hasDiff) {
      e.preventDefault();
      onStackDiffSheet(focusedEntity.code);
    } else if (
      key === "p" &&
      focusedEntity &&
      (focusedEntity.openspecFiles.length > 0 || focusedEntity.parts.length > 0)
    ) {
      e.preventDefault();
      onStackSpecSheet(focusedEntity.code);
    } else if (key === "e" && focusedSheet && focusedEntity && focusedEntity.kind !== "group") {
      e.preventDefault();
      unfoldSheet(focusedSheet.id);
      openComposerFor(focusedSheet.id);
    } else if (key === "a" && canUseStandardDecisionFooter(focusedEntity)) {
      e.preventDefault();
      requestApprove(focusedEntity!);
    } else if (key === "r" && canUseStandardDecisionFooter(focusedEntity)) {
      e.preventDefault();
      setReturnTargetCode(focusedEntity!.code);
    }
  };
  window.addEventListener("keydown", onKeyDown);
  return () => window.removeEventListener("keydown", onKeyDown);
}

function useDeskKeyboardShortcuts(options: DeskShortcutOptions) {
  const {
    entities, focusedEntity, focusedSheet, sheets, overlayOpen, overlayMode,
    onFocusSheet, onExposeChange, onOpenEntitySheet, onCloseSheet, onStackDiffSheet,
    onStackSpecSheet, unfoldSheet, openComposerFor, requestApprove, setReturnTargetCode,
  } = options;
  React.useEffect(() => listenDeskShortcuts({
    entities, focusedEntity, focusedSheet, sheets, overlayOpen, overlayMode,
    onFocusSheet, onExposeChange, onOpenEntitySheet, onCloseSheet, onStackDiffSheet,
    onStackSpecSheet, unfoldSheet, openComposerFor, requestApprove, setReturnTargetCode,
  }), [
    entities,
    focusedEntity,
    focusedSheet,
    sheets,
    overlayOpen,
    overlayMode,
    onFocusSheet,
    onExposeChange,
    onOpenEntitySheet,
    onCloseSheet,
    onStackDiffSheet,
    onStackSpecSheet,
    unfoldSheet, openComposerFor,
    requestApprove,
    setReturnTargetCode,
  ]);
}

export function useDeskControls(options: DeskControlOptions) {
  const {
    entities, overlayMode, onDecide, onReplyInbox, onReplyTask, onCloseTask, onBulkCloseTasks,
    setComposerSheetId, remarksByCode, setRemarksByCode, returnTargetCode, setReturnTargetCode,
    returnReason, setReturnReason, closeTargetCode, setCloseTargetCode, closeReason, setCloseReason,
  } = options;
  const overlayOpen = overlayMode !== null;
  useDeskKeyboardShortcuts({ ...options, overlayOpen });

  const returnEntity = React.useMemo(
    () => (returnTargetCode ? entities.find((e) => e.code === returnTargetCode) : undefined),
    [returnTargetCode, entities],
  );
  const returnRemarks = returnEntity ? remarksByCode[returnEntity.code] ?? [] : [];
  const closeEntity = React.useMemo(
    () => (closeTargetCode ? entities.find((e) => e.code === closeTargetCode) : undefined),
    [closeTargetCode, entities],
  );

  const streamStats = React.useMemo(() => {
    let waiting = 0;
    let external = 0;
    let active = 0;
    let archived = 0;
    for (const e of entities) {
      const isExt = e.origin === "external_human" || e.origin === "external_ai";
      const isClosedOrDone =
        Boolean(e.closedStatus) ||
        e.state === "evidence_complete" ||
        e.state === "done" ||
        e.state === "approved";
      if (isExt && !isClosedOrDone) {
        external += 1;
      } else if (e.isPending) {
        waiting += 1;
      } else if (isClosedOrDone) {
        archived += 1;
      } else if (e.kind === "group") {
        const prog = computeEntityProgress(e, entities);
        if (prog && prog.total > 0 && prog.done >= prog.total) archived += 1;
        else active += 1;
      } else {
        active += 1;
      }
    }
    return { waiting, external, active, archived };
  }, [entities]);

  const returningRef = React.useRef(false);
  const handleReturnSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!returnEntity || returningRef.current) return;
    returningRef.current = true;
    try {
      await submitReturnWithRemarks({
        entity: returnEntity,
        remarks: returnRemarks,
        reason: returnReason,
        onDecide,
        onSuccess: () => {
          setRemarksByCode((prev) => ({ ...prev, [returnEntity.code]: [] }));
          setReturnReason("");
          setReturnTargetCode(null);
        },
        onError: (err) => {
          toast.error(
            isProposal(returnEntity)
              ? "Не удалось отклонить предложение"
              : "Не удалось вернуть на доработку",
            {
              description: err instanceof Error ? err.message : String(err),
            },
          );
        },
      });
    } finally {
      returningRef.current = false;
    }
  };

  const handleCloseSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!closeEntity) return;
    submitCloseEntity({
      entity: closeEntity,
      reason: closeReason,
      onCloseTask,
      onBulkCloseTasks,
      onDecide,
    });
    setCloseReason("");
    setCloseTargetCode(null);
  };

  const handleSendReplyFor = (entity: StreamEntity, text: string, targetId?: number) => {
    if (entity.inboxItem) onReplyInbox(entity.inboxItem, text, targetId);
    else if (entity.taskItem) onReplyTask(entity.taskItem, text, targetId);
    setComposerSheetId(null);
  };

  return {
    overlayOpen,
    returnEntity,
    returnRemarks,
    closeEntity,
    streamStats,
    handleReturnSubmit,
    handleCloseSubmit,
    handleSendReplyFor,
  };
}

export type DeskControlsState = ReturnType<typeof useDeskControls>;

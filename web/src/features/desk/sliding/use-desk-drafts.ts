import { decisionKey } from "@/features/task-timeline/decision";
import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { DiffFocusTarget, UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { loadReplyDrafts } from "@/lib/ergonomics";
import { type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";

type StoredRemarksMap = Record<string, UnifiedRemark[]>;

function loadStoredRemarks(projectKey: string): StoredRemarksMap {
  try {
    const raw = localStorage.getItem(`vrn-next-ui-remarks-v1:${projectKey}`);
    return raw ? (JSON.parse(raw) as StoredRemarksMap) : {};
  } catch {
    return {};
  }
}

function partitionStoredRemarks(
  storedRemarks: StoredRemarksMap,
  versions: Map<string, string>,
) {
  const current: StoredRemarksMap = {};
  const previous: StoredRemarksMap = {};
  for (const [key, list] of Object.entries(storedRemarks)) {
    if (!Array.isArray(list) || !list.length) continue;
    const code = key.split("@")[0];
    if (versions.get(code) === key) current[code] = list;
    else (previous[code] ??= []).push(...list);
  }
  return { remarksByCode: current, previousByCode: previous };
}

function applyStoredRemarksUpdate(
  prev: StoredRemarksMap,
  versions: Map<string, string>,
  update: (prev: StoredRemarksMap) => StoredRemarksMap,
): StoredRemarksMap {
  const current: StoredRemarksMap = {};
  for (const [key, list] of Object.entries(prev)) {
    const code = key.split("@")[0];
    if (versions.get(code) === key) current[code] = list;
  }
  const next = { ...prev };
  for (const [code, list] of Object.entries(update(current))) {
    if (current[code] === list) continue;
    const key = versions.get(code) ?? code;
    if (list.length) next[key] = list;
    else delete next[key];
  }
  return next;
}

export function useDeskDrafts({
  projectKey, entities,
}: Pick<SlidingDeskProps, "projectKey" | "entities">) {
  const queryClient = useQueryClient();
  const [composerSheetId, setComposerSheetId] = React.useState<string | null>(null);
  const [remarksSheetId, setRemarksSheetId] = React.useState<string | null>(null);
  const [approveConfirmTarget, setApproveConfirmTarget] = React.useState<{
    entity: StreamEntity;
    reasons: string[];
  } | null>(null);
  const [replyTargetId, setReplyTargetId] = React.useState<number | null>(null);
  const [replyDrafts, setReplyDrafts] = React.useState<Record<string, string>>(() =>
    loadReplyDrafts(`desk-${projectKey}`),
  );
  const [storedRemarks, setStoredRemarks] = React.useState<StoredRemarksMap>(() =>
    loadStoredRemarks(projectKey),
  );
  React.useEffect(() => {
    try {
      localStorage.setItem(`vrn-next-ui-remarks-v1:${projectKey}`, JSON.stringify(storedRemarks));
    } catch {}
  }, [storedRemarks, projectKey]);

  // Keep the original localStorage entries readable without attaching old notes
  // to a new review. The same key is used by the task, plan and diff sheets.
  const versions = React.useMemo(
    () => new Map(entities.map(e => [e.code, decisionKey(e)])),
    [entities],
  );
  const { remarksByCode, previousByCode } = React.useMemo(
    () => partitionStoredRemarks(storedRemarks, versions),
    [storedRemarks, versions],
  );

  const setRemarksByCode = React.useCallback(
    (update: (prev: StoredRemarksMap) => StoredRemarksMap) => {
      setStoredRemarks((prev) => applyStoredRemarksUpdate(prev, versions, update));
    },
    [versions],
  );
  const remarkCounts = React.useMemo(() => {
    const out: Record<string, number> = {};
    for (const [code, list] of Object.entries(remarksByCode)) {
      if (list.length > 0) out[code] = list.length;
    }
    return out;
  }, [remarksByCode]);
  const [target, setTarget] = React.useState<{code: string; key: string} | null>(null);
  const returnTargetCode = target && versions.get(target.code) === target.key ? target.code : null;
  const [reasons, setReasons] = React.useState<Record<string, string>>({});
  const setReturnTargetCode = React.useCallback((code: string | null, prefillReason?: string) => {
    if (!code) {
      setTarget(null);
      return;
    }
    const key = versions.get(code) ?? code;
    setTarget({ code, key });
    if (prefillReason && prefillReason.trim()) {
      setReasons((prev) => ({
        ...prev,
        [key]: prev[key]?.trim() ? prev[key] : prefillReason.trim(),
      }));
    }
  }, [versions]);
  const returnReason = target ? reasons[target.key] ?? "" : "";
  const setReturnReason = (reason: string) => {
    if (target) setReasons(prev => ({ ...prev, [target.key]: reason }));
  };
  const [closeTargetCode, setCloseTargetCode] = React.useState<string | null>(null);
  const [closeReason, setCloseReason] = React.useState("");
  const [diffFocusByCode, setDiffFocusByCode] = React.useState<
    Record<string, DiffFocusTarget & { seq: number }>
  >({});
  const [cleanupVersions, setCleanupVersions] = React.useState<Record<string, string | undefined>>({});
  const setCleanupWorktreeByCode = React.useCallback((code: string, checked: boolean) => {
    const version = checked ? versions.get(code) : undefined;
    setCleanupVersions((prev) => ({ ...prev, [code]: version }));
  }, [versions]);
  const isCleanupWorktree = React.useCallback(
    (code: string) => Boolean(cleanupVersions[code]) && cleanupVersions[code] === versions.get(code),
    [cleanupVersions, versions],
  );

  return {
    queryClient,
    composerSheetId,
    setComposerSheetId,
    remarksSheetId,
    setRemarksSheetId,
    approveConfirmTarget,
    setApproveConfirmTarget,
    replyTargetId,
    setReplyTargetId,
    replyDrafts,
    setReplyDrafts,
    remarksByCode,
    previousByCode,
    setRemarksByCode,
    remarkCounts,
    returnTargetCode,
    setReturnTargetCode,
    returnReason,
    setReturnReason,
    closeTargetCode,
    setCloseTargetCode,
    closeReason,
    setCloseReason,
    diffFocusByCode,
    setDiffFocusByCode,
    setCleanupWorktreeByCode,
    isCleanupWorktree,
  };
}

export type DeskDraftsState = ReturnType<typeof useDeskDrafts>;

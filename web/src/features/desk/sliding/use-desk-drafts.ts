import { decisionKey } from "@/features/task-timeline/decision";
import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { resolveCurrentActorSender, useCurrentUserSnapshot } from "@/api/desk/capabilities";
import type { DiffFocusTarget, UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { loadReplyDrafts, saveReplyDrafts } from "@/lib/ergonomics";
import { type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";

type StoredRemarksMap = Record<string, UnifiedRemark[]>;
type StoredReplyTargetsMap = Record<string, number>;

const REPLY_TARGET_KEY_PREFIX = "vrn-next-ui-reply-targets:";

export function replyDraftScopeKey(sheetId: string | null): string | null {
  if (!sheetId) return null;
  const match = /^(?:entity|diff|spec):(.+)$/.exec(sheetId);
  return match ? match[1] : sheetId;
}

function loadStoredReplyTargets(project: string): StoredReplyTargetsMap {
  try {
    const raw = sessionStorage.getItem(
      REPLY_TARGET_KEY_PREFIX + (project || "default"),
    );
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object") return {};
    const out: StoredReplyTargetsMap = {};
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof v === "number" && Number.isFinite(v)) {
        out[k] = v;
      }
    }
    return out;
  } catch {
    return {};
  }
}

function saveStoredReplyTargets(
  project: string,
  targets: Record<string, number | null>,
) {
  try {
    const clean: StoredReplyTargetsMap = {};
    for (const [k, v] of Object.entries(targets)) {
      if (typeof v === "number" && Number.isFinite(v)) {
        clean[k] = v;
      }
    }
    const key = REPLY_TARGET_KEY_PREFIX + (project || "default");
    if (Object.keys(clean).length === 0) {
      sessionStorage.removeItem(key);
    } else {
      sessionStorage.setItem(key, JSON.stringify(clean));
    }
  } catch {
    // Ignore storage restrictions
  }
}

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

type PendingReplyTarget = {
  fromCode: string | null;
  prevTarget: number | null;
  nextTarget: number | null;
};

function useScopedReplyTargets(projectKey: string) {
  const [composerSheetId, setComposerSheetIdRaw] = React.useState<string | null>(null);
  const composerSheetIdRef = React.useRef<string | null>(null);
  const [replyTargetsByCode, setReplyTargetsByCode] = React.useState<
    Record<string, number | null>
  >(() => loadStoredReplyTargets(`desk-${projectKey}`));
  const replyTargetsRef = React.useRef(replyTargetsByCode);
  const pendingRef = React.useRef<PendingReplyTarget | null>(null);

  const updateReplyTargets = React.useCallback(
    (updater: (prev: Record<string, number | null>) => Record<string, number | null>) => {
      const next = updater(replyTargetsRef.current);
      if (next === replyTargetsRef.current) return;
      replyTargetsRef.current = next;
      saveStoredReplyTargets(`desk-${projectKey}`, next);
      setReplyTargetsByCode(next);
    },
    [projectKey],
  );

  const setReplyTargetFor = React.useCallback(
    (code: string, targetId: number | null) => {
      if (!code) return;
      updateReplyTargets((prev) =>
        (prev[code] ?? null) === targetId ? prev : { ...prev, [code]: targetId },
      );
    },
    [updateReplyTargets],
  );

  const setReplyTargetId: React.Dispatch<React.SetStateAction<number | null>> =
    React.useCallback(
      (action) => {
        const curCode = replyDraftScopeKey(composerSheetIdRef.current);
        const currentTarget = curCode ? (replyTargetsRef.current[curCode] ?? null) : null;
        const nextTarget = typeof action === "function" ? action(currentTarget) : action;

        if (!pendingRef.current) {
          pendingRef.current = { fromCode: curCode, prevTarget: currentTarget, nextTarget };
          if (curCode !== null) {
            queueMicrotask(() => {
              pendingRef.current = null;
            });
          }
        } else {
          pendingRef.current = { ...pendingRef.current, nextTarget };
        }

        if (curCode !== null) {
          setReplyTargetFor(curCode, nextTarget);
        }
      },
      [setReplyTargetFor],
    );

  const setComposerSheetId: React.Dispatch<React.SetStateAction<string | null>> =
    React.useCallback(
      (action) => {
        const nextSheet =
          typeof action === "function" ? action(composerSheetIdRef.current) : action;
        composerSheetIdRef.current = nextSheet;
        setComposerSheetIdRaw(nextSheet);

        const nextCode = replyDraftScopeKey(nextSheet);
        const pending = pendingRef.current;
        pendingRef.current = null;
        if (!pending || nextCode === null) return;

        updateReplyTargets((prev) => {
          const next = { ...prev };
          if (pending.fromCode !== null && pending.fromCode !== nextCode) {
            next[pending.fromCode] = pending.prevTarget;
          }
          next[nextCode] = pending.nextTarget;
          return next;
        });
      },
      [updateReplyTargets],
    );

  const clearReplyTargetsFor = React.useCallback(
    (codes: string[]) => {
      updateReplyTargets((prev) => {
        let changed = false;
        const next = { ...prev };
        for (const code of codes) {
          if (next[code] != null) {
            next[code] = null;
            changed = true;
          }
        }
        return changed ? next : prev;
      });
    },
    [updateReplyTargets],
  );

  const activeCode = replyDraftScopeKey(composerSheetId);
  const replyTargetId = activeCode ? (replyTargetsByCode[activeCode] ?? null) : null;

  return {
    composerSheetId,
    setComposerSheetId,
    replyTargetId,
    setReplyTargetId,
    replyTargetsByCode,
    setReplyTargetFor,
    clearReplyTargetsFor,
  };
}

function collectArrivedBodies(
  entities: StreamEntity[],
  prevMap: Map<string, Set<number>>,
  currentActorSender?: string,
): Map<string, Set<string>> {
  const arrived = new Map<string, Set<string>>();
  for (const entity of entities) {
    const prevIds = prevMap.get(entity.code);
    const nextIds = new Set<number>();
    for (const letter of entity.letters) {
      nextIds.add(letter.id);
      const body = letter.body.trim();
      if (
        !prevIds ||
        prevIds.has(letter.id) ||
        !body ||
        !isOwnArrivedLetter(letter, currentActorSender)
      ) {
        continue;
      }
      let set = arrived.get(entity.code);
      if (!set) {
        set = new Set();
        arrived.set(entity.code, set);
      }
      set.add(body);
    }
    prevMap.set(entity.code, nextIds);
  }
  return arrived;
}

function isOwnArrivedLetter(
  letter: StreamEntity["letters"][number],
  currentActorSender?: string,
): boolean {
  if (letter.imported) return false;
  if (letter.senderKind && letter.senderKind !== "human") return false;
  const sender = (letter.sender ?? "").trim();
  if (!sender) return false;
  if (sender === "Вы" || sender === "You") return true;
  const actor = (currentActorSender ?? "").trim();
  return Boolean(actor) && sender === actor;
}

function useReconcileSentReplyDrafts(
  entities: StreamEntity[],
  projectKey: string,
  replyDrafts: Record<string, string>,
  setReplyDrafts: React.Dispatch<React.SetStateAction<Record<string, string>>>,
  clearReplyTargetsFor: (codes: string[]) => void,
  currentActorSender?: string,
) {
  const draftsRef = React.useRef(replyDrafts);
  draftsRef.current = replyDrafts;
  const currentActorSenderRef = React.useRef(currentActorSender);
  currentActorSenderRef.current = currentActorSender;
  const prevLetterIdsRef = React.useRef<Map<string, Set<number>>>(new Map());
  const prevProjectKeyRef = React.useRef(projectKey);

  // Clear a saved draft only after a genuinely new own letter with the same text arrives.
  React.useEffect(() => {
    if (prevProjectKeyRef.current !== projectKey) {
      prevProjectKeyRef.current = projectKey;
      prevLetterIdsRef.current.clear();
    }
    const arrivedByCode = collectArrivedBodies(
      entities,
      prevLetterIdsRef.current,
      currentActorSenderRef.current,
    );
    if (arrivedByCode.size === 0) return;

    const matchedCodes = [...arrivedByCode.entries()]
      .filter(([code, bodies]) => {
        const draft = draftsRef.current[code];
        return Boolean(draft && bodies.has(draft.trim()));
      })
      .map(([code]) => code);
    if (matchedCodes.length === 0) return;

    setReplyDrafts((prev) => {
      let changed = false;
      const next = { ...prev };
      for (const code of matchedCodes) {
        const bodies = arrivedByCode.get(code);
        if (prev[code] && bodies?.has(prev[code].trim())) {
          next[code] = "";
          changed = true;
        }
      }
      if (!changed) return prev;
      saveReplyDrafts(`desk-${projectKey}`, next);
      return next;
    });
    clearReplyTargetsFor(matchedCodes);
  }, [entities, projectKey, setReplyDrafts, clearReplyTargetsFor]);
}

function useCleanupWorktreeOptOut(versions: Map<string, string>) {
  const [optOutVersions, setOptOutVersions] = React.useState<
    Record<string, string | undefined>
  >({});
  const setCleanupWorktreeByCode = React.useCallback(
    (code: string, checked: boolean) => {
      const version = checked ? undefined : versions.get(code);
      setOptOutVersions((prev) => ({ ...prev, [code]: version }));
    },
    [versions],
  );
  const isCleanupWorktree = React.useCallback(
    (code: string) =>
      !(Boolean(optOutVersions[code]) && optOutVersions[code] === versions.get(code)),
    [optOutVersions, versions],
  );
  return { setCleanupWorktreeByCode, isCleanupWorktree };
}

export function useDeskDrafts({
  projectKey, entities,
}: Pick<SlidingDeskProps, "projectKey" | "entities">) {
  const queryClient = useQueryClient();
  const currentUser = useCurrentUserSnapshot();
  const currentActorSender = currentUser ? resolveCurrentActorSender() : resolveCurrentActorSender();
  const { clearReplyTargetsFor, ...scopedTargets } = useScopedReplyTargets(projectKey);
  const [remarksSheetId, setRemarksSheetId] = React.useState<string | null>(null);
  const [approveConfirmTarget, setApproveConfirmTarget] = React.useState<{
    entity: StreamEntity;
    reasons: string[];
  } | null>(null);
  const [replyDrafts, setReplyDrafts] = React.useState<Record<string, string>>(() =>
    loadReplyDrafts(`desk-${projectKey}`),
  );
  useReconcileSentReplyDrafts(
    entities,
    projectKey,
    replyDrafts,
    setReplyDrafts,
    clearReplyTargetsFor,
    currentActorSender,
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
  const { setCleanupWorktreeByCode, isCleanupWorktree } =
    useCleanupWorktreeOptOut(versions);

  return {
    queryClient,
    ...scopedTargets,
    remarksSheetId,
    setRemarksSheetId,
    approveConfirmTarget,
    setApproveConfirmTarget,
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

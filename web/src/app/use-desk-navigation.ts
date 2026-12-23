import * as React from "react";
import { deskFileKey } from "@/lib/nav-graph";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import {
  OPEN_AGENT_CHAT_EVENT,
  OPEN_COORDINATOR_EVENT,
  OPEN_COORDINATOR_TAB_EVENT,
  type CoordinatorOpenTab,
} from "@/features/coordinator/coordinator-events";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import {
  findKnowledgeDoc,
  normalizeKnowledgeDocQuery,
  type DeskSheet,
} from "@/features/desk/sliding-desk";
import type { DeskNavigator } from "@/lib/nav-graph";
import type { GraphNode } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import {
  isCoordinatorOpenParam,
  parseDeepLinkOpenParam,
  parseHashDeepLink,
  resolveHashDeepLinkEntity,
} from "./deep-links";
import {
  buildPersistedTrailSheets,
  computeClosedSheetState,
  computeOpenedStreamState,
  inferTrailRootKey,
  withStreamPosition,
} from "./desk-trail-helpers";
import {
  filterValidTrailSheets,
  savePersistedTrails,
  sheetTrailRootKey,
  type SavedTrail,
} from "./trail-storage";
import { useDeskTrail, type DeskTrailOptions } from "./use-desk-trail";

function resolveCanonicalDocQuery(docs: KnowledgeDoc[], docQuery: string): string {
  const normalized = normalizeKnowledgeDocQuery(docQuery) || docQuery;
  return findKnowledgeDoc(docs, normalized)?.code ?? normalized;
}

export function computeInsertedSheetState(
  prev: DeskSheet[],
  evicted: DeskSheet[],
  nextSheet: DeskSheet,
  anchorId: string,
): {
  sheets: DeskSheet[];
  evicted: DeskSheet[];
  changedEvicted: boolean;
  existing: boolean;
} {
  const filteredEvicted = evicted.filter((s) => s.id !== nextSheet.id);
  const changedEvicted = filteredEvicted.length !== evicted.length;
  const existingIdx = prev.findIndex((s) => s.id === nextSheet.id);
  if (existingIdx >= 0) {
    const sheets =
      nextSheet.kind === "knowledge"
        ? prev.map((s) => (s.id === nextSheet.id ? nextSheet : s))
        : prev;
    return { sheets, evicted: filteredEvicted, changedEvicted, existing: true };
  }

  const anchorIdx = prev.findIndex((s) => s.id === anchorId);
  const insertAt = anchorIdx >= 0 ? anchorIdx + 1 : prev.length;
  const sheetWithOrigin: DeskSheet =
    nextSheet.fromSheetId || anchorIdx < 0
      ? nextSheet
      : { ...nextSheet, fromSheetId: anchorId };
  const inserted = [...prev.slice(0, insertAt), sheetWithOrigin, ...prev.slice(insertAt)];

  if (inserted.length <= 6) {
    return { sheets: inserted, evicted: filteredEvicted, changedEvicted, existing: false };
  }
  const victimIdx = insertAt <= 1 ? inserted.length - 1 : 1;
  const newlyEvicted = inserted[victimIdx] ?? null;
  const finalSheets = inserted.filter((_, idx) => idx !== victimIdx);
  const nextEvicted = newlyEvicted
    ? [...filteredEvicted.filter((s) => s.id !== newlyEvicted.id).slice(-5), newlyEvicted]
    : filteredEvicted;
  return { sheets: finalSheets, evicted: nextEvicted, changedEvicted: true, existing: false };
}

function computeRestoredEvictedState(
  curSheets: DeskSheet[],
  prevEvicted: DeskSheet[],
): { sheets: DeskSheet[]; evicted: DeskSheet[]; restoredId: string } | null {
  if (prevEvicted.length === 0) return null;
  const restored = prevEvicted[prevEvicted.length - 1];
  let nextEvicted = prevEvicted.slice(0, -1);
  let nextSheets = curSheets;

  if (!curSheets.some((s) => s.id === restored.id)) {
    const insertPos = curSheets.length > 0 ? 1 : 0;
    const inserted = [...curSheets.slice(0, insertPos), restored, ...curSheets.slice(insertPos)];
    if (inserted.length > 6) {
      const displaced = inserted[inserted.length - 1];
      nextSheets = inserted.slice(0, 6);
      if (displaced) {
        nextEvicted = [...nextEvicted.filter((s) => s.id !== displaced.id).slice(-5), displaced];
      }
    } else {
      nextSheets = inserted;
    }
  }
  return { sheets: nextSheets, evicted: nextEvicted, restoredId: restored.id };
}

export function computePrimaryEntitySwitch(params: {
  code: string;
  currentSheets: DeskSheet[];
  currentRoot: string | null;
  focusedId: string;
  trails: Record<string, SavedTrail>;
  entities: StreamEntity[];
  currentRev: number;
  nowMs: number;
}): {
  nextTrails: Record<string, SavedTrail>;
  nextSheets: DeskSheet[];
  targetFocus: string;
} {
  const { code, currentSheets, currentRoot, focusedId, trails, entities, currentRev, nowMs } = params;
  const entityId = `entity:${code}`;
  const outgoing = buildPersistedTrailSheets(currentSheets);
  const { hasStream, trailSheets: outgoingTrail } = outgoing;
  const streamSheet: DeskSheet = { id: "stream:root", kind: "stream" };
  const nextTrails: Record<string, SavedTrail> = { ...trails };

  if (currentRoot && outgoingTrail.length > 0) {
    const streamFocused = focusedId === "stream:root" && hasStream;
    const outFocus =
      streamFocused || (focusedId && outgoingTrail.some((s) => s.id === focusedId))
        ? focusedId
        : outgoingTrail[0].id;
    nextTrails[currentRoot] = {
      sheets: outgoing.persistedSheets,
      focusedId: outFocus,
      updatedAt: nowMs,
      lastSeenRev: currentRev,
      hasStream,
    };
  }

  const savedTarget = nextTrails[code];
  const validSaved = savedTarget ? filterValidTrailSheets(savedTarget.sheets, entities) : [];
  const targetEntitySheet: DeskSheet = { id: entityId, kind: "entity", code };
  const includeStream = savedTarget?.hasStream !== undefined ? savedTarget.hasStream : hasStream;
  const maxNonStreamSheets = includeStream ? 5 : 6;
  const targetTrail: DeskSheet[] =
    validSaved.length > 0
      ? validSaved.some((s) => s.id === entityId)
        ? validSaved.slice(0, maxNonStreamSheets)
        : [targetEntitySheet, ...validSaved].slice(0, maxNonStreamSheets)
      : [targetEntitySheet];

  const nextSheets = withStreamPosition(code, targetTrail, savedTarget, streamSheet, includeStream);
  const targetFocus =
    savedTarget?.focusedId && nextSheets.some((s) => s.id === savedTarget.focusedId)
      ? savedTarget.focusedId
      : entityId;

  nextTrails[code] = {
    sheets: buildPersistedTrailSheets(nextSheets).persistedSheets,
    focusedId: targetFocus,
    updatedAt: nowMs,
    lastSeenRev: currentRev,
    hasStream: includeStream,
  };
  return { nextTrails, nextSheets, targetFocus };
}

function useNavigationWindowEvents(opts: {
  knowledgeDocsRef: React.MutableRefObject<KnowledgeDoc[]>;
  sheetsRef: React.MutableRefObject<DeskSheet[]>;
  setActiveOverlay: DeskTrailOptions["setActiveOverlay"];
  persistOverlaySpace: (overlay: DeskOverlayMode) => void;
  persistCoordinatorTab: (tab: string) => void;
  focusAndUnfold: (id: string) => void;
  openPrimaryEntity: (code: string) => void;
  openCoordinatorOverlay: (tab?: CoordinatorOpenTab) => void;
  openChatOverlay: () => void;
  insertSheetAfter: (sheet: DeskSheet, afterId?: string) => void;
  applyHashDeepLink: (hash: string) => boolean;
}) {
  const {
    knowledgeDocsRef, sheetsRef, setActiveOverlay, persistOverlaySpace, persistCoordinatorTab,
    focusAndUnfold, openPrimaryEntity, openCoordinatorOverlay, openChatOverlay, insertSheetAfter, applyHashDeepLink,
  } = opts;

  React.useEffect(() => {
    if (typeof window === "undefined") return;
    const onHashChange = () => {
      applyHashDeepLink(window.location.hash);
    };
    const onOpenCoordinator = (ev: Event) => {
      const detail = (ev as CustomEvent<CoordinatorOpenTab | undefined>).detail;
      openCoordinatorOverlay(detail === "dispatches" || detail === "runners" ? detail : undefined);
    };
    const onOpenChat = () => {
      openChatOverlay();
    };
    const onCoordinatorTab = (ev: Event) => {
      const detail = (ev as CustomEvent<string | undefined>).detail;
      if (typeof detail === "string" && detail.trim()) {
        persistCoordinatorTab(detail);
      }
    };
    const onPopState = () => {
      if (isCoordinatorOpenParam()) {
        openCoordinatorOverlay();
        return;
      }
      const openSheet = parseDeepLinkOpenParam(knowledgeDocsRef.current);
      if (openSheet) {
        setActiveOverlay(null);
        persistOverlaySpace(null);
        if (sheetsRef.current.some((s) => s.id === openSheet.id)) focusAndUnfold(openSheet.id);
        else if (openSheet.kind === "entity") openPrimaryEntity(openSheet.code);
        else insertSheetAfter(openSheet);
        return;
      }
      applyHashDeepLink(window.location.hash);
    };
    window.addEventListener("hashchange", onHashChange);
    window.addEventListener("popstate", onPopState);
    window.addEventListener(OPEN_COORDINATOR_EVENT, onOpenCoordinator);
    window.addEventListener(OPEN_AGENT_CHAT_EVENT, onOpenChat);
    window.addEventListener(OPEN_COORDINATOR_TAB_EVENT, onCoordinatorTab);
    return () => {
      window.removeEventListener("hashchange", onHashChange);
      window.removeEventListener("popstate", onPopState);
      window.removeEventListener(OPEN_COORDINATOR_EVENT, onOpenCoordinator);
      window.removeEventListener(OPEN_AGENT_CHAT_EVENT, onOpenChat);
      window.removeEventListener(OPEN_COORDINATOR_TAB_EVENT, onCoordinatorTab);
    };
  }, [
    applyHashDeepLink, focusAndUnfold, openPrimaryEntity, openCoordinatorOverlay, openChatOverlay,
    insertSheetAfter, knowledgeDocsRef, sheetsRef, setActiveOverlay,
    persistOverlaySpace, persistCoordinatorTab,
  ]);
}

function useSheetStackActions(params: {
  trail: ReturnType<typeof useDeskTrail>;
  setKitOpen: DeskTrailOptions["setKitOpen"];
  knowledgeDocsRef: React.MutableRefObject<KnowledgeDoc[]>;
}) {
  const { trail, setKitOpen, knowledgeDocsRef } = params;
  const {
    sheetsRef, setSheets, focusedSheetIdRef, setFocusedSheetId, activeTrailRootRef,
    setActiveTrailRoot, evictedMidSheetsRef, setEvictedMidSheets, focusAndUnfold,
  } = trail;

  const insertSheetAfter = React.useCallback((nextSheet: DeskSheet, afterSheetId?: string) => {
    setKitOpen(false);
    const anchorId = afterSheetId ?? focusedSheetIdRef.current;
    const res = computeInsertedSheetState(sheetsRef.current, evictedMidSheetsRef.current, nextSheet, anchorId);
    if (res.changedEvicted) {
      evictedMidSheetsRef.current = res.evicted;
      setEvictedMidSheets(res.evicted);
    }
    if (res.sheets !== sheetsRef.current) {
      sheetsRef.current = res.sheets;
      setSheets(res.sheets);
    }
    if (!activeTrailRootRef.current && res.sheets.length > 0) {
      const inferredRoot = inferTrailRootKey(res.sheets);
      if (inferredRoot) {
        activeTrailRootRef.current = inferredRoot;
        setActiveTrailRoot(inferredRoot);
      }
    }
    focusAndUnfold(nextSheet.id);
  }, [focusAndUnfold, setKitOpen, sheetsRef, setSheets, focusedSheetIdRef, evictedMidSheetsRef, setEvictedMidSheets, activeTrailRootRef, setActiveTrailRoot]);

  const restoreEvictedSheet = React.useCallback(() => {
    const res = computeRestoredEvictedState(sheetsRef.current, evictedMidSheetsRef.current);
    if (!res) return;
    sheetsRef.current = res.sheets;
    evictedMidSheetsRef.current = res.evicted;
    setSheets(res.sheets);
    setEvictedMidSheets(res.evicted);
    focusAndUnfold(res.restoredId);
  }, [focusAndUnfold, sheetsRef, evictedMidSheetsRef, setSheets, setEvictedMidSheets]);

  const stackEntitySheet = React.useCallback((code: string, afterSheetId?: string) => {
    insertSheetAfter({ id: `entity:${code}`, kind: "entity", code }, afterSheetId);
  }, [insertSheetAfter]);
  const stackDiffSheet = React.useCallback((code: string, afterSheetId?: string) => {
    insertSheetAfter({ id: `diff:${code}`, kind: "diff", code }, afterSheetId);
  }, [insertSheetAfter]);
  const stackSpecSheet = React.useCallback((code: string, afterSheetId?: string) => {
    insertSheetAfter({ id: `spec:${code}`, kind: "spec", code }, afterSheetId);
  }, [insertSheetAfter]);
  const stackDocSheet = React.useCallback((docQuery: string, afterSheetId?: string) => {
    const canonical = resolveCanonicalDocQuery(knowledgeDocsRef.current, docQuery);
    insertSheetAfter({ id: `doc:${canonical.toLowerCase()}`, kind: "doc", docQuery: canonical }, afterSheetId);
  }, [insertSheetAfter, knowledgeDocsRef]);
  const stackC4Sheet = React.useCallback((nodeId: string, afterSheetId?: string) => {
    insertSheetAfter({ id: `c4:${nodeId}`, kind: "c4", nodeId }, afterSheetId);
  }, [insertSheetAfter]);

  const closeSheet = React.useCallback((sheetId: string) => {
    const res = computeClosedSheetState(sheetsRef.current, focusedSheetIdRef.current, sheetId);
    if (!res) return;
    sheetsRef.current = res.sheets;
    if (res.focusChanged) focusedSheetIdRef.current = res.nextFocusedId;
    setSheets(res.sheets);
    if (res.focusChanged) focusAndUnfold(res.nextFocusedId);
  }, [focusAndUnfold, sheetsRef, focusedSheetIdRef, setSheets]);

  const focusSheetSilent = React.useCallback((sheetId: string) => {
    focusedSheetIdRef.current = sheetId;
    setFocusedSheetId(sheetId);
  }, [focusedSheetIdRef, setFocusedSheetId]);

  const keepOnlyFocused = React.useCallback(() => {
    evictedMidSheetsRef.current = [];
    setEvictedMidSheets([]);
    const prev = sheetsRef.current;
    const keep = prev.find((s) => s.id === focusedSheetIdRef.current) ?? prev[prev.length - 1];
    if (!keep) return;
    sheetsRef.current = [keep];
    setSheets([keep]);
    const nextRoot = sheetTrailRootKey(keep);
    if (nextRoot) {
      activeTrailRootRef.current = nextRoot;
      setActiveTrailRoot(nextRoot);
    }
  }, [evictedMidSheetsRef, setEvictedMidSheets, sheetsRef, focusedSheetIdRef, setSheets, activeTrailRootRef, setActiveTrailRoot]);

  const reorderSheet = React.useCallback((fromIdx: number, toIdx: number) => {
    const prev = sheetsRef.current;
    if (fromIdx < 0 || toIdx < 0 || fromIdx >= prev.length || toIdx >= prev.length || fromIdx === toIdx) return;
    const next = [...prev];
    const [moved] = next.splice(fromIdx, 1);
    next.splice(toIdx, 0, moved);
    sheetsRef.current = next;
    setSheets(next);
  }, [sheetsRef, setSheets]);

  return {
    insertSheetAfter, restoreEvictedSheet, stackEntitySheet, stackDiffSheet,
    stackSpecSheet, stackDocSheet, stackC4Sheet, closeSheet, focusSheetSilent,
    keepOnlyFocused, reorderSheet,
  };
}

function useSpaceOverlayActions(params: {
  stack: ReturnType<typeof useSheetStackActions>;
  sheetsRef: React.MutableRefObject<DeskSheet[]>;
  entitiesRef: React.MutableRefObject<StreamEntity[]>;
  focusAndUnfold: (id: string) => void;
  openPrimaryEntity: (code: string) => void;
  setActiveOverlay: DeskTrailOptions["setActiveOverlay"];
  setKitOpen: DeskTrailOptions["setKitOpen"];
  persistOverlaySpace: (overlay: DeskOverlayMode) => void;
}) {
  const {
    stack, sheetsRef, entitiesRef, focusAndUnfold, openPrimaryEntity,
    setActiveOverlay, setKitOpen, persistOverlaySpace,
  } = params;

  const handleSelectGraphNode = React.useCallback((node: GraphNode, opts: { shiftKey: boolean }) => {
    const target = node.sheetTarget;
    if (sheetsRef.current.some((s) => s.id === node.sheetId)) focusAndUnfold(node.sheetId);
    else if (target) {
      if (target.kind === "c4") stack.stackC4Sheet(target.nodeId);
      else if (target.kind === "doc") stack.stackDocSheet(target.docQuery);
      else if (target.kind === "entity") stack.stackEntitySheet(target.code);
      else if (target.kind === "diff") stack.stackDiffSheet(target.code);
      else if (target.kind === "spec") stack.stackSpecSheet(target.code);
    }
    if (!opts.shiftKey) {
      setActiveOverlay(null);
      persistOverlaySpace(null);
    }
  }, [focusAndUnfold, stack, sheetsRef, setActiveOverlay, persistOverlaySpace]);

  const openKnowledgeSheet = React.useCallback(
    (mode: "catalog" | "search" | "zones" | "rag" = "catalog", docQuery?: string, afterSheetId?: string) => {
      if (docQuery) {
        setActiveOverlay(null);
        persistOverlaySpace(null);
        const trimmed = docQuery.trim();
        if (trimmed.toLowerCase().startsWith("c4:")) stack.stackC4Sheet(trimmed.slice(3).trim(), afterSheetId);
        else stack.stackDocSheet(trimmed, afterSheetId);
        return;
      }
      setKitOpen(false);
      const next = { kind: "knowledge", tab: mode } as const;
      setActiveOverlay(next);
      persistOverlaySpace(next);
    },
    [stack, setActiveOverlay, setKitOpen, persistOverlaySpace],
  );

  const openTodaySheet = React.useCallback(() => {
    setKitOpen(false);
    const next = { kind: "today" } as const;
    setActiveOverlay(next);
    persistOverlaySpace(next);
  }, [setKitOpen, setActiveOverlay, persistOverlaySpace]);

  const openChatOverlay = React.useCallback(() => {
    setKitOpen(false);
    const next = { kind: "chat" } as const;
    setActiveOverlay(next);
    persistOverlaySpace(next);
  }, [setKitOpen, setActiveOverlay, persistOverlaySpace]);

  const openCoordinatorOverlay = React.useCallback((tab?: CoordinatorOpenTab) => {
    setKitOpen(false);
    const next = { kind: "coordinator", tab } as const;
    setActiveOverlay(next);
    persistOverlaySpace(next);
  }, [setKitOpen, setActiveOverlay, persistOverlaySpace]);

  const applyHashDeepLink = React.useCallback((hash: string): boolean => {
    const target = parseHashDeepLink(hash);
    if (!target) return false;
    if (target.kind === "day") { openTodaySheet(); return true; }
    if (target.kind === "chat") { openChatOverlay(); return true; }
    if (target.kind === "coordinator") { openCoordinatorOverlay(target.tab); return true; }
    const matched = resolveHashDeepLinkEntity(target, entitiesRef.current);
    const code = matched?.code ?? (target.kind === "task" ? target.code : null);
    if (!code) return false;
    setActiveOverlay(null);
    openPrimaryEntity(code);
    return true;
  }, [openPrimaryEntity, openCoordinatorOverlay, openChatOverlay, openTodaySheet, setActiveOverlay, entitiesRef]);

  return {
    handleSelectGraphNode, openKnowledgeSheet, openTodaySheet, openChatOverlay,
    openCoordinatorOverlay, applyHashDeepLink,
  };
}

export function useDeskNavigation(options: DeskTrailOptions) {
  const { dataMode, entities, docs, setActiveOverlay, setKitOpen } = options;
  const trail = useDeskTrail(options);
  const {
    normalizedProjectKey, activeTrailRoot, activeTrailRootRef, setActiveTrailRoot,
    trailsByRootRef, setTrailsByRoot, sheets, sheetsRef, setSheets, focusedSheetId,
    focusedSheetIdRef, evictedMidSheets, evictedMidSheetsRef, setEvictedMidSheets,
    focusSeq, focusAndUnfold, deskRevRef, savedTrailCounts, hasUpdates, markActiveTrailSeen,
    persistedSpace, coordinatorTab, persistedStreamFilters, persistedChiefChatDraft,
    persistOverlaySpace, persistCoordinatorTab, persistStreamFilters, persistChiefChatDraft,
  } = trail;

  const knowledgeDocsRef = React.useRef<KnowledgeDoc[]>(docs);
  knowledgeDocsRef.current = docs;
  const entitiesRef = React.useRef<StreamEntity[]>(entities);
  entitiesRef.current = entities;

  const stack = useSheetStackActions({ trail, setKitOpen, knowledgeDocsRef });

  const openStreamSheet = React.useCallback(() => {
    setKitOpen(false);
    persistOverlaySpace(null);
    const id = "stream:root";
    const res = computeOpenedStreamState(sheetsRef.current, evictedMidSheetsRef.current);
    if (res.changedEvicted) {
      evictedMidSheetsRef.current = res.evicted;
      setEvictedMidSheets(res.evicted);
    }
    if (res.changedSheets) {
      sheetsRef.current = res.sheets;
      setSheets(res.sheets);
    }
    focusAndUnfold(id);
  }, [focusAndUnfold, setKitOpen, persistOverlaySpace, sheetsRef, setSheets, evictedMidSheetsRef, setEvictedMidSheets]);

  const openPrimaryEntity = React.useCallback((code: string) => {
    setKitOpen(false);
    persistOverlaySpace(null);
    const entityId = `entity:${code}`;
    const currentSheets = sheetsRef.current;
    const currentRoot = activeTrailRootRef.current;
    const streamSheet: DeskSheet = { id: "stream:root", kind: "stream" };

    if (currentRoot === code) {
      if (!currentSheets.some((s) => s.id === entityId)) {
        const entitySheet: DeskSheet = { id: entityId, kind: "entity", code };
        const streamIdx = currentSheets.findIndex((s) => s.kind === "stream");
        const withoutStream = currentSheets.filter((s) => s.kind !== "stream");
        const next =
          streamIdx === 0
            ? [streamSheet, entitySheet, ...withoutStream].slice(0, 6)
            : [entitySheet, ...currentSheets].slice(0, 6);
        sheetsRef.current = next;
        setSheets(next);
      }
      focusAndUnfold(entityId);
      return;
    }

    const switched = computePrimaryEntitySwitch({
      code, currentSheets, currentRoot, focusedId: focusedSheetIdRef.current,
      trails: trailsByRootRef.current, entities, currentRev: deskRevRef.current, nowMs: Date.now(),
    });
    trailsByRootRef.current = switched.nextTrails;
    activeTrailRootRef.current = code;
    sheetsRef.current = switched.nextSheets;
    evictedMidSheetsRef.current = [];
    focusedSheetIdRef.current = switched.targetFocus;
    setTrailsByRoot(switched.nextTrails);
    setActiveTrailRoot(code);
    setEvictedMidSheets([]);
    savePersistedTrails(dataMode, { activeRoot: code, trails: switched.nextTrails }, undefined, normalizedProjectKey);
    setSheets(switched.nextSheets);
    focusAndUnfold(switched.targetFocus);
  }, [
    entities, dataMode, normalizedProjectKey, focusAndUnfold, setKitOpen, persistOverlaySpace,
    sheetsRef, activeTrailRootRef, focusedSheetIdRef, trailsByRootRef, deskRevRef,
    evictedMidSheetsRef, setTrailsByRoot, setActiveTrailRoot, setEvictedMidSheets, setSheets,
  ]);

  const spaces = useSpaceOverlayActions({
    stack, sheetsRef, entitiesRef, focusAndUnfold, openPrimaryEntity,
    setActiveOverlay, setKitOpen, persistOverlaySpace,
  });

  useNavigationWindowEvents({
    knowledgeDocsRef, sheetsRef, setActiveOverlay, persistOverlaySpace, persistCoordinatorTab,
    focusAndUnfold, openPrimaryEntity, openCoordinatorOverlay: spaces.openCoordinatorOverlay,
    openChatOverlay: spaces.openChatOverlay,
    insertSheetAfter: stack.insertSheetAfter, applyHashDeepLink: spaces.applyHashDeepLink,
  });

  const navigator: DeskNavigator = React.useMemo(() => ({
    openTask: (taskCode) => stack.stackEntitySheet(taskCode),
    openTaskThread: (taskCode) => stack.stackEntitySheet(taskCode),
    openFile: (source, afterSheetId) =>
      stack.insertSheetAfter({ id: deskFileKey(source), kind: "file", source }, afterSheetId),
    openReview: ({ taskCode }) => { if (taskCode) stack.stackDiffSheet(taskCode); },
    openKnowledge: ({ docQuery, mode }) => spaces.openKnowledgeSheet(mode ?? "catalog", docQuery),
  }), [stack, spaces]);

  return {
    sheets, sheetsRef, focusedSheetId, focusSeq, activeTrailRoot, savedTrailCounts,
    evictedMidSheets, hasUpdates, markActiveTrailSeen, navigator, focusAndUnfold,
    focusSheetSilent: stack.focusSheetSilent, openStreamSheet, openPrimaryEntity,
    openKnowledgeSheet: spaces.openKnowledgeSheet, openTodaySheet: spaces.openTodaySheet,
    stackEntitySheet: stack.stackEntitySheet, stackDiffSheet: stack.stackDiffSheet,
    stackSpecSheet: stack.stackSpecSheet, stackDocSheet: stack.stackDocSheet,
    stackC4Sheet: stack.stackC4Sheet, closeSheet: stack.closeSheet,
    reorderSheet: stack.reorderSheet, handleSelectGraphNode: spaces.handleSelectGraphNode,
    restoreEvictedSheet: stack.restoreEvictedSheet, keepOnlyFocused: stack.keepOnlyFocused,
    persistedSpace, coordinatorTab, persistedStreamFilters, persistedChiefChatDraft,
    persistOverlaySpace, persistCoordinatorTab, persistStreamFilters, persistChiefChatDraft,
  };
}

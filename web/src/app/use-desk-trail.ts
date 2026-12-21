import * as React from "react";
import type { DataMode } from "@/api/use-desk-data";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { StreamEntity } from "@/lib/stream-items";
import {
  isCoordinatorOpenParam,
  parseDeepLinkOpenParam,
  parseHashDeepLink,
  resolveHashDeepLinkEntity,
  serializeSheetToOpenParam,
} from "./deep-links";
import {
  filterValidTrailSheets,
  hasTrailUpdates,
  isNonTaskTrailRoot,
  isValidTrailRoot,
  loadWorkspaceRecovery,
  normalizeProjectKey,
  overlayToPersistedSpace,
  patchWorkspaceRecovery,
  persistedSpaceToOverlay,
  sanitizeCoordinatorTab,
  sanitizeStreamFilters,
  savePersistedTrails,
  sheetTrailRootKey,
  type PersistedSpace,
  type PersistedStreamFilters,
  type SavedTrail,
} from "./trail-storage";

export interface DeskTrailOptions {
  dataMode: DataMode;
  projectKey?: string;
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  liveReady: boolean;
  rev: number;
  activeOverlay?: DeskOverlayMode;
  setActiveOverlay: React.Dispatch<React.SetStateAction<DeskOverlayMode>>;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
  streamFilters?: Partial<PersistedStreamFilters>;
  onRestoreStreamFilters?: (filters: PersistedStreamFilters) => void;
  chiefChatDraft?: string;
  onRestoreChiefChatDraft?: (draft: string) => void;
}

interface InitialDeepLinkResult {
  handledSheets?: { root: string | null; sheets: DeskSheet[]; focusedId: string };
  overlayOverride?: DeskOverlayMode;
  suppressSavedSpace?: boolean;
  markApplied: boolean;
}

function withStreamFlag(
  root: string,
  validTrail: DeskSheet[],
  saved: SavedTrail | undefined,
  streamSheet: DeskSheet,
): DeskSheet[] {
  const includeStream =
    saved?.hasStream !== undefined ? saved.hasStream : !isNonTaskTrailRoot(root);
  return includeStream ? [streamSheet, ...validTrail] : validTrail;
}

function resolveEntityHashTrail(
  resolvedCode: string,
  streamSheet: DeskSheet,
  trailsByRoot: Record<string, SavedTrail>,
  entities: StreamEntity[],
): { sheets: DeskSheet[]; focusedId: string } {
  const entityId = `entity:${resolvedCode}`;
  const savedTarget = trailsByRoot[resolvedCode];
  const validSaved = savedTarget ? filterValidTrailSheets(savedTarget.sheets, entities) : [];
  const entitySheet: DeskSheet = { id: entityId, kind: "entity", code: resolvedCode };
  const targetTrail = validSaved.some((s) => s.id === entityId)
    ? validSaved
    : [entitySheet, ...validSaved].slice(0, 5);
  return {
    sheets: withStreamFlag(resolvedCode, targetTrail, savedTarget, streamSheet),
    focusedId: entityId,
  };
}

export function resolveInitialDeepLink(
  docs: KnowledgeDoc[],
  entities: StreamEntity[],
  activeTrailRoot: string | null,
  trailsByRoot: Record<string, SavedTrail>,
  streamSheet: DeskSheet,
): InitialDeepLinkResult {
  const deepSheet = parseDeepLinkOpenParam(docs);
  if (deepSheet) {
    const deepRootKey = sheetTrailRootKey(deepSheet);
    const curSaved = activeTrailRoot ? trailsByRoot[activeTrailRoot] : undefined;
    const validCur = curSaved ? filterValidTrailSheets(curSaved.sheets, entities) : [];
    const matchesSavedFocus = Boolean(curSaved && curSaved.focusedId === deepSheet.id);

    if (activeTrailRoot && isValidTrailRoot(activeTrailRoot, entities) && validCur.some((s) => s.id === deepSheet.id)) {
      return {
        handledSheets: {
          root: activeTrailRoot,
          sheets: withStreamFlag(activeTrailRoot, validCur, curSaved, streamSheet),
          focusedId: deepSheet.id,
        },
        suppressSavedSpace: !matchesSavedFocus,
        markApplied: true,
      };
    }

    const savedForDeep = deepRootKey ? trailsByRoot[deepRootKey] : undefined;
    const validDeepSaved = savedForDeep ? filterValidTrailSheets(savedForDeep.sheets, entities) : [];
    const initialSheets = validDeepSaved.some((s) => s.id === deepSheet.id)
      ? withStreamFlag(deepRootKey ?? "", validDeepSaved, savedForDeep, streamSheet)
      : [deepSheet];
    return {
      handledSheets: { root: deepRootKey, sheets: initialSheets, focusedId: deepSheet.id },
      suppressSavedSpace: !matchesSavedFocus,
      markApplied: true,
    };
  }

  if (isCoordinatorOpenParam()) {
    return { overlayOverride: { kind: "coordinator" }, suppressSavedSpace: true, markApplied: true };
  }

  const hashTarget = typeof window !== "undefined" ? parseHashDeepLink(window.location.hash) : null;
  if (!hashTarget) return { markApplied: entities.length > 0 };
  if (hashTarget.kind === "day") {
    return { overlayOverride: { kind: "today" }, suppressSavedSpace: true, markApplied: true };
  }
  if (hashTarget.kind === "chat") {
    return { overlayOverride: { kind: "chat" }, suppressSavedSpace: true, markApplied: true };
  }
  if (hashTarget.kind === "coordinator") {
    return {
      overlayOverride: { kind: "coordinator", tab: hashTarget.tab },
      suppressSavedSpace: true,
      markApplied: true,
    };
  }

  const matched = resolveHashDeepLinkEntity(hashTarget, entities);
  const resolvedCode = matched?.code ?? (hashTarget.kind === "task" ? hashTarget.code : null);
  if (resolvedCode) {
    const next = resolveEntityHashTrail(resolvedCode, streamSheet, trailsByRoot, entities);
    return {
      handledSheets: { root: resolvedCode, sheets: next.sheets, focusedId: next.focusedId },
      suppressSavedSpace: true,
      markApplied: true,
    };
  }
  return { markApplied: entities.length > 0 };
}

function sameSheetList(a: DeskSheet[], b: DeskSheet[]): boolean {
  if (a.length !== b.length) return false;
  return a.every(
    (s, idx) =>
      s.id === b[idx].id &&
      s.kind === b[idx].kind &&
      s.fromSheetId === b[idx].fromSheetId,
  );
}

export function resolveFallbackSheets(
  prev: DeskSheet[],
  entities: StreamEntity[],
  activeTrailRoot: string | null,
  trailsByRoot: Record<string, SavedTrail>,
  streamSheet: DeskSheet,
): { sheets: DeskSheet[]; nextRoot?: string; nextFocusedId?: string } {
  if (prev.length > 0) {
    const valid = prev.filter((s) =>
      s.kind === "entity" || s.kind === "diff" || s.kind === "spec"
        ? entities.some((e) => e.code === s.code)
        : true,
    );
    const droppedSome = valid.length < prev.length;
    const onlyStreamLeft = valid.length === 1 && valid[0].kind === "stream";
    if (valid.length > 0 && !(droppedSome && onlyStreamLeft)) {
      return { sheets: droppedSome ? valid : prev };
    }
  }

  if (activeTrailRoot && isValidTrailRoot(activeTrailRoot, entities)) {
    const saved = trailsByRoot[activeTrailRoot];
    const validTrail = saved ? filterValidTrailSheets(saved.sheets, entities) : [];
    if (validTrail.length > 0) {
      const restored = withStreamFlag(activeTrailRoot, validTrail, saved, streamSheet);
      const nextFocusedId =
        saved?.focusedId && restored.some((s) => s.id === saved.focusedId)
          ? saved.focusedId
          : validTrail[0].id;
      return { sheets: sameSheetList(prev, restored) ? prev : restored, nextFocusedId };
    }
  }

  if (entities.length === 0) return { sheets: prev };

  const firstPending = entities.find((e) => e.isPending);
  const firstOpen = entities.find(
    (e) => !e.closedStatus && e.kind !== "group" && e.state !== "evidence_complete" && e.state !== "done",
  );
  const first = firstPending ?? firstOpen ?? entities[0];
  const savedForFirst = trailsByRoot[first.code];
  const validFirstTrail = savedForFirst ? filterValidTrailSheets(savedForFirst.sheets, entities) : [];
  const initialTrail: DeskSheet[] =
    validFirstTrail.length > 0 ? validFirstTrail : [{ id: `entity:${first.code}`, kind: "entity", code: first.code }];
  const seeded = withStreamFlag(first.code, initialTrail, savedForFirst, streamSheet);
  const nextFocusedId =
    savedForFirst?.focusedId && seeded.some((s) => s.id === savedForFirst.focusedId)
      ? savedForFirst.focusedId
      : initialTrail[0].id;
  return { sheets: sameSheetList(prev, seeded) ? prev : seeded, nextRoot: first.code, nextFocusedId };
}

function useWorkspaceRecoveryControls(options: DeskTrailOptions, normalizedProjectKey: string) {
  const {
    dataMode, liveReady, activeOverlay, streamFilters, chiefChatDraft,
    onRestoreStreamFilters, onRestoreChiefChatDraft,
  } = options;
  const [initial] = React.useState(() => loadWorkspaceRecovery(dataMode, normalizedProjectKey));
  const [persistedSpace, setPersistedSpace] = React.useState<PersistedSpace>(() => initial.activeSpace);
  const [coordinatorTab, setCoordinatorTab] = React.useState<string>(() => initial.coordinatorTab);
  const [persistedStreamFilters, setPersistedStreamFilters] = React.useState<PersistedStreamFilters>(() => initial.streamFilters);
  const [persistedChiefChatDraft, setPersistedChiefChatDraft] = React.useState<string>(() => initial.chiefChatDraft);
  const coordinatorTabRef = React.useRef(coordinatorTab);
  coordinatorTabRef.current = coordinatorTab;
  const restoredScopeRef = React.useRef<string>("");
  const restoreCbRef = React.useRef({ onRestoreStreamFilters, onRestoreChiefChatDraft });
  restoreCbRef.current = { onRestoreStreamFilters, onRestoreChiefChatDraft };

  const reloadRecoveryFields = React.useCallback((scopeKey: string, mode: DataMode, projKey: string) => {
    const loaded = loadWorkspaceRecovery(mode, projKey);
    coordinatorTabRef.current = loaded.coordinatorTab;
    setPersistedSpace(loaded.activeSpace);
    setCoordinatorTab(loaded.coordinatorTab);
    setPersistedStreamFilters(loaded.streamFilters);
    setPersistedChiefChatDraft(loaded.chiefChatDraft);
    restoredScopeRef.current = scopeKey;
    restoreCbRef.current.onRestoreStreamFilters?.(loaded.streamFilters);
    restoreCbRef.current.onRestoreChiefChatDraft?.(loaded.chiefChatDraft);
    return loaded;
  }, []);

  React.useEffect(() => {
    const scopeKey = `${dataMode}:${normalizedProjectKey}`;
    if (restoredScopeRef.current === scopeKey) return;
    restoredScopeRef.current = scopeKey;
    const loaded = loadWorkspaceRecovery(dataMode, normalizedProjectKey);
    restoreCbRef.current.onRestoreStreamFilters?.(loaded.streamFilters);
    restoreCbRef.current.onRestoreChiefChatDraft?.(loaded.chiefChatDraft);
  }, [dataMode, normalizedProjectKey]);

  const persistOverlaySpace = React.useCallback((overlay: DeskOverlayMode) => {
    const nextSpace = overlayToPersistedSpace(overlay, coordinatorTabRef.current);
    if (!nextSpace) return;
    const saved = patchWorkspaceRecovery(
      dataMode,
      {
        activeSpace: nextSpace,
        coordinatorTab: nextSpace.kind === "coordinator" && nextSpace.tab ? nextSpace.tab : coordinatorTabRef.current,
      },
      normalizedProjectKey,
    );
    coordinatorTabRef.current = saved.coordinatorTab;
    setPersistedSpace(saved.activeSpace);
    setCoordinatorTab(saved.coordinatorTab);
  }, [dataMode, normalizedProjectKey]);

  const persistCoordinatorTab = React.useCallback((tab: string) => {
    const cleanTab = sanitizeCoordinatorTab(tab, "dispatches");
    coordinatorTabRef.current = cleanTab;
    const saved = patchWorkspaceRecovery(dataMode, { coordinatorTab: cleanTab }, normalizedProjectKey);
    setPersistedSpace(saved.activeSpace);
    setCoordinatorTab(saved.coordinatorTab);
  }, [dataMode, normalizedProjectKey]);

  const persistStreamFilters = React.useCallback((filters: Partial<PersistedStreamFilters>) => {
    const saved = patchWorkspaceRecovery(dataMode, { streamFilters: filters }, normalizedProjectKey);
    setPersistedStreamFilters(saved.streamFilters);
  }, [dataMode, normalizedProjectKey]);

  const persistChiefChatDraft = React.useCallback((draft: string) => {
    const saved = patchWorkspaceRecovery(dataMode, { chiefChatDraft: draft }, normalizedProjectKey);
    setPersistedChiefChatDraft(saved.chiefChatDraft);
  }, [dataMode, normalizedProjectKey]);

  const ready = dataMode !== "live" || liveReady;
  const streamFiltersRef = React.useRef(streamFilters);
  streamFiltersRef.current = streamFilters;
  const filtersSig = streamFilters ? JSON.stringify(sanitizeStreamFilters(streamFilters)) : null;
  React.useEffect(() => {
    if (ready && activeOverlay !== undefined) persistOverlaySpace(activeOverlay);
  }, [activeOverlay, ready, persistOverlaySpace]);
  React.useEffect(() => {
    if (ready && filtersSig && streamFiltersRef.current) {
      persistStreamFilters(streamFiltersRef.current);
    }
  }, [filtersSig, ready, persistStreamFilters]);
  React.useEffect(() => {
    if (ready && chiefChatDraft !== undefined) persistChiefChatDraft(chiefChatDraft);
  }, [chiefChatDraft, ready, persistChiefChatDraft]);

  return {
    initial, persistedSpace, coordinatorTab, persistedStreamFilters, persistedChiefChatDraft,
    reloadRecoveryFields, persistOverlaySpace, persistCoordinatorTab, persistStreamFilters, persistChiefChatDraft,
  };
}

function useTrailHydrationEffect(params: {
  dataMode: DataMode;
  normalizedProjectKey: string;
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  liveReady: boolean;
  activeTrailRootRef: React.MutableRefObject<string | null>;
  trailsByRootRef: React.MutableRefObject<Record<string, SavedTrail>>;
  sheetsRef: React.MutableRefObject<DeskSheet[]>;
  focusedSheetIdRef: React.MutableRefObject<string>;
  deepLinkAppliedRef: React.MutableRefObject<boolean>;
  spaceRestoredScopeRef: React.MutableRefObject<string>;
  setActiveTrailRoot: React.Dispatch<React.SetStateAction<string | null>>;
  setSheets: React.Dispatch<React.SetStateAction<DeskSheet[]>>;
  setFocusedSheetId: React.Dispatch<React.SetStateAction<string>>;
  setActiveOverlay: React.Dispatch<React.SetStateAction<DeskOverlayMode>>;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
}) {
  const {
    dataMode, normalizedProjectKey, entities, docs, liveReady, activeTrailRootRef, trailsByRootRef,
    sheetsRef, focusedSheetIdRef, deepLinkAppliedRef, spaceRestoredScopeRef,
    setActiveTrailRoot, setSheets, setFocusedSheetId, setActiveOverlay, setKitOpen,
  } = params;

  React.useEffect(() => {
    if (dataMode === "live" && !liveReady) return;
    if (entities.length === 0 && docs.length === 0) return;
    const streamSheet: DeskSheet = { id: "stream:root", kind: "stream" };
    const scopeKey = `${dataMode}:${normalizedProjectKey}`;
    let suppressSavedSpace = false;

    const restoreSavedOverlayOnce = () => {
      if (suppressSavedSpace || spaceRestoredScopeRef.current === scopeKey) return;
      spaceRestoredScopeRef.current = scopeKey;
      const savedOverlay = persistedSpaceToOverlay(
        loadWorkspaceRecovery(dataMode, normalizedProjectKey).activeSpace,
      );
      if (savedOverlay) {
        setKitOpen(false);
        setActiveOverlay(savedOverlay);
      }
    };

    if (!deepLinkAppliedRef.current) {
      const deep = resolveInitialDeepLink(docs, entities, activeTrailRootRef.current, trailsByRootRef.current, streamSheet);
      suppressSavedSpace = Boolean(deep.suppressSavedSpace);
      if (deep.markApplied) deepLinkAppliedRef.current = true;
      if (deep.overlayOverride) {
        setKitOpen(false);
        setActiveOverlay(deep.overlayOverride);
        spaceRestoredScopeRef.current = scopeKey;
      }
      if (deep.handledSheets) {
        activeTrailRootRef.current = deep.handledSheets.root;
        setActiveTrailRoot(deep.handledSheets.root);
        sheetsRef.current = deep.handledSheets.sheets;
        focusedSheetIdRef.current = deep.handledSheets.focusedId;
        setSheets(deep.handledSheets.sheets);
        setFocusedSheetId(deep.handledSheets.focusedId);
        restoreSavedOverlayOnce();
        return;
      }
    }

    restoreSavedOverlayOnce();
    const savedRootNow = activeTrailRootRef.current;
    if (entities.length === 0 && !(savedRootNow && isNonTaskTrailRoot(savedRootNow))) return;

    setSheets((prev) => {
      const next = resolveFallbackSheets(prev, entities, activeTrailRootRef.current, trailsByRootRef.current, streamSheet);
      if (next.nextRoot !== undefined) {
        activeTrailRootRef.current = next.nextRoot;
        setActiveTrailRoot(next.nextRoot);
      }
      if (next.nextFocusedId !== undefined) {
        focusedSheetIdRef.current = next.nextFocusedId;
        setFocusedSheetId(next.nextFocusedId);
      }
      sheetsRef.current = next.sheets;
      return next.sheets;
    });
  }, [
    entities, docs, dataMode, normalizedProjectKey, liveReady, activeTrailRootRef, trailsByRootRef,
    sheetsRef, focusedSheetIdRef, deepLinkAppliedRef, spaceRestoredScopeRef,
    setActiveTrailRoot, setSheets, setFocusedSheetId, setActiveOverlay, setKitOpen,
  ]);
}

function useTrailPersistenceEffects(params: {
  dataMode: DataMode;
  normalizedProjectKey: string;
  liveReady: boolean;
  activeTrailRoot: string | null;
  sheets: DeskSheet[];
  focusedSheetId: string;
  deskRevRef: React.MutableRefObject<number>;
  deepLinkAppliedRef: React.MutableRefObject<boolean>;
  setTrailsByRoot: React.Dispatch<React.SetStateAction<Record<string, SavedTrail>>>;
  setFocusedSheetId: React.Dispatch<React.SetStateAction<string>>;
}) {
  const {
    dataMode, normalizedProjectKey, liveReady, activeTrailRoot, sheets, focusedSheetId,
    deskRevRef, deepLinkAppliedRef, setTrailsByRoot, setFocusedSheetId,
  } = params;

  React.useEffect(() => {
    if (dataMode === "live" && !liveReady) return;
    if (!activeTrailRoot || sheets.length === 0) return;
    const hasStream = sheets.some((s) => s.kind === "stream");
    const trailSheets = sheets.filter((s) => s.kind !== "stream");

    setTrailsByRoot((prev) => {
      if (trailSheets.length === 0) {
        if (!(activeTrailRoot in prev)) return prev;
        const next = { ...prev };
        delete next[activeTrailRoot];
        savePersistedTrails(dataMode, { activeRoot: activeTrailRoot, trails: next }, undefined, normalizedProjectKey);
        return next;
      }

      const streamFocused = focusedSheetId === "stream:root" && hasStream;
      const nextFocused =
        streamFocused || (focusedSheetId && trailSheets.some((s) => s.id === focusedSheetId))
          ? focusedSheetId
          : trailSheets[0].id;
      const cur = prev[activeTrailRoot];
      const currentRev = deskRevRef.current;
      const sameOrder =
        cur &&
        cur.focusedId === nextFocused &&
        (cur.hasStream ?? !isNonTaskTrailRoot(activeTrailRoot)) === hasStream &&
        cur.sheets.length === trailSheets.length &&
        cur.sheets.every((s, idx) => s.id === trailSheets[idx].id);
      if (sameOrder && !(cur && cur.lastSeenRev === 0 && currentRev > 0)) return prev;
      const next = {
        ...prev,
        [activeTrailRoot]: {
          sheets: trailSheets,
          focusedId: nextFocused,
          updatedAt: Date.now(),
          lastSeenRev: currentRev > 0 ? currentRev : cur?.lastSeenRev ?? 0,
          hasStream,
        },
      };
      savePersistedTrails(dataMode, { activeRoot: activeTrailRoot, trails: next }, undefined, normalizedProjectKey);
      return next;
    });
  }, [activeTrailRoot, sheets, focusedSheetId, dataMode, normalizedProjectKey, liveReady, deskRevRef, setTrailsByRoot]);

  React.useEffect(() => {
    if (typeof window === "undefined" || (dataMode === "live" && !liveReady)) return;
    if (!deepLinkAppliedRef.current || sheets.length === 0 || !focusedSheetId) return;
    const focused = sheets.find((s) => s.id === focusedSheetId);
    const nextOpen = focused ? serializeSheetToOpenParam(focused) : null;
    const url = new URL(window.location.href);
    if (nextOpen === url.searchParams.get("open")) return;
    if (nextOpen) url.searchParams.set("open", nextOpen);
    else url.searchParams.delete("open");
    window.history.replaceState(window.history.state, "", `${url.pathname}${url.search}${url.hash}`);
  }, [sheets, focusedSheetId, dataMode, liveReady, deepLinkAppliedRef]);

  React.useEffect(() => {
    if (sheets.length > 0 && !sheets.some((s) => s.id === focusedSheetId)) {
      setFocusedSheetId(sheets[sheets.length - 1].id);
    }
  }, [sheets, focusedSheetId, setFocusedSheetId]);
}

export function useDeskTrail(options: DeskTrailOptions) {
  const { dataMode, projectKey, entities, docs, liveReady, rev, setActiveOverlay, setKitOpen } = options;
  const normalizedProjectKey = normalizeProjectKey(projectKey);
  const recovery = useWorkspaceRecoveryControls(options, normalizedProjectKey);

  const [trailsByRoot, setTrailsByRoot] = React.useState<Record<string, SavedTrail>>(() => recovery.initial.trails);
  const trailsByRootRef = React.useRef<Record<string, SavedTrail>>(trailsByRoot);
  trailsByRootRef.current = trailsByRoot;
  const [activeTrailRoot, setActiveTrailRoot] = React.useState<string | null>(() => recovery.initial.activeRoot);
  const activeTrailRootRef = React.useRef<string | null>(activeTrailRoot);
  activeTrailRootRef.current = activeTrailRoot;
  const [sheets, setSheets] = React.useState<DeskSheet[]>([]);
  const sheetsRef = React.useRef<DeskSheet[]>(sheets);
  sheetsRef.current = sheets;
  const [evictedMidSheets, setEvictedMidSheets] = React.useState<DeskSheet[]>([]);
  const evictedMidSheetsRef = React.useRef<DeskSheet[]>(evictedMidSheets);
  evictedMidSheetsRef.current = evictedMidSheets;
  const deepLinkAppliedRef = React.useRef(false);
  const spaceRestoredScopeRef = React.useRef<string>("");
  const [focusedSheetId, setFocusedSheetId] = React.useState<string>("");
  const [focusSeq, setFocusSeq] = React.useState(0);
  const focusedSheetIdRef = React.useRef<string>("");
  focusedSheetIdRef.current = focusedSheetId;

  const focusAndUnfold = React.useCallback((id: string) => {
    focusedSheetIdRef.current = id;
    setFocusedSheetId(id);
    setFocusSeq((n) => n + 1);
  }, []);
  const deskRevRef = React.useRef<number>(rev);
  deskRevRef.current = rev;

  const prevScopeRef = React.useRef<string>(`${dataMode}:${normalizedProjectKey}`);
  React.useEffect(() => {
    const scopeKey = `${dataMode}:${normalizedProjectKey}`;
    if (prevScopeRef.current === scopeKey) return;
    prevScopeRef.current = scopeKey;
    const loaded = recovery.reloadRecoveryFields(scopeKey, dataMode, normalizedProjectKey);
    trailsByRootRef.current = loaded.trails;
    activeTrailRootRef.current = loaded.activeRoot;
    sheetsRef.current = [];
    evictedMidSheetsRef.current = [];
    deepLinkAppliedRef.current = false;
    spaceRestoredScopeRef.current = "";
    setTrailsByRoot(loaded.trails);
    setActiveTrailRoot(loaded.activeRoot);
    setEvictedMidSheets([]);
    setSheets([]);
    setActiveOverlay(persistedSpaceToOverlay(loaded.activeSpace));
  }, [dataMode, normalizedProjectKey, recovery.reloadRecoveryFields, setActiveOverlay]);

  useTrailHydrationEffect({
    dataMode, normalizedProjectKey, entities, docs, liveReady, activeTrailRootRef, trailsByRootRef,
    sheetsRef, focusedSheetIdRef, deepLinkAppliedRef, spaceRestoredScopeRef,
    setActiveTrailRoot, setSheets, setFocusedSheetId, setActiveOverlay, setKitOpen,
  });

  useTrailPersistenceEffects({
    dataMode, normalizedProjectKey, liveReady, activeTrailRoot, sheets, focusedSheetId,
    deskRevRef, deepLinkAppliedRef, setTrailsByRoot, setFocusedSheetId,
  });

  const savedTrailCounts = React.useMemo(() => {
    const out: Record<string, number> = {};
    for (const [code, trail] of Object.entries(trailsByRoot)) {
      if (trail.sheets.length > 0) out[code] = trail.sheets.length;
    }
    return out;
  }, [trailsByRoot]);

  const hasUpdates = React.useMemo(
    () => (rev > 0 ? Object.values(trailsByRoot).some((t) => hasTrailUpdates(t, rev)) : false),
    [trailsByRoot, rev],
  );

  const markActiveTrailSeen = React.useCallback(() => {
    if (!activeTrailRoot || rev <= 0) return;
    setTrailsByRoot((prev) => {
      const cur = prev[activeTrailRoot];
      if (!cur || cur.lastSeenRev >= rev) return prev;
      const next = { ...prev, [activeTrailRoot]: { ...cur, updatedAt: Date.now(), lastSeenRev: rev } };
      savePersistedTrails(dataMode, { activeRoot: activeTrailRoot, trails: next }, undefined, normalizedProjectKey);
      return next;
    });
  }, [activeTrailRoot, rev, dataMode, normalizedProjectKey]);

  return {
    normalizedProjectKey, activeTrailRoot, activeTrailRootRef, setActiveTrailRoot,
    trailsByRootRef, setTrailsByRoot, sheets, sheetsRef, setSheets,
    focusedSheetId, focusedSheetIdRef, setFocusedSheetId,
    evictedMidSheets, evictedMidSheetsRef, setEvictedMidSheets,
    focusSeq, focusAndUnfold, deskRevRef, savedTrailCounts, hasUpdates, markActiveTrailSeen,
    persistedSpace: recovery.persistedSpace,
    coordinatorTab: recovery.coordinatorTab,
    persistedStreamFilters: recovery.persistedStreamFilters,
    persistedChiefChatDraft: recovery.persistedChiefChatDraft,
    persistOverlaySpace: recovery.persistOverlaySpace,
    persistCoordinatorTab: recovery.persistCoordinatorTab,
    persistStreamFilters: recovery.persistStreamFilters,
    persistChiefChatDraft: recovery.persistChiefChatDraft,
  };
}

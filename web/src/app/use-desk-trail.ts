import * as React from "react";
import type { DataMode } from "@/api/use-desk-data";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { StreamEntity } from "@/lib/stream-items";
import { serializeSheetToOpenParam } from "./deep-links";
import {
  computePersistedTrailUpdate,
  resolveFallbackSheets,
  resolveInitialDeepLink,
} from "./desk-trail-helpers";
import {
  hasTrailUpdates,
  isNonTaskTrailRoot,
  loadPersistedTrails,
  loadWorkspaceRecovery,
  normalizeProjectKey,
  overlayToPersistedSpace,
  patchWorkspaceRecovery,
  persistedSpaceToOverlay,
  sanitizeCoordinatorTab,
  sanitizeStreamFilters,
  savePersistedTrails,
  type PersistedSpace,
  type PersistedStreamFilters,
  type SavedTrail,
} from "./trail-storage";

export { resolveFallbackSheets, resolveInitialDeepLink } from "./desk-trail-helpers";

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

function useWorkspaceRecoveryControls(
  options: DeskTrailOptions,
  normalizedProjectKey: string,
  spaceRestoredScopeRef: React.MutableRefObject<string>,
) {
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
  const scopeKey = `${dataMode}:${normalizedProjectKey}`;
  const streamFiltersRef = React.useRef(streamFilters);
  streamFiltersRef.current = streamFilters;
  const filtersSig = streamFilters ? JSON.stringify(sanitizeStreamFilters(streamFilters)) : null;
  React.useEffect(() => {
    if (ready && activeOverlay !== undefined && spaceRestoredScopeRef.current === scopeKey) {
      persistOverlaySpace(activeOverlay);
    }
  }, [activeOverlay, ready, persistOverlaySpace, scopeKey, spaceRestoredScopeRef]);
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
  isScopeSwitching: boolean;
  activeTrailRoot: string | null;
  sheets: DeskSheet[];
  focusedSheetId: string;
  deskRevRef: React.MutableRefObject<number>;
  deepLinkAppliedRef: React.MutableRefObject<boolean>;
  trailsByRootRef: React.MutableRefObject<Record<string, SavedTrail>>;
  setTrailsByRoot: React.Dispatch<React.SetStateAction<Record<string, SavedTrail>>>;
  setFocusedSheetId: React.Dispatch<React.SetStateAction<string>>;
}) {
  const {
    dataMode, normalizedProjectKey, liveReady, isScopeSwitching, activeTrailRoot, sheets,
    focusedSheetId, deskRevRef, deepLinkAppliedRef, trailsByRootRef, setTrailsByRoot,
    setFocusedSheetId,
  } = params;

  React.useEffect(() => {
    if (isScopeSwitching || (dataMode === "live" && !liveReady)) return;
    if (!activeTrailRoot || sheets.length === 0) return;
    const persistedActiveRoot = loadPersistedTrails(
      dataMode,
      undefined,
      normalizedProjectKey,
    ).activeRoot;
    const update = computePersistedTrailUpdate({
      prev: trailsByRootRef.current,
      persistedActiveRoot,
      activeTrailRoot,
      sheets,
      focusedSheetId,
      currentRev: deskRevRef.current,
    });
    if (!update.shouldSave) return;
    savePersistedTrails(
      dataMode,
      { activeRoot: activeTrailRoot, trails: update.nextTrails },
      undefined,
      normalizedProjectKey,
    );
    if (update.trailsChanged) {
      trailsByRootRef.current = update.nextTrails;
      setTrailsByRoot(update.nextTrails);
    }
  }, [
    activeTrailRoot, sheets, focusedSheetId, dataMode, normalizedProjectKey, liveReady,
    isScopeSwitching, deskRevRef, trailsByRootRef, setTrailsByRoot,
  ]);

  React.useEffect(() => {
    if (isScopeSwitching || typeof window === "undefined" || (dataMode === "live" && !liveReady)) {
      return;
    }
    if (!deepLinkAppliedRef.current || sheets.length === 0 || !focusedSheetId) return;
    const focused = sheets.find((s) => s.id === focusedSheetId);
    const nextOpen = focused ? serializeSheetToOpenParam(focused) : null;
    const url = new URL(window.location.href);
    if (nextOpen === url.searchParams.get("open")) return;
    if (nextOpen) url.searchParams.set("open", nextOpen);
    else url.searchParams.delete("open");
    window.history.replaceState(window.history.state, "", `${url.pathname}${url.search}${url.hash}`);
  }, [sheets, focusedSheetId, dataMode, liveReady, isScopeSwitching, deepLinkAppliedRef]);

  React.useEffect(() => {
    if (sheets.length > 0 && !sheets.some((s) => s.id === focusedSheetId)) {
      setFocusedSheetId(sheets[sheets.length - 1].id);
    }
  }, [sheets, focusedSheetId, setFocusedSheetId]);
}

export function useDeskTrail(options: DeskTrailOptions) {
  const { dataMode, projectKey, entities, docs, liveReady, rev, setActiveOverlay, setKitOpen } = options;
  const normalizedProjectKey = normalizeProjectKey(projectKey);
  const spaceRestoredScopeRef = React.useRef<string>("");
  const recovery = useWorkspaceRecoveryControls(options, normalizedProjectKey, spaceRestoredScopeRef);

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

  const scopeKey = `${dataMode}:${normalizedProjectKey}`;
  const prevScopeRef = React.useRef<string>(scopeKey);
  const isScopeSwitching = prevScopeRef.current !== scopeKey;
  React.useEffect(() => {
    if (prevScopeRef.current === scopeKey) return;
    prevScopeRef.current = scopeKey;
    const loaded = recovery.reloadRecoveryFields(scopeKey, dataMode, normalizedProjectKey);
    trailsByRootRef.current = loaded.trails;
    activeTrailRootRef.current = loaded.activeRoot;
    sheetsRef.current = [];
    evictedMidSheetsRef.current = [];
    spaceRestoredScopeRef.current = "";
    setTrailsByRoot(loaded.trails);
    setActiveTrailRoot(loaded.activeRoot);
    setEvictedMidSheets([]);
    setSheets([]);
    setActiveOverlay(persistedSpaceToOverlay(loaded.activeSpace));
  }, [scopeKey, dataMode, normalizedProjectKey, recovery.reloadRecoveryFields, setActiveOverlay]);

  useTrailHydrationEffect({
    dataMode, normalizedProjectKey, entities, docs, liveReady, activeTrailRootRef, trailsByRootRef,
    sheetsRef, focusedSheetIdRef, deepLinkAppliedRef, spaceRestoredScopeRef,
    setActiveTrailRoot, setSheets, setFocusedSheetId, setActiveOverlay, setKitOpen,
  });

  useTrailPersistenceEffects({
    dataMode, normalizedProjectKey, liveReady, isScopeSwitching, activeTrailRoot, sheets,
    focusedSheetId, deskRevRef, deepLinkAppliedRef, trailsByRootRef, setTrailsByRoot,
    setFocusedSheetId,
  });

  const savedTrailCounts = React.useMemo(() => {
    const out: Record<string, number> = {};
    for (const [code, trail] of Object.entries(trailsByRoot)) {
      const count = trail.sheets.filter((s) => s.kind !== "stream").length;
      if (count > 0) out[code] = count;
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
      trailsByRootRef.current = next;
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

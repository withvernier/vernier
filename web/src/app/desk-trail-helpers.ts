import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { StreamEntity } from "@/lib/stream-items";
import {
  isCoordinatorOpenParam,
  parseDeepLinkOpenParam,
  parseHashDeepLink,
  resolveHashDeepLinkEntity,
} from "./deep-links";
import {
  filterValidTrailSheets,
  isNonTaskTrailRoot,
  isValidTrailRoot,
  sheetTrailRootKey,
  type SavedTrail,
} from "./trail-storage";

export interface InitialDeepLinkResult {
  handledSheets?: { root: string | null; sheets: DeskSheet[]; focusedId: string };
  overlayOverride?: DeskOverlayMode;
  suppressSavedSpace?: boolean;
  markApplied: boolean;
}

export function sameSheet(a: DeskSheet, b: DeskSheet): boolean {
  if (a.id !== b.id || a.kind !== b.kind || a.fromSheetId !== b.fromSheetId) return false;
  if (a.kind === "doc" && b.kind === "doc") return a.docQuery === b.docQuery;
  if (a.kind === "file" && b.kind === "file") {
    return JSON.stringify(a.source) === JSON.stringify(b.source);
  }
  return true;
}

export function sameSheetList(a: DeskSheet[], b: DeskSheet[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((s, idx) => sameSheet(s, b[idx]));
}

export function inferTrailRootKey(sheets: DeskSheet[]): string | null {
  for (const sheet of sheets) {
    const key = sheetTrailRootKey(sheet);
    if (key) return key;
  }
  return null;
}

export function buildPersistedTrailSheets(sheets: DeskSheet[]): {
  trailSheets: DeskSheet[];
  persistedSheets: DeskSheet[];
  hasStream: boolean;
  streamIndex: number;
} {
  const streamIndex = sheets.findIndex((s) => s.kind === "stream");
  const hasStream = streamIndex >= 0;
  const trailSheets = sheets.filter((s) => s.kind !== "stream");
  if (!hasStream || streamIndex === 0) {
    return { trailSheets, persistedSheets: trailSheets, hasStream, streamIndex };
  }
  const streamSheet = sheets[streamIndex];
  const insertAt = Math.min(streamIndex, trailSheets.length);
  const persistedSheets = [
    ...trailSheets.slice(0, insertAt),
    streamSheet,
    ...trailSheets.slice(insertAt),
  ];
  return { trailSheets, persistedSheets, hasStream, streamIndex };
}

export function withStreamPosition(
  root: string,
  validTrail: DeskSheet[],
  saved: SavedTrail | undefined,
  streamSheet: DeskSheet,
  includeStreamOverride?: boolean,
): DeskSheet[] {
  const includeStream =
    includeStreamOverride !== undefined
      ? includeStreamOverride
      : saved?.hasStream !== undefined
        ? saved.hasStream
        : !isNonTaskTrailRoot(root);
  if (!includeStream) return validTrail;

  const savedSheets = saved?.sheets ?? [];
  const savedStreamIdx = savedSheets.findIndex((s) => s.kind === "stream");
  if (savedStreamIdx <= 0) {
    return [streamSheet, ...validTrail];
  }

  const afterStreamIds = new Set(savedSheets.slice(savedStreamIdx + 1).map((s) => s.id));
  const firstAfterIdx = validTrail.findIndex((s) => afterStreamIds.has(s.id));
  if (firstAfterIdx >= 0) {
    return [
      ...validTrail.slice(0, firstAfterIdx),
      streamSheet,
      ...validTrail.slice(firstAfterIdx),
    ];
  }

  const beforeStreamIds = new Set(savedSheets.slice(0, savedStreamIdx).map((s) => s.id));
  let lastBeforeIdx = -1;
  for (let i = 0; i < validTrail.length; i += 1) {
    if (beforeStreamIds.has(validTrail[i].id)) lastBeforeIdx = i;
  }
  const insertAt = lastBeforeIdx >= 0 ? lastBeforeIdx + 1 : 0;
  return [
    ...validTrail.slice(0, insertAt),
    streamSheet,
    ...validTrail.slice(insertAt),
  ];
}

export function computePersistedTrailUpdate(params: {
  prev: Record<string, SavedTrail>;
  persistedActiveRoot: string | null;
  activeTrailRoot: string;
  sheets: DeskSheet[];
  focusedSheetId: string;
  currentRev: number;
  nowMs?: number;
}): {
  nextTrails: Record<string, SavedTrail>;
  shouldSave: boolean;
  trailsChanged: boolean;
} {
  const {
    prev,
    persistedActiveRoot,
    activeTrailRoot,
    sheets,
    focusedSheetId,
    currentRev,
    nowMs = Date.now(),
  } = params;
  const { trailSheets, persistedSheets, hasStream } = buildPersistedTrailSheets(sheets);

  if (trailSheets.length === 0) {
    if (!(activeTrailRoot in prev)) {
      return { nextTrails: prev, shouldSave: false, trailsChanged: false };
    }
    const next = { ...prev };
    delete next[activeTrailRoot];
    return { nextTrails: next, shouldSave: true, trailsChanged: true };
  }

  const streamFocused = focusedSheetId === "stream:root" && hasStream;
  const nextFocused =
    streamFocused || (focusedSheetId && trailSheets.some((s) => s.id === focusedSheetId))
      ? focusedSheetId
      : trailSheets[0].id;
  const cur = prev[activeTrailRoot];
  const sameTrail = Boolean(
    cur &&
      cur.focusedId === nextFocused &&
      (cur.hasStream ?? !isNonTaskTrailRoot(activeTrailRoot)) === hasStream &&
      sameSheetList(cur.sheets, persistedSheets),
  );
  const needsRevBackfill = Boolean(cur && cur.lastSeenRev === 0 && currentRev > 0);
  if (sameTrail && !needsRevBackfill) {
    return {
      nextTrails: prev,
      shouldSave: persistedActiveRoot !== activeTrailRoot,
      trailsChanged: false,
    };
  }

  const next: Record<string, SavedTrail> = {
    ...prev,
    [activeTrailRoot]: {
      sheets: persistedSheets,
      focusedId: nextFocused,
      updatedAt: nowMs,
      lastSeenRev: currentRev > 0 ? currentRev : cur?.lastSeenRev ?? 0,
      hasStream,
    },
  };
  return { nextTrails: next, shouldSave: true, trailsChanged: true };
}

export function computeClosedSheetState(
  prev: DeskSheet[],
  focusedId: string,
  sheetId: string,
): { sheets: DeskSheet[]; nextFocusedId: string; focusChanged: boolean } | null {
  if (prev.length <= 1) return null;
  const idx = prev.findIndex((s) => s.id === sheetId);
  if (idx < 0) return null;
  const next = prev.filter((s) => s.id !== sheetId);
  if (focusedId && focusedId !== sheetId && next.some((s) => s.id === focusedId)) {
    return { sheets: next, nextFocusedId: focusedId, focusChanged: false };
  }
  const fallback = next[Math.max(0, idx - 1)] ?? next[0];
  return { sheets: next, nextFocusedId: fallback?.id ?? "", focusChanged: Boolean(fallback) };
}

export function computeOpenedStreamState(
  prev: DeskSheet[],
  evicted: DeskSheet[],
): {
  sheets: DeskSheet[];
  evicted: DeskSheet[];
  changedSheets: boolean;
  changedEvicted: boolean;
} {
  const id = "stream:root";
  const filteredEvicted = evicted.filter((s) => s.id !== id);
  const removedStream = filteredEvicted.length !== evicted.length;
  if (prev.some((s) => s.id === id)) {
    return {
      sheets: prev,
      evicted: filteredEvicted,
      changedSheets: false,
      changedEvicted: removedStream,
    };
  }
  const inserted: DeskSheet[] = [{ id, kind: "stream" }, ...prev];
  if (inserted.length <= 6) {
    return {
      sheets: inserted,
      evicted: filteredEvicted,
      changedSheets: true,
      changedEvicted: removedStream,
    };
  }
  let nextEvicted = filteredEvicted;
  for (const victim of inserted.slice(6)) {
    nextEvicted = [...nextEvicted.filter((s) => s.id !== victim.id).slice(-5), victim];
  }
  return {
    sheets: inserted.slice(0, 6),
    evicted: nextEvicted,
    changedSheets: true,
    changedEvicted: true,
  };
}

export function resolveEntityHashTrail(
  resolvedCode: string,
  streamSheet: DeskSheet,
  trailsByRoot: Record<string, SavedTrail>,
  entities: StreamEntity[],
): { sheets: DeskSheet[]; focusedId: string } {
  const entityId = `entity:${resolvedCode}`;
  const savedTarget = trailsByRoot[resolvedCode];
  const validSaved = savedTarget ? filterValidTrailSheets(savedTarget.sheets, entities) : [];
  const entitySheet: DeskSheet = { id: entityId, kind: "entity", code: resolvedCode };
  const includeStream =
    savedTarget?.hasStream !== undefined ? savedTarget.hasStream : !isNonTaskTrailRoot(resolvedCode);
  const maxNonStream = includeStream ? 5 : 6;
  const targetTrail = validSaved.some((s) => s.id === entityId)
    ? validSaved.slice(0, maxNonStream)
    : [entitySheet, ...validSaved].slice(0, maxNonStream);
  return {
    sheets: withStreamPosition(resolvedCode, targetTrail, savedTarget, streamSheet, includeStream),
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

    if (
      activeTrailRoot &&
      isValidTrailRoot(activeTrailRoot, entities) &&
      validCur.some((s) => s.id === deepSheet.id)
    ) {
      return {
        handledSheets: {
          root: activeTrailRoot,
          sheets: withStreamPosition(activeTrailRoot, validCur, curSaved, streamSheet),
          focusedId: deepSheet.id,
        },
        suppressSavedSpace: !matchesSavedFocus,
        markApplied: true,
      };
    }

    const savedForDeep = deepRootKey ? trailsByRoot[deepRootKey] : undefined;
    const validDeepSaved = savedForDeep ? filterValidTrailSheets(savedForDeep.sheets, entities) : [];
    const initialSheets = validDeepSaved.some((s) => s.id === deepSheet.id)
      ? withStreamPosition(deepRootKey ?? "", validDeepSaved, savedForDeep, streamSheet)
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
      const nextSheets = droppedSome ? valid : prev;
      const rootInvalid = !activeTrailRoot || !isValidTrailRoot(activeTrailRoot, entities);
      const nextRoot = rootInvalid ? (inferTrailRootKey(nextSheets) ?? undefined) : undefined;
      return nextRoot ? { sheets: nextSheets, nextRoot } : { sheets: nextSheets };
    }
  }

  if (activeTrailRoot && isValidTrailRoot(activeTrailRoot, entities)) {
    const saved = trailsByRoot[activeTrailRoot];
    const validTrail = saved ? filterValidTrailSheets(saved.sheets, entities) : [];
    if (validTrail.length > 0) {
      const restored = withStreamPosition(activeTrailRoot, validTrail, saved, streamSheet);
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
    (e) =>
      !e.closedStatus &&
      e.kind !== "group" &&
      e.state !== "evidence_complete" &&
      e.state !== "done",
  );
  const first = firstPending ?? firstOpen ?? entities[0];
  const savedForFirst = trailsByRoot[first.code];
  const validFirstTrail = savedForFirst ? filterValidTrailSheets(savedForFirst.sheets, entities) : [];
  const initialTrail: DeskSheet[] =
    validFirstTrail.length > 0
      ? validFirstTrail
      : [{ id: `entity:${first.code}`, kind: "entity", code: first.code }];
  const seeded = withStreamPosition(first.code, initialTrail, savedForFirst, streamSheet);
  const nextFocusedId =
    savedForFirst?.focusedId && seeded.some((s) => s.id === savedForFirst.focusedId)
      ? savedForFirst.focusedId
      : initialTrail[0].id;
  return {
    sheets: sameSheetList(prev, seeded) ? prev : seeded,
    nextRoot: first.code,
    nextFocusedId,
  };
}

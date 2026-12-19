import { z } from "zod";
import { readWorkspace, writeWorkspace } from "./workspace-storage";
import type { DataMode } from "@/api/use-desk-data";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { DeskSheet } from "@/features/desk/sliding-desk";

const STORAGE_TRAILS_PREFIX = "vrn-next-ui-trails-v1:";
const STORAGE_WORKSPACE_PREFIX = "vrn-next-ui-workspace-v1:";
export const DEFAULT_WORKSPACE_PROJECT_KEY = "default";
export const TRAIL_TTL_MS = 7 * 86_400 * 1000;

const MAX_QUERY_LENGTH = 500;
const MAX_CHAT_DRAFT_LENGTH = 20_000;
const coordinatorTabSchema = z.string().trim().toLowerCase().min(1).max(64);
const spaceSchema = z.discriminatedUnion("kind", [
  z.object({ kind: z.literal("desk") }),
  z.object({ kind: z.literal("today") }),
  z.object({ kind: z.literal("chat") }),
  z.object({ kind: z.literal("graph") }),
  z.object({ kind: z.literal("coordinator"), tab: coordinatorTabSchema.optional().catch(undefined) }),
  z.object({
    kind: z.literal("knowledge"),
    tab: z.enum(["catalog", "search", "zones", "rag"]).catch("catalog"),
  }),
]).catch({ kind: "desk" });

// Drop only invalid entries so one obsolete filter doesn't reset the entire selection.
function selections<const T extends readonly string[]>(values: T) {
  return z.array(z.enum(values).optional().catch(undefined)).catch([])
    .transform(items => [...new Set(items.filter(item => item !== undefined))]);
}

const streamFiltersSchema = z.object({
  scope: z.enum(["active", "pending", "all"]).catch("active"),
  query: z.string().catch("").transform(value => value.slice(0, MAX_QUERY_LENGTH)),
  levels: selections(["L1", "L2", "L3", "L4"]),
  risks: selections(["low", "medium", "high"]),
});

export interface SavedTrail {
  sheets: DeskSheet[];
  focusedId: string;
  updatedAt: number;
  lastSeenRev: number;
  hasStream?: boolean;
}

export interface PersistedTrails {
  activeRoot: string | null;
  trails: Record<string, SavedTrail>;
}

export type PersistedSpace = z.infer<typeof spaceSchema>;
export type PersistedStreamFilters = z.infer<typeof streamFiltersSchema>;

export interface PersistedWorkspaceRecovery {
  version: 1;
  projectKey: string;
  updatedAt: number;
  activeRoot: string | null;
  trails: Record<string, SavedTrail>;
  activeSpace: PersistedSpace;
  coordinatorTab: string;
  streamFilters: PersistedStreamFilters;
  chiefChatDraft: string;
}

export interface WorkspaceRecoveryPatch {
  activeRoot?: string | null;
  trails?: Record<string, SavedTrail>;
  activeSpace?: PersistedSpace;
  coordinatorTab?: string;
  streamFilters?: Partial<PersistedStreamFilters>;
  chiefChatDraft?: string;
}

export function normalizeProjectKey(projectKey?: string | null): string {
  const normalized = typeof projectKey === "string" ? projectKey.trim().toLowerCase() : "";
  return normalized || DEFAULT_WORKSPACE_PROJECT_KEY;
}

export function workspaceStorageKey(
  mode: DataMode,
  projectKey?: string | null,
): string {
  return `${STORAGE_WORKSPACE_PREFIX}${mode}:${normalizeProjectKey(projectKey)}`;
}

export function defaultStreamFilters(): PersistedStreamFilters {
  return { scope: "active", query: "", levels: [], risks: [] };
}

export function sanitizeCoordinatorTab(
  raw: unknown,
  fallback = "dispatches",
): string {
  return coordinatorTabSchema.safeParse(raw).data ?? fallback;
}

export function sanitizePersistedSpace(raw: unknown): PersistedSpace {
  const space = spaceSchema.parse(raw);
  return space.kind === "coordinator" && !space.tab ? { kind: "coordinator" } : space;
}

export function sanitizeStreamFilters(raw?: unknown): PersistedStreamFilters {
  return streamFiltersSchema.safeParse(raw).data ?? defaultStreamFilters();
}

export function sanitizeChiefChatDraft(raw: unknown): string {
  if (typeof raw !== "string") return "";
  return raw.slice(0, MAX_CHAT_DRAFT_LENGTH);
}

export function overlayToPersistedSpace(
  overlay: DeskOverlayMode,
  fallbackCoordinatorTab?: string,
): PersistedSpace | null {
  if (overlay === null) return { kind: "desk" };
  if (overlay.kind === "search" || overlay.kind === "expose") return null;
  if (overlay.kind === "today") return { kind: "today" };
  if (overlay.kind === "chat") return { kind: "chat" };
  if (overlay.kind === "graph") return { kind: "graph" };
  if (overlay.kind === "knowledge") {
    return { kind: "knowledge", tab: overlay.tab };
  }
  const tab = sanitizeCoordinatorTab(overlay.tab ?? fallbackCoordinatorTab, "");
  return tab ? { kind: "coordinator", tab } : { kind: "coordinator" };
}

export function persistedSpaceToOverlay(space: PersistedSpace): DeskOverlayMode {
  switch (space.kind) {
    case "desk":
      return null;
    case "today":
      return { kind: "today" };
    case "chat":
      return { kind: "chat" };
    case "graph":
      return { kind: "graph" };
    case "knowledge":
      return { kind: "knowledge", tab: space.tab };
    case "coordinator":
      return space.tab === "dispatches" || space.tab === "runners"
        ? { kind: "coordinator", tab: space.tab }
        : { kind: "coordinator" };
  }
}

const sheetBase = z.object({ id: z.string().min(1), fromSheetId: z.string().optional().catch(undefined) });
const storedSheet = z.discriminatedUnion("kind", [
  sheetBase.extend({ kind: z.enum(["entity", "diff", "spec"]), code: z.string().min(1) }),
  sheetBase.extend({ kind: z.literal("doc"), docQuery: z.string() }),
  sheetBase.extend({
    kind: z.literal("file"),
    source: z.discriminatedUnion("kind", [
      z.object({ kind: z.literal("attachment"), id: z.string().regex(/^[0-9a-f]{64}$/), label: z.string().optional() }),
      z.object({
        kind: z.literal("repository"), path: z.string().min(1).max(1024),
        line: z.number().int().positive().optional(),
        head: z.string().regex(/^[a-f0-9]{40}(?:[a-f0-9]{24})?$/).optional(), repo: z.string().optional(),
      }),
    ]),
  }),
  sheetBase.extend({ kind: z.literal("c4"), nodeId: z.string().min(1) }),
  sheetBase.extend({ kind: z.enum(["stream", "today"]) }),
  sheetBase.extend({
    kind: z.literal("knowledge"),
    mode: z.enum(["catalog", "search", "zones"]).optional().catch(undefined),
  }),
]);

export function pruneStaleTrails(
  data: Partial<PersistedTrails> | null | undefined,
  nowMs = Date.now(),
): { data: PersistedTrails; prunedCount: number } {
  const rawTrails =
    data?.trails && typeof data.trails === "object" ? data.trails : {};
  const nextTrails: Record<string, SavedTrail> = {};
  let prunedCount = 0;

  for (const [root, raw] of Object.entries(rawTrails)) {
    if (root === "__proto__" || !raw || !Array.isArray(raw.sheets)) {
      prunedCount += 1;
      continue;
    }
    const cleanedSheets: DeskSheet[] = [];
    for (const sheet of raw.sheets) {
      const parsed = storedSheet.safeParse(sheet);
      if (parsed.success) cleanedSheets.push(parsed.data);
    }
    if (cleanedSheets.length !== raw.sheets.length) {
      prunedCount += raw.sheets.length - cleanedSheets.length;
    }
    if (cleanedSheets.length === 0) {
      prunedCount += 1;
      continue;
    }
    const updatedAt =
      typeof raw.updatedAt === "number" && Number.isFinite(raw.updatedAt)
        ? raw.updatedAt
        : nowMs;
    if (nowMs - updatedAt > TRAIL_TTL_MS) {
      prunedCount += 1;
      continue;
    }
    const lastSeenRev =
      typeof raw.lastSeenRev === "number" && Number.isFinite(raw.lastSeenRev)
        ? raw.lastSeenRev
        : 0;
    const rawFocused = typeof raw.focusedId === "string" ? raw.focusedId : "";
    const hasStream = typeof raw.hasStream === "boolean" ? raw.hasStream : undefined;
    const streamFocused = rawFocused === "stream:root" && hasStream === true;
    const focusedId =
      streamFocused || cleanedSheets.some((s) => s.id === rawFocused)
        ? rawFocused
        : cleanedSheets[0]?.id ?? "";
    const entry: SavedTrail = {
      sheets: cleanedSheets,
      focusedId,
      updatedAt,
      lastSeenRev,
    };
    if (hasStream !== undefined) entry.hasStream = hasStream;
    nextTrails[root] = entry;
  }

  const rawActiveRoot = typeof data?.activeRoot === "string" ? data.activeRoot : null;
  const activeRoot =
    rawActiveRoot && Object.hasOwn(nextTrails, rawActiveRoot) ? rawActiveRoot : null;

  return { data: { activeRoot, trails: nextTrails }, prunedCount };
}

export function createEmptyWorkspaceRecovery(
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedWorkspaceRecovery {
  return {
    version: 1,
    projectKey: normalizeProjectKey(projectKey),
    updatedAt: nowMs,
    activeRoot: null,
    trails: {},
    activeSpace: { kind: "desk" },
    coordinatorTab: "dispatches",
    streamFilters: defaultStreamFilters(),
    chiefChatDraft: "",
  };
}

export function sanitizeWorkspaceRecovery(
  raw: Partial<PersistedWorkspaceRecovery> | null | undefined,
  projectKey?: string | null,
  nowMs = Date.now(),
): { data: PersistedWorkspaceRecovery; prunedCount: number } {
  const normProject = normalizeProjectKey(projectKey ?? raw?.projectKey);
  if (!raw || typeof raw !== "object") {
    return { data: createEmptyWorkspaceRecovery(normProject, nowMs), prunedCount: 0 };
  }
  const updatedAt =
    typeof raw.updatedAt === "number" && Number.isFinite(raw.updatedAt)
      ? raw.updatedAt
      : nowMs;
  if (nowMs - updatedAt > TRAIL_TTL_MS) {
    return { data: createEmptyWorkspaceRecovery(normProject, nowMs), prunedCount: 1 };
  }

  const { data: trailsData, prunedCount } = pruneStaleTrails(
    { activeRoot: raw.activeRoot, trails: raw.trails },
    nowMs,
  );
  const activeSpace = sanitizePersistedSpace(raw.activeSpace);
  const spaceTab =
    activeSpace.kind === "coordinator" && activeSpace.tab ? activeSpace.tab : undefined;
  const coordinatorTab = sanitizeCoordinatorTab(
    raw.coordinatorTab ?? spaceTab,
    "dispatches",
  );
  const normalizedSpace: PersistedSpace =
    activeSpace.kind === "coordinator"
      ? { kind: "coordinator", tab: spaceTab ?? coordinatorTab }
      : activeSpace;

  return {
    data: {
      version: 1,
      projectKey: normProject,
      updatedAt,
      activeRoot: trailsData.activeRoot,
      trails: trailsData.trails,
      activeSpace: normalizedSpace,
      coordinatorTab,
      streamFilters: sanitizeStreamFilters(raw.streamFilters),
      chiefChatDraft: sanitizeChiefChatDraft(raw.chiefChatDraft),
    },
    prunedCount,
  };
}

function applyWorkspacePatch(
  current: PersistedWorkspaceRecovery,
  patch: WorkspaceRecoveryPatch,
  nowMs: number,
): PersistedWorkspaceRecovery {
  const activeSpace = patch.activeSpace ?? current.activeSpace;
  const coordinatorTab = sanitizeCoordinatorTab(
    patch.coordinatorTab ??
      (patch.activeSpace?.kind === "coordinator" ? patch.activeSpace.tab : undefined) ??
      current.coordinatorTab,
  );
  return sanitizeWorkspaceRecovery({
    ...current,
    updatedAt: nowMs,
    activeRoot: patch.activeRoot === undefined ? current.activeRoot : patch.activeRoot,
    trails: patch.trails ?? current.trails,
    activeSpace: activeSpace.kind === "coordinator" ? { kind: "coordinator", tab: coordinatorTab } : activeSpace,
    coordinatorTab,
    streamFilters: { ...current.streamFilters, ...patch.streamFilters },
    chiefChatDraft: patch.chiefChatDraft ?? current.chiefChatDraft,
  }, current.projectKey, nowMs).data;
}

function recoverWorkspace(
  mode: DataMode,
  projectKey: string | null | undefined,
  nowMs: number,
  update?: WorkspaceRecoveryPatch,
): PersistedWorkspaceRecovery {
  const project = normalizeProjectKey(projectKey);
  const key = workspaceStorageKey(mode, project);
  const legacyKey = project === DEFAULT_WORKSPACE_PROJECT_KEY ? STORAGE_TRAILS_PREFIX + mode : undefined;
  const { storage, snapshot, legacy, patch } = readWorkspace(key, legacyKey, nowMs - TRAIL_TTL_MS);
  const raw = snapshot as Partial<PersistedWorkspaceRecovery> | undefined;
  const { data, prunedCount } = sanitizeWorkspaceRecovery(
    legacy ? { activeRoot: raw?.activeRoot, trails: raw?.trails, updatedAt: nowMs } : raw,
    project,
    nowMs,
  );

  if (patch || update) {
    const changes = {
      ...patch,
      ...update,
      streamFilters: { ...patch?.streamFilters, ...update?.streamFilters },
    };
    const next = applyWorkspacePatch(data, changes, nowMs);
    if (update || storage) writeWorkspace(storage, key, next, changes);
    return next;
  }
  if (storage && (legacy || prunedCount > 0)) writeWorkspace(storage, key, data, {});
  return data;
}

export function loadWorkspaceRecovery(
  mode: DataMode,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedWorkspaceRecovery {
  return recoverWorkspace(mode, projectKey, nowMs);
}

export function saveWorkspaceRecovery(
  mode: DataMode,
  snapshot: Partial<PersistedWorkspaceRecovery>,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedWorkspaceRecovery {
  const project = normalizeProjectKey(projectKey ?? snapshot.projectKey);
  const { data } = sanitizeWorkspaceRecovery({ ...snapshot, updatedAt: nowMs }, project, nowMs);
  const key = workspaceStorageKey(mode, project);
  const { storage } = readWorkspace(key, undefined, nowMs - TRAIL_TTL_MS);
  writeWorkspace(storage, key, data, data);
  return data;
}

export function patchWorkspaceRecovery(
  mode: DataMode,
  patch: WorkspaceRecoveryPatch,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedWorkspaceRecovery {
  return recoverWorkspace(mode, projectKey, nowMs, patch);
}

export function loadChiefChatDraft(
  mode: DataMode,
  projectKey?: string | null,
  nowMs = Date.now(),
): string {
  return loadWorkspaceRecovery(mode, projectKey, nowMs).chiefChatDraft;
}

export function saveChiefChatDraft(
  mode: DataMode,
  draft: string,
  projectKey?: string | null,
  nowMs = Date.now(),
): void {
  patchWorkspaceRecovery(mode, { chiefChatDraft: draft }, projectKey, nowMs);
}

export function loadStreamFilters(
  mode: DataMode,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedStreamFilters {
  return loadWorkspaceRecovery(mode, projectKey, nowMs).streamFilters;
}

export function saveStreamFilters(
  mode: DataMode,
  filters: Partial<PersistedStreamFilters>,
  projectKey?: string | null,
  nowMs = Date.now(),
): void {
  patchWorkspaceRecovery(mode, { streamFilters: filters }, projectKey, nowMs);
}

export function loadActiveSpace(
  mode: DataMode,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedSpace {
  return loadWorkspaceRecovery(mode, projectKey, nowMs).activeSpace;
}

export function saveActiveSpace(
  mode: DataMode,
  space: PersistedSpace,
  projectKey?: string | null,
  nowMs = Date.now(),
): void {
  patchWorkspaceRecovery(mode, { activeSpace: space }, projectKey, nowMs);
}

export function hasTrailUpdates(
  trail: Pick<SavedTrail, "lastSeenRev"> | undefined,
  currentRev: number,
): boolean {
  if (!trail || currentRev <= 0) return false;
  return (
    typeof trail.lastSeenRev === "number" &&
    trail.lastSeenRev > 0 &&
    currentRev > trail.lastSeenRev
  );
}

export function loadPersistedTrails(
  mode: DataMode,
  nowMs = Date.now(),
  projectKey?: string | null,
): PersistedTrails {
  const recovered = loadWorkspaceRecovery(mode, projectKey, nowMs);
  return { activeRoot: recovered.activeRoot, trails: recovered.trails };
}

export function savePersistedTrails(
  mode: DataMode,
  data: PersistedTrails,
  nowMs = Date.now(),
  projectKey?: string | null,
): void {
  patchWorkspaceRecovery(
    mode,
    { activeRoot: data.activeRoot, trails: data.trails },
    projectKey,
    nowMs,
  );
}

export function filterValidTrailSheets(
  list: DeskSheet[],
  entities: { code: string }[],
): DeskSheet[] {
  return list.filter((s) => {
    if (
      !storedSheet.safeParse(s).success ||
      s.kind === "stream" ||
      s.kind === "today" ||
      s.kind === "knowledge"
    ) {
      return false;
    }
    if (s.kind === "entity" || s.kind === "diff" || s.kind === "spec") {
      return entities.some((e) => e.code === s.code);
    }
    return true;
  });
}

export function isNonTaskTrailRoot(root: string): boolean {
  return root.startsWith("c4:") || root.startsWith("doc:");
}

export function sheetTrailRootKey(sheet: DeskSheet): string | null {
  if (sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec") {
    return sheet.code;
  }
  if (sheet.kind === "c4" || sheet.kind === "doc") {
    return sheet.id;
  }
  return null;
}

export function isValidTrailRoot(root: string, entities: { code: string }[]): boolean {
  if (isNonTaskTrailRoot(root)) return true;
  return entities.some((e) => e.code === root);
}

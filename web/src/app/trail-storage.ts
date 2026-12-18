import type { DataMode } from "@/api/use-desk-data";
import type { RiskLevel } from "@/data/mock-desk-types";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { StreamScope } from "@/features/desk/stream-sheet";
import type { DecisionLevel } from "@/lib/color-coding";

const STORAGE_TRAILS_PREFIX = "vrn-next-ui-trails-v1:";
const STORAGE_WORKSPACE_PREFIX = "vrn-next-ui-workspace-v1:";
export const DEFAULT_WORKSPACE_PROJECT_KEY = "default";
export const TRAIL_TTL_MS = 7 * 86_400 * 1000;

const MAX_QUERY_LENGTH = 500;
const MAX_CHAT_DRAFT_LENGTH = 20_000;
const VALID_SCOPES = new Set<StreamScope>(["active", "pending", "all"]);
const VALID_LEVELS = new Set<DecisionLevel>(["L1", "L2", "L3", "L4"]);
const VALID_RISKS = new Set<RiskLevel>(["low", "medium", "high"]);
const VALID_KNOWLEDGE_TABS = new Set<"catalog" | "search" | "zones" | "rag">([
  "catalog",
  "search",
  "zones",
  "rag",
]);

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

export type PersistedSpace =
  | { kind: "desk" }
  | { kind: "today" }
  | { kind: "chat" }
  | { kind: "coordinator"; tab?: string }
  | { kind: "knowledge"; tab: "catalog" | "search" | "zones" | "rag" }
  | { kind: "graph" };

export interface PersistedStreamFilters {
  scope: StreamScope;
  query: string;
  levels: DecisionLevel[];
  risks: RiskLevel[];
}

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
  const normalized = (projectKey ?? "").trim().toLowerCase();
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
  if (typeof raw !== "string") return fallback;
  const trimmed = raw.trim().toLowerCase();
  if (!trimmed || trimmed.length > 64) return fallback;
  return trimmed;
}

export function sanitizePersistedSpace(raw: unknown): PersistedSpace {
  if (!raw || typeof raw !== "object") return { kind: "desk" };
  const candidate = raw as { kind?: unknown; tab?: unknown };
  switch (candidate.kind) {
    case "desk":
      return { kind: "desk" };
    case "today":
      return { kind: "today" };
    case "chat":
      return { kind: "chat" };
    case "graph":
      return { kind: "graph" };
    case "knowledge": {
      const tab =
        typeof candidate.tab === "string" &&
        VALID_KNOWLEDGE_TABS.has(candidate.tab as "catalog" | "search" | "zones" | "rag")
          ? (candidate.tab as "catalog" | "search" | "zones" | "rag")
          : "catalog";
      return { kind: "knowledge", tab };
    }
    case "coordinator": {
      const tab = sanitizeCoordinatorTab(candidate.tab, "");
      return tab ? { kind: "coordinator", tab } : { kind: "coordinator" };
    }
    default:
      return { kind: "desk" };
  }
}

export function sanitizeStreamFilters(
  raw?: Partial<PersistedStreamFilters> | null,
): PersistedStreamFilters {
  if (!raw || typeof raw !== "object") return defaultStreamFilters();
  const scope: StreamScope =
    typeof raw.scope === "string" && VALID_SCOPES.has(raw.scope as StreamScope)
      ? (raw.scope as StreamScope)
      : "active";
  const query =
    typeof raw.query === "string" ? raw.query.slice(0, MAX_QUERY_LENGTH) : "";
  const levels = Array.isArray(raw.levels)
    ? Array.from(
        new Set(
          raw.levels.filter(
            (lvl): lvl is DecisionLevel =>
              typeof lvl === "string" && VALID_LEVELS.has(lvl as DecisionLevel),
          ),
        ),
      )
    : [];
  const risks = Array.isArray(raw.risks)
    ? Array.from(
        new Set(
          raw.risks.filter(
            (risk): risk is RiskLevel =>
              typeof risk === "string" && VALID_RISKS.has(risk as RiskLevel),
          ),
        ),
      )
    : [];
  return { scope, query, levels, risks };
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

function isLegacyCoordinatorSheet(sheet: unknown): boolean {
  return Boolean(
    sheet &&
      typeof sheet === "object" &&
      (sheet as { kind?: unknown }).kind === "coordinator",
  );
}

export function pruneStaleTrails(
  data: Partial<PersistedTrails> | null | undefined,
  nowMs = Date.now(),
): { data: PersistedTrails; prunedCount: number } {
  const rawTrails =
    data?.trails && typeof data.trails === "object" ? data.trails : {};
  const nextTrails: Record<string, SavedTrail> = {};
  let prunedCount = 0;

  for (const [root, raw] of Object.entries(rawTrails)) {
    if (!raw || !Array.isArray(raw.sheets)) {
      prunedCount += 1;
      continue;
    }
    const cleanedSheets = raw.sheets.filter((s) => !isLegacyCoordinatorSheet(s));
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
    rawActiveRoot && rawActiveRoot in nextTrails ? rawActiveRoot : null;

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

function getSafeStorage(): Storage | null {
  try {
    return typeof localStorage !== "undefined" ? localStorage : null;
  } catch {
    return null;
  }
}

export function loadWorkspaceRecovery(
  mode: DataMode,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedWorkspaceRecovery {
  const normProject = normalizeProjectKey(projectKey);
  const storage = getSafeStorage();
  if (!storage) return createEmptyWorkspaceRecovery(normProject, nowMs);

  const key = workspaceStorageKey(mode, normProject);
  try {
    const raw = storage.getItem(key);
    if (raw) {
      const parsed = JSON.parse(raw) as Partial<PersistedWorkspaceRecovery>;
      const { data, prunedCount } = sanitizeWorkspaceRecovery(parsed, normProject, nowMs);
      if (prunedCount > 0) {
        try {
          storage.setItem(key, JSON.stringify(data));
        } catch {}
      }
      return data;
    }

    if (normProject === DEFAULT_WORKSPACE_PROJECT_KEY) {
      const legacyRaw = storage.getItem(`${STORAGE_TRAILS_PREFIX}${mode}`);
      if (legacyRaw) {
        const legacyParsed = JSON.parse(legacyRaw) as Partial<PersistedTrails>;
        const { data } = sanitizeWorkspaceRecovery(
          { activeRoot: legacyParsed.activeRoot, trails: legacyParsed.trails, updatedAt: nowMs },
          normProject,
          nowMs,
        );
        try {
          storage.setItem(key, JSON.stringify(data));
        } catch {}
        return data;
      }
    }
  } catch {
    return createEmptyWorkspaceRecovery(normProject, nowMs);
  }
  return createEmptyWorkspaceRecovery(normProject, nowMs);
}

export function saveWorkspaceRecovery(
  mode: DataMode,
  snapshot: Partial<PersistedWorkspaceRecovery>,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedWorkspaceRecovery {
  const normProject = normalizeProjectKey(projectKey ?? snapshot.projectKey);
  const { data } = sanitizeWorkspaceRecovery(
    { ...snapshot, projectKey: normProject, updatedAt: nowMs },
    normProject,
    nowMs,
  );
  const storage = getSafeStorage();
  if (storage) {
    try {
      storage.setItem(workspaceStorageKey(mode, normProject), JSON.stringify(data));
    } catch {}
  }
  return data;
}

export function patchWorkspaceRecovery(
  mode: DataMode,
  patch: WorkspaceRecoveryPatch,
  projectKey?: string | null,
  nowMs = Date.now(),
): PersistedWorkspaceRecovery {
  const current = loadWorkspaceRecovery(mode, projectKey, nowMs);
  const nextFilters: PersistedStreamFilters = patch.streamFilters
    ? sanitizeStreamFilters({ ...current.streamFilters, ...patch.streamFilters })
    : current.streamFilters;
  const nextSpace = patch.activeSpace ?? current.activeSpace;
  const nextCoordTab = sanitizeCoordinatorTab(
    patch.coordinatorTab ??
      (patch.activeSpace?.kind === "coordinator" ? patch.activeSpace.tab : undefined) ??
      current.coordinatorTab,
    "dispatches",
  );
  const syncedSpace: PersistedSpace =
    nextSpace.kind === "coordinator"
      ? { kind: "coordinator", tab: nextCoordTab }
      : nextSpace;

  return saveWorkspaceRecovery(
    mode,
    {
      ...current,
      activeRoot: patch.activeRoot !== undefined ? patch.activeRoot : current.activeRoot,
      trails: patch.trails !== undefined ? patch.trails : current.trails,
      activeSpace: syncedSpace,
      coordinatorTab: nextCoordTab,
      streamFilters: nextFilters,
      chiefChatDraft:
        patch.chiefChatDraft !== undefined
          ? sanitizeChiefChatDraft(patch.chiefChatDraft)
          : current.chiefChatDraft,
    },
    projectKey,
    nowMs,
  );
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
      isLegacyCoordinatorSheet(s) ||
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

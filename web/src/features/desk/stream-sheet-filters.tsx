import * as React from "react";
import type {
  ActionabilityGroup,
  TaskActionability,
} from "@/api/desk/actionability";
import type { RiskLevel } from "@/data/mock-desk-types";
import type { DecisionLevel } from "@/lib/color-coding";
import { computeEntityProgress, type StreamEntity } from "@/lib/stream-items";
import {
  detectStreamCollisions,
  type StreamCollision,
} from "@/lib/vernier-insights";
import { StreamHeaderBar, StreamSearchBar } from "./stream-header-bar";
import {
  type ActionabilityByKey,
  lookupEntityActionability,
} from "./use-stream-actionability";

export type StreamScope = "active" | "pending" | "all";
export type StreamOriginFilter = "all" | "internal" | "external";

/** Unblocking-cost priority inside waiting queue: L1 -> L4 -> L3 -> L2. */
const LEVEL_UNBLOCK_ORDER: Record<DecisionLevel, number> = {
  L1: 0,
  L4: 1,
  L3: 2,
  L2: 3,
};

export const ARCHIVE_PAGE_SIZE = 24;
const RECENT_TAIL_SIZE = 3;

export interface StreamGroups {
  waiting: StreamEntity[];
  external: StreamEntity[];
  inWork: StreamEntity[];
  maintenance: StreamEntity[];
  recentTail: StreamEntity[];
  restArchive: StreamEntity[];
}

export type EntityProgress = NonNullable<ReturnType<typeof computeEntityProgress>>;

const EMPTY_ENTITIES: StreamEntity[] = [];
const COMPLETED_CLOSED_STATUSES = new Set(["done", "completed", "merged"]);

function isExcludedClosedChild(e: StreamEntity): boolean {
  const closed = (e.closedStatus ?? "").trim().toLowerCase();
  return closed.length > 0 && !COMPLETED_CLOSED_STATUSES.has(closed);
}

function isCompletedGroupChild(e: StreamEntity): boolean {
  const closed = (e.closedStatus ?? "").trim().toLowerCase();
  if (COMPLETED_CLOSED_STATUSES.has(closed)) return true;
  const state = e.state.trim().toLowerCase();
  return (
    state === "evidence_complete" ||
    state === "done" ||
    state === "completed" ||
    state === "merged"
  );
}

const groupProgressMapCache = new WeakMap<
  StreamEntity[],
  Map<string, EntityProgress>
>();

/** Precomputes group child progress for every parentTaskId in a single O(N) pass. */
export function buildGroupProgressMap(
  entities: StreamEntity[],
): Map<string, EntityProgress> {
  const cached = groupProgressMapCache.get(entities);
  if (cached) return cached;

  const counts = new Map<string, { done: number; total: number }>();
  for (const e of entities) {
    const parentId = e.parentTaskId;
    if (!parentId || isExcludedClosedChild(e)) continue;
    let entry = counts.get(parentId);
    if (!entry) {
      entry = { done: 0, total: 0 };
      counts.set(parentId, entry);
    }
    entry.total += 1;
    if (isCompletedGroupChild(e)) entry.done += 1;
  }
  const map = new Map<string, EntityProgress>();
  for (const [parentId, { done, total }] of counts) {
    map.set(parentId, { done, total, percent: Math.round((done / total) * 100) });
  }
  groupProgressMapCache.set(entities, map);
  return map;
}

const activeCollisionsMapCache = new WeakMap<
  StreamCollision[],
  Map<string, StreamCollision[]>
>();

export function buildActiveCollisionsMap(
  entities: StreamEntity[],
): Map<string, StreamCollision[]> {
  const all = detectStreamCollisions(entities);
  const cached = activeCollisionsMapCache.get(all);
  if (cached) return cached;

  const map = new Map<string, StreamCollision[]>();
  for (const c of all) {
    if (c.kind === "planned_overlap") continue;
    const listA = map.get(c.aCode) ?? [];
    listA.push(c);
    map.set(c.aCode, listA);
    const listB = map.get(c.bCode) ?? [];
    listB.push(c);
    map.set(c.bCode, listB);
  }
  activeCollisionsMapCache.set(all, map);
  return map;
}

function isLocallyClosedOrDone(e: StreamEntity): boolean {
  return (
    Boolean(e.closedStatus) ||
    e.state === "evidence_complete" ||
    e.state === "done" ||
    e.state === "approved" ||
    e.state === "dismissed"
  );
}

function classifyDemoFallbackGroup(
  e: StreamEntity,
  groupProgressByParentId: Map<string, EntityProgress>,
): ActionabilityGroup {
  if (e.isPending) return "mine";
  if (isLocallyClosedOrDone(e)) return "past";
  if (e.kind === "group") {
    const prog = e.taskItem
      ? (groupProgressByParentId.get(e.taskItem.id) ?? null)
      : computeEntityProgress(e, EMPTY_ENTITIES);
    if (prog && prog.total > 0 && prog.done >= prog.total) return "past";
  }
  return "other";
}

const EXECUTION_STEP_ACTIONS = new Set([
  "start",
  "plan",
  "rework",
  "submit",
  "renew_critical",
]);

const INTERACTIVE_DESK_ACTIONS = new Set([
  "review_plan",
  "review_result",
  "review_critical",
  "merge",
  "answer_question",
]);

function extractActionKind(
  action: TaskActionability["primary_action"],
): string {
  if (!action) return "";
  return (typeof action === "string" ? action : action.kind).trim().toLowerCase();
}

function isExecutionOnlyActionability(projected: TaskActionability): boolean {
  const primary = extractActionKind(projected.primary_action);
  const availableKinds = (projected.available_actions ?? [])
    .map(extractActionKind)
    .filter(Boolean);
  if (availableKinds.some((kind) => INTERACTIVE_DESK_ACTIONS.has(kind))) {
    return false;
  }
  if (primary) {
    return EXECUTION_STEP_ACTIONS.has(primary);
  }
  return (
    availableKinds.length > 0 &&
    availableKinds.every((kind) => EXECUTION_STEP_ACTIONS.has(kind))
  );
}

function resolveProjectedStreamGroup(
  projected: TaskActionability,
): ActionabilityGroup {
  if (projected.group === "mine" && isExecutionOnlyActionability(projected)) {
    return "other";
  }
  return projected.group;
}

function resolveStreamEntityGroup(
  e: StreamEntity,
  groupProgressByParentId: Map<string, EntityProgress>,
  actionabilityByKey?: ActionabilityByKey,
): ActionabilityGroup {
  const projected = lookupEntityActionability(e, actionabilityByKey);
  if (projected) return resolveProjectedStreamGroup(projected);
  return classifyDemoFallbackGroup(e, groupProgressByParentId);
}

function filterStreamEntities(
  entities: StreamEntity[],
  opts: {
    groupProgressByParentId: Map<string, EntityProgress>;
    actionabilityByKey?: ActionabilityByKey;
    pendingOnly: boolean;
    originFilter: StreamOriginFilter;
    discrepancyOnly: boolean;
    levels: DecisionLevel[];
    risks: RiskLevel[];
    query: string;
  },
): StreamEntity[] {
  const q = opts.query.trim().toLowerCase();
  return entities.filter((e) => {
    if (
      opts.pendingOnly &&
      resolveStreamEntityGroup(
        e,
        opts.groupProgressByParentId,
        opts.actionabilityByKey,
      ) !== "mine"
    ) {
      return false;
    }
    if (opts.originFilter === "internal" && e.origin !== "internal") return false;
    if (opts.originFilter === "external" && e.origin === "internal") return false;
    if (opts.discrepancyOnly && !e.discrepancy) return false;
    if (opts.levels.length > 0 && !opts.levels.includes(e.level)) return false;
    if (opts.risks.length > 0 && !opts.risks.includes(e.risk)) return false;
    if (q) {
      const hay =
        `${e.code} ${e.taskItem?.title ?? ""} ${e.title} ${e.summary} ${e.branch} ${e.author} ${e.channelLabel ?? ""} ${e.systemArea ?? ""} ${e.openspecChange ?? ""}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

function isClosedNonCompleted(closedStatus?: string | null): boolean {
  const normalized = (closedStatus ?? "").trim().toLowerCase();
  return (
    normalized.length > 0 &&
    normalized !== "done" &&
    normalized !== "completed" &&
    normalized !== "merged"
  );
}

export function isRecentCompletedTask(e: StreamEntity): boolean {
  if (e.code.startsWith("MAIL-") || isClosedNonCompleted(e.closedStatus)) {
    return false;
  }
  return Boolean(e.taskItem) || e.kind === "work" || e.kind === "group";
}

function compareArchiveRecency(x: StreamEntity, y: StreamEntity): number {
  const tx = x.lastActivityAt ? Date.parse(x.lastActivityAt) : Number.NaN;
  const ty = y.lastActivityAt ? Date.parse(y.lastActivityAt) : Number.NaN;
  const xHasTime = Number.isFinite(tx);
  const yHasTime = Number.isFinite(ty);
  if (xHasTime !== yHasTime) return xHasTime ? -1 : 1;
  if (xHasTime && yHasTime && tx !== ty) return ty - tx;
  return y.number - x.number;
}

export function partitionAndSortStreamEntities(
  filtered: StreamEntity[],
  allEntities: StreamEntity[],
  showWarmTail: boolean,
  actionabilityByKey?: ActionabilityByKey,
  groupProgressByParentId?: Map<string, EntityProgress>,
): StreamGroups {
  const waiting: StreamEntity[] = [];
  const external: StreamEntity[] = [];
  const inWork: StreamEntity[] = [];
  const maintenance: StreamEntity[] = [];
  const arch: StreamEntity[] = [];
  const progressMap = groupProgressByParentId ?? buildGroupProgressMap(allEntities);

  for (const e of filtered) {
    const isExternal = e.origin === "external_human" || e.origin === "external_ai";
    const projected = lookupEntityActionability(e, actionabilityByKey);
    const group = projected
      ? resolveProjectedStreamGroup(projected)
      : classifyDemoFallbackGroup(e, progressMap);

    if (isExternal && !projected && !isLocallyClosedOrDone(e)) {
      external.push(e);
      continue;
    }
    if (group === "mine") {
      waiting.push(e);
      continue;
    }
    if (group === "past") {
      arch.push(e);
      continue;
    }
    if (isExternal) {
      external.push(e);
    } else if (e.isKnowledgeMaintenance) {
      maintenance.push(e);
    } else {
      inWork.push(e);
    }
  }

  waiting.sort((x, y) => {
    const lx = LEVEL_UNBLOCK_ORDER[x.level];
    const ly = LEVEL_UNBLOCK_ORDER[y.level];
    if (lx !== ly) return lx - ly;
    const dx = x.discrepancy ? 0 : 1;
    const dy = y.discrepancy ? 0 : 1;
    if (dx !== dy) return dx - dy;
    return y.number - x.number;
  });

  external.sort((x, y) => {
    const dx = x.discrepancy ? 0 : 1;
    const dy = y.discrepancy ? 0 : 1;
    if (dx !== dy) return dx - dy;
    const ox = x.origin === "external_human" ? 0 : 1;
    const oy = y.origin === "external_human" ? 0 : 1;
    if (ox !== oy) return ox - oy;
    return y.number - x.number;
  });

  inWork.sort((x, y) => {
    const rx = x.runs.length > 0 ? 0 : 1;
    const ry = y.runs.length > 0 ? 0 : 1;
    if (rx !== ry) return rx - ry;
    return y.number - x.number;
  });
  maintenance.sort((x, y) => y.number - x.number);
  arch.sort(compareArchiveRecency);

  const completedTasks = arch.filter((e) => {
    const projected = lookupEntityActionability(e, actionabilityByKey);
    if (projected && projected.lifecycle !== "open") return false;
    return isRecentCompletedTask(e);
  });
  const useWarmTail = showWarmTail && completedTasks.length > 0;
  const recentTail = useWarmTail ? completedTasks.slice(0, RECENT_TAIL_SIZE) : [];
  const recentSet = new Set(recentTail);
  const restArchive =
    recentSet.size > 0 ? arch.filter((e) => !recentSet.has(e)) : arch;
  return {
    waiting,
    external,
    inWork,
    maintenance,
    recentTail,
    restArchive,
  };
}

export function useStreamQuickLook(
  entities: StreamEntity[],
  overlayOpen: boolean,
  onOpenEntity: (code: string) => void,
) {
  const hoveredCodeRef = React.useRef<string | null>(null);
  const [quickLookCode, setQuickLookCode] = React.useState<string | null>(null);

  const quickLookEntity = React.useMemo(
    () => (quickLookCode ? entities.find((e) => e.code === quickLookCode) : undefined),
    [quickLookCode, entities],
  );

  React.useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (
        overlayOpen ||
        document.querySelector('[data-slot="dialog-content"]:not([data-quick-look="true"])')
      ) {
        return;
      }
      const target = e.target as HTMLElement | null;
      const inField =
        target?.tagName === "INPUT" ||
        target?.tagName === "TEXTAREA" ||
        target?.isContentEditable;
      if (inField || e.metaKey || e.ctrlKey || e.altKey) return;

      if (e.code === "Space") {
        if (quickLookCode) {
          e.preventDefault();
          setQuickLookCode(null);
        } else if (hoveredCodeRef.current) {
          e.preventDefault();
          setQuickLookCode(hoveredCodeRef.current);
        }
      } else if (e.key === "Escape" && quickLookCode) {
        e.preventDefault();
        setQuickLookCode(null);
      } else if (e.key === "Enter" && quickLookCode) {
        if (target?.closest("button")) return;
        e.preventDefault();
        onOpenEntity(quickLookCode);
        setQuickLookCode(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [quickLookCode, overlayOpen, onOpenEntity]);

  return {
    hoveredCodeRef,
    quickLookEntity,
    closeQuickLook: () => setQuickLookCode(null),
  };
}

export interface StreamSheetFilterParams {
  entities: StreamEntity[];
  actionabilityByKey?: ActionabilityByKey;
  scope: StreamScope;
  query: string;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  loadError?: boolean;
  onScopeChange: (s: StreamScope) => void;
  onQueryChange: (q: string) => void;
  onLevelsChange: (next: DecisionLevel[]) => void;
  onRisksChange: (next: RiskLevel[]) => void;
}

function countStreamGroups(groups: StreamGroups): number {
  return (
    groups.waiting.length +
    groups.external.length +
    groups.inWork.length +
    groups.maintenance.length +
    groups.recentTail.length +
    groups.restArchive.length
  );
}

export function useStreamSheetFilters(params: StreamSheetFilterParams) {
  const { entities, actionabilityByKey, scope, query, levels, risks, loadError = false } = params;
  const [archiveOpen, setArchiveOpen] = React.useState(false);
  const [archiveLimit, setArchiveLimit] = React.useState(ARCHIVE_PAGE_SIZE);
  const [originFilter, setOriginFilter] = React.useState<StreamOriginFilter>("all");
  const [discrepancyOnly, setDiscrepancyOnly] = React.useState(false);
  const [filterOpen, setFilterOpen] = React.useState(false);

  const groupProgressByParentId = React.useMemo(() => buildGroupProgressMap(entities), [entities]);
  const internalPendingTotal = React.useMemo(
    () =>
      entities.filter(
        (e) =>
          e.origin === "internal" &&
          resolveStreamEntityGroup(e, groupProgressByParentId, actionabilityByKey) === "mine",
      ).length,
    [entities, groupProgressByParentId, actionabilityByKey],
  );
  const activeCollisionsByCode = React.useMemo(() => buildActiveCollisionsMap(entities), [entities]);

  const hasSearch = query.trim().length > 0;
  const pendingOnly = scope === "pending";
  const activeFilterCount =
    (originFilter !== "all" ? 1 : 0) + levels.length + risks.length + (discrepancyOnly ? 1 : 0);
  const hasActiveFilters = pendingOnly || activeFilterCount > 0;

  const groups = React.useMemo(() => {
    const filtered = filterStreamEntities(entities, {
      groupProgressByParentId, actionabilityByKey, pendingOnly, originFilter, discrepancyOnly, levels, risks, query,
    });
    return partitionAndSortStreamEntities(
      filtered,
      entities,
      !hasSearch && !hasActiveFilters,
      actionabilityByKey,
      groupProgressByParentId,
    );
  }, [entities, groupProgressByParentId, actionabilityByKey, pendingOnly, originFilter, discrepancyOnly, levels, risks, query, hasSearch, hasActiveFilters]);

  const totalMatched = countStreamGroups(groups);
  React.useEffect(() => { setArchiveLimit(ARCHIVE_PAGE_SIZE); }, [query, levels, risks, scope, originFilter, discrepancyOnly]);

  const resetAllFilters = () => {
    setOriginFilter("all");
    setDiscrepancyOnly(false);
    params.onLevelsChange([]);
    params.onRisksChange([]);
    if (pendingOnly) params.onScopeChange("active");
  };

  return {
    archiveLimit, originFilter, setOriginFilter, discrepancyOnly, setDiscrepancyOnly, filterOpen, setFilterOpen,
    internalPendingTotal, activeCollisionsByCode, groupProgressByParentId, hasSearch, pendingOnly, activeFilterCount, hasActiveFilters,
    groups, totalMatched,
    isArchiveExpanded: archiveOpen || hasSearch || scope === "all",
    visibleArchive: groups.restArchive.slice(0, archiveLimit),
    isQuietDay:
      !loadError && entities.length > 0 && !hasSearch && !hasActiveFilters &&
      groups.waiting.length === 0 && groups.external.length === 0 && groups.inWork.length === 0,
    toggleLevel: (lvl: DecisionLevel) =>
      params.onLevelsChange(levels.includes(lvl) ? levels.filter((x) => x !== lvl) : [...levels, lvl]),
    toggleRisk: (rk: RiskLevel) =>
      params.onRisksChange(risks.includes(rk) ? risks.filter((x) => x !== rk) : [...risks, rk]),
    resetAllFilters,
    resetFiltersAndQuery: () => { params.onQueryChange(""); resetAllFilters(); params.onScopeChange("active"); },
    toggleArchive: () => { if (scope === "all") params.onScopeChange("active"); setArchiveOpen((v) => !v); },
    loadMoreArchive: () => setArchiveLimit((n) => n + ARCHIVE_PAGE_SIZE),
  };
}

export type StreamSheetFilterState = ReturnType<typeof useStreamSheetFilters>;

export function StreamSheetFilterBars({
  filters,
  query,
  levels,
  risks,
  canClose,
  searchInputRef,
  onScopeChange,
  onQueryChange,
  onLevelsChange,
  onRisksChange,
  onFoldSheet,
  onCloseSheet,
}: {
  filters: StreamSheetFilterState;
  query: string;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  canClose: boolean;
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  onScopeChange: (s: StreamScope) => void;
  onQueryChange: (q: string) => void;
  onLevelsChange: (next: DecisionLevel[]) => void;
  onRisksChange: (next: RiskLevel[]) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  return (
    <>
      <StreamHeaderBar
        internalPendingTotal={filters.internalPendingTotal}
        pendingOnly={filters.pendingOnly}
        filterOpen={filters.filterOpen}
        onFilterOpenChange={filters.setFilterOpen}
        activeFilterCount={filters.activeFilterCount}
        hasActiveFilters={filters.hasActiveFilters}
        originFilter={filters.originFilter}
        onOriginFilterChange={filters.setOriginFilter}
        levels={levels}
        risks={risks}
        discrepancyOnly={filters.discrepancyOnly}
        canClose={canClose}
        onScopeChange={onScopeChange}
        onToggleLevel={filters.toggleLevel}
        onToggleRisk={filters.toggleRisk}
        onToggleDiscrepancyOnly={() => filters.setDiscrepancyOnly((v) => !v)}
        onResetAllFilters={filters.resetAllFilters}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />
      <StreamSearchBar
        searchInputRef={searchInputRef}
        query={query}
        onQueryChange={onQueryChange}
        hasActiveFilters={filters.hasActiveFilters}
        pendingOnly={filters.pendingOnly}
        originFilter={filters.originFilter}
        levels={levels}
        risks={risks}
        discrepancyOnly={filters.discrepancyOnly}
        onScopeChange={onScopeChange}
        onOriginFilterChange={filters.setOriginFilter}
        onLevelsChange={onLevelsChange}
        onRisksChange={onRisksChange}
        onClearDiscrepancy={() => filters.setDiscrepancyOnly(false)}
      />
    </>
  );
}

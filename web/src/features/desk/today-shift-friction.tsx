import { CheckCircle2, Flame, Layers, Plus } from "lucide-react";
import * as React from "react";
import { getOptimizationMetrics } from "@/api/generated/desk";
import type { FrictionRow } from "@/api/generated/model/frictionRow";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { C4Node } from "@/data/mock-desk-types";
import {
  type ActivityFrictionInput,
  type ActivityWindowKey,
  formatClockHM,
} from "@/lib/activity-timeline";
import { getLocale, type Locale, useLocale } from "@/lib/i18n";
import { extractAffectedPlanContext, type RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import {
  FRICTION_COPY,
  type FrictionCopy,
  type ShiftFrictionCategory,
} from "./today-shift-friction-copy";

export { FRICTION_COPY, type FrictionCopy, type ShiftFrictionCategory };

export interface CoordinatorFrictionReport {
  id?: number; task_key?: string; part_key?: string; category: string;
  severity?: string; summary: string; suggestion?: string; created_at?: string; status?: string;
  count?: number; source?: "optimization" | "report";
}

export interface FrictionC4Ref { id: string; label: string; }

export interface ShiftFrictionHotspot {
  id: string; category: ShiftFrictionCategory; c4Component: FrictionC4Ref | null;
  count: number; tasks: string[]; summaries: string[]; suggestions: string[]; latestTs: number;
}

export interface ShiftFrictionCategoryStat { category: ShiftFrictionCategory; count: number; share: number; }
export interface ShiftFrictionSummary { totalEvents: number; categories: ShiftFrictionCategoryStat[]; hotspots: ShiftFrictionHotspot[]; }
export interface FrictionTaskDraft { title: string; body: string; category: ShiftFrictionCategory; c4ComponentId?: string; tasks: string[]; }
export type ShiftFrictionC4Source = readonly C4Node[] | RealityGraph;

const CATEGORY_PRIORITY: Record<ShiftFrictionCategory, number> = {
  failed_run: 0, test_guard: 1, spec_test_conflict: 2, return: 3, waiver: 4, pending_review: 5, other: 6,
};

const CATEGORY_ORDER: readonly ShiftFrictionCategory[] = [
  "failed_run", "test_guard", "spec_test_conflict", "return", "waiver", "pending_review", "other",
];

function normalizeFrictionCategory(raw: string): ShiftFrictionCategory | null {
  const cleaned = raw.trim().toLowerCase();
  if (!cleaned || cleaned === "none") return null;
  if (cleaned === "return" || cleaned === "returns") return "return";
  if (cleaned === "failed_run" || cleaned === "failed_runs") return "failed_run";
  if (cleaned === "test_guard" || cleaned === "test_guard_fail" || cleaned === "test_guard_fails") return "test_guard";
  if (cleaned === "spec_test_conflict") return "spec_test_conflict";
  if (cleaned === "waiver" || cleaned === "waivers") return "waiver";
  if (cleaned === "pending_review" || cleaned === "pending_reviews") return "pending_review";
  return "other";
}

function isRealityGraph(source?: ShiftFrictionC4Source): source is RealityGraph {
  return Boolean(source && !Array.isArray(source) && "nodesById" in source && "c4Nodes" in source);
}

function normalizePath(raw: string): string {
  return raw.trim().replace(/^\.?\//, "").replace(/\/+$/, "");
}

function matchPathsToC4(paths: readonly string[], c4Nodes: readonly C4Node[]): FrictionC4Ref | null {
  let bestNode: C4Node | null = null;
  let bestLen = -1;
  for (const rawPath of paths) {
    const norm = normalizePath(rawPath);
    if (!norm) continue;
    for (const node of c4Nodes) {
      for (const cp of node.codePaths ?? []) {
        const normCp = normalizePath(cp);
        if (!normCp) continue;
        const matches = norm === normCp || norm.startsWith(`${normCp}/`) || normCp.startsWith(`${norm}/`);
        if (matches && normCp.length > bestLen) {
          bestLen = normCp.length;
          bestNode = node;
        }
      }
    }
  }
  return bestNode ? { id: bestNode.id, label: bestNode.label || bestNode.id } : null;
}

function resolveC4FromGraphAnchor(taskCode: string, graph: RealityGraph): FrictionC4Ref | null {
  for (const anchorId of [`task:${taskCode}`, `plan:${taskCode}`, `diff:${taskCode}`]) {
    for (const edge of graph.adjByNodeId.get(anchorId) ?? []) {
      const other = graph.nodesById.get(edge.from === anchorId ? edge.to : edge.from);
      if (other?.kind === "c4_component") {
        const id = other.id.replace(/^c4:/, "");
        return { id, label: other.meta?.c4Node?.label || other.title || id };
      }
    }
  }
  return null;
}

function resolveC4ForTask(
  taskCode: string,
  entityByCode: ReadonlyMap<string, StreamEntity>,
  c4Source?: ShiftFrictionC4Source,
): FrictionC4Ref | null {
  if (!taskCode || !c4Source) return null;
  const upper = taskCode.toUpperCase();
  const entity = entityByCode.get(upper);
  if (isRealityGraph(c4Source)) {
    if (entity) {
      const affected = extractAffectedPlanContext(entity, c4Source).c4;
      if (affected.length > 0) return { id: affected[0].id, label: affected[0].label };
    }
    return resolveC4FromGraphAnchor(upper, c4Source);
  }
  if (!entity || c4Source.length === 0) return null;
  const byId = new Map(c4Source.map((node) => [node.id.toLowerCase(), node]));
  for (const compId of entity.oobCommit?.affectedC4 ?? []) {
    const found = byId.get(compId.trim().toLowerCase());
    if (found) return { id: found.id, label: found.label || found.id };
  }
  const allPaths = [...entity.paths, ...entity.parts.flatMap((p) => p.paths ?? []), ...(entity.oobCommit?.files ?? [])];
  const matched = matchPathsToC4(allPaths, c4Source);
  if (matched) return matched;
  const area = entity.systemArea?.trim().toLowerCase();
  if (!area) return null;
  const found = c4Source.find((n) => n.id.toLowerCase() === area || n.label.toLowerCase() === area);
  return found ? { id: found.id, label: found.label || found.id } : null;
}

interface NormalizedFrictionEvent {
  category: ShiftFrictionCategory; rawKind: string; task: string; summary: string; suggestion: string; ts: number; count: number;
}

function parseIsoTs(raw?: string): number {
  const ms = raw ? Date.parse(raw) : Number.NaN;
  return Number.isFinite(ms) ? Math.floor(ms / 1000) : 0;
}

function collectTimelineCategories(friction: ActivityFrictionInput | null | undefined): Set<ShiftFrictionCategory> {
  const categories = new Set<ShiftFrictionCategory>();
  if (!friction) return categories;
  for (const item of friction.items ?? []) {
    const cat = normalizeFrictionCategory(item.kind);
    if (cat) categories.add(cat);
  }
  if (friction.returns > 0) categories.add("return");
  if (friction.failed_runs > 0) categories.add("failed_run");
  if (friction.test_guard_fails > 0) categories.add("test_guard");
  if (friction.waivers > 0) categories.add("waiver");
  if (friction.pending_reviews > 0) categories.add("pending_review");
  return categories;
}

function collectEvents(
  friction: ActivityFrictionInput | null | undefined,
  reports?: readonly CoordinatorFrictionReport[],
): NormalizedFrictionEvent[] {
  const events: NormalizedFrictionEvent[] = [];
  const seen = new Set<string>();
  const timelineCategories = collectTimelineCategories(friction);
  for (const item of friction?.items ?? []) {
    const category = normalizeFrictionCategory(item.kind);
    if (!category) continue;
    const task = (item.task ?? "").trim().toUpperCase();
    const summary = (item.summary ?? "").trim();
    events.push({ category, rawKind: item.kind.trim(), task, summary, suggestion: "", ts: item.ts || 0, count: 1 });
    seen.add(`${category}|${task}|${summary.toLowerCase()}`);
  }
  for (const report of reports ?? []) {
    const category = normalizeFrictionCategory(report.category);
    if (!category) continue;
    if (report.source === "optimization" && timelineCategories.has(category)) continue;
    const task = (report.task_key ?? "").trim().toUpperCase();
    const summary = (report.summary ?? "").trim();
    const dedupeKey = `${category}|${task}|${summary.toLowerCase()}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);
    const weight = Math.max(1, Math.floor(report.count ?? 1));
    events.push({
      category, rawKind: report.category.trim(), task, summary,
      suggestion: (report.suggestion ?? "").trim(), ts: parseIsoTs(report.created_at), count: weight,
    });
  }
  return events;
}

function isInformativeSummary(summary: string, rawKind: string, category: ShiftFrictionCategory): boolean {
  if (!summary) return false;
  const lower = summary.toLowerCase();
  return lower !== rawKind.toLowerCase() && lower !== category;
}

function addDeltaHotspots(
  friction: ActivityFrictionInput | null | undefined,
  categoryTotals: Map<ShiftFrictionCategory, number>,
  groups: Map<string, ShiftFrictionHotspot>,
): void {
  if (!friction) return;
  const counterPairs: Array<[ShiftFrictionCategory, number]> = [
    ["return", friction.returns], ["failed_run", friction.failed_runs], ["test_guard", friction.test_guard_fails],
    ["waiver", friction.waivers], ["pending_review", friction.pending_reviews],
  ];
  for (const [category, reportedCount] of counterPairs) {
    const safeCount = Math.max(0, Math.floor(reportedCount || 0));
    const current = categoryTotals.get(category) ?? 0;
    if (safeCount <= current) continue;
    categoryTotals.set(category, safeCount);
    const key = `${category}::`;
    const existing = groups.get(key);
    if (existing) existing.count += safeCount - current;
    else groups.set(key, { id: key, category, c4Component: null, count: safeCount - current, tasks: [], summaries: [], suggestions: [], latestTs: 0 });
  }
}

export function aggregateShiftFriction(
  friction: ActivityFrictionInput | null | undefined,
  entities?: readonly StreamEntity[],
  c4Nodes?: ShiftFrictionC4Source,
  reports?: readonly CoordinatorFrictionReport[],
): ShiftFrictionSummary {
  const entityByCode = new Map<string, StreamEntity>();
  for (const entity of entities ?? []) {
    if (entity.code) entityByCode.set(entity.code.trim().toUpperCase(), entity);
  }
  const groups = new Map<string, ShiftFrictionHotspot>();
  const categoryTotals = new Map<ShiftFrictionCategory, number>();
  for (const ev of collectEvents(friction, reports)) {
    categoryTotals.set(ev.category, (categoryTotals.get(ev.category) ?? 0) + ev.count);
    const c4 = resolveC4ForTask(ev.task, entityByCode, c4Nodes);
    const key = `${ev.category}::${c4?.id ?? ""}`;
    let group = groups.get(key);
    if (!group) {
      group = { id: key, category: ev.category, c4Component: c4, count: 0, tasks: [], summaries: [], suggestions: [], latestTs: 0 };
      groups.set(key, group);
    }
    group.count += ev.count;
    if (ev.ts > group.latestTs) group.latestTs = ev.ts;
    if (ev.task && !group.tasks.includes(ev.task)) group.tasks.push(ev.task);
    if (isInformativeSummary(ev.summary, ev.rawKind, ev.category) && !group.summaries.includes(ev.summary)) group.summaries.push(ev.summary);
    if (ev.suggestion && !group.suggestions.includes(ev.suggestion)) group.suggestions.push(ev.suggestion);
  }
  addDeltaHotspots(friction, categoryTotals, groups);

  let totalEvents = 0;
  for (const count of categoryTotals.values()) totalEvents += count;
  const categories = CATEGORY_ORDER
    .filter((category) => (categoryTotals.get(category) ?? 0) > 0)
    .map((category) => {
      const count = categoryTotals.get(category) ?? 0;
      return { category, count, share: totalEvents > 0 ? count / totalEvents : 0 };
    })
    .sort((a, b) => b.count - a.count || CATEGORY_PRIORITY[a.category] - CATEGORY_PRIORITY[b.category]);
  const hotspots = Array.from(groups.values()).sort(
    (a, b) => b.count - a.count || CATEGORY_PRIORITY[a.category] - CATEGORY_PRIORITY[b.category] || b.latestTs - a.latestTs || a.id.localeCompare(b.id),
  );
  return { totalEvents, categories, hotspots };
}

export function buildFrictionTaskDraft(group: ShiftFrictionHotspot, locale?: Locale): FrictionTaskDraft {
  const copy = FRICTION_COPY[locale ?? getLocale()] ?? FRICTION_COPY.en;
  const catLabel = copy.categories[group.category];
  const compTitle = group.c4Component ? ` ${copy.draftInComponent} ${group.c4Component.id}` : "";
  const title = `${copy.draftTitlePrefix}: ${catLabel}${compTitle}`.slice(0, 140);
  const lines: string[] = [
    `${copy.draftCategory}: ${catLabel} (${group.count})`,
    `${copy.draftComponent}: ${group.c4Component ? `${group.c4Component.label} (${group.c4Component.id})` : copy.unknownComponent}`,
  ];
  if (group.tasks.length > 0) lines.push(`${copy.draftTasks}: ${group.tasks.join(", ")}`);
  if (group.summaries.length > 0) lines.push("", `${copy.draftSignals}:`, ...group.summaries.slice(0, 5).map((s) => `- ${s}`));
  lines.push("", `${copy.draftRecommendation}: ${group.suggestions[0] || copy.recommendations[group.category]}`);
  return { title, body: lines.join("\n"), category: group.category, c4ComponentId: group.c4Component?.id, tasks: [...group.tasks] };
}

function categoryBadgeVariant(category: ShiftFrictionCategory): "danger" | "warning" | "info" | "neutral" {
  if (category === "failed_run" || category === "test_guard") return "danger";
  if (category === "return" || category === "spec_test_conflict" || category === "waiver") return "warning";
  return category === "pending_review" ? "info" : "neutral";
}

function categoryBarColorVar(category: ShiftFrictionCategory): string {
  if (category === "failed_run" || category === "test_guard") return "var(--danger-fg)";
  if (category === "return" || category === "spec_test_conflict" || category === "waiver") return "var(--warning-fg)";
  return category === "pending_review" ? "var(--info-fg)" : "var(--muted-foreground)";
}

export function mapOptimizationRows(
  rows: readonly FrictionRow[] | null | undefined,
): CoordinatorFrictionReport[] {
  const out: CoordinatorFrictionReport[] = [];
  for (const row of rows ?? []) {
    const rawCat = row.code?.trim() || row.kind?.trim() || "";
    if (!rawCat || row.events <= 0) continue;
    const summary = [row.target, row.code].map((s) => (s ?? "").trim()).filter(Boolean).join(" · ") || rawCat;
    out.push({
      category: rawCat,
      summary,
      count: Math.max(1, Math.floor(row.events)),
      source: "optimization",
    });
  }
  return out;
}

function useLiveFrictionReports(isLive: boolean, windowKey: ActivityWindowKey): CoordinatorFrictionReport[] {
  const [reports, setReports] = React.useState<CoordinatorFrictionReport[]>([]);
  React.useEffect(() => {
    if (!isLive) {
      setReports([]);
      return;
    }
    const controller = new AbortController();
    let active = true;
    getOptimizationMetrics({ window: windowKey }, { signal: controller.signal })
      .then((res) => { if (active) setReports(mapOptimizationRows(res?.top_friction)); })
      .catch(() => { /* Fail-safe: silently fall back to timeline.friction. */ });
    return () => { active = false; controller.abort(); };
  }, [isLive, windowKey]);
  return reports;
}

function FrictionHotspotRow(props: {
  group: ShiftFrictionHotspot; copy: FrictionCopy; locale: Locale;
  onSelectTask: (code: string) => void; onCreateFrictionTask?: (draft: FrictionTaskDraft) => void;
}) {
  const { group, copy, locale, onSelectTask, onCreateFrictionTask } = props;
  return (
    <li data-friction-hotspot={group.id} className="rounded-xl border border-border-subtle/80 bg-surface-subtle/40 px-3 py-2.5 text-[11.5px]">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <Badge variant={categoryBadgeVariant(group.category)} className="text-[10px]">
            {copy.categories[group.category]}
          </Badge>
          {group.c4Component && (
            <span data-friction-c4={group.c4Component.id} className="inline-flex h-5 items-center gap-1 rounded-md border border-c4-border bg-c4-bg px-1.5 font-mono text-[10.5px] font-medium text-c4-fg">
              <Layers className="size-2.5 shrink-0" />
              {group.c4Component.label}
            </span>
          )}
          <Badge variant="neutral" mono className="text-[10.5px]">{group.count}</Badge>
        </div>
        <Button
          variant="outline" size="xs" data-friction-create-task={group.id}
          disabled={!onCreateFrictionTask}
          onClick={() => onCreateFrictionTask?.(buildFrictionTaskDraft(group, locale))}
          className="h-6 gap-1 px-2 text-[11px]"
        >
          <Plus className="size-3" />
          {copy.createTask}
        </Button>
      </div>
      {(group.tasks.length > 0 || group.latestTs > 0) && (
        <div className="mt-1.5 flex items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap gap-1">
            {group.tasks.map((taskKey) => (
              <button
                key={taskKey} type="button" onClick={() => onSelectTask(taskKey)}
                className="rounded border border-border-subtle bg-surface px-1.5 py-0 font-mono text-[10.5px] font-medium text-info-fg hover:bg-surface-hover cursor-pointer"
              >
                {taskKey}
              </button>
            ))}
          </div>
          {group.latestTs > 0 && (
            <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">{formatClockHM(group.latestTs)}</span>
          )}
        </div>
      )}
      {group.summaries[0] && (
        <div className="mt-1 line-clamp-2 text-[11px] text-muted-foreground">{group.summaries[0]}</div>
      )}
    </li>
  );
}

export interface TodayShiftFrictionProps {
  friction: ActivityFrictionInput;
  isLive?: boolean;
  windowKey?: ActivityWindowKey;
  entities?: readonly StreamEntity[];
  realityGraph?: RealityGraph;
  c4Nodes?: readonly C4Node[];
  reports?: readonly CoordinatorFrictionReport[];
  onSelectTask: (code: string) => void;
  onCreateFrictionTask?: (draft: FrictionTaskDraft) => void;
}

export function TodayShiftFriction({
  friction, isLive = false, windowKey = "24h", entities, realityGraph, c4Nodes, reports, onSelectTask, onCreateFrictionTask,
}: TodayShiftFrictionProps) {
  const [locale] = useLocale();
  const copy = FRICTION_COPY[locale] ?? FRICTION_COPY.en;
  const liveReports = useLiveFrictionReports(isLive, windowKey);
  const mergedReports = React.useMemo(
    () => (reports && reports.length > 0 ? [...reports, ...liveReports] : liveReports),
    [reports, liveReports],
  );
  const c4Source = realityGraph ?? c4Nodes;
  const summary = React.useMemo(
    () => aggregateShiftFriction(friction, entities, c4Source, mergedReports),
    [friction, entities, c4Source, mergedReports],
  );

  return (
    <section data-today-friction-card="true" className="rounded-2xl border border-border-subtle bg-surface/90 p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Flame className="size-4 shrink-0 text-muted-foreground" />
          <h3 className="truncate text-[13.5px] font-semibold tracking-tight text-foreground">{copy.title}</h3>
        </div>
        <Badge variant={summary.totalEvents > 0 ? "warning" : "success"} mono className="text-[11px]">
          {summary.totalEvents}
        </Badge>
      </div>
      {summary.totalEvents === 0 ? (
        <div data-friction-empty="true" className="flex items-start gap-2.5 rounded-xl border border-border-subtle bg-surface-subtle/60 px-3 py-2.5">
          <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-success-fg" />
          <div className="min-w-0">
            <div className="text-[12px] font-medium text-foreground">{copy.emptyTitle}</div>
            <p className="mt-0.5 text-[11.5px] text-muted-foreground">{copy.emptyDesc}</p>
          </div>
        </div>
      ) : (
        <div className="space-y-3">
          <div data-friction-bar="true" className="flex h-1.5 w-full overflow-hidden rounded-full bg-surface-subtle">
            {summary.categories.map((stat) => (
              <div
                key={stat.category}
                title={`${copy.categories[stat.category]}: ${stat.count}`}
                style={{ width: `${Math.max(4, Math.round(stat.share * 100))}%`, backgroundColor: categoryBarColorVar(stat.category) }}
                className="h-full first:rounded-l-full last:rounded-r-full"
              />
            ))}
          </div>
          <div className="grid grid-cols-2 gap-1.5 text-[11.5px]">
            {summary.categories.map((stat) => (
              <div key={stat.category} data-friction-category={stat.category} className="flex items-center justify-between gap-2 rounded-lg border border-border-subtle bg-surface-subtle/60 px-2.5 py-1.5">
                <span className="inline-flex min-w-0 items-center gap-1.5 text-muted-foreground">
                  <span aria-hidden="true" style={{ backgroundColor: categoryBarColorVar(stat.category) }} className="size-1.5 shrink-0 rounded-full" />
                  <span className="truncate">{copy.categories[stat.category]}</span>
                </span>
                <span className="font-mono font-semibold tabular-nums text-foreground">{stat.count}</span>
              </div>
            ))}
          </div>
          <div className="space-y-2">
            <div className="text-[11px] font-medium text-muted-foreground">{copy.topHotspots}</div>
            <ul data-friction-hotspots="true" className="space-y-2">
              {summary.hotspots.slice(0, 6).map((group) => (
                <FrictionHotspotRow
                  key={group.id} group={group} copy={copy} locale={locale}
                  onSelectTask={onSelectTask} onCreateFrictionTask={onCreateFrictionTask}
                />
              ))}
              {summary.hotspots.length > 6 && (
                <li className="pt-0.5"><Badge variant="neutral" mono className="text-[10px]">+{summary.hotspots.length - 6}</Badge></li>
              )}
            </ul>
          </div>
        </div>
      )}
    </section>
  );
}

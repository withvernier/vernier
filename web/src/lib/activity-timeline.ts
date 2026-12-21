export type ActivityWindowKey = "1h" | "6h" | "12h" | "24h";
export type ActivityRangePreset = ActivityWindowKey | "peak";

export interface ActivityRunInput {
  id: string;
  task: string;
  title?: string;
  part: string;
  holder: string;
  status: string;
  start_ts: number;
  end_ts?: number | null;
}

export interface ActivityCommitInput {
  sha: string;
  short_sha: string;
  ts: number;
  is_merge: boolean;
  subject: string;
  task?: string;
}

export interface ActivityFrictionItemInput {
  kind: string;
  task: string;
  part?: string;
  summary: string;
  ts: number;
}

export interface ActivityFrictionInput {
  returns: number;
  failed_runs: number;
  test_guard_fails: number;
  pending_reviews: number;
  waivers: number;
  total_events: number;
  items: ActivityFrictionItemInput[];
}

export interface ActivityTimelineInput {
  window: string;
  from: number;
  to: number;
  now: number;
  runs: ActivityRunInput[];
  commits: ActivityCommitInput[];
  friction: ActivityFrictionInput;
}

export interface TimelineBucket {
  ts: number;
  endTs: number;
  concurrentAgents: number;
  activeRuns: ActivityRunInput[];
  commitsWindow10m: number;
  commits: ActivityCommitInput[];
}

export interface HourlyDeliveryRow {
  hourStartTs: number;
  hourEndTs: number;
  label: string;
  total: number;
  nonMerge: number;
  merge: number;
  tasks: string[];
  highlights: string[];
}

export interface ActivityTimelineKPI {
  wallMinutes: number;
  agentMinutes: number;
  effectiveParallelism: number;
  peakConcurrency: number;
  peakTs: number | null;
  peakWindowFrom: number | null;
  peakWindowTo: number | null;
  totalCommits: number;
  nonMergeCommits: number;
  mergeCommits: number;
  activeNowCount: number;
}

export interface ActivityTimelineModel {
  from: number;
  to: number;
  now: number;
  bucketSeconds: number;
  buckets: TimelineBucket[];
  maxAgents: number;
  maxCommits10m: number;
  kpi: ActivityTimelineKPI;
  hourlyRows: HourlyDeliveryRow[];
}

export interface TimestampSample {
  ts: number;
  concurrentAgents: number;
  activeRuns: ActivityRunInput[];
  commitsWindow10m: number;
  commits: ActivityCommitInput[];
}

interface ClampedRun {
  run: ActivityRunInput;
  start: number;
  end: number;
  isOpen: boolean;
}

const COMMIT_HALF_WINDOW_SEC = 300;
const PEAK_ZOOM_HALF_SEC = 1800;

function pad2(n: number): string {
  return n < 10 ? `0${n}` : `${n}`;
}

export function formatClockHMS(ts: number): string {
  const d = new Date(ts * 1000);
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

export function formatClockHM(ts: number): string {
  const d = new Date(ts * 1000);
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

export function defaultBucketSecondsForSpan(spanSeconds: number): number {
  if (spanSeconds <= 3600) return 30;
  if (spanSeconds <= 6 * 3600) return 60;
  if (spanSeconds <= 14 * 3600) return 120;
  return 300;
}

function clampRunsToRange(
  runs: readonly ActivityRunInput[],
  from: number,
  to: number,
  now: number,
): ClampedRun[] {
  const result: ClampedRun[] = [];
  for (const run of runs) {
    const isOpen = run.end_ts === null || run.end_ts === undefined;
    const rawEnd = isOpen ? now : run.end_ts!;
    if (rawEnd < from || run.start_ts > to) continue;
    const start = Math.max(run.start_ts, from);
    const end = Math.max(start, Math.min(rawEnd, to));
    result.push({ run, start, end, isOpen });
  }
  return result;
}

function isRunActiveAt(item: ClampedRun, ts: number): boolean {
  if (ts < item.start) return false;
  if (item.start === item.end) return ts === item.start;
  if (item.isOpen) return ts <= item.end;
  return ts < item.end;
}

function activeRunsAt(clamped: readonly ClampedRun[], ts: number): ActivityRunInput[] {
  const active: ActivityRunInput[] = [];
  for (const item of clamped) {
    if (isRunActiveAt(item, ts)) active.push(item.run);
  }
  return active;
}

function computeUnionWallSeconds(clamped: readonly ClampedRun[]): number {
  if (clamped.length === 0) return 0;
  const intervals = clamped
    .map((c) => [c.start, c.end] as const)
    .sort((a, b) => a[0] - b[0] || a[1] - b[1]);
  let total = 0;
  let curStart = intervals[0][0];
  let curEnd = intervals[0][1];
  for (let i = 1; i < intervals.length; i += 1) {
    const [s, e] = intervals[i];
    if (s <= curEnd) {
      if (e > curEnd) curEnd = e;
    } else {
      total += curEnd - curStart;
      curStart = s;
      curEnd = e;
    }
  }
  total += curEnd - curStart;
  return total;
}

function findExactPeak(clamped: readonly ClampedRun[]): { peakConcurrency: number; peakTs: number | null } {
  if (clamped.length === 0) return { peakConcurrency: 0, peakTs: null };
  // Process ends (-1) before starts (+1) at identical timestamps for half-open [start, end).
  const events: Array<{ ts: number; delta: number }> = [];
  for (const c of clamped) {
    events.push({ ts: c.start, delta: 1 });
    const endTs = c.start === c.end ? c.end + 1 : c.end;
    events.push({ ts: endTs, delta: -1 });
  }
  events.sort((a, b) => a.ts - b.ts || a.delta - b.delta);

  let current = 0;
  let peakConcurrency = 0;
  let peakTs: number | null = null;
  for (const ev of events) {
    current += ev.delta;
    if (current > peakConcurrency) {
      peakConcurrency = current;
      peakTs = ev.ts;
    }
  }
  return { peakConcurrency, peakTs };
}

function commitsInRollingWindow(
  commits: readonly ActivityCommitInput[],
  centerTs: number,
  halfWindowSec = COMMIT_HALF_WINDOW_SEC,
): ActivityCommitInput[] {
  const minTs = centerTs - halfWindowSec;
  const maxTs = centerTs + halfWindowSec;
  return commits.filter((c) => c.ts >= minTs && c.ts <= maxTs);
}

function buildHourlyRows(commits: readonly ActivityCommitInput[]): HourlyDeliveryRow[] {
  if (commits.length === 0) return [];
  const byHour = new Map<number, ActivityCommitInput[]>();
  for (const commit of commits) {
    const d = new Date(commit.ts * 1000);
    d.setMinutes(0, 0, 0);
    const hourStartTs = Math.floor(d.getTime() / 1000);
    const list = byHour.get(hourStartTs);
    if (list) list.push(commit);
    else byHour.set(hourStartTs, [commit]);
  }

  return Array.from(byHour.entries())
    .sort((a, b) => a[0] - b[0])
    .map(([hourStartTs, list]) => {
      const hourDate = new Date(hourStartTs * 1000);
      const hh = pad2(hourDate.getHours());
      const tasks: string[] = [];
      const seenTasks = new Set<string>();
      const highlights: string[] = [];
      let merge = 0;
      for (const c of list) {
        if (c.is_merge) merge += 1;
        if (c.task && !seenTasks.has(c.task)) {
          seenTasks.add(c.task);
          tasks.push(c.task);
        }
        const trimmed = c.subject.trim();
        if (trimmed && highlights.length < 3 && !c.is_merge) {
          highlights.push(trimmed);
        }
      }
      if (highlights.length === 0) {
        for (const c of list.slice(0, 2)) {
          const trimmed = c.subject.trim();
          if (trimmed) highlights.push(trimmed);
        }
      }
      return {
        hourStartTs,
        hourEndTs: hourStartTs + 3599,
        label: `${hh}:00–${hh}:59`,
        total: list.length,
        nonMerge: list.length - merge,
        merge,
        tasks,
        highlights,
      };
    });
}

export function buildActivityTimeline(
  data: ActivityTimelineInput,
  bucketSeconds?: number,
  viewRange?: { from: number; to: number },
): ActivityTimelineModel {
  const from = Math.floor(viewRange?.from ?? data.from);
  const to = Math.max(from, Math.floor(viewRange?.to ?? data.to));
  const now = Math.floor(data.now || to);
  const span = Math.max(1, to - from);
  const step = Math.max(10, Math.floor(bucketSeconds ?? defaultBucketSecondsForSpan(span)));

  const clampedRuns = clampRunsToRange(data.runs ?? [], from, to, now);
  const commitsInRange = (data.commits ?? [])
    .filter((c) => c.ts >= from && c.ts <= to)
    .sort((a, b) => a.ts - b.ts || a.sha.localeCompare(b.sha));

  const buckets: TimelineBucket[] = [];
  let maxAgents = 0;
  let maxCommits10m = 0;

  for (let bStart = from; bStart <= to; bStart += step) {
    const bEnd = Math.min(to, bStart + step);
    const probePoints = [bStart];
    for (const item of clampedRuns) {
      if (item.start > bStart && item.start < bEnd) {
        probePoints.push(item.start);
      }
    }
    let bestRuns = activeRunsAt(clampedRuns, bStart);
    for (let i = 1; i < probePoints.length; i += 1) {
      const candidate = activeRunsAt(clampedRuns, probePoints[i]);
      if (candidate.length > bestRuns.length) bestRuns = candidate;
    }

    const midTs = Math.floor((bStart + bEnd) / 2);
    const rollingCommits = commitsInRollingWindow(data.commits ?? [], midTs);
    if (bestRuns.length > maxAgents) maxAgents = bestRuns.length;
    if (rollingCommits.length > maxCommits10m) maxCommits10m = rollingCommits.length;

    buckets.push({
      ts: bStart,
      endTs: bEnd,
      concurrentAgents: bestRuns.length,
      activeRuns: bestRuns,
      commitsWindow10m: rollingCommits.length,
      commits: rollingCommits,
    });
    if (bEnd >= to) break;
  }

  const agentSeconds = clampedRuns.reduce((sum, item) => sum + (item.end - item.start), 0);
  const wallSeconds = computeUnionWallSeconds(clampedRuns);
  const agentMinutes = agentSeconds / 60;
  const wallMinutes = wallSeconds / 60;
  const effectiveParallelism = wallMinutes > 0 ? agentMinutes / wallMinutes : 0;
  const { peakConcurrency, peakTs } = findExactPeak(clampedRuns);

  let peakWindowFrom: number | null = null;
  let peakWindowTo: number | null = null;
  if (peakTs !== null) {
    peakWindowFrom = Math.max(data.from, peakTs - PEAK_ZOOM_HALF_SEC);
    peakWindowTo = Math.min(data.to, peakTs + PEAK_ZOOM_HALF_SEC);
    if (peakWindowTo - peakWindowFrom < 600) {
      peakWindowFrom = data.from;
      peakWindowTo = data.to;
    }
  }

  const mergeCommits = commitsInRange.filter((c) => c.is_merge).length;
  const activeNowCount = (data.runs ?? []).filter(
    (r) => r.end_ts === null || r.end_ts === undefined,
  ).length;

  return {
    from,
    to,
    now,
    bucketSeconds: step,
    buckets,
    maxAgents,
    maxCommits10m,
    kpi: {
      wallMinutes,
      agentMinutes,
      effectiveParallelism,
      peakConcurrency,
      peakTs,
      peakWindowFrom,
      peakWindowTo,
      totalCommits: commitsInRange.length,
      nonMergeCommits: commitsInRange.length - mergeCommits,
      mergeCommits,
      activeNowCount,
    },
    hourlyRows: buildHourlyRows(commitsInRange),
  };
}

export function sampleAtTimestamp(
  data: ActivityTimelineInput,
  ts: number,
): TimestampSample {
  const clampedTs = Math.max(data.from, Math.min(data.to, Math.floor(ts)));
  const clampedRuns = clampRunsToRange(data.runs ?? [], data.from, data.to, data.now || data.to);
  const activeRuns = activeRunsAt(clampedRuns, clampedTs);
  const commits = commitsInRollingWindow(data.commits ?? [], clampedTs);
  return {
    ts: clampedTs,
    concurrentAgents: activeRuns.length,
    activeRuns,
    commitsWindow10m: commits.length,
    commits,
  };
}

import { QueryClient, QueryClientContext, useQueries } from "@tanstack/react-query";
import { AlertTriangle } from "lucide-react";
import { type ReactNode, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { RawIntentDriftAdvisory, RawTask } from "@/api/desk/types";
import { getGetTaskDetailQueryOptions } from "@/api/generated/desk";
import { parseTaskKey } from "@/lib/task-prefix";
import type { Dispatch, Waiting } from "./types";

const MAX_WAVE_TASK_LOOKUPS = 10;
const INERT_QUERY_CLIENT = new QueryClient();

function selectTaskPlans(pending: Dispatch[], waiting: Waiting[]) {
  const plans = new Map<string, number>();
  const add = (task: string, part: string, plan: number) => {
    const key = task.trim().toUpperCase();
    if (!parseTaskKey(key) || !part || !Number.isSafeInteger(plan) || plan <= 0) return;
    const previous = plans.get(key);
    if (previous !== undefined || plans.size < MAX_WAVE_TASK_LOOKUPS) {
      plans.set(key, Math.max(plan, previous ?? 0));
    }
  };
  // Reserve room for the visible waiting rows even in waves with many pending dispatches.
  for (const w of waiting) add(w.task, w.part, w.plan);
  for (const d of pending) add(d.task_key, d.part_key, d.plan_version);
  return plans;
}

function taskDetail(raw: unknown): RawTask | undefined {
  return raw && typeof raw === "object" ? (raw as RawTask) : undefined;
}

interface WavePart {
  taskKey: string;
  part: string;
  plan: number;
  taskId?: string;
}

export function useWaveIntentAdvisories(pending: Dispatch[], waiting: Waiting[], enabled: boolean) {
  const client = useContext(QueryClientContext);
  const plans = useMemo(
    () => enabled && client ? selectTaskPlans(pending, waiting) : new Map<string, number>(),
    [client, enabled, pending, waiting],
  );
  const entries = Array.from(plans);
  const queries = useQueries({
    queries: entries.map(([key, plan]) => getGetTaskDetailQueryOptions(key, {
      query: {
        retry: false,
        staleTime: (query) => {
          const cachedPlan = taskDetail(query.state.data?.task)?.plan;
          return cachedPlan != null && cachedPlan < plan ? 0 : 10_000;
        },
      },
    })),
  }, client ?? INERT_QUERY_CLIENT);
  const [refresh, setRefresh] = useState(0);
  const previous = useRef({ plans, refresh });

  useEffect(() => {
    const last = previous.current;
    previous.current = { plans, refresh };
    if (!client) return;
    for (const [key, plan] of plans) {
      const oldPlan = last.plans.get(key);
      const { queryKey } = getGetTaskDetailQueryOptions(key);
      const cached = client.getQueryData(queryKey);
      const cachedPlan = taskDetail(cached?.task)?.plan;
      if (last.refresh !== refresh ||
        (oldPlan !== undefined && oldPlan < plan && (cachedPlan == null || cachedPlan < plan))) {
        const filters = { queryKey, exact: true };
        void client.cancelQueries(filters).then(() => client.invalidateQueries(filters));
      }
    }
  }, [client, plans, refresh]);

  const details = new Map(entries.map(([key], index) => {
    const query = queries[index];
    return [key, query?.isSuccess ? taskDetail(query.data.task) : undefined] as const;
  }));
  return {
    refresh: () => setRefresh((count) => count + 1),
    forPart: ({ taskKey, taskId, part, plan }: WavePart) => {
      const key = taskKey.trim().toUpperCase();
      const detail = details.get(key);
      if (plans.get(key) !== plan || !detail?.id ||
        detail.number !== parseTaskKey(key) || (taskId && detail.id !== taskId) ||
        detail.plan !== plan || !Array.isArray(detail.intent_drift_advisories)) return [];
      return detail.intent_drift_advisories.filter((advisory) =>
        advisory?.task_id === detail.id && advisory.part === part && advisory.plan_rev === plan);
    },
  };
}

const ADVISORY_LABELS = new Map([
  ["intent_drift_companion_path", "Review companion paths"],
  ["intent_drift_check_gap", "Review check coverage"],
  ["intent_drift_risk", "Elevated drift risk"],
]);

function advisorySummary(advisory: RawIntentDriftAdvisory, label: string) {
  const counts = Number.isSafeInteger(advisory.affected_tasks) &&
    Number.isSafeInteger(advisory.sample_tasks) && advisory.sample_tasks > 0
    ? ` · ${advisory.affected_tasks}/${advisory.sample_tasks} tasks`
    : "";
  const score = advisory.code === "intent_drift_risk" && Number.isSafeInteger(advisory.score)
    ? ` · ${advisory.score}/100`
    : "";
  return label + score + counts;
}

export function WaveIntentAdvisories({ advisories }: { advisories: RawIntentDriftAdvisory[] }) {
  const summaries = new Map<string, ReactNode>();
  for (const advisory of advisories) {
    const label = ADVISORY_LABELS.get(advisory.code);
    if (!label || summaries.has(advisory.code)) continue;
    summaries.set(advisory.code, (
      <span key={advisory.code} title={[advisory.message, advisory.suggestion].filter(Boolean).join(" ")}>
        {advisorySummary(advisory, label)}
      </span>
    ));
  }
  if (!summaries.size) return null;
  return (
    <div data-wave-intent-advisory="true" className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-[10.5px] text-warning-fg">
      <span className="inline-flex items-center gap-1 font-medium">
        <AlertTriangle className="size-3" aria-hidden="true" />
        Intent Drift
      </span>
      {Array.from(summaries.values())}
    </div>
  );
}

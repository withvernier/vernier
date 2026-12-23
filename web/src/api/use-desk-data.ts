import * as React from "react";
import { useLocale } from "@/lib/i18n";
import { keepPreviousData } from "@tanstack/react-query";
import {
  getGetStateQueryKey,
  useGetClaims,
  useGetDaySummary,
  useGetKnowledge,
  useGetState,
} from "@/api/generated/desk";
import type { StateSnapshot, DaySummaryResponse } from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import { DeskConnectionError } from "./desk/network";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { resolveDefaultRepo } from "./desk/commands";
import { buildInitialDemoItems } from "./desk/demo";
import { DEFAULT_DESK_STATE_PARAMS } from "./desk/detail";
import { mapKnowledgeToDocs } from "./desk/knowledge";
import { mapSnapshotToLiveItems } from "./desk/snapshot";
import { getLiveFallbackPollMs, useDeskSync } from "./desk/sse";
import { useDeskMutations } from "./desk/use-desk-mutations";
import type {
  DataMode,
  DeskGraphInputs,
  DeskInboxItem,
  DeskTaskItem,
  RawDeskData,
} from "./desk/types";

export type {
  DataMode,
  DeskScenarioEvidence,
  DeskOpenSpecFile,
  DeskOptionImpact,
  DeskCriticalDetail,
  DeskItemRef,
  DeskTaskPartInput,
  DeskTaskPart,
  DeskTaskRun,
  DeskInputCheck,
  DeskResultRisk,
  DeskTaskItem,
  DeskGraphInputs,
  DeskInboxItem,
  DeskReviewItem,
} from "./desk/types";
export {
  buildClaimAttestPayloads,
  type ClaimAttestPayload,
} from "./desk/claims";
export {
  executeDecideItemsBatch,
  isConflictError,
  resolveDefaultRepo,
  type DeskMergeRequest,
} from "./desk/commands";
export { mapKnowledgeToDocs } from "./desk/knowledge";
export { mapSnapshotToLiveItems } from "./desk/snapshot";
export {
  DEFAULT_DESK_STATE_PARAMS,
  mergeLetterDetailIntoEntity,
  mergeReviewDetailIntoEntity,
  mergeTaskDetailIntoEntity,
  useHydratedSheetEntity,
  useLetterDetail,
  useReviewDetail,
  useTaskDetail,
} from "./desk/detail";
export {
  acquireSharedDeskEventSource,
  attachDeskSSE,
  getLiveFallbackPollMs,
  isDeskDetailQueryKey,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateKnowledgeForSSEKind,
  shouldInvalidateStateForSSEKind,
  SSE_FALLBACK_POLL_MS,
  subscribeDeskEvent,
  subscribeDeskEvents,
  type DeskEventSourceLike,
  type DeskEventSubscriptionHandlers,
  type DeskSSEInvalidationCallbacks,
} from "./desk/sse";

export interface ProjectBranchState {
  activeBranch: string;
  baseBranch: string;
  checkoutBranch: string;
  checkoutDirty: boolean;
}

export function resolveProjectBranchState(
  snap: StateSnapshot | undefined,
): ProjectBranchState {
  if (!snap) {
    return {
      activeBranch: "",
      baseBranch: "",
      checkoutBranch: "",
      checkoutDirty: false,
    };
  }
  const projectKey = snap.project?.trim() ?? "";
  const repoEntry =
    (projectKey ? snap.repos?.[projectKey] : undefined) ??
    Object.values(snap.repos ?? {})[0];
  const repoBranch = repoEntry?.Branch?.trim() ?? "";
  const baseBranch = snap.base_branch?.trim() || repoBranch || "";
  const activeBranch = snap.active_branch?.trim() || baseBranch || "";
  const checkoutBranch = snap.checkout_branch?.trim() || "";
  return {
    activeBranch,
    baseBranch,
    checkoutBranch,
    checkoutDirty: Boolean(snap.checkout_dirty),
  };
}

const EMPTY_MAPPED_LIVE: ReturnType<typeof mapSnapshotToLiveItems> = {
  items: [],
  reviews: [],
  tasks: [],
};
const EMPTY_KNOWLEDGE_DOCS: KnowledgeDoc[] = [];

export function resolveLiveQueryReady(mode: DataMode, hasData: boolean): boolean {
  return mode === "live" && hasData;
}

function applyDefaultBranchToMappedLive(
  mapped: ReturnType<typeof mapSnapshotToLiveItems>,
  defaultBranch: string,
) {
  if (!defaultBranch) return mapped;
  return {
    items: mapped.items.map((item) =>
      item.branch ? item : { ...item, branch: defaultBranch },
    ),
    reviews: mapped.reviews.map((review) =>
      review.branch ? review : { ...review, branch: defaultBranch },
    ),
    tasks: mapped.tasks.map((task) =>
      task.branch ? task : { ...task, branch: defaultBranch },
    ),
  };
}

const NON_RETRYABLE_STATUSES = new Set([400, 401, 403, 404, 409]);

export function shouldRetryDeskQuery(failureCount: number, error: unknown): boolean {
  if (failureCount >= 2 || error instanceof DeskConnectionError) return false;
  if (error instanceof DeskApiError && NON_RETRYABLE_STATUSES.has(error.status)) {
    return false;
  }
  return true;
}

function useDeskSnapshotMeta(snap: StateSnapshot | undefined) {
  const rev = React.useMemo(() => {
    const raw = (snap?.data ?? {}) as RawDeskData;
    return raw.rev ?? 0;
  }, [snap]);
  const projectName = React.useMemo(() => resolveProjectName(snap), [snap]);
  const projectId = React.useMemo(
    () => snap?.projectId || snap?.project || "",
    [snap],
  );
  const projects = React.useMemo(() => snap?.projects ?? [], [snap]);
  const defaultRepo = React.useMemo(() => resolveDefaultRepo(snap), [snap]);
  return { rev, projectName, projectId, projects, defaultRepo };
}

export function useDeskData(mode: DataMode) {
  const { demoItems, setDemoItems, demoKnowledgeDocs, demoTasks } =
    useDeskDemo(mode);

  const { sseConnected, invalidateAll, online, visible, authRequired } =
    useDeskSync(mode);
  const fallbackPollInterval = getLiveFallbackPollMs(mode, sseConnected, {
    online,
    visible,
    authRequired,
  });

  const { stateQuery, knowledgeQuery, daySummaryQuery, claimsQuery } =
    useLiveQueries(mode, fallbackPollInterval, !authRequired);

  // Keep stale data mounted across transient background refetch errors so open sheets never unmount.
  const liveReady = resolveLiveQueryReady(mode, Boolean(stateQuery.data));
  const liveLoading =
    mode === "live" && stateQuery.isPending && !stateQuery.data && !stateQuery.isError;

  const branchState = React.useMemo(
    () =>
      mode === "live"
        ? resolveProjectBranchState(stateQuery.data)
        : { activeBranch: "", baseBranch: "", checkoutBranch: "", checkoutDirty: false },
    [mode, stateQuery.data],
  );
  const resolvedLiveBranch = branchState.activeBranch || branchState.baseBranch;
  // The mapped snapshot includes formatted timestamps.
  const [locale] = useLocale();

  // Keep the empty inputs stable so demo and loading renders reuse the stream and graph.
  const mappedLive = React.useMemo(() => {
    if (!liveReady || !stateQuery.data) return EMPTY_MAPPED_LIVE;
    return applyDefaultBranchToMappedLive(
      mapSnapshotToLiveItems(stateQuery.data),
      resolvedLiveBranch,
    );
  }, [liveReady, stateQuery.data, resolvedLiveBranch, locale]);

  const inboxItems = mode === "live" ? mappedLive.items : demoItems;
  const liveReviews = mappedLive.reviews;

  const tasks = mode === "live" ? mappedLive.tasks : demoTasks;

  const knowledgeDocs = React.useMemo(() => {
    if (mode === "live") {
      if (knowledgeQuery.data) {
        return mapKnowledgeToDocs(knowledgeQuery.data);
      }
      return EMPTY_KNOWLEDGE_DOCS;
    }
    return demoKnowledgeDocs;
  }, [mode, knowledgeQuery.data, demoKnowledgeDocs]);

  const { rev, projectName, projectId, projects, defaultRepo } =
    useDeskSnapshotMeta(stateQuery.data);

  const activeRunsCount = React.useMemo(() => {
    const ds = daySummaryQuery.data as DaySummaryResponse | undefined;
    return ds?.active_runs?.length ?? 0;
  }, [daySummaryQuery.data]);

  const mutations = useDeskMutations({
    mode,
    snapshot: stateQuery.data,
    liveReady,
    rev,
    defaultRepo,
    invalidateAll,
    demoItems,
    setDemoItems,
  });

  const graphInputs = useGraphInputs(mode, knowledgeQuery, claimsQuery);

  return {
    inboxItems,
    liveReviews,
    tasks,
    daySummary: daySummaryQuery.data as DaySummaryResponse | undefined,
    knowledgeDocs,
    graphInputs,
    rev,
    projectName,
    projectId,
    projects,
    activeBranch: branchState.activeBranch,
    baseBranch: branchState.baseBranch,
    checkoutBranch: branchState.checkoutBranch,
    checkoutDirty: branchState.checkoutDirty,
    activeRunsCount,
    liveReady,
    liveLoading,
    liveError: mode === "live" && stateQuery.isError,
    isLoadingLive: mode === "live" && stateQuery.isFetching,
    ...mutations,
    sseConnected,
    refresh: invalidateAll,
  };
}

function useDeskDemo(mode: DataMode) {
  const [demoItems, setDemoItems] = React.useState<DeskInboxItem[]>([]);
  const [demoKnowledgeDocs, setDemoKnowledgeDocs] = React.useState<
    KnowledgeDoc[]
  >([]);
  const demoLoadedRef = React.useRef(false);

  // Lazy-load demo fixtures only when user switches to demo mode so live mode stays lean
  React.useEffect(() => {
    if (mode !== "demo" || demoLoadedRef.current) return;
    let cancelled = false;
    void import("@/data/mock-desk").then((mod) => {
      if (cancelled) return;
      demoLoadedRef.current = true;
      setDemoItems(buildInitialDemoItems(mod.INITIAL_INBOX_ITEMS));
      setDemoKnowledgeDocs(mod.MOCK_KNOWLEDGE_DOCS);
    });
    return () => {
      cancelled = true;
    };
  }, [mode]);

  const demoTasks = React.useMemo(() => mapDemoTasks(demoItems), [demoItems]);
  return { demoItems, setDemoItems, demoKnowledgeDocs, demoTasks };
}

function mapDemoTasks(demoItems: DeskInboxItem[]): DeskTaskItem[] {
  return demoItems
    .filter(
      (item) =>
        item.origin !== "external_human" && item.origin !== "external_ai",
    )
    .map((item, idx) => ({
      id: item.id,
      code: item.task,
      number: 281 - idx,
      title: item.title,
      kind: "work",
      parent: null,
      state: item.status === "approved" ? "evidence_complete" : "review",
      branch: item.branch || "main",
      risk: item.risk,
      parts: [
        {
          key: item.part || "R1",
          text: item.summary,
          body: item.body.join("\n\n"),
          state: item.status,
          paths: item.paths,
          requiredChecks: ["tsc --noEmit", "bun run build"],
          testGuardPassed: true,
        },
      ],
      runs:
        idx === 0
          ? [
              {
                id: 1,
                part: "R1",
                branch: item.branch || "feat/vrn-281",
                base: "main",
                root: ".worktrees/vrn-281",
              },
            ]
          : [],
      inputChecks: [],
      letters: item.threadLetters ?? [],
      history: item.timeline.map((t, i) => ({
        id: i + 1,
        key: item.part || null,
        decision: t.state === "done" ? "approve" : "",
        at: t.time,
        reason: t.label,
      })),
    }));
}

function useLiveQueries(
  mode: DataMode,
  fallbackPollInterval: number | false,
  canFetch = true,
) {
  const enabled = mode === "live" && canFetch;
  const retryDelay = (attempt: number) => Math.min(1_000 * 2 ** attempt, 4_000);

  const stateQuery = useGetState(DEFAULT_DESK_STATE_PARAMS, {
    query: {
      queryKey: getGetStateQueryKey(),
      enabled,
      retry: shouldRetryDeskQuery,
      retryDelay,
      staleTime: 10_000,
      refetchInterval: fallbackPollInterval,
      placeholderData: keepPreviousData,
    },
  });

  const knowledgeQuery = useGetKnowledge({
    query: {
      enabled,
      retry: shouldRetryDeskQuery,
      retryDelay,
      staleTime: 30_000,
      placeholderData: keepPreviousData,
    },
  });

  const daySummaryQuery = useGetDaySummary({
    query: {
      enabled,
      retry: shouldRetryDeskQuery,
      retryDelay,
      staleTime: 15_000,
      refetchInterval: fallbackPollInterval,
      placeholderData: keepPreviousData,
    },
  });

  const claimsQuery = useGetClaims(undefined, {
    query: {
      enabled,
      retry: shouldRetryDeskQuery,
      retryDelay,
      staleTime: 15_000,
      refetchInterval: fallbackPollInterval,
      placeholderData: keepPreviousData,
    },
  });

  return { stateQuery, knowledgeQuery, daySummaryQuery, claimsQuery };
}

function resolveProjectName(snap: StateSnapshot | undefined): string {
  if (!snap) return "vernier";
  const entry = snap.projects?.find(
    (p) => p.id === snap.projectId || p.id === snap.project,
  );
  if (entry?.name) return entry.name;
  const repoPath = Object.values(snap.repos ?? {})[0]?.Path;
  if (repoPath) {
    const base = repoPath.split("/").filter(Boolean).pop();
    if (base) return base;
  }
  const repoKey = Object.keys(snap.repos ?? {})[0];
  if (repoKey && !repoKey.startsWith("local-")) return repoKey;
  return snap.project && !snap.project.startsWith("local-")
    ? snap.project
    : "vernier";
}

function useGraphInputs(
  mode: DataMode,
  knowledgeQuery: ReturnType<typeof useLiveQueries>["knowledgeQuery"],
  claimsQuery: ReturnType<typeof useLiveQueries>["claimsQuery"],
) {
  return React.useMemo<DeskGraphInputs>(
    () => ({
      reflexion:
        mode === "live" && knowledgeQuery.data
          ? (knowledgeQuery.data.reflexion ?? null)
          : null,
      checklists:
        mode === "live" && knowledgeQuery.data
          ? (knowledgeQuery.data.checklists ?? {})
          : {},
      claims:
        mode === "live" && claimsQuery.data
          ? (claimsQuery.data.claims ?? [])
          : [],
    }),
    [mode, knowledgeQuery.data, claimsQuery.data],
  );
}

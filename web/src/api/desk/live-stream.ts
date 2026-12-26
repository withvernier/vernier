import { QueryClient, QueryClientContext, useQuery } from "@tanstack/react-query";
import * as React from "react";
import { z } from "zod";
import { buildDeskUrl, deskFetch, getDeskApiError } from "./http-helpers";

export const WORKSPACE_MODES = ["pair_live_thread", "plan_waves"] as const;
export type WorkspaceMode = (typeof WORKSPACE_MODES)[number];

export const LIVE_STREAM_TOPOLOGIES = ["local", "c1_remote"] as const;
export type LiveStreamTopology = (typeof LIVE_STREAM_TOPOLOGIES)[number];

export const LIVE_EVENT_KINDS = [
  "mode_phase",
  "tool_call",
  "write_blob",
  "checkpoint",
  "lease_state",
  "turning_point",
] as const;
export type LiveStreamEventKind = (typeof LIVE_EVENT_KINDS)[number];

const optionalString = z
  .string()
  .nullable()
  .transform((v) => {
    const trimmed = v?.trim();
    return trimmed ? trimmed : undefined;
  })
  .optional();

const stringArray = z
  .array(z.string())
  .nullable()
  .transform((v) => v ?? [])
  .optional()
  .default([]);

export const liveStreamLeaseSchema = z.object({
  active: z.boolean().default(false),
  hold_active: z.boolean().default(false),
  critical_status: optionalString,
  taint_blocked: z.boolean().default(false),
  lease_fingerprint: optionalString,
  phase: optionalString,
  part_state: optionalString,
  verdict: optionalString,
});
export type WorkerLiveStreamLease = z.infer<typeof liveStreamLeaseSchema>;

export const liveStreamPhaseSpanSchema = z.object({
  phase: z.string(),
  start_step: z.number().int().nonnegative().optional(),
  end_step: z.number().int().nonnegative().optional(),
});

export const liveStreamEpisodeSummarySchema = z.object({
  coverage: z.string().default("none"),
  current_phase: optionalString,
  total_steps: z.number().int().nonnegative().default(0),
  test_runs: z.number().int().nonnegative().default(0),
  test_runs_passed: z.number().int().nonnegative().default(0),
  test_runs_failed: z.number().int().nonnegative().default(0),
  edits_after_last_test: z.number().int().nonnegative().default(0),
  phases: z.array(liveStreamPhaseSpanSchema).nullable().optional().transform((v) => v ?? []),
  blind_edit_files: stringArray,
});
export type WorkerLiveStreamEpisodeSummary = z.infer<typeof liveStreamEpisodeSummarySchema>;

export const liveStreamCheckpointSchema = z.object({
  id: z.number().int().nonnegative(),
  seq: z.number().int().nonnegative(),
  base_sha: optionalString,
  parent_tree_sha: optionalString,
  tree_sha: z.string(),
  trigger_kind: z.string(),
  origin_kind: z.string(),
  actor_kind: z.string(),
  live_ref: z.string().default(""),
  changed_files: stringArray,
  file_count: z.number().int().nonnegative().default(0),
  a0_invalidated: z.boolean().optional().default(false),
  diff_url: optionalString,
  created_at: optionalString,
});
export type WorkerLiveStreamCheckpoint = z.infer<typeof liveStreamCheckpointSchema>;

export const liveStreamEventSchema = z.object({
  seq: z.number().int().nonnegative(),
  id: z.string(),
  kind: z.enum(LIVE_EVENT_KINDS),
  subtype: optionalString,
  phase: optionalString,
  summary: z.string(),
  tool_name: optionalString,
  tool_call_id: optionalString,
  action: optionalString,
  paths: stringArray,
  file_path: optionalString,
  prev_blob_oid: optionalString,
  new_blob_oid: optionalString,
  snapshot_id: z.number().int().nonnegative().optional(),
  snapshot_seq: z.number().int().nonnegative().optional(),
  from_tree_sha: optionalString,
  tree_sha: optionalString,
  trigger_kind: optionalString,
  origin_kind: optionalString,
  actor_kind: optionalString,
  diff_url: optionalString,
  code: optionalString,
  repeat: z.number().int().nonnegative().optional(),
  hold_active: z.boolean().optional(),
  critical_status: optionalString,
  lease_fingerprint: optionalString,
  sanitized: z.boolean().optional().default(false),
  redacted: z.boolean().optional().default(false),
  timestamp: optionalString,
});
export type WorkerLiveStreamEvent = z.infer<typeof liveStreamEventSchema>;

export const liveStreamSnapshotSchema = z.object({
  schema_version: z.number().int().positive().default(1),
  rev: z.number().int().nonnegative().default(0),
  run_id: z.number().int().nonnegative().default(0),
  dispatch_id: z.number().int().nonnegative().optional(),
  task_id: z.string().default(""),
  task_key: optionalString,
  part: z.string().default(""),
  repo: z.string().default(""),
  mode: z.enum(WORKSPACE_MODES).default("plan_waves"),
  topology: z.enum(LIVE_STREAM_TOPOLOGIES).default("local"),
  active: z.boolean().default(false),
  status: z.string().default(""),
  live_ref: z.string().default(""),
  diff_base_url: optionalString,
  cursor_seq: z.number().int().nonnegative().default(0),
  total_events: z.number().int().nonnegative().default(0),
  truncated: z.boolean().optional().default(false),
  sanitized_count: z.number().int().nonnegative().default(0),
  redacted_count: z.number().int().nonnegative().default(0),
  lease: liveStreamLeaseSchema.default({ active: false, hold_active: false, taint_blocked: false }),
  episode: liveStreamEpisodeSummarySchema.default({
    coverage: "none",
    total_steps: 0,
    test_runs: 0,
    test_runs_passed: 0,
    test_runs_failed: 0,
    edits_after_last_test: 0,
    phases: [],
    blind_edit_files: [],
  }),
  checkpoints: z.array(liveStreamCheckpointSchema).nullable().optional().transform((v) => v ?? []),
  events: z.array(liveStreamEventSchema).nullable().optional().transform((v) => v ?? []),
  updated_at: optionalString,
});
export type WorkerLiveStreamSnapshot = z.infer<typeof liveStreamSnapshotSchema>;

export const checkpointDiffResponseSchema = z.object({
  run_id: z.number().int().positive(),
  from_tree: z.string().default(""),
  to_tree: z.string().default(""),
  patch: z.string().default(""),
  truncated: z.boolean().optional().default(false),
  files: z
    .array(
      z.object({
        path: z.string(),
        status: z.string().default("modified"),
        added: z.number().int().nonnegative().optional().default(0),
        deleted: z.number().int().nonnegative().optional().default(0),
      }),
    )
    .nullable()
    .optional()
    .transform((v) => v ?? []),
});
export type RunCheckpointDiffResponse = z.infer<typeof checkpointDiffResponseSchema>;

export interface LiveStreamFetchOptions {
  afterSeq?: number;
  limit?: number;
  includeBlobs?: boolean;
  signal?: AbortSignal;
}

export function isLiveStreamAccessDenied(error: unknown): boolean {
  const status = getDeskApiError(error)?.status;
  return status === 401 || status === 403;
}

export function getRunLiveStreamQueryKey(runId: number, includeBlobs = true) {
  return ["desk", "live-stream", "run", runId, includeBlobs] as const;
}

export function getDispatchLiveStreamQueryKey(dispatchId: number, includeBlobs = true) {
  return ["desk", "live-stream", "dispatch", dispatchId, includeBlobs] as const;
}

export async function getRunLiveStream(
  runId: number,
  options: LiveStreamFetchOptions = {},
): Promise<WorkerLiveStreamSnapshot> {
  const raw = await deskFetch<unknown>(`/api/runs/${runId}/live-stream`, {
    query: {
      after_seq: options.afterSeq,
      limit: options.limit,
      include_blobs: options.includeBlobs,
    },
    signal: options.signal,
    cache: "no-store",
  });
  return liveStreamSnapshotSchema.parse(raw);
}

export async function getDispatchLiveStream(
  dispatchId: number,
  options: LiveStreamFetchOptions = {},
): Promise<WorkerLiveStreamSnapshot> {
  const raw = await deskFetch<unknown>(`/api/coordinator/dispatches/${dispatchId}/live-stream`, {
    query: {
      after_seq: options.afterSeq,
      limit: options.limit,
      include_blobs: options.includeBlobs,
    },
    signal: options.signal,
    cache: "no-store",
  });
  return liveStreamSnapshotSchema.parse(raw);
}

export async function getRunCheckpointDiff(
  runId: number,
  params: { fromTree?: string; toTree?: string; fromSeq?: number; toSeq?: number; signal?: AbortSignal } = {},
): Promise<RunCheckpointDiffResponse> {
  const raw = await deskFetch<unknown>(`/api/runs/${runId}/snapshots/diff`, {
    query: {
      from_tree: params.fromTree,
      to_tree: params.toTree,
      from_seq: params.fromSeq,
      to_seq: params.toSeq,
    },
    signal: params.signal,
    cache: "no-store",
  });
  return checkpointDiffResponseSchema.parse(raw);
}

export function buildRunLiveStreamSSEUrl(
  runId: number,
  params: { afterSeq?: number; includeBlobs?: boolean } = {},
): string {
  return buildDeskUrl(`/api/runs/${runId}/live-stream/events`, {
    query: { after_seq: params.afterSeq, include_blobs: params.includeBlobs },
  });
}

export function buildDispatchLiveStreamSSEUrl(
  dispatchId: number,
  params: { afterSeq?: number; includeBlobs?: boolean } = {},
): string {
  return buildDeskUrl(`/api/coordinator/dispatches/${dispatchId}/live-stream/events`, {
    query: { after_seq: params.afterSeq, include_blobs: params.includeBlobs },
  });
}

export function mergeLiveStreamEvent(
  prev: WorkerLiveStreamSnapshot,
  incoming: WorkerLiveStreamEvent,
): WorkerLiveStreamSnapshot {
  if (prev.events.some((ev) => ev.id === incoming.id)) {
    return prev;
  }
  const nextEvents = [...prev.events, incoming];
  const nextCursor = Math.max(prev.cursor_seq, incoming.seq);
  let nextLease = prev.lease;
  if (incoming.kind === "lease_state") {
    nextLease = {
      ...prev.lease,
      hold_active: incoming.hold_active ?? prev.lease.hold_active,
      critical_status: incoming.critical_status ?? prev.lease.critical_status,
      lease_fingerprint: incoming.lease_fingerprint ?? prev.lease.lease_fingerprint,
      phase: incoming.phase ?? prev.lease.phase,
    };
  }
  let nextCheckpoints = prev.checkpoints;
  if (incoming.kind === "checkpoint" && incoming.tree_sha) {
    const seq = incoming.snapshot_seq ?? nextCheckpoints.length + 1;
    if (!nextCheckpoints.some((cp) => cp.seq === seq && cp.tree_sha === incoming.tree_sha)) {
      nextCheckpoints = [
        ...nextCheckpoints,
        {
          id: incoming.snapshot_id ?? seq,
          seq,
          parent_tree_sha: incoming.from_tree_sha,
          tree_sha: incoming.tree_sha,
          trigger_kind: incoming.trigger_kind ?? incoming.subtype ?? "checkpoint",
          origin_kind: incoming.origin_kind ?? "agent_observed",
          actor_kind: incoming.actor_kind ?? "worker",
          live_ref: prev.live_ref,
          changed_files: incoming.paths,
          file_count: incoming.paths.length,
          a0_invalidated: false,
          diff_url: incoming.diff_url,
          created_at: incoming.timestamp,
        },
      ];
    }
  }
  return {
    ...prev,
    cursor_seq: nextCursor,
    total_events: Math.max(prev.total_events + 1, nextEvents.length),
    sanitized_count: prev.sanitized_count + (incoming.sanitized ? 1 : 0),
    redacted_count: prev.redacted_count + (incoming.redacted ? 1 : 0),
    lease: nextLease,
    checkpoints: nextCheckpoints,
    events: nextEvents,
  };
}

const FALLBACK_QUERY_CLIENT = new QueryClient();

export function useWorkerLiveStream({
  runId,
  dispatchId,
  enabled = true,
  includeBlobs = true,
  initialSnapshot,
}: {
  runId?: number | null;
  dispatchId?: number | null;
  enabled?: boolean;
  includeBlobs?: boolean;
  initialSnapshot?: WorkerLiveStreamSnapshot | null;
}) {
  const client = React.useContext(QueryClientContext) ?? FALLBACK_QUERY_CLIENT;
  const hasRun = typeof runId === "number" && Number.isSafeInteger(runId) && runId > 0;
  const hasDispatch = typeof dispatchId === "number" && Number.isSafeInteger(dispatchId) && dispatchId > 0;
  const canFetch = enabled && initialSnapshot === undefined && (hasRun || hasDispatch);

  const query = useQuery<WorkerLiveStreamSnapshot>(
    {
      queryKey: hasRun
        ? getRunLiveStreamQueryKey(runId, includeBlobs)
        : hasDispatch
          ? getDispatchLiveStreamQueryKey(dispatchId, includeBlobs)
          : (["desk", "live-stream", "idle"] as const),
      queryFn: ({ signal }) =>
        hasRun
          ? getRunLiveStream(runId, { includeBlobs, signal })
          : getDispatchLiveStream(dispatchId as number, { includeBlobs, signal }),
      enabled: canFetch,
      refetchInterval: (q) => (q.state.data?.active ? 4_000 : false),
      retry: false,
      staleTime: 2_000,
    },
    client,
  );

  return {
    snapshot: initialSnapshot !== undefined ? initialSnapshot : (query.data ?? null),
    isLoading: canFetch && query.isLoading,
    error: canFetch ? query.error : null,
    refetch: query.refetch,
  };
}

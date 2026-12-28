import { QueryClient, QueryClientContext, useQuery } from "@tanstack/react-query";
import * as React from "react";
import {
  diffRunSnapshots,
  getCoordinatorDispatchLiveStream,
  getRunLiveStream as getRunLiveStreamApi,
} from "@/api/generated/desk";
import type {
  WorkerLiveStreamCheckpoint as GeneratedWorkerLiveStreamCheckpoint,
  WorkerLiveStreamEpisodeSummary as GeneratedWorkerLiveStreamEpisodeSummary,
  WorkerLiveStreamEvent as GeneratedWorkerLiveStreamEvent,
  WorkerLiveStreamLease as GeneratedWorkerLiveStreamLease,
  WorkerLiveStreamSnapshot as GeneratedWorkerLiveStreamSnapshot,
} from "@/api/generated/model";
import { buildDeskUrl, getDeskApiError } from "./http-helpers";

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

const WORKSPACE_MODE_SET = new Set<string>(WORKSPACE_MODES);
const TOPOLOGY_SET = new Set<string>(LIVE_STREAM_TOPOLOGIES);
const EVENT_KIND_SET = new Set<string>(LIVE_EVENT_KINDS);

export type WorkerLiveStreamLease = GeneratedWorkerLiveStreamLease;

export type WorkerLiveStreamPhaseSpan = {
  phase: string;
  start_step?: number;
  end_step?: number;
  tool_calls?: number;
};

export type WorkerLiveStreamEpisodeSummary = Omit<
  GeneratedWorkerLiveStreamEpisodeSummary,
  "phases" | "blind_edit_files"
> & {
  phases: WorkerLiveStreamPhaseSpan[];
  blind_edit_files: string[];
};

export type WorkerLiveStreamCheckpoint = Omit<
  GeneratedWorkerLiveStreamCheckpoint,
  "changed_files" | "a0_invalidated" | "created_at"
> & {
  changed_files: string[];
  a0_invalidated: boolean;
  created_at?: string;
};

export type WorkerLiveStreamEvent = Omit<
  GeneratedWorkerLiveStreamEvent,
  "kind" | "paths" | "sanitized" | "redacted"
> & {
  kind: LiveStreamEventKind;
  paths: string[];
  sanitized: boolean;
  redacted: boolean;
};

export type WorkerLiveStreamSnapshot = Omit<
  GeneratedWorkerLiveStreamSnapshot,
  | "mode"
  | "topology"
  | "truncated"
  | "episode"
  | "checkpoints"
  | "events"
  | "updated_at"
> & {
  mode: WorkspaceMode;
  topology: LiveStreamTopology;
  truncated: boolean;
  episode: WorkerLiveStreamEpisodeSummary;
  checkpoints: WorkerLiveStreamCheckpoint[];
  events: WorkerLiveStreamEvent[];
  updated_at?: string;
};

export interface RunCheckpointDiffResponse {
  run_id: number;
  from_tree: string;
  to_tree: string;
  patch: string;
  truncated: boolean;
  files: Array<{
    path: string;
    status: string;
    added: number;
    deleted: number;
  }>;
}

export interface LiveStreamFetchOptions {
  afterSeq?: number;
  limit?: number;
  includeBlobs?: boolean;
  signal?: AbortSignal;
}

function optionalTrimmedString(value: string | null | undefined): string | undefined {
  const trimmed = value?.trim();
  return trimmed ? trimmed : undefined;
}

function normalizeStringArray(value: string[] | null | undefined): string[] {
  return Array.isArray(value) ? value : [];
}

function normalizeCheckpoint(
  raw: GeneratedWorkerLiveStreamCheckpoint,
): WorkerLiveStreamCheckpoint {
  return {
    id: raw.id,
    seq: raw.seq,
    base_sha: optionalTrimmedString(raw.base_sha),
    parent_tree_sha: optionalTrimmedString(raw.parent_tree_sha),
    tree_sha: raw.tree_sha,
    trigger_kind: raw.trigger_kind,
    origin_kind: raw.origin_kind,
    actor_kind: raw.actor_kind,
    live_ref: raw.live_ref ?? "",
    changed_files: normalizeStringArray(raw.changed_files),
    file_count: raw.file_count ?? 0,
    a0_invalidated: Boolean(raw.a0_invalidated),
    diff_url: optionalTrimmedString(raw.diff_url),
    created_at: optionalTrimmedString(raw.created_at),
  };
}

function normalizeEvent(raw: GeneratedWorkerLiveStreamEvent): WorkerLiveStreamEvent {
  if (!EVENT_KIND_SET.has(raw.kind)) {
    throw new Error(`Invalid live-stream event kind: ${String(raw.kind)}`);
  }
  return {
    seq: raw.seq,
    id: raw.id,
    kind: raw.kind as LiveStreamEventKind,
    subtype: optionalTrimmedString(raw.subtype),
    phase: optionalTrimmedString(raw.phase),
    summary: raw.summary,
    tool_name: optionalTrimmedString(raw.tool_name),
    tool_call_id: optionalTrimmedString(raw.tool_call_id),
    action: optionalTrimmedString(raw.action),
    paths: normalizeStringArray(raw.paths),
    file_path: optionalTrimmedString(raw.file_path),
    prev_blob_oid: optionalTrimmedString(raw.prev_blob_oid),
    new_blob_oid: optionalTrimmedString(raw.new_blob_oid),
    snapshot_id: raw.snapshot_id,
    snapshot_seq: raw.snapshot_seq,
    from_tree_sha: optionalTrimmedString(raw.from_tree_sha),
    tree_sha: optionalTrimmedString(raw.tree_sha),
    trigger_kind: optionalTrimmedString(raw.trigger_kind),
    origin_kind: optionalTrimmedString(raw.origin_kind),
    actor_kind: optionalTrimmedString(raw.actor_kind),
    diff_url: optionalTrimmedString(raw.diff_url),
    code: optionalTrimmedString(raw.code),
    repeat: raw.repeat,
    hold_active: raw.hold_active,
    critical_status: optionalTrimmedString(raw.critical_status),
    lease_fingerprint: optionalTrimmedString(raw.lease_fingerprint),
    sanitized: Boolean(raw.sanitized),
    redacted: Boolean(raw.redacted),
    timestamp: optionalTrimmedString(raw.timestamp),
  };
}

function normalizeLiveStreamSnapshot(
  raw: GeneratedWorkerLiveStreamSnapshot,
): WorkerLiveStreamSnapshot {
  const mode: WorkspaceMode = WORKSPACE_MODE_SET.has(raw.mode)
    ? (raw.mode as WorkspaceMode)
    : "plan_waves";
  const topology: LiveStreamTopology = TOPOLOGY_SET.has(raw.topology)
    ? (raw.topology as LiveStreamTopology)
    : "local";
  const lease = raw.lease ?? { active: false, hold_active: false, taint_blocked: false };
  const episode = raw.episode;
  return {
    schema_version: raw.schema_version ?? 1,
    rev: raw.rev ?? 0,
    run_id: raw.run_id ?? 0,
    dispatch_id: raw.dispatch_id,
    task_id: raw.task_id ?? "",
    task_key: optionalTrimmedString(raw.task_key),
    part: raw.part ?? "",
    repo: raw.repo ?? "",
    mode,
    topology,
    active: Boolean(raw.active),
    status: raw.status ?? "",
    live_ref: raw.live_ref ?? "",
    diff_base_url: optionalTrimmedString(raw.diff_base_url),
    cursor_seq: raw.cursor_seq ?? 0,
    total_events: raw.total_events ?? 0,
    truncated: Boolean(raw.truncated),
    sanitized_count: raw.sanitized_count ?? 0,
    redacted_count: raw.redacted_count ?? 0,
    lease: {
      active: Boolean(lease.active),
      hold_active: Boolean(lease.hold_active),
      critical_status: optionalTrimmedString(lease.critical_status),
      taint_blocked: Boolean(lease.taint_blocked),
      lease_fingerprint: optionalTrimmedString(lease.lease_fingerprint),
      phase: optionalTrimmedString(lease.phase),
      part_state: optionalTrimmedString(lease.part_state),
      verdict: optionalTrimmedString(lease.verdict),
    },
    episode: {
      coverage: episode?.coverage ?? "none",
      current_phase: optionalTrimmedString(episode?.current_phase),
      total_steps: episode?.total_steps ?? 0,
      test_runs: episode?.test_runs ?? 0,
      test_runs_passed: episode?.test_runs_passed ?? 0,
      test_runs_failed: episode?.test_runs_failed ?? 0,
      edits_after_last_test: episode?.edits_after_last_test ?? 0,
      phases: Array.isArray(episode?.phases) ? episode.phases : [],
      blind_edit_files: normalizeStringArray(episode?.blind_edit_files),
    },
    checkpoints: Array.isArray(raw.checkpoints)
      ? raw.checkpoints.map(normalizeCheckpoint)
      : [],
    events: Array.isArray(raw.events) ? raw.events.map(normalizeEvent) : [],
    updated_at: optionalTrimmedString(raw.updated_at),
  };
}

type RawCheckpointDiffPayload = {
  run_id?: number;
  base_tree?: string;
  head_tree?: string;
  from_tree?: string;
  to_tree?: string;
  patch?: string;
  truncated?: boolean;
  files?: Array<{
    path: string;
    status?: string;
    added?: number;
    deleted?: number;
  }> | null;
};

function normalizeCheckpointDiff(
  raw: RawCheckpointDiffPayload,
  fallbackRunId: number,
): RunCheckpointDiffResponse {
  return {
    run_id: raw.run_id ?? fallbackRunId,
    from_tree: raw.from_tree ?? raw.base_tree ?? "",
    to_tree: raw.to_tree ?? raw.head_tree ?? "",
    patch: raw.patch ?? "",
    truncated: Boolean(raw.truncated),
    files: Array.isArray(raw.files)
      ? raw.files.map((file) => ({
          path: file.path,
          status: file.status ?? "modified",
          added: file.added ?? 0,
          deleted: file.deleted ?? 0,
        }))
      : [],
  };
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
  const raw = await getRunLiveStreamApi(
    runId,
    {
      after_seq: options.afterSeq,
      limit: options.limit,
      include_blobs:
        options.includeBlobs !== undefined ? String(options.includeBlobs) : undefined,
    },
    { signal: options.signal, cache: "no-store" },
  );
  return normalizeLiveStreamSnapshot(raw);
}

export async function getDispatchLiveStream(
  dispatchId: number,
  options: LiveStreamFetchOptions = {},
): Promise<WorkerLiveStreamSnapshot> {
  const raw = await getCoordinatorDispatchLiveStream(
    dispatchId,
    {
      after_seq: options.afterSeq,
      limit: options.limit,
      include_blobs:
        options.includeBlobs !== undefined ? String(options.includeBlobs) : undefined,
    },
    { signal: options.signal, cache: "no-store" },
  );
  return normalizeLiveStreamSnapshot(raw);
}

export async function getRunCheckpointDiff(
  runId: number,
  params: { fromTree?: string; toTree?: string; fromSeq?: number; toSeq?: number; signal?: AbortSignal } = {},
): Promise<RunCheckpointDiffResponse> {
  const raw = (await diffRunSnapshots(
    runId,
    {
      from_tree: params.fromTree,
      to_tree: params.toTree,
      from_seq: params.fromSeq,
      to_seq: params.toSeq,
    },
    { signal: params.signal, cache: "no-store" },
  )) as unknown as RawCheckpointDiffPayload;
  return normalizeCheckpointDiff(raw, runId);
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

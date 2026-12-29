import {
  QueryClient,
  QueryClientContext,
  useQuery,
} from "@tanstack/react-query";
import * as React from "react";
import {
  getReviewProvenance as getReviewProvenanceApi,
  getTaskProvenance as getTaskProvenanceApi,
} from "@/api/generated/desk";
import type {
  FileProvenance as GeneratedFileProvenance,
  HunkProvenance as GeneratedHunkProvenance,
  ProvenanceReport as GeneratedProvenanceReport,
  ProvenanceSummary as GeneratedProvenanceSummary,
  ReviewProvenanceResponse as GeneratedReviewProvenanceResponse,
} from "@/api/generated/model";
import { getDeskApiError } from "./http-helpers";

export const PROVENANCE_LABELS = [
  "agent_observed",
  "blind_edit",
  "carried_over",
  "human_direct",
  "unobserved_diff",
  "not_observed",
] as const;
export type ProvenanceLabel = (typeof PROVENANCE_LABELS)[number];

export const PROVENANCE_COVERAGES = [
  "full",
  "partial",
  "none",
  "unknown",
] as const;
export type ProvenanceCoverage = (typeof PROVENANCE_COVERAGES)[number];

export const PROVENANCE_EPISTEMICS = [
  "observed_fact",
  "not_observed",
] as const;
export type ProvenanceEpistemic = (typeof PROVENANCE_EPISTEMICS)[number];

export const PROVENANCE_REASONS = [
  "matched_prev_decision_blob",
  "confirmed_human_direct",
  "incomplete_trace_coverage",
  "blind_edit_tp",
  "blob_snapshot_matched",
  "read_and_written",
  "observed_write_event",
  "no_observed_write_event",
  "blob_mismatch_after_agent_write",
] as const;
export type ProvenanceReason = (typeof PROVENANCE_REASONS)[number];

const PROVENANCE_LABEL_SET = new Set<string>(PROVENANCE_LABELS);
const PROVENANCE_COVERAGE_SET = new Set<string>(PROVENANCE_COVERAGES);
const PROVENANCE_EPISTEMIC_SET = new Set<string>(PROVENANCE_EPISTEMICS);

export type HunkProvenance = Omit<GeneratedHunkProvenance, "label" | "epistemic"> & {
  label: ProvenanceLabel;
  epistemic: ProvenanceEpistemic;
};

export type FileProvenance = Omit<
  GeneratedFileProvenance,
  "label" | "epistemic" | "hunks"
> & {
  label: ProvenanceLabel;
  epistemic: ProvenanceEpistemic;
  hunks: HunkProvenance[];
};

export type ProvenanceSummary = GeneratedProvenanceSummary;

export type ProvenanceReport = Omit<
  GeneratedProvenanceReport,
  "epistemic" | "coverage" | "files" | "unobserved_paths"
> & {
  epistemic: ProvenanceEpistemic;
  coverage: ProvenanceCoverage;
  files: FileProvenance[];
  unobserved_paths: string[];
};

export type ReviewProvenanceResponse = Omit<
  GeneratedReviewProvenanceResponse,
  "provenance"
> & {
  provenance: ProvenanceReport;
};

export interface TaskProvenanceParams {
  part?: string;
  requestId?: number;
}

function optionalPositiveInt(value: number | null | undefined): number | undefined {
  return typeof value === "number" && Number.isInteger(value) && value > 0
    ? value
    : undefined;
}

function optionalTrimmedString(value: string | null | undefined): string | undefined {
  const trimmed = value?.trim();
  return trimmed ? trimmed : undefined;
}

function assertProvenanceLabel(value: string): ProvenanceLabel {
  if (!PROVENANCE_LABEL_SET.has(value)) {
    throw new Error(`Invalid provenance label: ${String(value)}`);
  }
  return value as ProvenanceLabel;
}

function assertProvenanceEpistemic(value: string): ProvenanceEpistemic {
  if (!PROVENANCE_EPISTEMIC_SET.has(value)) {
    throw new Error(`Invalid provenance epistemic: ${String(value)}`);
  }
  return value as ProvenanceEpistemic;
}

function assertProvenanceCoverage(value: string): ProvenanceCoverage {
  if (!PROVENANCE_COVERAGE_SET.has(value)) {
    throw new Error(`Invalid provenance coverage: ${String(value)}`);
  }
  return value as ProvenanceCoverage;
}

function normalizeHunkProvenance(raw: GeneratedHunkProvenance): HunkProvenance {
  return {
    path: raw.path,
    old_blob_oid: optionalTrimmedString(raw.old_blob_oid),
    new_blob_oid: optionalTrimmedString(raw.new_blob_oid),
    hunk_header: raw.hunk_header ?? "",
    hunk_fingerprint: raw.hunk_fingerprint ?? "",
    label: assertProvenanceLabel(raw.label),
    epistemic: assertProvenanceEpistemic(raw.epistemic),
    reason: raw.reason ?? "",
    run_id: optionalPositiveInt(raw.run_id),
  };
}

function normalizeFileProvenance(raw: GeneratedFileProvenance): FileProvenance {
  return {
    path: raw.path,
    status: optionalTrimmedString(raw.status),
    old_blob_oid: optionalTrimmedString(raw.old_blob_oid),
    new_blob_oid: optionalTrimmedString(raw.new_blob_oid),
    label: assertProvenanceLabel(raw.label),
    epistemic: assertProvenanceEpistemic(raw.epistemic),
    reason: raw.reason ?? "",
    run_id: optionalPositiveInt(raw.run_id),
    hunks: Array.isArray(raw.hunks) ? raw.hunks.map(normalizeHunkProvenance) : [],
  };
}

function normalizeProvenanceSummary(
  raw: Partial<GeneratedProvenanceSummary> | undefined,
): ProvenanceSummary {
  return {
    total_files: raw?.total_files ?? 0,
    agent_observed: raw?.agent_observed ?? 0,
    blind_edit: raw?.blind_edit ?? 0,
    carried_over: raw?.carried_over ?? 0,
    human_direct: raw?.human_direct ?? 0,
    unobserved_diff: raw?.unobserved_diff ?? 0,
    not_observed: raw?.not_observed ?? 0,
  };
}

function normalizeReviewProvenance(
  raw: GeneratedReviewProvenanceResponse,
): ReviewProvenanceResponse {
  const report = raw.provenance;
  return {
    rev: raw.rev ?? 0,
    task_id: raw.task_id,
    task: optionalTrimmedString(raw.task),
    request_id: raw.request_id ?? 0,
    part: optionalTrimmedString(raw.part),
    repo: optionalTrimmedString(raw.repo),
    base_sha: optionalTrimmedString(raw.base_sha),
    base_tree_sha: optionalTrimmedString(raw.base_tree_sha),
    head_sha: optionalTrimmedString(raw.head_sha),
    tree_sha: optionalTrimmedString(raw.tree_sha),
    prev_request_id: optionalPositiveInt(raw.prev_request_id),
    run_id: optionalPositiveInt(raw.run_id),
    has_snapshot: Boolean(raw.has_snapshot),
    provenance: {
      epistemic: assertProvenanceEpistemic(report.epistemic),
      coverage: assertProvenanceCoverage(report.coverage),
      run_id: optionalPositiveInt(report.run_id),
      files: Array.isArray(report.files)
        ? report.files.map(normalizeFileProvenance)
        : [],
      unobserved_paths: Array.isArray(report.unobserved_paths)
        ? report.unobserved_paths
        : [],
      has_unobserved_diff: Boolean(report.has_unobserved_diff),
      summary: normalizeProvenanceSummary(report.summary),
    },
  };
}

const INERT_PROVENANCE_QUERY_CLIENT = new QueryClient({
  defaultOptions: {
    queries: {
      enabled: false,
      retry: false,
      staleTime: Number.POSITIVE_INFINITY,
    },
  },
});

const EMPTY_PROVENANCE_MAP: ReadonlyMap<string, FileProvenance> = new Map();

export function normalizeProvenancePath(raw: string): string {
  const cleaned = raw
    .trim()
    .replace(/\\/g, "/")
    .replace(/^(\.\/)+/, "")
    .replace(/^\/+/, "")
    .replace(/\/+/g, "/");
  if (!cleaned || cleaned === "." || cleaned === ".." || cleaned.startsWith("../")) {
    return "";
  }
  return cleaned;
}

export function indexFileProvenanceByPath(
  report: ProvenanceReport | null | undefined,
): ReadonlyMap<string, FileProvenance> {
  if (!report || report.files.length === 0) return EMPTY_PROVENANCE_MAP;
  const map = new Map<string, FileProvenance>();
  for (const file of report.files) {
    const cleanPath = normalizeProvenancePath(file.path);
    if (cleanPath) {
      map.set(cleanPath, file);
    }
  }
  return map;
}

export function isProvenanceAccessDenied(error: unknown): boolean {
  const apiError = getDeskApiError(error);
  return apiError?.status === 403 || apiError?.status === 401;
}

function normalizeReviewId(reviewId: number | string | null | undefined): string {
  if (typeof reviewId === "number") {
    return Number.isSafeInteger(reviewId) && reviewId > 0 ? String(reviewId) : "";
  }
  if (typeof reviewId === "string") {
    const trimmed = reviewId.trim();
    return /^[1-9]\d*$/.test(trimmed) ? trimmed : "";
  }
  return "";
}

function normalizePartFilter(part: string | undefined): string | undefined {
  const trimmed = part?.trim();
  return trimmed ? trimmed.toUpperCase() : undefined;
}

function normalizeRequestIdFilter(requestId: number | undefined): number | undefined {
  return typeof requestId === "number" && Number.isSafeInteger(requestId) && requestId > 0
    ? requestId
    : undefined;
}

export function getReviewProvenanceQueryKey(
  reviewId: number | string | null | undefined,
) {
  return ["desk", "provenance", "review", normalizeReviewId(reviewId)] as const;
}

export function getTaskProvenanceQueryKey(
  taskRef: string | null | undefined,
  params?: TaskProvenanceParams,
) {
  const cleanRef = taskRef?.trim() ?? "";
  return [
    "desk",
    "provenance",
    "task",
    cleanRef,
    {
      part: normalizePartFilter(params?.part),
      requestId: normalizeRequestIdFilter(params?.requestId),
    },
  ] as const;
}

export async function getReviewProvenance(
  reviewId: number | string,
  signal?: AbortSignal,
): Promise<ReviewProvenanceResponse> {
  const cleanId = normalizeReviewId(reviewId);
  if (!cleanId) {
    throw new Error("Positive review request ID is required for provenance.");
  }
  const raw = await getReviewProvenanceApi(encodeURIComponent(cleanId), {
    cache: "no-store",
    signal,
  });
  return normalizeReviewProvenance(raw);
}

export async function getTaskProvenance(
  taskRef: string,
  params?: TaskProvenanceParams,
  signal?: AbortSignal,
): Promise<ReviewProvenanceResponse> {
  const cleanRef = taskRef.trim();
  if (!cleanRef) {
    throw new Error("Task reference is required for provenance.");
  }
  const raw = await getTaskProvenanceApi(
    encodeURIComponent(cleanRef),
    {
      part: normalizePartFilter(params?.part),
      request_id: normalizeRequestIdFilter(params?.requestId),
    },
    { cache: "no-store", signal },
  );
  return normalizeReviewProvenance(raw);
}

export function useReviewProvenance(
  reviewId: number | string | null | undefined,
  options?: { enabled?: boolean },
) {
  const contextClient = React.useContext(QueryClientContext);
  const queryClient = contextClient ?? INERT_PROVENANCE_QUERY_CLIENT;
  const cleanId = normalizeReviewId(reviewId);
  const enabled = Boolean(contextClient && cleanId && (options?.enabled ?? true));

  return useQuery(
    {
      queryKey: getReviewProvenanceQueryKey(cleanId),
      queryFn: ({ signal }) => getReviewProvenance(cleanId, signal),
      enabled,
      retry: false,
      staleTime: 15_000,
    },
    queryClient,
  );
}

export function useTaskProvenance(
  taskRef: string | null | undefined,
  params?: TaskProvenanceParams,
  options?: { enabled?: boolean },
) {
  const contextClient = React.useContext(QueryClientContext);
  const queryClient = contextClient ?? INERT_PROVENANCE_QUERY_CLIENT;
  const cleanRef = taskRef?.trim() ?? "";
  const enabled = Boolean(contextClient && cleanRef && (options?.enabled ?? true));

  return useQuery(
    {
      queryKey: getTaskProvenanceQueryKey(cleanRef, params),
      queryFn: ({ signal }) => getTaskProvenance(cleanRef, params, signal),
      enabled,
      retry: false,
      staleTime: 15_000,
    },
    queryClient,
  );
}

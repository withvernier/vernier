import {
  QueryClient,
  QueryClientContext,
  useQuery,
} from "@tanstack/react-query";
import * as React from "react";
import { z } from "zod";
import { deskFetch, getDeskApiError } from "./http-helpers";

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

const optionalPositiveInt = z
  .number()
  .int()
  .nonnegative()
  .nullable()
  .transform((v) => (typeof v === "number" && v > 0 ? v : undefined))
  .optional();

const optionalString = z
  .string()
  .nullable()
  .transform((v) => {
    const trimmed = v?.trim();
    return trimmed ? trimmed : undefined;
  })
  .optional();

export const hunkProvenanceSchema = z.object({
  path: z.string(),
  old_blob_oid: optionalString,
  new_blob_oid: optionalString,
  hunk_header: z.string().default(""),
  hunk_fingerprint: z.string().default(""),
  label: z.enum(PROVENANCE_LABELS),
  epistemic: z.enum(PROVENANCE_EPISTEMICS),
  reason: z.string().default(""),
  run_id: optionalPositiveInt,
});
export type HunkProvenance = z.infer<typeof hunkProvenanceSchema>;

export const fileProvenanceSchema = z.object({
  path: z.string(),
  status: optionalString,
  old_blob_oid: optionalString,
  new_blob_oid: optionalString,
  label: z.enum(PROVENANCE_LABELS),
  epistemic: z.enum(PROVENANCE_EPISTEMICS),
  reason: z.string().default(""),
  run_id: optionalPositiveInt,
  hunks: z
    .array(hunkProvenanceSchema)
    .nullable()
    .optional()
    .transform((items) => items ?? []),
});
export type FileProvenance = z.infer<typeof fileProvenanceSchema>;

export const provenanceSummarySchema = z.object({
  total_files: z.number().int().nonnegative().default(0),
  agent_observed: z.number().int().nonnegative().default(0),
  blind_edit: z.number().int().nonnegative().default(0),
  carried_over: z.number().int().nonnegative().default(0),
  human_direct: z.number().int().nonnegative().default(0),
  unobserved_diff: z.number().int().nonnegative().default(0),
  not_observed: z.number().int().nonnegative().default(0),
});
export type ProvenanceSummary = z.infer<typeof provenanceSummarySchema>;

const EMPTY_SUMMARY: ProvenanceSummary = {
  total_files: 0,
  agent_observed: 0,
  blind_edit: 0,
  carried_over: 0,
  human_direct: 0,
  unobserved_diff: 0,
  not_observed: 0,
};

export const provenanceReportSchema = z.object({
  epistemic: z.enum(PROVENANCE_EPISTEMICS),
  coverage: z.enum(PROVENANCE_COVERAGES),
  run_id: optionalPositiveInt,
  files: z
    .array(fileProvenanceSchema)
    .nullable()
    .optional()
    .transform((items) => items ?? []),
  unobserved_paths: z
    .array(z.string())
    .nullable()
    .optional()
    .transform((items) => items ?? []),
  has_unobserved_diff: z.boolean().default(false),
  summary: provenanceSummarySchema.optional().transform((s) => s ?? EMPTY_SUMMARY),
});
export type ProvenanceReport = z.infer<typeof provenanceReportSchema>;

export const reviewProvenanceResponseSchema = z.object({
  rev: z.number().int().nonnegative().default(0),
  task_id: z.string(),
  task: optionalString,
  request_id: z.number().int().nonnegative().default(0),
  part: optionalString,
  repo: optionalString,
  base_sha: optionalString,
  base_tree_sha: optionalString,
  head_sha: optionalString,
  tree_sha: optionalString,
  prev_request_id: optionalPositiveInt,
  run_id: optionalPositiveInt,
  has_snapshot: z.boolean().default(false),
  provenance: provenanceReportSchema,
});
export type ReviewProvenanceResponse = z.infer<typeof reviewProvenanceResponseSchema>;

export interface TaskProvenanceParams {
  part?: string;
  requestId?: number;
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
  const raw = await deskFetch<unknown>(
    `/api/reviews/${encodeURIComponent(cleanId)}/provenance`,
    {
      method: "GET",
      cache: "no-store",
      signal,
    },
  );
  return reviewProvenanceResponseSchema.parse(raw);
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
  const raw = await deskFetch<unknown>(
    `/api/tasks/${encodeURIComponent(cleanRef)}/provenance`,
    {
      method: "GET",
      cache: "no-store",
      signal,
      query: {
        part: normalizePartFilter(params?.part),
        request_id: normalizeRequestIdFilter(params?.requestId),
      },
    },
  );
  return reviewProvenanceResponseSchema.parse(raw);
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

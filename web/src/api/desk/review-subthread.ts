import {
  QueryClient,
  QueryClientContext,
  useMutation,
} from "@tanstack/react-query";
import * as React from "react";
import { z } from "zod";
import { deskFetch, getDeskApiError } from "./http-helpers";

export const REVIEW_SUBTHREAD_SCOPES = [
  "hunk",
  "file",
  "decision_delta",
] as const;
export type ReviewSubthreadScope = (typeof REVIEW_SUBTHREAD_SCOPES)[number];

export const REVIEW_SUBTHREAD_TURN_ROLES = ["operator", "advisor"] as const;
export type ReviewSubthreadTurnRole =
  (typeof REVIEW_SUBTHREAD_TURN_ROLES)[number];

export const REVIEW_SUBTHREAD_CONFIDENCE_NOTES = [
  "grounded",
  "tentative",
  "speculative",
] as const;
export type ReviewSubthreadConfidenceNote =
  (typeof REVIEW_SUBTHREAD_CONFIDENCE_NOTES)[number];

export const REVIEW_SUBTHREAD_UNKNOWN_STATUSES = [
  "not_observed",
  "unknown",
] as const;
export type ReviewSubthreadUnknownStatus =
  (typeof REVIEW_SUBTHREAD_UNKNOWN_STATUSES)[number];

export const MAX_REVIEW_SUBTHREAD_QUESTION_CHARS = 4000;
export const MAX_REVIEW_SUBTHREAD_HISTORY_TURNS = 12;
export const MAX_REVIEW_SUBTHREAD_TURN_TEXT_CHARS = 2000;

const optionalPositiveInt = z
  .number()
  .int()
  .nonnegative()
  .nullable()
  .transform((v) => (typeof v === "number" && v > 0 ? v : undefined))
  .optional();

const optionalTrimmedString = z
  .string()
  .nullable()
  .transform((v) => {
    const trimmed = v?.trim();
    return trimmed ? trimmed : undefined;
  })
  .optional();

export const reviewSubthreadTurnSchema = z.object({
  role: z.enum(REVIEW_SUBTHREAD_TURN_ROLES),
  text: z.string(),
});

export type ReviewSubthreadTurn = z.infer<typeof reviewSubthreadTurnSchema>;

export const reviewSubthreadAnchorSchema = z.object({
  scope_kind: z.enum(REVIEW_SUBTHREAD_SCOPES),
  task_id: optionalTrimmedString,
  task_key: optionalTrimmedString,
  part: optionalTrimmedString,
  repo: optionalTrimmedString,
  request_id: optionalPositiveInt,
  compare_request_id: optionalPositiveInt,
  base_sha: optionalTrimmedString,
  base_tree_sha: optionalTrimmedString,
  head_sha: optionalTrimmedString,
  tree_sha: optionalTrimmedString,
  file_path: optionalTrimmedString,
  blob_oid: optionalTrimmedString,
  hunk_header: optionalTrimmedString,
  hunk_fingerprint: optionalTrimmedString,
  line_key: optionalTrimmedString,
});

export type ReviewSubthreadAnchor = z.infer<typeof reviewSubthreadAnchorSchema>;

export const reviewSubthreadObservedFactSchema = z.object({
  id: z.string(),
  epistemic_class: z.literal("observed_fact").default("observed_fact"),
  source: z.string(),
  anchor: optionalTrimmedString,
  statement: z.string(),
  cited: z.boolean().default(false),
});

export type ReviewSubthreadObservedFact = z.infer<
  typeof reviewSubthreadObservedFactSchema
>;

export const reviewSubthreadHypothesisSchema = z.object({
  epistemic_class: z.literal("agent_hypothesis").default("agent_hypothesis"),
  statement: z.string(),
  grounded_by: z
    .array(z.string())
    .nullable()
    .optional()
    .transform((items) => items ?? []),
  confidence_note: z.string().default("tentative"),
});

export type ReviewSubthreadHypothesis = z.infer<
  typeof reviewSubthreadHypothesisSchema
>;

export const reviewSubthreadUnknownSchema = z.object({
  topic: z.string(),
  status: z.string().default("unknown"),
  reason: z.string(),
  source: z.string().default("server"),
});

export type ReviewSubthreadUnknown = z.infer<
  typeof reviewSubthreadUnknownSchema
>;

export const reviewSubthreadResponseSchema = z.object({
  anchor: reviewSubthreadAnchorSchema,
  ephemeral: z.boolean().default(true),
  read_only: z.literal(true),
  zero_tool_verified: z.literal(true),
  private_notes_excluded: z.literal(true),
  executed: z.boolean().default(false),
  profile_id: optionalTrimmedString,
  summary: z.string(),
  observed_facts: z
    .array(reviewSubthreadObservedFactSchema)
    .nullable()
    .optional()
    .transform((items) => items ?? []),
  agent_hypotheses: z
    .array(reviewSubthreadHypothesisSchema)
    .nullable()
    .optional()
    .transform((items) => items ?? []),
  unknowns: z
    .array(reviewSubthreadUnknownSchema)
    .nullable()
    .optional()
    .transform((items) => items ?? []),
  grounding_status: z
    .record(z.string(), z.string())
    .nullable()
    .optional()
    .transform((value) => value ?? {}),
  prompt: optionalTrimmedString,
});

export type ReviewSubthreadResponse = z.infer<
  typeof reviewSubthreadResponseSchema
>;

export interface ReviewSubthreadRequest {
  scope_kind: ReviewSubthreadScope;
  part?: string;
  request_id?: number;
  compare_request_id?: number;
  repo?: string;
  tree_sha?: string;
  file_path?: string;
  blob_oid?: string;
  hunk_header?: string;
  hunk_fingerprint?: string;
  line_key?: string;
  question: string;
  history?: ReviewSubthreadTurn[];
  profile_id?: string;
  dry_run?: boolean;
}

const INERT_REVIEW_SUBTHREAD_QUERY_CLIENT = new QueryClient({
  defaultOptions: {
    queries: {
      enabled: false,
      retry: false,
      staleTime: Number.POSITIVE_INFINITY,
    },
  },
});

function buildReviewSubthreadPath(taskRef: string): string {
  const clean = taskRef.trim();
  if (!clean) {
    throw new Error("Task reference is required for review subthread.");
  }
  return `/api/tasks/${encodeURIComponent(clean)}/review-subthread`;
}

function cleanOptionalText(value: string | undefined): string | undefined {
  const trimmed = value?.trim();
  return trimmed ? trimmed : undefined;
}

function cleanOptionalPositiveId(value: number | undefined): number | undefined {
  return typeof value === "number" && Number.isInteger(value) && value > 0
    ? value
    : undefined;
}

function normalizeRequestPayload(
  input: ReviewSubthreadRequest,
): ReviewSubthreadRequest {
  const question = input.question.trim();
  if (!question) {
    throw new Error("Question is required for review subthread.");
  }
  const history = input.history
    ?.map((turn) => ({
      role: turn.role,
      text: turn.text.trim().slice(0, MAX_REVIEW_SUBTHREAD_TURN_TEXT_CHARS),
    }))
    .filter((turn) => turn.text.length > 0)
    .slice(-MAX_REVIEW_SUBTHREAD_HISTORY_TURNS);

  const payload: ReviewSubthreadRequest = {
    scope_kind: input.scope_kind,
    question: question.slice(0, MAX_REVIEW_SUBTHREAD_QUESTION_CHARS),
  };

  const part = cleanOptionalText(input.part);
  if (part) payload.part = part;
  const requestId = cleanOptionalPositiveId(input.request_id);
  if (requestId) payload.request_id = requestId;
  const compareRequestId = cleanOptionalPositiveId(input.compare_request_id);
  if (compareRequestId) payload.compare_request_id = compareRequestId;
  const repo = cleanOptionalText(input.repo);
  if (repo) payload.repo = repo;
  const treeSha = cleanOptionalText(input.tree_sha)?.toLowerCase();
  if (treeSha) payload.tree_sha = treeSha;
  const filePath = cleanOptionalText(input.file_path);
  if (filePath) payload.file_path = filePath;
  const blobOid = cleanOptionalText(input.blob_oid)?.toLowerCase();
  if (blobOid) payload.blob_oid = blobOid;
  const hunkHeader = cleanOptionalText(input.hunk_header);
  if (hunkHeader) payload.hunk_header = hunkHeader;
  const hunkFingerprint = cleanOptionalText(
    input.hunk_fingerprint,
  )?.toLowerCase();
  if (hunkFingerprint) payload.hunk_fingerprint = hunkFingerprint;
  const lineKey = cleanOptionalText(input.line_key);
  if (lineKey) payload.line_key = lineKey;
  const profileId = cleanOptionalText(input.profile_id);
  if (profileId) payload.profile_id = profileId;
  if (history && history.length > 0) payload.history = history;
  if (input.dry_run) payload.dry_run = true;

  return payload;
}

export function isReviewSubthreadAccessDenied(error: unknown): boolean {
  const apiError = getDeskApiError(error);
  return apiError?.status === 403 || apiError?.status === 401;
}

export function isReviewSubthreadUnavailable(error: unknown): boolean {
  const apiError = getDeskApiError(error);
  return apiError?.status === 503;
}

export async function askReviewSubthread(
  taskRef: string,
  input: ReviewSubthreadRequest,
  signal?: AbortSignal,
): Promise<ReviewSubthreadResponse> {
  const raw = await deskFetch<unknown>(buildReviewSubthreadPath(taskRef), {
    method: "POST",
    cache: "no-store",
    signal,
    json: normalizeRequestPayload(input),
  });
  return reviewSubthreadResponseSchema.parse(raw);
}

export function useReviewSubthreadMutation(
  taskRef: string | null | undefined,
) {
  const contextClient = React.useContext(QueryClientContext);
  const queryClient = contextClient ?? INERT_REVIEW_SUBTHREAD_QUERY_CLIENT;
  const cleanRef = taskRef?.trim() ?? "";

  return useMutation(
    {
      mutationFn: (input: ReviewSubthreadRequest) =>
        askReviewSubthread(cleanRef, input),
    },
    queryClient,
  );
}

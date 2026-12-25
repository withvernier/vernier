import {
  keepPreviousData,
  QueryClient,
  QueryClientContext,
} from "@tanstack/react-query";
import * as React from "react";
import {
  getGetStateQueryKey,
  useGetLetterDetail,
  useGetReviewDetail,
  useGetTaskDetail,
} from "@/api/generated/desk";
import type {
  GetStateParams,
  LetterDetailResponse,
  ReviewDetailResponse,
  TaskDetailResponse,
} from "@/api/generated/model";
import type { StreamEntity } from "@/lib/stream-items";
import { mapResultRisk } from "./snapshot-provenance";
import { mapThreadLetter } from "./snapshot-threads";
import { mapTaskHistoryEntry, mapTaskParts } from "./snapshot-work";
import { isDeskLiveMode } from "./sse";
import type { RawLetter, RawReview, RawTask } from "./types";

export const DEFAULT_DESK_STATE_PARAMS: GetStateParams = {
  mode: "summary",
  closed_limit: 40,
  include_sources: false,
};

export interface DetailQueryOptions {
  enabled?: boolean;
  stateRev?: number;
}

const INERT_DETAIL_QUERY_CLIENT = new QueryClient({
  defaultOptions: {
    queries: {
      enabled: false,
      retry: false,
      staleTime: Infinity,
    },
  },
});

const VRN_CODE_RE = /^VRN-[1-9]\d*$/i;
const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function readPositiveRev(value: unknown): number | undefined {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0
    ? value
    : undefined;
}

function readStateSnapshotRev(data: unknown): number | undefined {
  if (!isRecord(data)) return undefined;
  const nested = isRecord(data.data) ? data.data.rev : undefined;
  return readPositiveRev(data.rev ?? nested);
}

function readCachedStateRev(
  client: QueryClient | undefined,
): number | undefined {
  if (!client) return undefined;
  let maxRev = readStateSnapshotRev(client.getQueryData(getGetStateQueryKey()));
  for (const query of client
    .getQueryCache()
    .findAll({ queryKey: getGetStateQueryKey() })) {
    const rev = readStateSnapshotRev(query.state.data);
    if (rev !== undefined && (maxRev === undefined || rev > maxRev)) {
      maxRev = rev;
    }
  }
  return maxRev;
}

function isDetailStale(
  detailRev: unknown,
  stateRev: number | undefined,
): boolean {
  const normalizedStateRev = readPositiveRev(stateRev);
  if (normalizedStateRev === undefined) return false;
  return (
    typeof detailRev === "number" &&
    Number.isSafeInteger(detailRev) &&
    detailRev < normalizedStateRev
  );
}

function normalizePositiveId(id: number | string | null | undefined): string {
  if (typeof id === "number") {
    return Number.isSafeInteger(id) && id > 0 ? String(id) : "";
  }
  const trimmed = typeof id === "string" ? id.trim() : "";
  return /^[1-9]\d*$/.test(trimmed) ? trimmed : "";
}

export function useTaskDetail(
  id: string | null | undefined,
  options?: DetailQueryOptions,
) {
  const contextClient = React.useContext(QueryClientContext);
  const normalizedId = typeof id === "string" ? id.trim() : "";
  const enabled =
    Boolean(contextClient) &&
    Boolean(normalizedId) &&
    (options?.enabled ?? isDeskLiveMode());

  const query = useGetTaskDetail(
    normalizedId,
    {
      query: {
        enabled,
        retry: false,
        staleTime: 10_000,
        placeholderData: keepPreviousData,
      },
    },
    contextClient ?? INERT_DETAIL_QUERY_CLIENT,
  );

  const rawTask = isRecord(query.data?.task)
    ? (query.data.task as unknown as RawTask)
    : null;
  return { ...query, rawTask };
}

export function useLetterDetail(
  id: number | string | null | undefined,
  options?: DetailQueryOptions,
) {
  const contextClient = React.useContext(QueryClientContext);
  const normalizedId = normalizePositiveId(id);
  const enabled =
    Boolean(contextClient) &&
    Boolean(normalizedId) &&
    (options?.enabled ?? isDeskLiveMode());

  const query = useGetLetterDetail(
    normalizedId,
    {
      query: {
        enabled,
        retry: false,
        staleTime: 10_000,
      },
    },
    contextClient ?? INERT_DETAIL_QUERY_CLIENT,
  );

  const rawLetter = isRecord(query.data?.letter)
    ? (query.data.letter as unknown as RawLetter)
    : null;
  return { ...query, rawLetter };
}

export function useReviewDetail(
  id: number | string | null | undefined,
  options?: DetailQueryOptions,
) {
  const contextClient = React.useContext(QueryClientContext);
  const normalizedId = normalizePositiveId(id);
  const enabled =
    Boolean(contextClient) &&
    Boolean(normalizedId) &&
    (options?.enabled ?? isDeskLiveMode());

  const query = useGetReviewDetail(
    normalizedId,
    {
      query: {
        enabled,
        retry: false,
        staleTime: 10_000,
        placeholderData: keepPreviousData,
      },
    },
    contextClient ?? INERT_DETAIL_QUERY_CLIENT,
  );

  const rawReview = isRecord(query.data?.review)
    ? (query.data.review as unknown as RawReview)
    : null;
  return { ...query, rawReview };
}

export function resolveTaskDetailId(entity: StreamEntity): string | null {
  const code = entity.code.trim();
  if (VRN_CODE_RE.test(code)) return code.toUpperCase();
  const taskId = entity.taskItem?.id?.trim() ?? "";
  if (UUID_RE.test(taskId)) return taskId;
  return null;
}

export function resolveReviewDetailId(entity: StreamEntity): number | null {
  const candidate = entity.liveRef?.requestId ?? entity.reviewItem?.requestId;
  return typeof candidate === "number" &&
    Number.isSafeInteger(candidate) &&
    candidate > 0
    ? candidate
    : null;
}

export function resolveLetterDetailId(entity: StreamEntity): number | null {
  const candidate =
    entity.liveRef?.letterId ??
    entity.oobCommit?.letterId ??
    entity.letters[0]?.id;
  return typeof candidate === "number" &&
    Number.isSafeInteger(candidate) &&
    candidate > 0
    ? candidate
    : null;
}

function readRiskTier(
  tier: string | undefined,
): StreamEntity["risk"] | undefined {
  return tier === "low" || tier === "medium" || tier === "high"
    ? tier
    : undefined;
}

function mergeTaskPaths(entity: StreamEntity, parts: StreamEntity["parts"]) {
  if (parts === entity.parts) return entity.paths;
  const previousPartPaths = new Set(entity.parts.flatMap((part) => part.paths));
  return Array.from(
    new Set([
      ...entity.paths.filter((path) => !previousPartPaths.has(path)),
      ...(entity.oobCommit?.files ?? []),
      ...parts.flatMap((part) => part.paths),
    ]),
  );
}

function mergeTaskReviewItem(
  existing: StreamEntity["reviewItem"],
  history: RawReview[] | null,
  risk: StreamEntity["risk"] | undefined,
  parts: StreamEntity["parts"] | undefined,
): StreamEntity["reviewItem"] {
  if (!existing) return undefined;
  const review = history?.find((entry) => entry.id === existing.requestId);
  return {
    ...existing,
    body: review?.body || review?.spec || existing.body,
    openspec: review?.openspec ?? existing.openspec,
    evidence: review?.evidence ?? existing.evidence,
    risk: risk ?? existing.risk,
    resultRisk: mapResultRisk(review?.result_risk) ?? existing.resultRisk,
    paths: parts?.flatMap((part) => part.paths) ?? existing.paths,
  };
}

export function mergeTaskDetailIntoEntity(
  entity: StreamEntity,
  detail: TaskDetailResponse | undefined,
  stateRev?: number,
): StreamEntity {
  if (!detail || !isRecord(detail.task) || isDetailStale(detail.rev, stateRev))
    return entity;
  const rawTask = detail.task as unknown as RawTask;
  if (
    entity.number > 0 &&
    typeof rawTask.number === "number" &&
    rawTask.number > 0 &&
    rawTask.number !== entity.number
  ) {
    return entity;
  }

  const sortedHistory = Array.isArray(rawTask.history)
    ? [...rawTask.history].sort((a, b) => b.id - a.id)
    : null;
  const history = sortedHistory
    ? sortedHistory.map((h) => mapTaskHistoryEntry(h, rawTask))
    : entity.history;
  const specReview = sortedHistory?.find((h) => h.openspec?.files?.length);
  const openspecChange =
    specReview?.openspec?.change ?? entity.openspecChange ?? null;
  const openspecFiles = specReview?.openspec?.files ?? entity.openspecFiles;
  const parts = Array.isArray(rawTask.parts)
    ? mapTaskParts(rawTask.parts)
    : entity.parts;
  const runs = Array.isArray(rawTask.runs) ? rawTask.runs : entity.runs;
  const inputChecks = Array.isArray(rawTask.input_checks)
    ? rawTask.input_checks
    : entity.inputChecks;
  const taskRisk =
    readRiskTier(detail.risk?.tier) ??
    readRiskTier(detail.risks?.[`task:${rawTask.id}`]?.tier) ??
    readRiskTier(detail.risks?.[rawTask.id]?.tier);
  const latestResultRisk = history.find((entry) => entry.resultRisk)?.resultRisk;

  const activeRequestId = entity.liveRef?.requestId;
  const activeReview =
    activeRequestId && sortedHistory
      ? sortedHistory.find((h) => h.id === activeRequestId)
      : undefined;
  const liveRef = entity.liveRef
    ? {
        ...entity.liveRef,
        openspec:
          activeReview?.openspec ??
          specReview?.openspec ??
          entity.liveRef.openspec,
        evidence: activeReview?.evidence ?? entity.liveRef.evidence,
        markdownBody:
          activeReview?.body ||
          activeReview?.spec ||
          entity.liveRef.markdownBody,
      }
    : undefined;

  const reviewItem = mergeTaskReviewItem(
    entity.reviewItem,
    sortedHistory,
    taskRisk,
    parts === entity.parts ? undefined : parts,
  );

  const taskItem = entity.taskItem
    ? {
        ...entity.taskItem,
        risk: taskRisk ?? entity.taskItem.risk,
        resultRisk: latestResultRisk ?? entity.taskItem.resultRisk,
        parts,
        runs,
        inputChecks,
        openspecChange,
        openspecFiles,
        history,
        mergeCheckWarnings:
          rawTask.merge_check_warnings ?? entity.taskItem.mergeCheckWarnings,
      }
    : undefined;

  const markdownBody =
    liveRef?.markdownBody ||
    (entity.inboxItem && entity.markdownBody) ||
    (parts !== entity.parts && parts[0]?.body) ||
    entity.markdownBody;

  return {
    ...entity,
    risk:
      entity.kind === "merge" || entity.liveRef?.critical
        ? entity.risk
        : (taskRisk ?? entity.risk),
    resultRisk:
      mapResultRisk(activeReview?.result_risk) ??
      latestResultRisk ??
      entity.resultRisk,
    paths: mergeTaskPaths(entity, parts),
    parts,
    runs,
    inputChecks,
    history,
    openspecChange,
    openspecFiles,
    markdownBody,
    liveRef,
    reviewItem,
    taskItem,
    hasDiff: entity.hasDiff || openspecFiles.length > 0 || history.length > 0,
  };
}

export function mergeReviewDetailIntoEntity(
  entity: StreamEntity,
  detail: ReviewDetailResponse | undefined,
  stateRev?: number,
): StreamEntity {
  if (!detail || !isRecord(detail.review) || isDetailStale(detail.rev, stateRev))
    return entity;
  const rawReview = detail.review as unknown as RawReview;
  const mappedEntry = mapTaskHistoryEntry(rawReview);
  const existing = entity.history.find((entry) => entry.id === mappedEntry.id);
  // The standalone response omits the part data used to derive these checks.
  const entry = {
    ...mappedEntry,
    guardPassed: existing?.guardPassed,
    checkOutcomes: existing?.checkOutcomes,
  };
  const history = [
    ...entity.history.filter((item) => item.id !== entry.id),
    entry,
  ].sort((a, b) => b.id - a.id);

  const openspecChange =
    rawReview.openspec?.change ?? entity.openspecChange ?? null;
  const openspecFiles =
    rawReview.openspec?.files ??
    (openspecChange === (entity.openspecChange ?? null)
      ? entity.openspecFiles
      : []);
  const markdownBody = rawReview.body || rawReview.spec || entity.markdownBody;
  const resultRisk = mapResultRisk(rawReview.result_risk) ?? entity.resultRisk;

  const liveRef = entity.liveRef
    ? {
        ...entity.liveRef,
        openspec: rawReview.openspec ?? entity.liveRef.openspec,
        evidence: rawReview.evidence ?? entity.liveRef.evidence,
        markdownBody: markdownBody || entity.liveRef.markdownBody,
      }
    : undefined;

  const reviewItem = entity.reviewItem
    ? {
        ...entity.reviewItem,
        body: markdownBody || entity.reviewItem.body,
        openspec: rawReview.openspec ?? entity.reviewItem.openspec,
        evidence: rawReview.evidence ?? entity.reviewItem.evidence,
        resultRisk,
      }
    : undefined;

  return {
    ...entity,
    history,
    openspecChange,
    openspecFiles,
    markdownBody,
    resultRisk,
    liveRef,
    reviewItem,
    hasDiff:
      entity.hasDiff ||
      openspecFiles.length > 0 ||
      Boolean(rawReview.evidence?.length) ||
      history.length > 0,
  };
}

export function mergeLetterDetailIntoEntity(
  entity: StreamEntity,
  detail: LetterDetailResponse | undefined,
  stateRev?: number,
): StreamEntity {
  if (!detail || !isRecord(detail.letter) || isDetailStale(detail.rev, stateRev))
    return entity;
  const rawLetter = detail.letter as unknown as RawLetter;
  if (!Number.isSafeInteger(rawLetter.id) || rawLetter.id <= 0) return entity;
  const targetId = resolveLetterDetailId(entity);
  if (targetId !== null && targetId !== rawLetter.id) return entity;

  const existingIdx = entity.letters.findIndex((l) => l.id === rawLetter.id);
  const existingLetter =
    existingIdx >= 0 ? entity.letters[existingIdx] : undefined;
  const existingAnswer = existingLetter?.answer || entity.liveRef?.answer;
  const preserveExistingAnswer =
    Boolean(existingAnswer) &&
    (rawLetter.answer === null || rawLetter.answer === "") &&
    rawLetter.options !== null;
  const effectiveRawLetter = preserveExistingAnswer
    ? { ...rawLetter, answer: existingAnswer }
    : rawLetter;
  const letterOob =
    entity.oobCommit && entity.oobCommit.letterId === rawLetter.id
      ? entity.oobCommit
      : undefined;
  const mapped = mapThreadLetter(effectiveRawLetter, {
    existing: existingLetter,
    oobCommit: letterOob,
  });
  const letters =
    existingIdx >= 0
      ? entity.letters.map((l, i) => (i === existingIdx ? mapped : l))
      : [...entity.letters, mapped];

  const markdownBody = rawLetter.body || entity.markdownBody;
  const liveRef = entity.liveRef
    ? {
        ...entity.liveRef,
        markdownBody: markdownBody || entity.liveRef.markdownBody,
        options:
          effectiveRawLetter.options !== undefined
            ? (effectiveRawLetter.options ?? undefined)
            : entity.liveRef.options,
        answer:
          effectiveRawLetter.answer !== undefined
            ? effectiveRawLetter.answer
            : entity.liveRef.answer,
        critical:
          effectiveRawLetter.critical !== undefined
            ? effectiveRawLetter.critical
            : entity.liveRef.critical,
      }
    : undefined;

  return {
    ...entity,
    title: entity.title || rawLetter.title,
    letters,
    markdownBody,
    liveRef,
  };
}

export function useHydratedSheetEntity(
  entity: StreamEntity,
  options?: DetailQueryOptions,
): StreamEntity {
  const contextClient = React.useContext(QueryClientContext);
  const baseEnabled = options?.enabled ?? isDeskLiveMode();
  const stateRev = options?.stateRev ?? readCachedStateRev(contextClient);
  const taskId = resolveTaskDetailId(entity);
  const reviewId = !taskId ? resolveReviewDetailId(entity) : null;
  const letterId = !taskId && !reviewId ? resolveLetterDetailId(entity) : null;

  const taskQuery = useTaskDetail(taskId, {
    enabled: baseEnabled && Boolean(taskId),
  });
  const reviewQuery = useReviewDetail(reviewId, {
    enabled: baseEnabled && Boolean(reviewId),
  });
  const letterQuery = useLetterDetail(letterId, {
    enabled: baseEnabled && Boolean(letterId),
  });

  return React.useMemo(() => {
    if (taskQuery.data)
      return mergeTaskDetailIntoEntity(entity, taskQuery.data, stateRev);
    if (reviewQuery.data)
      return mergeReviewDetailIntoEntity(entity, reviewQuery.data, stateRev);
    if (letterQuery.data)
      return mergeLetterDetailIntoEntity(entity, letterQuery.data, stateRev);
    return entity;
  }, [entity, taskQuery.data, reviewQuery.data, letterQuery.data, stateRev]);
}

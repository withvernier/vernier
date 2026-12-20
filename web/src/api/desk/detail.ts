import * as React from "react";
import { keepPreviousData, QueryClient, QueryClientContext } from "@tanstack/react-query";
import {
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
import type { DeskThreadLetter } from "@/lib/thread-tree";
import { formatShortTime, mapResultRisk, projectLetterProvenance } from "./snapshot-provenance";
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
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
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

  const rawTask = isRecord(query.data?.task) ? (query.data.task as unknown as RawTask) : null;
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
        placeholderData: keepPreviousData,
      },
    },
    contextClient ?? INERT_DETAIL_QUERY_CLIENT,
  );

  const rawLetter = isRecord(query.data?.letter) ? (query.data.letter as unknown as RawLetter) : null;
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

  const rawReview = isRecord(query.data?.review) ? (query.data.review as unknown as RawReview) : null;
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
  return typeof candidate === "number" && Number.isSafeInteger(candidate) && candidate > 0
    ? candidate
    : null;
}

export function resolveLetterDetailId(entity: StreamEntity): number | null {
  const candidate =
    entity.liveRef?.letterId ??
    entity.oobCommit?.letterId ??
    entity.letters[0]?.id;
  return typeof candidate === "number" && Number.isSafeInteger(candidate) && candidate > 0
    ? candidate
    : null;
}

export function mergeTaskDetailIntoEntity(
  entity: StreamEntity,
  detail: TaskDetailResponse | undefined,
): StreamEntity {
  if (!detail || !isRecord(detail.task)) return entity;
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
  const openspecChange = specReview?.openspec?.change ?? entity.openspecChange ?? null;
  const openspecFiles = specReview?.openspec?.files?.length
    ? specReview.openspec.files
    : entity.openspecFiles;
  const parts = Array.isArray(rawTask.parts) ? mapTaskParts(rawTask.parts) : entity.parts;
  const runs = Array.isArray(rawTask.runs) ? rawTask.runs : entity.runs;
  const inputChecks = Array.isArray(rawTask.input_checks)
    ? rawTask.input_checks
    : entity.inputChecks;

  const activeRequestId = entity.liveRef?.requestId;
  const activeReview =
    activeRequestId && sortedHistory
      ? sortedHistory.find((h) => h.id === activeRequestId)
      : undefined;
  const liveRef = entity.liveRef
    ? {
        ...entity.liveRef,
        openspec: activeReview?.openspec ?? specReview?.openspec ?? entity.liveRef.openspec,
        evidence: activeReview?.evidence ?? entity.liveRef.evidence,
        markdownBody:
          activeReview?.body || activeReview?.spec || entity.liveRef.markdownBody,
      }
    : undefined;

  const matchedReviewEntry =
    entity.reviewItem?.requestId && sortedHistory
      ? sortedHistory.find((h) => h.id === entity.reviewItem?.requestId)
      : undefined;
  const reviewItem = entity.reviewItem
    ? {
        ...entity.reviewItem,
        body: matchedReviewEntry?.body || matchedReviewEntry?.spec || entity.reviewItem.body,
        openspec: matchedReviewEntry?.openspec ?? entity.reviewItem.openspec,
        evidence: matchedReviewEntry?.evidence ?? entity.reviewItem.evidence,
      }
    : undefined;

  const taskItem = entity.taskItem
    ? {
        ...entity.taskItem,
        parts,
        runs,
        inputChecks,
        openspecChange,
        openspecFiles,
        history,
        mergeCheckWarnings: rawTask.merge_check_warnings ?? entity.taskItem.mergeCheckWarnings,
      }
    : undefined;

  const markdownBody =
    activeReview?.body ||
    activeReview?.spec ||
    entity.markdownBody ||
    parts[0]?.body ||
    "";

  return {
    ...entity,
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
): StreamEntity {
  if (!detail || !isRecord(detail.review)) return entity;
  const rawReview = detail.review as unknown as RawReview;
  const mappedEntry = mapTaskHistoryEntry(rawReview);
  const existingIdx = entity.history.findIndex((h) => h.id === mappedEntry.id);
  const history =
    existingIdx >= 0
      ? entity.history.map((h, i) => (i === existingIdx ? { ...h, ...mappedEntry } : h))
      : [mappedEntry, ...entity.history];

  const openspecChange = rawReview.openspec?.change ?? entity.openspecChange ?? null;
  const openspecFiles = rawReview.openspec?.files?.length
    ? rawReview.openspec.files
    : entity.openspecFiles;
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

function mapRawLetterToThreadLetter(rawLetter: RawLetter, existing?: DeskThreadLetter): DeskThreadLetter {
  const prov = projectLetterProvenance(rawLetter);
  return {
    id: rawLetter.id,
    parent: rawLetter.parent ?? existing?.parent ?? null,
    sender: rawLetter.sender || existing?.sender || "Vernier",
    senderKind: prov.threadSenderKind ?? existing?.senderKind,
    channelLabel: prov.channelLabel ?? existing?.channelLabel,
    title: rawLetter.title || existing?.title || "",
    body: rawLetter.body || existing?.body || "",
    createdAt: rawLetter.created_at || existing?.createdAt || "",
    timeLabel: rawLetter.created_at ? formatShortTime(rawLetter.created_at) : (existing?.timeLabel ?? ""),
    status: rawLetter.status || existing?.status || "open",
    private: Boolean(rawLetter.private),
    obsolete: Boolean(rawLetter.obsolete),
    suggestedTaskId: prov.suggestedTaskId ?? existing?.suggestedTaskId,
    auditFindings: prov.auditFindings ?? existing?.auditFindings,
    quarantined: prov.quarantined || existing?.quarantined || undefined,
    criterion: rawLetter.criterion ?? existing?.criterion ?? null,
  };
}

export function mergeLetterDetailIntoEntity(
  entity: StreamEntity,
  detail: LetterDetailResponse | undefined,
): StreamEntity {
  if (!detail || !isRecord(detail.letter)) return entity;
  const rawLetter = detail.letter as unknown as RawLetter;
  if (typeof rawLetter.id !== "number" || rawLetter.id <= 0) return entity;

  const existingIdx = entity.letters.findIndex((l) => l.id === rawLetter.id);
  const mapped = mapRawLetterToThreadLetter(
    rawLetter,
    existingIdx >= 0 ? entity.letters[existingIdx] : undefined,
  );
  const letters =
    existingIdx >= 0
      ? entity.letters.map((l, i) => (i === existingIdx ? mapped : l))
      : [...entity.letters, mapped];

  const markdownBody = rawLetter.body || entity.markdownBody;
  const liveRef = entity.liveRef
    ? {
        ...entity.liveRef,
        markdownBody: markdownBody || entity.liveRef.markdownBody,
        options: rawLetter.options ?? entity.liveRef.options,
        answer: rawLetter.answer !== undefined ? rawLetter.answer : entity.liveRef.answer,
        critical: rawLetter.critical !== undefined ? rawLetter.critical : entity.liveRef.critical,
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
  const baseEnabled = options?.enabled ?? isDeskLiveMode();
  const taskId = resolveTaskDetailId(entity);
  const reviewId = !taskId ? resolveReviewDetailId(entity) : null;
  const letterId = !taskId && !reviewId ? resolveLetterDetailId(entity) : null;

  const taskQuery = useTaskDetail(taskId, { enabled: baseEnabled && Boolean(taskId) });
  const reviewQuery = useReviewDetail(reviewId, { enabled: baseEnabled && Boolean(reviewId) });
  const letterQuery = useLetterDetail(letterId, { enabled: baseEnabled && Boolean(letterId) });

  return React.useMemo(() => {
    if (taskQuery.data) return mergeTaskDetailIntoEntity(entity, taskQuery.data);
    if (reviewQuery.data) return mergeReviewDetailIntoEntity(entity, reviewQuery.data);
    if (letterQuery.data) return mergeLetterDetailIntoEntity(entity, letterQuery.data);
    return entity;
  }, [entity, taskQuery.data, reviewQuery.data, letterQuery.data]);
}

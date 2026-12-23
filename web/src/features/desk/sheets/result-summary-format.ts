import type { DeskCheckOutcome } from "@/api/desk/types";
import {
  getLocale,
  INTL_LOCALE_BY_CODE,
  type Locale,
  plural,
  type useT,
} from "@/lib/i18n";
import { parsePlanRows } from "@/lib/plan-rows";
import type { StreamEntity } from "@/lib/stream-items";

const GIT_COMMIT_SHA_RE = /^[0-9a-f]{7,40}$/i;
const durationUnitFormatters = new Map<string, Intl.NumberFormat>();

export type ResultPart = StreamEntity["parts"][number];
export type ResultHistoryEntry = StreamEntity["history"][number];

function getDurationUnitFormatter(
  locale: Locale,
  unit: "millisecond" | "second",
): Intl.NumberFormat {
  const intlTag = INTL_LOCALE_BY_CODE[locale] ?? "en";
  const key = `${intlTag}:${unit}`;
  let formatter = durationUnitFormatters.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(intlTag, {
      style: "unit",
      unit,
      unitDisplay: "short",
      ...(unit === "second"
        ? { minimumFractionDigits: 1, maximumFractionDigits: 1 }
        : { maximumFractionDigits: 0 }),
    });
    durationUnitFormatters.set(key, formatter);
  }
  return formatter;
}

export function formatDurationHuman(
  ms?: number | null,
  locale: Locale = getLocale(),
): string {
  if (!ms || !Number.isFinite(ms) || ms <= 0) return "";
  if (ms < 1000) {
    return getDurationUnitFormatter(locale, "millisecond").format(
      Math.round(ms),
    );
  }
  return getDurationUnitFormatter(locale, "second").format(ms / 1000);
}

export function splitFilePath(filePath: string): { name: string; dir: string } {
  const clean = filePath.replace(/^\.?\//, "");
  const idx = clean.lastIndexOf("/");
  if (idx < 0) return { name: clean, dir: "" };
  return { name: clean.slice(idx + 1), dir: clean.slice(0, idx) };
}

export function formatMergeModeLabel(mode?: string | null): string {
  const m = (mode || "fast_forward").trim().toLowerCase();
  if (m === "fast_forward" || m === "ff") return "fast-forward";
  if (m === "three_way" || m === "3way" || m === "merge") return "3-way";
  return m.replace(/_/g, "-");
}

export function isRealCommitSha(value?: string | null): boolean {
  const trimmed = (value ?? "").trim();
  return Boolean(trimmed && GIT_COMMIT_SHA_RE.test(trimmed));
}

export function isPlanBodyText(value?: string | null): boolean {
  const trimmed = (value ?? "").trim();
  return Boolean(trimmed && parsePlanRows(trimmed));
}

export function formatHonestScopeCount(
  realDiffFilesCount: number,
  rawPaths: readonly string[],
  tr: ReturnType<typeof useT>,
): string | null {
  if (realDiffFilesCount > 0) {
    return plural(realDiffFilesCount, {
      one: tr("sheet.filesCountOne"),
      few: tr("sheet.filesCountFew"),
      many: tr("sheet.filesCountMany"),
      other: tr("sheet.filesCountMany"),
    });
  }
  const cleaned = rawPaths.map((p) => p.trim()).filter(Boolean);
  if (cleaned.length === 0) return null;
  const dirCount = cleaned.filter((p) => p.endsWith("/")).length;
  if (dirCount === cleaned.length) {
    return plural(cleaned.length, {
      one: tr("sheet.dirsCountOne"),
      few: tr("sheet.dirsCountFew"),
      many: tr("sheet.dirsCountMany"),
      other: tr("sheet.dirsCountMany"),
    });
  }
  return plural(cleaned.length, {
    one: tr("sheet.planPathsCountOne"),
    few: tr("sheet.planPathsCountFew"),
    many: tr("sheet.planPathsCountMany"),
    other: tr("sheet.planPathsCountMany"),
  });
}

export function formatChecksBadgeLabel(
  passedChecks: number,
  failedChecksCount: number,
  totalChecks: number,
  tr: ReturnType<typeof useT>,
): string {
  if (failedChecksCount > 0) {
    return [
      passedChecks > 0
        ? tr("sheet.resultChecksPassedOnly", { passed: passedChecks })
        : "",
      plural(failedChecksCount, {
        one: tr("sheet.resultChecksErrorsOne"),
        few: tr("sheet.resultChecksErrorsFew"),
        many: tr("sheet.resultChecksErrorsMany"),
        other: tr("sheet.resultChecksErrorsMany"),
      }),
    ]
      .filter(Boolean)
      .join(" · ");
  }
  return tr("sheet.resultChecksPassedRatio", {
    passed: passedChecks,
    total: totalChecks,
  });
}

export function normPartKey(value?: string | null): string {
  return (value ?? "").trim().toLowerCase();
}

export function positiveRequestId(value?: number | null): number | undefined {
  return typeof value === "number" && Number.isFinite(value) && value > 0
    ? value
    : undefined;
}

export function isFailedOutcome(outcome?: DeskCheckOutcome): boolean {
  if (!outcome) return false;
  return outcome.passed !== true || outcome.exit_code !== 0;
}

export function isBlockingState(state: string, required: boolean): boolean {
  if (state === "passed") return false;
  if (state === "skipped" && !required) return false;
  return true;
}

export function findReviewForPart(
  part: ResultPart | undefined,
  resultHistory: readonly ResultHistoryEntry[],
): ResultHistoryEntry | undefined {
  if (!part) return undefined;
  const partNorm = normPartKey(part.key);
  const reqId = positiveRequestId(part.requestId);
  if (reqId) {
    return resultHistory.find(
      (h) => h.id === reqId && (!partNorm || normPartKey(h.key) === partNorm),
    );
  }
  if (!partNorm) return undefined;
  return resultHistory.find((h) => normPartKey(h.key) === partNorm);
}

export function findPartForReview(
  review: ResultHistoryEntry | undefined,
  resultParts: readonly ResultPart[],
): ResultPart | undefined {
  if (!review) return undefined;
  const byReq = resultParts.find(
    (p) => typeof p.requestId === "number" && p.requestId === review.id,
  );
  if (byReq) return byReq;
  const reviewNorm = normPartKey(review.key);
  if (!reviewNorm) return undefined;
  return resultParts.find((p) => normPartKey(p.key) === reviewNorm);
}

export function isPartSubmitted(
  part: ResultPart,
  resultHistory: readonly ResultHistoryEntry[],
): boolean {
  if (Boolean(part.body?.trim() && !isPlanBodyText(part.body))) return true;
  if (positiveRequestId(part.requestId)) return true;
  return Boolean(findReviewForPart(part, resultHistory));
}

export function resolveActiveResultPair(
  entity: StreamEntity,
  resultParts: readonly ResultPart[],
  resultHistory: readonly ResultHistoryEntry[],
  selectedPartKey?: string,
): {
  activePart: ResultPart | undefined;
  activeReview: ResultHistoryEntry | undefined;
} {
  const selectedNorm = normPartKey(selectedPartKey);
  if (selectedNorm) {
    const selectedPart = resultParts.find(
      (p) => normPartKey(p.key) === selectedNorm,
    );
    if (selectedPart) {
      return {
        activePart: selectedPart,
        activeReview: findReviewForPart(selectedPart, resultHistory),
      };
    }
    const selectedReview = resultHistory.find(
      (h) => normPartKey(h.key) === selectedNorm,
    );
    if (selectedReview) {
      return { activePart: undefined, activeReview: selectedReview };
    }
  }

  const livePartNorm = normPartKey(entity.liveRef?.partKey);
  if (livePartNorm && livePartNorm !== "plan") {
    const livePart = resultParts.find(
      (p) => normPartKey(p.key) === livePartNorm,
    );
    const liveReqId = positiveRequestId(entity.liveRef?.requestId);
    const liveReview = liveReqId
      ? resultHistory.find(
          (h) => h.id === liveReqId && normPartKey(h.key) === livePartNorm,
        )
      : (findReviewForPart(livePart, resultHistory) ??
        resultHistory.find((h) => normPartKey(h.key) === livePartNorm));
    if (livePart || liveReview) {
      return { activePart: livePart, activeReview: liveReview };
    }
  }

  const latestReview = resultHistory[0];
  if (latestReview) {
    return {
      activePart: findPartForReview(latestReview, resultParts),
      activeReview: latestReview,
    };
  }

  const fallbackPart =
    [...resultParts]
      .reverse()
      .find((p) => Boolean(p.body?.trim() && !isPlanBodyText(p.body))) ??
    resultParts[0];
  return { activePart: fallbackPart, activeReview: undefined };
}

export function shaBelongsToOtherPart(
  sha: string | null | undefined,
  activePartNorm: string,
  resultHistory: readonly ResultHistoryEntry[],
): boolean {
  const norm = (sha ?? "").trim().toLowerCase();
  if (!norm || !activePartNorm) return false;
  return resultHistory.some(
    (h) =>
      normPartKey(h.key) !== activePartNorm &&
      (h.commitSha ?? "").trim().toLowerCase() === norm,
  );
}

export function isLiveRefForActivePair(
  entity: StreamEntity,
  activePart: ResultPart | undefined,
  activeReview: ResultHistoryEntry | undefined,
  resultHistory: readonly ResultHistoryEntry[],
): boolean {
  const liveRef = entity.liveRef;
  if (!liveRef) return false;
  const activePartNorm = normPartKey(activePart?.key ?? activeReview?.key);
  const livePartNorm = normPartKey(liveRef.partKey);
  if (activePartNorm && livePartNorm && livePartNorm !== activePartNorm) {
    return false;
  }
  const activeReqId =
    activeReview?.id ?? positiveRequestId(activePart?.requestId);
  const liveReqId = positiveRequestId(liveRef.requestId);
  if (activeReqId && liveReqId && liveReqId !== activeReqId) {
    return false;
  }
  if (
    activePartNorm &&
    !livePartNorm &&
    shaBelongsToOtherPart(liveRef.merge?.sha, activePartNorm, resultHistory)
  ) {
    return false;
  }
  return true;
}

export function isReviewItemForActivePair(
  entity: StreamEntity,
  activePart: ResultPart | undefined,
  activeReview: ResultHistoryEntry | undefined,
): boolean {
  const reviewItem = entity.reviewItem;
  if (!reviewItem) return false;
  const activePartNorm = normPartKey(activePart?.key ?? activeReview?.key);
  const entityPartNorm = normPartKey(entity.part);
  if (activePartNorm && entityPartNorm && entityPartNorm !== activePartNorm) {
    return false;
  }
  const activeReqId =
    activeReview?.id ?? positiveRequestId(activePart?.requestId);
  const reviewReqId = positiveRequestId(reviewItem.requestId);
  if (activeReqId && reviewReqId && reviewReqId !== activeReqId) {
    return false;
  }
  return true;
}

export function resolveResultCheckCounts(
  entity: StreamEntity,
  activePart: ResultPart | undefined,
  activeReview: ResultHistoryEntry | undefined,
  liveRefMatchesActive: boolean,
): { checksPassed: number; checksTotal: number } {
  const reviewItemMatches =
    Boolean(entity.reviewItem?.evidence?.length) &&
    isReviewItemForActivePair(entity, activePart, activeReview);
  const liveRefMatches =
    Boolean(entity.liveRef?.evidence?.length) && liveRefMatchesActive;
  const evidenceItems = activeReview?.evidence?.length
    ? activeReview.evidence
    : reviewItemMatches
      ? (entity.reviewItem?.evidence ?? [])
      : liveRefMatches
        ? (entity.liveRef?.evidence ?? [])
        : [];
  const checkOutcomes = activeReview?.checkOutcomes ?? [];

  if (checkOutcomes.length > 0) {
    return {
      checksTotal: checkOutcomes.length,
      checksPassed: checkOutcomes.filter((c) => !isFailedOutcome(c)).length,
    };
  }
  if (evidenceItems.length > 0) {
    return {
      checksTotal: evidenceItems.length,
      checksPassed: evidenceItems.filter((e) => e.status === "passed").length,
    };
  }
  return { checksPassed: 0, checksTotal: 0 };
}

export function resolveResultStatusFlags(
  entity: StreamEntity,
  activeReview: ResultHistoryEntry | undefined,
  liveRefMatchesActive: boolean,
) {
  const normReviewDecision = normPartKey(activeReview?.decision);
  const isExplicitApproved =
    normReviewDecision === "approve" || normReviewDecision === "approved";
  const isExplicitNonApproved =
    Boolean(normReviewDecision) && !isExplicitApproved;
  const hasScopedLiveRef = Boolean(
    entity.liveRef?.partKey?.trim() ||
      positiveRequestId(entity.liveRef?.requestId) ||
      entity.liveRef?.merge,
  );
  const isMergeDue = Boolean(
    entity.liveRef?.merge &&
      liveRefMatchesActive &&
      entity.isPending &&
      !entity.closedStatus,
  );
  const isInReview =
    !isMergeDue &&
    entity.isPending &&
    !entity.closedStatus &&
    (!hasScopedLiveRef || liveRefMatchesActive) &&
    !isExplicitApproved &&
    (entity.state === "result_review" ||
      entity.state === "review" ||
      entity.state === "review_pending" ||
      Boolean(liveRefMatchesActive && entity.liveRef?.partKey));
  const decision =
    activeReview?.decision ||
    (entity.state === "evidence_complete" ||
    entity.state === "done" ||
    entity.state === "merged"
      ? "approved"
      : "");
  const isAccepted =
    !isInReview &&
    !isExplicitNonApproved &&
    (isExplicitApproved ||
      decision === "approve" ||
      decision === "approved" ||
      (!activeReview &&
        (entity.state === "evidence_complete" ||
          entity.state === "done" ||
          entity.state === "merged")));
  return { decision, isMergeDue, isInReview, isAccepted };
}

export function resolveCommitShaForPair(
  entity: StreamEntity,
  activePart: ResultPart | undefined,
  activeReview: ResultHistoryEntry | undefined,
  resultHistory: readonly ResultHistoryEntry[],
  liveRefMatchesActive: boolean,
): string {
  const reviewSha = activeReview?.commitSha;
  if (isRealCommitSha(reviewSha) && reviewSha) {
    return reviewSha.trim();
  }
  const activeNorm = normPartKey(activePart?.key ?? activeReview?.key);
  const mergeSha = entity.liveRef?.merge?.sha;
  if (
    liveRefMatchesActive &&
    isRealCommitSha(mergeSha) &&
    mergeSha &&
    !shaBelongsToOtherPart(mergeSha, activeNorm, resultHistory)
  ) {
    return mergeSha.trim();
  }
  const entitySha = entity.sha;
  if (
    isRealCommitSha(entitySha) &&
    entitySha &&
    !shaBelongsToOtherPart(entitySha, activeNorm, resultHistory)
  ) {
    return entitySha.trim();
  }
  return "";
}

export function resolveBranchForPair(
  entity: StreamEntity,
  activePart: ResultPart | undefined,
  activeReview: ResultHistoryEntry | undefined,
  liveRefMatchesActive: boolean,
): string {
  const activePartNorm = normPartKey(activePart?.key ?? activeReview?.key);
  if (activePartNorm) {
    const matchingRuns = entity.runs.filter(
      (r) =>
        normPartKey(r.part) === activePartNorm && Boolean(r.branch?.trim()),
    );
    const latestRun = matchingRuns.reduce<
      StreamEntity["runs"][number] | undefined
    >((best, cur) => (!best || cur.id > best.id ? cur : best), undefined);
    if (latestRun?.branch) return latestRun.branch;
    if (liveRefMatchesActive && entity.liveRef?.merge?.source) {
      return entity.liveRef.merge.source;
    }
    const entityBranch = entity.branch ?? "";
    const belongsToOtherRun =
      Boolean(entityBranch) &&
      entity.runs.some(
        (r) =>
          normPartKey(r.part) !== activePartNorm && r.branch === entityBranch,
      );
    return belongsToOtherRun ? "" : entityBranch;
  }
  return (
    (liveRefMatchesActive ? entity.liveRef?.merge?.source : undefined) ||
    entity.runs[0]?.branch ||
    entity.branch ||
    ""
  );
}

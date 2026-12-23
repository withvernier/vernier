import type { DeskCheckOutcome } from "@/api/desk/types";
import type { summarizeProof } from "@/features/task-timeline/review-proof";
import { getLocale, INTL_LOCALE_BY_CODE, type Locale, plural, type useT } from "@/lib/i18n";
import { parsePlanRows } from "@/lib/plan-rows";
import type { StreamEntity } from "@/lib/stream-items";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import { resolveTaskReviewContexts } from "./entity-provenance-footer";
import {
  buildOutcomeIndex,
  buildScenarioLogIndex,
  filterCheckLogsForScope,
  matchArtifactForCheck,
  matchFailedLogForCheck,
  matchOutcomeForCheck,
  partitionCheckLogs,
} from "./result-check-matching";
import type { ReviewArtifact } from "./review-artifacts-model";

export { matchArtifactForCheck, matchOutcomeForCheck };

const GIT_COMMIT_SHA_RE = /^[0-9a-f]{7,40}$/i;

export interface UnifiedCheckItem {
  scenario: string;
  state: string;
  commitSha?: string;
  treeSha?: string;
  outcome?: DeskCheckOutcome;
  artifact?: ReviewArtifact;
}

export interface UnifiedCheckSummaryData {
  unifiedRows: UnifiedCheckItem[];
  a4DiagnosticLogs: ReviewArtifact[];
  diagnosticLogs: ReviewArtifact[];
  failedCheckLogs: ReviewArtifact[];
  extraLogs: ReviewArtifact[];
  hasA4Failure: boolean;
  passedChecks: number;
  failedChecksCount: number;
  totalChecks: number;
  hasExplicitFailure: boolean;
}

const durationUnitFormatters = new Map<string, Intl.NumberFormat>();

function getDurationUnitFormatter(locale: Locale, unit: "millisecond" | "second"): Intl.NumberFormat {
  const intlTag = INTL_LOCALE_BY_CODE[locale] ?? "en";
  const key = `${intlTag}:${unit}`;
  let formatter = durationUnitFormatters.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(intlTag, {
      style: "unit",
      unit,
      unitDisplay: "short",
      ...(unit === "second" ? { minimumFractionDigits: 1, maximumFractionDigits: 1 } : { maximumFractionDigits: 0 }),
    });
    durationUnitFormatters.set(key, formatter);
  }
  return formatter;
}

export function formatDurationHuman(ms?: number | null, locale: Locale = getLocale()): string {
  if (!ms || !Number.isFinite(ms) || ms <= 0) return "";
  if (ms < 1000) return getDurationUnitFormatter(locale, "millisecond").format(Math.round(ms));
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

function isRealCommitSha(value?: string | null): boolean {
  const trimmed = (value ?? "").trim();
  return Boolean(trimmed && GIT_COMMIT_SHA_RE.test(trimmed));
}

function isPlanBodyText(value?: string | null): boolean {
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

export function hasWorkResultContent(entity: StreamEntity): boolean {
  if (entity.kind === "group") return false;
  const ctx = resolveTaskReviewContexts(entity);
  const hasPartResult = entity.parts.some(
    (p) =>
      p.key.trim().toLowerCase() !== "plan" &&
      (Boolean(p.body?.trim() && !isPlanBodyText(p.body)) ||
        p.state.toLowerCase() === "accepted" ||
        p.state.toLowerCase() === "approved" ||
        p.state.toLowerCase() === "review" ||
        p.state.toLowerCase() === "review_pending" ||
        (p.testGuardPassed !== null && p.testGuardPassed !== undefined)),
  );
  const hasResultHistory = entity.history.some(
    (h) =>
      Boolean(h.key && h.key.trim().toLowerCase() !== "plan") &&
      Boolean(
        isRealCommitSha(h.commitSha) ||
          h.evidence?.length ||
          h.checkOutcomes?.length ||
          h.decision,
      ),
  );
  const hasNonPlanReviewItem = Boolean(
    entity.reviewItem &&
      ((entity.reviewItem.evidence?.length ?? 0) > 0 ||
        (Boolean(entity.reviewItem.body?.trim()) &&
          !isPlanBodyText(entity.reviewItem.body) &&
          Boolean(entity.part && entity.part.toLowerCase() !== "plan"))),
  );
  return Boolean(
    hasPartResult ||
      hasResultHistory ||
      ctx.requestIds.length > 0 ||
      hasNonPlanReviewItem ||
      Boolean(entity.liveRef?.merge),
  );
}

type ResultPart = StreamEntity["parts"][number];
type ResultHistoryEntry = StreamEntity["history"][number];

function normPartKey(value?: string | null): string {
  return (value ?? "").trim().toLowerCase();
}

function findReviewForPart(
  part: ResultPart | undefined,
  resultHistory: readonly ResultHistoryEntry[],
): ResultHistoryEntry | undefined {
  if (!part) return undefined;
  if (typeof part.requestId === "number" && part.requestId > 0) {
    const byReq = resultHistory.find((h) => h.id === part.requestId);
    if (byReq) return byReq;
  }
  const partNorm = normPartKey(part.key);
  if (!partNorm) return undefined;
  return resultHistory.find((h) => normPartKey(h.key) === partNorm);
}

function findPartForReview(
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

function isPartSubmitted(
  part: ResultPart,
  resultHistory: readonly ResultHistoryEntry[],
): boolean {
  if (Boolean(part.body?.trim() && !isPlanBodyText(part.body))) return true;
  if (typeof part.requestId === "number" && part.requestId > 0) return true;
  return Boolean(findReviewForPart(part, resultHistory));
}

function resolveActiveResultPair(
  entity: StreamEntity,
  resultParts: readonly ResultPart[],
  resultHistory: readonly ResultHistoryEntry[],
  selectedPartKey?: string,
): { activePart: ResultPart | undefined; activeReview: ResultHistoryEntry | undefined } {
  const selectedNorm = normPartKey(selectedPartKey);
  if (selectedNorm) {
    const selectedPart = resultParts.find((p) => normPartKey(p.key) === selectedNorm);
    if (selectedPart) {
      return {
        activePart: selectedPart,
        activeReview: findReviewForPart(selectedPart, resultHistory),
      };
    }
    const selectedReview = resultHistory.find((h) => normPartKey(h.key) === selectedNorm);
    if (selectedReview) {
      return { activePart: undefined, activeReview: selectedReview };
    }
  }

  const livePartNorm = normPartKey(entity.liveRef?.partKey);
  if (livePartNorm && livePartNorm !== "plan") {
    const livePart = resultParts.find((p) => normPartKey(p.key) === livePartNorm);
    const liveReview =
      (typeof entity.liveRef?.requestId === "number" && entity.liveRef.requestId > 0
        ? resultHistory.find((h) => h.id === entity.liveRef?.requestId)
        : undefined) ??
      findReviewForPart(livePart, resultHistory) ??
      resultHistory.find((h) => normPartKey(h.key) === livePartNorm);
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

function resolveResultCheckCounts(
  entity: StreamEntity,
  activeReview: ResultHistoryEntry | undefined,
): { checksPassed: number; checksTotal: number } {
  const reviewItemMatches =
    Boolean(entity.reviewItem?.evidence?.length) &&
    (!activeReview ||
      !entity.reviewItem?.requestId ||
      entity.reviewItem.requestId === activeReview.id);
  const liveRefMatches =
    Boolean(entity.liveRef?.evidence?.length) &&
    (!activeReview ||
      !entity.liveRef?.requestId ||
      entity.liveRef.requestId === activeReview.id);
  const evidenceItems = activeReview?.evidence?.length
    ? activeReview.evidence
    : reviewItemMatches
      ? entity.reviewItem!.evidence
      : liveRefMatches
        ? entity.liveRef!.evidence!
        : [];
  const checkOutcomes = activeReview?.checkOutcomes ?? [];

  if (checkOutcomes.length > 0) {
    return {
      checksTotal: checkOutcomes.length,
      checksPassed: checkOutcomes.filter((c) => c.passed).length,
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

function resolveResultStatusFlags(
  entity: StreamEntity,
  latestReview: ResultHistoryEntry | undefined,
) {
  const isMergeDue = Boolean(
    entity.liveRef?.merge && entity.isPending && !entity.closedStatus,
  );
  const isInReview =
    !isMergeDue &&
    entity.isPending &&
    !entity.closedStatus &&
    (entity.state === "result_review" ||
      entity.state === "review" ||
      entity.state === "review_pending" ||
      Boolean(entity.liveRef?.partKey));
  const decision =
    latestReview?.decision ||
    (entity.state === "evidence_complete" ||
    entity.state === "done" ||
    entity.state === "merged"
      ? "approved"
      : "");
  const isAccepted =
    !isInReview &&
    (decision === "approve" ||
      decision === "approved" ||
      entity.state === "evidence_complete" ||
      entity.state === "done" ||
      entity.state === "merged");
  return { decision, isMergeDue, isInReview, isAccepted };
}

function resolveCommitShaForPair(
  entity: StreamEntity,
  activePart: ResultPart | undefined,
  activeReview: ResultHistoryEntry | undefined,
  resultHistory: readonly ResultHistoryEntry[],
): string {
  if (isRealCommitSha(activeReview?.commitSha)) {
    return activeReview!.commitSha!.trim();
  }
  const activeNorm = normPartKey(activePart?.key);
  const belongsToOtherPart = (sha?: string | null) => {
    const norm = (sha ?? "").trim().toLowerCase();
    if (!norm || !activeNorm) return false;
    return resultHistory.some(
      (h) =>
        normPartKey(h.key) !== activeNorm &&
        (h.commitSha ?? "").trim().toLowerCase() === norm,
    );
  };
  if (
    isRealCommitSha(entity.liveRef?.merge?.sha) &&
    !belongsToOtherPart(entity.liveRef?.merge?.sha)
  ) {
    return entity.liveRef!.merge!.sha!.trim();
  }
  if (isRealCommitSha(entity.sha) && !belongsToOtherPart(entity.sha)) {
    return entity.sha!.trim();
  }
  return "";
}

export function resolveLatestResultMeta(
  entity: StreamEntity,
  selectedPartKey?: string,
) {
  const resultParts = entity.parts.filter(
    (p) => normPartKey(p.key) !== "plan",
  );
  const resultHistory = [...entity.history]
    .filter((h) => Boolean(h.key && normPartKey(h.key) !== "plan"))
    .sort((a, b) => b.id - a.id);
  const submittedParts: readonly ResultPart[] = resultParts.filter((p) =>
    isPartSubmitted(p, resultHistory),
  );
  const { activePart: latestPart, activeReview: latestReview } =
    resolveActiveResultPair(entity, resultParts, resultHistory, selectedPartKey);

  const commitSha = resolveCommitShaForPair(
    entity,
    latestPart,
    latestReview,
    resultHistory,
  );
  const activePartRun = latestPart
    ? entity.runs.find((r) => normPartKey(r.part) === normPartKey(latestPart.key))
    : undefined;
  const branch =
    activePartRun?.branch ||
    entity.liveRef?.merge?.source ||
    entity.runs[0]?.branch ||
    entity.branch ||
    "";

  const reviewItemMatchesActive =
    Boolean(entity.reviewItem?.body?.trim()) &&
    (!latestPart ||
      (typeof entity.reviewItem?.requestId === "number" &&
        (entity.reviewItem.requestId === latestReview?.id ||
          entity.reviewItem.requestId === latestPart.requestId)));
  const candidateSummaries = [
    latestPart?.body?.trim(),
    reviewItemMatchesActive ? entity.reviewItem?.body?.trim() : undefined,
    latestReview?.reason?.trim(),
  ].filter((s): s is string => Boolean(s && !isPlanBodyText(s)));
  const rawSummary = candidateSummaries[0] ?? "";
  const summary = stripMarkdownInline(rawSummary);

  const { checksPassed, checksTotal } = resolveResultCheckCounts(
    entity,
    latestReview,
  );
  const guardPassed =
    latestPart?.testGuardPassed ??
    latestReview?.guardPassed ??
    (!latestPart && !latestReview
      ? entity.parts.some((p) => p.testGuardPassed === false)
        ? false
        : entity.parts.some((p) => p.testGuardPassed === true)
          ? true
          : null
      : null);
  const { decision, isMergeDue, isInReview, isAccepted } =
    resolveResultStatusFlags(entity, latestReview);

  const rawPaths = latestPart?.paths?.length
    ? latestPart.paths
    : entity.paths.length
      ? entity.paths
      : entity.openspecFiles.map((f) => f.path);

  return {
    latestPart,
    latestReview,
    submittedParts,
    commitSha,
    branch,
    summary,
    rawSummary,
    checksPassed,
    checksTotal,
    guardPassed,
    decision,
    isMergeDue,
    isInReview,
    isAccepted,
    rawPaths,
    filePathsCount: rawPaths.length,
  };
}

export type LatestResultMeta = ReturnType<typeof resolveLatestResultMeta>;

export function buildUnifiedCheckSummary({
  summarized,
  primaryLogs,
  effectiveOutcomes,
  commitSha,
  expectedTreeSha,
  requestId,
  partKey,
  guardPassed,
}: {
  summarized: ReturnType<typeof summarizeProof>;
  primaryLogs: readonly ReviewArtifact[];
  effectiveOutcomes: readonly DeskCheckOutcome[];
  commitSha: string;
  expectedTreeSha?: string;
  requestId?: number | null;
  partKey?: string | null;
  guardPassed: boolean | null;
}): UnifiedCheckSummaryData {
  const scopedLogs = filterCheckLogsForScope(primaryLogs, {
    expectedTreeSha,
    requestId,
    partKey,
  });
  const {
    classified,
    a4DiagnosticLogs,
    failedCheckLogs: rawFailedCheckLogs,
    scenarioCandidateLogs,
  } = partitionCheckLogs(scopedLogs);
  const outcomeIndex = buildOutcomeIndex(effectiveOutcomes);
  const scenarioLogIndex = buildScenarioLogIndex(scenarioCandidateLogs);
  const usedIds = new Set<number>();
  const unifiedRows: UnifiedCheckItem[] = summarized.rows.map(
    ({ row, state }) => ({
      scenario: row.scenario,
      state,
      commitSha: row.sha || commitSha,
      treeSha: row.tree_sha || expectedTreeSha,
      outcome: matchOutcomeForCheck(
        row.scenario,
        effectiveOutcomes,
        summarized.rows.length,
        outcomeIndex,
      ),
      artifact:
        matchArtifactForCheck(
          row.scenario,
          scenarioCandidateLogs,
          usedIds,
          summarized.rows.length,
          scenarioLogIndex,
        ) ??
        (state !== "passed"
          ? matchFailedLogForCheck(row.scenario, rawFailedCheckLogs, usedIds)
          : undefined),
    }),
  );
  const failedCheckLogs = rawFailedCheckLogs.filter(
    (item) => !usedIds.has(item.id),
  );
  const extraLogs: ReviewArtifact[] = [];
  for (const item of classified) {
    if (
      item.kind === "a4_diagnostic" ||
      item.kind === "check_failure" ||
      usedIds.has(item.artifact.id)
    ) {
      continue;
    }
    extraLogs.push(item.artifact);
  }

  const hasGuardRow = guardPassed !== null;
  const hasA4Failure = a4DiagnosticLogs.length > 0;
  const passedChecks = summarized.passed + (guardPassed === true ? 1 : 0);
  const failedScenarioChecks = unifiedRows.filter(
    (r) => r.state !== "passed",
  ).length;
  const failedGuardChecks = guardPassed === false ? 1 : 0;
  const unmatchedFailedLogsCount = failedCheckLogs.length;
  const failedChecksCount =
    failedScenarioChecks +
    failedGuardChecks +
    (hasA4Failure ? 1 : 0) +
    unmatchedFailedLogsCount;
  const totalChecks =
    unifiedRows.length +
    (hasGuardRow ? 1 : 0) +
    (hasA4Failure ? 1 : 0) +
    unmatchedFailedLogsCount;
  const hasExplicitFailure =
    hasA4Failure ||
    unmatchedFailedLogsCount > 0 ||
    failedGuardChecks > 0 ||
    unifiedRows.some((r) => r.state === "failed" || r.state === "dirty");

  return {
    unifiedRows,
    a4DiagnosticLogs,
    diagnosticLogs: a4DiagnosticLogs,
    failedCheckLogs,
    extraLogs,
    hasA4Failure,
    passedChecks,
    failedChecksCount,
    totalChecks,
    hasExplicitFailure,
  };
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

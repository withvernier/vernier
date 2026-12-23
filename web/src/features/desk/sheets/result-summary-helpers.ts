import type { DeskCheckOutcome } from "@/api/desk/types";
import type { summarizeProof } from "@/features/task-timeline/review-proof";
import type { StreamEntity } from "@/lib/stream-items";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import { resolveTaskReviewContexts } from "./entity-provenance-footer";
import {
  buildOutcomeIndex,
  buildScenarioLogIndex,
  deduplicateFailedCheckLogs,
  extractArtifactCheckLabel,
  filterCheckLogsForScope,
  isFailedCheckLog,
  isFailedCheckOutcome,
  isPassLogArtifact,
  matchArtifactForCheck,
  matchFailedLogForCheck,
  matchOutcomeForCheck,
  normalizeCheckKey,
  partitionCheckLogs,
  resolveCheckRowArtifactAndState,
  resolveCheckRowOutcome,
} from "./result-check-matching";
import {
  formatChecksBadgeLabel,
  formatDurationHuman,
  formatHonestScopeCount,
  formatMergeModeLabel,
  isBlockingState,
  isLiveRefForActivePair,
  isPartSubmitted,
  isPlanBodyText,
  isRealCommitSha,
  normPartKey,
  type ResultPart,
  resolveActiveResultPair,
  resolveBranchForPair,
  resolveCommitShaForPair,
  resolveResultCheckCounts,
  resolveResultStatusFlags,
  splitFilePath,
} from "./result-summary-format";
import type { ReviewArtifact } from "./review-artifacts-model";

export {
  formatChecksBadgeLabel,
  formatDurationHuman,
  formatHonestScopeCount,
  formatMergeModeLabel,
  matchArtifactForCheck,
  matchOutcomeForCheck,
  splitFilePath,
};

export interface UnifiedCheckItem {
  scenario: string;
  state: string;
  required?: boolean;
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
  const liveRefMatchesActive = isLiveRefForActivePair(
    entity,
    latestPart,
    latestReview,
    resultHistory,
  );

  const commitSha = resolveCommitShaForPair(
    entity,
    latestPart,
    latestReview,
    resultHistory,
    liveRefMatchesActive,
  );
  const branch = resolveBranchForPair(
    entity,
    latestPart,
    latestReview,
    liveRefMatchesActive,
  );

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
    latestPart,
    latestReview,
    liveRefMatchesActive,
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
    resolveResultStatusFlags(entity, latestReview, liveRefMatchesActive);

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

function appendUnmatchedFailedOutcomes({
  unifiedRows,
  effectiveOutcomes,
  matchedOutcomes,
  rawFailedCheckLogs,
  commitSha,
  expectedTreeSha,
  usedIds,
}: {
  unifiedRows: UnifiedCheckItem[];
  effectiveOutcomes: readonly DeskCheckOutcome[];
  matchedOutcomes: ReadonlySet<DeskCheckOutcome>;
  rawFailedCheckLogs: readonly ReviewArtifact[];
  commitSha: string;
  expectedTreeSha?: string;
  usedIds: Set<number>;
}) {
  const seenSyntheticKeys = new Set<string>();
  for (const outcome of effectiveOutcomes) {
    if (matchedOutcomes.has(outcome) || !isFailedCheckOutcome(outcome)) {
      continue;
    }
    const scenario =
      outcome.check_key?.trim() || outcome.source?.trim() || "check";
    const normKey = normalizeCheckKey(scenario);
    if (normKey && seenSyntheticKeys.has(normKey)) continue;
    if (normKey) seenSyntheticKeys.add(normKey);
    unifiedRows.push({
      scenario,
      state: "failed",
      required: true,
      commitSha,
      treeSha: expectedTreeSha,
      outcome,
      artifact: matchFailedLogForCheck(scenario, rawFailedCheckLogs, usedIds),
    });
  }
}

function buildUnifiedRowsFromProof({
  summarized,
  effectiveOutcomes,
  scenarioCandidateLogs,
  rawFailedCheckLogs,
  commitSha,
  expectedTreeSha,
  usedIds,
}: {
  summarized: ReturnType<typeof summarizeProof>;
  effectiveOutcomes: readonly DeskCheckOutcome[];
  scenarioCandidateLogs: readonly ReviewArtifact[];
  rawFailedCheckLogs: readonly ReviewArtifact[];
  commitSha: string;
  expectedTreeSha?: string;
  usedIds: Set<number>;
}): UnifiedCheckItem[] {
  const outcomeIndex = buildOutcomeIndex(effectiveOutcomes);
  const scenarioLogIndex = buildScenarioLogIndex(scenarioCandidateLogs);
  const neutralCandidateLogs = scenarioCandidateLogs.filter(
    (item) => !isPassLogArtifact(item),
  );
  const neutralLogIndex = buildScenarioLogIndex(neutralCandidateLogs);
  const matchedOutcomes = new Set<DeskCheckOutcome>();

  const unifiedRows: UnifiedCheckItem[] = summarized.rows.map(
    ({ row, state, required }) => {
      const outcome = resolveCheckRowOutcome(
        row.scenario,
        effectiveOutcomes,
        summarized.rows.length,
        outcomeIndex,
        matchedOutcomes,
      );
      const resolved = resolveCheckRowArtifactAndState({
        scenario: row.scenario,
        baseState: state,
        outcome,
        totalProofRows: summarized.rows.length,
        scenarioCandidateLogs,
        scenarioLogIndex,
        neutralCandidateLogs,
        neutralLogIndex,
        rawFailedCheckLogs,
        usedIds,
      });
      return {
        scenario: row.scenario,
        state: resolved.state,
        required,
        commitSha: row.sha || commitSha,
        treeSha: row.tree_sha || expectedTreeSha,
        outcome,
        artifact: resolved.artifact,
      };
    },
  );

  appendUnmatchedFailedOutcomes({
    unifiedRows,
    effectiveOutcomes,
    matchedOutcomes,
    rawFailedCheckLogs,
    commitSha,
    expectedTreeSha,
    usedIds,
  });

  return unifiedRows;
}

function applyFailClosedIncompleteState(
  unifiedRows: UnifiedCheckItem[],
  complete: boolean,
  guardPassed: boolean | null,
) {
  const hasOptionalSkippedOnly =
    unifiedRows.some((r) => r.state === "skipped" && r.required === false) &&
    unifiedRows.every(
      (r) =>
        r.state === "passed" ||
        (r.state === "skipped" && r.required === false),
    );
  if (
    !complete &&
    unifiedRows.length > 0 &&
    unifiedRows.every((r) => r.state === "passed") &&
    !hasOptionalSkippedOnly &&
    guardPassed !== false
  ) {
    for (const row of unifiedRows) {
      row.state = "uncertain";
    }
  }
}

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
  const usedIds = new Set<number>();
  const unifiedRows = buildUnifiedRowsFromProof({
    summarized,
    effectiveOutcomes,
    scenarioCandidateLogs,
    rawFailedCheckLogs,
    commitSha,
    expectedTreeSha,
    usedIds,
  });
  applyFailClosedIncompleteState(unifiedRows, summarized.complete, guardPassed);

  const representedFailedScenarios = new Set(
    unifiedRows
      .filter((r) => r.state === "failed" || r.state === "dirty")
      .map((r) => normalizeCheckKey(r.scenario))
      .filter(Boolean),
  );
  const failedCheckLogs = deduplicateFailedCheckLogs(
    rawFailedCheckLogs.filter((item) => {
      if (usedIds.has(item.id)) return false;
      const label = extractArtifactCheckLabel(item);
      return !(label && representedFailedScenarios.has(label));
    }),
  );
  const extraLogs = classified
    .filter(
      (item) =>
        item.kind !== "a4_diagnostic" &&
        item.kind !== "check_failure" &&
        !usedIds.has(item.artifact.id) &&
        !(
          item.kind === "scenario" &&
          isPassLogArtifact(item.artifact) &&
          representedFailedScenarios.has(item.label)
        ),
    )
    .map((item) => item.artifact);

  const hasGuardRow = guardPassed !== null;
  const hasA4Failure = a4DiagnosticLogs.length > 0;
  const passedChecks =
    unifiedRows.filter((r) => r.state === "passed").length +
    (guardPassed === true ? 1 : 0);
  const failedScenarioChecks = unifiedRows.filter((r) =>
    isBlockingState(r.state, r.required !== false),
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
    unifiedRows.some(
      (r) =>
        r.state === "failed" ||
        r.state === "dirty" ||
        isFailedCheckOutcome(r.outcome) ||
        Boolean(r.artifact && isFailedCheckLog(r.artifact)),
    );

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

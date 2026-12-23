import type { DeskCheckOutcome } from "@/api/desk/types";
import {
  formatArtifactCaption,
  isA4DiagnosticArtifact,
  isArtifactStale,
  type ReviewArtifact,
} from "./review-artifacts-model";

export type ClassifiedCheckLog =
  | { kind: "a4_diagnostic"; artifact: ReviewArtifact }
  | { kind: "check_failure"; artifact: ReviewArtifact; label: string }
  | { kind: "scenario"; artifact: ReviewArtifact; label: string }
  | { kind: "other"; artifact: ReviewArtifact };

export interface PartitionedCheckLogs {
  classified: ClassifiedCheckLog[];
  a4DiagnosticLogs: ReviewArtifact[];
  failedCheckLogs: ReviewArtifact[];
  scenarioCandidateLogs: ReviewArtifact[];
  otherLogs: ReviewArtifact[];
}

export interface CheckLogScope {
  expectedTreeSha?: string | null;
  partKey?: string | null;
  requestId?: number | null;
}

export interface ScenarioLogIndex {
  byLabel: Map<string, ReviewArtifact>;
  ambiguousLabels: Set<string>;
  candidates: ReviewArtifact[];
}

export function normalizeCheckKey(value?: string | null): string {
  return (value ?? "").trim().toLowerCase();
}

export function treeShaMatches(
  actual?: string | null,
  expected?: string | null,
): boolean {
  const normActual = (actual ?? "").trim().toLowerCase();
  const normExpected = (expected ?? "").trim().toLowerCase();
  if (!normActual || !normExpected) return true;
  if (normActual === normExpected) return true;
  const minLen = Math.min(normActual.length, normExpected.length);
  if (minLen < 7) return false;
  return (
    normActual.startsWith(normExpected) || normExpected.startsWith(normActual)
  );
}

export function filterCheckLogsForScope(
  logs: readonly ReviewArtifact[],
  scope: CheckLogScope,
): ReviewArtifact[] {
  const normScopePart = normalizeCheckKey(scope.partKey);
  const scopeReqId =
    typeof scope.requestId === "number" &&
    Number.isFinite(scope.requestId) &&
    scope.requestId > 0
      ? scope.requestId
      : 0;

  return logs.filter((artifact) => {
    if (isArtifactStale(artifact, scope.expectedTreeSha)) {
      return false;
    }
    const normLogPart = normalizeCheckKey(artifact.part_key);
    if (normScopePart && normLogPart && normLogPart !== normScopePart) {
      return false;
    }
    const logReqId =
      typeof artifact.request_id === "number" &&
      Number.isFinite(artifact.request_id) &&
      artifact.request_id > 0
        ? artifact.request_id
        : 0;
    if (scopeReqId > 0 && logReqId > 0 && logReqId !== scopeReqId) {
      return false;
    }
    return true;
  });
}

export function isDiagnosticCheckLog(
  artifact: Pick<ReviewArtifact, "caption"> & { group_key?: string },
): boolean {
  return isA4DiagnosticArtifact(artifact);
}

export function isFailedCheckLog(
  artifact: Pick<ReviewArtifact, "caption"> & { group_key?: string },
): boolean {
  return (
    !isA4DiagnosticArtifact(artifact) &&
    formatArtifactCaption(artifact.caption).verdict === "fail"
  );
}

export function extractArtifactCheckLabel(
  artifact: Pick<ReviewArtifact, "caption">,
): string {
  return normalizeCheckKey(formatArtifactCaption(artifact.caption).text);
}

export function classifyCheckLogArtifact(
  artifact: ReviewArtifact,
): ClassifiedCheckLog {
  if (isA4DiagnosticArtifact(artifact)) {
    return { kind: "a4_diagnostic", artifact };
  }
  const formatted = formatArtifactCaption(artifact.caption);
  const label = normalizeCheckKey(formatted.text);
  if (formatted.verdict === "fail") {
    return { kind: "check_failure", artifact, label };
  }
  if (
    label &&
    (formatted.verdict === "pass" || artifact.kind === "command_log")
  ) {
    return { kind: "scenario", artifact, label };
  }
  return { kind: "other", artifact };
}

export function partitionCheckLogs(
  logs: readonly ReviewArtifact[],
): PartitionedCheckLogs {
  const classified: ClassifiedCheckLog[] = [];
  const a4DiagnosticLogs: ReviewArtifact[] = [];
  const failedCheckLogs: ReviewArtifact[] = [];
  const scenarioCandidateLogs: ReviewArtifact[] = [];
  const otherLogs: ReviewArtifact[] = [];

  for (const artifact of logs) {
    const entry = classifyCheckLogArtifact(artifact);
    classified.push(entry);
    switch (entry.kind) {
      case "a4_diagnostic":
        a4DiagnosticLogs.push(entry.artifact);
        break;
      case "check_failure":
        failedCheckLogs.push(entry.artifact);
        break;
      case "scenario":
        scenarioCandidateLogs.push(entry.artifact);
        break;
      case "other":
        otherLogs.push(entry.artifact);
        break;
    }
  }

  return {
    classified,
    a4DiagnosticLogs,
    failedCheckLogs,
    scenarioCandidateLogs,
    otherLogs,
  };
}

export function buildOutcomeIndex(
  outcomes: readonly DeskCheckOutcome[],
): Map<string, DeskCheckOutcome> {
  const index = new Map<string, DeskCheckOutcome>();
  const ambiguous = new Set<string>();
  for (const outcome of outcomes) {
    const key = normalizeCheckKey(outcome.check_key);
    if (!key || ambiguous.has(key)) continue;
    if (index.has(key)) {
      index.delete(key);
      ambiguous.add(key);
      continue;
    }
    index.set(key, outcome);
  }
  return index;
}

export function matchOutcomeForCheck(
  scenario: string,
  outcomes: readonly DeskCheckOutcome[],
  totalChecks: number,
  outcomeIndex?: ReadonlyMap<string, DeskCheckOutcome>,
): DeskCheckOutcome | undefined {
  const normScenario = normalizeCheckKey(scenario);
  if (!normScenario) return undefined;
  const exact = outcomeIndex
    ? outcomeIndex.get(normScenario)
    : buildOutcomeIndex(outcomes).get(normScenario);
  if (exact) return exact;
  if (totalChecks === 1 && outcomes.length === 1) {
    const single = outcomes[0];
    return normalizeCheckKey(single?.check_key) ? single : undefined;
  }
  return undefined;
}

export function buildScenarioLogIndex(
  logs: readonly ReviewArtifact[],
): ScenarioLogIndex {
  const byLabel = new Map<string, ReviewArtifact>();
  const ambiguousLabels = new Set<string>();
  const candidates: ReviewArtifact[] = [];

  for (const artifact of logs) {
    const entry = classifyCheckLogArtifact(artifact);
    if (entry.kind !== "scenario") continue;
    candidates.push(artifact);

    const keys = new Set<string>();
    if (entry.label) keys.add(entry.label);
    const captionKey = normalizeCheckKey(artifact.caption);
    if (captionKey) keys.add(captionKey);

    for (const key of keys) {
      if (ambiguousLabels.has(key)) continue;
      if (byLabel.has(key)) {
        byLabel.delete(key);
        ambiguousLabels.add(key);
      } else {
        byLabel.set(key, artifact);
      }
    }
  }

  return { byLabel, ambiguousLabels, candidates };
}

export function matchArtifactForCheck(
  scenario: string,
  primaryLogs: readonly ReviewArtifact[],
  usedIds: Set<number>,
  totalChecks: number,
  logIndex?: ScenarioLogIndex,
): ReviewArtifact | undefined {
  const normScenario = normalizeCheckKey(scenario);
  if (!normScenario) return undefined;

  const index = logIndex ?? buildScenarioLogIndex(primaryLogs);
  if (index.ambiguousLabels.has(normScenario)) return undefined;

  const exact = index.byLabel.get(normScenario);
  if (exact) {
    if (usedIds.has(exact.id)) return undefined;
    usedIds.add(exact.id);
    return exact;
  }

  if (totalChecks === 1 && index.candidates.length === 1) {
    const single = index.candidates[0];
    if (single && !usedIds.has(single.id)) {
      usedIds.add(single.id);
      return single;
    }
  }

  return undefined;
}

function compareLogAttemptDesc(a: ReviewArtifact, b: ReviewArtifact): number {
  const ta = Date.parse(a.created_at);
  const tb = Date.parse(b.created_at);
  if (Number.isFinite(ta) && Number.isFinite(tb) && ta !== tb) {
    return tb - ta;
  }
  return b.id - a.id;
}

export function matchFailedLogForCheck(
  scenario: string,
  failedCheckLogs: readonly ReviewArtifact[],
  usedIds: Set<number>,
): ReviewArtifact | undefined {
  const normScenario = normalizeCheckKey(scenario);
  if (!normScenario) return undefined;
  const available = failedCheckLogs.filter((a) => !usedIds.has(a.id));
  const exactMatches = available.filter(
    (a) =>
      extractArtifactCheckLabel(a) === normScenario ||
      normalizeCheckKey(a.caption) === normScenario,
  );
  if (exactMatches.length === 0) return undefined;
  const [matched] = [...exactMatches].sort(compareLogAttemptDesc);
  usedIds.add(matched.id);
  return matched;
}

export function deduplicateFailedCheckLogs(
  logs: readonly ReviewArtifact[],
): ReviewArtifact[] {
  const sorted = [...logs].sort(compareLogAttemptDesc);
  const seenLabels = new Set<string>();
  const result: ReviewArtifact[] = [];
  for (const item of sorted) {
    const label = extractArtifactCheckLabel(item);
    if (label) {
      if (seenLabels.has(label)) continue;
      seenLabels.add(label);
    }
    result.push(item);
  }
  return result;
}

export function isFailedCheckOutcome(outcome?: DeskCheckOutcome): boolean {
  if (!outcome) return false;
  return outcome.passed !== true || outcome.exit_code !== 0;
}

export function isPassLogArtifact(artifact: ReviewArtifact): boolean {
  return formatArtifactCaption(artifact.caption).verdict === "pass";
}

export function resolveCheckRowOutcome(
  scenario: string,
  effectiveOutcomes: readonly DeskCheckOutcome[],
  totalProofRows: number,
  outcomeIndex: ReadonlyMap<string, DeskCheckOutcome>,
  matchedOutcomes: Set<DeskCheckOutcome>,
): DeskCheckOutcome | undefined {
  const normScenario = normalizeCheckKey(scenario);
  let outcome = matchOutcomeForCheck(
    scenario,
    effectiveOutcomes,
    totalProofRows,
    outcomeIndex,
  );
  const failedForScenario = effectiveOutcomes.find(
    (o) =>
      normalizeCheckKey(o.check_key) === normScenario &&
      isFailedCheckOutcome(o),
  );
  if (failedForScenario && !isFailedCheckOutcome(outcome)) {
    outcome = failedForScenario;
  }
  if (outcome) {
    matchedOutcomes.add(outcome);
    for (const o of effectiveOutcomes) {
      if (normalizeCheckKey(o.check_key) === normScenario) {
        matchedOutcomes.add(o);
      }
    }
  }
  return outcome;
}

export function resolveCheckRowArtifactAndState({
  scenario,
  baseState,
  outcome,
  totalProofRows,
  scenarioCandidateLogs,
  scenarioLogIndex,
  neutralCandidateLogs,
  neutralLogIndex,
  rawFailedCheckLogs,
  usedIds,
}: {
  scenario: string;
  baseState: string;
  outcome?: DeskCheckOutcome;
  totalProofRows: number;
  scenarioCandidateLogs: readonly ReviewArtifact[];
  scenarioLogIndex: ScenarioLogIndex;
  neutralCandidateLogs: readonly ReviewArtifact[];
  neutralLogIndex: ScenarioLogIndex;
  rawFailedCheckLogs: readonly ReviewArtifact[];
  usedIds: Set<number>;
}): { state: string; artifact?: ReviewArtifact } {
  let effectiveState = isFailedCheckOutcome(outcome)
    ? baseState === "dirty"
      ? "dirty"
      : "failed"
    : baseState;

  if (effectiveState === "passed") {
    return {
      state: effectiveState,
      artifact: matchArtifactForCheck(
        scenario,
        scenarioCandidateLogs,
        usedIds,
        totalProofRows,
        scenarioLogIndex,
      ),
    };
  }

  const matchedFail = matchFailedLogForCheck(
    scenario,
    rawFailedCheckLogs,
    usedIds,
  );
  if (matchedFail) {
    if (effectiveState !== "dirty") {
      effectiveState = "failed";
    }
    return { state: effectiveState, artifact: matchedFail };
  }

  return {
    state: effectiveState,
    artifact: matchArtifactForCheck(
      scenario,
      neutralCandidateLogs,
      usedIds,
      totalProofRows,
      neutralLogIndex,
    ),
  };
}

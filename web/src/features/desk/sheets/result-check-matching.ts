import type { DeskCheckOutcome } from "@/api/desk/types";
import {
  formatArtifactCaption,
  isA4DiagnosticArtifact,
  type ReviewArtifact,
} from "./review-artifacts-model";

export type ClassifiedCheckLog =
  | { kind: "diagnostic"; artifact: ReviewArtifact }
  | { kind: "scenario"; artifact: ReviewArtifact; label: string }
  | { kind: "other"; artifact: ReviewArtifact };

export interface PartitionedCheckLogs {
  classified: ClassifiedCheckLog[];
  diagnosticLogs: ReviewArtifact[];
  scenarioCandidateLogs: ReviewArtifact[];
  otherLogs: ReviewArtifact[];
}

export function normalizeCheckKey(value?: string | null): string {
  return (value ?? "").trim().toLowerCase();
}

export function isDiagnosticCheckLog(
  artifact: Pick<ReviewArtifact, "caption">,
): boolean {
  return (
    isA4DiagnosticArtifact(artifact) ||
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
  if (isDiagnosticCheckLog(artifact)) {
    return { kind: "diagnostic", artifact };
  }
  const formatted = formatArtifactCaption(artifact.caption);
  const label = normalizeCheckKey(formatted.text);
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
  const diagnosticLogs: ReviewArtifact[] = [];
  const scenarioCandidateLogs: ReviewArtifact[] = [];
  const otherLogs: ReviewArtifact[] = [];

  for (const artifact of logs) {
    const entry = classifyCheckLogArtifact(artifact);
    classified.push(entry);
    switch (entry.kind) {
      case "diagnostic":
        diagnosticLogs.push(entry.artifact);
        break;
      case "scenario":
        scenarioCandidateLogs.push(entry.artifact);
        break;
      case "other":
        otherLogs.push(entry.artifact);
        break;
    }
  }

  return { classified, diagnosticLogs, scenarioCandidateLogs, otherLogs };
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
  return totalChecks === 1 && outcomes.length === 1 ? outcomes[0] : undefined;
}

export function matchArtifactForCheck(
  scenario: string,
  primaryLogs: readonly ReviewArtifact[],
  usedIds: Set<number>,
  totalChecks: number,
): ReviewArtifact | undefined {
  const normScenario = normalizeCheckKey(scenario);
  if (!normScenario) return undefined;

  const nonDiagnosticLogs = primaryLogs.filter((a) => !isDiagnosticCheckLog(a));
  const available = nonDiagnosticLogs.filter((a) => !usedIds.has(a.id));
  if (available.length === 0) return undefined;

  const exactMatches = available.filter((a) => {
    const label = extractArtifactCheckLabel(a);
    return (
      label === normScenario || normalizeCheckKey(a.caption) === normScenario
    );
  });
  if (exactMatches.length === 1) {
    const matched = exactMatches[0];
    usedIds.add(matched.id);
    return matched;
  }
  if (exactMatches.length > 1) {
    return undefined;
  }

  if (
    totalChecks === 1 &&
    nonDiagnosticLogs.length === 1 &&
    available.length === 1
  ) {
    const single = available[0];
    usedIds.add(single.id);
    return single;
  }

  return undefined;
}

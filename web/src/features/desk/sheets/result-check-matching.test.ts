import { describe, expect, it } from "bun:test";
import type { DeskCheckOutcome } from "@/api/desk/types";
import { summarizeProof } from "@/features/task-timeline/review-proof";
import {
  buildOutcomeIndex,
  classifyCheckLogArtifact,
  matchArtifactForCheck,
  matchOutcomeForCheck,
  partitionCheckLogs,
} from "./result-check-matching";
import {
  buildUnifiedCheckSummary,
  matchArtifactForCheck as reexportedMatchArtifactForCheck,
  matchOutcomeForCheck as reexportedMatchOutcomeForCheck,
} from "./result-summary-helpers";
import {
  partitionAndOrderLogArtifacts,
  type ReviewArtifact,
} from "./review-artifacts-model";

const COMMIT_SHA = "a".repeat(40);
const TREE_SHA = "b".repeat(40);
const EVIDENCE_SHA = "f".repeat(64);

function makeLogArtifact(
  overrides: Partial<ReviewArtifact> & Pick<ReviewArtifact, "id" | "caption">,
): ReviewArtifact {
  return {
    request_id: 11,
    part_key: "R1",
    task_key: "VRN-969",
    kind: "command_log",
    provenance: "harness_captured",
    group_key: "",
    variant: "",
    media_type: "text/plain",
    size_bytes: 256,
    blob_sha256: EVIDENCE_SHA,
    tree_sha: TREE_SHA,
    created_at: "2026-01-01T00:00:00Z",
    content_url: `/api/review-artifacts/${overrides.id}/content`,
    ...overrides,
  };
}

function makePassedProof(scenarios: readonly string[]) {
  return summarizeProof({
    expectedSha: COMMIT_SHA,
    evidence: scenarios.map((scenario) => ({
      scenario,
      status: "passed" as const,
      sha: COMMIT_SHA,
      tree_sha: TREE_SHA,
      test: "go test",
      report: `eval=passed dirty=false checks=1 commit=${COMMIT_SHA} tree=${TREE_SHA} evidence_sha256=${EVIDENCE_SHA}`,
    })),
  });
}

describe("Q1: A4 diagnostic log classification and counter preservation", () => {
  const a4FailLog = makeLogArtifact({
    id: 1,
    caption: `A4 l4_check_failed: scenario=merge exit_code=1 tree_sha=${TREE_SHA}`,
  });

  it("preserves A4 failure across single, multi, and name-colliding passed scenarios", () => {
    const primaryLogs = partitionAndOrderLogArtifacts(
      [a4FailLog],
      TREE_SHA,
    ).primary;

    for (const scenarios of [["unit"], ["unit", "ui"], ["merge", "ui"]]) {
      const summarized = makePassedProof(scenarios);
      const summary = buildUnifiedCheckSummary({
        summarized,
        primaryLogs,
        effectiveOutcomes: [],
        commitSha: COMMIT_SHA,
        expectedTreeSha: TREE_SHA,
        guardPassed: null,
      });

      expect(summary.hasA4Failure).toBe(true);
      expect(summary.hasExplicitFailure).toBe(true);
      expect(summary.diagnosticLogs.map((l) => l.id)).toEqual([a4FailLog.id]);
      expect(summary.passedChecks).toBe(scenarios.length);
      expect(summary.failedChecksCount).toBe(1);
      expect(summary.totalChecks).toBe(scenarios.length + 1);
      expect(summary.unifiedRows.every((r) => r.artifact === undefined)).toBe(
        true,
      );
    }
  });

  it("accounts for test-guard alongside A4 diagnostic failure", () => {
    const summarized = makePassedProof(["merge", "ui"]);
    const withPassingGuard = buildUnifiedCheckSummary({
      summarized,
      primaryLogs: [a4FailLog],
      effectiveOutcomes: [],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: true,
    });
    expect(withPassingGuard.hasA4Failure).toBe(true);
    expect(withPassingGuard.hasExplicitFailure).toBe(true);
    expect(withPassingGuard.passedChecks).toBe(3);
    expect(withPassingGuard.failedChecksCount).toBe(1);
    expect(withPassingGuard.totalChecks).toBe(4);

    const withFailingGuard = buildUnifiedCheckSummary({
      summarized: makePassedProof(["unit"]),
      primaryLogs: [a4FailLog],
      effectiveOutcomes: [],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: false,
    });
    expect(withFailingGuard.hasA4Failure).toBe(true);
    expect(withFailingGuard.hasExplicitFailure).toBe(true);
    expect(withFailingGuard.passedChecks).toBe(1);
    expect(withFailingGuard.failedChecksCount).toBe(2);
    expect(withFailingGuard.totalChecks).toBe(3);
  });

  it("classifies diagnostic, scenario, and other logs before scenario matching", () => {
    const scenarioLog = makeLogArtifact({
      id: 2,
      caption: "evaluate PASS: unit",
    });
    const otherLog = makeLogArtifact({
      id: 3,
      kind: "http_trace",
      caption: "GET /api/review-artifacts",
    });
    const failedEvalLog = makeLogArtifact({
      id: 4,
      caption: "evaluate FAIL: lint",
    });

    expect(classifyCheckLogArtifact(a4FailLog).kind).toBe("diagnostic");
    expect(classifyCheckLogArtifact(failedEvalLog).kind).toBe("diagnostic");
    expect(classifyCheckLogArtifact(scenarioLog)).toEqual({
      kind: "scenario",
      artifact: scenarioLog,
      label: "unit",
    });
    expect(classifyCheckLogArtifact(otherLog).kind).toBe("other");

    const partitioned = partitionCheckLogs([
      a4FailLog,
      scenarioLog,
      otherLog,
      failedEvalLog,
    ]);
    expect(partitioned.diagnosticLogs.map((l) => l.id)).toEqual([1, 4]);
    expect(partitioned.scenarioCandidateLogs.map((l) => l.id)).toEqual([2]);
    expect(partitioned.otherLogs.map((l) => l.id)).toEqual([3]);

    const summary = buildUnifiedCheckSummary({
      summarized: makePassedProof(["unit"]),
      primaryLogs: [a4FailLog, scenarioLog, otherLog],
      effectiveOutcomes: [],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: null,
    });
    expect(summary.hasA4Failure).toBe(true);
    expect(summary.diagnosticLogs.map((l) => l.id)).toEqual([1]);
    expect(summary.unifiedRows[0]?.artifact?.id).toBe(2);
    expect(summary.extraLogs.map((l) => l.id)).toEqual([3]);
  });
});

describe("Q4: order-independent outcome matching", () => {
  it("matches eval-10 to 1000ms regardless of lexicographic or reversed ordering", () => {
    const checks: DeskCheckOutcome[] = Array.from({ length: 10 }, (_, i) => ({
      source: "evaluate",
      check_key: `eval-${i + 1}`,
      exit_code: 0,
      passed: true,
      duration_ms: 100 * (i + 1),
    })).sort((a, b) => a.check_key.localeCompare(b.check_key));

    for (const items of [checks, [...checks].reverse()]) {
      const direct = matchOutcomeForCheck("eval-10", items, 10);
      const indexed = matchOutcomeForCheck(
        "eval-10",
        items,
        10,
        buildOutcomeIndex(items),
      );
      expect(direct?.check_key).toBe("eval-10");
      expect(direct?.duration_ms).toBe(1000);
      expect(indexed).toBe(direct);
    }
  });

  it("matches test-ui and test without prefix collision in either order", () => {
    const shortOutcome: DeskCheckOutcome = {
      check_key: "test",
      exit_code: 1,
      passed: false,
      duration_ms: 120,
      source: "evaluate",
    };
    const exactOutcome: DeskCheckOutcome = {
      check_key: "test-ui",
      exit_code: 0,
      passed: true,
      duration_ms: 340,
      source: "evaluate",
    };

    for (const list of [
      [shortOutcome, exactOutcome],
      [exactOutcome, shortOutcome],
    ]) {
      const uiMatch = matchOutcomeForCheck("test-ui", list, 2);
      const testMatch = matchOutcomeForCheck("test", list, 2);
      expect(uiMatch?.check_key).toBe("test-ui");
      expect(uiMatch?.exit_code).toBe(0);
      expect(testMatch?.check_key).toBe("test");
      expect(testMatch?.exit_code).toBe(1);
    }
  });

  it("returns undefined instead of substring fallback when exact key is absent", () => {
    const eval1: DeskCheckOutcome = {
      source: "evaluate",
      check_key: "eval-1",
      exit_code: 0,
      passed: true,
      duration_ms: 100,
    };
    expect(matchOutcomeForCheck("eval-10", [eval1], 2)).toBeUndefined();
    expect(matchOutcomeForCheck("eval-10", [eval1], 1)).toBe(eval1);
  });

  it("ignores empty keys and leaves duplicate normalized keys unbound", () => {
    const emptyKey: DeskCheckOutcome = {
      source: "evaluate",
      check_key: "   ",
      exit_code: 1,
      passed: false,
      duration_ms: 50,
    };
    const unitOutcome: DeskCheckOutcome = {
      source: "evaluate",
      check_key: "Unit",
      exit_code: 0,
      passed: true,
      duration_ms: 250,
    };
    const dupUnitOutcome: DeskCheckOutcome = {
      source: "evaluate",
      check_key: "unit",
      exit_code: 1,
      passed: false,
      duration_ms: 500,
    };

    expect(
      matchOutcomeForCheck("other", [emptyKey, unitOutcome], 2),
    ).toBeUndefined();
    expect(matchOutcomeForCheck("unit", [emptyKey, unitOutcome], 2)).toBe(
      unitOutcome,
    );
    expect(matchOutcomeForCheck("", [unitOutcome], 1)).toBeUndefined();
    expect(
      matchOutcomeForCheck("unit", [unitOutcome, dupUnitOutcome], 2),
    ).toBeUndefined();
    expect(
      matchOutcomeForCheck("unit", [dupUnitOutcome, unitOutcome], 2),
    ).toBeUndefined();
  });

  it("keeps result-summary-helpers re-exports aligned", () => {
    expect(reexportedMatchOutcomeForCheck).toBe(matchOutcomeForCheck);
    expect(reexportedMatchArtifactForCheck).toBe(matchArtifactForCheck);
  });
});

describe("Q1 + Q4: matchArtifactForCheck precision and diagnostic isolation", () => {
  const testLog = makeLogArtifact({ id: 10, caption: "evaluate PASS: test" });
  const testUiLog = makeLogArtifact({
    id: 11,
    caption: "evaluate PASS: test-ui",
  });
  const a4Log = makeLogArtifact({
    id: 12,
    caption: `A4 l4_check_failed: scenario=test exit_code=1 tree_sha=${TREE_SHA}`,
  });

  it("matches test and test-ui identically under permutations", () => {
    for (const logs of [
      [testLog, testUiLog],
      [testUiLog, testLog],
    ]) {
      const used = new Set<number>();
      expect(matchArtifactForCheck("test-ui", logs, used, 2)?.id).toBe(11);
      expect(matchArtifactForCheck("test", logs, used, 2)?.id).toBe(10);
    }
  });

  it("does not bind common prefixes or duplicate labels", () => {
    expect(
      matchArtifactForCheck("test", [testUiLog], new Set(), 2),
    ).toBeUndefined();
    expect(
      matchArtifactForCheck("test-ui", [testLog], new Set(), 2),
    ).toBeUndefined();

    const dupTestLog = makeLogArtifact({
      id: 13,
      caption: "evaluate PASS: test",
    });
    expect(
      matchArtifactForCheck("test", [testLog, dupTestLog], new Set(), 2),
    ).toBeUndefined();
    expect(
      matchArtifactForCheck("test", [dupTestLog, testLog], new Set(), 1),
    ).toBeUndefined();
  });

  it("rejects empty scenario keys and ignores diagnostic A4 logs even on direct call", () => {
    const used = new Set<number>();
    expect(matchArtifactForCheck("", [testLog], used, 1)).toBeUndefined();
    expect(matchArtifactForCheck("   ", [testLog], used, 2)).toBeUndefined();
    expect(matchArtifactForCheck("test", [a4Log], used, 1)).toBeUndefined();
    expect(matchArtifactForCheck("test", [a4Log], used, 2)).toBeUndefined();
    expect(used.size).toBe(0);

    const singleFallback = matchArtifactForCheck(
      "unit",
      [a4Log, testLog],
      used,
      1,
    );
    expect(singleFallback?.id).toBe(testLog.id);
    expect(used.has(a4Log.id)).toBe(false);
  });
});

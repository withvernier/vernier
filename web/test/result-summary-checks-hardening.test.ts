import { afterEach, describe, expect, it } from "bun:test";
import * as fc from "fast-check";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskCheckOutcome, DeskScenarioEvidence } from "@/api/desk/types";
import { filterCheckLogsForScope } from "@/features/desk/sheets/result-check-matching";
import { ResultChecksCard } from "@/features/desk/sheets/result-checks-section";
import {
  buildUnifiedCheckSummary,
  formatChecksBadgeLabel,
  resolveLatestResultMeta,
} from "@/features/desk/sheets/result-summary-helpers";
import {
  isArtifactStale,
  partitionAndOrderLogArtifacts,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-model";
import { summarizeProof } from "@/features/task-timeline/review-proof";
import { getLocale, setLocale, t } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

const SHA_A = "a".repeat(40);
const SHA_B = "b".repeat(40);
const TREE_SHA = "c".repeat(40);
const DIGEST_SHA = "d".repeat(64);
const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

type HistoryItem = StreamEntity["history"][number];
type PartItem = StreamEntity["parts"][number];

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "task:VRN-1031",
    code: "VRN-1031",
    kind: "work",
    title: "Result summary hardening",
    state: "working",
    isPending: false,
    origin: "internal",
    branch: "",
    parts: [],
    history: [],
    paths: [],
    openspecFiles: [],
    runs: [],
    letters: [],
    unblocks: [],
    ...overrides,
  } as unknown as StreamEntity;
}

function makePart(
  key = "R1",
  requestId = 1,
  extra: Partial<PartItem> = {},
): PartItem {
  return {
    key,
    requestId,
    state: "working",
    paths: [],
    ...extra,
  } as PartItem;
}

function makeHistory(
  id: number,
  key: string,
  extra: Partial<HistoryItem> = {},
): HistoryItem {
  return {
    id,
    key,
    decision: "",
    at: "12:00",
    reason: "",
    ...extra,
  };
}

function makePassedEvidence(
  scenario = "unit",
  treeSha = TREE_SHA,
): DeskScenarioEvidence {
  return {
    scenario,
    tree_sha: treeSha,
    status: "passed",
    sha: SHA_A,
    required: true,
    test: "bun test",
    report: `eval=passed dirty=false checks=1 commit=${SHA_A} tree=${treeSha} evidence_sha256=${DIGEST_SHA}`,
  };
}

function makeOutcome(
  checkKey: string,
  passed: boolean,
  exitCode = passed ? 0 : 1,
  durationMs = 1200,
): DeskCheckOutcome {
  return {
    source: "evaluate",
    check_key: checkKey,
    passed,
    exit_code: exitCode,
    duration_ms: durationMs,
  };
}

function makeLogArtifact(
  id: number,
  caption: string,
  overrides: Partial<ReviewArtifact> = {},
): ReviewArtifact {
  return {
    id,
    caption,
    request_id: 1,
    part_key: "R1",
    run_id: 1,
    task_key: "VRN-1031",
    tree_sha: TREE_SHA,
    group_key: "eval",
    kind: "command_log",
    provenance: "harness_captured",
    variant: "",
    media_type: "text/plain",
    content_url: `/api/review-artifacts/${id}/content`,
    size_bytes: 128,
    blob_sha256: DIGEST_SHA,
    created_at: `2026-01-01T00:00:0${id}Z`,
    ...overrides,
  };
}

function runUnifiedSummary(opts: {
  evidence?: DeskScenarioEvidence[];
  outcomes?: DeskCheckOutcome[];
  primaryLogs?: ReviewArtifact[];
  requiredChecks?: string[];
  guardPassed?: boolean | null;
}) {
  const effectiveOutcomes = opts.outcomes ?? [];
  const summarized = summarizeProof({
    evidence: opts.evidence ?? [],
    outcomes: effectiveOutcomes,
    requiredChecks: opts.requiredChecks ?? [],
    expectedSha: SHA_A,
  });
  const summary = buildUnifiedCheckSummary({
    summarized,
    primaryLogs: opts.primaryLogs ?? [],
    effectiveOutcomes,
    commitSha: SHA_A,
    expectedTreeSha: TREE_SHA,
    guardPassed: opts.guardPassed ?? null,
  });
  const badge = formatChecksBadgeLabel(
    summary.passedChecks,
    summary.failedChecksCount,
    summary.totalChecks,
    t,
  );
  return { summarized, summary, badge };
}

describe("Result metadata isolation across parts and retry attempts", () => {
  it("does not inherit decision or commit SHA from a previous attempt for a new request of the same part", () => {
    const previousHistory = makeHistory(1, "R1", {
      commitSha: SHA_A,
      decision: "approved",
    });

    const pendingMeta = resolveLatestResultMeta(
      makeEntity({ parts: [makePart("R1", 2)], history: [previousHistory] }),
      "R1",
    );
    expect(pendingMeta.latestPart?.requestId).toBe(2);
    expect(pendingMeta.latestReview).toBeUndefined();
    expect(pendingMeta.commitSha).toBe("");
    expect(pendingMeta.decision).toBe("");
    expect(pendingMeta.isAccepted).toBe(false);

    const ownMeta = resolveLatestResultMeta(
      makeEntity({
        parts: [makePart("R1", 2)],
        history: [previousHistory, makeHistory(2, "R1", { commitSha: SHA_B })],
      }),
      "R1",
    );
    expect(ownMeta.latestReview?.id).toBe(2);
    expect(ownMeta.commitSha).toBe(SHA_B);
  });

  it("keeps check counts for a selected part isolated from liveRef checks of another part", () => {
    const parts = [makePart("R1", 1), makePart("R2", 2)];
    const liveRefForR2 = {
      partKey: "R2",
      requestId: 2,
      evidence: [makePassedEvidence("unit")],
    };

    const withoutHistory = resolveLatestResultMeta(
      makeEntity({ parts, history: [], liveRef: liveRefForR2 }),
      "R1",
    );
    const withEmptyHistory = resolveLatestResultMeta(
      makeEntity({
        parts,
        history: [makeHistory(1, "R1", { evidence: [] })],
        liveRef: liveRefForR2,
      }),
      "R1",
    );
    const r2Meta = resolveLatestResultMeta(
      makeEntity({ parts, history: [], liveRef: liveRefForR2 }),
      "R2",
    );

    expect(withoutHistory.checksTotal).toBe(0);
    expect(withoutHistory.checksPassed).toBe(0);
    expect(withEmptyHistory.checksTotal).toBe(0);
    expect(r2Meta.checksTotal).toBe(1);
    expect(r2Meta.checksPassed).toBe(1);
  });

  it("displays only the selected part's run branch and never falls back to another part's run", () => {
    const parts = [makePart("R1", 1), makePart("R2", 2)];
    const r2Run = {
      id: 2,
      part: "R2",
      branch: "feat/part-r2",
      base: "",
      root: "",
    };
    const r1Run = {
      id: 1,
      part: "R1",
      branch: "feat/part-r1",
      base: "",
      root: "",
    };

    expect(
      resolveLatestResultMeta(makeEntity({ parts, runs: [r2Run] }), "R1")
        .branch,
    ).toBe("");
    expect(
      resolveLatestResultMeta(makeEntity({ parts, runs: [r2Run, r1Run] }), "R1")
        .branch,
    ).toBe("feat/part-r1");
  });

  it("preserves approved status of an accepted part while another part is pending review or merge", () => {
    const parts = [makePart("R1", 1), makePart("R2", 2)];
    const history = [
      makeHistory(1, "R1", { commitSha: SHA_A, decision: "approved" }),
      makeHistory(2, "R2", { commitSha: SHA_B }),
    ];

    const withOtherPending = resolveLatestResultMeta(
      makeEntity({
        parts,
        history,
        state: "review",
        isPending: true,
        liveRef: { partKey: "R2", requestId: 2 },
      }),
      "R1",
    );
    const withoutPending = resolveLatestResultMeta(
      makeEntity({
        parts,
        history,
        state: "review",
        isPending: false,
        liveRef: { partKey: "R2", requestId: 2 },
      }),
      "R1",
    );

    expect(withOtherPending.decision).toBe("approved");
    expect(withOtherPending.isAccepted).toBe(true);
    expect(withOtherPending.isInReview).toBe(false);
    expect(withOtherPending.isAccepted).toBe(withoutPending.isAccepted);
    expect(withOtherPending.isInReview).toBe(withoutPending.isInReview);

    const mergePendingEntity = makeEntity({
      parts,
      history,
      state: "review",
      isPending: true,
      liveRef: {
        partKey: "R2",
        requestId: 2,
        merge: {
          repo: "vernier",
          sha: SHA_B,
          source: "feat/part-r2",
          target: "develop",
        },
      } as StreamEntity["liveRef"],
    });
    const r1DuringR2Merge = resolveLatestResultMeta(mergePendingEntity, "R1");
    const r2DuringR2Merge = resolveLatestResultMeta(mergePendingEntity, "R2");
    expect(r1DuringR2Merge.isMergeDue).toBe(false);
    expect(r1DuringR2Merge.branch).toBe("");
    expect(r2DuringR2Merge.isMergeDue).toBe(true);
    expect(r2DuringR2Merge.branch).toBe("feat/part-r2");
  });
});

describe("Fail-closed unified check summaries and log matching", () => {
  it("keeps a failed check outcome visible in the summary and card even without evidence rows", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const { summary, badge } = runUnifiedSummary({
      outcomes: [makeOutcome("lint", false, 1, 950)],
    });

    expect(summary.unifiedRows).toHaveLength(1);
    expect(summary.unifiedRows[0]?.scenario).toBe("lint");
    expect(summary.unifiedRows[0]?.state).toBe("failed");
    expect(summary.failedChecksCount).toBe(1);
    expect(summary.totalChecks).toBe(1);
    expect(summary.hasExplicitFailure).toBe(true);
    expect(badge).toBe("1 error");

    const html = renderToStaticMarkup(
      React.createElement(ResultChecksCard, {
        checksOpen: true,
        onOpenChange: () => {},
        checkData: summary,
        guardPassed: null,
        screenshots: [],
        expectedTreeSha: TREE_SHA,
      }),
    );
    expect(html).toContain("lint");
    expect(html).toContain("exit 1");
    expect(html).toContain("1 error");
  });

  it("never reports 1/1 passed when exit code is non-zero or proof confirmation is incomplete", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const passedRow = makePassedEvidence("unit");

    const failed = runUnifiedSummary({
      evidence: [passedRow],
      outcomes: [makeOutcome("unit", false, 1, 50)],
    });
    expect(failed.summarized.complete).toBe(false);
    expect(failed.summary.passedChecks).toBe(0);
    expect(failed.summary.failedChecksCount).toBe(1);
    expect(failed.summary.hasExplicitFailure).toBe(true);
    expect(failed.summary.unifiedRows[0]?.state).toBe("failed");
    expect(failed.badge).not.toContain("1/1 passed");
    expect(failed.badge).toBe("1 error");

    const passed = runUnifiedSummary({
      evidence: [passedRow],
      outcomes: [makeOutcome("unit", true, 0, 50)],
    });
    expect(passed.summarized.complete).toBe(true);
    expect(passed.badge).toBe("1/1 passed");
  });

  it("preserves explicit failure when a FAIL log attaches to a missing required check", () => {
    const unitFailLog = makeLogArtifact(2, "evaluate FAIL: unit");
    const lintFailLog = makeLogArtifact(3, "evaluate FAIL: lint");

    const attached = runUnifiedSummary({
      requiredChecks: ["unit"],
      primaryLogs: [unitFailLog],
    }).summary;
    expect(attached.unifiedRows[0]?.artifact?.id).toBe(2);
    expect(attached.unifiedRows[0]?.state).toBe("failed");
    expect(attached.failedCheckLogs).toEqual([]);
    expect(attached.failedChecksCount).toBe(1);
    expect(attached.totalChecks).toBe(1);
    expect(attached.hasExplicitFailure).toBe(true);

    const separate = runUnifiedSummary({
      requiredChecks: ["unit"],
      primaryLogs: [lintFailLog],
    }).summary;
    expect(separate.unifiedRows[0]?.artifact).toBeUndefined();
    expect(separate.failedCheckLogs.map((l) => l.id)).toEqual([3]);
    expect(separate.hasExplicitFailure).toBe(true);
  });

  it("attaches the latest FAIL log to a failed check, never opens an old PASS log, and avoids double-counting repeated failures", () => {
    const failedEvidence: DeskScenarioEvidence = {
      scenario: "unit",
      status: "failed",
      required: true,
    };
    const oldPassLog = makeLogArtifact(1, "evaluate PASS: unit");
    const failLog = makeLogArtifact(2, "evaluate FAIL: unit");
    const newerFailLog = makeLogArtifact(3, "evaluate FAIL: unit");

    const withOldPassAndFail = runUnifiedSummary({
      evidence: [failedEvidence],
      primaryLogs: partitionAndOrderLogArtifacts([oldPassLog, failLog]).primary,
    }).summary;
    expect(withOldPassAndFail.unifiedRows[0]?.artifact?.id).toBe(2);
    expect(withOldPassAndFail.failedCheckLogs).toEqual([]);
    expect(withOldPassAndFail.extraLogs).toEqual([]);
    expect(withOldPassAndFail.failedChecksCount).toBe(1);
    expect(withOldPassAndFail.totalChecks).toBe(1);

    const withOnlyOldPass = runUnifiedSummary({
      evidence: [failedEvidence],
      primaryLogs: [oldPassLog],
    }).summary;
    expect(withOnlyOldPass.unifiedRows[0]?.artifact).toBeUndefined();
    expect(withOnlyOldPass.passedChecks).toBe(0);
    expect(withOnlyOldPass.failedChecksCount).toBe(1);

    const withRepeatedFailures = runUnifiedSummary({
      evidence: [failedEvidence],
      primaryLogs: partitionAndOrderLogArtifacts([failLog, newerFailLog])
        .primary,
    }).summary;
    expect(withRepeatedFailures.unifiedRows[0]?.artifact?.id).toBe(3);
    expect(withRepeatedFailures.failedCheckLogs).toEqual([]);
    expect(withRepeatedFailures.failedChecksCount).toBe(1);
    expect(withRepeatedFailures.totalChecks).toBe(1);
  });

  it("does not count a skipped optional check as an error while still failing explicit failures and skipped required checks", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const optionalSkipped: DeskScenarioEvidence = {
      scenario: "extra",
      required: false,
      status: "skipped",
    };
    const optionalFailed: DeskScenarioEvidence = {
      scenario: "extra",
      required: false,
      status: "failed",
    };
    const requiredSkipped: DeskScenarioEvidence = {
      scenario: "core",
      required: true,
      status: "skipped",
    };

    const onlyOptional = runUnifiedSummary({
      evidence: [optionalSkipped],
    }).summary;
    expect(onlyOptional.failedChecksCount).toBe(0);
    expect(onlyOptional.hasExplicitFailure).toBe(false);
    expect(onlyOptional.totalChecks).toBe(1);

    const passedAndOptional = runUnifiedSummary({
      evidence: [makePassedEvidence("unit"), optionalSkipped],
    }).summary;
    expect(passedAndOptional.passedChecks).toBe(1);
    expect(passedAndOptional.failedChecksCount).toBe(0);
    expect(passedAndOptional.hasExplicitFailure).toBe(false);

    const explicitOptionalFail = runUnifiedSummary({
      evidence: [optionalFailed],
    }).summary;
    expect(explicitOptionalFail.failedChecksCount).toBe(1);
    expect(explicitOptionalFail.hasExplicitFailure).toBe(true);

    const skippedRequired = runUnifiedSummary({
      evidence: [requiredSkipped],
    }).summary;
    expect(skippedRequired.failedChecksCount).toBe(1);
  });

  it("keeps log scope filtering consistent with staleness checks for short and full tree SHAs", () => {
    const passLog = makeLogArtifact(1, "evaluate PASS: unit", {
      tree_sha: TREE_SHA,
    });

    const shortExpected = TREE_SHA.slice(0, 8);
    const shortSelected = filterCheckLogsForScope([passLog], {
      expectedTreeSha: shortExpected,
    });
    for (const selected of shortSelected) {
      expect(isArtifactStale(selected, shortExpected)).toBe(false);
    }

    const fullSelected = filterCheckLogsForScope([passLog], {
      expectedTreeSha: TREE_SHA,
    });
    expect(fullSelected.map((item) => item.id)).toEqual([1]);
    expect(isArtifactStale(fullSelected[0], TREE_SHA)).toBe(false);
  });
});

describe("Property invariants for fail-closed check summaries", () => {
  it("never produces an all-passed summary when any outcome has non-zero exit code or failed status", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const scenarioArb = fc.constantFrom(
      "unit",
      "lint",
      "typecheck",
      "build",
      "e2e",
    );
    const nonZeroExitArb = fc.oneof(
      fc.integer({ min: -127, max: -1 }),
      fc.integer({ min: 1, max: 255 }),
    );

    fc.assert(
      fc.property(
        scenarioArb,
        scenarioArb,
        nonZeroExitArb,
        fc.boolean(),
        fc.boolean(),
        (
          evidenceScenario,
          outcomeScenario,
          exitCode,
          includeEvidence,
          claimPassedFlag,
        ) => {
          const { summary, badge } = runUnifiedSummary({
            evidence: includeEvidence
              ? [makePassedEvidence(evidenceScenario)]
              : [],
            outcomes: [makeOutcome(outcomeScenario, claimPassedFlag, exitCode)],
          });
          expect(summary.failedChecksCount).toBeGreaterThanOrEqual(1);
          expect(summary.hasExplicitFailure).toBe(true);
          expect(summary.totalChecks).toBeGreaterThanOrEqual(1);
          expect(badge).not.toBe(
            `${summary.totalChecks}/${summary.totalChecks} passed`,
          );
          expect(badge).toMatch(/error/i);
        },
      ),
      { numRuns: 100 },
    );
  });
});

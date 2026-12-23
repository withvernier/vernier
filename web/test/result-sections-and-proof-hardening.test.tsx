import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskCheckOutcome, DeskScenarioEvidence } from "@/api/desk/types";
import { resolveTaskReviewContexts } from "@/features/desk/sheets/entity-provenance-footer";
import {
  FailedCheckLogRow,
  ResultChecksCard,
  TestGuardCheckRow,
  UnifiedCheckRow,
} from "@/features/desk/sheets/result-checks-section";
import { ResultOverviewCard } from "@/features/desk/sheets/result-overview-section";
import {
  buildUnifiedCheckSummary,
  hasWorkResultContent,
  resolveLatestResultMeta,
} from "@/features/desk/sheets/result-summary-helpers";
import type { ReviewArtifact } from "@/features/desk/sheets/review-artifacts-model";
import { summarizeProof } from "@/features/task-timeline/review-proof";
import { getLocale, type Locale, setLocale } from "@/lib/i18n";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";

const CYRILLIC_RE = /[А-Яа-яЁё]/;
const COMMIT_SHA = "a".repeat(40);
const TREE_SHA = "b".repeat(40);
const EVIDENCE_DIGEST = "c".repeat(64);
const VALID_REPORT = `eval=passed dirty=false checks=1 commit=${COMMIT_SHA} tree=${TREE_SHA} evidence_sha256=${EVIDENCE_DIGEST}`;

let savedLocale: Locale;

beforeEach(() => {
  savedLocale = getLocale();
});

afterEach(() => {
  setLocale(savedLocale, { persist: false, notifyBridge: false });
});

function makeLogArtifact(
  overrides: Partial<ReviewArtifact> = {},
): ReviewArtifact {
  return {
    id: 101,
    request_id: 10,
    run_id: 50,
    task_key: "VRN-1031",
    part_key: "R3",
    tree_sha: TREE_SHA,
    kind: "command_log",
    provenance: "harness_captured",
    caption: "evaluate PASS: unit",
    group_key: "",
    variant: "",
    media_type: "text/plain",
    size_bytes: 512,
    blob_sha256: EVIDENCE_DIGEST,
    content_url: "/api/review-artifacts/101/content",
    created_at: "2026-12-23T10:00:00Z",
    ...overrides,
  };
}

function makeStreamEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "task-1031",
    code: "VRN-1031",
    number: 1031,
    title: "Result checks and review proof hardening",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "plan_review",
    closedStatus: null,
    unread: false,
    time: "12:00",
    author: "agent",
    summary: "",
    branch: "feat/vrn-1031-r3",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: false,
    ...overrides,
  };
}

describe("Result checks localization across English, Russian, and fallback locales", () => {
  it("renders harness provenance and test-guard status labels without Cyrillic leakage in English and German", () => {
    const harnessLog = makeLogArtifact({
      id: 1,
      provenance: "harness_captured",
      caption: "evaluate PASS: unit",
    });
    const failedHarnessLog = makeLogArtifact({
      id: 2,
      provenance: "harness_captured",
      caption: "evaluate FAIL: lint",
    });
    const outcome: DeskCheckOutcome = {
      source: "evaluate",
      check_key: "unit",
      passed: true,
      exit_code: 0,
      duration_ms: 420,
    };

    for (const locale of ["en", "de"] as const) {
      setLocale(locale, { persist: false, notifyBridge: false });
      const rowHtml = renderToStaticMarkup(
        React.createElement(UnifiedCheckRow, {
          scenario: "unit",
          state: "passed",
          outcome,
          artifact: harnessLog,
        }),
      );
      const failedRowHtml = renderToStaticMarkup(
        React.createElement(FailedCheckLogRow, {
          artifact: failedHarnessLog,
        }),
      );
      const guardPassHtml = renderToStaticMarkup(
        React.createElement(TestGuardCheckRow, { passed: true }),
      );
      const guardFailHtml = renderToStaticMarkup(
        React.createElement(TestGuardCheckRow, { passed: false }),
      );

      expect(rowHtml).toContain("Harness");
      expect(failedRowHtml).toContain("Harness");
      expect(guardPassHtml).toContain("0 findings");
      expect(guardFailHtml).toContain("findings detected");

      expect(rowHtml).not.toMatch(CYRILLIC_RE);
      expect(failedRowHtml).not.toMatch(CYRILLIC_RE);
      expect(guardPassHtml).not.toMatch(CYRILLIC_RE);
      expect(guardFailHtml).not.toMatch(CYRILLIC_RE);
    }

    setLocale("ru", { persist: false, notifyBridge: false });
    const rowRu = renderToStaticMarkup(
      React.createElement(UnifiedCheckRow, {
        scenario: "unit",
        state: "passed",
        outcome,
        artifact: harnessLog,
      }),
    );
    const failedRu = renderToStaticMarkup(
      React.createElement(FailedCheckLogRow, {
        artifact: failedHarnessLog,
      }),
    );
    const guardPassRu = renderToStaticMarkup(
      React.createElement(TestGuardCheckRow, { passed: true }),
    );
    const guardFailRu = renderToStaticMarkup(
      React.createElement(TestGuardCheckRow, { passed: false }),
    );

    expect(rowRu).toContain("Харнес");
    expect(failedRu).toContain("Харнес");
    expect(guardPassRu).toContain("0 замечаний");
    expect(guardFailRu).toContain("обнаружены замечания");
  });
});

describe("ResultChecksCard visibility with a single extra log and absent test-guard", () => {
  it("renders the checks section and displays the single log even when guardPassed is null", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const singleLog = makeLogArtifact({
      id: 21,
      caption: "evaluate PASS: unit",
    });
    const emptyProof = summarizeProof({
      evidence: [],
      expectedSha: COMMIT_SHA,
    });

    const withoutGuard = buildUnifiedCheckSummary({
      summarized: emptyProof,
      primaryLogs: [singleLog],
      effectiveOutcomes: [],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: null,
    });
    const withGuard = buildUnifiedCheckSummary({
      summarized: emptyProof,
      primaryLogs: [singleLog],
      effectiveOutcomes: [],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: true,
    });

    expect(withoutGuard.extraLogs).toHaveLength(1);
    expect(withoutGuard.totalChecks).toBe(0);
    expect(withGuard.extraLogs).toHaveLength(1);

    const htmlWithoutGuard = renderToStaticMarkup(
      React.createElement(ResultChecksCard, {
        checksOpen: true,
        onOpenChange: () => {},
        checkData: withoutGuard,
        guardPassed: null,
        screenshots: [],
        expectedTreeSha: TREE_SHA,
      }),
    );
    const htmlWithGuard = renderToStaticMarkup(
      React.createElement(ResultChecksCard, {
        checksOpen: true,
        onOpenChange: () => {},
        checkData: withGuard,
        guardPassed: true,
        screenshots: [],
        expectedTreeSha: TREE_SHA,
      }),
    );

    expect(htmlWithoutGuard).toContain('data-unified-checks-section="true"');
    expect(htmlWithoutGuard).toContain('data-artifact-card="21"');
    expect(htmlWithoutGuard).toContain(">unit<");
    expect(htmlWithGuard).toContain('data-unified-checks-section="true"');
    expect(htmlWithGuard).toContain('data-artifact-card="21"');

    const emptyData = buildUnifiedCheckSummary({
      summarized: emptyProof,
      primaryLogs: [],
      effectiveOutcomes: [],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: null,
    });
    const emptyHtml = renderToStaticMarkup(
      React.createElement(ResultChecksCard, {
        checksOpen: true,
        onOpenChange: () => {},
        checkData: emptyData,
        guardPassed: null,
        screenshots: [],
        expectedTreeSha: TREE_SHA,
      }),
    );
    expect(emptyHtml).toBe("");
  });
});

describe("Case-insensitive scenario matching in review proof summary", () => {
  it("matches required checks regardless of letter case without adding a duplicate missing row", () => {
    const evidence: DeskScenarioEvidence[] = [
      {
        scenario: "unit",
        status: "passed",
        required: false,
        sha: COMMIT_SHA,
        tree_sha: TREE_SHA,
        test: "bun test",
        report: VALID_REPORT,
      },
    ];
    const outcome: DeskCheckOutcome = {
      source: "evaluate",
      check_key: "unit",
      passed: true,
      exit_code: 0,
      duration_ms: 150,
    };

    const mixedCase = summarizeProof({
      evidence,
      expectedSha: COMMIT_SHA,
      requiredChecks: ["Unit"],
      outcomes: [outcome],
    });
    const exactCase = summarizeProof({
      evidence,
      expectedSha: COMMIT_SHA,
      requiredChecks: ["unit"],
      outcomes: [outcome],
    });

    expect(mixedCase.rows).toHaveLength(1);
    expect(mixedCase.passed).toBe(1);
    expect(mixedCase.complete).toBe(true);
    expect(mixedCase.rows[0]?.state).toBe("passed");
    expect(mixedCase.rows[0]?.required).toBe(true);
    expect(mixedCase.rows).toEqual(exactCase.rows);

    const unifiedMixed = buildUnifiedCheckSummary({
      summarized: mixedCase,
      primaryLogs: [],
      effectiveOutcomes: [outcome],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: null,
    });
    const unifiedExact = buildUnifiedCheckSummary({
      summarized: exactCase,
      primaryLogs: [],
      effectiveOutcomes: [outcome],
      commitSha: COMMIT_SHA,
      expectedTreeSha: TREE_SHA,
      guardPassed: null,
    });

    expect(unifiedMixed.unifiedRows).toHaveLength(1);
    expect(unifiedMixed.unifiedRows[0]?.outcome).toBe(outcome);
    expect(unifiedMixed.unifiedRows).toEqual(unifiedExact.unifiedRows);

    const missingDedup = summarizeProof({
      evidence: [],
      expectedSha: COMMIT_SHA,
      requiredChecks: ["Unit", " unit ", "UNIT"],
    });
    expect(missingDedup.rows).toHaveLength(1);
    expect(missingDedup.rows[0]?.state).toBe("missing");
  });
});

describe("Fail-closed plan review context when history is absent", () => {
  it("excludes plan-only requests without history from review contexts and work result visibility", () => {
    const planWithoutHistory = makeStreamEntity({
      state: "plan_review",
      part: "plan",
      parts: [
        {
          key: "plan",
          text: "Implementation plan",
          state: "review",
          paths: [],
          requiredChecks: [],
          requestId: 1,
        },
      ],
      liveRef: {
        taskId: "task-1031",
        partKey: "plan",
        requestId: 1,
      },
      history: [],
    });

    const planWithHistory = makeStreamEntity({
      ...planWithoutHistory,
      history: [
        {
          id: 1,
          key: "plan",
          decision: "approve",
          at: "12:00",
          reason: "Plan approved",
        },
      ],
    });

    const ctxWithoutHistory = resolveTaskReviewContexts(planWithoutHistory);
    const ctxWithHistory = resolveTaskReviewContexts(planWithHistory);

    expect(ctxWithoutHistory.requestIds).toEqual([]);
    expect(ctxWithoutHistory.expectedTreeSha).toBeUndefined();
    expect(ctxWithoutHistory.expectedTreeShaByRequest).toEqual({});
    expect(ctxWithoutHistory.expectedTreeShaByPart).toEqual({});
    expect(ctxWithoutHistory).toEqual(ctxWithHistory);

    expect(hasWorkResultContent(planWithoutHistory)).toBe(false);
    expect(hasWorkResultContent(planWithHistory)).toBe(false);

    const metaWithoutHistory = resolveLatestResultMeta(planWithoutHistory);
    expect(metaWithoutHistory.latestPart).toBeUndefined();
    expect(metaWithoutHistory.latestReview).toBeUndefined();
    expect(metaWithoutHistory.rawSummary).toBe("");

    const planLiveRefWithoutPartKey = makeStreamEntity({
      state: "open",
      parts: [
        {
          key: "plan",
          text: "Plan draft",
          state: "review",
          paths: [],
          requiredChecks: [],
          requestId: 1,
        },
      ],
      liveRef: {
        taskId: "task-1031",
        requestId: 1,
      },
      history: [],
    });
    expect(
      resolveTaskReviewContexts(planLiveRefWithoutPartKey).requestIds,
    ).toEqual([]);
    expect(hasWorkResultContent(planLiveRefWithoutPartKey)).toBe(false);

    const realPartWithoutHistory = makeStreamEntity({
      state: "review",
      part: "R1",
      parts: [
        {
          key: "R1",
          text: "Implementation part",
          state: "review",
          paths: [],
          requiredChecks: [],
          requestId: 2,
        },
      ],
      liveRef: {
        taskId: "task-1031",
        partKey: "R1",
        requestId: 2,
      },
      history: [],
    });
    expect(
      resolveTaskReviewContexts(realPartWithoutHistory).requestIds,
    ).toEqual([2]);
    expect(hasWorkResultContent(realPartWithoutHistory)).toBe(true);
  });
});

describe("Merge conflict consistency between entity status and ResultOverviewCard", () => {
  it("shows merge blocked in ResultOverviewCard whenever conflicts are present even without explicit canMerge=false", () => {
    setLocale("en", { persist: false, notifyBridge: false });

    const baseMergeEntity = makeStreamEntity({
      kind: "merge",
      level: "L4",
      isPending: true,
      state: "merge_ready",
      part: "R3",
      parts: [
        {
          key: "R3",
          text: "Hardening",
          body: "Implemented checks hardening",
          state: "approved",
          paths: ["x.go"],
          requiredChecks: [],
          requestId: 50,
        },
      ],
      liveRef: {
        taskId: "task-1031",
        partKey: "R3",
        requestId: 50,
        merge: {
          repo: "vernier",
          target: "develop",
          source: "feat/vrn-1031-r3",
          sha: COMMIT_SHA,
          mergeMode: "fast_forward",
          commits: [COMMIT_SHA],
          tasks: ["VRN-1031"],
          conflicts: ["x.go"],
        },
      },
    });

    const explicitCanMergeFalseEntity = makeStreamEntity({
      ...baseMergeEntity,
      liveRef: {
        ...baseMergeEntity.liveRef,
        merge: {
          ...baseMergeEntity.liveRef!.merge!,
          canMerge: false,
        },
      },
    });

    const cleanMergeEntity = makeStreamEntity({
      ...baseMergeEntity,
      liveRef: {
        ...baseMergeEntity.liveRef,
        merge: {
          ...baseMergeEntity.liveRef!.merge!,
          conflicts: [],
          canMerge: true,
        },
      },
    });

    const statusMeta = entityStateMeta(baseMergeEntity);
    expect(statusMeta.variant).toBe("danger");
    expect(statusMeta.label).toContain("blocked");

    const conflictsOverviewHtml = renderToStaticMarkup(
      React.createElement(ResultOverviewCard, {
        entity: baseMergeEntity,
        meta: resolveLatestResultMeta(baseMergeEntity),
        diffFilesCount: 1,
        hasA4Failure: false,
        activeCollisionsCount: 0,
        onOpenDiffSheet: () => {},
      }),
    );
    const explicitBlockedOverviewHtml = renderToStaticMarkup(
      React.createElement(ResultOverviewCard, {
        entity: explicitCanMergeFalseEntity,
        meta: resolveLatestResultMeta(explicitCanMergeFalseEntity),
        diffFilesCount: 1,
        hasA4Failure: false,
        activeCollisionsCount: 0,
        onOpenDiffSheet: () => {},
      }),
    );
    const cleanOverviewHtml = renderToStaticMarkup(
      React.createElement(ResultOverviewCard, {
        entity: cleanMergeEntity,
        meta: resolveLatestResultMeta(cleanMergeEntity),
        diffFilesCount: 1,
        hasA4Failure: false,
        activeCollisionsCount: 0,
        onOpenDiffSheet: () => {},
      }),
    );

    expect(conflictsOverviewHtml).toContain('data-merge-blocked="true"');
    expect(conflictsOverviewHtml).toContain("Merge · blocked");
    expect(conflictsOverviewHtml).toContain('data-conflict-paths="1"');
    expect(conflictsOverviewHtml).toContain("x.go");
    expect(conflictsOverviewHtml).not.toContain("fast-forward");
    expect(conflictsOverviewHtml).not.toContain("0 collisions");
    expect(conflictsOverviewHtml).not.toMatch(CYRILLIC_RE);

    expect(explicitBlockedOverviewHtml).toContain('data-merge-blocked="true"');
    expect(explicitBlockedOverviewHtml).not.toContain("0 collisions");

    expect(cleanOverviewHtml).not.toContain('data-merge-blocked="true"');
    expect(cleanOverviewHtml).toContain("fast-forward into develop");
    expect(cleanOverviewHtml).toContain("0 collisions");
  });
});

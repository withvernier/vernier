import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { filterCheckLogsForScope } from "@/features/desk/sheets/result-check-matching";
import { buildUnifiedCheckSummary } from "@/features/desk/sheets/result-summary-helpers";
import {
  buildPanelSummary,
  classifyLogLine,
  findBeforeAfterPair,
  formatArtifactCaption,
  normalizeTerminalLogLines,
  partitionAndOrderLogArtifacts,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-model";
import {
  type CommitFactSheet,
  extractEntityFactSheet,
  extractFactSheetDiffSets,
  RunPassportStrip,
  summarizeFactSheet,
} from "@/features/desk/sheets/run-passport-strip";
import { summarizeProof } from "@/features/task-timeline/review-proof";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

const INITIAL_LOCALE = getLocale();
const COMMIT_A = "a".repeat(40);
const COMMIT_B = "b".repeat(40);
const TREE_C = "c".repeat(40);
const DIGEST_D = "d".repeat(64);
const ESC = String.fromCharCode(0x1b);

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeArtifact(
  id: number,
  caption: string,
  overrides: Partial<ReviewArtifact> = {},
): ReviewArtifact {
  return {
    id,
    request_id: 71,
    run_id: 3,
    task_key: "VRN-1031",
    part_key: "R1",
    tree_sha: TREE_C,
    kind: "command_log",
    provenance: "harness_captured",
    caption,
    group_key: "compile",
    variant: "",
    media_type: "text/plain",
    size_bytes: 128,
    blob_sha256: DIGEST_D,
    content_url: `/api/review-artifacts/${id}/content`,
    created_at: `2026-02-01T10:00:0${id}Z`,
    ...overrides,
  };
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-1031",
    code: "VRN-1031",
    number: 1031,
    title: "Review artifacts and run passport hardening",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "result_review",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "",
    branch: "feat/vrn-1031-r2",
    parentTaskId: null,
    part: "R1",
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
    hasDiff: true,
    ...overrides,
  };
}

describe("review-artifacts-model log partitioning, pairing, tree summary, and ANSI handling", () => {
  it("keeps current request failure log in primary even when a later request passes on the same tree and part", () => {
    const req1Fail = makeArtifact(1, "evaluate FAIL: unit", {
      request_id: 71,
      part_key: "R1",
      tree_sha: TREE_C,
    });
    const req2PassSameTree = makeArtifact(2, "evaluate PASS: unit", {
      request_id: 72,
      part_key: "R1",
      tree_sha: TREE_C,
    });
    const req1PassLater = makeArtifact(3, "evaluate PASS: unit", {
      request_id: 71,
      part_key: "R1",
      tree_sha: TREE_C,
    });

    const crossRequest = partitionAndOrderLogArtifacts(
      [req1Fail, req2PassSameTree],
      TREE_C,
      { 71: TREE_C, 72: TREE_C },
      { R1: TREE_C },
    );
    expect(crossRequest.superseded).toEqual([]);
    expect(
      filterCheckLogsForScope(crossRequest.primary, { requestId: 71 }).map(
        (item) => item.id,
      ),
    ).toEqual([1]);

    const summarized = summarizeProof({
      expectedSha: COMMIT_A,
      evidence: [{ scenario: "unit", required: true, status: "failed" }],
      outcomes: [],
      partKey: "R1",
      requestId: 71,
    });
    const unified = buildUnifiedCheckSummary({
      summarized,
      effectiveOutcomes: [],
      primaryLogs: crossRequest.primary,
      guardPassed: null,
      expectedTreeSha: TREE_C,
      commitSha: COMMIT_A,
      requestId: 71,
      partKey: "R1",
    });
    expect(unified.unifiedRows[0]?.artifact?.id).toBe(1);

    const sameRequest = partitionAndOrderLogArtifacts(
      [req1Fail, req1PassLater],
      TREE_C,
    );
    expect(sameRequest.superseded.map((item) => item.id)).toEqual([1]);
    expect(sameRequest.primary.map((item) => item.id)).toEqual([3]);
  });

  it("selects before/after screenshot pair strictly within the target screenshot part and request", () => {
    const r1Before = makeArtifact(1, "page", {
      kind: "screenshot",
      group_key: "desktop-card",
      variant: "before",
      part_key: "R1",
      request_id: 71,
    });
    const r1After = makeArtifact(2, "page", {
      kind: "screenshot",
      group_key: "desktop-card",
      variant: "after",
      part_key: "R1",
      request_id: 71,
    });
    const r2Before = makeArtifact(3, "page", {
      kind: "screenshot",
      group_key: "desktop-card",
      variant: "before",
      part_key: "R2",
      request_id: 72,
    });
    const r2After = makeArtifact(4, "page", {
      kind: "screenshot",
      group_key: "desktop-card",
      variant: "after",
      part_key: "R2",
      request_id: 72,
    });

    const allShots = [r1Before, r1After, r2Before, r2After];
    const r2Pair = findBeforeAfterPair(r2After, allShots);
    expect(r2Pair?.before.id).toBe(3);
    expect(r2Pair?.after.id).toBe(4);

    const r1Pair = findBeforeAfterPair(r1Before, allShots);
    expect(r1Pair?.before.id).toBe(1);
    expect(r1Pair?.after.id).toBe(2);

    expect(
      findBeforeAfterPair(r2After, [r1Before, r1After, r2After]),
    ).toBeNull();
  });

  it("counts distinct full tree_sha values even when their 8-character prefixes collide", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const treePrefixA = `11111111${COMMIT_A.slice(8)}`;
    const treePrefixB = `11111111${COMMIT_B.slice(8)}`;

    const threeWithCollision = buildPanelSummary([
      makeArtifact(1, "evaluate PASS: a", { tree_sha: treePrefixA }),
      makeArtifact(2, "evaluate PASS: b", { tree_sha: treePrefixB }),
      makeArtifact(3, "evaluate PASS: c", { tree_sha: TREE_C }),
    ]);
    expect(threeWithCollision.headerMeta).toContain("3 tree");

    const twoWithCollision = buildPanelSummary([
      makeArtifact(1, "evaluate PASS: a", { tree_sha: treePrefixA }),
      makeArtifact(2, "evaluate PASS: b", { tree_sha: treePrefixB }),
    ]);
    expect(twoWithCollision.headerMeta).toContain("tree:11111111a, 11111111b");
  });

  it("does not classify zero-failure summaries as errors in log lines or artifact captions", () => {
    expect(classifyLogLine("10 passed, 0 failed")).toBe("pass");
    expect(classifyLogLine("8 passed, 0 failed")).toBe("pass");
    expect(classifyLogLine("10 passed")).toBe("pass");
    expect(classifyLogLine("0 failed, 0 errors")).toBe("normal");
    expect(classifyLogLine("10 passed, 1 failed")).toBe("error");
    expect(classifyLogLine("10 passed, 10 failed")).toBe("error");
    expect(classifyLogLine("FAIL: 0 failed")).toBe("error");

    expect(formatArtifactCaption("0 failed").verdict).toBe("neutral");
    expect(formatArtifactCaption("10 passed, 0 failed").verdict).toBe(
      "neutral",
    );
    expect(formatArtifactCaption("1 failed").verdict).toBe("fail");
    expect(formatArtifactCaption("10 failed").verdict).toBe("fail");

    const zeroSummary = buildUnifiedCheckSummary({
      summarized: summarizeProof({ expectedSha: COMMIT_A, evidence: [] }),
      effectiveOutcomes: [],
      primaryLogs: [makeArtifact(1, "0 failed")],
      guardPassed: null,
      expectedTreeSha: TREE_C,
      commitSha: COMMIT_A,
    });
    expect(zeroSummary.failedChecksCount).toBe(0);
    expect(zeroSummary.hasExplicitFailure).toBe(false);

    const oneSummary = buildUnifiedCheckSummary({
      summarized: summarizeProof({ expectedSha: COMMIT_A, evidence: [] }),
      effectiveOutcomes: [],
      primaryLogs: [makeArtifact(2, "1 failed")],
      guardPassed: null,
      expectedTreeSha: TREE_C,
      commitSha: COMMIT_A,
    });
    expect(oneSummary.failedChecksCount).toBe(1);
    expect(oneSummary.hasExplicitFailure).toBe(true);
  });

  it("strips colon-delimited and semicolon-delimited ANSI CSI color escape sequences", () => {
    expect(
      normalizeTerminalLogLines(`${ESC}[38:2:1:2:3mPASS${ESC}[0m`),
    ).toEqual(["PASS"]);
    expect(
      normalizeTerminalLogLines(`${ESC}[38;2;1;2;3mPASS${ESC}[0m`),
    ).toEqual(["PASS"]);
    expect(
      normalizeTerminalLogLines(`${ESC}[4:3;58:2::255:0:0mwarn${ESC}[0m`),
    ).toEqual(["warn"]);
  });
});

describe("run-passport-strip fact sheet matching, manifest coverage, and wildcard patterns", () => {
  it("rejects a fact sheet whose head_sha differs from the requested commitSha even when outer commitSha is omitted", () => {
    const mismatchHistory = makeEntity({
      history: [
        {
          id: 1,
          key: "R1",
          decision: "",
          at: "12:00",
          reason: "",
          fact_sheet: { head_sha: COMMIT_B } as CommitFactSheet,
        } as unknown as StreamEntity["history"][number],
      ],
    });

    expect(
      extractEntityFactSheet(mismatchHistory, {
        partKey: "R1",
        requestId: 1,
        commitSha: COMMIT_A,
      }),
    ).toBeNull();

    const contradictoryHistory = makeEntity({
      history: [
        {
          id: 1,
          key: "R1",
          decision: "",
          at: "12:00",
          reason: "",
          commitSha: COMMIT_A,
          fact_sheet: { head_sha: COMMIT_B } as CommitFactSheet,
        } as unknown as StreamEntity["history"][number],
      ],
    });
    expect(
      extractEntityFactSheet(contradictoryHistory, {
        partKey: "R1",
        requestId: 1,
        commitSha: COMMIT_A,
      }),
    ).toBeNull();

    const matchingByHeadSha = makeEntity({
      history: [
        {
          id: 1,
          key: "R1",
          decision: "",
          at: "12:00",
          reason: "",
          fact_sheet: { head_sha: COMMIT_A } as CommitFactSheet,
        } as unknown as StreamEntity["history"][number],
      ],
    });
    expect(
      extractEntityFactSheet(matchingByHeadSha, {
        partKey: "R1",
        requestId: 1,
        commitSha: COMMIT_A,
      })?.head_sha,
    ).toBe(COMMIT_A);
  });

  it("reports unevaluated manifest changes such as go.mod instead of rendering Facts clean", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const manifestSheet: CommitFactSheet = {
      impact_eval: { manifest_changes_unevaluated: ["go.mod"] },
    };
    const emptyManifestSheet: CommitFactSheet = {
      impact_eval: { manifest_changes_unevaluated: [] },
    };

    const digest = summarizeFactSheet(manifestSheet);
    expect(digest.hasAnyFinding).toBe(true);
    expect(digest.unevaluatedCount).toBe(1);
    expect(digest.impactTotalCount).toBe(1);
    expect(digest.unevaluatedPackages).toContain("go.mod");

    const diffSets = extractFactSheetDiffSets(manifestSheet, ["go.mod"]);
    expect([...diffSets.unevaluatedFiles]).toEqual(["go.mod"]);

    const htmlWithManifest = renderToStaticMarkup(
      React.createElement(RunPassportStrip, { factSheet: manifestSheet }),
    );
    expect(htmlWithManifest).toContain('data-passport-a0="partial"');
    expect(htmlWithManifest).toContain("go.mod");
    expect(htmlWithManifest).not.toContain("Facts clean");
    expect(htmlWithManifest).not.toContain('data-passport-clean="true"');

    const htmlEmpty = renderToStaticMarkup(
      React.createElement(RunPassportStrip, { factSheet: emptyManifestSheet }),
    );
    expect(htmlEmpty).toContain('data-passport-clean="true"');
    expect(htmlEmpty).toContain("Facts clean");
  });

  it("matches all diff files when unevaluated_packages contains the recursive ./... pattern", () => {
    const diffPaths = ["main.go", "pkg/a.go", "pkg/sub/b.go"];

    const recursiveAll = extractFactSheetDiffSets(
      { impact_eval: { unevaluated_packages: ["./..."] } },
      diffPaths,
    );
    expect([...recursiveAll.unevaluatedFiles].sort()).toEqual([
      "main.go",
      "pkg/a.go",
      "pkg/sub/b.go",
    ]);

    const recursivePkg = extractFactSheetDiffSets(
      { impact_eval: { unevaluated_packages: ["pkg/..."] } },
      diffPaths,
    );
    expect([...recursivePkg.unevaluatedFiles].sort()).toEqual([
      "pkg/a.go",
      "pkg/sub/b.go",
    ]);
  });
});

import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { computeDiffFilterCounts, filterOrderedDiffFiles } from "./diff-filter-bar";
import { orderDiffFiles } from "./diff-flow-order";
import { DiffSheet } from "./diff-sheet";
import { WorkResultSummaryCard } from "./entity-result-card";
import {
  type CommitFactSheet,
  extractEntityFactSheet,
  extractFactSheetDiffSets,
  parseCommitFactSheet,
  RunPassportStrip,
  summarizeFactSheet,
} from "./run-passport-strip";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeResultEntity(): StreamEntity {
  return {
    id: "VRN-914",
    code: "VRN-914",
    number: 914,
    title: "Agent-First UI",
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
    summary: "Implemented RunPassportStrip",
    branch: "feat/vrn-914-r1",
    parentTaskId: null,
    part: "R1",
    paths: ["internal/desk/service.go", "internal/auth/policy.go"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      {
        key: "R1",
        text: "Part R1",
        body: "Completed R1 with tests.",
        state: "review",
        paths: ["internal/desk/service.go", "internal/auth/policy.go"],
        requiredChecks: [],
        requestId: 501,
        testGuardPassed: true,
      },
    ],
    runs: [],
    inputChecks: [],
    history: [
      {
        id: 501,
        key: "R1",
        decision: "",
        at: "12:00",
        reason: "rev1",
        baseSha: "1111111",
        commitSha: "2222222",
        guardPassed: true,
        checkOutcomes: [
          { source: "eval", check_key: "unit", passed: true, exit_code: 0, duration_ms: 420 },
        ],
      },
    ],
    letters: [],
    timeline: [],
    markdownBody: "Completed R1.",
    hasConversation: false,
    hasDiff: true,
  };
}

const CLEAN_FACT_SHEET: CommitFactSheet = {
  base_sha: "1111111",
  head_sha: "2222222",
  summary: {
    files_changed: 2,
    unwired_exports: 0,
    unwired_routes: 0,
    unwired_sql: 0,
    unevaluated_packages: 0,
    side_effect_hits: 0,
    claim_mismatches: 0,
  },
  impact_eval: {
    changed_packages: ["internal/desk", "internal/auth"],
    evaluated_packages: ["internal/desk", "internal/auth"],
    unevaluated_changed_packages: [],
    unevaluated_downstream_packages: [],
  },
  surface: { total_changes: 1, has_breaking: false },
};

const FINDINGS_FACT_SHEET: CommitFactSheet = {
  base_sha: "1111111",
  head_sha: "2222222",
  incomplete: true,
  incomplete_reason: "timeout reached",
  summary: {
    files_changed: 3,
    unwired_exports: 1,
    unwired_routes: 1,
    unwired_sql: 1,
    unevaluated_packages: 1,
    side_effect_hits: 2,
    claim_mismatches: 1,
  },
  unwired_exports: [
    { file: "internal/desk/service.go", symbol: "UnusedFn", status: "unwired" },
    { file: "internal/desk/helper.go", symbol: "TestOnlyFn", status: "test_only" },
  ],
  unwired_routes: [{ file: "internal/api/routes.go", method: "POST", path: "/api/orphan" }],
  unwired_sql: [{ file: "internal/db/queries.sql", kind: "sqlc_query", name: "OrphanQuery" }],
  impact_eval: {
    changed_packages: ["internal/desk", "internal/auth"],
    evaluated_packages: ["internal/desk"],
    unevaluated_changed_packages: ["internal/auth"],
  },
  surface: {
    total_changes: 2,
    has_breaking: true,
    changes: [{ file: "internal/auth/policy.go", symbol: "Verify", change: "removed" }],
  },
  side_effects: [
    { category: "exec", file: "internal/desk/service.go", line: 12, pattern: "exec.Command" },
    { category: "net", file: "internal/desk/service.go", line: 24, pattern: "http.Get" },
  ],
  claims: [
    {
      kind: "api_unchanged_contradicted",
      claim: "no breaking changes",
      detail: "removed Verify in internal/auth/policy.go",
    },
  ],
};

describe("RunPassportStrip and CommitFactSheet helpers", () => {
  it("renders nothing (null) when factSheet is absent", () => {
    expect(renderToStaticMarkup(<RunPassportStrip factSheet={null} />)).toBe("");
    expect(renderToStaticMarkup(<RunPassportStrip factSheet={undefined} />)).toBe("");
    expect(parseCommitFactSheet(null)).toBeNull();
    expect(parseCommitFactSheet({})).toBeNull();
    expect(parseCommitFactSheet("not-json")).toBeNull();
  });

  it("renders clean A0 coverage and hides zero warning pills (Quiet Precision)", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      <RunPassportStrip
        factSheet={CLEAN_FACT_SHEET}
        testGuardPassed={true}
        checkOutcomes={[
          { source: "eval", check_key: "unit", passed: true, exit_code: 0, duration_ms: 120 },
        ]}
      />,
    );
    expect(html).toContain('data-run-passport-strip="true"');
    expect(html).toContain('data-passport-a0="covered"');
    expect(html).toContain("A0: 2/2");
    expect(html).toContain('data-passport-test-guard="pass"');
    expect(html).toContain('data-passport-checks="1/1"');
    expect(html).not.toContain("data-passport-unwired");
    expect(html).not.toContain("data-passport-claims");
    expect(html).not.toContain("data-passport-breaking");
    expect(html).not.toContain("data-passport-side-effects");
    expect(html).not.toContain("data-passport-incomplete");
  });

  it("renders non-zero unwired, partial A0, claims, breaking API, side effects, and failed test-guard", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const digest = summarizeFactSheet(FINDINGS_FACT_SHEET);
    expect(digest.evaluatedCount).toBe(1);
    expect(digest.impactTotalCount).toBe(2);
    expect(digest.unevaluatedCount).toBe(1);
    expect(digest.unwiredTotal).toBe(3); // excludes test_only export
    expect(digest.claimsCount).toBe(1);
    expect(digest.sideEffectsCount).toBe(2);
    expect(digest.hasBreaking).toBe(true);

    const html = renderToStaticMarkup(
      <RunPassportStrip
        factSheet={FINDINGS_FACT_SHEET}
        testGuardPassed={false}
        checkOutcomes={[
          { source: "eval", check_key: "unit", passed: false, exit_code: 1, duration_ms: 90 },
        ]}
      />,
    );
    expect(html).toContain('data-passport-a0="partial"');
    expect(html).toContain("A0: 1/2 (без A0: 1)");
    expect(html).toContain('data-passport-test-guard="fail"');
    expect(html).toContain('data-passport-unwired="3"');
    expect(html).toContain('data-passport-claims="1"');
    expect(html).toContain('data-passport-breaking="true"');
    expect(html).toContain('data-passport-side-effects="2"');
    expect(html).toContain('data-passport-incomplete="true"');
  });

  it("supports impact_vs_eval and claim_mismatches compatibility aliases and computes diff filter sets", () => {
    const aliasSheet: CommitFactSheet = {
      impact_vs_eval: {
        changed_packages: ["web/src/features/desk", "web/src/lib"],
        unevaluated_packages: ["web/src/lib"],
      },
      unwired_exports: [{ file: "web/src/features/desk/new.ts", symbol: "Foo" }],
      claim_mismatches: [
        { kind: "nonexistent_path_claim", claim: "web/src/lib/util.ts", detail: "mentioned" },
      ],
    };
    const sets = extractFactSheetDiffSets(aliasSheet, [
      "web/src/features/desk/new.ts",
      "web/src/lib/util.ts",
      "web/src/other/file.ts",
    ]);
    expect(Array.from(sets.unwiredFiles)).toEqual(["web/src/features/desk/new.ts"]);
    expect(Array.from(sets.unevaluatedFiles)).toEqual(["web/src/lib/util.ts"]);
    expect(Array.from(sets.claimFiles)).toEqual(["web/src/lib/util.ts"]);
    expect(sets.claimMismatchCount).toBe(1);

    const mockFiles: MockDiffFile[] = [
      "web/src/features/desk/new.ts",
      "web/src/lib/util.ts",
      "web/src/other/file.ts",
    ].map((filePath) => ({ filePath, additions: 2, deletions: 0, tag: "modified", lines: [] }));
    const ordered = orderDiffFiles(mockFiles, "flow");
    const filterCtx = {
      outOfPlanSet: new Set<string>(),
      highRiskOutOfPlanSet: new Set<string>(),
      mutantFileSet: new Set<string>(),
      unwiredFileSet: sets.unwiredFiles,
      unevaluatedFileSet: sets.unevaluatedFiles,
      claimFileSet: sets.claimFiles,
      claimMismatchCount: sets.claimMismatchCount,
    };
    const counts = computeDiffFilterCounts(ordered, filterCtx);
    expect(counts.unwired).toBe(1);
    expect(counts.unevaluated).toBe(1);
    expect(counts.claims).toBe(1);
    expect(filterOrderedDiffFiles(ordered, "unwired", filterCtx).map((i) => i.path)).toEqual([
      "web/src/features/desk/new.ts",
    ]);
    expect(filterOrderedDiffFiles(ordered, "unevaluated", filterCtx).map((i) => i.path)).toEqual([
      "web/src/lib/util.ts",
    ]);
    expect(filterOrderedDiffFiles(ordered, "claims", filterCtx).map((i) => i.path)).toEqual([
      "web/src/lib/util.ts",
    ]);
  });

  it("extracts fact_sheet from rawTask history/parts and renders inside WorkResultSummaryCard", () => {
    const entity = makeResultEntity();
    const fromHistory = extractEntityFactSheet(entity, {
      rawTask: {
        history: [{ id: 501, key: "R1", fact_sheet: FINDINGS_FACT_SHEET }],
        parts: [{ key: "R1", request: 501, fact_sheet: CLEAN_FACT_SHEET }],
      },
      requestId: 501,
    });
    expect(fromHistory).toEqual(FINDINGS_FACT_SHEET);

    const fromPart = extractEntityFactSheet(entity, {
      rawTask: {
        history: [{ id: 501, key: "R1" }],
        parts: [{ key: "R1", request: 501, fact_sheet: CLEAN_FACT_SHEET }],
      },
      requestId: 501,
    });
    expect(fromPart).toEqual(CLEAN_FACT_SHEET);

    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    client.setQueryData(getGetTaskDetailQueryKey("VRN-914"), {
      task: {
        id: "VRN-914",
        number: 914,
        parts: [{ key: "R1", request: 501, fact_sheet: CLEAN_FACT_SHEET }],
        history: [{ id: 501, key: "R1", fact_sheet: CLEAN_FACT_SHEET }],
      },
    });
    const htmlWithSheet = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <WorkResultSummaryCard
          entity={entity}
          diffOpen={false}
          onOpenDiffSheet={() => {}}
        />
      </QueryClientProvider>,
    );
    expect(htmlWithSheet).toContain('data-work-result-card="VRN-914"');
    expect(htmlWithSheet).toContain('data-run-passport-strip="true"');
    expect(htmlWithSheet).toContain('data-passport-a0="covered"');

    client.setQueryData(getGetTaskDetailQueryKey("VRN-914"), {
      task: { id: "VRN-914", number: 914, parts: [], history: [] },
    });
    const htmlWithoutSheet = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <WorkResultSummaryCard
          entity={entity}
          diffOpen={false}
          onOpenDiffSheet={() => {}}
        />
      </QueryClientProvider>,
    );
    expect(htmlWithoutSheet).not.toContain("data-run-passport-strip");
    client.clear();
  });

  it("renders Fact Pill and conditional filter chips in DiffSheet from task detail fact_sheet", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeResultEntity();
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    client.setQueryData(getGetTaskDetailQueryKey("VRN-914"), {
      task: {
        id: "VRN-914",
        number: 914,
        history: [
          {
            id: 501,
            key: "R1",
            at: "2026-12-21T12:00:00Z",
            decision: "",
            reason: "rev1",
            checkout: { base: "1111111", branch: "feat/vrn-914-r1", run: 1210 },
            commits: { default: "2222222" },
            fact_sheet: FINDINGS_FACT_SHEET,
          },
        ],
        parts: [{ key: "R1", text: "Part R1", request: 501, paths: ["internal/desk/service.go", "internal/auth/policy.go"], fact_sheet: FINDINGS_FACT_SHEET }],
      },
    });
    client.setQueryData(getGetGitDiffQueryKey({ repo: "default", base: "1111111", head: "2222222" }), {
      files: [
        { path: "internal/desk/service.go", status: "modified", additions: 2, deletions: 0, patch: "@@ -1,1 +1,2 @@\n+func UnusedFn() {}" },
        { path: "internal/auth/policy.go", status: "modified", additions: 1, deletions: 1, patch: "@@ -1,1 +1,1 @@\n-func Verify() {}" },
      ],
    });
    const html = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <DiffSheet
          entity={entity}
          isLive
          remarks={[]}
          onAddCodeRemark={() => {}}
          onDeleteRemark={() => {}}
          onOpenSpecSheet={() => {}}
          onCloseSheet={() => {}}
        />
      </QueryClientProvider>,
    );
    expect(html).toContain('data-diff-fact-pill="true"');
    expect(html).toContain('data-diff-filter="unwired"');
    expect(html).toContain('data-diff-filter="unevaluated"');
    expect(html).toContain('data-diff-filter="claims"');
    client.clear();
  });
});

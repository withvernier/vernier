import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { JSDOM } from "jsdom";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import type { MockDiffFile } from "@/data/mock-desk-types";
import type { DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../../test/with-window";
import { computeDiffFilterCounts, filterOrderedDiffFiles } from "./diff-filter-bar";
import { orderDiffFiles } from "./diff-flow-order";
import { DiffSheet } from "./diff-sheet";
import { resolveLatestResultMeta, WorkResultSummaryCard } from "./entity-result-card";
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
    expect(html).toContain("Checks: 2/2");
    expect(html).toContain('title="A0 · Evaluated packages: 2/2"');
    expect(html).not.toContain('data-passport-test-guard="pass"');
    expect(html).toContain('title="test-guard: ok"');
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
    expect(html).toContain("Проверки: 1/2 (не проверено: 1)");
    expect(html).toContain('title="Пакеты без A0: internal/auth"');
    expect(html).toContain('data-passport-test-guard="fail"');
    expect(html).toContain("Контроль тестов");
    expect(html).toContain('title="test-guard: сбой"');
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

function makeReverseMultiPartEntity(): StreamEntity {
  const r1Paths = ["a.go", "b.go", "c.go", "d.go", "e.go", "f.go"].map((f) => `internal/api/${f}`);
  const r2Paths = ["a.tsx", "b.tsx", "c.tsx", "d.tsx"].map((f) => `web/src/${f}`);
  return {
    ...makeResultEntity(),
    id: "VRN-959", code: "VRN-959", number: 959, title: "Multi-part reverse submission order",
    branch: "feat/vrn-959-r1", paths: [...r1Paths, ...r2Paths],
    parts: [
      { key: "R1", text: "Backend part R1", body: "R1 backend submission with six files.", state: "review", paths: r1Paths, requiredChecks: [], requestId: 2082, testGuardPassed: true },
      { key: "R2", text: "Frontend part R2", body: "R2 frontend submission with four files.", state: "accepted", paths: r2Paths, requiredChecks: [], requestId: 2081, testGuardPassed: true },
    ],
    runs: [
      { id: 101, part: "R1", branch: "feat/vrn-959-r1", base: "aaa1111", root: "/tmp/r1" },
      { id: 102, part: "R2", branch: "feat/vrn-959-r2", base: "bbb2222", root: "/tmp/r2" },
    ],
    history: [
      { id: 2081, key: "R2", decision: "approve", at: "13:30", reason: "R2 approved", baseSha: "bbb2222", commitSha: "33fe0c9a1b2c", guardPassed: true },
      { id: 2082, key: "R1", decision: "", at: "14:00", reason: "R1 pending", baseSha: "aaa1111", commitSha: "c4a54ef9d8e7", guardPassed: true },
    ],
  };
}

function makeFakeDiffFiles(paths: readonly string[]) {
  return paths.map((path) => ({ path, status: "modified", additions: 1, deletions: 0, patch: "@@ -1,1 +1,2 @@\n+line" }));
}

function createPartSwitcherDom() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", { url: "http://127.0.0.1:8791/" });
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true, window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement, Node: dom.window.Node, Element: dom.window.Element, Event: dom.window.Event, MouseEvent: dom.window.MouseEvent,
  });
  return {
    container: dom.window.document.getElementById("root") as HTMLDivElement,
    cleanup: () => { restore(); dom.window.close(); },
  };
}

describe("Multi-part result coherence and part switcher (VRN-961)", () => {
  it("matches latest review to its own part (R1) by default and switches cleanly to R2", () => {
    const entity = makeReverseMultiPartEntity();
    const defaultMeta = resolveLatestResultMeta(entity);

    expect(defaultMeta.latestPart?.key).toBe("R1");
    expect(defaultMeta.latestReview?.id).toBe(2082);
    expect(defaultMeta.commitSha).toBe("c4a54ef9d8e7");
    expect(defaultMeta.rawSummary).toContain("R1 backend submission");
    expect(defaultMeta.filePathsCount).toBe(6);
    expect(defaultMeta.submittedParts.map((p) => p.key)).toEqual(["R1", "R2"]);

    const r2Meta = resolveLatestResultMeta(entity, "r2");
    expect(r2Meta.latestPart?.key).toBe("R2");
    expect(r2Meta.latestReview?.id).toBe(2081);
    expect(r2Meta.commitSha).toBe("33fe0c9a1b2c");
    expect(r2Meta.rawSummary).toContain("R2 frontend submission");
    expect(r2Meta.filePathsCount).toBe(4);
    expect(r2Meta.branch).toBe("feat/vrn-959-r2");

    const liveR2Entity: StreamEntity = {
      ...entity,
      liveRef: { taskId: "VRN-959", partKey: "R2", requestId: 2081 },
    };
    const liveMeta = resolveLatestResultMeta(liveR2Entity);
    expect(liveMeta.latestPart?.key).toBe("R2");
    expect(liveMeta.commitSha).toBe("33fe0c9a1b2c");
    expect(liveMeta.filePathsCount).toBe(4);
  });

  it("renders R1 by default and switches text, SHA, and diff count to R2 on tab click", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeReverseMultiPartEntity();
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    client.setQueryData(getGetTaskDetailQueryKey("VRN-959"), {
      task: { id: "VRN-959", number: 959, parts: [], history: [] },
    });
    client.setQueryData(
      getGetGitDiffQueryKey({ repo: undefined, base: "aaa1111", head: "c4a54ef9d8e7" }),
      { files: makeFakeDiffFiles(entity.parts[0].paths) },
    );
    client.setQueryData(
      getGetGitDiffQueryKey({ repo: undefined, base: "bbb2222", head: "33fe0c9a1b2c" }),
      { files: makeFakeDiffFiles(entity.parts[1].paths) },
    );

    const openedTargets: Array<DiffFocusTarget | undefined> = [];
    const env = createPartSwitcherDom();
    const root = createRoot(env.container);

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <WorkResultSummaryCard
              entity={entity}
              diffOpen={false}
              onOpenDiffSheet={(target) => openedTargets.push(target)}
            />
          </QueryClientProvider>,
        );
      });

      const r1Tab = env.container.querySelector('[data-result-part-tab="R1"]') as HTMLButtonElement | null;
      const r2Tab = env.container.querySelector('[data-result-part-tab="R2"]') as HTMLButtonElement | null;
      expect(r1Tab?.getAttribute("aria-pressed")).toBe("true");
      expect(r2Tab?.getAttribute("aria-pressed")).toBe("false");
      expect(env.container.textContent).toContain("R1 backend submission");
      expect(env.container.textContent).not.toContain("R2 frontend submission");
      expect(env.container.textContent).toContain("c4a54ef");
      expect(env.container.textContent).toContain("Дифф (6)");

      await React.act(async () => {
        r2Tab?.click();
      });

      expect(r1Tab?.getAttribute("aria-pressed")).toBe("false");
      expect(r2Tab?.getAttribute("aria-pressed")).toBe("true");
      expect(env.container.textContent).toContain("R2 frontend submission");
      expect(env.container.textContent).not.toContain("R1 backend submission");
      expect(env.container.textContent).toContain("33fe0c9");
      expect(env.container.textContent).not.toContain("c4a54ef");
      expect(env.container.textContent).toContain("Дифф (4)");

      const diffBtn = env.container.querySelector('[data-open-work-result="VRN-959"]') as HTMLButtonElement | null;
      await React.act(async () => {
        diffBtn?.click();
      });
      expect(openedTargets[0]).toEqual({
        section: "diff",
        partKey: "R2",
        commitSha: "33fe0c9a1b2c",
        requestId: 2081,
      });
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      client.clear();
      env.cleanup();
    }
  });

  it("never falls back to another part's fact_sheet on explicit selection (VRN-969 Q3)", () => {
    const entity = { ...makeResultEntity(), history: [], parts: [] };
    const r1Sha = "a".repeat(40);
    const r2Sha = "b".repeat(40);
    const r1NoSheet = { id: 11, key: "R1", commits: { repo: r1Sha } };
    const r1WithSheet = { ...r1NoSheet, fact_sheet: { summary: { unwired_exports: 1 } } };
    const r2WithSheet = { id: 12, key: "R2", commits: { repo: r2Sha }, fact_sheet: { summary: { unwired_exports: 8 } } };

    // Explicit R1 without fact_sheet must return null even when R2 has one.
    expect(
      extractEntityFactSheet(entity, {
        requestId: 11, partKey: "R1", commitSha: r1Sha,
        rawTask: { history: [r1NoSheet, r2WithSheet], parts: [] },
      }),
    ).toBeNull();

    // Explicit R1 with its own fact_sheet returns R1's sheet (1, not R2's 8).
    expect(
      extractEntityFactSheet(entity, {
        requestId: 11, partKey: "R1", commitSha: r1Sha,
        rawTask: { history: [r1WithSheet, r2WithSheet], parts: [] },
      })?.summary?.unwired_exports,
    ).toBe(1);

    // R1 missing in rawHistory but present in rawParts must match R1 in rawParts, not R2 in rawHistory.
    expect(
      extractEntityFactSheet(entity, {
        requestId: 11, partKey: "R1", commitSha: r1Sha,
        rawTask: {
          history: [r1NoSheet, r2WithSheet],
          parts: [{ key: "R1", request: 11, fact_sheet: { summary: { unwired_exports: 2 } } }],
        },
      })?.summary?.unwired_exports,
    ).toBe(2);

    // SHA collision with a different partKey must not leak R2's sheet to R1.
    expect(
      extractEntityFactSheet(entity, {
        partKey: "R1", commitSha: r2Sha,
        rawTask: { history: [r2WithSheet] },
      }),
    ).toBeNull();

    // Without an explicit target, fallback still picks the latest non-plan sheet.
    expect(
      extractEntityFactSheet(entity, {
        rawTask: {
          history: [
            { id: 13, key: "plan", fact_sheet: { summary: { unwired_exports: 99 } } },
            r2WithSheet,
          ],
        },
      })?.summary?.unwired_exports,
    ).toBe(8);
  });

  it("rejects previous attempt fact_sheet for the same part on requestId/SHA mismatch (VRN-974 Q10)", () => {
    const entity = { ...makeResultEntity(), history: [], parts: [] };
    const sha = "a".repeat(40);
    const r1 = { id: 11, key: "R1", commits: { repo: sha } };
    const old = { id: 9, key: "R1", commits: { repo: "d".repeat(40) }, fact_sheet: { summary: { unwired_exports: 8 } } };
    const pick = (history: unknown[], parts: unknown[] = []) =>
      extractEntityFactSheet(entity, { requestId: 11, partKey: "R1", commitSha: sha, rawTask: { history, parts } })?.summary?.unwired_exports ?? null;

    expect(pick([r1, old])).toBeNull();
    expect(pick([old, r1])).toBeNull();
    expect(pick([r1, { ...old, key: "R2" }])).toBeNull();
    expect(pick([r1, old], [{ request: 11, key: "R1", fact_sheet: { summary: { unwired_exports: 1 } } }])).toBe(1);
    expect(extractEntityFactSheet(entity, { partKey: "R1", rawTask: { history: [old] } })?.summary?.unwired_exports).toBe(8);
  });
});

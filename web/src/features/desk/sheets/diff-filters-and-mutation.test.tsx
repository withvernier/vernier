import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { JSDOM } from "jsdom";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { SUPPORTED_LOCALES } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../../test/with-window";
import {
  computeDiffFilterCounts,
  DIFF_FILTER_LABELS,
  DiffFilterBar,
  filterOrderedDiffFiles,
  getDiffFilterLabels,
  isSensitiveReviewPath,
} from "./diff-filter-bar";
import { orderDiffFiles } from "./diff-flow-order";
import type { CommitFactSheet } from "./run-passport-strip";
import {
  DIFF_MUTATION_LABELS,
  DiffMutationBanner,
  getDiffMutationLabels,
} from "./diff-mutation-banner";
import {
  buildMutationLineAnnotations,
  getMutationFileSet,
  parseMutationSummary,
} from "./diff-mutation-summary";
import { DiffSheet } from "./diff-sheet";

const FULL_ARTIFACT_LOG = [
  "code: l4_mutation_failed",
  "scenario: mutation",
  "commit_sha: c1",
  "tree_sha: t1",
  "first_failure: истёк общий тайм-аут мутационного тестирования (score=0.33, killed=1, survived=1, timed_out=1, skipped=1)",
  "--- output ---",
  "mutation_score: 0.33",
  "base_ref: HEAD~1",
  "mutants: generated=4 total=3 killed=1 survived=1 timed_out=1 errored=0 skipped=1 incomplete=true",
  "failure_reason: истёк общий тайм-аут мутационного тестирования",
  "findings:",
  '- [killed] gate/gate.go:4 (rel_op): "<" -> "<="',
  '- [timeout] gate/gate.go:5 (rel_op): ">" -> ">="',
  '- [survived] ./internal/auth/policy.go:3 (bool_lit): "true" -> "false"',
].join("\n");

function makeMockFile(filePath: string): MockDiffFile {
  return {
    filePath,
    additions: 4,
    deletions: 1,
    tag: "modified",
    lines: [{ type: "hunk", text: "@@ -1,1 +1,2 @@" }],
  };
}

describe("diff-mutation-summary parser (ADR-0036 formatMutationOutput)", () => {
  it("parses full ArtifactLog with killed, survived, timeout, skipped, incomplete, and byFile index", () => {
    const summary = parseMutationSummary(FULL_ARTIFACT_LOG);
    expect(summary).not.toBeNull();
    expect(summary?.code).toBe("l4_mutation_failed");
    expect(summary?.baseRef).toBe("HEAD~1");
    expect(summary?.score).toBe(0.33);
    expect(summary?.generated).toBe(4);
    expect(summary?.total).toBe(3);
    expect(summary?.killed).toBe(1);
    expect(summary?.survived).toBe(1);
    expect(summary?.timedOut).toBe(1);
    expect(summary?.skipped).toBe(1);
    expect(summary?.incomplete).toBe(true);
    expect(summary?.failureReason).toBe("истёк общий тайм-аут мутационного тестирования");
    expect(summary?.findings).toHaveLength(3);
    // Actionable findings exclude killed and prioritize survived before timeout.
    expect(summary?.actionableFindings.map((f) => `${f.status}:${f.file}:${f.line}`)).toEqual([
      "survived:internal/auth/policy.go:3",
      "timeout:gate/gate.go:5",
    ]);

    const policyMarker = summary?.byFile.get("internal/auth/policy.go")?.get(3)?.[0];
    expect(policyMarker?.kind).toBe("bool_lit");
    expect(policyMarker?.original).toBe("true");
    expect(policyMarker?.mutated).toBe("false");
    expect(policyMarker?.status).toBe("survived");

    const gateLines = summary?.byFile.get("gate/gate.go");
    expect(gateLines?.get(4)).toBeUndefined();
    const gateMarker = gateLines?.get(5)?.[0];
    expect(gateMarker?.kind).toBe("rel_op");
    expect(gateMarker?.original).toBe(">");
    expect(gateMarker?.mutated).toBe(">=");
    expect(gateMarker?.status).toBe("timeout");

    const annotations = buildMutationLineAnnotations(summary, {
      survived: "mutant survived",
      timeout: "mutant timeout",
      error: "mutant error",
    });
    const policyAnn = annotations.get("internal/auth/policy.go")?.get(3)?.[0];
    expect(policyAnn?.tone).toBe("danger");
    expect(policyAnn?.label).toBe("mutant survived");
    expect(policyAnn?.detail).toBe("true -> false");

    const gateAnn = annotations.get("gate/gate.go")?.get(5)?.[0];
    expect(gateAnn?.tone).toBe("warning");
    expect(gateAnn?.label).toBe("mutant timeout");
    expect(gateAnn?.detail).toBe("> -> >=");
  });

  it("parses compact finding syntax, timeout= alias, escaped quotes, and caption-only fallback", () => {
    const compact = [
      "mutation_score: 0.50",
      "mutants: killed=2 survived=1 timeout=1 skipped=0 incomplete=false",
      'gate/escape.go:12 [rel_op] "\\"a\\"" -> "\\"b\\"" (survived)',
      "gate/escape.go:19 [boundary] 0 -> 1 (timeout)",
    ].join("\n");
    const parsed = parseMutationSummary(compact);
    expect(parsed).not.toBeNull();
    expect(parsed?.killed).toBe(2);
    expect(parsed?.survived).toBe(1);
    expect(parsed?.timedOut).toBe(1);
    expect(parsed?.incomplete).toBe(false);
    const line12 = parsed?.byFile.get("gate/escape.go")?.get(12)?.[0];
    expect(line12?.original).toBe('"a"');
    expect(line12?.mutated).toBe('"b"');
    expect(line12?.status).toBe("survived");

    const line19 = parsed?.byFile.get("gate/escape.go")?.get(19)?.[0];
    expect(line19?.original).toBe("0");
    expect(line19?.mutated).toBe("1");
    expect(line19?.status).toBe("timeout");

    const captionOnly = parseMutationSummary(
      "",
      "A4 l4_mutation_failed: scenario=mutation tree_sha=abc first_failure=mutation_score 0.25 ниже порога 0.80 (score=0.25, killed=1, survived=3, timed_out=0, skipped=0)",
    );
    expect(captionOnly).not.toBeNull();
    expect(captionOnly?.score).toBe(0.25);
    expect(captionOnly?.killed).toBe(1);
    expect(captionOnly?.survived).toBe(3);
    expect(captionOnly?.failureReason).toBe("mutation_score 0.25 ниже порога 0.80");

    expect(parseMutationSummary("code: l4_check_failed\n--- output ---\nFAIL: test")).toBeNull();
  });
});

describe("diff-filter-bar filtering logic and UI", () => {
  const ordered = orderDiffFiles(
    [
      makeMockFile("internal/desk/service.go"),
      makeMockFile("internal/desk/service_test.go"),
      makeMockFile("internal/auth/policy.go"),
      makeMockFile("internal/hooks/pre_merge.go"),
      makeMockFile("openspec/specs/diff/spec.md"),
      makeMockFile("migrations/0014_audit.sql"),
      makeMockFile("web/bun.lock"),
      makeMockFile("gate/gate.go"),
    ],
    "flow",
  );
  const ctx = {
    outOfPlanSet: new Set(["internal/hooks/pre_merge.go", "web/bun.lock"]),
    highRiskOutOfPlanSet: new Set(["internal/hooks/pre_merge.go"]),
    mutantFileSet: new Set(["internal/auth/policy.go", "gate/gate.go"]),
  };

  it("computes counts and filters all, out_of_plan, high_risk, code_only, and mutants", () => {
    const counts = computeDiffFilterCounts(ordered, ctx);
    expect(counts).toEqual({
      all: 8,
      out_of_plan: 2,
      high_risk: 4,
      code_only: 6,
      mutants: 2,
    });

    expect(isSensitiveReviewPath("internal/auth/policy.go")).toBe(true);
    expect(isSensitiveReviewPath("internal/hooks/pre_merge.go")).toBe(true);
    expect(isSensitiveReviewPath("migrations/0014_audit.sql")).toBe(true);
    expect(isSensitiveReviewPath("openspec/specs/diff/spec.md")).toBe(true);
    expect(isSensitiveReviewPath("internal/desk/service.go")).toBe(false);

    expect(filterOrderedDiffFiles(ordered, "all", ctx)).toHaveLength(8);
    expect(filterOrderedDiffFiles(ordered, "out_of_plan", ctx).map((i) => i.path)).toEqual([
      "internal/hooks/pre_merge.go",
      "web/bun.lock",
    ]);
    expect(filterOrderedDiffFiles(ordered, "high_risk", ctx).map((i) => i.path)).toEqual([
      "migrations/0014_audit.sql",
      "openspec/specs/diff/spec.md",
      "internal/auth/policy.go",
      "internal/hooks/pre_merge.go",
    ]);
    expect(filterOrderedDiffFiles(ordered, "code_only", ctx).map((i) => i.path)).not.toContain(
      "internal/desk/service_test.go",
    );
    expect(filterOrderedDiffFiles(ordered, "code_only", ctx).map((i) => i.path)).not.toContain(
      "web/bun.lock",
    );
    expect(filterOrderedDiffFiles(ordered, "mutants", ctx).map((i) => i.path)).toEqual([
      "internal/auth/policy.go",
      "gate/gate.go",
    ]);
  });

  it("hides mutants chip when mutant count is 0 and disables empty filter chips", () => {
    const htmlNoMutants = renderToStaticMarkup(
      <DiffFilterBar
        activeFilter="all"
        counts={{ all: 3, out_of_plan: 0, high_risk: 1, code_only: 2, mutants: 0 }}
        onChangeFilter={() => {}}
        locale="en"
      />,
    );
    expect(htmlNoMutants).toContain('data-diff-filter="all"');
    expect(htmlNoMutants).toContain('data-diff-filter="out_of_plan"');
    expect(htmlNoMutants).toMatch(/data-diff-filter="out_of_plan"[^>]*disabled/);
    expect(htmlNoMutants).not.toContain('data-diff-filter="mutants"');

    const htmlWithMutants = renderToStaticMarkup(
      <DiffFilterBar activeFilter="mutants" counts={{ all: 3, out_of_plan: 1, high_risk: 1, code_only: 2, mutants: 2 }} onChangeFilter={() => {}} locale="ru" />,
    );
    expect(htmlWithMutants).toContain('data-diff-filter="mutants"');
    expect(htmlWithMutants).toContain("Выжившие мутанты");
  });

  it("renders Fact Pill and hides unwired/unevaluated/claims chips when counts are 0, showing them when > 0", () => {
    const cleanSheet: CommitFactSheet = { impact_eval: { changed_packages: ["internal/auth"], evaluated_packages: ["internal/auth"] } };
    const cleanHtml = renderToStaticMarkup(<DiffFilterBar activeFilter="all" counts={{ all: 3, out_of_plan: 0, high_risk: 0, code_only: 3, mutants: 0, unwired: 0, unevaluated: 0, claims: 0 }} onChangeFilter={() => {}} factSheet={cleanSheet} locale="ru" />);
    expect(cleanHtml).toContain('data-diff-fact-pill-tone="clean"');
    for (const id of ["unwired", "unevaluated", "claims"]) expect(cleanHtml).not.toContain(`data-diff-filter="${id}"`);
    const findingsSheet: CommitFactSheet = {
      unwired_exports: [{ file: "gate/gate.go", symbol: "DeadExport" }],
      impact_eval: { changed_packages: ["internal/auth", "gate"], evaluated_packages: ["internal/auth"], unevaluated_changed_packages: ["gate"] },
      claims: [{ kind: "nonexistent_path_claim", claim: "internal/auth/policy.go", detail: "mismatch" }],
    };
    const findingsHtml = renderToStaticMarkup(<DiffFilterBar activeFilter="unwired" counts={{ all: 3, out_of_plan: 0, high_risk: 0, code_only: 3, mutants: 0, unwired: 1, unevaluated: 1, claims: 1 }} onChangeFilter={() => {}} factSheet={findingsSheet} locale="ru" />);
    expect(findingsHtml).toContain('data-diff-fact-pill-tone="danger"');
    for (const token of ['data-diff-filter="unwired"', "Не подключено", 'data-diff-filter="unevaluated"', "Без проверок", 'title="Файлы без автоматических проверок A0"', 'data-diff-filter="claims"', "Расхождения"]) {
      expect(findingsHtml).toContain(token);
    }
    expect(findingsHtml).not.toContain(">Без A0<");
    expect(DIFF_FILTER_LABELS.en.unevaluated).toBe("Unchecked");
    expect(DIFF_FILTER_LABELS.en.unevaluatedTitle).toContain("A0");
  });
});

describe("9-locale dictionary completeness for filters and mutation banner", () => {
  it("contains complete non-empty entries for all 9 supported locales", () => {
    const expectedLocales = SUPPORTED_LOCALES.map((l) => l.code).sort();
    expect(Object.keys(DIFF_FILTER_LABELS).sort()).toEqual(expectedLocales);
    expect(Object.keys(DIFF_MUTATION_LABELS).sort()).toEqual(expectedLocales);

    for (const meta of SUPPORTED_LOCALES) {
      const f = getDiffFilterLabels(meta.code);
      for (const val of Object.values(f)) {
        expect(val.trim().length).toBeGreaterThan(0);
      }
      const m = getDiffMutationLabels(meta.code);
      for (const val of Object.values(m)) {
        expect(val.trim().length).toBeGreaterThan(0);
      }
    }
  });

  it("renders DiffMutationBanner summary metrics, incomplete badge, and clickable finding chips", () => {
    const summary = parseMutationSummary(FULL_ARTIFACT_LOG);
    expect(getMutationFileSet(summary).size).toBe(2);
    const collapsedHtml = renderToStaticMarkup(
      <DiffMutationBanner summary={summary} onSelectFinding={() => {}} locale="en" />,
    );
    expect(collapsedHtml).toContain('data-diff-mutation-banner="danger"');
    expect(collapsedHtml).toContain('aria-expanded="false"');
    expect(collapsedHtml).not.toContain('data-mutation-findings-list="true"');

    const html = renderToStaticMarkup(
      <DiffMutationBanner summary={summary} onSelectFinding={() => {}} defaultExpanded locale="en" />,
    );
    expect(html).toContain('data-diff-mutation-banner="danger"');
    expect(html).toContain('data-mutation-score="33"');
    expect(html).toContain('data-mutation-incomplete="true"');
    expect(html).toContain('data-mutation-file="internal/auth/policy.go"');
    expect(html).toContain('data-mutation-line="3"');
    expect(html).toContain('data-mutation-file="gate/gate.go"');
    expect(html).toContain('data-mutation-line="5"');
  });

  it("renders summary.errored counter in MutationBannerMetrics when errored > 0", () => {
    const summary = parseMutationSummary(
      "mutation_score: 0.00\nmutants: generated=2 total=2 killed=0 survived=0 timed_out=0 errored=2 skipped=0 incomplete=false\nfailure_reason: runner errored",
    );
    expect(summary?.errored).toBe(2);
    const htmlEn = renderToStaticMarkup(<DiffMutationBanner summary={summary} locale="en" />);
    expect(htmlEn).toContain('data-diff-mutation-banner="danger"');
    expect(htmlEn).toContain('data-mutation-errored="2"');
    expect(htmlEn).toContain("2 errored");
    const htmlRu = renderToStaticMarkup(<DiffMutationBanner summary={summary} locale="ru" />);
    expect(htmlRu).toContain('data-mutation-errored="2"');
    expect(htmlRu).toContain("2 ошибок");
  });
});

function createInteractiveDom() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const scrolled: string[] = [];
  const origScrollIntoView = dom.window.HTMLElement.prototype.scrollIntoView;
  dom.window.HTMLElement.prototype.scrollIntoView = function spy(this: HTMLElement) {
    const lineNum = this.getAttribute("data-line-num");
    const flowFile = this.getAttribute("data-flow-file");
    const diffPath = this.querySelector("[data-code-diff-path]")?.getAttribute("data-code-diff-path");
    scrolled.push(lineNum ? `line:${lineNum}` : flowFile ? `flow:${flowFile}` : diffPath ?? "el");
  };
  const raf = (cb: FrameRequestCallback) => {
    cb(0);
    return 1;
  };
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = () => {};

  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    KeyboardEvent: dom.window.KeyboardEvent,
    CustomEvent: dom.window.CustomEvent,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
    ResizeObserver: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
    requestAnimationFrame: raf,
    cancelAnimationFrame: () => {},
  });

  return {
    dom,
    container: dom.window.document.getElementById("root") as HTMLDivElement,
    scrolled,
    cleanup: () => {
      dom.window.HTMLElement.prototype.scrollIntoView = origScrollIntoView;
      restore();
      dom.window.close();
    },
  };
}

function makeEntityWithDiff(): StreamEntity {
  return {
    id: "VRN-874", code: "VRN-874", number: 874, title: "Fast filters and mutation gate UI",
    kind: "work", level: "L2", risk: "medium", riskReason: "", origin: "internal",
    isPending: true, state: "results_due", unread: false, time: "12:00", author: "Agent",
    summary: "Diff review speedups", branch: "feat/vrn-874-r1", parentTaskId: null, part: "R1",
    paths: ["internal/auth/policy.go", "gate/gate.go"], unblocks: [], openspecFiles: [],
    parts: [{ key: "R1", text: "Policy and gate", state: "pending", paths: ["internal/auth/policy.go", "gate/gate.go"], requiredChecks: [] }],
    runs: [], inputChecks: [],
    history: [{ id: 201, key: "R1", decision: "", at: "12:00", reason: "rev1", baseSha: "1111111", commitSha: "2222222" }],
    letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: true,
  };
}

function makeSeededClient() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
  });
  client.setQueryData(getGetTaskDetailQueryKey("VRN-874"), {});
  client.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "2222222" }), {
    files: [
      { path: "internal/auth/policy.go", status: "modified", additions: 2, deletions: 0, patch: "@@ -1,2 +1,4 @@\n package auth\n func Allow() bool {\n+\treturn true\n }" },
      { path: "gate/gate.go", status: "modified", additions: 2, deletions: 0, patch: "@@ -3,2 +3,4 @@\n func Check(a, b int) bool {\n \t_ = a < b\n+\treturn a > b\n }" },
      { path: "internal/desk/extra_test.go", status: "modified", additions: 1, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package desk\n+// test" },
    ],
  });
  return client;
}

describe("DiffSheet interactive filters, [ / ] keyboard navigation, and mutant jump", () => {
  it("filters files via chips, navigates with [ and ] ignoring inputs/inactive sheets, and jumps to surviving mutant lines", async () => {
    const env = createInteractiveDom();
    const queryClient = makeSeededClient();
    const entity = makeEntityWithDiff();
    const root = createRoot(env.container);

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <div data-sheet-id="diff:VRN-874" data-focused="true">
              <DiffSheet
                entity={entity}
                isLive
                remarks={[]}
                mutationOutput={FULL_ARTIFACT_LOG}
                onAddCodeRemark={() => {}}
                onDeleteRemark={() => {}}
                onOpenSpecSheet={() => {}}
                onCloseSheet={() => {}}
              />
              <input data-test-input="true" />
              <div data-test-editable="true" contentEditable="true" />
            </div>
          </QueryClientProvider>,
        );
      });

      // Mutation banner and inline line annotations render in the diff cards; outline & mutant findings start collapsed.
      expect(env.container.querySelector('[data-diff-mutation-banner="danger"]')).not.toBeNull();
      expect(env.container.querySelector('[data-mutation-findings-list="true"]')).toBeNull();
      expect(env.container.querySelector('[data-diff-line-annotation="danger"]')).not.toBeNull();
      expect(env.container.querySelector('[data-diff-line-annotation="warning"]')).not.toBeNull();
      const outlineToggle = env.container.querySelector<HTMLButtonElement>(
        "[data-diff-flow-outline] button[aria-expanded]",
      );
      expect(outlineToggle?.getAttribute("aria-expanded")).toBe("false");
      expect(env.container.querySelector('[data-flow-file="internal/auth/policy.go"]')).toBeNull();
      await React.act(async () => { outlineToggle?.click(); });
      expect(outlineToggle?.getAttribute("aria-expanded")).toBe("true");

      // Switch to "code_only" filter: hides internal/desk/extra_test.go from both outline and diff pane body.
      const cardPaths = () =>
        Array.from(
          env.container.querySelectorAll<HTMLElement>(
            '[data-slot="code-diff-card"] [data-slot="code-diff-header"] span[title]',
          ),
        ).map((el) => el.getAttribute("title"));
      const codeOnlyBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-filter="code_only"]');
      expect(codeOnlyBtn).not.toBeNull();
      await React.act(async () => { codeOnlyBtn?.click(); });
      expect(env.container.querySelector('[data-flow-file="internal/desk/extra_test.go"]')).toBeNull();
      expect(env.container.querySelector('[data-flow-file="gate/gate.go"]')).not.toBeNull();
      expect(env.container.querySelector('[data-flow-file="internal/auth/policy.go"]')).not.toBeNull();
      expect(cardPaths()).toEqual(["internal/auth/policy.go", "gate/gate.go"]);

      const alphaBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-order-mode="alpha"]');
      await React.act(async () => { alphaBtn?.click(); });
      expect(cardPaths()).toEqual(["gate/gate.go", "internal/auth/policy.go"]);
      const flowBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-order-mode="flow"]');
      await React.act(async () => { flowBtn?.click(); });

      const fireKey = (target: EventTarget | null | undefined, init: KeyboardEventInit) =>
        React.act(async () => {
          target?.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { bubbles: true, ...init }));
        });

      // Plain "[" and "]" must not be hijacked so SlidingDesk sheet navigation stays conflict-free.
      env.scrolled.length = 0;
      await fireKey(env.dom.window, { key: "]" });
      await fireKey(env.dom.window, { key: "[" });
      expect(env.scrolled).toHaveLength(0);

      // Navigate forward with Alt+] across visible files ("internal/auth/policy.go" -> "gate/gate.go").
      env.scrolled.length = 0;
      await fireKey(env.dom.window, { key: "]", code: "BracketRight", altKey: true });
      expect(env.scrolled).toContain("flow:internal/auth/policy.go");

      env.scrolled.length = 0;
      await fireKey(env.dom.window, { key: "‘", code: "BracketRight", altKey: true });
      expect(env.scrolled).toContain("flow:gate/gate.go");

      // Navigate backward with Alt+[ -> back to "internal/auth/policy.go".
      env.scrolled.length = 0;
      await fireKey(env.dom.window, { key: "[", code: "BracketLeft", altKey: true });
      expect(env.scrolled).toContain("flow:internal/auth/policy.go");

      // Ignore Alt+] when focus/target is an input or contentEditable element.
      const inputEl = env.container.querySelector<HTMLInputElement>("[data-test-input]");
      inputEl?.focus();
      env.scrolled.length = 0;
      await fireKey(inputEl, { key: "]", code: "BracketRight", altKey: true });
      expect(env.scrolled).toHaveLength(0);

      const editableEl = env.container.querySelector<HTMLDivElement>("[data-test-editable]");
      editableEl?.focus();
      env.scrolled.length = 0;
      await fireKey(editableEl, { key: "]", code: "BracketRight", altKey: true });
      expect(env.scrolled).toHaveLength(0);
      editableEl?.blur();

      // Ignore Alt+] when enclosing sheet is not focused.
      const sheetHost = env.container.querySelector<HTMLDivElement>("[data-sheet-id]");
      sheetHost?.setAttribute("data-focused", "false");
      env.scrolled.length = 0;
      await fireKey(env.dom.window, { key: "]", code: "BracketRight", altKey: true });
      expect(env.scrolled).toHaveLength(0);
      sheetHost?.setAttribute("data-focused", "true");

      // Expand mutation findings and click a surviving mutant chip -> jumps to file and line 3.
      const toggleMutantsBtn = env.container.querySelector<HTMLButtonElement>(
        '[data-toggle-mutation-findings="true"]',
      );
      expect(toggleMutantsBtn?.getAttribute("aria-expanded")).toBe("false");
      await React.act(async () => { toggleMutantsBtn?.click(); });
      expect(toggleMutantsBtn?.getAttribute("aria-expanded")).toBe("true");
      env.scrolled.length = 0;
      const mutantChip = env.container.querySelector<HTMLButtonElement>(
        '[data-mutation-file="internal/auth/policy.go"][data-mutation-line="3"]',
      );
      expect(mutantChip).not.toBeNull();
      await React.act(async () => { mutantChip?.click(); });
      await new Promise((resolve) => setTimeout(resolve, 160));
      expect(env.scrolled).toContain("line:3");
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      queryClient.clear();
      env.cleanup();
    }
  });

  it("scopes mutation artifacts strictly to activeRequestId across revisions and tolerates fetch rejections", async () => {
    const env = createInteractiveDom();
    const queryClient = makeSeededClient();
    const entity: StreamEntity = {
      ...makeEntityWithDiff(),
      history: [
        { id: 301, key: "R1", decision: "return", at: "12:00", reason: "rev1", baseSha: "1111111", commitSha: "2222222" },
        { id: 302, key: "R2", decision: "", at: "12:05", reason: "rev2", baseSha: "1111111", commitSha: "3333333" },
      ],
    };
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "3333333" }), {
      files: [{ path: "internal/auth/policy.go", status: "modified", additions: 1, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package auth\n+return false" }],
    });

    const requestedUrls: string[] = [];
    const prevFetch = globalThis.fetch;
    let failNetwork = false;
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      requestedUrls.push(url);
      if (failNetwork) throw new Error("network down");
      if (url.includes("request_id=301")) {
        return new Response(JSON.stringify({
          artifacts: [{
            id: 1, request_id: 301, task_key: "VRN-874", part_key: "R1", kind: "command_log",
            caption: "A4 l4_mutation_failed: scenario=mutation (score=0.33, killed=1, survived=1, timed_out=0, skipped=0)",
            content_url: "/api/review-artifacts/1/content", tree_sha: "t1", provenance: "harness_captured",
            variant: "", group_key: "", created_at: "2026-12-21T12:00:00Z",
          }],
        }), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      if (url.includes("/api/review-artifacts/1/content")) {
        return new Response(FULL_ARTIFACT_LOG, { status: 200, headers: { "Content-Type": "text/plain" } });
      }
      return new Response(JSON.stringify({ artifacts: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    }) as unknown as typeof fetch;

    const root = createRoot(env.container);
    const flush = () => React.act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffSheet
              entity={entity} isLive remarks={[]}
              focusTarget={{ requestId: 301, partKey: "R1", commitSha: "2222222", seq: 1 }}
              onAddCodeRemark={() => {}} onDeleteRemark={() => {}} onOpenSpecSheet={() => {}} onCloseSheet={() => {}}
            />
          </QueryClientProvider>,
        );
      });
      await flush();
      expect(requestedUrls.some((u) => u.includes("request_id=301"))).toBe(true);
      expect(requestedUrls.some((u) => u.includes("request_id=302"))).toBe(false);
      expect(env.container.querySelector('[data-diff-mutation-banner="danger"]')).not.toBeNull();

      requestedUrls.length = 0;
      const pills = Array.from(env.container.querySelectorAll<HTMLButtonElement>("[data-diff-target-pill]"));
      expect(pills).toHaveLength(2);
      await React.act(async () => { pills[1].click(); });
      await flush();
      expect(requestedUrls.some((u) => u.includes("request_id=302"))).toBe(true);
      expect(requestedUrls.some((u) => u.includes("request_id=301"))).toBe(false);
      expect(env.container.querySelector("[data-diff-mutation-banner]")).toBeNull();

      failNetwork = true;
      await React.act(async () => { pills[0].click(); });
      await flush();
      expect(env.container.querySelector("[data-diff-mutation-banner]")).toBeNull();
    } finally {
      globalThis.fetch = prevFetch;
      await React.act(async () => { root.unmount(); });
      queryClient.clear();
      env.cleanup();
    }
  });
});

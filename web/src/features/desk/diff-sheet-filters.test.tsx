import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { ProvenanceReport } from "@/api/desk/hunk-provenance";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import { getLocale, SUPPORTED_LOCALES, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../test/with-window";
import { DiffFilterBar, getDiffFilterLabels } from "./sheets/diff-filter-bar";
import { analyzeIntentDrift, getDiffFlowLabels, orderDiffFiles } from "./sheets/diff-flow-order";
import { DiffSheet, DiffSheetHeader } from "./sheets/diff-sheet";
import {
  buildDiffProofSummaryInput,
  collectUncertaintyFileSet,
  extractDiffCheckCounts,
  extractProvenanceProofMetrics,
  filterOrderedFilesByUncertainty,
} from "./sheets/diff-sheet-proof";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeTestEntity(): StreamEntity {
  return {
    id: "task:VRN-888",
    code: "VRN-888",
    number: 888,
    title: "Accessible DiffSheet order buttons",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "12:00",
    author: "agent",
    summary: "",
    branch: "feat/vrn-888-r1",
    parentTaskId: null,
    parts: [],
    paths: ["web/src/features/desk/sheets/diff-sheet.tsx"],
    unblocks: [],
    blockedBy: [],
    hasEvidence: false,
    evidenceCount: 0,
    checksPassed: 0,
    checksTotal: 0,
    timeline: [],
    diffFiles: [],
    remarks: [],
    relatedSpecs: [],
    relatedAdrs: [],
    relatedC4: [],
    meta: {},
  } as unknown as StreamEntity;
}

describe("DiffSheetHeader mobile accessibility", () => {
  it("exposes explicit aria-label on flow and alpha order buttons for narrow viewports", () => {
    const entity = makeTestEntity();
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale.code, { persist: false, notifyBridge: false });
      const labels = getDiffFlowLabels(locale.code);
      const html = renderToStaticMarkup(
        React.createElement(DiffSheetHeader, {
          entity,
          diffFilesCount: 2,
          totalAdd: 4,
          totalDel: 1,
          codeRemarksCount: 0,
          orderMode: "flow",
          onOrderModeChange: () => {},
          labels,
          onCloseSheet: () => {},
        }),
      );
      const dom = new JSDOM(html);
      const flowBtn = dom.window.document.querySelector('[data-diff-order-mode="flow"]');
      const alphaBtn = dom.window.document.querySelector('[data-diff-order-mode="alpha"]');
      expect(flowBtn?.getAttribute("aria-label")).toBe(labels.orderFlow);
      expect(alphaBtn?.getAttribute("aria-label")).toBe(labels.orderAlpha);
      expect(flowBtn?.getAttribute("aria-pressed")).toBe("true");
      expect(alphaBtn?.getAttribute("aria-pressed")).toBe("false");
    }
  });

  it("advertises Alt+[ / ] file navigation hint in DiffFilterBar across all supported locales", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const labels = getDiffFilterLabels(locale.code);
      const html = renderToStaticMarkup(
        React.createElement(DiffFilterBar, {
          activeFilter: "all",
          counts: { all: 2, out_of_plan: 0, high_risk: 0, code_only: 2, mutants: 0 },
          onChangeFilter: () => {},
          locale: locale.code,
        }),
      );
      expect(html).toContain('data-diff-keynav-hint="true"');
      expect(html).toContain("Alt+[ / ]");
      expect(labels.navShortcutHint).toContain("Alt+[ / ]");
      expect(labels.navShortcutTitle).toContain("Alt+[");
      expect(labels.navShortcutTitle).toContain("Alt+]");
    }
  });

  it("renders DiffSheet cleanly without duplicate ribbon, toolbar plan badge, or auto-expanded outline", () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const entity: StreamEntity = {
      id: "VRN-900", code: "VRN-900", number: 900, title: "Compact DiffSheet",
      kind: "work", level: "L2", risk: "low", riskReason: "", origin: "internal",
      isPending: true, state: "results_due", unread: false, time: "12:00", author: "Agent",
      summary: "", branch: "feat/vrn-900-r1", parentTaskId: null, part: "R1",
      paths: ["internal/desk/a.go"], unblocks: [], openspecFiles: [],
      parts: [{ key: "R1", text: "Part R1", state: "pending", paths: ["internal/desk/a.go"], requiredChecks: [] }],
      runs: [], inputChecks: [],
      history: [{ id: 1, key: "R1", decision: "", at: "12:00", reason: "rev1", baseSha: "1111111", commitSha: "2222222" }],
      letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: true,
    };
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-900"), {});
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "2222222" }), {
      files: [
        { path: "internal/desk/a.go", status: "modified", additions: 3, deletions: 1, patch: "@@ -1,1 +1,2 @@\n package desk\n+const A = 1" },
        { path: "internal/desk/b.go", status: "modified", additions: 2, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package desk\n+const B = 2" },
      ],
    });
    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: queryClient },
        React.createElement(DiffSheet, {
          entity,
          isLive: true,
          remarks: [],
          onAddCodeRemark: () => {},
          onDeleteRemark: () => {},
          onOpenSpecSheet: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );
    expect(html).toContain('data-diff-sheet="VRN-900"');
    expect(html).toContain('data-diff-flow-outline="flow"');
    expect(html).not.toContain('data-flow-file="internal/desk/a.go"');
    expect(html).not.toContain("data-plan-check-badge");
    expect(html).not.toContain("n / p");
    expect(html).toContain("internal/desk/a.go");
    expect(html).toContain("internal/desk/b.go");
    queryClient.clear();
  });

  it("renders DiffHoldBanner and per-file/line open-in-editor buttons when an active worktree run exists", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const entity: StreamEntity = {
      id: "VRN-1223", code: "VRN-1223", number: 1223, title: "Open in editor with hold",
      kind: "work", level: "L2", risk: "low", riskReason: "", origin: "internal",
      isPending: false, state: "in_progress", unread: false, time: "12:00", author: "Agent",
      summary: "", branch: "coord/vrn-1223-r3", parentTaskId: null, part: "R3",
      paths: ["internal/desk/workspace/workspace.go"], unblocks: [], openspecFiles: [],
      parts: [{ key: "R3", text: "Part R3", state: "missing", paths: ["internal/desk/workspace/workspace.go"], requiredChecks: [] }],
      runs: [{ id: 2196, part: "R3", branch: "coord/vrn-1223-r3", base: "1111111", root: "/tmp/wt", hold_active: true, lease_fingerprint: "deadbeef1234" }],
      inputChecks: [],
      history: [{ id: 1, key: "R3", decision: "", at: "12:00", reason: "rev1", baseSha: "1111111", commitSha: "2222222" }],
      letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: true,
    };
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-1223"), {});
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "2222222" }), {
      files: [
        { path: "internal/desk/workspace/workspace.go", status: "modified", additions: 1, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package workspace\n+// line 2" },
      ],
    });
    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: queryClient },
        React.createElement(DiffSheet, {
          entity,
          isLive: true,
          remarks: [],
          onAddCodeRemark: () => {},
          onDeleteRemark: () => {},
          onOpenSpecSheet: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );
    expect(html).toContain('data-diff-hold-banner="true"');
    expect(html).toContain('data-hold-active="true"');
    expect(html).toContain('data-diff-hold-release="true"');
    expect(html).toContain('data-diff-open-editor="internal/desk/workspace/workspace.go"');
    expect(html).toContain('data-diff-open-line="2"');
    queryClient.clear();
  });
});

function createProofTestDom() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const raf = (cb: FrameRequestCallback) => { cb(0); return 1; };
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = () => {};
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    HTMLInputElement: dom.window.HTMLInputElement,
    HTMLTextAreaElement: dom.window.HTMLTextAreaElement,
    HTMLSelectElement: dom.window.HTMLSelectElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    KeyboardEvent: dom.window.KeyboardEvent,
    CustomEvent: dom.window.CustomEvent,
    MutationObserver: dom.window.MutationObserver,
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    requestAnimationFrame: raf,
    cancelAnimationFrame: () => {},
  });
  return {
    dom,
    container: dom.window.document.getElementById("root") as HTMLDivElement,
    cleanup: () => { restore(); dom.window.close(); },
  };
}

function makeProofEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-1235", code: "VRN-1235", number: 1235, title: "Proof-First DiffSheet",
    kind: "work", level: "L2", risk: "low", riskReason: "", origin: "internal",
    isPending: true, state: "results_due", unread: false, time: "15:00", author: "Agent",
    summary: "", branch: "coord/vrn-1235-r2", parentTaskId: null, part: "R2",
    paths: ["internal/desk/clean.go"], unblocks: [], openspecFiles: [],
    parts: [{ key: "R2", text: "Part R2", state: "pending", paths: ["internal/desk/clean.go"], requiredChecks: [] }],
    runs: [], inputChecks: [],
    history: [{
      id: 3250, key: "R2", decision: "", at: "15:00", reason: "rev1",
      baseSha: "1111111", commitSha: "2222222",
      checkOutcomes: [
        { source: "a0", check_key: "test", passed: true, exit_code: 0, duration_ms: 120 },
        { source: "a0", check_key: "arch", passed: true, exit_code: 0, duration_ms: 80 },
      ],
    }],
    letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: true,
    ...overrides,
  };
}

describe("Proof-First DiffSheet helper and integration (VRN-1235 R2)", () => {
  it("extracts check counts, honest provenance metrics, and uncertainty file filters in diff-sheet-proof", () => {
    const entity = makeProofEntity();
    expect(
      extractDiffCheckCounts(entity, { id: "h:3250", label: "R2", kind: "history", requestId: 3250, head: "2222222" }, null),
    ).toEqual({ checksPassed: 2, checksTotal: 2 });

    const degradedReport: ProvenanceReport = {
      epistemic: "not_observed", coverage: "partial", run_id: 1, has_unobserved_diff: true,
      unobserved_paths: ["internal/desk/clean.go"],
      summary: { total_files: 1, agent_observed: 0, blind_edit: 0, carried_over: 0, human_direct: 0, unobserved_diff: 1, not_observed: 1 },
      files: [{ path: "internal/desk/clean.go", label: "not_observed", epistemic: "not_observed", reason: "partial", run_id: 1, hunks: [] }],
    };
    const degradedMetrics = extractProvenanceProofMetrics(degradedReport);
    expect(degradedMetrics.isDegraded).toBe(true);
    expect(degradedMetrics.unobservedDiffCount).toBe(0);
    expect(degradedMetrics.uncertaintyPaths.size).toBe(0);

    const drift = analyzeIntentDrift(["internal/desk/clean.go", "internal/desk/drift.go"], ["internal/desk/clean.go"]);
    const input = buildDiffProofSummaryInput({
      entity, activeTarget: { id: "h:3250", label: "R2", kind: "history", requestId: 3250, head: "2222222" },
      driftReport: drift, mutationSummary: null, factSheet: null, provenanceReport: null,
      staleFileSet: new Set(["internal/desk/stale.go"]), notesCount: 2,
    });
    expect(input.checksPassed).toBe(2);
    expect(input.checksTotal).toBe(2);
    expect(input.outOfPlanCount).toBe(1);
    expect(input.staleFilesCount).toBe(1);
    expect(input.notesCount).toBe(2);

    const ordered = orderDiffFiles([{ path: "internal/desk/clean.go" }, { path: "internal/desk/drift.go" }], "flow");
    const uncertaintySet = collectUncertaintyFileSet({
      outOfPlanSet: new Set(["internal/desk/drift.go"]),
      highRiskSet: new Set(), mutantFileSet: new Set(), staleFileSet: new Set(), provenanceReport: null,
    });
    expect(filterOrderedFilesByUncertainty(ordered, uncertaintySet).map((f) => f.path)).toEqual(["internal/desk/drift.go"]);
    expect(filterOrderedFilesByUncertainty(ordered, new Set())).toHaveLength(2);
  });

  it("renders single quiet_green DiffProofSummaryBar without banner sandwich and expands Details on demand", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const env = createProofTestDom();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const entity = makeProofEntity();
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-1235"), {});
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "2222222" }), {
      files: [
        { path: "internal/desk/clean.go", status: "modified", additions: 2, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package desk\n+const Clean = true" },
      ],
    });
    const root = createRoot(env.container);

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffSheet
              entity={entity} isLive remarks={[]}
              onAddCodeRemark={() => {}} onDeleteRemark={() => {}}
              onOpenSpecSheet={() => {}} onCloseSheet={() => {}}
            />
          </QueryClientProvider>,
        );
      });

      const bar = env.container.querySelector('[data-diff-proof-bar="true"]')!;
      expect(bar.getAttribute("data-proof-mode")).toBe("quiet_green");
      expect(bar.textContent).toContain("Проверки ✓ (2/2) · В рамках плана");
      expect(env.container.querySelector('[data-diff-uncertainty-filter="true"]')).toBeNull();
      expect(env.container.querySelector('[data-diff-drift-banner]')).toBeNull();
      expect(env.container.querySelector('[data-diff-filter-bar="true"]')).toBeNull();
      expect(env.container.querySelector('[data-diff-flow-outline]')).toBeNull();
      expect(env.container.querySelector('[data-diff-context-pocket="true"]')?.getAttribute("data-pocket-open")).toBe("false");

      const detailsBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-proof-details-toggle="true"]')!;
      expect(detailsBtn.getAttribute("aria-expanded")).toBe("false");
      await React.act(async () => { detailsBtn.click(); });
      expect(detailsBtn.getAttribute("aria-expanded")).toBe("true");
      expect(env.container.querySelector('[data-diff-drift-banner="success"]')).not.toBeNull();
      expect(env.container.querySelector('[data-diff-filter-bar="true"]')).not.toBeNull();
      expect(env.container.querySelector('[data-diff-flow-outline="flow"]')).not.toBeNull();

      await React.act(async () => { detailsBtn.click(); });
      expect(env.container.querySelector('[data-diff-drift-banner]')).toBeNull();
    } finally {
      await React.act(async () => { root.unmount(); });
      queryClient.clear();
      env.cleanup();
    }
  });

  it("filters DiffSheet cards via Only uncertainty preset and toggles DiffContextPocket tabs and Esc close", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const env = createProofTestDom();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const entity = makeProofEntity();
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-1235"), {});
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "2222222" }), {
      files: [
        { path: "internal/desk/clean.go", status: "modified", additions: 1, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package desk\n+const Clean = true" },
        { path: "internal/desk/unexpected.go", status: "modified", additions: 2, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package desk\n+const Drift = true" },
      ],
    });
    const root = createRoot(env.container);
    const cardPaths = () =>
      Array.from(
        env.container.querySelectorAll<HTMLElement>(
          '[data-slot="code-diff-card"] [data-slot="code-diff-header"] span[title]',
        ),
      ).map((el) => el.getAttribute("title"));

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffSheet
              entity={entity} isLive remarks={[]}
              onAddCodeRemark={() => {}} onDeleteRemark={() => {}}
              onOpenSpecSheet={() => {}} onCloseSheet={() => {}}
            />
          </QueryClientProvider>,
        );
      });

      const bar = env.container.querySelector('[data-diff-proof-bar="true"]')!;
      expect(bar.getAttribute("data-proof-mode")).toBe("uncertainty");
      expect(cardPaths()).toEqual(["internal/desk/clean.go", "internal/desk/unexpected.go"]);

      const uncertaintyBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-uncertainty-filter="true"]')!;
      expect(uncertaintyBtn.getAttribute("aria-pressed")).toBe("false");
      await React.act(async () => { uncertaintyBtn.click(); });
      expect(uncertaintyBtn.getAttribute("aria-pressed")).toBe("true");
      expect(cardPaths()).toEqual(["internal/desk/unexpected.go"]);

      await React.act(async () => { uncertaintyBtn.click(); });
      expect(uncertaintyBtn.getAttribute("aria-pressed")).toBe("false");
      expect(cardPaths()).toEqual(["internal/desk/clean.go", "internal/desk/unexpected.go"]);

      // Open Notes -> switch to Advisor -> close via Escape.
      await React.act(async () => {
        env.container.querySelector<HTMLButtonElement>('[data-diff-proof-open-notes="true"]')?.click();
      });
      const pocket = () => env.container.querySelector('[data-diff-context-pocket="true"]')!;
      expect(pocket().getAttribute("data-pocket-open")).toBe("true");
      expect(pocket().getAttribute("data-pocket-tab")).toBe("notes");
      expect(pocket().querySelector('[data-ifc-private-wall="true"]')).not.toBeNull();

      await React.act(async () => {
        env.container.querySelector<HTMLButtonElement>('[data-diff-proof-open-advisor="true"]')?.click();
      });
      expect(pocket().getAttribute("data-pocket-tab")).toBe("advisor");
      expect(pocket().querySelector('[data-advisor-readonly="true"]')).not.toBeNull();

      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
      });
      expect(pocket().getAttribute("data-pocket-open")).toBe("false");
    } finally {
      await React.act(async () => { root.unmount(); });
      queryClient.clear();
      env.cleanup();
    }
  });
});

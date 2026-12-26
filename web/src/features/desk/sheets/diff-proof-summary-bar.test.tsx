import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { OperatorHunkNote } from "@/api/desk/hunk-notes";
import type { ReviewSubthreadResponse } from "@/api/desk/review-subthread";
import type { MockDiffFile } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../../test/with-window";
import { DiffContextPocket, type DiffContextPocketTab } from "./diff-context-pocket";
import { DiffHunkNotesPanel } from "./diff-hunk-notes-panel";
import {
  deriveDiffProofSummary,
  DiffProofSummaryBar,
  type DiffProofSummaryInput,
} from "./diff-proof-summary-bar";
import type { ReviewSubthreadExchange } from "./diff-review-subthread-model";
import { DiffReviewSubthreadPanel } from "./diff-review-subthread-panel";

const SAMPLE_DIFF_FILE: MockDiffFile = {
  filePath: "internal/auth/policy.go",
  additions: 2,
  deletions: 0,
  tag: "modified",
  lines: [
    { type: "hunk", text: "@@ -1,2 +1,4 @@ package auth" },
    { type: "ctx", oldLine: 1, newLine: 1, text: "package auth" },
    { type: "add", newLine: 2, text: "func Allow() bool { return true }" },
  ],
};

function makeEntity(): StreamEntity {
  return {
    id: "VRN-1235",
    code: "VRN-1235",
    number: 1235,
    title: "Proof-First DiffSheet",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "results_due",
    unread: false,
    time: "10:00",
    author: "Agent",
    summary: "Proof-First DiffSheet",
    branch: "submit/vrn-1235-r1",
    parentTaskId: null,
    part: "R1",
    paths: ["internal/auth/policy.go"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      {
        key: "R1",
        text: "Proof-First bar & pocket",
        state: "pending",
        paths: ["internal/auth/policy.go"],
        requiredChecks: [],
      },
    ],
    runs: [],
    inputChecks: [],
    history: [
      {
        id: 3184,
        key: "R1",
        decision: "",
        at: "10:00",
        reason: "rev1",
        repo: "vernier",
        baseSha: "1111111",
        commitSha: "2222222",
      },
    ],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: true,
  };
}

function makeNote(): OperatorHunkNote {
  return {
    id: 42,
    task_id: "task-1235",
    part: "R1",
    request_id: 3184,
    tree_sha: "a".repeat(40),
    repo: "vernier",
    file_path: "internal/auth/policy.go",
    blob_oid: "b".repeat(40),
    hunk_header: "@@ -1,2 +1,4 @@ package auth",
    line_key: "internal/auth/policy.go:2",
    author_id: "operator:alice",
    body: "Приватная заметка команды в боковом кармане",
    status: "active",
    confidentiality: "private",
    stale: false,
    created_at: "2026-12-26T10:00:00Z",
    updated_at: "2026-12-26T10:00:00Z",
  };
}

function makeExchange(): ReviewSubthreadExchange {
  const response: ReviewSubthreadResponse = {
    anchor: {
      scope_kind: "hunk",
      task_id: "task-1235",
      task_key: "VRN-1235",
      part: "R1",
      repo: "vernier",
      request_id: 3184,
      tree_sha: "a".repeat(40),
      file_path: "internal/auth/policy.go",
      blob_oid: "b".repeat(40),
      hunk_header: "@@ -1,2 +1,4 @@ package auth",
      line_key: "internal/auth/policy.go:2",
    },
    ephemeral: true,
    read_only: true,
    zero_tool_verified: true,
    private_notes_excluded: true,
    executed: true,
    profile_id: "claude",
    summary: "Советник подтвердил локальность изменения по серверным фактам.",
    observed_facts: [
      {
        id: "F1",
        epistemic_class: "observed_fact",
        source: "fact_sheet",
        anchor: "a".repeat(40),
        statement: "Файлов: 1, неподключённых экспортов: 0.",
        cited: true,
      },
    ],
    agent_hypotheses: [],
    unknowns: [],
    grounding_status: { fact_sheet: "observed", evaluator: "observed" },
  };
  return {
    id: "ex-pocket-1",
    question: "Есть ли риски в Allow()?",
    dryRun: false,
    response,
    createdAt: "2026-12-26T10:05:00Z",
  };
}

function createInteractiveDom() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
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
    cleanup: () => {
      restore();
      dom.window.close();
    },
  };
}

describe("deriveDiffProofSummary", () => {
  it("returns quiet_green when checks pass and no deviations exist (ignoring notes and advisor counts)", () => {
    const summary = deriveDiffProofSummary({
      checksPassed: 5,
      checksTotal: 5,
      outOfPlanCount: 0,
      highRiskOutOfPlanCount: 0,
      survivingMutantsCount: 0,
      unwiredCount: 0,
      unevaluatedCount: 0,
      claimMismatchCount: 0,
      blindEditCount: 0,
      unobservedDiffCount: 0,
      staleFilesCount: 0,
      notesCount: 3,
      subthreadCount: 2,
    });

    expect(summary.mode).toBe("quiet_green");
    expect(summary.uncertaintyCount).toBe(0);
    expect(summary.reasons).toEqual([]);
    expect(summary.hasHighRisk).toBe(false);
    expect(summary.notesCount).toBe(3);
    expect(summary.subthreadCount).toBe(2);
  });

  it("switches to uncertainty for each individual deviation signal", () => {
    const cases: Array<{ name: string; input: DiffProofSummaryInput; reasonKey: string; count: number; highRisk: boolean }> = [
      { name: "failed checks", input: { checksPassed: 3, checksTotal: 5 }, reasonKey: "checks_failed", count: 2, highRisk: true },
      { name: "outOfPlanCount", input: { outOfPlanCount: 2 }, reasonKey: "out_of_plan", count: 2, highRisk: false },
      { name: "highRiskOutOfPlanCount", input: { highRiskOutOfPlanCount: 1 }, reasonKey: "high_risk_out_of_plan", count: 1, highRisk: true },
      { name: "survivingMutantsCount", input: { survivingMutantsCount: 3 }, reasonKey: "surviving_mutants", count: 3, highRisk: true },
      { name: "unwiredCount", input: { unwiredCount: 1 }, reasonKey: "unwired", count: 1, highRisk: false },
      { name: "unevaluatedCount", input: { unevaluatedCount: 4 }, reasonKey: "unevaluated", count: 4, highRisk: false },
      { name: "claimMismatchCount", input: { claimMismatchCount: 2 }, reasonKey: "claim_mismatch", count: 2, highRisk: true },
      { name: "blindEditCount", input: { blindEditCount: 1 }, reasonKey: "blind_edit", count: 1, highRisk: false },
      { name: "unobservedDiffCount", input: { unobservedDiffCount: 2 }, reasonKey: "unobserved_diff", count: 2, highRisk: false },
      { name: "staleFilesCount", input: { staleFilesCount: 3 }, reasonKey: "stale_files", count: 3, highRisk: false },
    ];

    for (const tc of cases) {
      const result = deriveDiffProofSummary(tc.input);
      expect(result.mode).toBe("uncertainty");
      expect(result.uncertaintyCount).toBe(tc.count);
      expect(result.hasHighRisk).toBe(tc.highRisk);
      expect(result.reasons.map((r) => r.key)).toContain(tc.reasonKey);
    }
  });

  it("aggregates multiple deviations without double-counting high-risk out-of-plan files", () => {
    const summary = deriveDiffProofSummary({
      checksPassed: 4,
      checksTotal: 5,
      outOfPlanCount: 3,
      highRiskOutOfPlanCount: 1,
      survivingMutantsCount: 2,
      unwiredCount: 1,
      unevaluatedCount: 1,
      claimMismatchCount: 1,
      blindEditCount: 1,
      unobservedDiffCount: 1,
      staleFilesCount: 2,
    });
    // failedChecks(1) + max(outOfPlan=3, highRisk=1) + mutants(2) + unwired(1) + unevaluated(1) + claim(1) + blind(1) + unobserved(1) + stale(2) = 13
    expect(summary.mode).toBe("uncertainty");
    expect(summary.uncertaintyCount).toBe(13);
    expect(summary.hasHighRisk).toBe(true);
    expect(summary.reasons).toHaveLength(10);
  });
});

describe("DiffProofSummaryBar rendering and interactions", () => {
  it("renders a single quiet line in quiet_green mode (RU and EN) without raw A0/hunk/stale in visible text", () => {
    const input: DiffProofSummaryInput = {
      checksPassed: 4,
      checksTotal: 4,
      notesCount: 2,
      subthreadCount: 1,
    };

    const htmlRu = renderToStaticMarkup(
      <DiffProofSummaryBar
        input={input}
        onToggleDetails={() => {}}
        onOpenPocket={() => {}}
        locale="ru"
      />,
    );
    expect(htmlRu).toContain('data-diff-proof-bar="true"');
    expect(htmlRu).toContain('data-proof-mode="quiet_green"');
    expect(htmlRu).toContain("Проверки ✓ (4/4) · В рамках плана");
    expect(htmlRu).toContain("Заметки (2)");
    expect(htmlRu).toContain("Советник (1)");
    expect(htmlRu).not.toContain('data-diff-uncertainty-filter="true"');

    const htmlEn = renderToStaticMarkup(
      <DiffProofSummaryBar
        input={input}
        onToggleDetails={() => {}}
        onOpenPocket={() => {}}
        locale="en"
      />,
    );
    expect(htmlEn).toContain("Checks ✓ (4/4) · Within plan");
    expect(htmlEn).toContain("Notes (2)");
    expect(htmlEn).toContain("Advisor (1)");

    // Check visible textContent contains no raw A0, hunk, or stale tokens, while title keeps A0 tooltip.
    const dom = new JSDOM(`<div>${htmlRu}</div>`);
    const textRu = dom.window.document.body.textContent ?? "";
    expect(textRu).not.toMatch(/\bA0\b/);
    expect(textRu.toLowerCase()).not.toContain("hunk");
    expect(textRu.toLowerCase()).not.toContain("stale");
    const statusEl = dom.window.document.querySelector('[data-diff-proof-status="quiet_green"]');
    expect(statusEl?.getAttribute("title")).toContain("A0 checks 4/4");
  });

  it("renders uncertainty reasons, A0 tooltip, and triggers Only uncertainty / details / pocket callbacks", async () => {
    const env = createInteractiveDom();
    const root = createRoot(env.container);
    let uncertaintyClicks = 0;
    let detailsClicks = 0;
    const openedTabs: DiffContextPocketTab[] = [];

    const input: DiffProofSummaryInput = {
      checksPassed: 4,
      checksTotal: 4,
      outOfPlanCount: 2,
      survivingMutantsCount: 1,
      unevaluatedCount: 1,
      blindEditCount: 1,
      staleFilesCount: 1,
      notesCount: 3,
      subthreadCount: 0,
    };

    try {
      await React.act(async () => {
        root.render(
          <DiffProofSummaryBar
            input={input}
            uncertaintyFilterActive={false}
            onToggleUncertaintyFilter={() => {
              uncertaintyClicks += 1;
            }}
            detailsOpen={false}
            onToggleDetails={() => {
              detailsClicks += 1;
            }}
            onOpenPocket={(tab) => {
              openedTabs.push(tab);
            }}
            locale="ru"
          />,
        );
      });

      const bar = env.container.querySelector('[data-diff-proof-bar="true"]')!;
      expect(bar.getAttribute("data-proof-mode")).toBe("uncertainty");
      expect(bar.getAttribute("data-uncertainty-count")).toBe("6");

      const visibleText = bar.textContent ?? "";
      expect(visibleText).toContain("Вне плана: 2");
      expect(visibleText).toContain("Выжившие мутанты: 1");
      expect(visibleText).toContain("Непроверенные: 1");
      expect(visibleText).toContain("Правки без чтения: 1");
      expect(visibleText).toContain("Код изменился: 1");
      expect(visibleText).toContain("Только неопределённость (6)");
      expect(visibleText).not.toMatch(/\bA0\b/);
      expect(visibleText.toLowerCase()).not.toContain("hunk");
      expect(visibleText.toLowerCase()).not.toContain("stale");

      const filterBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-uncertainty-filter="true"]')!;
      expect(filterBtn.getAttribute("title")).toContain("A0 checks 4/4");
      expect(filterBtn.getAttribute("aria-pressed")).toBe("false");

      await React.act(async () => {
        filterBtn.click();
        env.container.querySelector<HTMLButtonElement>('[data-diff-proof-details-toggle="true"]')?.click();
        env.container.querySelector<HTMLButtonElement>('[data-diff-proof-open-notes="true"]')?.click();
        env.container.querySelector<HTMLButtonElement>('[data-diff-proof-open-advisor="true"]')?.click();
      });

      expect(uncertaintyClicks).toBe(1);
      expect(detailsClicks).toBe(1);
      expect(openedTabs).toEqual(["notes", "advisor"]);

      // Verify EN rendering of uncertainty preset
      await React.act(async () => {
        root.render(
          <DiffProofSummaryBar
            input={input}
            uncertaintyFilterActive
            onToggleUncertaintyFilter={() => {}}
            locale="en"
          />,
        );
      });
      const enBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-uncertainty-filter="true"]')!;
      expect(enBtn.textContent).toContain("Only uncertainty (6)");
      expect(enBtn.getAttribute("aria-pressed")).toBe("true");
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      env.cleanup();
    }
  });
});

describe("DiffContextPocket and pocket-variant panels", () => {
  it("starts collapsed by default with zero rendered content", () => {
    const html = renderToStaticMarkup(
      <DiffContextPocket
        notesCount={2}
        notesContent={<div data-test-notes="true">Notes body</div>}
        advisorContent={<div data-test-advisor="true">Advisor body</div>}
        locale="ru"
      />,
    );
    expect(html).toContain('data-diff-context-pocket="true"');
    expect(html).toContain('data-pocket-open="false"');
    expect(html).toContain('data-pocket-tab="notes"');
    expect(html).not.toContain("data-test-notes");
    expect(html).not.toContain("data-test-advisor");
  });

  it("switches notes <-> advisor tabs with IFC private wall and read-only markers, closes on Esc/click, and hosts pocket-variant panels", async () => {
    const env = createInteractiveDom();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const root = createRoot(env.container);
    const entity = makeEntity();
    const openChanges: boolean[] = [];

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffContextPocket
              defaultOpen
              defaultTab="notes"
              onOpenChange={(next) => openChanges.push(next)}
              notesCount={1}
              advisorCount={1}
              locale="ru"
              notesContent={
                <DiffHunkNotesPanel
                  entity={entity}
                  activeTarget={null}
                  diffFiles={[SAMPLE_DIFF_FILE]}
                  isLive={false}
                  onSelectLocation={() => {}}
                  notesOverride={[makeNote()]}
                  variant="pocket"
                  locale="ru"
                />
              }
              advisorContent={
                <DiffReviewSubthreadPanel
                  entity={entity}
                  activeTarget={null}
                  diffFiles={[SAMPLE_DIFF_FILE]}
                  isLive={false}
                  onSelectLocation={() => {}}
                  exchangesOverride={[makeExchange()]}
                  variant="pocket"
                  locale="ru"
                />
              }
            />
          </QueryClientProvider>,
        );
      });

      const pocket = env.container.querySelector('[data-diff-context-pocket="true"]')!;
      expect(pocket.getAttribute("data-pocket-open")).toBe("true");
      expect(pocket.getAttribute("data-pocket-tab")).toBe("notes");

      // Notes tab shows 2D IFC private wall marker and renders DiffHunkNotesPanel in pocket mode without collapsible outer header.
      const privateWall = pocket.querySelector('[data-ifc-private-wall="true"]');
      expect(privateWall?.textContent).toContain("Приватно · только команда");
      expect(pocket.querySelector('[data-advisor-readonly="true"]')).toBeNull();
      expect(pocket.querySelector('[data-hunk-notes-variant="pocket"]')).not.toBeNull();
      expect(pocket.querySelector('[data-toggle-hunk-notes="true"]')).toBeNull();
      expect(pocket.textContent).toContain("Приватная заметка команды в боковом кармане");

      // Switch to advisor tab.
      const advisorTabBtn = pocket.querySelector<HTMLButtonElement>('[data-pocket-tab-trigger="advisor"]')!;
      await React.act(async () => {
        advisorTabBtn.click();
      });

      expect(pocket.getAttribute("data-pocket-tab")).toBe("advisor");
      expect(pocket.querySelector('[data-ifc-private-wall="true"]')).toBeNull();
      const readonlyMarker = pocket.querySelector('[data-advisor-readonly="true"]');
      expect(readonlyMarker?.textContent).toContain("Только чтение · без приватных заметок");
      expect(pocket.querySelector('[data-review-subthread-variant="pocket"]')).not.toBeNull();
      expect(pocket.querySelector('[data-toggle-review-subthread="true"]')).toBeNull();
      expect(pocket.textContent).toContain("Советник подтвердил локальность изменения по серверным фактам.");

      // Switch back to notes tab.
      const notesTabBtn = pocket.querySelector<HTMLButtonElement>('[data-pocket-tab-trigger="notes"]')!;
      await React.act(async () => {
        notesTabBtn.click();
      });
      expect(pocket.getAttribute("data-pocket-tab")).toBe("notes");
      expect(pocket.querySelector('[data-ifc-private-wall="true"]')).not.toBeNull();

      // Close via Escape key.
      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
      });
      expect(openChanges).toEqual([false]);
      const collapsed = env.container.querySelector('[data-diff-context-pocket="true"]')!;
      expect(collapsed.getAttribute("data-pocket-open")).toBe("false");
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      queryClient.clear();
      env.cleanup();
    }
  });

  it("closes when clicking the close button and supports EN markers", async () => {
    const env = createInteractiveDom();
    const root = createRoot(env.container);
    let closed = false;

    try {
      await React.act(async () => {
        root.render(
          <DiffContextPocket
            defaultOpen
            defaultTab="advisor"
            onOpenChange={(next) => {
              if (!next) closed = true;
            }}
            advisorContent={<div>Advisor EN</div>}
            locale="en"
          />,
        );
      });

      const pocket = env.container.querySelector('[data-diff-context-pocket="true"]')!;
      expect(pocket.querySelector('[data-advisor-readonly="true"]')?.textContent).toContain(
        "Read-only · no private notes",
      );

      await React.act(async () => {
        pocket.querySelector<HTMLButtonElement>('[data-pocket-tab-trigger="notes"]')?.click();
      });
      expect(pocket.querySelector('[data-ifc-private-wall="true"]')?.textContent).toContain(
        "Private · team only",
      );

      await React.act(async () => {
        pocket.querySelector<HTMLButtonElement>('[data-pocket-close="true"]')?.click();
      });
      expect(closed).toBe(true);
      expect(
        env.container.querySelector('[data-diff-context-pocket="true"]')?.getAttribute("data-pocket-open"),
      ).toBe("false");
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      env.cleanup();
    }
  });
});

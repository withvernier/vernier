import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { ReviewSubthreadResponse } from "@/api/desk/review-subthread";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import type { MockDiffFile } from "@/data/mock-desk-types";
import type { EntityDiffTarget } from "@/features/stream/stream-diff-comments";
import { SUPPORTED_LOCALES } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../../test/with-window";
import { extractDiffFileHunks } from "./diff-hunk-notes-model";
import { DIFF_REVIEW_SUBTHREAD_LABELS, getDiffReviewSubthreadLabels } from "./diff-review-subthread-labels";
import {
  buildEphemeralHistory, buildReviewSubthreadRequestPayload, checkAnchorReadiness,
  formatAnchorSummary, partitionObservedFacts, resolveDefaultScopeKind,
  resolveSubthreadAnchorDraft, resolveSubthreadJumpTarget,
  type ReviewSubthreadExchange, summarizeGroundingStatus,
} from "./diff-review-subthread-model";
import { DiffReviewSubthreadPanel } from "./diff-review-subthread-panel";
import { DiffSheet } from "./diff-sheet";

const ORIGINAL_FETCH = globalThis.fetch;
afterEach(() => { globalThis.fetch = ORIGINAL_FETCH; });

const TREE_SHA = "a".repeat(40);
const PRIOR_TREE_SHA = "c".repeat(40);
const BLOB_OID = "b".repeat(40);

const SAMPLE_DIFF_FILE: MockDiffFile = {
  filePath: "internal/auth/policy.go",
  additions: 3,
  deletions: 1,
  tag: "modified",
  lines: [
    { type: "hunk", text: "@@ -1,2 +1,4 @@ package auth" },
    { type: "ctx", oldLine: 1, newLine: 1, text: "package auth" },
    { type: "ctx", oldLine: 2, newLine: 2, text: "func Allow() bool {" },
    { type: "add", newLine: 3, text: "\treturn true" },
    { type: "hunk", text: "@@ -20,2 +22,3 @@ func Deny()" },
    { type: "add", newLine: 22, text: "\treturn false" },
  ],
};

function makeResponse(overrides: Partial<ReviewSubthreadResponse> = {}): ReviewSubthreadResponse {
  return {
    anchor: {
      scope_kind: "hunk", task_id: "task-1224", task_key: "VRN-1224", part: "R2", repo: "vernier",
      request_id: 3155, tree_sha: TREE_SHA, file_path: "internal/auth/policy.go", blob_oid: BLOB_OID,
      hunk_header: "@@ -1,2 +1,4 @@ package auth", line_key: "internal/auth/policy.go:1",
    },
    ephemeral: true, read_only: true, zero_tool_verified: true, private_notes_excluded: true, executed: true, profile_id: "claude",
    summary: "Правка в Allow() подтверждена FactSheet и EpisodeTrace без слепых правок.",
    observed_facts: [
      { id: "F1", epistemic_class: "observed_fact", source: "fact_sheet", anchor: TREE_SHA, statement: "FactSheet: files=1, unwired_exports=0, breaking_surface=false.", cited: true },
      { id: "F2", epistemic_class: "observed_fact", source: "hunk_provenance", anchor: "internal/auth/policy.go", statement: "HunkProvenance: classification=agent_observed.", cited: false },
    ],
    agent_hypotheses: [{ epistemic_class: "agent_hypothesis", statement: "Изменение выглядит локальным и согласуется с тестами Evaluator.", grounded_by: ["F1"], confidence_note: "grounded" }],
    unknowns: [{ topic: "run_write_blob_snapshot", status: "not_observed", reason: "Снимки Уровня 1 не зафиксированы для данного запуска.", source: "server" }],
    grounding_status: { evaluator: "observed", episode_trace: "observed", fact_sheet: "observed", git_snapshot: "observed", hunk_provenance: "observed", write_blob_snapshot: "not_observed" },
    ...overrides,
  };
}

function makeEntity(): StreamEntity {
  return {
    id: "VRN-1224", code: "VRN-1224", number: 1224, title: "Read-only Review Subthread in DiffSheet",
    kind: "work", level: "L2", risk: "medium", riskReason: "", origin: "internal", isPending: true,
    state: "results_due", unread: false, time: "02:15", author: "Agent", summary: "Phase 3.2 UI",
    branch: "coord/vrn-1224-r2", parentTaskId: null, part: "R2", paths: ["internal/auth/policy.go"],
    unblocks: [], openspecFiles: [], runs: [], inputChecks: [], letters: [], timeline: [],
    markdownBody: "", hasConversation: false, hasDiff: true,
    parts: [{ key: "R2", text: "Review Subthread UI", state: "pending", paths: ["internal/auth/policy.go"], requiredChecks: [] }],
    history: [
      {
        id: 3155, key: "R2", decision: "", at: "02:15", reason: "rev2", repo: "vernier", baseSha: "1111111", commitSha: "2222222",
        gitSnapshot: { repo: "vernier", headSha: "2222222", treeSha: TREE_SHA, fileBlobs: { "internal/auth/policy.go": BLOB_OID } },
      },
      {
        id: 3140, key: "R2", decision: "return", at: "01:40", reason: "rev1", repo: "vernier", baseSha: "1111111", commitSha: "1999999",
        gitSnapshot: { repo: "vernier", headSha: "1999999", treeSha: PRIOR_TREE_SHA, fileBlobs: { "internal/auth/policy.go": "d".repeat(40) } },
      },
    ],
  };
}

function createInteractiveDom() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", { url: "http://127.0.0.1:8791/" });
  const raf = (cb: FrameRequestCallback) => { cb(0); return 1; };
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = () => {};
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true, window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement, HTMLInputElement: dom.window.HTMLInputElement,
    HTMLTextAreaElement: dom.window.HTMLTextAreaElement, HTMLSelectElement: dom.window.HTMLSelectElement,
    Node: dom.window.Node, Element: dom.window.Element, Event: dom.window.Event, MouseEvent: dom.window.MouseEvent,
    KeyboardEvent: dom.window.KeyboardEvent, CustomEvent: dom.window.CustomEvent, MutationObserver: dom.window.MutationObserver,
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    requestAnimationFrame: raf, cancelAnimationFrame: () => {},
  });
  return {
    container: dom.window.document.getElementById("root") as HTMLDivElement,
    cleanup: () => { restore(); dom.window.close(); },
  };
}

function setControlValue(el: HTMLTextAreaElement | HTMLInputElement | HTMLSelectElement | null, value: string) {
  if (!el) throw new Error("Expected form control element");
  const descriptor = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value");
  descriptor?.set?.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
}

async function flush() {
  await React.act(async () => {
    await Promise.resolve();
    await new Promise((resolve) => setTimeout(resolve, 10));
  });
}

function installDiffSheetFetchMock() {
  const calls: Array<{ url: string; method?: string; body: Record<string, unknown> }> = [];
  const state = { nextStatus: 200 };
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
    if (url.includes("/hunk-notes")) {
      return new Response(JSON.stringify({ task_id: "task-1224", confidentiality: "private", notes: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    }
    if (url.includes("/review-subthread")) {
      calls.push({ url, method: init?.method, body });
      if (state.nextStatus !== 200) {
        return new Response(JSON.stringify({ detail: `status-${state.nextStatus}` }), { status: state.nextStatus, headers: { "Content-Type": "application/json" } });
      }
      const scope = (body.scope_kind as "hunk" | "file" | "decision_delta") ?? "hunk";
      return new Response(JSON.stringify(makeResponse({
        executed: !body.dry_run,
        anchor: {
          scope_kind: scope, task_key: "VRN-1224", request_id: Number(body.request_id) || 3155,
          compare_request_id: body.compare_request_id ? Number(body.compare_request_id) : undefined,
          tree_sha: TREE_SHA,
          file_path: typeof body.file_path === "string" ? body.file_path : undefined,
          hunk_header: typeof body.hunk_header === "string" ? body.hunk_header : undefined,
          line_key: typeof body.line_key === "string" ? body.line_key : undefined,
        },
        summary: body.dry_run ? "Режим dry_run: только серверные факты." : `Ответ советника (${scope}): проверено по FactSheet.`,
      })), { status: 200, headers: { "Content-Type": "application/json" } });
    }
    return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
  }) as unknown as typeof fetch;
  return { calls, state };
}

function createSeededQueryClient() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } } });
  qc.setQueryData(getGetTaskDetailQueryKey("VRN-1224"), {});
  qc.setQueryData(getGetGitDiffQueryKey({ repo: "vernier", base: PRIOR_TREE_SHA, head: TREE_SHA }), {
    files: [{
      path: "internal/auth/policy.go", status: "modified", additions: 2, deletions: 0,
      patch: "@@ -1,2 +1,4 @@ package auth\n package auth\n func Allow() bool {\n+\treturn true\n }",
    }],
  });
  return qc;
}

describe("9-locale dictionary completeness for Review Subthread", () => {
  it("provides complete non-empty labels for all 9 supported locales", () => {
    const expected = SUPPORTED_LOCALES.map((l) => l.code).sort();
    expect(Object.keys(DIFF_REVIEW_SUBTHREAD_LABELS).sort()).toEqual(expected);
    for (const meta of SUPPORTED_LOCALES) {
      const dict = getDiffReviewSubthreadLabels(meta.code);
      for (const value of Object.values(dict)) expect(value.trim().length).toBeGreaterThan(0);
    }
  });
});

describe("diff-review-subthread-model anchor, history, and grounding helpers", () => {
  it("resolves hunk, file, and decision_delta drafts and builds clean API payloads", () => {
    const hunks = extractDiffFileHunks(SAMPLE_DIFF_FILE);
    const deltaTarget: EntityDiffTarget = {
      id: "since-decision:3155:3140", label: "R2 · Δ", kind: "decision_delta", partKey: "R2",
      requestId: 3155, priorDecisionRequestId: 3140, repo: "vernier", base: PRIOR_TREE_SHA,
      head: TREE_SHA, treeSha: TREE_SHA, currentFileBlobs: { "internal/auth/policy.go": BLOB_OID },
    };

    expect(resolveDefaultScopeKind(deltaTarget, [SAMPLE_DIFF_FILE])).toBe("decision_delta");
    expect(resolveDefaultScopeKind({ ...deltaTarget, kind: "history" }, [SAMPLE_DIFF_FILE])).toBe("hunk");

    const hunkDraft = resolveSubthreadAnchorDraft({
      scopeKind: "hunk", activeTarget: deltaTarget, filePath: "internal/auth/policy.go", hunks, selectedHunkId: hunks[0].id,
    });
    expect(checkAnchorReadiness(hunkDraft)).toEqual({ ok: true });
    expect(buildReviewSubthreadRequestPayload({
      draft: hunkDraft, question: "Почему изменена Allow()?", exchanges: [], hunkFingerprint: "e".repeat(64),
    })).toEqual({
      scope_kind: "hunk", part: "R2", request_id: 3155, repo: "vernier", tree_sha: TREE_SHA,
      file_path: "internal/auth/policy.go", blob_oid: BLOB_OID,
      hunk_header: "@@ -1,2 +1,4 @@ package auth", line_key: "internal/auth/policy.go:1",
      hunk_fingerprint: "e".repeat(64), question: "Почему изменена Allow()?",
    });

    const deltaDraft = resolveSubthreadAnchorDraft({
      scopeKind: "decision_delta", activeTarget: deltaTarget, filePath: "", hunks, selectedHunkId: "",
    });
    expect(checkAnchorReadiness(deltaDraft)).toEqual({ ok: true });
    expect(buildReviewSubthreadRequestPayload({ draft: deltaDraft, question: "Что изменилось?", exchanges: [] })).toEqual({
      scope_kind: "decision_delta", part: "R2", request_id: 3155, compare_request_id: 3140,
      repo: "vernier", tree_sha: TREE_SHA, question: "Что изменилось?",
    });

    expect(checkAnchorReadiness({ scopeKind: "hunk", filePath: "a.go", requestId: undefined, treeSha: "short" })).toEqual({ ok: false, reason: "missing_snapshot" });
    expect(checkAnchorReadiness({ scopeKind: "file", filePath: "", requestId: 3155, treeSha: TREE_SHA })).toEqual({ ok: false, reason: "missing_file" });
  });

  it("builds bounded ephemeral history skipping dry_run turns and summarizes grounding/facts/jumps", () => {
    const exchanges: ReviewSubthreadExchange[] = [
      { id: "ex-1", question: "Preview only", dryRun: true, response: makeResponse({ executed: false, summary: "Dry run" }), createdAt: "2026-12-26T02:00:00Z" },
      { id: "ex-2", question: "Check provenance", dryRun: false, response: makeResponse({ executed: true, summary: "Observed by EpisodeTrace." }), createdAt: "2026-12-26T02:01:00Z" },
    ];
    expect(buildEphemeralHistory(exchanges)).toEqual([
      { role: "operator", text: "Check provenance" },
      { role: "advisor", text: "Observed by EpisodeTrace." },
    ]);

    const grounding = summarizeGroundingStatus(makeResponse().grounding_status);
    expect(grounding.map((g) => g.key)).toEqual([
      "git_snapshot", "fact_sheet", "episode_trace", "write_blob_snapshot", "hunk_provenance", "evaluator",
    ]);
    expect(grounding.find((g) => g.key === "write_blob_snapshot")?.observed).toBe(false);

    const partitioned = partitionObservedFacts(makeResponse().observed_facts);
    expect(partitioned.cited.map((f) => f.id)).toEqual(["F1"]);
    expect(partitioned.uncited.map((f) => f.id)).toEqual(["F2"]);
    expect(formatAnchorSummary({ scope_kind: "decision_delta", request_id: 3155, compare_request_id: 3140 }, "Весь файл")).toBe("decision_delta #3140 → #3155");
    expect(resolveSubthreadJumpTarget(makeResponse().anchor, [SAMPLE_DIFF_FILE])).toEqual({ filePath: "internal/auth/policy.go", lineNum: 1 });
  });
});

describe("DiffReviewSubthreadPanel visual separation and DiffSheet integration", () => {
  it("renders read-only advisor boundary, observed_fact vs agent_hypothesis vs not_observed in SSR", () => {
    const exchange: ReviewSubthreadExchange = {
      id: "ex-ssr", question: "Есть ли риски в Allow()?", dryRun: false, response: makeResponse(), createdAt: "2026-12-26T02:15:00Z",
    };
    const html = renderToStaticMarkup(
      <DiffReviewSubthreadPanel
        entity={makeEntity()} activeTarget={null} diffFiles={[SAMPLE_DIFF_FILE]} isLive={false}
        onSelectLocation={() => {}} exchangesOverride={[exchange]} defaultExpanded locale="ru"
      />,
    );
    expect(html).toContain('data-diff-review-subthread-panel="true"');
    expect(html).toContain('data-review-subthread-mode="read-only-advisor"');
    expect(html).toContain('data-review-subthread-private-excluded="true"');
    expect(html).toContain('data-review-subthread-readonly-badge="true"');
    expect(html).toContain('data-review-subthread-ephemeral-badge="true"');
    expect(html).toContain('data-review-subthread-isolation-banner="true"');
    expect(html).toContain('data-epistemic-class="observed_fact"');
    expect(html).toContain('data-epistemic-class="agent_hypothesis"');
    expect(html).toContain('data-review-subthread-unknown-status="not_observed"');
    expect(html).toContain("FactSheet");
    expect(html).toContain("EpisodeTrace");
    expect(html).toContain("HunkProvenance");
    expect(html).toContain("border-l-l2-bar");
  });

  it("integrates into DiffSheet alongside private hunk notes, runs dry_run, hunk, and decision_delta queries, and handles 403/503", async () => {
    const env = createInteractiveDom();
    const { calls, state } = installDiffSheetFetchMock();
    const root = createRoot(env.container);
    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={createSeededQueryClient()}>
            <DiffSheet
              entity={makeEntity()} isLive remarks={[]}
              onAddCodeRemark={() => {}} onDeleteRemark={() => {}} onOpenSpecSheet={() => {}} onCloseSheet={() => {}}
            />
          </QueryClientProvider>,
        );
      });
      await flush();

      // Context pocket starts collapsed; open Notes first to verify IFC private wall, then switch to Advisor tab.
      expect(env.container.querySelector('[data-diff-context-pocket="true"]')?.getAttribute("data-pocket-open")).toBe("false");
      await React.act(async () => {
        env.container.querySelector<HTMLButtonElement>('[data-diff-proof-open-notes="true"]')?.click();
      });
      await flush();
      expect(env.container.querySelector('[data-ifc-private-wall="true"]')).not.toBeNull();
      expect(env.container.querySelector('[data-hunk-notes-variant="pocket"]')).not.toBeNull();

      await React.act(async () => {
        env.container.querySelector<HTMLButtonElement>('[data-pocket-tab-trigger="advisor"]')?.click();
      });
      await flush();

      const subthreadPanel = env.container.querySelector("[data-diff-review-subthread-panel]")!;
      expect(env.container.querySelector('[data-advisor-readonly="true"]')).not.toBeNull();
      expect(subthreadPanel.getAttribute("data-review-subthread-variant")).toBe("pocket");
      expect(subthreadPanel.getAttribute("data-review-subthread-mode")).toBe("read-only-advisor");
      expect(subthreadPanel.getAttribute("data-review-subthread-private-excluded")).toBe("true");

      const qInput = subthreadPanel.querySelector("[data-review-subthread-question-input]") as HTMLTextAreaElement;
      const dryRunBtn = subthreadPanel.querySelector("[data-review-subthread-dry-run]") as HTMLButtonElement;
      const submitBtn = subthreadPanel.querySelector("[data-review-subthread-submit]") as HTMLButtonElement;

      await React.act(async () => { setControlValue(qInput, "Покажи факты по decision_delta"); });
      await React.act(async () => { dryRunBtn.click(); });
      await flush();
      expect(calls[0].body.scope_kind).toBe("decision_delta");
      expect(calls[0].body.compare_request_id).toBe(3140);
      expect(calls[0].body.dry_run).toBe(true);

      await React.act(async () => { (subthreadPanel.querySelector("[data-review-subthread-scope='hunk']") as HTMLButtonElement).click(); });
      await flush();
      await React.act(async () => { setControlValue(qInput, "Есть ли blind_edit по этому hunk?"); });
      await React.act(async () => { submitBtn.click(); });
      await flush();
      expect(calls[1].body.scope_kind).toBe("hunk");
      expect(calls[1].body.file_path).toBe("internal/auth/policy.go");
      expect(calls[1].body.history).toBeUndefined();

      await React.act(async () => { (subthreadPanel.querySelector("[data-review-subthread-toggle-facts]") as HTMLButtonElement).click(); });
      expect(subthreadPanel.querySelector("[data-observed-fact-id='F2']")).not.toBeNull();

      await React.act(async () => { setControlValue(qInput, "Нужна ли доп. проверка?"); });
      await React.act(async () => { submitBtn.click(); });
      await flush();
      expect(calls[2].body.history).toEqual([
        { role: "operator", text: "Есть ли blind_edit по этому hunk?" },
        { role: "advisor", text: "Ответ советника (hunk): проверено по FactSheet." },
      ]);

      state.nextStatus = 503;
      await React.act(async () => { setControlValue(qInput, "Проверка 503"); });
      await React.act(async () => { submitBtn.click(); });
      await flush();
      expect(subthreadPanel.querySelector("[data-review-subthread-unavailable]")).not.toBeNull();

      state.nextStatus = 403;
      await React.act(async () => { submitBtn.click(); });
      await flush();
      expect(subthreadPanel.querySelector("[data-review-subthread-access-denied]")).not.toBeNull();

      await React.act(async () => { (subthreadPanel.querySelector("[data-review-subthread-clear]") as HTMLButtonElement).click(); });
      await flush();
      expect(subthreadPanel.querySelectorAll("[data-review-subthread-exchange]")).toHaveLength(0);
    } finally {
      await React.act(async () => { root.unmount(); });
      env.cleanup();
    }
  });

  it("renders flat pocket variant without outer collapsible header or duplicate isolation banner", () => {
    const exchange: ReviewSubthreadExchange = {
      id: "ex-pocket", question: "Проверка в кармане?", dryRun: false, response: makeResponse(), createdAt: "2026-12-26T02:20:00Z",
    };
    const html = renderToStaticMarkup(
      <DiffReviewSubthreadPanel
        entity={makeEntity()} activeTarget={null} diffFiles={[SAMPLE_DIFF_FILE]} isLive={false}
        onSelectLocation={() => {}} exchangesOverride={[exchange]} variant="pocket" locale="ru"
      />,
    );
    expect(html).toContain('data-review-subthread-variant="pocket"');
    expect(html).toContain('data-review-subthread-body="true"');
    expect(html).not.toContain('data-toggle-review-subthread="true"');
    expect(html).not.toContain('data-review-subthread-isolation-banner="true"');
    expect(html).toContain("Проверка в кармане?");
  });
});

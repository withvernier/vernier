import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { ProvenanceReport } from "@/api/desk/hunk-provenance";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import type { DiffLineAnnotationsByFile } from "@/components/ui/code-diff";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../../test/with-window";
import { mergeProvenanceAndMutationAnnotations } from "./diff-provenance-sheet-hook";
import { DiffSheet } from "./diff-sheet";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
});

const BASE_SHA = "b".repeat(40);
const HEAD_SHA = "a".repeat(40);

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-1248",
    code: "VRN-1248",
    number: 1248,
    title: "Wire HunkProvenance into DiffSheet",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "results_due",
    unread: false,
    time: "14:00",
    author: "Agent",
    summary: "Phase 2.2b UI wiring",
    branch: "submit/vrn-1248-r1",
    parentTaskId: null,
    part: "R1",
    paths: ["internal/desk/api_provenance.go", "internal/desk/manual.go"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      {
        key: "R1",
        text: "Wire provenance",
        state: "pending",
        paths: ["internal/desk/api_provenance.go", "internal/desk/manual.go"],
        requiredChecks: [],
      },
    ],
    runs: [],
    inputChecks: [],
    history: [
      {
        id: 3210,
        key: "R1",
        decision: "approve",
        at: "14:00",
        reason: "auto",
        repo: "vernier",
        baseSha: BASE_SHA,
        commitSha: HEAD_SHA,
      },
    ],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: true,
    ...overrides,
  };
}

function makeSeededQueryClient(): QueryClient {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
  });
  queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-1248"), {});
  queryClient.setQueryData(
    getGetGitDiffQueryKey({ repo: "vernier", base: BASE_SHA, head: HEAD_SHA }),
    {
      files: [
        {
          path: "internal/desk/api_provenance.go",
          status: "modified",
          additions: 4,
          deletions: 1,
          patch: "@@ -10,2 +10,5 @@ func serveProvenance()\n+\treturn resp, nil\n",
        },
        {
          path: "internal/desk/manual.go",
          status: "modified",
          additions: 2,
          deletions: 0,
          patch: "@@ -1,1 +1,3 @@ package desk\n+// unobserved manual edit\n",
        },
      ],
    },
  );
  return queryClient;
}

const FULL_PROVENANCE_REPORT: ProvenanceReport = {
  epistemic: "observed_fact",
  coverage: "full",
  run_id: 2272,
  has_unobserved_diff: true,
  unobserved_paths: ["internal/desk/manual.go"],
  summary: {
    total_files: 2,
    agent_observed: 1,
    blind_edit: 0,
    carried_over: 0,
    human_direct: 0,
    unobserved_diff: 1,
    not_observed: 0,
  },
  files: [
    {
      path: "internal/desk/api_provenance.go",
      label: "agent_observed",
      epistemic: "observed_fact",
      reason: "blob_snapshot_matched",
      run_id: 2272,
      hunks: [],
    },
    {
      path: "internal/desk/manual.go",
      label: "unobserved_diff",
      epistemic: "observed_fact",
      reason: "no_observed_write_event",
      run_id: 2272,
      hunks: [
        {
          path: "internal/desk/manual.go",
          hunk_header: "@@ -1,1 +1,3 @@ package desk",
          hunk_fingerprint: "deadbeef".repeat(8),
          label: "unobserved_diff",
          epistemic: "observed_fact",
          reason: "no_observed_write_event",
          run_id: 2272,
        },
      ],
    },
  ],
};

const DEGRADED_PROVENANCE_REPORT: ProvenanceReport = {
  epistemic: "not_observed",
  coverage: "partial",
  run_id: 2272,
  has_unobserved_diff: false,
  unobserved_paths: [],
  summary: {
    total_files: 2,
    agent_observed: 0,
    blind_edit: 0,
    carried_over: 0,
    human_direct: 0,
    unobserved_diff: 0,
    not_observed: 2,
  },
  files: [
    {
      path: "internal/desk/api_provenance.go",
      label: "not_observed",
      epistemic: "not_observed",
      reason: "incomplete_trace_coverage",
      run_id: 2272,
      hunks: [],
    },
  ],
};

function noop() {}

describe("DiffSheet HunkProvenance wiring", () => {
  it("renders summary strip and unobserved diff signals inside DiffSheet", () => {
    const queryClient = makeSeededQueryClient();
    const html = renderToStaticMarkup(
      <QueryClientProvider client={queryClient}>
        <DiffSheet
          entity={makeEntity()}
          isLive
          remarks={[]}
          provenanceReport={FULL_PROVENANCE_REPORT}
          onAddCodeRemark={noop}
          onDeleteRemark={noop}
          onOpenSpecSheet={noop}
          onCloseSheet={noop}
        />
      </QueryClientProvider>,
    );

    expect(html).toContain('data-provenance-summary="observed_fact"');
    expect(html).toContain('data-provenance-coverage="full"');
    expect(html).toContain('data-provenance-unobserved-alert="true"');
    expect(html).toContain('data-provenance-unobserved-file="internal/desk/manual.go"');
    expect(html).toContain('data-diff-provenance-unobserved="1"');
  });

  it("renders honest not_observed degradation without false unobserved alert", () => {
    const queryClient = makeSeededQueryClient();
    const html = renderToStaticMarkup(
      <QueryClientProvider client={queryClient}>
        <DiffSheet
          entity={makeEntity()}
          isLive
          remarks={[]}
          provenanceReport={DEGRADED_PROVENANCE_REPORT}
          onAddCodeRemark={noop}
          onDeleteRemark={noop}
          onOpenSpecSheet={noop}
          onCloseSheet={noop}
        />
      </QueryClientProvider>,
    );

    expect(html).toContain('data-provenance-summary="not_observed"');
    expect(html).toContain('data-provenance-degraded="true"');
    expect(html).toContain('data-diff-provenance-coverage="partial"');
    expect(html).not.toContain('data-provenance-unobserved-alert="true"');
  });

  it("merges mutation and provenance line annotations without dropping either kind", () => {
    const mutationMap: DiffLineAnnotationsByFile = new Map([
      [
        "internal/desk/manual.go",
        new Map([
          [
            2,
            [
              {
                id: "mut:1",
                label: "Mutant survived",
                tone: "danger",
                kind: "mutation",
              },
            ],
          ],
        ]),
      ],
    ]);
    const provMap: DiffLineAnnotationsByFile = new Map([
      [
        "internal/desk/manual.go",
        new Map([
          [
            2,
            [
              {
                id: "prov:1",
                label: "Unobserved diff",
                tone: "danger",
                kind: "provenance",
              },
            ],
          ],
        ]),
      ],
    ]);

    const merged = mergeProvenanceAndMutationAnnotations(mutationMap, provMap);
    expect(merged).not.toBeNull();
    const lineEntries = merged?.get("internal/desk/manual.go")?.get(2) ?? [];
    expect(lineEntries.map((e) => e.id)).toEqual(["mut:1", "prov:1"]);
    expect(mergeProvenanceAndMutationAnnotations(new Map(), new Map())).toBeNull();
  });

  it("fetches GET /api/reviews/{id}/provenance in live mode and renders provenance summary", async () => {
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
      url: "http://127.0.0.1:8791/",
    });
    const restore = overrideGlobals({
      window: dom.window as unknown as Window & typeof globalThis,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      Node: dom.window.Node,
      Element: dom.window.Element,
      MouseEvent: dom.window.MouseEvent,
      KeyboardEvent: dom.window.KeyboardEvent,
    });

    const seenUrls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      seenUrls.push(url);
      if (url.includes("/api/reviews/3210/provenance")) {
        return new Response(
          JSON.stringify({
            rev: 12250,
            task_id: "task-1248",
            task: "VRN-1248",
            request_id: 3210,
            part: "R1",
            has_snapshot: true,
            provenance: FULL_PROVENANCE_REPORT,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({ notes: [], task_id: "task-1248" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;

    const queryClient = makeSeededQueryClient();
    const container = dom.window.document.getElementById("root");
    if (!container) throw new Error("root container missing");
    const root = createRoot(container);

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffSheet
              entity={makeEntity()}
              isLive
              remarks={[]}
              onAddCodeRemark={noop}
              onDeleteRemark={noop}
              onOpenSpecSheet={noop}
              onCloseSheet={noop}
            />
          </QueryClientProvider>,
        );
      });

      for (let i = 0; i < 20; i += 1) {
        if (container.innerHTML.includes('data-provenance-summary="observed_fact"')) break;
        await new Promise((r) => setTimeout(r, 25));
      }

      expect(seenUrls.some((u) => u.includes("/api/reviews/3210/provenance"))).toBe(true);
      expect(container.innerHTML).toContain('data-provenance-summary="observed_fact"');
      expect(container.innerHTML).toContain('data-diff-provenance-unobserved="1"');
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      queryClient.clear();
      restore();
    }
  });
});

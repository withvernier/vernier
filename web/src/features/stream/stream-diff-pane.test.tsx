import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { JSDOM } from "jsdom";
import {
  getCheckPreparedCommitQueryKey,
  getGetGitDiffQueryKey,
  getGetStateQueryKey,
  getGetTaskDetailQueryKey,
} from "@/api/generated/desk";
import { CodeDiffCard } from "@/components/ui/code-diff";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { DiffSheet } from "@/features/desk/sheets/diff-sheet";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../test/with-window";
import { computeEffectivePlanCheck } from "./stream-diff-data";
import { findFocusedDiffFile } from "./stream-diff-file-list";
import {
  buildDiffCommentsByFile,
  type DiffFocusTarget,
  type EntityDiffTarget,
  StreamDiffPane,
  type UnifiedRemark,
} from "./stream-diff-pane";

const sampleFile: MockDiffFile = {
  filePath: "internal/desk/work_submit.go",
  additions: 2,
  deletions: 0,
  tag: "modified",
  lines: [
    { type: "hunk", text: "@@ -70,2 +70,4 @@" },
    { type: "ctx", oldLine: 70, newLine: 70, text: "func applyVerdict() {" },
    { type: "add", newLine: 71, text: "  saveDiffComments()" },
  ],
};

describe("StreamDiffPane inline diff comments", () => {
  it("merges persisted server comments (read-only + sha) with draft remarks and resolves line keys by line number", () => {
    const entity = {
      code: "VRN-310",
      history: [
        {
          id: 601,
          key: "R1",
          decision: "return",
          at: "12:00",
          reason: "Доработать",
          commitSha: "abcdef1234567890",
          diffComments: [
            {
              id: 9,
              filePath: "internal/desk/work_submit.go",
              lineNumber: 71,
              commitSha: "abcdef1234567890",
              body: "Сохранить в review_diff_comment",
              author: "Вы",
            },
          ],
        },
      ],
    } as unknown as StreamEntity;

    const target: EntityDiffTarget = {
      id: "hist:601:R1",
      label: "R1",
      kind: "history",
      partKey: "R1",
      requestId: 601,
      head: "abcdef1234567890",
    };
    const drafts: UnifiedRemark[] = [
      {
        id: "draft-1",
        source: "code",
        anchor: "internal/desk/work_submit.go:70",
        filePath: "internal/desk/work_submit.go",
        lineNum: 70,
        lineKey: "internal/desk/work_submit.go:1",
        commitSha: "abcdef1234567890",
        note: "Черновик нового комментария",
      },
    ];

    const byFile = buildDiffCommentsByFile(drafts, entity, target, [sampleFile]);
    const list = byFile["internal/desk/work_submit.go"];
    expect(list).toHaveLength(2);
    expect(list[0]).toEqual({
      id: "srv-9",
      filePath: "internal/desk/work_submit.go",
      lineKey: "internal/desk/work_submit.go:2",
      lineNumber: 71,
      commitSha: "abcdef1234567890",
      readOnly: true,
      author: "Вы",
      time: "возврат",
      text: "Сохранить в review_diff_comment",
    });
    expect(list[1]).toEqual({
      id: "draft-1",
      filePath: "internal/desk/work_submit.go",
      lineKey: "internal/desk/work_submit.go:1",
      lineNumber: 70,
      commitSha: "abcdef1234567890",
      author: "Вы",
      time: "черновик",
      text: "Черновик нового комментария",
    });

    const html = renderToStaticMarkup(
      <CodeDiffCard
        filePath={sampleFile.filePath}
        additions={sampleFile.additions}
        deletions={sampleFile.deletions}
        lines={sampleFile.lines}
        comments={list}
        onDeleteComment={() => {}}
      />,
    );
    expect(html).toContain("Сохранить в review_diff_comment");
    expect(html).toContain("abcdef1");
    expect(html).toContain("возврат");
    expect(html).not.toContain("возврат A3");
    // Exactly one delete button (for the draft comment; persisted readOnly comment has none).
    expect(html.match(/aria-label="Удалить замечание"/g)?.length).toBe(1);
  });
});

describe("findFocusedDiffFile and computeEffectivePlanCheck", () => {
  it("matches normalized exact paths and segment boundaries without substring false positives", () => {
    const files: MockDiffFile[] = [
      { ...sampleFile, filePath: "pkg/bar_foo.go" },
      { ...sampleFile, filePath: "pkg/foo.go" },
      { ...sampleFile, filePath: "./web/src/dir/item.ts" },
    ];
    expect(findFocusedDiffFile(files, "foo.go")?.filePath).toBe("pkg/foo.go");
    expect(findFocusedDiffFile([files[0]], "foo.go")).toBeUndefined();
    expect(findFocusedDiffFile(files, "web/src/dir/item.ts")?.filePath).toBe(
      "./web/src/dir/item.ts",
    );
    expect(findFocusedDiffFile(files, "web/src/dir/")?.filePath).toBe("./web/src/dir/item.ts");
  });

  it("enforces strict planned-path matching without wildcard-to-empty bypass", () => {
    const files: MockDiffFile[] = [
      { ...sampleFile, filePath: "internal/desk/a.go" },
      { ...sampleFile, filePath: "internal/desk/b.go" },
    ];
    const checkStar = computeEffectivePlanCheck({
      activeTarget: { id: "hist:1:R1", label: "R1", kind: "history", head: "1111111" },
      activePartPaths: ["*"],
      entityPaths: [],
      rawDiffFiles: files,
    });
    expect(checkStar?.outside).toEqual(["internal/desk/a.go", "internal/desk/b.go"]);

    const checkNoSlash = computeEffectivePlanCheck({
      activeTarget: { id: "hist:1:R1", label: "R1", kind: "history", head: "1111111" },
      activePartPaths: ["internal/desk"],
      entityPaths: [],
      rawDiffFiles: files,
    });
    expect(checkNoSlash?.outside).toEqual(["internal/desk/a.go", "internal/desk/b.go"]);
  });
});

function createDiffTestDom() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const scrolled: string[] = [];
  const origScrollIntoView = dom.window.HTMLElement.prototype.scrollIntoView;
  dom.window.HTMLElement.prototype.scrollIntoView = function scrollSpy(this: HTMLElement) {
    const label =
      this.getAttribute("data-line-num") ??
      this.querySelector("[data-code-diff-path]")?.getAttribute("data-code-diff-path") ??
      this.textContent?.slice(0, 60) ??
      "";
    scrolled.push(label);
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
    container: dom.window.document.getElementById("root") as HTMLDivElement,
    scrolled,
    cleanup: () => {
      dom.window.HTMLElement.prototype.scrollIntoView = origScrollIntoView;
      restore();
      dom.window.close();
    },
  };
}

function makeTwoRevisionEntity(): StreamEntity {
  return {
    id: "VRN-825",
    code: "VRN-825",
    number: 825,
    title: "DiffSheet revision sync",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "results_due",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "Sync revisions and focus",
    branch: "main",
    parentTaskId: null,
    part: "R1",
    paths: ["internal/desk/a.go"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      {
        key: "R1",
        text: "Allowed file A",
        state: "pending",
        paths: ["internal/desk/a.go"],
        requiredChecks: [],
      },
    ],
    runs: [],
    inputChecks: [],
    history: [
      {
        id: 101,
        key: "R1",
        decision: "return",
        at: "12:00",
        reason: "rev1",
        baseSha: "1111111",
        commitSha: "aaaaaaa",
      },
      {
        id: 102,
        key: "R1",
        decision: "",
        at: "12:05",
        reason: "rev2",
        baseSha: "1111111",
        commitSha: "bbbbbbb",
      },
    ],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: true,
  };
}

function makeSeededQueryClient() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
  });
  client.setQueryData(getGetTaskDetailQueryKey("VRN-825"), {});
  client.setQueryData(
    getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "aaaaaaa" }),
    {
      files: [
        {
          path: "internal/desk/a.go",
          status: "modified",
          additions: 1,
          deletions: 0,
          patch: "@@ -1,1 +1,2 @@\n package desk\n+const A = 1",
        },
      ],
    },
  );
  client.setQueryData(
    getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "bbbbbbb" }),
    {
      files: [
        {
          path: "internal/desk/b.go",
          status: "modified",
          additions: 1,
          deletions: 0,
          patch: "@@ -1,1 +1,2 @@\n package desk\n+const B = 2",
        },
      ],
    },
  );
  return client;
}

describe("DiffSheet revision switch, focus navigation, and serverPlanCheck regression", () => {
  it("syncs DiffFlowOutline and DiffDriftBanner on revision switch, preserves rev 2 on local click, and accepts subsequent external focusTarget", async () => {
    const env = createDiffTestDom();
    const queryClient = makeSeededQueryClient();
    const entity = makeTwoRevisionEntity();
    const root = createRoot(env.container);

    const renderSheet = async (focusTarget?: DiffFocusTarget) => {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffSheet
              entity={entity}
              isLive
              remarks={[]}
              focusTarget={focusTarget}
              onAddCodeRemark={() => {}}
              onDeleteRemark={() => {}}
              onOpenSpecSheet={() => {}}
              onCloseSheet={() => {}}
            />
          </QueryClientProvider>,
        );
      });
    };

    try {
      await renderSheet({
        partKey: "R1",
        commitSha: "aaaaaaa",
        requestId: 101,
        filePath: "internal/desk/a.go",
        lineNum: 2,
        seq: 1,
      });

      // Rev 1 is quiet_green: proof bar starts collapsed without banner sandwich; expand Details to inspect outline & drift banner.
      expect(env.container.querySelector('[data-diff-proof-bar="true"]')?.getAttribute("data-proof-mode")).toBe("quiet_green");
      expect(env.container.querySelector('[data-diff-drift-banner]')).toBeNull();
      await React.act(async () => {
        env.container.querySelector<HTMLButtonElement>('[data-diff-proof-details-toggle="true"]')?.click();
      });

      const outlineToggle = env.container.querySelector<HTMLButtonElement>(
        "[data-diff-flow-outline] button[aria-expanded]",
      );
      expect(outlineToggle?.getAttribute("aria-expanded")).toBe("false");
      await React.act(async () => {
        outlineToggle?.click();
      });
      expect(env.container.querySelector('[data-flow-file="internal/desk/a.go"]')).not.toBeNull();
      expect(env.container.querySelector('[data-flow-file="internal/desk/b.go"]')).toBeNull();
      expect(
        env.container.querySelector('[data-diff-drift-banner]')?.getAttribute("data-diff-drift-banner"),
      ).toBe("success");

      // Switch to revision 2 (which modifies out-of-plan internal/desk/b.go).
      const pills = Array.from(env.container.querySelectorAll<HTMLButtonElement>("[data-diff-target-pill]"));
      expect(pills).toHaveLength(2);
      await React.act(async () => {
        pills[1].click();
      });

      expect(env.container.querySelector('[data-flow-file="internal/desk/b.go"]')).not.toBeNull();
      expect(env.container.querySelector('[data-flow-file="internal/desk/a.go"]')).toBeNull();
      expect(
        env.container.querySelector('[data-diff-drift-banner]')?.getAttribute("data-diff-drift-banner"),
      ).toBe("warning");
      expect(env.container.querySelector('[data-plan-check-badge]')).toBeNull();

      // Click B.go in DiffFlowOutline: must stay on rev 2 (not jump back to rev 1).
      env.scrolled.length = 0;
      const bButton = env.container.querySelector<HTMLButtonElement>(
        '[data-flow-file="internal/desk/b.go"]',
      );
      expect(bButton).not.toBeNull();
      await React.act(async () => {
        bButton?.click();
      });

      const pillsAfterLocal = Array.from(
        env.container.querySelectorAll<HTMLButtonElement>("[data-diff-target-pill]"),
      );
      expect(pillsAfterLocal[1].getAttribute("aria-selected")).toBe("true");
      expect(env.container.querySelector('[data-flow-file="internal/desk/b.go"]')).not.toBeNull();
      expect(env.scrolled.some((s) => s.includes("internal/desk/b.go"))).toBe(true);
      expect(env.scrolled).not.toContain("2");

      // Subsequent external focusTarget with seq=2 must still take effect and not be blocked.
      env.scrolled.length = 0;
      await renderSheet({
        partKey: "R1",
        commitSha: "aaaaaaa",
        requestId: 101,
        filePath: "internal/desk/a.go",
        seq: 2,
      });

      const pillsAfterExternal = Array.from(
        env.container.querySelectorAll<HTMLButtonElement>("[data-diff-target-pill]"),
      );
      expect(pillsAfterExternal[0].getAttribute("aria-selected")).toBe("true");
      expect(env.container.querySelector('[data-flow-file="internal/desk/a.go"]')).not.toBeNull();
      expect(
        env.container.querySelector('[data-diff-drift-banner]')?.getAttribute("data-diff-drift-banner"),
      ).toBe("success");
      expect(env.scrolled.some((s) => s.includes("internal/desk/a.go"))).toBe(true);
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      queryClient.clear();
      env.cleanup();
    }
  });

  it("uses serverPlanCheck.outside as the authoritative source across DiffDriftBanner and StreamDiffToolbar", async () => {
    const env = createDiffTestDom();
    const queryClient = makeSeededQueryClient();
    const entity = makeTwoRevisionEntity();
    queryClient.setQueryData(getGetStateQueryKey(undefined), {
      data: {
        tasks: [
          {
            id: "task-825",
            number: 825,
            plan: 1,
            request: 900,
            verdict: null,
            history: [{ id: 900, plan: 1, key: null, decision: null, ref: "refs/vernier/plan-1" }],
          },
        ],
      },
    });
    queryClient.setQueryData(
      getCheckPreparedCommitQueryKey(900, {
        plan: 1,
        part: 1,
        base: "1111111",
        sha: "aaaaaaa",
        ref: "refs/vernier/plan-1",
      }),
      {
        base: "1111111",
        sha: "aaaaaaa",
        changed: 1,
        pinned: 0,
        directories: ["other/dir/"],
        outside: ["internal/desk/a.go"],
        mismatches: [],
      },
    );

    const root = createRoot(env.container);
    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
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
      });

      expect(
        env.container.querySelector('[data-diff-drift-banner]')?.getAttribute("data-diff-drift-banner"),
      ).toBe("warning");
      // DiffSheet suppresses the duplicate toolbar plan-check badge (DiffDriftBanner already shows it).
      expect(env.container.querySelector('[data-plan-check-badge]')).toBeNull();
      // Standalone StreamDiffPane still renders StreamDiffToolbar's authoritative plan-check badge.
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <StreamDiffPane entity={entity} isLive remarks={[]} onAddCodeRemark={() => {}} onDeleteRemark={() => {}} />
          </QueryClientProvider>,
        );
      });
      expect(env.container.querySelector('[data-plan-check-badge]')?.getAttribute("data-plan-check-badge")).toBe("drift");
    } finally {
      await React.act(async () => { root.unmount(); });
      queryClient.clear();
      env.cleanup();
    }
  });

  it("filters and orders StreamDiffPane cards by visibleOrderedPaths and renders filter empty state on 0 matches", async () => {
    const env = createDiffTestDom();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const entity = makeTwoRevisionEntity();
    queryClient.setQueryData(
      getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "aaaaaaa" }),
      {
        files: [
          {
            path: "internal/desk/a.go",
            status: "modified",
            additions: 1,
            deletions: 0,
            patch: "@@ -1,1 +1,2 @@\n package desk\n+const A = 1",
          },
          {
            path: "internal/desk/b.go",
            status: "modified",
            additions: 1,
            deletions: 0,
            patch: "@@ -1,1 +1,2 @@\n package desk\n+const B = 2",
          },
          {
            path: "internal/desk/c_test.go",
            status: "modified",
            additions: 1,
            deletions: 0,
            patch: "@@ -1,1 +1,2 @@\n package desk\n+// test",
          },
        ],
      },
    );

    const root = createRoot(env.container);
    const renderPane = async (visibleOrderedPaths?: string[]) => {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <StreamDiffPane
              entity={entity}
              isLive
              remarks={[]}
              selectedTargetId="hist:101:R1"
              visibleOrderedPaths={visibleOrderedPaths}
              onAddCodeRemark={() => {}}
              onDeleteRemark={() => {}}
            />
          </QueryClientProvider>,
        );
      });
    };

    try {
      await renderPane(["internal/desk/b.go", "internal/desk/a.go"]);
      const paths = Array.from(
        env.container.querySelectorAll<HTMLElement>(
          '[data-slot="code-diff-card"] [data-slot="code-diff-header"] span[title]',
        ),
      ).map((el) => el.getAttribute("title"));
      expect(paths).toEqual(["internal/desk/b.go", "internal/desk/a.go"]);
      expect(env.container.querySelector('[data-diff-filter-empty="true"]')).toBeNull();

      await renderPane([]);
      expect(env.container.querySelectorAll('[data-slot="code-diff-card"]')).toHaveLength(0);
      expect(env.container.querySelector('[data-diff-filter-empty="true"]')).not.toBeNull();
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      queryClient.clear();
      env.cleanup();
    }
  });
});

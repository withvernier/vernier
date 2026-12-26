import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { OperatorHunkNote } from "@/api/desk/hunk-notes";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { SUPPORTED_LOCALES } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../../test/with-window";
import {
  DIFF_HUNK_NOTES_LABELS,
  getDiffHunkNotesLabels,
} from "./diff-hunk-notes-labels";
import {
  buildHunkNoteLineAnnotations,
  buildHunkNoteTree,
  computeHunkNoteCounts,
  extractDiffFileHunks,
  filterHunkNoteThreads,
  groupThreadsByFileAndHunk,
  mergeDiffLineAnnotations,
  parseHunkStartLine,
  resolveNoteJumpLine,
} from "./diff-hunk-notes-model";
import { DiffHunkNotesPanel } from "./diff-hunk-notes-panel";
import { DiffSheet } from "./diff-sheet";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
});

function makeNote(overrides: Partial<OperatorHunkNote> = {}): OperatorHunkNote {
  return {
    id: 1, task_id: "task-1214", part: "R3", request_id: 3126, tree_sha: "a".repeat(40), repo: "vernier",
    file_path: "internal/auth/policy.go", blob_oid: "b".repeat(40), hunk_header: "@@ -1,2 +1,4 @@",
    line_key: "internal/auth/policy.go:3", author_id: "operator:alice", body: "Проверить fail-closed для роли viewer",
    status: "active", confidentiality: "private", stale: false,
    created_at: "2026-12-26T00:10:00Z", updated_at: "2026-12-26T00:10:00Z", ...overrides,
  };
}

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

function makeEntity(): StreamEntity {
  return {
    id: "VRN-1214",
    code: "VRN-1214",
    number: 1214,
    title: "Private hunk notes and team threads",
    kind: "work",
    level: "L2",
    risk: "medium",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "results_due",
    unread: false,
    time: "00:10",
    author: "Agent",
    summary: "Phase 2.3 UI",
    branch: "coord/vrn-1214-r3",
    parentTaskId: null,
    part: "R3",
    paths: ["internal/auth/policy.go"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      {
        key: "R3",
        text: "Hunk notes UI",
        state: "pending",
        paths: ["internal/auth/policy.go"],
        requiredChecks: [],
      },
    ],
    runs: [],
    inputChecks: [],
    history: [
      {
        id: 3126,
        key: "R3",
        decision: "",
        at: "00:10",
        reason: "rev1",
        repo: "vernier",
        baseSha: "1111111",
        commitSha: "2222222",
        gitSnapshot: {
          repo: "vernier",
          headSha: "2222222",
          treeSha: "a".repeat(40),
          fileBlobs: { "internal/auth/policy.go": "b".repeat(40) },
        },
      },
    ],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: true,
  };
}

function createInteractiveDom() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const scrolled: string[] = [];
  const origScroll = dom.window.HTMLElement.prototype.scrollIntoView;
  dom.window.HTMLElement.prototype.scrollIntoView = function spy(this: HTMLElement) {
    const lineNum = this.getAttribute("data-line-num");
    if (lineNum) scrolled.push(`line:${lineNum}`);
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
    scrolled,
    cleanup: () => {
      dom.window.HTMLElement.prototype.scrollIntoView = origScroll;
      restore();
      dom.window.close();
    },
  };
}

function setControlValue(
  el: HTMLTextAreaElement | HTMLInputElement | HTMLSelectElement | null,
  value: string,
) {
  if (!el) throw new Error("Expected form control element");
  const proto = Object.getPrototypeOf(el);
  const descriptor = Object.getOwnPropertyDescriptor(proto, "value");
  descriptor?.set?.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
}

describe("9-locale dictionary completeness for hunk notes", () => {
  it("provides complete non-empty labels for all 9 supported locales", () => {
    const expected = SUPPORTED_LOCALES.map((l) => l.code).sort();
    expect(Object.keys(DIFF_HUNK_NOTES_LABELS).sort()).toEqual(expected);
    for (const meta of SUPPORTED_LOCALES) {
      const dict = getDiffHunkNotesLabels(meta.code);
      for (const value of Object.values(dict)) {
        expect(value.trim().length).toBeGreaterThan(0);
      }
      expect(dict.promoteConfirmWarning).not.toContain("review_diff_comment");
      expect(dict.promoteNoRequestHint).not.toContain("request_id");
    }
    expect(DIFF_HUNK_NOTES_LABELS.ru.panelTitle).toBe("Заметки команды к коду");
    expect(DIFF_HUNK_NOTES_LABELS.en.panelTitle).toBe("Team code notes");
    expect(DIFF_HUNK_NOTES_LABELS.ru.hunkLabel).toBe("Фрагмент");
    expect(DIFF_HUNK_NOTES_LABELS.en.hunkLabel).toBe("Section");
    expect(DIFF_HUNK_NOTES_LABELS.ru.staleBadge).toBe("Код изменился");
    expect(DIFF_HUNK_NOTES_LABELS.en.staleBadge).toBe("Code changed");
    expect(DIFF_HUNK_NOTES_LABELS.ru.promoteConfirmSubmit).toBe("Отправить агенту как замечание");
    expect(DIFF_HUNK_NOTES_LABELS.en.promoteConfirmSubmit).toBe("Send as agent feedback");
  });
});

describe("diff-hunk-notes-model tree, stale, filter, and hunk anchor helpers", () => {
  it("extracts multiple hunks, start lines, and jump lines accurately", () => {
    expect(parseHunkStartLine("@@ -10,5 +42,7 @@ func foo")).toBe(42);
    expect(parseHunkStartLine("invalid")).toBeUndefined();

    const hunks = extractDiffFileHunks(SAMPLE_DIFF_FILE);
    expect(hunks).toHaveLength(2);
    expect(hunks[0].hunkHeader).toBe("@@ -1,2 +1,4 @@ package auth");
    expect(hunks[0].firstLineNum).toBe(1);
    expect(hunks[0].lineKey).toBe("internal/auth/policy.go:1");
    expect(hunks[1].firstLineNum).toBe(22);

    expect(
      resolveNoteJumpLine(
        { file_path: "internal/auth/policy.go", line_key: "internal/auth/policy.go:3", hunk_header: "@@ -1,2 +1,4 @@" },
        [SAMPLE_DIFF_FILE],
      ),
    ).toBe(3);
    expect(
      resolveNoteJumpLine(
        { file_path: "internal/auth/policy.go", line_key: undefined, hunk_header: "@@ -20,2 +22,3 @@ func Deny()" },
        [SAMPLE_DIFF_FILE],
      ),
    ).toBe(22);
  });

  it("builds nested team review trees, handles orphans/cycles, filters by stale/status, and builds line annotations", () => {
    const root = makeNote({ id: 10, stale: false, status: "active" });
    const reply1 = makeNote({
      id: 11,
      parent_note_id: 10,
      author_id: "maintainer:bob",
      body: "Нужно проверить на новом снимке",
      stale: true,
      created_at: "2026-12-26T00:11:00Z",
    });
    const nested = makeNote({
      id: 12,
      parent_note_id: 11,
      author_id: "operator:alice",
      body: "Продвигаю в ревью",
      status: "promoted",
      promoted_comment_id: 901,
      created_at: "2026-12-26T00:12:00Z",
    });
    const orphan = makeNote({
      id: 20,
      parent_note_id: 999,
      file_path: "gate/gate.go",
      hunk_header: "@@ -1,1 +1,2 @@",
      status: "resolved",
      created_at: "2026-12-26T00:05:00Z",
    });

    const forest = buildHunkNoteTree([nested, reply1, root, orphan]);
    expect(forest.map((n) => n.note.id)).toEqual([20, 10]);
    expect(forest[1].replies).toHaveLength(1);
    expect(forest[1].replies[0].note.id).toBe(11);
    expect(forest[1].replies[0].depth).toBe(1);
    expect(forest[1].replies[0].replies[0].note.id).toBe(12);
    expect(forest[1].replies[0].replies[0].depth).toBe(2);
    expect(forest[1].hasStaleInSubtree).toBe(true);
    expect(forest[1].totalCount).toBe(3);

    expect(computeHunkNoteCounts([root, reply1, nested, orphan])).toEqual({
      total: 4,
      active: 2,
      resolved: 1,
      promoted: 1,
      stale: 1,
      threads: 2,
    });

    expect(filterHunkNoteThreads(forest, "stale").map((n) => n.note.id)).toEqual([10]);
    expect(filterHunkNoteThreads(forest, "resolved").map((n) => n.note.id)).toEqual([20]);
    expect(filterHunkNoteThreads(forest, "promoted").map((n) => n.note.id)).toEqual([10]);

    const grouped = groupThreadsByFileAndHunk(forest);
    expect(grouped.map((g) => g.filePath)).toEqual(["gate/gate.go", "internal/auth/policy.go"]);
    expect(grouped[1].staleCount).toBe(1);

    const anns = buildHunkNoteLineAnnotations([root, reply1], [SAMPLE_DIFF_FILE], {
      privateBadge: "private",
      staleBadge: "stale",
      promotedBadge: "promoted",
    });
    expect(anns.get("internal/auth/policy.go")?.get(3)?.[0]?.label).toBe("private");
    expect(mergeDiffLineAnnotations(anns, null)?.size).toBe(1);
  });
});

describe("DiffHunkNotesPanel and DiffSheet integration", () => {
  it("renders private boundary, stale badge, nested team replies, and promoted link in SSR", () => {
    const notes: OperatorHunkNote[] = [
      makeNote({ id: 1, stale: true, current_blob_oid: "c".repeat(40), body: "Корневая приватная заметка" }),
      makeNote({
        id: 2,
        parent_note_id: 1,
        author_id: "maintainer:bob",
        status: "promoted",
        promoted_comment_id: 555,
        body: "Ответ команды, продвинутый в ревью",
        created_at: "2026-12-26T00:12:00Z",
      }),
    ];
    const html = renderToStaticMarkup(
      <DiffHunkNotesPanel
        entity={makeEntity()}
        activeTarget={null}
        diffFiles={[SAMPLE_DIFF_FILE]}
        isLive={false}
        onSelectLocation={() => {}}
        notesOverride={notes}
        defaultExpanded
        locale="ru"
      />,
    );
    expect(html).toContain('data-hunk-notes-confidentiality="private"');
    expect(html).toContain('data-hunk-notes-stale-count="1"');
    expect(html).toContain('data-hunk-note-stale="true"');
    expect(html).toContain('data-hunk-note-depth="1"');
    expect(html).toContain('data-hunk-note-promoted-comment="555"');
    expect(html).toContain("Заметки команды к коду");
    expect(html).toContain("Код изменился");
    expect(html).toContain("Отправить агенту");
    expect(html).toContain("blob_oid");
    expect(html).toContain("Корневая приватная заметка");
    expect(html).toContain("Ответ команды, продвинутый в ревью");
  });

  it("supports creating, replying, resolving, and explicit confirm-only promote inside DiffSheet", async () => {
    const env = createInteractiveDom();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-1214"), {});
    queryClient.setQueryData(
      getGetGitDiffQueryKey({ repo: "vernier", base: "1111111", head: "2222222" }),
      {
        files: [
          {
            path: "internal/auth/policy.go",
            status: "modified",
            additions: 2,
            deletions: 0,
            patch: "@@ -1,2 +1,4 @@\n package auth\n func Allow() bool {\n+\treturn true\n }",
          },
        ],
      },
    );

    let store: OperatorHunkNote[] = [
      makeNote({ id: 100, stale: true, current_blob_oid: "d".repeat(40) }),
    ];
    const calls: Array<{ method: string; url: string; body?: unknown }> = [];

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      calls.push({ method, url, body });

      if (url.includes("/hunk-notes") && method === "GET") {
        return new Response(
          JSON.stringify({ task_id: "task-1214", confidentiality: "private", notes: store }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/hunk-notes") && method === "POST") {
        const created = makeNote({
          id: 101 + store.length,
          parent_note_id: body.parent_note_id,
          body: body.body,
          hunk_header: body.hunk_header ?? "@@ -1,2 +1,4 @@",
          stale: false,
          created_at: `2026-12-26T00:2${store.length}:00Z`,
        });
        store = [...store, created];
        return new Response(JSON.stringify(created), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/hunk-notes/") && url.endsWith("/promote") && method === "POST") {
        const id = Number(url.split("/hunk-notes/")[1].split("/")[0]);
        const existing = store.find((n) => n.id === id) ?? store[0];
        const promoted: OperatorHunkNote = {
          ...existing,
          status: "promoted",
          promoted_comment_id: 888,
        };
        store = store.map((n) => (n.id === id ? promoted : n));
        return new Response(
          JSON.stringify({ note: promoted, promoted_comment_id: 888, request_id: 3126 }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/hunk-notes/") && method === "PATCH") {
        const id = Number(url.split("/hunk-notes/")[1]);
        const updated = store.find((n) => n.id === id)!;
        const next: OperatorHunkNote = {
          ...updated,
          body: body.body ?? updated.body,
          status: body.status ?? updated.status,
        };
        store = store.map((n) => (n.id === id ? next : n));
        return new Response(JSON.stringify(next), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/hunk-notes/") && method === "DELETE") {
        const id = Number(url.split("/hunk-notes/")[1]);
        store = store.filter((n) => n.id !== id && n.parent_note_id !== id);
        return new Response(JSON.stringify({ deleted: true, id }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ artifacts: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;

    const root = createRoot(env.container);
    const flush = () =>
      React.act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 25));
      });

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffSheet
              entity={makeEntity()}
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
      await flush();

      // Pocket starts collapsed; Proof bar reflects private notes count and opens Notes pocket with IFC private wall.
      const openNotesBtn = env.container.querySelector<HTMLButtonElement>('[data-diff-proof-open-notes="true"]');
      expect(openNotesBtn?.textContent).toContain("(1)");
      await React.act(async () => { openNotesBtn?.click(); });
      expect(env.container.querySelector('[data-ifc-private-wall="true"]')).not.toBeNull();
      expect(env.container.querySelector('[data-hunk-notes-variant="pocket"]')).not.toBeNull();
      expect(env.container.querySelector('[data-hunk-note-stale="true"]')).not.toBeNull();

      // Open composer inside pocket and create a new private note.
      const newBtn = env.container.querySelector<HTMLButtonElement>('[data-hunk-notes-new="true"]');
      await React.act(async () => { newBtn?.click(); });
      const bodyInput = env.container.querySelector<HTMLTextAreaElement>('[data-hunk-notes-body-input="true"]');
      await React.act(async () => { setControlValue(bodyInput, "Новая заметка на hunk"); });
      const submitBtn = env.container.querySelector<HTMLButtonElement>('[data-hunk-notes-submit="true"]');
      await React.act(async () => { submitBtn?.click(); });
      await flush();

      const createCall = calls.find((c) => c.method === "POST" && c.url.endsWith("/hunk-notes"));
      expect(createCall).toBeDefined();
      expect((createCall?.body as Record<string, unknown>).file_path).toBe("internal/auth/policy.go");
      expect((createCall?.body as Record<string, unknown>).blob_oid).toBe("b".repeat(40));
      expect((createCall?.body as Record<string, unknown>).tree_sha).toBe("a".repeat(40));

      // Clicking Promote opens explicit confirmation drawer WITHOUT sending /promote yet.
      const promoteBtn = env.container.querySelector<HTMLButtonElement>('[data-hunk-note-promote="100"]');
      await React.act(async () => { promoteBtn?.click(); });
      expect(env.container.querySelector('[data-hunk-note-promote-confirm="100"]')).not.toBeNull();
      expect(calls.some((c) => c.url.endsWith("/promote"))).toBe(false);

      // Edit public remark text & line number, then explicitly confirm promote.
      const promoteBody = env.container.querySelector<HTMLTextAreaElement>('[data-hunk-note-promote-body="100"]');
      const promoteLine = env.container.querySelector<HTMLInputElement>('[data-hunk-note-promote-line="100"]');
      await React.act(async () => {
        setControlValue(promoteBody, "Публичное замечание по политике доступа");
        setControlValue(promoteLine, "3");
      });
      const confirmBtn = env.container.querySelector<HTMLButtonElement>('[data-hunk-note-promote-submit="100"]');
      await React.act(async () => { confirmBtn?.click(); });
      await flush();

      const promoteCall = calls.find((c) => c.url.endsWith("/hunk-notes/100/promote"));
      expect(promoteCall?.body).toEqual({
        request_id: 3126,
        line_number: 3,
        line_key: "internal/auth/policy.go:3",
        commit_sha: "2222222",
        body: "Публичное замечание по политике доступа",
      });
      expect(env.container.querySelector('[data-hunk-note-promoted-comment="888"]')).not.toBeNull();
      // Promoted note can no longer be edited or re-promoted.
      expect(env.container.querySelector('[data-hunk-note-edit="100"]')).toBeNull();
      expect(env.container.querySelector('[data-hunk-note-promote="100"]')).toBeNull();

      // Reply in team review thread under note 100.
      const replyBtn = env.container.querySelector<HTMLButtonElement>('[data-hunk-note-reply="100"]');
      await React.act(async () => { replyBtn?.click(); });
      const replyInput = env.container.querySelector<HTMLTextAreaElement>('[data-hunk-note-form="reply-100"] textarea');
      await React.act(async () => { setControlValue(replyInput, "Ответ мейнтейнера в треде"); });
      const replySubmit = env.container.querySelector<HTMLButtonElement>('[data-hunk-note-form-submit="reply-100"]');
      await React.act(async () => { replySubmit?.click(); });
      await flush();

      const replyCall = calls.find(
        (c) => c.method === "POST" && (c.body as Record<string, unknown> | undefined)?.parent_note_id === 100,
      );
      expect(replyCall).toBeDefined();
      expect(env.container.querySelector('[data-hunk-note-depth="1"]')).not.toBeNull();

      // Resolve the newly created root note (id 102) and then delete it.
      const resolveBtn = env.container.querySelector<HTMLButtonElement>('[data-hunk-note-toggle-status="102"]');
      await React.act(async () => { resolveBtn?.click(); });
      await flush();
      expect(calls.some((c) => c.method === "PATCH" && c.url.endsWith("/hunk-notes/102"))).toBe(true);
      expect(env.container.querySelector('[data-hunk-note-status="resolved"]')).not.toBeNull();

      const deleteBtn = env.container.querySelector<HTMLButtonElement>('[data-hunk-note-delete="102"]');
      await React.act(async () => { deleteBtn?.click(); });
      await flush();
      expect(calls.some((c) => c.method === "DELETE" && c.url.endsWith("/hunk-notes/102"))).toBe(true);
      expect(env.container.querySelector('[data-hunk-note-id="102"]')).toBeNull();
    } finally {
      await React.act(async () => { root.unmount(); });
      queryClient.clear();
      env.cleanup();
    }
  });

  it("renders fail-closed access-denied notice on HTTP 403 without leaking notes", async () => {
    const env = createInteractiveDom();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ detail: "Доступ к приватным заметкам ограничен ролями проекта." }), {
        status: 403,
        headers: { "Content-Type": "application/json" },
      })) as unknown as typeof fetch;

    const root = createRoot(env.container);
    const flush = () =>
      React.act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 25));
      });

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <DiffHunkNotesPanel
              entity={makeEntity()}
              activeTarget={null}
              diffFiles={[SAMPLE_DIFF_FILE]}
              isLive
              defaultExpanded
              onSelectLocation={() => {}}
              locale="ru"
            />
          </QueryClientProvider>,
        );
      });
      await flush();

      expect(env.container.querySelector('[data-hunk-notes-access-denied="true"]')).not.toBeNull();
      expect(env.container.querySelector('[data-hunk-notes-new="true"]')).toBeNull();
    } finally {
      await React.act(async () => { root.unmount(); });
      queryClient.clear();
      env.cleanup();
    }
  });
});

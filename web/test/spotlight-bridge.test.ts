import { describe, expect, it } from "bun:test";
import type {
  UniversalSearchHit,
  UniversalSearchResponse,
} from "@/api/generated/model";
import { t } from "@/lib/i18n";
import { installSpotlightBridge } from "@/features/search/spotlight-bridge";
import type {
  UniversalSearchActionInput as Action,
  UniversalSearchBridge,
} from "@/features/search/types";
import { registerUniversalSearchBridge } from "@/features/search/universal-search-bridge";

const demoActions: Action[] = [
  {
    id: "ent-VRN-36",
    label: "VRN-36 · Agent",
    hint: "active",
    group: "Tasks",
    onSelect() {},
  },
  { id: "doc-adr", label: "ADR-0001 · Agent", group: "Docs", onSelect() {} },
  {
    id: "cmd-refresh",
    label: "Refresh agent",
    group: "Actions",
    onSelect() {},
  },
];

function reply(hits: UniversalSearchHit[] = []): UniversalSearchResponse {
  return { hits, status: "ok", query: "agent", total: hits.length };
}

const codeHit: UniversalSearchHit = {
  id: "code:agent",
  title: "Agent",
  path: "agent.go",
  line: 42,
  snippet: "internal-only",
  kind: "code",
  target_id: "agent.go",
  target_kind: "code",
  score: 100,
};

function setup(
  fetchUniversal?: UniversalSearchBridge["fetchUniversal"],
  timeout?: number,
) {
  const host: Pick<Window, "webkit" | "__vernierSpotlight"> = {
    webkit: { messageHandlers: { vernierNotifyControl: { postMessage() {} } } },
  };
  const opened: string[] = [];
  const source: UniversalSearchBridge = {
    isLive: !!fetchUniversal,
    fetchUniversal,
    onOpenHit(hit) {
      opened.push(hit.id);
    },
  };
  let actions = registerUniversalSearchBridge(demoActions.slice(), source);
  const dispose = installSpotlightBridge(host, () => actions, timeout);
  const api = host.__vernierSpotlight!;
  return {
    api,
    host,
    opened,
    dispose,
    update(next: Action[], overrides?: Partial<UniversalSearchBridge>) {
      actions = registerUniversalSearchBridge(next, {
        ...source,
        ...overrides,
      });
    },
  };
}

describe("Spotlight bridge", () => {
  it("uses the current Git tree to exclude deleted history and not-yet-created agent files", async () => {
    const previous = globalThis.fetch;
    const requests: unknown[] = [];
    globalThis.fetch = (async (_url, init) => {
      requests.push(JSON.parse(String(init?.body)));
      return Response.json(reply([{ ...codeHit, path: "exists.go", line: undefined }]));
    }) as typeof fetch;
    const { api, update, dispose } = setup();
    try {
      update(demoActions, {
        isLive: true,
        code: {
          openFile() {},
          suggestions: [
            { path: "future.go", group: "agent" },
            { path: "exists.go", group: "agent" },
            { path: "gone.go", group: "opened" },
          ],
        },
      });
      const { items } = await api.search("/", "git", 0);
      expect(items.map(row => row.location)).toEqual(["exists.go"]);
      expect(items[0].group).toBe(t("search.codeAgents"));
      await api.search("/method", "typed", 0);
      expect(requests).toEqual([
        { scope: "code", query: "", limit: 50, preferred_paths: ["future.go", "exists.go", "gone.go"] },
        { scope: "code", query: "method", limit: 50 },
      ]);
    } finally {
      dispose?.();
      globalThis.fetch = previous;
    }
  });

  it("shows grouped Code suggestions, narrows one letter, then searches files and opens the matching line", async () => {
    const calls: unknown[] = [];
    const files: unknown[] = [];
    const { api, update } = setup(async (query, _, scope) => {
      calls.push([query, scope]);
      return reply(query ? [codeHit] : [
        { ...codeHit, path: "src/active.go", line: undefined },
        { ...codeHit, path: "file.swift", title: "file.swift", line: undefined },
        { ...codeHit, path: "private.go", private: true },
      ]);
    });
    update(demoActions, {
      code: {
        openFile: file => files.push(file),
        suggestions: [
          { path: "src/active.go", group: "agent", detail: "VRN-1" },
          { path: "last.ts", group: "opened" },
          { path: "../outside.go", group: "opened" },
        ],
      },
    });
    const initial = await api.search("/", "start", 0);
    expect(initial.items.map(row => row.group)).toEqual([
      t("search.codeAgents"), t("search.codeOpened"), t("search.codeChanged"),
    ]);
    expect(initial.items.map(row => row.location)).toEqual(["src/active.go", "last.ts", "file.swift"]);
    expect(initial.items[0].detail).toContain("VRN-1");
    expect(initial.items.every(row => row.action === t("search.previewOpenFile"))).toBe(true);
    expect(api.select("start", initial.items[1].id)).toBe(true);
    expect((await api.search("/f", "one", 0)).items.map(row => row.title)).toEqual(["file.swift"]);
    const found = await api.search("/agent", "typed", 0);
    expect(calls).toEqual([["", "code"], ["", "code"], ["agent", "code"]]);
    expect(api.select("typed", found.items[0].id)).toBe(true);
    expect(files).toEqual([{ kind: "repository", path: "last.ts" }, { kind: "repository", path: "agent.go", line: 42 }]);
  });

  it("keeps local files when Git is unavailable, rejects stale choices and leaves All untouched", async () => {
    const { api, update } = setup(async () => { throw new Error("offline"); });
    update(demoActions, { code: {
      openFile: () => { throw new Error("stale choice"); },
      suggestions: [{ path: "repo.go", group: "opened" }],
    } });
    expect((await api.search("", "all", 0)).items.some(item => item.kind === "code")).toBe(false);
    const result = await api.search("/", "local", 0);
    expect(result.error).toBe(true);
    expect(result.items.map(item => item.title)).toEqual(["repo.go"]);
    update(demoActions);
    expect(api.select("local", result.items[0].id)).toBe(false);
  });

  it("only installs in the native shell and only exposes search, select and cancel", () => {
    const browser = {} as Window;
    installSpotlightBridge(browser, () => demoActions);
    expect(browser.__vernierSpotlight).toBe(undefined);
    const { api, host, dispose } = setup();
    expect(Object.keys(api).sort()).toEqual(["cancel", "search", "select"]);
    dispose?.();
    expect(host.__vernierSpotlight).toBe(undefined);
  });

  it("uses the palette filters and only offers actions after >, without sending commands or blanks", async () => {
    const sent: string[] = [];
    const { api } = setup(async (q) => {
      sent.push(q);
      return reply([codeHit]);
    });
    const kinds = async (q: string) =>
      (await api.search(q, q.trim() || "empty")).items.map((r) => r.kind);
    expect(await kinds("")).toEqual(["command", "task", "adr"]);
    expect(await kinds("  ")).toEqual(["command", "task", "adr"]);
    expect(await kinds(">agent")).toEqual(["command"]);
    expect(await kinds(">")).toEqual(["command"]);
    expect(await kinds("#v")).toEqual(["task"]);
    expect(sent).toEqual([]);
    expect(await kinds("#agent")).toEqual(["task"]);
    expect(await kinds("@agent")).toEqual(["adr"]);
    expect(await kinds("/agent")).toEqual(["code"]);
    expect((await kinds("agent")).sort()).toEqual([
      "adr",
      "code",
      "command",
      "task",
    ]);
    expect(sent).toEqual(["agent", "agent", "agent", "agent"]);
  });

  it("limits the public payload, hides snippets, routes a real hit and consumes its selection once", async () => {
    const hits = Array.from({ length: 16 }, (_, n) => ({
      ...codeHit,
      path: `agent${n}.go`,
      id: `hit-${n}`,
      score: 100 - n,
      private: n === 0,
    }));
    const { api, opened } = setup(async () => reply(hits));
    const { items, error } = await api.search("/agent", "x");
    expect(error).toBe(false);
    expect(items).toHaveLength(12);
    expect(new Set(items.map((r) => r.id)).size).toBe(12);
    expect(items[0]).toEqual({
      id: items[0].id,
      title: "Agent",
      detail: "agent1.go:42",
      kind: "code",
    });
    expect(api.select("old", items[0].id)).toBe(false);
    expect(api.select("x", "hit-1")).toBe(false);
    expect(api.select("x", items[0].id)).toBe(true);
    expect(api.select("x", items[0].id)).toBe(false);
    expect(opened).toEqual(["hit-1"]);
  });

  it("keeps local results selectable on server error or timeout, including providers that ignore abort", async () => {
    for (const fetcher of [
      async () => {
        throw new Error("offline");
      },
      () => new Promise<UniversalSearchResponse>(() => {}),
    ]) {
      const { api } = setup(fetcher, 10);
      const result = await api.search("#agent", "local");
      expect(result.error).toBe(true);
      expect(result.items.map((row) => row.title)).toEqual(["VRN-36 · Agent"]);
      expect(api.select("local", result.items[0].id)).toBe(true);
    }
  });

  it("aborts superseded and cancelled searches and ignores late replies", async () => {
    const signals: AbortSignal[] = [];
    const { api, dispose } = setup((_, signal) => {
      signals.push(signal!);
      return new Promise(() => {});
    });
    const pending = api.search("/agent", "previous");
    const result = await api.search(">agent", "new");
    expect(signals[0].aborted).toBe(true);
    expect((await pending).items).toEqual([]);
    api.cancel("previous");
    expect(api.select("new", result.items[0].id)).toBe(true);
    const cancelled = api.search("#agent", "other");
    api.cancel("other");
    expect(signals[1].aborted).toBe(true);
    expect((await cancelled).items).toEqual([]);
    const unmounted = api.search("@agent", "last");
    dispose?.();
    expect((await unmounted).items).toEqual([]);
    expect((await api.search(">agent", "next")).items).toEqual([]);
  });

  it("uses updated SSE callbacks, rejects removed actions and never reuses row IDs", async () => {
    const { api, update, opened } = setup();
    const [row] = (await api.search("#agent", "v1")).items;
    update([{ ...demoActions[0], onSelect: () => opened.push("latest") }]);
    expect(api.select("v1", row.id)).toBe(true);
    expect(opened).toEqual(["latest"]);
    const [newRow] = (await api.search("#agent", "v2")).items;
    expect(api.select("v2", row.id)).toBe(false);
    update([]);
    expect(api.select("v2", newRow.id)).toBe(false);
    expect(opened).toEqual(["latest"]);
  });
});

describe("Full native Spotlight", () => {
  it("groups every initial command and task, retaining first-page selections", async () => {
    const { api, update, opened } = setup();
    const tasks = Array.from({ length: 87 }, (_, n) => ({
      ...demoActions[0],
      id: "ent-" + n,
      label: "Task " + n,
    }));
    const commands = Array.from({ length: 12 }, (_, n) => ({
      ...demoActions[2],
      id: "cmd-" + n,
      label: "Refresh " + n,
      shortcut: "R",
      group: n % 2 ? "Second" : "First",
      onSelect: () => opened.push(String(n)),
    }));
    update([...commands, tasks[0], demoActions[1], ...tasks.slice(1)]);
    const first = await api.search("", "a", 0);
    expect(first.more).toBe(true);
    expect(first.items).toHaveLength(48);
    expect(first.items.slice(0, 6).map((r) => r.title)).toEqual([
      "Refresh 0",
      "Refresh 2",
      "Refresh 4",
      "Refresh 6",
      "Refresh 8",
      "Refresh 10",
    ]);
    expect(first.items[1].group).toBe("First");
    expect(first.items[1].shortcut).toBe("R");
    expect(first.items[1].detail).toBe("");
    expect(first.items[1].kindLabel).toBe(t("search.kindCommand"));
    expect(first.items[1].action).toBe(t("search.previewRunCommand"));
    expect(first.items[11].group).toBe("Second");
    expect(first.items[12].title).toBe("Task 0");
    expect(first.items[12].group).toBe("Tasks");
    const second = await api.search("", "a", 48);
    const last = await api.search("", "a", 96);
    expect(second.more).toBe(true);
    expect(last.more).toBe(false);
    const items = [...first.items, ...second.items, ...last.items];
    expect(new Set(items.map((r) => r.id)).size).toBe(100);
    expect(items[99].kind).toBe("adr");
    expect(api.select("a", first.items[1].id)).toBe(true);
    expect(api.select("a", last.items[0].id)).toBe(false);
    expect(opened).toEqual(["2"]);
  });

  it("preserves Desk headings and order even when another command group follows tasks", async () => {
    const { api, update } = setup();
    update([
      { ...demoActions[2], id: "a-stream", group: "Панели и стол" },
      { ...demoActions[0], group: "Открыть задачу листом" },
      { ...demoActions[2], id: "a-mode", group: "Настройки" },
    ]);
    const result = await api.search("", "groups", 0);
    expect(result.items.map((row) => row.group)).toEqual([
      "Панели и стол",
      "Открыть задачу листом",
      "Настройки",
    ]);
  });

  it("paginates ranked results without refetching and rejects invalid continuations", async () => {
    let calls = 0;
    const matches = Array.from({ length: 50 }, (_, n) => ({
      ...codeHit,
      path: "source/" + n,
      id: "code-" + n,
      score: 100 + n,
      stale: n === 49,
      status: "active",
    }));
    const { api, opened } = setup(async () => {
      calls++;
      return reply(matches);
    });
    const first = await api.search("/agent", "a", 0);
    expect(first.more).toBe(true);
    expect(first.items[0].location).toBe("source/48:42");
    expect(first.items[0].action).toBe(t("search.previewCopyPath"));
    expect(first.items[0].status).toBe("active");
    const refused = { items: [], error: true, more: false };
    expect(await api.search("/agent", "old", 48)).toEqual(refused);
    expect(await api.search("/other", "a", 48)).toEqual(refused);
    expect(await api.search("/agent", "a", 49)).toEqual(refused);
    const last = await api.search("/agent", "a", 48);
    expect(last.items[1].stale).toBe(true);
    expect(
      [...first.items, ...last.items].every(
        (row) => row.group === t("search.groupResults"),
      ),
    ).toBe(true);
    expect(await api.search("/agent", "a", 48)).toEqual(refused);
    expect(await api.search("/agent", "a", 50)).toEqual(refused);
    expect(calls).toBe(1);
    expect(api.select("a", last.items[1].id)).toBe(true);
    expect(opened).toEqual(["code-49"]);
  });

  it("never exposes private entries or blank labels and bounds the public excerpt", async () => {
    const { api, update } = setup(async () =>
      reply([
        { ...codeHit, private: true, snippet: "sensitive" },
        {
          ...codeHit,
          title: "Public",
          id: "ok",
          path: "ok.go",
          snippet: "First\n  second\n" + "x".repeat(1200),
        },
      ]),
    );
    update([{ ...demoActions[2], label: "  ", hint: "agent" }]);
    const result = await api.search("agent", "b", 0);
    expect(result.items).toHaveLength(1);
    expect(result.items[0].snippet).toBe("First\n  second\n" + "x".repeat(885));
    expect(JSON.stringify(result).includes("sensitive")).toBe(false);
  });

  it("adjusts page boundaries to fit the encoded payload without skipping entries", async () => {
    const long = "\u0001".repeat(500);
    const { api, update } = setup();
    update(
      Array.from({ length: 60 }, (_, i) => ({
        ...demoActions[2],
        id: "long-" + i,
        label: i + long,
        group: long,
        shortcut: long,
        snippet: long,
        hint: long,
        status: long,
        path: long,
      })),
    );
    const titles = new Set<string>();
    for (let i = 0; i < 10; i++) {
      const page = await api.search("", "bytes", titles.size);
      expect(
        new TextEncoder().encode(JSON.stringify(page)).length <= 256 * 1024,
      ).toBe(true);
      expect(page.items.length > 0 && page.items.length < 48).toBe(true);
      for (const row of page.items) titles.add(row.title);
      if (!page.more) break;
    }
    expect(titles.size).toBe(60);
  });

  it("offers a final draft only in native mode and uses the latest coordinator handler once", async () => {
    const { api, update, opened } = setup();
    update(demoActions, { onAskCoordinator: () => opened.push("obsolete") });
    expect(
      (await api.search("#agent", "legacy")).items.map((r) => r.kind),
    ).toEqual(["task"]);
    expect((await api.search(">", "cmd", 0)).items.map((r) => r.kind)).toEqual([
      "command",
    ]);
    const { items } = await api.search(" # agent ", "draft", 0);
    expect(items.map((r) => r.kind)).toEqual(["task", "ask"]);
    expect(items[1].title).toBe(t("search.askCoordinator", { query: "agent" }));
    expect(items[1].detail).toBe(t("search.askCoordinatorHint"));
    expect(opened).toEqual([]);
    update(demoActions, { onAskCoordinator: (query) => opened.push(query) });
    expect(api.select("old", items[1].id)).toBe(false);
    expect(api.select("draft", items[1].id)).toBe(true);
    expect(api.select("draft", items[1].id)).toBe(false);
    expect(opened).toEqual(["agent"]);
  });
});

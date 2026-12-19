import { describe, expect, it } from "bun:test";
import type {
  UniversalSearchHit,
  UniversalSearchResponse,
} from "@/api/generated/model";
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
    update(next: Action[]) {
      actions = registerUniversalSearchBridge(next, source);
    },
  };
}

describe("Spotlight bridge", () => {
  it("only installs in the native shell and only exposes search, select and cancel", () => {
    const browser = {} as Window;
    installSpotlightBridge(browser, () => demoActions);
    expect(browser.__vernierSpotlight).toBe(undefined);
    const { api, host, dispose } = setup();
    expect(Object.keys(api).sort()).toEqual(["cancel", "search", "select"]);
    dispose?.();
    expect(host.__vernierSpotlight).toBe(undefined);
  });

  // A blank query shows local commands too. Text queries still require the command prefix.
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
    expect((await kinds("agent")).sort()).toEqual(["adr", "code", "task"]);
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

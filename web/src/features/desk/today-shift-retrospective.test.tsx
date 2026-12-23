import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { useDeskMutations } from "@/api/desk/use-desk-mutations";
import type { ActionResult, Command, CoordinatorJournalEntryView } from "@/api/generated/model";
import { TodayShiftOverlay } from "./today-shift-overlay";

const journalPath = "/p/desk/api/coordinator/journal";
const evidenceUrl = (id: number) => `http://localhost/p/desk/?mode=live&journal=${id}#day`;

function candidate(id: number, type: string, score: number, scope: Record<string, unknown>, freshness = "fresh"): CoordinatorJournalEntryView {
  return {
    id, kind: "chronicle_note", title: `Recurring error ${id}`, body_markdown: "Public evidence", pinned: false,
    confidentiality: "public", entry_date: "2026-12-24", created_at: "", updated_at: "", refs_json: ["VRN-1059"],
    facts_json: {
      follow_up: type, score, freshness, ...scope,
      signature: { package: "desk/coord", test: "TestScope" },
      verification: "Replay the input and verify the expected outcome.",
    },
  };
}

function Harness({ isLive, canCreate, rev }: { isLive: boolean; canCreate: boolean; rev: number }) {
  const { retrospectiveTask } = useDeskMutations({
    mode: "live", liveReady: isLive, rev, defaultRepo: "vernier", invalidateAll: () => {},
    demoItems: [], setDemoItems: () => {},
  });
  return <TodayShiftOverlay isLive={isLive} onClose={() => {}} onOpenEntity={() => {}}
    retrospectiveTask={canCreate ? retrospectiveTask : undefined} />;
}

function mountToday(fetch: typeof globalThis.fetch, url = "http://localhost/p/desk/") {
  const dom = new JSDOM('<div id="root"></div>', { url });
  const globals = {
    window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
    Element: dom.window.Element, HTMLElement: dom.window.HTMLElement, SVGElement: dom.window.SVGElement,
    fetch, IS_REACT_ACT_ENVIRONMENT: true,
  };
  const saved = Object.keys(globals).map((key) => [key, Object.getOwnPropertyDescriptor(globalThis, key)] as const);
  for (const [key, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, key, { configurable: true, writable: true, value });
  }
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const render = (canCreate = true, rev = 10) => React.act(async () => {
    root.render(<QueryClientProvider client={client}><Harness isLive canCreate={canCreate} rev={rev} /></QueryClientProvider>);
  });
  const section = () => [...container.querySelectorAll("section")].find(
    (node) => node.querySelector("h3")?.textContent === "Retrospective candidates",
  )!;
  const button = (label: string) => [...section().querySelectorAll("button")].find((item) => item.textContent === label);
  return {
    client, render, section, button, container,
    async setOnline(online: boolean) {
      await React.act(async () => {
        Object.defineProperty(dom.window.navigator, "onLine", { configurable: true, value: online });
        dom.window.dispatchEvent(new dom.window.Event(online ? "online" : "offline"));
      });
    },
    async cleanup() {
      await React.act(async () => root.unmount());
      client.clear();
      for (const [key, descriptor] of saved) {
        if (descriptor) Object.defineProperty(globalThis, key, descriptor);
        else Reflect.deleteProperty(globalThis, key);
      }
      dom.window.close();
    },
  };
}

async function until(predicate: () => boolean) {
  for (let attempt = 0; attempt < 100; attempt += 1) {
    if (predicate()) return;
    await React.act(async () => { await new Promise((resolve) => setTimeout(resolve, 5)); });
  }
  expect(predicate()).toBe(true);
}

function json(body: unknown, status = 200) {
  return Response.json(body, { status });
}

test("Today presents fresh server-ranked candidates and handles empty, offline and permission-limited states", async () => {
  let entries = [
    candidate(18, "holdout", 3, { paths: ["web/src/desk.ts"] }),
    candidate(28, "INV-*", 5, { component: "ui-desk" }),
    candidate(9, "ProtectedPaths", 2, { component: "desk", paths: ["internal/desk/work.go"] }),
    candidate(12, "holdout", 12, { component: "desk" }, "stale"),
  ];
  let journalStatus = 200;
  const today = mountToday((async (input) => {
    const url = new URL(String(input), "http://localhost");
    if (url.pathname !== journalPath) return json({}, 503);
    expect(url.searchParams.get("q")).toBe("retrospective:candidates");
    expect(url.searchParams.get("kind")).toBe("chronicle_note");
    return json({ entries, total: entries.length }, journalStatus);
  }) as typeof fetch);
  try {
    await today.render(false);
    await until(() => today.section().textContent!.includes("Holdout test"));
    const rows = [...today.section().querySelectorAll("li")];
    expect(rows.map((row) => row.querySelector("a")?.getAttribute("href"))).toEqual([
      evidenceUrl(18), evidenceUrl(28), evidenceUrl(9),
    ]);
    expect(rows[0]?.textContent).toContain("web/src/desk.ts");
    expect(rows[0]?.textContent).toContain("3 independent incidents");
    expect(rows[1]?.textContent).toContain("INV-* invariant");
    expect(rows[1]?.textContent).toContain("ui-desk");
    expect(rows[2]?.textContent).toContain("ProtectedPaths review");
    expect(today.section().textContent).toContain("Task creation requires an operator with write access.");
    expect(today.button("Create follow-up task")).toBeUndefined();

    await today.setOnline(false);
    expect(today.section().textContent).toContain("Connect to Desk");
    expect(today.section().querySelector("li")).toBeNull();

    entries = [];
    await today.setOnline(true);
    await React.act(async () => today.client.refetchQueries({ queryKey: ["/api/coordinator/journal"] }));
    await until(() => today.section().textContent!.includes("No fresh retrospective candidates"));

    journalStatus = 403;
    await React.act(async () => today.client.refetchQueries({ queryKey: ["/api/coordinator/journal"] }));
    await until(() => today.section().textContent!.includes("Journal access is required"));
  } finally {
    await today.cleanup();
  }
});

test("An evidence link loads its journal entry through the authenticated Desk client", async () => {
  const today = mountToday((async (input, init) => {
    if (String(input) !== `${journalPath}/18`) return json({}, 503);
    expect(new Headers(init?.headers).get("X-VRN-Desk")).toBe("1");
    return json(candidate(18, "holdout", 3, { paths: ["web/src/desk.ts"] }));
  }) as typeof fetch, evidenceUrl(18));
  try {
    await today.render(false);
    await until(() => today.container.textContent!.includes("Public evidence"));
    expect(today.container.textContent).toContain("Journal #18");
  } finally {
    await today.cleanup();
  }
});

function actionServer(lostAction?: "create" | "receive", release?: Promise<void>) {
  const commands: Command[] = [];
  const receipts = new Map<string, { command: Command; result: ActionResult }>();
  const lookups: string[] = [];
  const fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), "http://localhost");
    if (url.pathname === journalPath) {
      return json({ entries: [candidate(18, "holdout", 3, { paths: ["web/src/desk.ts"] })], total: 1 });
    }
    if (url.pathname.startsWith("/p/desk/api/commands/")) {
      lookups.push(url.pathname.split("/").at(-1)!);
      return json({}, 503);
    }
    if (url.pathname !== "/p/desk/api/action") return json({}, 503);
    const command: Command = JSON.parse(String(init?.body));
    commands.push(command);
    const id = command.command_id!;
    const prior = receipts.get(id);
    if (prior) return json(prior.result, JSON.stringify(prior.command) === JSON.stringify(command) ? 200 : 409);
    const result = command.Action === "create" ? { task: "task-1", rev: 11 } : { task: "task-1", letter: 21, rev: 12 };
    receipts.set(id, { command, result });
    if (command.Action === lostAction) {
      await release;
      throw new TypeError("Response lost after Desk committed the command");
    }
    return json(result);
  }) as typeof globalThis.fetch;
  return { fetch, commands, receipts, lookups };
}

test("An operator click creates a task and saves its evidence and verification in a linked letter", async () => {
  const server = actionServer();
  const today = mountToday(server.fetch);
  try {
    await today.render();
    await until(() => Boolean(today.button("Create follow-up task")));
    await React.act(async () => today.button("Create follow-up task")!.click());
    await until(() => Boolean(today.button("Follow-up created")));
    expect(server.commands.map((command) => command.Action)).toEqual(["create", "receive"]);
    const [create, letter] = server.commands;
    expect(create?.Title).toBe("Review Holdout test candidate — Recurring error 18");
    expect(create?.Repo).toBe("vernier");
    expect(letter?.Task).toBe("task-1");
    expect(letter?.Private).toBe(true);
    expect(letter?.Body).toContain(`[Journal #18](${evidenceUrl(18)})`);
    expect(letter?.Body).toContain("VRN-1059");
    expect(letter?.Body).toContain("desk/coord / TestScope");
    expect(letter?.Body).toContain("Replay the input and verify the expected outcome.");
  } finally {
    await today.cleanup();
  }
});

for (const lostAction of ["create", "receive"] as const) {
  test(`One click saves a follow-up and retries a lost ${lostAction} response without duplicating tasks or letters`, async () => {
    let release!: () => void;
    const response = new Promise<void>((resolve) => { release = resolve; });
    const server = actionServer(lostAction, response);
    const today = mountToday(server.fetch);
    try {
      await today.render();
      await until(() => Boolean(today.button("Create follow-up task")));
      await React.act(async () => {
        const button = today.button("Create follow-up task")!;
        button.click();
        button.click();
      });
      await until(() => server.commands.some((command) => command.Action === lostAction));
      expect(server.commands.filter((command) => command.Action === lostAction)).toHaveLength(1);
      expect(today.button("Saving follow-up…")?.disabled).toBe(true);
      await React.act(async () => release());
      await until(() => Boolean(today.button("Retry follow-up")));

      await today.render(true, 12);
      await React.act(async () => today.button("Retry follow-up")!.click());
      await until(() => Boolean(today.button("Follow-up created")));
      expect(today.button("Follow-up created")?.disabled).toBe(true);
      const retries = server.commands.filter((command) => command.Action === lostAction);
      expect(retries).toHaveLength(2);
      expect(retries[1]).toEqual(retries[0]);
      expect(server.lookups).toEqual([retries[0]?.command_id]);
      expect(server.receipts.size).toBe(2);

      expect(server.commands.find((command) => command.Action === "receive")?.Task).toBe("task-1");
    } finally {
      release();
      await today.cleanup();
    }
  });
}

import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import type { SignalRevision } from "@/api/desk/signals";
import { SignalsSection } from "@/features/desk/signals-section";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";

const tracker = "tracker & docs";
const item = "team/API #12?draft";
const staleSelector = '[data-state="stale_input"]';

const previous: SignalRevision = {
  connection_id: tracker,
  envelope: {
    schema: "signal.v1",
    op: "observe",
    item,
    revision: "first",
    replaces: "",
    title: "Initial API requirement",
    text: "Use the legacy route.",
    author: { label: "Irina", kind: "human" },
  },
  delivered_by: "bound_connection",
  integrity: "untrusted_external",
  confidentiality: "private",
  content_sha256: "a".repeat(64),
  valid_from: "2026-12-01T10:00:00Z",
  recorded_at: "2026-12-01T10:00:00Z",
  valid_to: "2026-12-02T10:00:00Z",
  stale_input: true,
};

const withdrawal: SignalRevision = {
  ...previous,
  envelope: { schema: "signal.v1", op: "withdraw", item, revision: "second", replaces: "first" },
  valid_from: "2026-12-02T10:00:00Z",
  recorded_at: "2026-12-02T10:00:00Z",
  valid_to: undefined,
};

const support: SignalRevision = {
  ...previous,
  connection_id: "support",
  envelope: {
    ...previous.envelope,
    title: "Support request",
    text: "Keep the support route.",
    author: { label: "Support bot", kind: "external_ai" },
  },
  delivered_by: "assistant_relay",
  valid_to: undefined,
  stale_input: false,
};

async function until(predicate: () => boolean) {
  for (let attempt = 0; attempt < 100 && !predicate(); attempt++) {
    await React.act(async () => { await new Promise((resolve) => setTimeout(resolve, 5)); });
  }
  expect(predicate()).toBe(true);
}

async function withSignalsSection(
  handleRequest: (url: URL) => Response,
  check: (container: HTMLElement, calls: URL[]) => Promise<void>,
) {
  const projectUrl = "http://localhost/p/example/";
  const dom = new JSDOM('<div id="root"></div>', { url: projectUrl });
  const calls: URL[] = [];
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (input: string, init?: RequestInit) => {
      expect(init?.credentials).toBe("same-origin");
      expect(new Headers(init?.headers).get("X-VRN-Desk")).toBe("1");
      const url = new URL(input, projectUrl);
      calls.push(url);
      return handleRequest(url);
    },
  });
  const locale = getLocale();
  setLocale("en", { persist: false });
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const client = new QueryClient();
  try {
    await React.act(async () => {
      root.render(<QueryClientProvider client={client}><SignalsSection /></QueryClientProvider>);
    });
    await check(container, calls);
  } finally {
    await React.act(async () => root.unmount());
    client.clear();
    setLocale(locale, { persist: false });
    restore();
    dom.window.close();
  }
}

test("lists scoped signal heads and shows stale input on the affected revisions", async () => {
  const listPath = "/p/example/api/signals";
  const historyPath = `${listPath}/team%2FAPI%20%2312%3Fdraft/revisions`;
  await withSignalsSection((url) => {
    if (url.pathname === listPath) return Response.json({ signals: [withdrawal, support] });
    if (url.pathname !== historyPath) return Response.json({}, { status: 404 });
    if (url.searchParams.get("connection_id") === tracker) {
      return Response.json({ revisions: [previous, { ...withdrawal, stale_input: false }] });
    }
    return Response.json({ revisions: [support] });
  }, async (container, calls) => {
    await until(() => container.textContent!.includes("Support request"));
    expect(container.querySelector("h2")?.textContent).toBe("External signals");
    const [trackerRow, supportRow] = container.querySelectorAll(":scope > section > ul > li");
    expect(trackerRow.querySelector("h3")?.textContent).toBe(item);
    expect(trackerRow.textContent).toContain("Withdrawn");
    expect(trackerRow.querySelector(staleSelector)?.textContent).toBe("Source changed. Review required.");
    expect(supportRow.textContent).toContain("Support bot · External AI · Relayed by assistant");
    expect(supportRow.querySelector(staleSelector)).toBeNull();
    expect(calls.map((url) => url.pathname)).toEqual([listPath]);

    const historyButton = trackerRow.querySelector("button")!;
    await React.act(async () => historyButton.click());
    await until(() => Boolean(trackerRow.querySelector("ol")));
    expect(historyButton.getAttribute("aria-expanded")).toBe("true");
    expect(calls[1].pathname).toBe(historyPath);
    expect(calls[1].searchParams.get("connection_id")).toBe(tracker);
    const [first, second] = trackerRow.querySelectorAll("ol > li");
    expect(first.textContent).toContain("Use the legacy route.");
    expect(first.textContent).toContain("Irina · Human · Bound connection");
    expect(first.querySelector(staleSelector)).not.toBeNull();
    expect(second.textContent).toContain("Replaces first");
    expect(second.querySelector(staleSelector)).toBeNull();

    await React.act(async () => supportRow.querySelector("button")!.click());
    await until(() => Boolean(supportRow.querySelector("ol")));
    expect(calls[2].searchParams.get("connection_id")).toBe("support");
    expect(supportRow.querySelector("ol")?.textContent).toContain("Keep the support route.");
    expect(supportRow.querySelector("ol")?.textContent).not.toContain("Use the legacy route.");
    await React.act(async () => historyButton.click());
    expect(historyButton.getAttribute("aria-expanded")).toBe("false");
    expect(trackerRow.querySelector("ol")).toBeNull();
  });
});

test("keeps list errors distinct from an empty collection and allows retry", async () => {
  let valid = false;
  await withSignalsSection(() => Response.json(valid ? { signals: [] } : { signals: [{}] }), async (container) => {
    await until(() => Boolean(container.querySelector('[role="alert"]')));
    expect(container.textContent).toContain("Could not load external signals.");
    expect(container.textContent).not.toContain("No external signals yet.");
    valid = true;
    await React.act(async () => container.querySelector("button")!.click());
    await until(() => container.textContent!.includes("No external signals yet."));
    expect(container.querySelector('[role="alert"]')).toBeNull();
  });
});

test("retries a history error without replacing the signal list", async () => {
  let historyStatus = 503;
  await withSignalsSection((url) => {
    if (!url.pathname.endsWith("/revisions")) return Response.json({ signals: [support] });
    return Response.json({ revisions: [support] }, { status: historyStatus });
  }, async (container) => {
    await until(() => Boolean(container.querySelector("button")));
    await React.act(async () => container.querySelector("button")!.click());
    await until(() => Boolean(container.querySelector('[role="alert"]')));
    expect(container.textContent).toContain("Could not load revision history.");
    expect(container.querySelector("h3")?.textContent).toBe("Support request");
    historyStatus = 200;
    await React.act(async () => container.querySelector<HTMLButtonElement>('[role="alert"] button')!.click());
    await until(() => Boolean(container.querySelector("ol")));
    expect(container.querySelector('[role="alert"]')).toBeNull();
  });
});

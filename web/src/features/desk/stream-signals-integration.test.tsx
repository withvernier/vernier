import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { SignalRevision } from "@/api/desk/signals";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { StreamSheet, type StreamSheetProps } from "./stream-sheet";

const projectUrl = "http://localhost/p/example/";
const signalsPath = "/p/example/api/signals";
const signal: SignalRevision = {
  connection_id: "tracker",
  envelope: {
    schema: "signal.v1",
    op: "observe",
    item: "incoming-12",
    revision: "first",
    replaces: "",
    title: "Partner API update",
  },
  delivered_by: "bound_connection",
  integrity: "untrusted_external",
  confidentiality: "private",
  content_sha256: "a".repeat(64),
  valid_from: "2026-12-01T10:00:00Z",
  recorded_at: "2026-12-01T10:00:00Z",
  stale_input: false,
};

const noop = () => {};
const streamProps: StreamSheetProps = {
  entities: [],
  sheets: [{ id: "stream:root", kind: "stream" }],
  focusedSheetId: "stream:root",
  scope: "active",
  query: "",
  levels: [],
  risks: [],
  canClose: false,
  onScopeChange: noop,
  onQueryChange: noop,
  onLevelsChange: noop,
  onRisksChange: noop,
  onOpenEntity: noop,
  onStackEntity: noop,
  onCloseSheet: noop,
};

async function withStream(
  isLive: boolean,
  check: (container: HTMLElement, requests: string[]) => Promise<void>,
) {
  const dom = new JSDOM('<div id="root"></div>', { url: projectUrl });
  const requests: string[] = [];
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    Element: dom.window.Element,
    Node: dom.window.Node,
    HTMLElement: dom.window.HTMLElement,
    SVGElement: dom.window.SVGElement,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (input: string) => {
      const { pathname } = new URL(input, projectUrl);
      requests.push(pathname);
      return pathname === signalsPath
        ? Response.json({ signals: [signal] })
        : new Response(null, { status: 404 });
    },
  });
  const locale = getLocale();
  setLocale("en", { persist: false });
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const client = new QueryClient();
  try {
    await act(async () => {
      root.render(
        <QueryClientProvider client={client}>
          <StreamSheet {...streamProps} isLive={isLive} />
        </QueryClientProvider>,
      );
    });
    await check(container, requests);
  } finally {
    await act(async () => root.unmount());
    client.clear();
    setLocale(locale, { persist: false });
    restore();
    dom.window.close();
  }
}

test("loads Signal v1 inside the live stream when its disclosure opens", async () => {
  await withStream(true, async (container, requests) => {
    const disclosures = [...container.querySelectorAll<HTMLButtonElement>("button[aria-expanded]")]
      .filter((button) => button.textContent === "External signals");
    expect(disclosures).toHaveLength(1);
    const [toggle] = disclosures;
    const section = toggle.closest("section")!;
    expect(section.closest("[data-stream-scroll]")).not.toBeNull();
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(requests).not.toContain(signalsPath);

    await act(async () => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    for (let attempt = 0; attempt < 100 && !section.querySelector("h3"); attempt++) {
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 5)); });
    }
    expect(section.querySelector("h3")?.textContent).toBe(signal.envelope.title);
    expect(requests.filter((path) => path === signalsPath)).toEqual([signalsPath]);

    await act(async () => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(section.querySelector("h3")).toBeNull();
  });
});

test("omits the Signal v1 disclosure and request from the demo stream", async () => {
  await withStream(false, async (container, requests) => {
    expect(container.querySelector("[data-stream-scroll]")).not.toBeNull();
    expect(container.textContent).not.toContain("External signals");
    expect(requests).not.toContain(signalsPath);
  });
});

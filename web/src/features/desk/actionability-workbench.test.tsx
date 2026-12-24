import {
  fetchActionability,
  type BoundActionabilityCommand,
} from "@/api/desk/actionability";
import { DeskApiError } from "@/api/mutator";
import { getLocale, setLocale } from "@/lib/i18n";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { overrideGlobals } from "../../../test/with-window";
import { ActionabilityWorkbench } from "./actionability-workbench";

const review = {
  kind: "review_result",
  project_id: "project",
  task_id: "migration",
  part: "R2",
  rev: 12,
  request_id: 29,
  criterion_version: 3,
};
const step = {
  task_id: "migration",
  lifecycle: "open",
  group: "mine",
  phase: "review",
  primary_part: "R2",
  owner: { kind: "human", id: "operator" },
  primary_action: review,
  available_actions: [review, { ...review, kind: "return" }],
  reason: "result_review_due",
  title: "Verify migration",
  secondary_parts: [
    {
      part: "R1",
      group: "past",
      phase: "done",
      reason: "evidence_complete",
      decision_origin: "delegated_auto",
      completion: {
        accepted: true,
        merge_verified: true,
        deployment_confirmed: false,
      },
    },
  ],
};
const other = {
  ...step,
  task_id: "queued",
  title: "Prepare release",
  group: "other",
  primary_action: "submit",
  available_actions: [],
  reason: "active_run",
};
const counts = { mine: 51, other: 2, past: 50, total: 103 };
const page = (items: unknown[] = [step], rev = 12) =>
  Response.json({ items, counts, rev });

type FetchHandler = (
  url: URL,
  init?: RequestInit,
) => Response | Promise<Response>;
const localeOptions = { persist: false, notifyBridge: false };

let dom: JSDOM;
let root: Root;
let client: QueryClient;
let container: HTMLElement;
let restore: () => void;
let initialLocale: string;
let respond: FetchHandler;
let requests: URL[];

beforeEach(() => {
  initialLocale = getLocale();
  setLocale("en", localeOptions);
  dom = new JSDOM("<div id='root'></div>", { url: "http://localhost" });
  requests = [];
  respond = (url) => {
    throw new Error(`Unexpected request ${url}`);
  };
  restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (input: string, init?: RequestInit) => {
      const url = new URL(input, "http://localhost");
      requests.push(url);
      return respond(url, init);
    },
  });
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  container = document.getElementById("root")!;
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  client.clear();
  restore();
  dom.window.close();
  setLocale(initialLocale, localeOptions);
});

async function render(
  props: React.ComponentProps<typeof ActionabilityWorkbench> = {},
) {
  await act(async () =>
    root.render(
      <QueryClientProvider client={client}>
        <ActionabilityWorkbench {...props} />
      </QueryClientProvider>,
    ),
  );
}

async function until(assertion: () => void) {
  for (let attempt = 0; ; attempt++) {
    try {
      assertion();
      return;
    } catch (error) {
      if (attempt === 30) throw error;
    }
    await act(async () => {
      await new Promise<void>((resolve) => setTimeout(resolve, 5));
    });
  }
}

function button(label: string, parent: ParentNode = container) {
  return [...parent.querySelectorAll("button")].find(
    (item) => item.textContent?.trim() === label,
  );
}

async function click(label: string, parent?: ParentNode) {
  const target = button(label, parent);
  expect(target).toBeDefined();
  await act(async () => target?.click());
}

function card() {
  return container.querySelector("article")!;
}

it("uses the Desk client, forwards page parameters and cancellation, and validates responses", async () => {
  const abort = new AbortController();
  respond = (url, init) => {
    expect(url.pathname).toBe("/api/actionability");
    expect(url.search).toBe("?group=past&limit=5&offset=0");
    expect(init?.signal).toBe(abort.signal);
    expect(init?.method).toBe("GET");
    expect(init?.cache).toBe("no-store");
    return page([], 14);
  };
  expect(
    await fetchActionability(
      { group: "past", limit: 5, offset: 0 },
      abort.signal,
    ),
  ).toEqual({
    items: [],
    rev: 14,
    counts,
  });
  respond = () => page([{ ...step, group: "waiting" }]);
  const invalid = await fetchActionability().catch((error: unknown) => error);
  expect(invalid).toBeInstanceOf(Error);
});

it("derives the total from an actionability server page with group counts", async () => {
  const body = `{
    "items": [{
      "task_id": "f70e951f-2c39-4c54-8813-5fc0fbcacad7",
      "lifecycle": "cancelled",
      "phase": "done",
      "group": "past",
      "owner": { "kind": "none" },
      "reason": "cancelled",
      "completion": {
        "accepted": false,
        "merge_verified": false,
        "deployment_confirmed": false
      }
    }],
    "counts": { "mine": 51, "other": 1, "past": 50 },
    "rev": 14
  }`;
  respond = () =>
    new Response(body, { headers: { "Content-Type": "application/json" } });

  const result = await fetchActionability({ group: "past", limit: 1 });
  expect(result.items).toHaveLength(1);
  expect(result.counts).toEqual({ mine: 51, other: 1, past: 50, total: 102 });
});

it("accepts an empty actionability owner ID", async () => {
  const owner = { kind: "system", id: "" };
  respond = () => page([{ ...other, owner }]);

  const result = await fetchActionability({ group: "other" });
  expect(result.items[0]?.owner).toEqual(owner);
});

it("uses exact group totals and opens one selected card with the server explanation and action binding", async () => {
  respond = () =>
    page([
      step,
      {
        ...step,
        task_id: "plan",
        title: "Prepare plan",
        primary_part: undefined,
        primary_action: "plan",
        available_actions: ["plan"],
      },
    ]);
  const commands: BoundActionabilityCommand[] = [];
  await render({
    onAction: (command) => {
      commands.push(command);
    },
  });
  await until(() =>
    expect(card()?.querySelector("h3")?.textContent).toBe("Verify migration"),
  );
  expect(button("Your decision 51")).toBeDefined();
  expect(button("No action needed from you 2")).toBeDefined();
  expect(button("History 50")).toBeDefined();
  expect(card().querySelectorAll("button")).toHaveLength(1);
  expect(card().textContent).toContain("The result is awaiting review.");
  expect(card().textContent).toContain("How the action was chosen");
  expect(card().textContent).toContain("Delegated automation");
  expect(card().textContent).toContain("Deployment confirmedNo");
  await click("Review result", card());
  await until(() =>
    expect(commands).toEqual([
      {
        taskId: "migration",
        part: "R2",
        projectId: "project",
        rev: 12,
        action: review,
      },
    ]),
  );
  await click("Prepare plan");
  expect(card().querySelector("h3")?.textContent).toBe("Prepare plan");
  expect(button("Prepare plan", card())).toBeDefined();
});

it("searches the page, navigates groups and offsets, and shows external signals on demand", async () => {
  respond = (url) => {
    if (url.pathname === "/api/signals") return Response.json({ signals: [] });
    if (url.searchParams.get("group") === "other") return page([other]);
    return page(url.searchParams.get("offset") === "50" ? [] : [step]);
  };
  await render({ onAction: () => {} });
  await until(() => expect(button("Next page")).toBeDefined());
  const search =
    container.querySelector<HTMLInputElement>("input[type=search]")!;
  await act(async () => {
    search.value = "unmatched";
    search.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
  });
  expect(button("Verify migration")).toBeUndefined();
  expect(button("Your decision 51")).toBeDefined();
  await click("Next page");
  await until(() =>
    expect(requests.at(-1)?.search).toBe("?group=mine&limit=50&offset=50"),
  );
  await click("No action needed from you 2");
  await until(() =>
    expect(card()?.querySelector("h3")?.textContent).toBe("Prepare release"),
  );
  expect(card().querySelector("button")).toBeNull();
  expect(requests.some((url) => url.pathname === "/api/signals")).toBe(false);
  await click("External signals");
  await until(() =>
    expect(container.textContent).toContain("No external signals yet."),
  );
  expect(card()).toBeNull();
  await click("External signals");
  expect(card().querySelector("h3")?.textContent).toBe("Prepare release");
});

it("blocks a stale click and replaces the card from the new revision", async () => {
  let calls = 0;
  respond = () =>
    ++calls === 1
      ? page()
      : page([{ ...step, title: "Moved on", primary_action: null }], 13);
  const commands: BoundActionabilityCommand[] = [];
  await render({
    onAction: (command) => {
      commands.push(command);
    },
  });
  await until(() => expect(button("Review result")).toBeDefined());
  await click("Review result");
  await until(() => expect(card()?.textContent).toContain("Moved on"));
  expect(container.querySelector("[role=alert]")?.textContent).toContain(
    "Desk has changed",
  );
  expect(commands).toEqual([]);
  expect(button("Review result")).toBeUndefined();
});

it("refreshes the projection when the command handler reports a conflict", async () => {
  let updated = false;
  respond = () =>
    updated ? page([{ ...step, primary_action: null }], 13) : page();
  await render({
    onAction: () => {
      updated = true;
      throw new DeskApiError(409, "Conflict");
    },
  });
  await until(() => expect(button("Review result")).toBeDefined());
  await click("Review result");
  await until(() => expect(button("Review result")).toBeUndefined());
  expect(container.querySelector("[role=alert]")?.textContent).toContain(
    "Desk has changed",
  );
});

it("uses a read-only local snapshot when the route is unavailable and surfaces forbidden reads", async () => {
  let status = 404;
  respond = () => Response.json({}, { status });
  const snapshot = {
    data: {
      tasks: [
        {
          id: "local",
          number: 7,
          title: "Local work",
          state: "results_due",
          actionability: {
            primary_action: {
              kind: "review_result",
              label: "Review result",
              actor: "human_direct",
            },
          },
        },
      ],
    },
  };
  await render({
    snapshot,
    onAction: () => {
      throw new Error("Unexpected action");
    },
  });
  await until(() => expect(card()?.textContent).toContain("Local work"));
  expect(button("Your decision 1")).toBeDefined();
  expect(button("Review result")).toBeUndefined();
  status = 403;
  await act(async () => {
    await client.invalidateQueries({ queryKey: ["actionability"] });
  });
  await until(() =>
    expect(container.querySelector("[role=alert]")?.textContent).toContain(
      "Could not load",
    ),
  );
  expect(card()).toBeNull();
});

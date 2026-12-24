import { afterEach, expect, it } from "bun:test";
import { ZodError } from "zod";
import { fetchActionability } from "./actionability";

const task = {
  task_id: "migration",
  lifecycle: "cancelled",
  phase: "done",
  group: "past",
  owner: { kind: "none" },
  reason: "cancelled",
  completion: {
    accepted: false,
    merge_verified: false,
    deployment_confirmed: false,
  },
};
const counts = { mine: 51, other: 1, past: 50, total: 102 };

const originalFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = originalFetch;
});

function mockResponse(body: unknown) {
  globalThis.fetch = (async () => Response.json(body)) as typeof fetch;
}

it("uses the Desk client, forwards page parameters and cancellation, and validates responses", async () => {
  const { signal } = new AbortController();
  const page = { items: [], counts, rev: 14 };
  globalThis.fetch = (async (input, init) => {
    expect(String(input)).toBe("/api/actionability?group=past&limit=5&offset=0");
    expect(init?.method).toBe("GET");
    expect(init?.cache).toBe("no-store");
    expect(init?.signal).toBe(signal);
    return Response.json(page);
  }) as typeof fetch;

  expect(await fetchActionability({ group: "past", limit: 5, offset: 0 }, signal))
    .toEqual(page);

  mockResponse({ ...page, items: [{ ...task, group: "waiting" }] });
  const invalid = await fetchActionability().catch((error: unknown) => error);
  expect(invalid).toBeInstanceOf(ZodError);
  expect((invalid as ZodError).issues.map(({ path }) => path))
    .toEqual([["items", 0, "group"]]);
});

it("derives the total from an actionability server page with group counts", async () => {
  mockResponse({
    items: [task],
    counts: { mine: 51, other: 1, past: 50 },
    rev: 14,
  });

  expect(await fetchActionability({ group: "past", limit: 1 }))
    .toEqual({ items: [task], counts, rev: 14 });
});

it("accepts an empty actionability owner ID", async () => {
  const owner = { kind: "system", id: "" };
  mockResponse({ items: [{ ...task, owner }], counts, rev: 14 });

  const result = await fetchActionability();
  expect(result.items[0]?.owner).toEqual(owner);
});

it("forwards include_closed query parameter to /api/actionability", async () => {
  const urls: string[] = [];
  const page = { items: [task], counts, rev: 15 };
  globalThis.fetch = (async (input) => {
    urls.push(String(input));
    return Response.json(page);
  }) as typeof fetch;

  await fetchActionability({ include_closed: true, limit: 200 });
  await fetchActionability({ include_closed: false, limit: 50, offset: 50 });

  expect(urls).toEqual([
    "/api/actionability?include_closed=true&limit=200",
    "/api/actionability?include_closed=false&limit=50&offset=50",
  ]);
});

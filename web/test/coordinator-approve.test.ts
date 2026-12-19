import { afterEach, expect, it } from "bun:test";
import { approveDispatchesByProfile } from "@/features/coordinator/use-coordinator";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

const selections = [
  { id: 1, profileId: "codex" },
  { id: 2, profileId: "codex" },
  { id: 3, profileId: "claude" },
];

it("counts only returned starts and separates pending and failed dispatches", async () => {
  const replies = [
    [{ id: 1, status: "running" }, { id: 2, status: "failed" }],
    [{ id: 3, status: "queued" }],
  ];
  globalThis.fetch = (async () => Response.json({ dispatches: replies.shift() })) as typeof fetch;
  expect(await approveDispatchesByProfile(selections)).toEqual({ started: 1, queued: 1, failed: 1 });
});

it("does not infer starts from missing, duplicate or unrelated results", async () => {
  const rows = [{ id: 1, status: "running" }, { id: 1, status: "running" }, { id: 8, status: "running" }];
  const replies = [rows, null];
  globalThis.fetch = (async () => Response.json({ dispatches: replies.shift() })) as typeof fetch;
  expect(await approveDispatchesByProfile(selections)).toEqual({ started: 1, queued: 0, failed: 0 });
});

it("reports confirmed results if the next profile fails", async () => {
  const replies = [
    Response.json({ dispatches: [{ id: 1, status: "completed" }, { id: 2, status: "queued" }] }),
    Response.json({ detail: "max_parallel=2" }, { status: 400 }),
  ];
  globalThis.fetch = (async () => replies.shift()) as typeof fetch;
  const result = await approveDispatchesByProfile(selections).catch((err: Error) => err.message);
  expect(result).toMatch(/Запущено 1 из 3.*В очереди 1.*max_parallel=2/);
});

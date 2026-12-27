import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import {
  environmentManager,
  QueryClient,
  QueryClientProvider,
} from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import type { TaskAttention } from "@/api/desk/attention";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../../test/with-window";
import {
  ATTENTION_REFRESH_INTERVAL_MS,
  TaskAttentionBadge,
} from "./task-attention-badge";

type SummaryStatus = TaskAttention["summary"]["status"];

function attentionResponse(
  status: SummaryStatus,
  byStatus: Record<string, number>,
) {
  const entries = Object.entries(byStatus).flatMap(([entryStatus, count]) =>
    Array.from({ length: count }, () => ({
      id: 1,
      source_letter_id: 42,
      source_uri: "vernier://self/this/-/letters/42",
      status: entryStatus,
      created_at: "2026-12-24T10:00:00Z",
    })),
  );
  return Response.json({
    task_id: "task-uuid",
    entries: entries.length ? entries : null,
    summary: { status, total: entries.length, by_status: byStatus },
  });
}

describe("Task Attention badge", () => {
  const initialLocale = getLocale();
  const requests: Parameters<typeof fetch>[] = [];
  const responses: (() => Response | Promise<Response>)[] = [];
  const fetchMock: typeof fetch = async (...args) => {
    requests.push(args);
    const respond = responses.shift();
    if (!respond) throw new Error("Missing test response");
    return respond();
  };
  let dom: JSDOM;
  let root: Root;
  let container: HTMLElement;
  let queryClient: QueryClient;
  let restoreGlobals: () => void;

  const flush = () =>
    act(async () => {
      await new Promise((r) => setTimeout(r, 0));
    });

  const renderBadge = async (element: ReactElement) => {
    await act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>{element}</QueryClientProvider>,
      ),
    );
    await flush();
  };

  beforeEach(() => {
    dom = new JSDOM("<div id='root'></div>", {
      url: "http://localhost",
      pretendToBeVisual: true,
    });
    requests.length = 0;
    responses.length = 0;
    environmentManager.setIsServer(() => false);
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    restoreGlobals = overrideGlobals({
      fetch: fetchMock,
      window: dom.window,
      document: dom.window.document,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    setLocale("en", { persist: false, notifyBridge: false });
    container = document.getElementById("root")!;
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    queryClient.clear();
    environmentManager.setIsServer(() => typeof window === "undefined");
    restoreGlobals();
    dom.window.close();
    setLocale(initialLocale, { persist: false, notifyBridge: false });
  });

  const statusCases = [
    ["pending", { pending: 1 }, "Waiting"],
    ["processing", { claimed: 1 }, "Processing"],
    ["processing", { routing: 1, waiting_worker: 1 }, "Processing"],
    ["processing", { waiting_worker: 1 }, "Sent to worker"],
    ["processed", { replied: 1 }, "Replied"],
    ["processed", { completed: 1 }, "Processed"],
    ["needs_operator", { waiting_approval: 1 }, "Paused"],
    ["needs_operator", { escalated: 1 }, "Paused"],
    ["pending", { deferred: 1 }, "Paused"],
    ["pending", { pending: 1, deferred: 1 }, "Waiting"],
  ] satisfies [SummaryStatus, Record<string, number>, string][];

  for (const [status, counts, label] of statusCases) {
    it(`renders ${status} with ${Object.keys(counts).join(" and ")} as ${label}`, async () => {
      responses.push(() => attentionResponse(status, counts));
      await renderBadge(<TaskAttentionBadge taskId="VRN-1101" />);
      expect(
        container.querySelector('[role="status"] [data-slot="badge"]')
          ?.textContent,
      ).toBe(label);
    });
  }

  it("encodes the task reference and hides the badge for an empty queue", async () => {
    responses.push(() => attentionResponse("empty", {}));
    await renderBadge(<TaskAttentionBadge taskId="task/ref" />);

    expect(requests).toHaveLength(1);
    const [[url, options]] = requests;
    expect(url).toBe("/api/tasks/task%2Fref/attention");
    expect(options?.method).toBe("GET");
    expect(options?.cache).toBe("no-store");
    expect(container.querySelector('[data-slot="badge"]')).toBeNull();
  });

  it("hides the badge when the task status is unavailable", async () => {
    responses.push(() => new Response(null, { status: 404 }));
    await renderBadge(<TaskAttentionBadge taskId="VRN-1101" />);
    expect(container.querySelector('[data-slot="badge"]')).toBeNull();
  });

  it("refreshes an open thread and displays the current label in Russian", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    let refresh: (() => void) | undefined;
    const origSetInterval = globalThis.setInterval;
    const origClearInterval = globalThis.clearInterval;
    const restoreInterval = overrideGlobals({
      setInterval: (handler: () => void, delay?: number, ...args: unknown[]) => {
        if (delay !== ATTENTION_REFRESH_INTERVAL_MS) {
          return origSetInterval(handler, delay, ...args);
        }
        refresh = () => handler();
        return origSetInterval(() => {}, delay);
      },
      clearInterval: (id: ReturnType<typeof origSetInterval>) => {
        origClearInterval(id);
      },
    });
    responses.push(
      () => attentionResponse("empty", {}),
      () => attentionResponse("processing", { waiting_worker: 1 }),
    );

    try {
      await renderBadge(<TaskAttentionBadge taskId="VRN-1101" />);
      expect(container.textContent).toBe("");
      expect(refresh).toBeDefined();
      await act(async () => refresh?.());
      await flush();
      expect(container.textContent).toBe("Передано воркеру");
    } finally {
      restoreInterval();
    }
  });

  it("aborts an in-flight read and ignores its result when switching tasks", async () => {
    let finishFirstRequest: ((response: Response) => void) | undefined;
    responses.push(
      () =>
        new Promise((resolve) => {
          finishFirstRequest = resolve;
        }),
      () => attentionResponse("empty", {}),
    );

    await renderBadge(<TaskAttentionBadge taskId="VRN-1101" />);
    const firstSignal = requests[0]?.[1]?.signal;
    expect(firstSignal?.aborted).toBe(false);
    await renderBadge(<TaskAttentionBadge taskId="VRN-1102" />);
    expect(firstSignal?.aborted).toBe(true);
    await act(async () =>
      finishFirstRequest?.(attentionResponse("pending", { pending: 1 })),
    );
    expect(container.querySelector('[data-slot="badge"]')).toBeNull();
  });
});

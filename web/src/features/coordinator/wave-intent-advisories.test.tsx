import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { RawIntentDriftAdvisory } from "@/api/desk/types";
import { getGetTaskDetailQueryKey } from "@/api/generated/desk";
import { makeCoordStatus, makeResumableDispatch } from "../../../test/coordinator-ui-fixtures";
import { overrideGlobals } from "../../../test/with-window";
import { SettingsRunnersSection } from "./chat-settings-drawer";
import { ChatLiveAgentsDock } from "./chat-live-agents-dock";
import type { CoordinatorStatusResponse, Dispatch, Waiting } from "./types";
import type { DispatchApprovalSelection } from "./use-coordinator";

const TASK_ID = "00000000-0000-0000-0000-000000000389";
const DETAIL_KEY = getGetTaskDetailQueryKey("VRN-389");
const PREVIEW = "[data-chat-settings-wave-preview]";
const ADVISORY = "[data-wave-intent-advisory]";

function pending(overrides: Partial<Dispatch> = {}) {
  return makeResumableDispatch({ status: "pending_confirm", task_id: TASK_ID, ...overrides });
}

function waiting(task: string, part: string): Waiting {
  return { task, part, plan: 1, state: "missing", reason: "dependency", reasons: [{ code: "dependency", message: "dependency" }] };
}

function advisory(overrides: Partial<RawIntentDriftAdvisory> = {}): RawIntentDriftAdvisory {
  return {
    code: "intent_drift_risk", task_id: TASK_ID, part: "R1", plan_rev: 1,
    score: 70, affected_tasks: 4, sample_tasks: 5, message: "Earlier plans often needed rework",
    ...overrides,
  };
}

function detail(plan: number, advisories?: RawIntentDriftAdvisory[]) {
  return { rev: 42, task: { id: TASK_ID, number: 389, plan, intent_drift_advisories: advisories } };
}

function mountPreview(respond: (url: string) => Response) {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
  const calls: string[] = [];
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    Element: dom.window.Element,
    Node: dom.window.Node,
    MutationObserver: dom.window.MutationObserver,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (url: string) => {
      const path = new URL(url, dom.window.location.href).pathname;
      calls.push(path);
      return respond(path);
    },
  });
  const container = dom.window.document.body;
  const root = createRoot(container);
  const client = new QueryClient({ defaultOptions: { queries: { gcTime: Infinity } } });
  const approvals: DispatchApprovalSelection[][] = [];
  const skips: number[][] = [];
  const opened: string[] = [];
  const refreshes: string[] = [];

  return {
    calls, client, container, approvals, skips, opened, refreshes,
    async render(status: CoordinatorStatusResponse, enabled = true) {
      await act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <SettingsRunnersSection
              section="runners" status={status} runners={[]} enabled={enabled} busyAction={null}
              onSectionChange={() => {}} onClose={() => {}}
              onRefreshPlan={async () => { refreshes.push("plan"); }}
              onOpenTask={(key) => { opened.push(key); }}
            />
            <ChatLiveAgentsDock
              status={status} runners={[]} enabled={enabled} busyAction={null} initialExpanded
              onApprove={(selections) => { approvals.push(selections); }}
              onSkip={(ids) => { skips.push(ids); }}
            />
          </QueryClientProvider>,
        );
      });
    },
    async unmount() {
      await flushUpdates();
      await act(async () => root.unmount());
      client.clear();
      restore();
      dom.window.close();
    },
  };
}

async function flushUpdates() {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 5)); });
}

async function waitFor(predicate: () => boolean) {
  const deadline = Date.now() + 1_000;
  do {
    await flushUpdates();
  } while (!predicate() && Date.now() < deadline);
  expect(predicate()).toBe(true);
}

function rowAdvisory(container: HTMLElement, part: string) {
  const buttons = Array.from(container.querySelectorAll(`${PREVIEW} button`));
  const button = buttons.find((candidate) => candidate.textContent?.trim() === part);
  expect(button).toBeDefined();
  return button?.parentElement?.parentElement?.querySelector(ADVISORY)?.textContent;
}

async function clickDispatchControls(container: HTMLElement) {
  const buttons = Array.from(container.querySelectorAll<HTMLButtonElement>("[data-dock-pending-dispatch] button"));
  expect(buttons.map((button) => button.disabled)).toEqual([false, false]);
  await act(async () => buttons.forEach((button) => button.click()));
}

describe("Wave Plan Preview Intent Drift", () => {
  it("uses the shared detail cache and annotates only matching pending and waiting task parts and revisions", async () => {
    const harness = mountPreview(() => new Response(null, { status: 404 }));
    try {
      harness.client.setQueryData(DETAIL_KEY, detail(1, [
        advisory(),
        advisory({ code: "intent_drift_check_gap", part: "R2" }),
        advisory({ code: "intent_drift_check_gap", task_id: "another-task" }),
        advisory({ code: "intent_drift_companion_path", plan_rev: 2 }),
      ]));
      await harness.render({
        ...makeCoordStatus([pending()]),
        waiting: [waiting("VRN-389", "R2"), waiting("VRN-389", "R3")],
      });

      expect(harness.calls).toEqual([]);
      const pendingWarning = rowAdvisory(harness.container, "VRN-389 R1");
      expect(pendingWarning).toContain("Elevated drift risk · 70/100 · 4/5 tasks");
      expect(pendingWarning).not.toContain("Review check coverage");
      expect(pendingWarning).not.toContain("Review companion paths");
      expect(rowAdvisory(harness.container, "VRN-389 R2")).toContain("Review check coverage");
      expect(rowAdvisory(harness.container, "VRN-389 R3")).toBeUndefined();
      expect(harness.container.querySelector(PREVIEW)?.textContent).toContain("dependency");
      const taskButton = Array.from(harness.container.querySelectorAll<HTMLButtonElement>(`${PREVIEW} button`))
        .find((button) => button.textContent?.trim() === "VRN-389 R2");
      await act(async () => taskButton?.click());
      expect(harness.opened).toEqual(["VRN-389"]);
      await clickDispatchControls(harness.container);
      expect(harness.approvals).toEqual([[{ id: 301, profileId: "agy" }]]);
      expect(harness.skips).toEqual([[301]]);
    } finally {
      await harness.unmount();
    }
  });

  it("bounds and deduplicates detail reads for visible live rows", async () => {
    const harness = mountPreview(() => Response.json(detail(1)));
    const status = {
      ...makeCoordStatus([
        pending(),
        ...Array.from({ length: 10 }, (_, i) => pending({ id: 400 + i, task_key: `VRN-${400 + i}` })),
        pending({ id: 500, task_key: "VRN-500", status: "running" }),
      ]),
      waiting: [waiting("VRN-389", "R2"), ...Array.from({ length: 5 }, (_, i) => waiting(`VRN-${600 + i}`, "R1"))],
    };
    try {
      await harness.render(status, false);
      expect(harness.calls).toEqual([]);
      await harness.render(status);
      await waitFor(() => harness.client.isFetching() === 0);
      expect(harness.calls).toHaveLength(10);
      expect(new Set(harness.calls).size).toBe(10);
      expect(harness.calls).toContain("/api/tasks/VRN-389");
      expect(harness.calls).toContain("/api/tasks/VRN-603");
      expect(harness.calls).not.toContain("/api/tasks/VRN-500");
      expect(harness.calls).not.toContain("/api/tasks/VRN-604");
      expect(harness.container.querySelector(PREVIEW)?.textContent).toContain("VRN-409 R1");
    } finally {
      await harness.unmount();
    }
  });

  it("refreshes visible details and discards failed reads and outdated plan revisions without blocking dispatch", async () => {
    let response: () => Response = () => Response.json(detail(1));
    const harness = mountPreview(() => response());
    try {
      await harness.render(makeCoordStatus([pending()]));
      await waitFor(() => harness.client.getQueryState(DETAIL_KEY)?.status === "success");
      expect(rowAdvisory(harness.container, "VRN-389 R1")).toBeUndefined();
      await clickDispatchControls(harness.container);

      response = () => Response.json(detail(1, [advisory()]));
      const refresh = harness.container.querySelector<HTMLButtonElement>(`${PREVIEW} button`)!;
      await act(async () => refresh.click());
      await waitFor(() => Boolean(harness.container.querySelector(ADVISORY)));
      expect(harness.calls).toHaveLength(2);
      expect(harness.refreshes).toEqual(["plan"]);

      response = () => new Response(null, { status: 503 });
      await act(async () => refresh.click());
      await waitFor(() => !harness.container.querySelector(ADVISORY));
      expect(harness.calls).toHaveLength(3);
      await clickDispatchControls(harness.container);

      response = () => Response.json(detail(1, [advisory(), advisory({ part: "R2" })]));
      await harness.render({
        ...makeCoordStatus([pending({ plan_version: 2 })]),
        waiting: [waiting("VRN-389", "R2")],
      });
      await waitFor(() => harness.client.getQueryState(DETAIL_KEY)?.status === "success");
      expect(harness.calls).toHaveLength(4);
      expect(rowAdvisory(harness.container, "VRN-389 R1")).toBeUndefined();
      expect(rowAdvisory(harness.container, "VRN-389 R2")).toBeUndefined();
      expect(refresh.disabled).toBe(false);
      await clickDispatchControls(harness.container);
      expect(harness.approvals).toHaveLength(3);
      expect(harness.skips).toHaveLength(3);
    } finally {
      await harness.unmount();
    }
  });
});

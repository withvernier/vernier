import { getLocale, ensureLocaleLoaded, setLocale } from "@/lib/i18n";
import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { overrideGlobals } from "../../../test/with-window";
import type { OnActionabilityAction } from "./actionability-card";
import {
  type ActionabilitySnapshot,
  adaptActionabilitySnapshot,
  buildActionabilityQueue,
  type TaskActionabilityDTO,
} from "./actionability-model";
import { ActionabilityQueue } from "./actionability-queue";

const direct = {
  primary_action: {
    kind: "review_result",
    label: "Review result",
    actor: "human_direct",
    part_key: "R2",
    request_id: 29,
  },
  explanation: "R2 is waiting for a human review after verification.",
  participants: [
    { kind: "human_direct", label: "Reviewer" },
    { kind: "delegated_auto", label: "Coordinator" },
  ],
  policy: { rule: "manual_review" },
} satisfies TaskActionabilityDTO;

const delegated = {
  primary_action: {
    kind: "run_checks",
    label: "Run checks",
    actor: "delegated_auto",
  },
  explanation: "The coordinator is responsible for verification.",
} satisfies TaskActionabilityDTO;

const reviewTask = {
  id: "review",
  number: 10,
  title: "Review migration",
  state: "results_due",
  parts: [
    { key: "R1", text: "Update schema" },
    { key: "R2", text: "Verify rollout" },
  ],
  actionability: direct,
};

const snapshot = {
  task_prefix: "OPS",
  data: {
    tasks: [
      reviewTask,
      {
        id: "auto",
        number: 11,
        title: "Verify migration",
        state: "in_work",
        actionability: delegated,
      },
      {
        id: "legacy",
        number: 12,
        title: "Prepare release",
        state: "results_due",
      },
      {
        id: "closed",
        number: 13,
        title: "Archive migration",
        state: "results_due",
        closed_status: "done",
        actionability: direct,
      },
    ],
  },
} satisfies ActionabilitySnapshot;

describe("actionability snapshot model", () => {
  it("counts tasks once across groups and retains the selected part and server projection", () => {
    const queue = buildActionabilityQueue(adaptActionabilitySnapshot(snapshot));

    expect(queue.counts).toEqual({ mine: 1, other: 2, past: 1 });
    expect(queue.total).toBe(4);
    expect(queue.groups.mine).toEqual([
      {
        id: "review",
        code: "OPS-10",
        title: reviewTask.title,
        group: "mine",
        parts: reviewTask.parts,
        primaryAction: direct.primary_action,
        projection: direct,
      },
    ]);
    expect(
      queue.groups.other.map(({ id, primaryAction }) => [id, primaryAction]),
    ).toEqual([
      ["auto", null],
      ["legacy", null],
    ]);
    expect(
      queue.groups.past.map(({ id, primaryAction, projection }) => ({
        id,
        primaryAction,
        projection,
      })),
    ).toEqual([{ id: "closed", primaryAction: null, projection: direct }]);
  });

  it("leaves missing and unrecognized actions unavailable and handles empty snapshots", () => {
    const unknownActor = {
      ...direct,
      primary_action: { ...direct.primary_action, actor: "unknown" },
    };
    const tasks = adaptActionabilitySnapshot({
      data: {
        tasks: [
          { ...reviewTask, actionability: unknownActor },
          {
            ...reviewTask,
            id: "idle",
            actionability: { primary_action: null, explanation: "In progress" },
          },
          {
            ...reviewTask,
            id: "done",
            state: "evidence_complete",
            actionability: null,
          },
        ],
      },
    });

    expect(
      tasks.map(({ group, primaryAction }) => [group, primaryAction]),
    ).toEqual([
      ["other", null],
      ["other", null],
      ["past", null],
    ]);
    expect(
      buildActionabilityQueue(adaptActionabilitySnapshot({ data: null })),
    ).toEqual({
      groups: { mine: [], other: [], past: [] },
      counts: { mine: 0, other: 0, past: 0 },
      total: 0,
    });
  });
});

describe("actionability queue and cards", () => {
  let dom: JSDOM;
  let root: Root;
  let container: HTMLElement;
  let restoreGlobals: () => void;
  let initialLocale: string;
  const localeOptions = { persist: false, notifyBridge: false };

  beforeEach(() => {
    initialLocale = getLocale();
    setLocale("en", localeOptions);
    dom = new JSDOM("<div id='root'></div>", { url: "http://localhost" });
    restoreGlobals = overrideGlobals({
      window: dom.window,
      document: dom.window.document,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    container = document.getElementById("root")!;
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    restoreGlobals();
    dom.window.close();
    setLocale(initialLocale, localeOptions);
  });

  function groupRows() {
    return [...container.querySelectorAll("section")].map((section) => ({
      count: Number(section.querySelector('[data-slot="badge"]')?.textContent),
      titles: [...section.querySelectorAll("h3")].map(
        ({ textContent }) => textContent,
      ),
    }));
  }

  async function search(value: string) {
    const input = container.querySelector<HTMLInputElement>(
      'input[type="search"]',
    )!;
    const setValue = Object.getOwnPropertyDescriptor(
      dom.window.HTMLInputElement.prototype,
      "value",
    )!.set!;
    await act(async () => {
      setValue.call(input, value);
      input.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    });
  }

  it("keeps all three counters in sync with case-insensitive search and snapshot updates", async () => {
    const onAction = () => {};
    await act(async () =>
      root.render(
        <ActionabilityQueue snapshot={snapshot} onAction={onAction} />,
      ),
    );

    expect(groupRows()).toEqual([
      { count: 1, titles: ["Review migration"] },
      { count: 2, titles: ["Verify migration", "Prepare release"] },
      { count: 1, titles: ["Archive migration"] },
    ]);
    await search("  OPS-10  rollout  ");
    expect(groupRows()).toEqual([
      { count: 1, titles: ["Review migration"] },
      { count: 0, titles: [] },
      { count: 0, titles: [] },
    ]);

    const updated = {
      ...snapshot,
      data: { tasks: [{ ...reviewTask, state: "done" }] },
    };
    await act(async () =>
      root.render(
        <ActionabilityQueue snapshot={updated} onAction={onAction} />,
      ),
    );
    expect(groupRows()).toEqual([
      { count: 0, titles: [] },
      { count: 0, titles: [] },
      { count: 1, titles: ["Review migration"] },
    ]);
    expect(container.querySelector("button")).toBeNull();

    await search("unrelated");
    expect(groupRows().map(({ count }) => count)).toEqual([0, 0, 0]);
    expect(container.querySelector('[role="status"]')?.textContent).toBe(
      "No matching items found",
    );

    await search("");
    expect(groupRows().map(({ count }) => count)).toEqual([0, 0, 1]);
    expect(container.querySelector('[role="status"]')).toBeNull();
  });

  it("offers one primary action and independently opens folded parts and the inspector", async () => {
    await ensureLocaleLoaded("ru");
    setLocale("ru", localeOptions);
    const actions: Parameters<OnActionabilityAction>[] = [];
    const onAction: OnActionabilityAction = (...args) => {
      actions.push(args);
    };
    await act(async () =>
      root.render(
        <ActionabilityQueue snapshot={snapshot} onAction={onAction} />,
      ),
    );

    expect(
      [...container.querySelectorAll("h2")].map(
        ({ textContent }) => textContent,
      ),
    ).toEqual(["Ваше решение 1", "Без вашего участия 2", "История 1"]);
    const button = container.querySelector("button")!;
    expect(container.querySelectorAll("button")).toHaveLength(1);
    expect(button.textContent).toBe("Review result");
    await act(async () => button.click());
    expect(actions).toEqual([["review", direct.primary_action]]);

    const card = button.closest("article")!;
    const [details, inspector] = card.querySelectorAll("details");
    expect(details.open).toBe(false);
    expect(inspector.open).toBe(false);
    const detailsSummary = details.querySelector("summary")!;
    expect(detailsSummary.textContent).toBe("Подробности");
    detailsSummary.click();
    expect(details.open).toBe(true);
    expect(inspector.open).toBe(false);
    expect(
      [...details.querySelectorAll("li span:first-child")].map(
        ({ textContent }) => textContent,
      ),
    ).toEqual(["R1", "R2"]);
    expect(
      [...details.querySelectorAll("dl div")].map(
        ({ textContent }) => textContent,
      ),
    ).toEqual([
      "Прямое участие человекаReviewer",
      "Делегированная автоматизацияCoordinator",
    ]);
    expect(details.querySelector("button")).toBeNull();

    const inspectorSummary = inspector.querySelector("summary")!;
    expect(inspectorSummary.textContent).toBe("Как выбрано действие");
    inspectorSummary.click();
    detailsSummary.click();
    expect(details.open).toBe(false);
    expect(inspector.open).toBe(true);
    expect(inspector.querySelector("p")?.textContent).toBe(direct.explanation);
    expect(JSON.parse(inspector.querySelector("pre")!.textContent!)).toEqual(
      direct,
    );
    expect(actions).toHaveLength(1);
  });
});

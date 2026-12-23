import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import {
  mergeLetterDetailIntoEntity,
  mergeReviewDetailIntoEntity,
  mergeTaskDetailIntoEntity,
  useHydratedSheetEntity,
} from "@/api/desk/detail";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import type { RawLetter, RawReview, RawTask } from "@/api/desk/types";
import { getGetLetterDetailQueryKey } from "@/api/generated/desk";
import type { RiskProfile } from "@/api/generated/model";
import { buildStreamEntities, type StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const taskId = "11111111-1111-4111-8111-111111111111";
const sha = "0123456789abcdef";

function review(id: number, overrides: Partial<RawReview> = {}): RawReview {
  return {
    id,
    plan: 1,
    key: "R1",
    body: "Short review",
    ref: sha,
    at: "2026-12-20T12:00:00Z",
    decision: "approve",
    reason: "",
    ...overrides,
  };
}

function task(overrides: Partial<RawTask> = {}): RawTask {
  return {
    id: taskId,
    number: 42,
    title: "Update the worker",
    kind: "work",
    state: "open",
    parts: [
      {
        key: "R1",
        text: "Update worker",
        body: "Short part",
        paths: ["old.go"],
      },
    ],
    history: [review(9)],
    ...overrides,
  };
}

function riskProfile(tier: string): RiskProfile {
  return {
    tier,
    source: "measured",
    route: "standard",
    file_count: 1,
    changed_lines: 50,
    lightweight_eligible: false,
    reasons: [],
  };
}

function projectEntity({
  tasks = [],
  letters = [],
  risks = {},
}: {
  tasks?: RawTask[];
  letters?: RawLetter[];
  risks?: Record<string, RiskProfile>;
}): StreamEntity {
  const projection = mapSnapshotToLiveItems({
    project: "vernier",
    scope: "test",
    data: { rev: 1, tasks, letters },
    merges: [],
    repos: {},
    unblocks: {},
    risks,
  });
  return buildStreamEntities(
    projection.tasks,
    projection.items,
    projection.reviews,
  )[0];
}

function question(id: number, body: string, options: string[]): RawLetter {
  return {
    id,
    title: "Choose an approach",
    body,
    sender: "Maintainer",
    status: "pending",
    task: null,
    thread: "mail-13",
    created_at: `2026-12-20T12:${id}:00Z`,
    options,
  };
}

function questionView(entity: StreamEntity | undefined) {
  return {
    id: entity?.liveRef?.letterId,
    letters: entity?.letters.map(({ id }) => id),
    body: entity?.markdownBody,
    liveBody: entity?.liveRef?.markdownBody,
    options: entity?.liveRef?.options,
  };
}

describe("question detail hydration", () => {
  it("ignores a response for the previous question in the same thread", () => {
    const previous = question(13, "Old full question", ["First", "Second"]);
    const current = question(14, "New question preview", [
      "Other",
      "New choice",
    ]);
    const entity = projectEntity({ letters: [current] });
    const merged = mergeLetterDetailIntoEntity(entity, {
      rev: 1,
      letter: previous,
    });

    expect(questionView(merged)).toEqual({
      id: 14,
      letters: [14],
      body: "New question preview",
      liveBody: "New question preview",
      options: ["Other", "New choice"],
    });
  });

  it("uses the new question preview until its own detail is available in an open sheet", async () => {
    const previous = question(13, "Old question preview", ["First", "Second"]);
    const current = question(14, "New question preview", [
      "Other",
      "New choice",
    ]);
    const before = projectEntity({ letters: [previous] });
    const after = projectEntity({ letters: [previous, current] });
    expect(before.id).toBe(after.id);

    const dom = new JSDOM("<div></div>");
    const restore = overrideGlobals({
      window: dom.window,
      document: dom.window.document,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const root = createRoot(dom.window.document.body.firstElementChild!);
    const client = new QueryClient();
    const previousKey = getGetLetterDetailQueryKey("13");
    const currentKey = getGetLetterDetailQueryKey("14");
    client.setQueryData(previousKey, {
      rev: 1,
      letter: { ...previous, body: "Old full question", answer: "First" },
    });
    const views: StreamEntity[] = [];

    function Sheet({ entity }: { entity: StreamEntity }) {
      views.push(useHydratedSheetEntity(entity, { enabled: false }));
      return null;
    }

    const render = (entity: StreamEntity) =>
      act(() =>
        root.render(
          createElement(
            QueryClientProvider,
            { client },
            createElement(Sheet, { entity }),
          ),
        ),
      );

    try {
      await render(before);
      expect(views.at(-1)?.markdownBody).toBe("Old full question");

      await render(after);
      expect(questionView(views.at(-1))).toEqual({
        id: 14,
        letters: [13, 14],
        body: "New question preview",
        liveBody: "New question preview",
        options: ["Other", "New choice"],
      });
      expect(views.at(-1)?.liveRef?.answer).toBeUndefined();
      expect(views.at(-1)?.letters[0]?.body).toBe("Old question preview");

      client.setQueryData(currentKey, {
        rev: 2,
        letter: { ...current, body: "New full question" },
      });
      await render(after);
      expect(questionView(views.at(-1))).toEqual({
        id: 14,
        letters: [13, 14],
        body: "New full question",
        liveBody: "New full question",
        options: ["Other", "New choice"],
      });
    } finally {
      await act(() => root.unmount());
      client.clear();
      restore();
      dom.window.close();
    }
  });
});

describe("task detail hydration", () => {
  it("shows the full part text on an accepted card and updates its review body", () => {
    const summary = projectEntity({ tasks: [task()] });
    const detailedTask = task({
      parts: [
        {
          key: "R1",
          text: "Update worker",
          body: "Full part report",
          state: "accepted",
        },
      ],
      history: [review(9, { body: "Full review report" })],
    });
    const merged = mergeTaskDetailIntoEntity(summary, {
      rev: 2,
      task: detailedTask,
    });

    expect(summary.liveRef?.requestId).toBeUndefined();
    expect(merged.markdownBody).toBe("Full part report");
    expect(merged.parts[0]?.body).toBe("Full part report");
    expect(merged.reviewItem?.body).toBe("Full review report");
  });

  it("uses the current part paths on the card, including a cleared list", () => {
    const summary = projectEntity({ tasks: [task()] });
    for (const paths of [["new.go", "helper.go"], []]) {
      const detailedTask = task({
        parts: [
          { key: "R1", text: "Update worker", paths },
          { key: "R2", text: "Update caller", paths: paths.slice(0, 1) },
        ],
      });
      const merged = mergeTaskDetailIntoEntity(summary, {
        rev: 2,
        task: detailedTask,
      });
      const fresh = projectEntity({ tasks: [detailedTask] });

      expect(merged.paths).toEqual(paths);
      expect(merged.paths).toEqual(fresh.paths);
      expect(merged.parts).toEqual(fresh.parts);
    }
  });

  it("refreshes assessed and result risk on the card, task, and history", () => {
    const oldTask = task({
      history: [review(9, { result_risk: { tier: "low" } })],
    });
    const riskKey = `task:${taskId}`;
    const summary = projectEntity({
      tasks: [oldTask],
      risks: { [riskKey]: riskProfile("low") },
    });
    const detailedTask = task({
      history: [
        review(10, {
          result_risk: {
            tier: "high",
            reason: "Changes affect release packaging",
          },
        }),
        review(9, { result_risk: { tier: "medium" } }),
      ],
    });
    const risk = riskProfile("high");
    const risks = { [riskKey]: risk };
    const fresh = projectEntity({ tasks: [detailedTask], risks });

    for (const singleRisk of [risk, undefined]) {
      const merged = mergeTaskDetailIntoEntity(summary, {
        rev: 2,
        task: detailedTask,
        risk: singleRisk,
        risks,
      });

      expect(merged.risk).toBe(fresh.risk);
      expect(merged.taskItem?.risk).toBe(fresh.taskItem?.risk);
      expect(merged.resultRisk).toEqual(fresh.resultRisk);
      expect(merged.taskItem?.resultRisk).toEqual(fresh.taskItem?.resultRisk);
      expect(merged.history[0]?.resultRisk?.tier).toBe("high");
    }
  });
});

describe("review detail hydration", () => {
  it("keeps the specification identifier and files together when the change is replaced", () => {
    const oldSpec = {
      change: "old",
      files: [{ path: "old.md", body: "Old proposal" }],
    };
    const baseline = projectEntity({
      tasks: [
        task({
          history: [review(9, { openspec: oldSpec })],
        }),
      ],
    });
    const entity = {
      ...baseline,
      liveRef: { requestId: 9, openspec: oldSpec },
    };

    for (const files of [[], [{ path: "new.md", body: "New proposal" }]]) {
      const openspec = { change: "new", files };
      const merged = mergeReviewDetailIntoEntity(entity, {
        rev: 2,
        task_id: taskId,
        review: review(9, { openspec }),
      });

      expect(merged.openspecChange).toBe("new");
      expect(merged.openspecFiles).toEqual(files);
      expect(merged.liveRef?.openspec).toEqual(openspec);
      expect(merged.reviewItem?.openspec).toEqual(openspec);
    }
  });

  it("keeps the matching review's guard and failed check when adding the evidence report", () => {
    const checkout = { branch: "worker", base: "main", run: 22 };
    const commits = { vernier: sha };
    const knownReview = review(9, { commits, checkout });
    const withChecks = task({
      history: [knownReview],
      parts: [
        {
          key: "R1",
          text: "Update worker",
          test_guard: { request: 9, code_sha: sha, passed: true },
          check_outcomes: [
            {
              source: "required",
              check_key: "bun test",
              passed: false,
              exit_code: 1,
              duration_ms: 21,
              run: checkout.run,
              code_sha: sha,
            },
          ],
        },
      ],
    });
    const entity = projectEntity({ tasks: [withChecks] });
    const evidence = [
      {
        scenario: "Run tests",
        status: "failed",
        required: true,
        report: "One test failed",
      },
    ];
    const detailedReview = { ...knownReview, evidence };
    const merged = mergeReviewDetailIntoEntity(entity, {
      rev: 2,
      task_id: taskId,
      review: detailedReview,
    });
    const fresh = mergeTaskDetailIntoEntity(entity, {
      rev: 2,
      task: { ...withChecks, history: [detailedReview] },
    });

    expect(merged.history[0]?.guardPassed).toBe(true);
    expect(merged.history[0]?.checkOutcomes?.[0]?.passed).toBe(false);
    expect(merged.history[0]?.evidence).toEqual(evidence);
    expect(merged.history).toEqual(fresh.history);
  });

  it("inserts a newly hydrated review in descending request order", () => {
    const entity = projectEntity({
      tasks: [task({ history: [review(10), review(8)] })],
    });
    const incoming = {
      rev: 2,
      task_id: taskId,
      review: review(9, { body: "Recovered review" }),
    };
    const merged = mergeReviewDetailIntoEntity(entity, incoming);
    const reapplied = mergeReviewDetailIntoEntity(merged, incoming);

    expect(merged.history.map(({ id }) => id)).toEqual([10, 9, 8]);
    expect(reapplied.history.map(({ id }) => id)).toEqual([10, 9, 8]);
    expect(entity.history.map(({ id }) => id)).toEqual([10, 8]);
  });
});

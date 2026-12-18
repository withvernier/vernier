import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getRunners, postRunnerLaunch, postRunnerStop } from "@/api/generated/desk";
import { EntitySheet } from "@/features/desk/sheets/entity-sheet";
import { PolicyProfileBadge, runnerStatusMeta } from "@/features/desk/sheets/sheet-labels";
import type { StreamEntity } from "@/lib/stream-items";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function makeTaskEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "task-312",
    code: "VRN-312",
    number: 312,
    title: "Профили риска и runner в Desk",
    kind: "work",
    level: "L2",
    risk: "medium",
    riskReason: "Затронут рабочий код",
    origin: "internal",
    isPending: false,
    state: "results_due",
    unread: false,
    time: "14:40",
    author: "Агент",
    summary: "ok",
    branch: "main",
    parentTaskId: null,
    paths: ["internal/desk/policy.go"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      { key: "R1", text: "Zero-config", state: "accepted", paths: ["cmd/vrn/demo.go"], requiredChecks: [] },
      { key: "R2", text: "Policy and runner", state: "missing", paths: ["internal/desk/policy.go"], requiredChecks: [] },
    ],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: false,
    ...overrides,
  };
}

describe("PolicyProfileBadge and runnerStatusMeta", () => {
  it("renders policy profile badge with profile name, level, and fail-closed tone", () => {
    const strictHtml = renderToStaticMarkup(
      React.createElement(PolicyProfileBadge, {
        profile: "strict",
        level: "L3",
        tier: "high",
        matchedRules: ["floor:security-hooks"],
      }),
    );
    expect(strictHtml).toContain('data-policy-profile="strict"');
    expect(strictHtml).toContain('data-policy-level="L3"');
    expect(strictHtml).toContain("Профиль: strict · L3");

    const failClosedHtml = renderToStaticMarkup(
      React.createElement(PolicyProfileBadge, {
        profile: "fail-closed",
        level: "L3",
        tier: "high",
      }),
    );
    expect(failClosedHtml).toContain('data-policy-profile="fail-closed"');
    expect(failClosedHtml).toContain("text-danger-fg");
  });

  it("maps runner statuses to Russian labels", () => {
    expect(runnerStatusMeta("running").label).toBe("Выполняется");
    expect(runnerStatusMeta("exited").label).toBe("Завершён");
    expect(runnerStatusMeta("stopped").label).toBe("Остановлен");
    expect(runnerStatusMeta("failed").label).toBe("Ошибка");
  });
});

describe("EntitySheet runner panel removal", () => {
  it("is no longer rendered inside EntitySheet task cards", () => {
    const entity = makeTaskEntity();
    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, {
        entity,
        allEntities: [entity],
        remarks: [],
        replyTargetId: null,
        diffOpen: false,
        specOpen: false,
        nav: {
          openTask: () => {},
          openTaskThread: () => {},
          openReview: () => {},
          openKnowledge: () => {},
        },
        canClose: false,
        onOpenDiffSheet: () => {},
        onOpenSpecSheet: () => {},
        onCloseSheet: () => {},
        onOpenRelatedTask: () => {},
        onSelectReplyTarget: () => {},
        onQuoteToReply: () => {},
        onAddTextRemark: () => {},
        onUpdateRemark: () => {},
        onDeleteRemark: () => {},
        onAnswerQuestion: () => {},
        onDecideCritical: () => {},
        onOpenReturnDialog: () => {},
        onOpenCloseDialog: () => {},
      }),
    );

    expect(html).toContain("VRN-312");
    expect(html).not.toContain('data-runner-panel="VRN-312"');
    expect(html).not.toContain("data-runner-panel");
    expect(html).not.toContain("Запуск CLI-агента");
  });
});

describe("Runner Orval API client", () => {
  it("sends X-VRN-Desk header to list, launch, and stop endpoints", async () => {
    const calls: Array<{ url: string; method: string; header: string | null; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      calls.push({
        url: String(input),
        method: init?.method || "GET",
        header: headers.get("X-VRN-Desk"),
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      if (String(input).startsWith("/api/runners?")) {
        return new Response(JSON.stringify({ presets: [], runners: [] }), { status: 200 });
      }
      return new Response(
        JSON.stringify({
          id: "run-1-abc",
          preset: "agy",
          task_id: "task-312",
          task_key: "VRN-312",
          part: "R2",
          run_id: 1,
          holder: "desk-agy-r2",
          branch: "runner/vrn-312-r2-agy-abc",
          worktree: "/repo/.worktrees/runner-vrn-312-r2-agy-abc",
          base_sha: "abc",
          status: "running",
          started_at: "2026-12-16T11:45:00Z",
        }),
        { status: 200 },
      );
    }) as typeof fetch;

    await getRunners({ task: "VRN-312" });
    await postRunnerLaunch({ task: "VRN-312", part: "R2", preset: "agy" });
    await postRunnerStop("run-1-abc");

    expect(calls.length).toBe(3);
    expect(calls[0].url).toBe("/api/runners?task=VRN-312");
    expect(calls[0].method).toBe("GET");
    expect(calls[0].header).toBe("1");
    expect(calls[1].url).toBe("/api/runners/launch");
    expect(calls[1].method).toBe("POST");
    expect(calls[1].header).toBe("1");
    expect(calls[1].body).toContain('"preset":"agy"');
    expect(calls[2].url).toBe("/api/runners/run-1-abc/stop");
    expect(calls[2].method).toBe("POST");
    expect(calls[2].header).toBe("1");
  });
});

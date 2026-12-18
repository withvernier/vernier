import { describe, expect, it } from "bun:test";
import type { Command, StateSnapshot } from "@/api/generated/model";
import { runCloseTask, runDecideItems, type DeskToastNotifier } from "@/api/desk/use-desk-mutations";
import { executeDecideItemsBatch, resolveDefaultRepo, type DeskInboxItem } from "@/api/use-desk-data";

describe("Desk action routing", () => {
  it("resolveDefaultRepo returns project key only when bound to repos and executeDecideItemsBatch forwards Repo on take", async () => {
    expect(
      resolveDefaultRepo({
        project: "local-abc",
        repos: { "local-abc": { Key: "local-abc", Path: "/tmp/repo", Branch: "main" } },
      } as unknown as StateSnapshot),
    ).toBe("local-abc");
    expect(
      resolveDefaultRepo({
        project: "",
        repos: { demo: { Key: "demo", Path: "/tmp/demo", Branch: "main" } },
      } as unknown as StateSnapshot),
    ).toBe("");
    expect(
      resolveDefaultRepo({
        project: "missing-repo",
        repos: { other: { Key: "other", Path: "/tmp/other", Branch: "main" } },
      } as unknown as StateSnapshot),
    ).toBe("");

    const sent: Command[] = [];
    const letterItem = {
      id: "letter-42",
      task: "MAIL-42",
      title: "Входящее предложение",
      kind: "proposal",
      level: "L1",
      risk: "low",
      unread: true,
      status: "pending",
      author: "Анна",
      time: "сейчас",
      summary: "Текст",
      body: ["Текст"],
      messages: [],
      unblocks: [],
      paths: [],
      timeline: [],
      liveRef: { letterId: 42 },
    } as unknown as DeskInboxItem;

    await executeDecideItemsBatch({
      targets: [letterItem],
      verdict: "approved",
      initialRev: 10,
      defaultRepo: "local-abc",
      postAction: async (cmd) => {
        sent.push(cmd);
        return { rev: 11 };
      },
      postMerge: async () => ({}),
    });
    await executeDecideItemsBatch({
      targets: [letterItem],
      verdict: "returned",
      reason: "Не нужно",
      initialRev: 11,
      defaultRepo: "local-abc",
      postAction: async (cmd) => {
        sent.push(cmd);
        return { rev: 12 };
      },
      postMerge: async () => ({}),
    });

    expect(sent).toHaveLength(2);
    expect(sent[0].Action).toBe("take");
    expect(sent[0].Repo).toBe("local-abc");
    expect(sent[1].Action).toBe("dismiss");
    expect(sent[1].Repo).toBe("");

    // L3 critical item must dispatch decide_critical with plan, page_sha256, and confirm_l3
    const critSent: Command[] = [];
    const critItem = {
      ...letterItem,
      id: "live-thread-crit",
      task: "VRN-284",
      level: "L3",
      liveRef: {
        letterId: 360,
        taskId: "task-284-uuid",
        critical: {
          part: "R2",
          plan: 1,
          page_sha256: "a".repeat(64),
          before: "old",
          change: "waive",
          verdict: null,
        },
      },
    } as unknown as DeskInboxItem;

    await executeDecideItemsBatch({
      targets: [critItem],
      verdict: "approved",
      initialRev: 20,
      defaultRepo: "local-abc",
      postAction: async (cmd) => {
        critSent.push(cmd);
        return { rev: 21 };
      },
      postMerge: async () => ({}),
    });

    expect(critSent).toHaveLength(1);
    expect(critSent[0].Action).toBe("decide_critical");
    expect(critSent[0].ID).toBe(360);
    expect(critSent[0].Task).toBe("task-284-uuid");
    expect(critSent[0].Plan).toBe(1);
    expect(critSent[0].Part).toBe("R2");
    expect(critSent[0].Verdict).toBe("approve");
    expect(critSent[0].page_sha256).toBe("a".repeat(64));
    expect(critSent[0].confirm_l3).toBe(true);
  });

  it("shows honest proposal dismiss toasts in runDecideItems and guards runCloseTask for MAIL items without taskId", async () => {
    const makeProposal = (id: number): DeskInboxItem =>
      ({
        id: `letter-${id}`,
        task: `MAIL-${id}`,
        title: `Предложение ${id}`,
        kind: "proposal",
        level: "L1",
        risk: "low",
        unread: true,
        status: "pending",
        author: "Агент",
        time: "сейчас",
        summary: "Текст",
        body: ["Текст"],
        messages: [],
        unblocks: [],
        paths: [],
        timeline: [],
        liveRef: { letterId: id },
      }) as unknown as DeskInboxItem;

    const toasts: Array<{ kind: string; title: string; description?: string }> = [];
    const notify: DeskToastNotifier = {
      success: (title, opts) => toasts.push({ kind: "success", title, description: opts?.description }),
      warning: (title, opts) => toasts.push({ kind: "warning", title, description: opts?.description }),
      error: (title, opts) => toasts.push({ kind: "error", title, description: opts?.description }),
    };
    const sent: Command[] = [];
    const baseDeps = {
      liveReady: true,
      rev: 15,
      defaultRepo: "vernier",
      invalidateAll: () => {},
      setDemoItems: () => {},
      setMergeErrorsByCode: () => {},
      postAction: async (cmd: Command) => {
        sent.push(cmd);
        return { rev: cmd.Rev + 1 };
      },
      postMerge: async () => ({}),
      notify,
    };

    const okSingle = await runDecideItems(baseDeps, [makeProposal(42)], "returned", "Не актуально");
    expect(okSingle).toBe(true);
    expect(sent[0].Action).toBe("dismiss");
    expect(sent[0].ID).toBe(42);
    expect(toasts[0]?.title).toBe("Предложение отклонено");

    const okBatch = await runDecideItems(baseDeps, [makeProposal(43), makeProposal(44)], "returned", "Дубли");
    expect(okBatch).toBe(true);
    expect(toasts[1]?.title).toBe("Отклонено предложений: 2");

    const failed = await runDecideItems(
      {
        ...baseDeps,
        postAction: async () => {
          throw new Error("Сервер недоступен");
        },
      },
      [makeProposal(45)],
      "returned",
    );
    expect(failed).toBe(false);
    expect(toasts[2]?.kind).toBe("error");
    expect(toasts[2]?.title).toBe("Не удалось отклонить предложение");

    // Defensive closeTask guard: MAIL-* without taskId sends dismiss, never close_task
    const closeSent: Command[] = [];
    const closeToasts: Array<{ kind: string; title: string }> = [];
    const closeNotify: DeskToastNotifier = {
      success: (title) => closeToasts.push({ kind: "success", title }),
      warning: (title) => closeToasts.push({ kind: "warning", title }),
      error: (title) => closeToasts.push({ kind: "error", title }),
    };

    await runCloseTask(
      {
        liveReady: true,
        rev: 30,
        invalidateAll: () => {},
        setDemoItems: () => {},
        postAction: async (cmd) => {
          if (cmd.Action === "close_task" && cmd.Task.startsWith("MAIL-")) {
            throw new Error("Задача не найдена");
          }
          closeSent.push(cmd);
          return { rev: 31 };
        },
        notify: closeNotify,
      },
      makeProposal(50),
      "Отклонено пользователем",
    );

    expect(closeSent).toHaveLength(1);
    expect(closeSent[0].Action).toBe("dismiss");
    expect(closeSent[0].ID).toBe(50);
    expect(closeSent[0].Body).toBe("Отклонено пользователем");
    expect(closeToasts[0]?.title).toBe("Предложение MAIL-50 отклонено");

    // Real task with taskId still dispatches close_task
    await runCloseTask(
      {
        liveReady: true,
        rev: 31,
        invalidateAll: () => {},
        setDemoItems: () => {},
        postAction: async (cmd) => {
          closeSent.push(cmd);
          return { rev: 32 };
        },
        notify: closeNotify,
      },
      { ...makeProposal(99), task: "VRN-99", liveRef: { taskId: "task-99-uuid" } },
      "Отменено",
    );

    expect(closeSent).toHaveLength(2);
    expect(closeSent[1].Action).toBe("close_task");
    expect(closeSent[1].Task).toBe("task-99-uuid");
    expect(closeToasts[1]?.title).toBe("Задача VRN-99 закрыта");
  });
});

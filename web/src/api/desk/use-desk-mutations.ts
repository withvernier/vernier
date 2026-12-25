import { useQueryClient } from "@tanstack/react-query";
import * as React from "react";
import { toast } from "sonner";
import { getCommandStatus, postGitMerge, postGitMergeBatch, usePostAction } from "@/api/generated/desk";
import type {
  ActionResult,
  Command,
  DiffCommentInput,
  MergeBatchRequest,
  MergeRequest,
  StateSnapshot,
} from "@/api/generated/model";
import { getCurrentUserSnapshot, resolveCurrentActorSender } from "./capabilities";
import { isConflictError, makeCommand, resolveMergeTaskKeys } from "./commands";
import {
  clearMergeErrorsForCodes,
  responseRev,
  runDecideItems,
  type DeskToastNotifier,
  type RunDecideItemsDeps,
} from "./decide-runner";
import { appendDemoThreadReply, buildDemoCreatedTask } from "./desk-mutation-actions";
import { getDeskApiError } from "./http-helpers";
import { mapSnapshotToLiveItems } from "./snapshot";
import { invalidateDeskState } from "./sse";
import { submitTaskDraft, type DraftSubmission } from "./task-files";
import type { DataMode, DeskInboxItem, DeskTaskItem, RawDeskData } from "./types";

export { resolveMergeTaskKeys } from "./commands";
export {
  runDecideItems,
  type DeskToastNotifier,
  type RunDecideItemsDeps,
} from "./decide-runner";

interface DeskMutationOptions {
  mode: DataMode;
  liveReady: boolean;
  rev: number;
  snapshot?: StateSnapshot;
  defaultRepo: string;
  invalidateAll: (minRev?: number) => Promise<void> | void;
  demoItems: DeskInboxItem[];
  setDemoItems: React.Dispatch<React.SetStateAction<DeskInboxItem[]>>;
}

function reportActionError(
  err: unknown,
  invalidateAll: () => void,
  conflictTitle: string,
  conflictDescription: string,
  errorTitle: string,
  notify: DeskToastNotifier = toast,
) {
  if (isConflictError(err)) {
    invalidateAll();
    notify.warning(conflictTitle, { description: conflictDescription });
  } else {
    notify.error(errorTitle, {
      description: err instanceof Error ? err.message : String(err),
    });
  }
}

export async function runCloseTask(
  deps: Pick<RunDecideItemsDeps, "liveReady" | "rev" | "invalidateAll" | "setDemoItems" | "postAction"> & {
    notify?: DeskToastNotifier & { info?: (message: string) => void };
  },
  item: DeskInboxItem,
  reason: string,
): Promise<void> {
  const notify = deps.notify ?? toast;
  const isProposalLetter = !item.liveRef?.taskId && Boolean(item.liveRef?.letterId);
  const doneLabel = isProposalLetter ? `Предложение ${item.task} отклонено` : `Задача ${item.task} закрыта`;
  if (!deps.liveReady) {
    deps.setDemoItems((prev) => prev.filter((x) => x.id !== item.id));
    (notify.info ?? notify.success)(doneLabel);
    return;
  }
  try {
    const res = await deps.postAction(
      isProposalLetter
        ? makeCommand({ Action: "dismiss", ID: item.liveRef!.letterId!, Body: reason, Rev: deps.rev })
        : makeCommand({ Action: "close_task", Task: item.liveRef?.taskId ?? item.task, reason, status: "cancelled", Rev: deps.rev }),
    );
    deps.invalidateAll(responseRev(res));
    notify.success(doneLabel);
  } catch (err) {
    reportActionError(
      err, deps.invalidateAll,
      isProposalLetter ? "Состояние предложения обновилось" : "Состояние задачи обновилось",
      "Данные синхронизированы — повторите действие при необходимости.",
      isProposalLetter ? "Не удалось отклонить предложение" : "Не удалось закрыть задачу",
      notify,
    );
  }
}

type ActionContext = DeskMutationOptions & {
  invalidateState: (minRev?: number) => Promise<void> | void;
  postActionMutation: ReturnType<typeof usePostAction>;
};

function useQuestionAnswer({ mode, liveReady, rev, postActionMutation, invalidateAll, invalidateState, setDemoItems }: ActionContext) {
  const answeringRef = React.useRef(false);
  const [isAnswering, setIsAnswering] = React.useState(false);

  const answerQuestion = React.useCallback(async (item: DeskInboxItem, answer: string): Promise<boolean> => {
    if (mode === "demo") {
      setDemoItems((prev) =>
        prev.map((x) => x.id === item.id ? {
          ...x, status: "approved", unread: false,
          messages: [...x.messages, { id: `ans-${Date.now()}`, author: resolveCurrentActorSender(), role: "human", time: "только что", tag: "A1 ответ", text: answer }],
        } : x),
      );
      toast.success(`Ответ выбран: ${answer}`);
      return true;
    }
    if (!liveReady || !Number.isSafeInteger(rev) || rev <= 0) {
      invalidateAll();
      toast.warning("Дождитесь загрузки актуальной версии карточки.");
      return false;
    }
    if (!item.liveRef?.letterId || answeringRef.current) return false;
    answeringRef.current = true;
    setIsAnswering(true);
    try {
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({ Action: "answer", ID: item.liveRef.letterId, Answer: answer, Rev: rev }),
      });
      await invalidateState(responseRev(res));
      toast.success(`Ответ A1 записан: ${answer}`);
      return true;
    } catch (err) {
      reportActionError(err, invalidateAll, "Состояние вопроса обновилось",
        "Карточка синхронизирована с сервером — повторите ответ при необходимости.", "Ошибка ответа A1");
      return false;
    } finally {
      answeringRef.current = false;
      setIsAnswering(false);
    }
  }, [mode, liveReady, rev, postActionMutation, invalidateAll, invalidateState, setDemoItems]);

  return { answerQuestion, isAnswering };
}

export function resolveReplyTaskId(
  snapshot: StateSnapshot | undefined,
  replyToId: number,
  fallbackTaskId?: string,
): string {
  if (replyToId > 0) {
    const raw = (snapshot?.data ?? {}) as RawDeskData;
    const letters = Array.isArray(raw.letters) ? raw.letters : [];
    const targetLetter = letters.find((letter) => letter.id === replyToId);
    if (targetLetter) {
      return targetLetter.task?.trim() ?? "";
    }
    return "";
  }
  return fallbackTaskId?.trim() ?? "";
}

function useThreadReplies({ mode, liveReady, rev, snapshot, postActionMutation, invalidateAll, invalidateState, setDemoItems }: ActionContext) {
  const sendReply = React.useCallback(async (item: DeskInboxItem, text: string, targetLetterId?: number): Promise<boolean> => {
    if (mode === "demo") {
      setDemoItems((prev) => appendDemoThreadReply(prev, (x) => x.id === item.id, item.title, text, targetLetterId));
      toast.success(`Ответ добавлен в тред ${item.task}`);
      return true;
    }
    if (!liveReady) return false;
    try {
      const replyToId = targetLetterId ?? item.liveRef?.letterId ?? 0;
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({
          Action: "receive",
          ID: replyToId,
          Task: resolveReplyTaskId(snapshot, replyToId, item.liveRef?.taskId),
          Title: item.title.slice(0, 155),
          Body: text,
          Sender: resolveCurrentActorSender(),
          Rev: rev,
        }),
      });
      invalidateState(responseRev(res));
      toast.success(`Ответ сохранён в треде ${item.task}`);
      return true;
    } catch (err) {
      reportActionError(err, invalidateAll, "Тред обновился на сервере",
        "Данные синхронизированы — отправьте ответ ещё раз.", "Не удалось отправить ответ в тред");
      return false;
    }
  }, [mode, liveReady, rev, snapshot, postActionMutation, invalidateAll, invalidateState, setDemoItems]);

  const sendTaskReply = React.useCallback(async (task: DeskTaskItem, text: string, targetLetterId?: number): Promise<boolean> => {
    if (mode === "demo") {
      setDemoItems((prev) => appendDemoThreadReply(prev, (x) => x.task === task.code, task.title, text, targetLetterId));
      toast.success(`Ответ добавлен в задачу ${task.code}`);
      return true;
    }
    if (!liveReady) return false;
    try {
      const replyToId = targetLetterId ?? task.letters[task.letters.length - 1]?.id ?? 0;
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({
          Action: "receive",
          ID: replyToId,
          Task: resolveReplyTaskId(snapshot, replyToId, task.id),
          Title: task.title.slice(0, 155),
          Body: text,
          Sender: resolveCurrentActorSender(),
          Rev: rev,
        }),
      });
      invalidateState(responseRev(res));
      toast.success(`Ответ сохранён в задаче ${task.code}`);
      return true;
    } catch (err) {
      reportActionError(err, invalidateAll, "Задача обновилась на сервере",
        "Данные синхронизированы — отправьте ответ ещё раз.", "Не удалось отправить ответ");
      return false;
    }
  }, [mode, liveReady, rev, snapshot, postActionMutation, invalidateAll, invalidateState, setDemoItems]);
  return { sendReply, sendTaskReply };
}

function useTaskLifecycle({
  mode, liveReady, rev, defaultRepo, demoItems, postActionMutation, invalidateAll, setDemoItems,
}: ActionContext) {
  const createTask = React.useCallback(async (title: string, body?: string, repo?: string, draft?: DraftSubmission): Promise<boolean> => {
    if (mode === "demo") {
      if (draft?.files.length) { toast.error("Сохранение файлов доступно при подключении к Desk"); return false; }
      const { created, nextNum } = buildDemoCreatedTask(title, body, demoItems.length);
      setDemoItems((prev) => [created, ...prev]);
      toast.success(`Создана задача VRN-${nextNum}`);
      return true;
    }
    if (!liveReady) return false;
    try {
      if (draft) {
        const task = await submitTaskDraft(draft, title, body ?? "", repo ?? defaultRepo, rev,
          (data) => postActionMutation.mutateAsync({ data }));
        invalidateAll();
        toast.success(`Задача создана в vrn-desk (${task.slice(0, 8)})`);
        return true;
      }
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({ Action: "create", Title: title, Body: body ?? "", Repo: repo ?? defaultRepo, Rev: rev }),
      });
      invalidateAll(responseRev(res));
      if (!res?.task?.trim()) throw new Error("Desk не вернул идентификатор задачи");
      toast.success(`Задача создана в vrn-desk (${res.task.slice(0, 8)})`);
      return true;
    } catch (err) {
      if (draft) invalidateAll();
      reportActionError(err, invalidateAll, "Состояние изменилось",
        "Проверьте обновлённые данные и повторите сохранение.", "Не удалось сохранить черновик");
      return false;
    }
  }, [mode, liveReady, rev, defaultRepo, demoItems.length, postActionMutation, invalidateAll, setDemoItems]);

  const closeTask = React.useCallback(
    (item: DeskInboxItem, reason: string) => runCloseTask(
      { liveReady, rev, invalidateAll, setDemoItems, postAction: (data) => postActionMutation.mutateAsync({ data }) },
      item, reason,
    ),
    [liveReady, rev, postActionMutation, invalidateAll, setDemoItems],
  );
  return { createTask, closeTask };
}

type FollowUpStatus = "pending" | "created" | "retry" | "forbidden";

interface FollowUpAttempt {
  status: FollowUpStatus;
  taskId?: string;
  command?: Command;
}

async function sendFollowUpCommand(
  attempt: FollowUpAttempt,
  command: Command,
  send: (data: Command) => Promise<ActionResult>,
): Promise<ActionResult> {
  // Desk matches the entire request on replay, including the original revision.
  const data = (attempt.command ??= command);
  const hasReceipt = (result?: Partial<ActionResult> | null) =>
    data.Action === "create" ? Boolean(result?.task?.trim()) : Boolean(result?.letter);

  try {
    const result = await send(data);
    if (!hasReceipt(result)) throw new Error("Missing Desk command result");
    attempt.command = undefined;
    return result;
  } catch (error) {
    const status = getDeskApiError(error)?.status;
    if (status === 401 || status === 403 || !data.command_id) throw error;
    const receipt = await getCommandStatus(data.command_id).catch(() => undefined);
    const result = receipt?.result as ActionResult | undefined;
    if (receipt?.status === "succeeded" && result && hasReceipt(result)) {
      attempt.command = undefined;
      return result;
    }
    // Only a confirmed failure can start over at a refreshed revision.
    if (receipt?.status === "failed") attempt.command = undefined;
    throw error;
  }
}

function useRetrospectiveTask({ mode, liveReady, rev, defaultRepo, invalidateAll, postActionMutation }: ActionContext) {
  const attempts = React.useRef(new Map<string, FollowUpAttempt>());
  const [, refreshStatuses] = React.useReducer((version: number) => version + 1, 0);
  const actor = getCurrentUserSnapshot()?.actor_id ?? "developer";
  const getKey = (journalUrl: string) => JSON.stringify([actor, journalUrl]);

  return {
    status: (journalUrl: string) => attempts.current.get(getKey(journalUrl))?.status,
    create: async (journalUrl: string, title: string, body: string) => {
      if (mode !== "live" || !liveReady) return;
      const key = getKey(journalUrl);
      const attempt = attempts.current.get(key) ?? { status: "retry" };
      if (attempt.status === "pending" || attempt.status === "created") return;
      attempt.status = "pending";
      attempts.current.set(key, attempt);
      refreshStatuses();

      let minRev: number | undefined;
      try {
        await submitTaskDraft({
          files: [], taskId: attempt.taskId,
          onCreated: (taskId) => { attempt.taskId = taskId; },
        }, title, body, defaultRepo, rev, async (command) => {
          const result = await sendFollowUpCommand(
            attempt,
            { ...command, Rev: Math.max(rev, command.Rev) },
            (data) => postActionMutation.mutateAsync({ data }),
          );
          minRev = responseRev(result) ?? minRev;
          return result;
        });
        attempt.status = "created";
      } catch (error) {
        const status = getDeskApiError(error)?.status;
        attempt.status = status === 401 || status === 403 ? "forbidden" : "retry";
        minRev = undefined;
      } finally {
        refreshStatuses();
        void invalidateAll(minRev);
      }
    },
  };
}

export type RetrospectiveTaskMutation = ReturnType<typeof useRetrospectiveTask>;

function useBulkCloseTasks({ liveReady, rev, postActionMutation, invalidateAll, setDemoItems }: ActionContext) {
  return React.useCallback(async (taskRefs: string[], reason: string) => {
    if (!liveReady) {
      setDemoItems((prev) => prev.filter((x) => !taskRefs.includes(x.id) && !taskRefs.includes(x.task)));
      toast.success(`Закрыто задач: ${taskRefs.length}`);
      return;
    }
    try {
      let curRev = rev;
      for (const ref of taskRefs) {
        await postActionMutation.mutateAsync({
          data: makeCommand({
            Action: "close_task", Task: ref, reason: reason || "Закрыто массово из каталога задач",
            status: "cancelled", Rev: curRev++,
          }),
        });
      }
      invalidateAll();
      toast.success(`Закрыто задач: ${taskRefs.length}`);
    } catch (err) {
      toast.error("Не удалось закрыть часть задач", { description: err instanceof Error ? err.message : String(err) });
      invalidateAll();
    }
  }, [liveReady, rev, postActionMutation, invalidateAll, setDemoItems]);
}

function useCreateNote({ liveReady, rev, postActionMutation, invalidateAll }: ActionContext) {
  return React.useCallback(async (title: string, body: string) => {
    if (!liveReady) { toast.success(`Заметка «${title}» сохранена (Demo)`); return; }
    try {
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({ Action: "note", Title: title, Body: body, Rev: rev }),
      });
      invalidateAll(responseRev(res));
      toast.success(`Заметка «${title}» сохранена в vrn-desk`);
    } catch (err) {
      toast.error("Не удалось сохранить заметку", { description: err instanceof Error ? err.message : String(err) });
    }
  }, [liveReady, rev, postActionMutation, invalidateAll]);
}

function useBackgroundMergeTracker() {
  const mergingRef = React.useRef<Set<string>>(new Set());
  const [mergingTaskKeys, setMergingTaskKeys] = React.useState<ReadonlySet<string>>(() => new Set());
  const controllersRef = React.useRef<Set<AbortController>>(new Set());

  React.useEffect(() => () => {
    for (const ctrl of controllersRef.current) ctrl.abort();
    controllersRef.current.clear();
  }, []);

  const setKeysActive = React.useCallback((keys: string[], active: boolean) => {
    let changed = false;
    for (const key of keys) {
      if (active ? !mergingRef.current.has(key) : mergingRef.current.has(key)) {
        if (active) mergingRef.current.add(key);
        else mergingRef.current.delete(key);
        changed = true;
      }
    }
    if (changed) setMergingTaskKeys(new Set(mergingRef.current));
  }, []);

  const isTaskMerging = React.useCallback(
    (taskKey: string) => Boolean(taskKey) && mergingTaskKeys.has(taskKey),
    [mergingTaskKeys],
  );

  const runPerTaskMerge = React.useCallback(
    async (keys: string[], runner: (signal: AbortSignal) => Promise<boolean>): Promise<boolean> => {
      if (keys.some((key) => mergingRef.current.has(key))) return false;
      setKeysActive(keys, true);
      const controller = new AbortController();
      controllersRef.current.add(controller);
      try {
        return await runner(controller.signal);
      } finally {
        controllersRef.current.delete(controller);
        setKeysActive(keys, false);
      }
    },
    [setKeysActive],
  );

  return { mergingTaskKeys, isTaskMerging, runPerTaskMerge };
}

const TERMINAL_TASK_STATES = new Set([
  "evidence_complete", "done", "completed", "merged", "closed", "cancelled", "superseded",
]);

function useMergeErrors(snapshot: StateSnapshot | undefined) {
  const [mergeErrorsByCode, setMergeErrorsByCode] = React.useState<Record<string, string>>({});

  React.useEffect(() => {
    const codes = Object.keys(mergeErrorsByCode);
    if (!snapshot || codes.length === 0) return;

    // A background failure can arrive after the refresh that removed its merge item.
    const { items, tasks } = mapSnapshotToLiveItems(snapshot);
    const pendingMergeCodes = new Set(
      items.filter((item) => item.status === "pending" && item.liveRef?.merge).map((item) => item.task),
    );
    for (const task of tasks) {
      if (task.closedStatus || TERMINAL_TASK_STATES.has(task.state)) pendingMergeCodes.delete(task.code);
    }
    clearMergeErrorsForCodes(setMergeErrorsByCode, codes.filter((code) => !pendingMergeCodes.has(code)));
  }, [snapshot, mergeErrorsByCode]);

  return { mergeErrorsByCode, setMergeErrorsByCode };
}

export function useDeskMutations(options: DeskMutationOptions) {
  const { mode, liveReady, rev, snapshot, defaultRepo, invalidateAll, setDemoItems } = options;
  const queryClient = useQueryClient();
  const invalidateState = React.useCallback(
    (minRev?: number) => invalidateDeskState(queryClient, minRev),
    [queryClient],
  );
  // A second keydown/click can arrive before React commits isPending.
  const deciding = React.useRef(false);
  const [isDeciding, setIsDeciding] = React.useState(false);
  const postActionMutation = usePostAction();
  const { mergeErrorsByCode, setMergeErrorsByCode } = useMergeErrors(snapshot);
  const { mergingTaskKeys, isTaskMerging, runPerTaskMerge } = useBackgroundMergeTracker();

  const clearMergeError = React.useCallback((code: string) => {
    clearMergeErrorsForCodes(setMergeErrorsByCode, [code]);
  }, [setMergeErrorsByCode]);

  const decideItems = React.useCallback(
    async (
      targets: DeskInboxItem[],
      verdict: "approved" | "returned",
      reason?: string,
      opts?: { cleanupWorktree?: boolean; diffComments?: DiffCommentInput[] },
    ): Promise<boolean> => {
      if (mode === "live" && (!liveReady || !Number.isSafeInteger(rev) || rev <= 0)) {
        invalidateAll();
        toast.warning("Дождитесь загрузки актуальной версии карточки.");
        return false;
      }
      const baseDeps = {
        liveReady, rev, snapshot, defaultRepo, invalidateAll, invalidateState, setDemoItems, setMergeErrorsByCode,
        postAction: (data: Command) => postActionMutation.mutateAsync({ data }),
      };
      const isBackgroundMerge =
        verdict === "approved" && targets.length > 0 && targets.every((t) => Boolean(t.liveRef?.merge));
      if (isBackgroundMerge) {
        const mergeKeys = resolveMergeTaskKeys(targets);
        return runPerTaskMerge(mergeKeys, (signal) =>
          runDecideItems(
            {
              ...baseDeps,
              backgroundMerge: true,
              signal,
              postMerge: (data) => postGitMerge(data as MergeRequest, { signal }),
              postMergeBatch: (data: MergeBatchRequest) => postGitMergeBatch(data, { signal }),
            },
            targets,
            verdict,
            reason,
            opts,
          ),
        );
      }
      if (deciding.current) return false;
      deciding.current = true;
      setIsDeciding(true);
      try {
        return await runDecideItems(
          {
            ...baseDeps,
            postMerge: (data) => postGitMerge(data as MergeRequest),
            postMergeBatch: (data: MergeBatchRequest) => postGitMergeBatch(data),
          },
          targets,
          verdict,
          reason,
          opts,
        );
      } finally {
        deciding.current = false;
        setIsDeciding(false);
      }
    },
    [
      mode, liveReady, rev, snapshot, defaultRepo, postActionMutation, runPerTaskMerge,
      invalidateAll, invalidateState, setDemoItems, setMergeErrorsByCode,
    ],
  );

  const context = { ...options, invalidateState, postActionMutation };
  const { answerQuestion, isAnswering } = useQuestionAnswer(context);
  const { sendReply, sendTaskReply } = useThreadReplies(context);
  const { createTask, closeTask } = useTaskLifecycle(context);
  const retrospectiveTask = useRetrospectiveTask(context);
  const decideCritical = React.useCallback(
    (item: DeskInboxItem, verdict: "approve" | "return", reason?: string) => {
      if (options.mode === "live" && (!liveReady || !item.liveRef?.critical || !item.liveRef.letterId)) {
        return Promise.resolve(false);
      }
      return decideItems([item], verdict === "approve" ? "approved" : "returned", reason);
    },
    [options.mode, liveReady, decideItems],
  );
  const bulkCloseTasks = useBulkCloseTasks(context);
  const createNote = useCreateNote(context);

  return {
    isMutating: isDeciding || isAnswering || postActionMutation.isPending,
    mergingTaskKeys,
    isTaskMerging,
    mergeErrorsByCode,
    clearMergeError,
    decideItems,
    decideCritical,
    answerQuestion,
    sendReply,
    sendTaskReply,
    createTask,
    retrospectiveTask,
    closeTask,
    bulkCloseTasks,
    createNote,
  };
}

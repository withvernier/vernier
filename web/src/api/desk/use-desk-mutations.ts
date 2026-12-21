import { useQueryClient } from "@tanstack/react-query";
import { submitTaskDraft, type DraftSubmission } from "./task-files";
import * as React from "react";
import { toast } from "sonner";
import type { Command, CommandRecord, DiffCommentInput, MergeRequest, StateSnapshot } from "@/api/generated/model";
import { postGitMerge, usePostAction } from "@/api/generated/desk";
import {
  isAbortError,
  isConflictError,
  makeCommand,
  resolveMergeTaskKeys,
  type DeskMergeRequest,
} from "./commands";
export { resolveMergeTaskKeys } from "./commands";
import { executeDeskDecision } from "./decision-refresh";
import { invalidateDeskState } from "./sse";
import type { DataMode, DeskInboxItem, DeskTaskItem } from "./types";
import { appendDemoThreadReply, buildDemoCreatedTask } from "./desk-mutation-actions";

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

function responseRev(res: unknown): number | undefined {
  const rev = res && typeof res === "object" && "rev" in res ? (res as { rev?: unknown }).rev : undefined;
  return typeof rev === "number" && Number.isSafeInteger(rev) && rev > 0 ? rev : undefined;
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

const DEFAULT_ACTION_ERROR = "Ошибка отправки команды";

export interface DeskToastNotifier {
  success: (message: string, opts?: { description?: string }) => void;
  warning: (message: string, opts?: { description?: string }) => void;
  error: (message: string, opts?: { description?: string }) => void;
}

export interface RunDecideItemsDeps {
  liveReady: boolean;
  rev: number;
  snapshot?: StateSnapshot;
  defaultRepo: string;
  invalidateAll: (minRev?: number) => Promise<void> | void;
  invalidateState?: (minRev?: number) => Promise<void> | void;
  setDemoItems: React.Dispatch<React.SetStateAction<DeskInboxItem[]>>;
  setMergeErrorsByCode: React.Dispatch<React.SetStateAction<Record<string, string>>>;
  postAction: (data: Command) => Promise<unknown>;
  postMerge: (data: DeskMergeRequest) => Promise<unknown>;
  getCommandStatus?: (commandId: string, signal?: AbortSignal) => Promise<CommandRecord>;
  pollIntervalMs?: number;
  pollTimeoutMs?: number;
  signal?: AbortSignal;
  backgroundMerge?: boolean;
  notify?: DeskToastNotifier;
}

function clearMergeErrorsForCodes(
  setMergeErrorsByCode: React.Dispatch<React.SetStateAction<Record<string, string>>>,
  codes: string[],
) {
  if (codes.length === 0) return;
  setMergeErrorsByCode((prev) => {
    let changed = false;
    const next = { ...prev };
    for (const code of codes) {
      if (code in next) {
        delete next[code];
        changed = true;
      }
    }
    return changed ? next : prev;
  });
}

function formatMutationError(err: unknown): string {
  if (err instanceof Error && err.message.trim()) return err.message.trim();
  if (typeof err === "string" && err.trim()) return err.trim();
  return DEFAULT_ACTION_ERROR;
}

function isPendingProposalTarget(item: DeskInboxItem): boolean {
  const ref = item.liveRef;
  return Boolean(ref?.letterId) && !ref?.taskId && !ref?.requestId && !ref?.merge && !ref?.critical;
}

export async function runDecideItems(
  deps: RunDecideItemsDeps,
  targets: DeskInboxItem[],
  verdict: "approved" | "returned",
  reason?: string,
  options?: { cleanupWorktree?: boolean; diffComments?: DiffCommentInput[] },
): Promise<boolean> {
  const notify: DeskToastNotifier = deps.notify ?? toast;
  const allProposals = targets.length > 0 && targets.every(isPendingProposalTarget);
  const dismissToast = targets.length > 1 ? `Отклонено предложений: ${targets.length}` : "Предложение отклонено";
  const returnSuccess = (n: number) => (allProposals ? dismissToast : `Возвращено на доработку (${n})`);

  if (!deps.liveReady) {
    const ids = targets.map((t) => t.id);
    deps.setDemoItems((prev) =>
      prev.map((item) =>
        ids.includes(item.id) ? { ...item, status: verdict, unread: false } : item,
      ),
    );
    notify.success(
      verdict === "approved"
        ? ids.length > 1
          ? `Утверждено писем: ${ids.length}`
          : `Решение по ${targets[0]?.task} утверждено`
        : returnSuccess(ids.length),
    );
    return true;
  }

  const targetCodes = targets.map((t) => t.task).filter(Boolean);
  if (verdict === "approved") {
    clearMergeErrorsForCodes(deps.setMergeErrorsByCode, targetCodes);
  }

  try {
    let sawExplicitMergeRev = false;
    const trackRev = <T,>(res: T): T => {
      if (responseRev(res) !== undefined) sawExplicitMergeRev = true;
      else if (res && typeof res === "object" && "result" in res && responseRev((res as { result?: unknown }).result) !== undefined) {
        sawExplicitMergeRev = true;
      }
      return res;
    };
    const nextRev = await executeDeskDecision({
      targets,
      verdict,
      reason,
      initialRev: deps.rev,
      defaultRepo: deps.defaultRepo,
      cleanupWorktree: options?.cleanupWorktree,
      diffComments: options?.diffComments,
      backgroundMerge: deps.backgroundMerge,
      postAction: deps.postAction,
      postMerge: async (data) => trackRev(await deps.postMerge(data)),
      getCommandStatus: deps.getCommandStatus
        ? async (id, sig) => trackRev(await deps.getCommandStatus!(id, sig))
        : undefined,
      pollIntervalMs: deps.pollIntervalMs,
      pollTimeoutMs: deps.pollTimeoutMs,
      signal: deps.signal,
    }, deps.snapshot);
    clearMergeErrorsForCodes(deps.setMergeErrorsByCode, targetCodes);
    const hasMerge = targets.some((t) => Boolean(t.liveRef?.merge));
    if (hasMerge) {
      await deps.invalidateAll(sawExplicitMergeRev ? nextRev : undefined);
    } else {
      await (deps.invalidateState ?? deps.invalidateAll)(nextRev);
    }
    notify.success(
      verdict === "approved" ? `Подтверждено в vrn-desk (${targets.length})` : returnSuccess(targets.length),
    );
    return true;
  } catch (err) {
    if (isAbortError(err) || deps.signal?.aborted) return false;
    const msg = formatMutationError(err);
    await deps.invalidateAll();
    if (isConflictError(err)) {
      const detail = msg.replace(/\.+$/, "").trim();
      const generic = msg === DEFAULT_ACTION_ERROR || detail.startsWith("Карточка изменилась");
      const title = targets.length > 1
        ? "Обработка остановлена"
        : allProposals
          ? "Предложение изменилось"
          : "Карточка изменилась";
      const guidance = targets.length > 1
        ? "Часть решений могла сохраниться. Проверьте оставшиеся карточки."
        : "Проверьте актуальную версию карточки и при необходимости повторите действие.";
      notify.warning(title, { description: generic ? guidance : `${detail}. ${guidance}` });
    } else {
      if (verdict === "approved") {
        const mergeCodes = targets
          .filter((t) => Boolean(t.liveRef?.merge))
          .map((t) => t.task)
          .filter(Boolean);
        if (mergeCodes.length > 0) {
          deps.setMergeErrorsByCode((prev) => {
            const next = { ...prev };
            for (const code of mergeCodes) next[code] = msg;
            return next;
          });
        }
      }
      notify.error(
        verdict === "returned"
          ? allProposals ? "Не удалось отклонить предложение" : "Не удалось вернуть на доработку"
          : "Не удалось выполнить действие",
        { description: msg },
      );
    }
    return false;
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

function useQuestionAnswer({ liveReady, rev, postActionMutation, invalidateAll, invalidateState, setDemoItems }: ActionContext) {
  return React.useCallback(async (item: DeskInboxItem, answer: string) => {
    if (!liveReady || !item.liveRef?.letterId) {
      setDemoItems((prev) =>
        prev.map((x) => x.id === item.id ? {
          ...x, status: "approved", unread: false,
          messages: [...x.messages, { id: `ans-${Date.now()}`, author: "Вы", role: "human", time: "только что", tag: "A1 ответ", text: answer }],
        } : x),
      );
      toast.success(`Ответ выбран: ${answer}`);
      return;
    }
    try {
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({ Action: "answer", ID: item.liveRef.letterId, Answer: answer, Rev: rev }),
      });
      invalidateState(responseRev(res));
      toast.success(`Ответ A1 записан: ${answer}`);
    } catch (err) {
      reportActionError(err, invalidateAll, "Состояние вопроса обновилось",
        "Карточка синхронизирована с сервером — повторите ответ при необходимости.", "Ошибка ответа A1");
    }
  }, [liveReady, rev, postActionMutation, invalidateAll, invalidateState, setDemoItems]);
}

function useThreadReplies({ liveReady, rev, postActionMutation, invalidateAll, invalidateState, setDemoItems }: ActionContext) {
  const sendReply = React.useCallback(async (item: DeskInboxItem, text: string, targetLetterId?: number) => {
    if (!liveReady) {
      setDemoItems((prev) => appendDemoThreadReply(prev, (x) => x.id === item.id, item.title, text, targetLetterId));
      toast.success(`Ответ добавлен в тред ${item.task}`);
      return;
    }
    try {
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({
          Action: "receive", ID: targetLetterId ?? item.liveRef?.letterId ?? 0,
          Task: item.liveRef?.taskId ?? "", Title: item.title.slice(0, 155), Body: text, Sender: "Вы", Rev: rev,
        }),
      });
      invalidateState(responseRev(res));
      toast.success(`Ответ сохранён в треде ${item.task}`);
    } catch (err) {
      reportActionError(err, invalidateAll, "Тред обновился на сервере",
        "Данные синхронизированы — отправьте ответ ещё раз.", "Не удалось отправить ответ в тред");
    }
  }, [liveReady, rev, postActionMutation, invalidateAll, invalidateState, setDemoItems]);

  const sendTaskReply = React.useCallback(async (task: DeskTaskItem, text: string, targetLetterId?: number) => {
    if (!liveReady) {
      setDemoItems((prev) => appendDemoThreadReply(prev, (x) => x.task === task.code, task.title, text, targetLetterId));
      toast.success(`Ответ добавлен в задачу ${task.code}`);
      return;
    }
    try {
      const res = await postActionMutation.mutateAsync({
        data: makeCommand({
          Action: "receive", ID: targetLetterId ?? task.letters[task.letters.length - 1]?.id ?? 0,
          Task: task.id, Title: task.title.slice(0, 155), Body: text, Sender: "Вы", Rev: rev,
        }),
      });
      invalidateState(responseRev(res));
      toast.success(`Ответ сохранён в задаче ${task.code}`);
    } catch (err) {
      reportActionError(err, invalidateAll, "Задача обновилась на сервере",
        "Данные синхронизированы — отправьте ответ ещё раз.", "Не удалось отправить ответ");
    }
  }, [liveReady, rev, postActionMutation, invalidateAll, invalidateState, setDemoItems]);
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
  const [mergeErrorsByCode, setMergeErrorsByCode] = React.useState<Record<string, string>>({});
  const { mergingTaskKeys, isTaskMerging, runPerTaskMerge } = useBackgroundMergeTracker();

  const clearMergeError = React.useCallback((code: string) => {
    clearMergeErrorsForCodes(setMergeErrorsByCode, [code]);
  }, []);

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
          { ...baseDeps, postMerge: (data) => postGitMerge(data as MergeRequest) },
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
    [mode, liveReady, rev, snapshot, defaultRepo, postActionMutation, runPerTaskMerge, invalidateAll, invalidateState, setDemoItems],
  );

  const context = { ...options, invalidateState, postActionMutation };
  const answerQuestion = useQuestionAnswer(context);
  const { sendReply, sendTaskReply } = useThreadReplies(context);
  const { createTask, closeTask } = useTaskLifecycle(context);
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
    isMutating: isDeciding || postActionMutation.isPending,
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
    closeTask,
    bulkCloseTasks,
    createNote,
  };
}

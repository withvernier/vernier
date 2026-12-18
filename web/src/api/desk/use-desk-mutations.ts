import * as React from "react";
import { toast } from "sonner";
import type { Command, DiffCommentInput, MergeRequest } from "@/api/generated/model";
import { usePostAction, usePostGitMerge } from "@/api/generated/desk";
import {
  executeDecideItemsBatch,
  isConflictError,
  makeCommand,
  type DeskMergeRequest,
} from "./commands";
import type { DeskInboxItem, DeskTaskItem } from "./types";
import { appendDemoThreadReply, buildDemoCreatedTask } from "./desk-mutation-actions";

interface DeskMutationOptions {
  liveReady: boolean;
  rev: number;
  defaultRepo: string;
  invalidateAll: () => void;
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

const DEFAULT_ACTION_ERROR = "Ошибка отправки команды";

export interface DeskToastNotifier {
  success: (message: string, opts?: { description?: string }) => void;
  warning: (message: string, opts?: { description?: string }) => void;
  error: (message: string, opts?: { description?: string }) => void;
}

export interface RunDecideItemsDeps {
  liveReady: boolean;
  rev: number;
  defaultRepo: string;
  invalidateAll: () => void;
  setDemoItems: React.Dispatch<React.SetStateAction<DeskInboxItem[]>>;
  setMergeErrorsByCode: React.Dispatch<React.SetStateAction<Record<string, string>>>;
  postAction: (data: Command) => Promise<unknown>;
  postMerge: (data: DeskMergeRequest) => Promise<unknown>;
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
          : `${targets[0]?.task} утверждён`
        : returnSuccess(ids.length),
    );
    return true;
  }

  const targetCodes = targets.map((t) => t.task).filter(Boolean);
  if (verdict === "approved") {
    clearMergeErrorsForCodes(deps.setMergeErrorsByCode, targetCodes);
  }

  try {
    await executeDecideItemsBatch({
      targets,
      verdict,
      reason,
      initialRev: deps.rev,
      defaultRepo: deps.defaultRepo,
      cleanupWorktree: options?.cleanupWorktree ?? true,
      diffComments: options?.diffComments,
      postAction: deps.postAction,
      postMerge: deps.postMerge,
    });
    clearMergeErrorsForCodes(deps.setMergeErrorsByCode, targetCodes);
    deps.invalidateAll();
    notify.success(
      verdict === "approved" ? `Подтверждено в vrn-desk (${targets.length})` : returnSuccess(targets.length),
    );
    return true;
  } catch (err) {
    const msg = formatMutationError(err);
    deps.invalidateAll();
    if (isConflictError(err)) {
      const cleanMsg = msg.replace(/\.+$/, "").trim();
      const description =
        cleanMsg && msg !== DEFAULT_ACTION_ERROR
          ? `${cleanMsg}. Карточка синхронизирована с сервером — повторите действие при необходимости.`
          : "Карточка синхронизирована с сервером — повторите действие при необходимости.";
      notify.warning(
        verdict === "returned"
          ? allProposals
            ? "Не удалось отклонить предложение — состояние обновилось"
            : "Не удалось вернуть — состояние задачи обновилось"
          : "Состояние задачи обновилось",
        { description },
      );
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
    await deps.postAction(
      isProposalLetter
        ? makeCommand({ Action: "dismiss", ID: item.liveRef!.letterId!, Body: reason, Rev: deps.rev })
        : makeCommand({ Action: "close_task", Task: item.liveRef?.taskId ?? item.task, reason, status: "cancelled", Rev: deps.rev }),
    );
    deps.invalidateAll();
    notify.success(doneLabel);
  } catch (err) {
    reportActionError(
      err,
      deps.invalidateAll,
      isProposalLetter ? "Состояние предложения обновилось" : "Состояние задачи обновилось",
      "Данные синхронизированы — повторите действие при необходимости.",
      isProposalLetter ? "Не удалось отклонить предложение" : "Не удалось закрыть задачу",
      notify,
    );
  }
}

type ActionContext = DeskMutationOptions & {
  postActionMutation: ReturnType<typeof usePostAction>;
};

function useQuestionAnswer({
  liveReady, rev, postActionMutation, invalidateAll, setDemoItems,
}: ActionContext) {
  const answerQuestion = React.useCallback(
    async (item: DeskInboxItem, answer: string) => {
      if (!liveReady || !item.liveRef?.letterId) {
        setDemoItems((prev) =>
          prev.map((x) =>
            x.id === item.id
              ? {
                  ...x,
                  status: "approved",
                  unread: false,
                  messages: [
                    ...x.messages,
                    {
                      id: `ans-${Date.now()}`,
                      author: "Вы",
                      role: "human",
                      time: "только что",
                      tag: "L1 ответ",
                      text: answer,
                    },
                  ],
                }
              : x,
          ),
        );
        toast.success(`Ответ выбран: ${answer}`);
        return;
      }

      try {
        await postActionMutation.mutateAsync({
          data: makeCommand({
            Action: "answer",
            ID: item.liveRef.letterId,
            Answer: answer,
            Rev: rev,
          }),
        });
        invalidateAll();
        toast.success(`Ответ L1 записан: ${answer}`);
      } catch (err) {
        reportActionError(
          err,
          invalidateAll,
          "Состояние вопроса обновилось",
          "Карточка синхронизирована с сервером — повторите ответ при необходимости.",
          "Ошибка ответа L1",
        );
      }
    },
    [liveReady, rev, postActionMutation, invalidateAll, setDemoItems],
  );
  return answerQuestion;
}

function useThreadReplies({
  liveReady, rev, postActionMutation, invalidateAll, setDemoItems,
}: ActionContext) {
  const sendReply = React.useCallback(
    async (item: DeskInboxItem, text: string, targetLetterId?: number) => {
      if (!liveReady) {
        setDemoItems((prev) =>
          appendDemoThreadReply(prev, (x) => x.id === item.id, item.title, text, targetLetterId),
        );
        toast.success(`Ответ добавлен в тред ${item.task}`);
        return;
      }

      try {
        await postActionMutation.mutateAsync({
          data: makeCommand({
            Action: "receive",
            ID: targetLetterId ?? item.liveRef?.letterId ?? 0,
            Task: item.liveRef?.taskId ?? "",
            Title: item.title.slice(0, 155),
            Body: text,
            Sender: "Вы",
            Rev: rev,
          }),
        });
        invalidateAll();
        toast.success(`Ответ сохранён в треде ${item.task}`);
      } catch (err) {
        reportActionError(
          err,
          invalidateAll,
          "Тред обновился на сервере",
          "Данные синхронизированы — отправьте ответ ещё раз.",
          "Не удалось отправить ответ в тред",
        );
      }
    },
    [liveReady, rev, postActionMutation, invalidateAll, setDemoItems],
  );

  const sendTaskReply = React.useCallback(
    async (task: DeskTaskItem, text: string, targetLetterId?: number) => {
      if (!liveReady) {
        setDemoItems((prev) =>
          appendDemoThreadReply(prev, (x) => x.task === task.code, task.title, text, targetLetterId),
        );
        toast.success(`Ответ добавлен в задачу ${task.code}`);
        return;
      }

      try {
        await postActionMutation.mutateAsync({
          data: makeCommand({
            Action: "receive",
            ID: targetLetterId ?? task.letters[task.letters.length - 1]?.id ?? 0,
            Task: task.id,
            Title: task.title.slice(0, 155),
            Body: text,
            Sender: "Вы",
            Rev: rev,
          }),
        });
        invalidateAll();
        toast.success(`Ответ сохранён в задаче ${task.code}`);
      } catch (err) {
        reportActionError(
          err,
          invalidateAll,
          "Задача обновилась на сервере",
          "Данные синхронизированы — отправьте ответ ещё раз.",
          "Не удалось отправить ответ",
        );
      }
    },
    [liveReady, rev, postActionMutation, invalidateAll, setDemoItems],
  );
  return { sendReply, sendTaskReply };
}

function useTaskLifecycle({
  liveReady, rev, defaultRepo, demoItems, postActionMutation, invalidateAll, setDemoItems,
}: ActionContext) {
  const createTask = React.useCallback(
    async (title: string, body?: string, repo?: string) => {
      if (!liveReady) {
        const { created, nextNum } = buildDemoCreatedTask(title, body, demoItems.length);
        setDemoItems((prev) => [created, ...prev]);
        toast.success(`Создана задача VRN-${nextNum}`);
        return;
      }

      try {
        const res = await postActionMutation.mutateAsync({
          data: makeCommand({
            Action: "create",
            Title: title,
            Body: body ?? "",
            Repo: repo ?? defaultRepo,
            Rev: rev,
          }),
        });
        invalidateAll();
        toast.success(`Задача создана в vrn-desk${res.task ? ` (${res.task.slice(0, 8)})` : ""}`);
      } catch (err) {
        toast.error("Не удалось создать задачу", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [liveReady, rev, defaultRepo, demoItems.length, postActionMutation, invalidateAll, setDemoItems],
  );

  const closeTask = React.useCallback(
    (item: DeskInboxItem, reason: string) =>
      runCloseTask(
        { liveReady, rev, invalidateAll, setDemoItems, postAction: (data) => postActionMutation.mutateAsync({ data }) },
        item,
        reason,
      ),
    [liveReady, rev, postActionMutation, invalidateAll, setDemoItems],
  );
  return { createTask, closeTask };
}

function useCriticalDecision({
  liveReady, rev, postActionMutation, invalidateAll,
}: ActionContext) {
  const decideCritical = React.useCallback(
    async (item: DeskInboxItem, verdict: "approve" | "return", reason?: string) => {
      if (!liveReady || !item.liveRef?.letterId) {
        toast.success(
          verdict === "approve"
            ? `Критичное отклонение ${item.task} подтверждено`
            : `Критичное отклонение ${item.task} отклонено`,
        );
        return;
      }
      try {
        await postActionMutation.mutateAsync({
          data: makeCommand({
            Action: "decide_critical",
            ID: item.liveRef.letterId,
            Task: item.liveRef.taskId ?? "",
            Plan: item.liveRef.critical?.plan ?? 1,
            Part: item.liveRef.critical?.part ?? "",
            Verdict: verdict,
            Body: reason ?? "",
            Rev: rev,
            page_sha256: item.liveRef.critical?.page_sha256 ?? "",
            confirm_l3: true,
          }),
        });
        invalidateAll();
        toast.success(
          verdict === "approve"
            ? `Критичное отклонение ${item.task} подтверждено (L3)`
            : `Критичное отклонение ${item.task} возвращено`,
        );
      } catch (err) {
        reportActionError(
          err,
          invalidateAll,
          "Состояние критического гейта L3 обновилось",
          "Карточка синхронизирована с сервером — повторите решение при необходимости.",
          "Ошибка решения L3",
        );
      }
    },
    [liveReady, rev, postActionMutation, invalidateAll],
  );
  return decideCritical;
}

function useBulkCloseTasks({
  liveReady, rev, postActionMutation, invalidateAll, setDemoItems,
}: ActionContext) {
  const bulkCloseTasks = React.useCallback(
    async (taskRefs: string[], reason: string) => {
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
              Action: "close_task",
              Task: ref,
              reason: reason || "Закрыто массово из каталога задач",
              status: "cancelled",
              Rev: curRev++,
            }),
          });
        }
        invalidateAll();
        toast.success(`Закрыто задач: ${taskRefs.length}`);
      } catch (err) {
        toast.error("Не удалось закрыть часть задач", {
          description: err instanceof Error ? err.message : String(err),
        });
        invalidateAll();
      }
    },
    [liveReady, rev, postActionMutation, invalidateAll, setDemoItems],
  );

  return bulkCloseTasks;
}

function useCreateNote({
  liveReady, rev, postActionMutation, invalidateAll,
}: ActionContext) {
  const createNote = React.useCallback(
    async (title: string, body: string) => {
      if (!liveReady) {
        toast.success(`Заметка «${title}» сохранена (Demo)`);
        return;
      }
      try {
        await postActionMutation.mutateAsync({
          data: makeCommand({
            Action: "note",
            Title: title,
            Body: body,
            Rev: rev,
          }),
        });
        invalidateAll();
        toast.success(`Заметка «${title}» сохранена в vrn-desk`);
      } catch (err) {
        toast.error("Не удалось сохранить заметку", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [liveReady, rev, postActionMutation, invalidateAll],
  );
  return createNote;
}

export function useDeskMutations(options: DeskMutationOptions) {
  const { liveReady, rev, defaultRepo, invalidateAll, setDemoItems } = options;
  const postActionMutation = usePostAction();
  const postMergeMutation = usePostGitMerge();
  const [mergeErrorsByCode, setMergeErrorsByCode] = React.useState<Record<string, string>>({});

  const clearMergeError = React.useCallback((code: string) => {
    clearMergeErrorsForCodes(setMergeErrorsByCode, [code]);
  }, []);

  const decideItems = React.useCallback(
    async (
      targets: DeskInboxItem[],
      verdict: "approved" | "returned",
      reason?: string,
      options?: { cleanupWorktree?: boolean; diffComments?: DiffCommentInput[] },
    ): Promise<boolean> =>
      runDecideItems(
        {
          liveReady,
          rev,
          defaultRepo,
          invalidateAll,
          setDemoItems,
          setMergeErrorsByCode,
          postAction: (data) => postActionMutation.mutateAsync({ data }),
          postMerge: (data) => postMergeMutation.mutateAsync({ data: data as MergeRequest }),
        },
        targets,
        verdict,
        reason,
        options,
      ),
    [liveReady, rev, defaultRepo, postActionMutation, postMergeMutation, invalidateAll, setDemoItems],
  );

  const context = { ...options, postActionMutation };
  const answerQuestion = useQuestionAnswer(context);
  const { sendReply, sendTaskReply } = useThreadReplies(context);
  const { createTask, closeTask } = useTaskLifecycle(context);
  const decideCritical = useCriticalDecision(context);
  const bulkCloseTasks = useBulkCloseTasks(context);
  const createNote = useCreateNote(context);

  return {
    isMutating: postActionMutation.isPending || postMergeMutation.isPending,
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

import * as React from "react";
import { toast } from "sonner";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { deskFetch } from "@/api/mutator";
import { isConflictError, resolveDefaultRepo } from "@/api/use-desk-data";
import { type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskDraftsState } from "./use-desk-drafts";

export function buildQuarantineActionPayload(params: {
  action: "link" | "take" | "dismiss";
  letterId: number;
  title: string;
  defaultRepo: string;
  rev: number;
  commandId: string;
}) {
  const { action, letterId, title, defaultRepo, rev, commandId } = params;
  return {
    Action: action,
    ID: letterId,
    Task: "",
    Title: action === "take" ? title : "",
    Repo: action === "take" ? defaultRepo : "",
    ...(action === "take" ? { approve_plan: false } : {}),
    Rev: rev,
    command_id: commandId,
  };
}

type QuarantineOptions = Pick<SlidingDeskProps, "entities" | "isLive" | "onRefresh"> &
  Pick<DeskDraftsState, "queryClient">;

type TaskReference = { id: string; label: string };

function useQuarantineLink({
  isLive,
  queryClient,
  onRefresh,
  resolveTaskId,
}: Pick<QuarantineOptions, "isLive" | "queryClient" | "onRefresh"> & { resolveTaskId: (taskRef: string) => TaskReference }) {
  const handleLinkToTask = React.useCallback(
    async (letterId: number, taskCode: string) => {
      const target = resolveTaskId(taskCode);
      if (!target.id) {
        toast.error("Выберите задачу для привязки");
        return;
      }
      if (!isLive) {
        toast.success(`Сообщение привязано к ${target.label} (демо)`);
        return;
      }
      if (!letterId) {
        toast.error("Не найден идентификатор входящего сообщения");
        return;
      }
      const snap = queryClient.getQueryData<StateSnapshot>(getGetStateQueryKey());
      const curRev = ((snap?.data as { rev?: number } | undefined)?.rev) ?? 0;
      const cmdId = `ui-link-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        await deskFetch("/api/action", {
          method: "POST",
          body: JSON.stringify({
            Action: "link",
            ID: letterId,
            Task: target.id,
            Rev: curRev,
            command_id: cmdId,
          }),
        });
        onRefresh();
        toast.success(`Сообщение привязано к ${target.label}`);
      } catch (err) {
        if (isConflictError(err)) {
          onRefresh();
          toast.warning("Состояние входящего обновилось", {
            description: "Карточка синхронизирована с сервером — повторите привязку при необходимости.",
          });
        } else {
          toast.error("Не удалось привязать сообщение к задаче", {
            description: err instanceof Error ? err.message : String(err),
          });
        }
      }
    },
    [isLive, queryClient, onRefresh, resolveTaskId],
  );

  return handleLinkToTask;
}

export function useDeskQuarantine({
  entities,
  isLive,
  onRefresh,
  queryClient,
}: QuarantineOptions) {
  const resolveTaskId = React.useCallback(
    (taskRef: string): TaskReference => {
      const trimmed = taskRef.trim();
      const matched = entities.find(
        (e) =>
          e.code.toUpperCase() === trimmed.toUpperCase() ||
          e.taskItem?.id === trimmed ||
          e.id === trimmed,
      );
      return {
        id: matched?.taskItem?.id ?? trimmed,
        label: matched?.code ?? trimmed,
      };
    },
    [entities],
  );

  const handleLinkToTask = useQuarantineLink({ isLive, queryClient, onRefresh, resolveTaskId });

  const handleQuarantineAction = React.useCallback(
    async (
      entity: StreamEntity,
      action: "link" | "take" | "dismiss",
      targetTaskId?: string,
    ) => {
      const letterId =
        entity.liveRef?.letterId ?? entity.oobCommit?.letterId ?? entity.letters[0]?.id ?? 0;
      if (action === "link" && targetTaskId) {
        await handleLinkToTask(letterId, targetTaskId);
        return;
      }
      if (!isLive) {
        toast.success(
          action === "link"
            ? `Сообщение привязано к ${targetTaskId || "задаче"} (демо)`
            : action === "take"
              ? `Создана задача из «${entity.title.slice(0, 40)}» (демо)`
              : "Сообщение оставлено в карантине / отклонено (демо)",
        );
        return;
      }
      if (!letterId) {
        toast.error("Не найден идентификатор входящего сообщения");
        return;
      }
      const snap = queryClient.getQueryData<StateSnapshot>(getGetStateQueryKey());
      const curRev = ((snap?.data as { rev?: number } | undefined)?.rev) ?? 0;
      const defaultRepo = resolveDefaultRepo(snap);
      const cmdId = `ui-quarantine-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        await deskFetch("/api/action", {
          method: "POST",
          body: JSON.stringify(
            buildQuarantineActionPayload({
              action,
              letterId,
              title: entity.title,
              defaultRepo,
              rev: curRev,
              commandId: cmdId,
            }),
          ),
        });
        onRefresh();
        toast.success(
          action === "take"
            ? "Создана новая задача из входящего сообщения"
            : "Сообщение отклонено из карантина",
        );
      } catch (err) {
        if (isConflictError(err)) {
          onRefresh();
          toast.warning("Состояние карантина обновилось", {
            description: "Карточка синхронизирована с сервером — повторите действие при необходимости.",
          });
        } else {
          toast.error("Не удалось обработать сообщение из карантина", {
            description: err instanceof Error ? err.message : String(err),
          });
        }
      }
    },
    [isLive, queryClient, onRefresh, handleLinkToTask],
  );

  return {
    handleLinkToTask,
    handleQuarantineAction,
  };
}

export type DeskQuarantineState = ReturnType<typeof useDeskQuarantine>;

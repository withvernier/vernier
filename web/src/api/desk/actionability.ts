import { isEqual } from "es-toolkit";
import { z } from "zod";
import { deskFetch, getDeskApiError } from "./http-helpers";
import { acquireSharedDeskEventSource } from "./sse-hub";
import { attachDeskSSE } from "./sse-state-sync";

export const ACTIONABILITY_PATH = "/api/actionability";

const groupSchema = z.enum(["mine", "other", "past"]);
const key = z.string().trim().min(1);
const count = z.number().int().nonnegative();
const descriptorSchema = z.looseObject({
  kind: key,
  label: z.string().optional(),
  project_id: key.nullish(),
  task_id: key.nullish(),
  part: key.nullish(),
  part_key: key.nullish(),
  rev: count.nullish(),
  request_id: count.positive().nullish(),
  letter_id: count.positive().nullish(),
});
const actionSchema = z.union([key, descriptorSchema]);

const stepSchema = z.looseObject({
  group: groupSchema,
  phase: key,
  owner: z
    .looseObject({ kind: key, id: key.or(z.literal("")).nullish() })
    .nullish(),
  primary_action: z.union([z.literal(""), actionSchema]).nullish(),
  available_actions: z.array(actionSchema).nullish(),
  reason: z.union([key, z.looseObject({ code: key })]),
  decision_origin: z.enum(["human_direct", "delegated_auto", ""]).nullish(),
  completion: z
    .object({
      accepted: z.boolean(),
      merge_verified: z.boolean(),
      deployment_confirmed: z.boolean(),
    })
    .optional(),
});

const taskSchema = stepSchema.extend({
  task_id: key,
  project_id: key.nullish(),
  rev: count.nullish(),
  lifecycle: z.enum(["open", "cancelled", "superseded"]),
  primary_part: key.nullish(),
  secondary_parts: z.array(stepSchema.extend({ part: key })).nullish(),
  title: z.string().optional(),
  number: count.positive().optional(),
  code: key.optional(),
  explanation: z.string().nullish(),
});

const pageSchema = z.object({
  items: z.array(taskSchema),
  counts: z
    .object({ mine: count, other: count, past: count, total: count.optional() })
    .transform(({ mine, other, past, total }) => ({
      mine,
      other,
      past,
      total: total ?? (mine + other + past),
    })),
  rev: count,
});

type Group = z.infer<typeof groupSchema>;
export type ActionabilityCommand = z.infer<typeof actionSchema>;
export type TaskActionability = z.infer<typeof taskSchema>;
export type ActionabilityPage = z.infer<typeof pageSchema>;

export interface BoundActionabilityCommand {
  taskId: string;
  projectId?: string;
  part?: string;
  rev: number;
  action: ActionabilityCommand;
}

export function getActionabilityCommand(
  task: TaskActionability,
  rev: number,
): BoundActionabilityCommand | null {
  const action = task.primary_action;
  if (
    !rev ||
    task.group !== "mine" ||
    task.lifecycle !== "open" ||
    !action ||
    (task.rev != null && task.rev !== rev) ||
    !task.available_actions?.some((candidate) => isEqual(candidate, action))
  )
    return null;

  const descriptor = typeof action === "string" ? undefined : action;
  const part = descriptor?.part ?? descriptor?.part_key ?? undefined;
  if (
    (descriptor?.rev != null && descriptor.rev !== rev) ||
    (descriptor?.task_id != null && descriptor.task_id !== task.task_id) ||
    (descriptor?.project_id != null &&
      task.project_id != null &&
      descriptor.project_id !== task.project_id) ||
    (descriptor?.part != null &&
      descriptor.part_key != null &&
      descriptor.part !== descriptor.part_key) ||
    (part != null && task.primary_part != null && part !== task.primary_part)
  )
    return null;

  return {
    taskId: task.task_id,
    projectId: descriptor?.project_id ?? task.project_id ?? undefined,
    part: part ?? task.primary_part ?? undefined,
    rev,
    action,
  };
}

export function matchesActionabilityCommand(
  current: ActionabilityPage,
  expected: BoundActionabilityCommand,
): boolean {
  const task = current.items.find(({ task_id }) => task_id === expected.taskId);
  return (
    !!task && isEqual(getActionabilityCommand(task, current.rev), expected)
  );
}

export interface ActionabilityQuery {
  group?: Group;
  limit?: number;
  offset?: number;
}

export async function fetchActionability(
  query: ActionabilityQuery = {},
  signal?: AbortSignal,
): Promise<ActionabilityPage> {
  const { group, limit, offset } = query;
  const response = await deskFetch<unknown>(ACTIONABILITY_PATH, {
    method: "GET",
    cache: "no-store",
    query: { group, limit, offset },
    signal,
  });
  return pageSchema.parse(response);
}

export function isActionabilityUnavailable(error: unknown): boolean {
  const status = getDeskApiError(error)?.status;
  return status === 404 || status === 405 || status === 501;
}

export function paginateActionabilitySnapshot<T extends { group: Group }>(
  tasks: readonly T[],
  { group, limit = 50, offset = 0 }: ActionabilityQuery,
) {
  const counts = { mine: 0, other: 0, past: 0, total: tasks.length };
  for (const task of tasks) counts[task.group]++;
  const visible = tasks.filter((task) =>
    group ? task.group === group : task.group !== "past",
  );
  return { counts, items: visible.slice(offset, offset + (limit || 50)) };
}

export function subscribeActionabilityUpdates(
  onUpdate: (minRev?: number) => void,
) {
  return attachDeskSSE(acquireSharedDeskEventSource(), {
    invalidateState: onUpdate,
    invalidateKnowledge: () => {},
  });
}

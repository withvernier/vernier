import { isEqual } from "es-toolkit";
import { z } from "zod";
import { deskFetch, getDeskApiError } from "./http-helpers";
import { acquireSharedDeskEventSource } from "./sse-hub";
import { attachDeskSSE } from "./sse-state-sync";

export const ACTIONABILITY_PATH = "/api/actionability";

const groupSchema = z.enum(["mine", "other", "past"]);
const actionScopeSchema = z.enum(["desk_operator", "agent_worker"]);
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
  action_scope: z.union([actionScopeSchema, z.literal("")]).nullish(),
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

export type ActionabilityGroup = z.infer<typeof groupSchema>;
export type ActionabilityScope = z.infer<typeof actionScopeSchema>;
export type ActionabilityCommand = z.infer<typeof actionSchema>;
export type TaskActionability = z.infer<typeof taskSchema>;
export type ActionabilityPage = z.infer<typeof pageSchema>;

const EXECUTION_STEP_ACTIONS = new Set([
  "start",
  "plan",
  "rework",
  "submit",
  "renew_critical",
]);

const INTERACTIVE_DESK_ACTIONS = new Set([
  "review_plan",
  "review_result",
  "review_critical",
  "merge",
  "answer_question",
]);

export function getActionabilityReasonCode(
  task?: Pick<TaskActionability, "reason"> | null,
): string {
  if (!task) return "";
  const raw = typeof task.reason === "string" ? task.reason : task.reason.code;
  return raw.trim().toLowerCase();
}

export function isActionabilityMergeBlocked(
  task?: Pick<TaskActionability, "reason"> | null,
): boolean {
  return getActionabilityReasonCode(task) === "merge_blocked";
}

export function getActionabilityActionKind(
  action?: TaskActionability["primary_action"],
): string {
  if (!action) return "";
  return (typeof action === "string" ? action : action.kind).trim().toLowerCase();
}

/**
 * Classifies whether a task's current actionability step belongs to the interactive
 * Desk operator (`desk_operator`) rather than an agent execution step (`agent_worker`).
 * Prefers server-provided `action_scope` and falls back to action-kind heuristics.
 */
export function isOperatorActionability(task: TaskActionability): boolean {
  if (task.group !== "mine" || task.lifecycle !== "open") {
    return false;
  }
  if (task.action_scope === "desk_operator") return true;
  if (task.action_scope === "agent_worker") return false;

  const primary = getActionabilityActionKind(task.primary_action);
  const availableKinds = (task.available_actions ?? [])
    .map(getActionabilityActionKind)
    .filter(Boolean);
  if (availableKinds.some((kind) => INTERACTIVE_DESK_ACTIONS.has(kind))) {
    return true;
  }
  if (primary) {
    return !EXECUTION_STEP_ACTIONS.has(primary);
  }
  return !(
    availableKinds.length > 0 &&
    availableKinds.every((kind) => EXECUTION_STEP_ACTIONS.has(kind))
  );
}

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

export interface ActionabilityQuery {
  group?: ActionabilityGroup;
  include_closed?: boolean;
  limit?: number;
  offset?: number;
}

export async function fetchActionability(
  query: ActionabilityQuery = {},
  signal?: AbortSignal,
): Promise<ActionabilityPage> {
  const { group, include_closed, limit, offset } = query;
  const response = await deskFetch<unknown>(ACTIONABILITY_PATH, {
    method: "GET",
    cache: "no-store",
    query: { group, include_closed, limit, offset },
    signal,
  });
  return pageSchema.parse(response);
}

export function isActionabilityUnavailable(error: unknown): boolean {
  const status = getDeskApiError(error)?.status;
  return status === 404 || status === 405 || status === 501;
}

export function subscribeActionabilityUpdates(
  onUpdate: (minRev?: number) => void,
) {
  return attachDeskSSE(acquireSharedDeskEventSource(), {
    invalidateState: onUpdate,
    invalidateKnowledge: () => {},
  });
}

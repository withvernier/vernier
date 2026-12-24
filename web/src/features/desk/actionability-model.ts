import type { RawTask } from "@/api/desk/types";
import type { StateSnapshot } from "@/api/generated/model";
import { formatTaskKey } from "@/lib/task-prefix";
import { z } from "zod";

const participationKind = z.enum(["human_direct", "delegated_auto"]);
const nonBlank = z.string().refine((value) => value.trim().length > 0);

const actionabilitySchema = z.looseObject({
  primary_action: z
    .looseObject({
      kind: nonBlank,
      label: nonBlank,
      actor: participationKind,
      part_key: nonBlank.nullish(),
      request_id: z.number().int().positive().nullish(),
      letter_id: z.number().int().positive().nullish(),
    })
    .nullable(),
  explanation: z.string().nullish(),
  participants: z
    .array(
      z.looseObject({
        kind: participationKind,
        label: nonBlank,
      }),
    )
    .nullish(),
});

export type TaskActionabilityDTO = z.infer<typeof actionabilitySchema>;
export type ActionabilityAction = NonNullable<
  TaskActionabilityDTO["primary_action"]
>;
export type ActionabilitySnapshot = Pick<StateSnapshot, "data" | "task_prefix">;

export const ACTIONABILITY_GROUPS = ["mine", "other", "past"] as const;
export type ActionabilityGroup = (typeof ACTIONABILITY_GROUPS)[number];

type SnapshotTask = RawTask & { actionability?: unknown };
type ActionabilityPart = Pick<
  NonNullable<RawTask["parts"]>[number],
  "key" | "text"
>;

export interface ActionabilityTask {
  id: string;
  code: string;
  title: string;
  group: ActionabilityGroup;
  parts: readonly ActionabilityPart[];
  primaryAction: ActionabilityAction | null;
  projection: TaskActionabilityDTO | null;
}

const CLOSED_STATES = new Set([
  "cancelled",
  "closed",
  "dismissed",
  "done",
  "merged",
  "superseded",
]);

function projectTask(
  task: SnapshotTask,
  taskPrefix: string | undefined,
): ActionabilityTask {
  const projection =
    actionabilitySchema.safeParse(task.actionability).data ?? null;
  const action = projection?.primary_action;
  const closed =
    Boolean(task.closed_status || task.closed_at || task.superseded_by) ||
    CLOSED_STATES.has(task.state) ||
    (task.state === "evidence_complete" && !action);
  const primaryAction =
    !closed && action?.actor === "human_direct" ? action : null;

  return {
    id: task.id,
    code: formatTaskKey(task.number, taskPrefix),
    title: task.title,
    group: closed ? "past" : primaryAction ? "mine" : "other",
    parts: (task.parts ?? []).map(({ key, text }) => ({ key, text })),
    primaryAction,
    projection,
  };
}

export function adaptActionabilitySnapshot(
  snapshot: ActionabilitySnapshot,
): ActionabilityTask[] {
  // Keep the task-level projection intact, including extra server diagnostics.
  const data = snapshot.data as
    | { tasks?: SnapshotTask[] | null }
    | null
    | undefined;
  return Array.isArray(data?.tasks)
    ? data.tasks.map((task) => projectTask(task, snapshot.task_prefix))
    : [];
}

export function buildActionabilityQueue(
  tasks: readonly ActionabilityTask[],
  query = "",
) {
  const groups: Record<ActionabilityGroup, ActionabilityTask[]> = {
    mine: [],
    other: [],
    past: [],
  };
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);

  for (const task of tasks) {
    if (terms.length) {
      const searchable = [
        task.code,
        task.title,
        ...task.parts.flatMap(({ key, text }) => [key, text]),
      ]
        .join("\n")
        .toLowerCase();
      if (!terms.every((term) => searchable.includes(term))) continue;
    }
    groups[task.group].push(task);
  }

  const counts = {
    mine: groups.mine.length,
    other: groups.other.length,
    past: groups.past.length,
  };
  return { groups, counts, total: counts.mine + counts.other + counts.past };
}

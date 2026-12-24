import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale, useT } from "@/lib/i18n";
import { useId, useMemo, useState } from "react";
import {
  ActionabilityCard,
  type OnActionabilityAction,
} from "./actionability-card";
import {
  ACTIONABILITY_GROUPS,
  type ActionabilityGroup,
  type ActionabilitySnapshot,
  type ActionabilityTask,
  adaptActionabilitySnapshot,
  buildActionabilityQueue,
} from "./actionability-model";

const GROUP_LABELS = {
  en: {
    mine: "Your decision",
    other: "No action needed from you",
    past: "History",
  },
  ru: { mine: "Ваше решение", other: "Без вашего участия", past: "История" },
};

type SelectionQueue = {
  tasks: readonly ActionabilityTask[];
  counts: Record<ActionabilityGroup, number>;
  group: ActionabilityGroup;
  onGroupChange: (group: ActionabilityGroup) => void;
  selectedId: string | undefined;
  onSelect: (id: string) => void;
};

type QueueProps =
  | SelectionQueue
  | {
      snapshot: ActionabilitySnapshot;
      onAction: OnActionabilityAction;
    };

export function ActionabilityQueue(props: QueueProps) {
  const id = useId();
  const t = useT();
  const [locale] = useLocale();
  const labels =
    GROUP_LABELS[locale as keyof typeof GROUP_LABELS] ?? GROUP_LABELS.en;
  const [query, setQuery] = useState("");
  const snapshot = "snapshot" in props ? props.snapshot : undefined;
  const snapshotTasks = useMemo(
    () => (snapshot ? adaptActionabilitySnapshot(snapshot) : []),
    [snapshot],
  );
  const tasks = "tasks" in props ? props.tasks : snapshotTasks;
  const { groups, counts, total } = useMemo(
    () => buildActionabilityQueue(tasks, query),
    [tasks, query],
  );

  return (
    <div className="min-w-0 space-y-4">
      {"tasks" in props && (
        <div className="flex flex-wrap gap-2">
          {ACTIONABILITY_GROUPS.map((group) => (
            <Button
              key={group}
              size="sm"
              variant={group === props.group ? "primary" : "outline"}
              aria-pressed={group === props.group}
              onClick={() => props.onGroupChange(group)}
            >
              {labels[group]} <Badge mono>{props.counts[group]}</Badge>
            </Button>
          ))}
        </div>
      )}
      <Input
        type="search"
        aria-label={t("common.find")}
        placeholder={t("common.find")}
        value={query}
        onInput={(event) => setQuery(event.currentTarget.value)}
      />
      {("tasks" in props ? [props.group] : ACTIONABILITY_GROUPS).map(
        (group) => {
          const headingId = `${id}-${group}`;
          return (
            <section
              key={group}
              aria-labelledby={headingId}
              className="space-y-2"
            >
              <h2
                id={headingId}
                className={
                  "tasks" in props
                    ? "sr-only"
                    : "flex items-center gap-2 text-sm font-medium text-foreground"
                }
              >
                {labels[group]}{" "}
                {"snapshot" in props && <Badge mono>{counts[group]}</Badge>}
              </h2>
              {groups[group].length > 0 && (
                <ul className="space-y-2">
                  {groups[group].map((task) => (
                    <li key={task.id}>
                      <QueueTask task={task} queue={props} />
                    </li>
                  ))}
                </ul>
              )}
            </section>
          );
        },
      )}
      {total === 0 && (
        <p role="status" className="text-sm text-muted-foreground">
          {t(tasks.length ? "stream.noMatches" : "stream.emptyProject")}
        </p>
      )}
    </div>
  );
}

function QueueTask({
  task,
  queue,
}: {
  task: ActionabilityTask;
  queue: QueueProps;
}) {
  if ("onAction" in queue)
    return <ActionabilityCard task={task} onAction={queue.onAction} />;
  return (
    <button
      type="button"
      aria-current={queue.selectedId === task.id ? "true" : undefined}
      className="w-full cursor-pointer rounded-lg border border-border p-3 text-start hover:bg-surface-subtle aria-[current=true]:border-primary"
      onClick={() => queue.onSelect(task.id)}
    >
      {task.code && (
        <span className="block font-mono text-xs text-muted-foreground">
          {task.code}
        </span>
      )}
      <span className="wrap-anywhere text-sm font-medium">{task.title}</span>
    </button>
  );
}

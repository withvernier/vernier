import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { useLocale, useT } from "@/lib/i18n";
import { useId, useMemo, useState } from "react";
import {
  ActionabilityCard,
  type OnActionabilityAction,
} from "./actionability-card";
import {
  ACTIONABILITY_GROUPS,
  type ActionabilitySnapshot,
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

export function ActionabilityQueue({
  snapshot,
  onAction,
}: {
  snapshot: ActionabilitySnapshot;
  onAction: OnActionabilityAction;
}) {
  const id = useId();
  const t = useT();
  const [locale] = useLocale();
  const labels = locale === "ru" ? GROUP_LABELS.ru : GROUP_LABELS.en;
  const [query, setQuery] = useState("");
  const tasks = useMemo(() => adaptActionabilitySnapshot(snapshot), [snapshot]);
  const { groups, counts, total } = useMemo(
    () => buildActionabilityQueue(tasks, query),
    [tasks, query],
  );

  return (
    <div className="min-w-0 space-y-4">
      <Input
        type="search"
        aria-label={t("common.find")}
        placeholder={t("common.find")}
        value={query}
        onInput={(event) => setQuery(event.currentTarget.value)}
      />
      {ACTIONABILITY_GROUPS.map((group) => {
        const headingId = `${id}-${group}`;
        return (
          <section
            key={group}
            aria-labelledby={headingId}
            className="space-y-2"
          >
            <h2
              id={headingId}
              className="flex items-center gap-2 text-sm font-medium text-foreground"
            >
              {labels[group]} <Badge mono>{counts[group]}</Badge>
            </h2>
            {counts[group] > 0 && (
              <ul className="space-y-2">
                {groups[group].map((task) => (
                  <li key={task.id}>
                    <ActionabilityCard task={task} onAction={onAction} />
                  </li>
                ))}
              </ul>
            )}
          </section>
        );
      })}
      {total === 0 && (
        <p role="status" className="text-sm text-muted-foreground">
          {t(tasks.length ? "stream.noMatches" : "stream.emptyProject")}
        </p>
      )}
    </div>
  );
}

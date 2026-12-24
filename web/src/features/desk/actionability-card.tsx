import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/i18n";
import { useId } from "react";
import type {
  ActionabilityAction,
  ActionabilityTask,
} from "./actionability-model";

const COPY = {
  en: {
    details: "Details",
    inspector: "How the action was chosen",
    noExplanation: "The server did not provide an explanation.",
    human: "Direct human participation",
    delegated: "Delegated automation",
  },
  ru: {
    details: "Подробности",
    inspector: "Как выбрано действие",
    noExplanation: "Сервер не предоставил объяснение.",
    human: "Прямое участие человека",
    delegated: "Делегированная автоматизация",
  },
};

type CardCopy = (typeof COPY)[keyof typeof COPY];
export type OnActionabilityAction = (
  taskId: string,
  action: ActionabilityAction,
) => void;

const disclosureClass =
  "border-t border-border-subtle pt-2 text-xs text-muted-foreground";
const summaryClass =
  "w-fit cursor-pointer rounded-sm font-medium hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2";

function ActionabilityDetails({
  task,
  copy,
}: {
  task: ActionabilityTask;
  copy: CardCopy;
}) {
  const participants = task.projection?.participants ?? [];
  const human = participants.filter(({ kind }) => kind === "human_direct");
  const delegated = participants.filter(
    ({ kind }) => kind === "delegated_auto",
  );
  if (!task.parts.length && !participants.length) return null;

  return (
    <details className={disclosureClass}>
      <summary className={summaryClass}>{copy.details}</summary>
      {task.parts.length > 0 && (
        <ul className="mt-2 space-y-1">
          {task.parts.map(({ key, text }) => (
            <li key={key} className="flex gap-2">
              <span className="shrink-0 font-mono text-foreground-secondary">
                {key}
              </span>
              <span className="min-w-0 wrap-anywhere">{text}</span>
            </li>
          ))}
        </ul>
      )}
      {participants.length > 0 && (
        <dl className="mt-2 space-y-1 wrap-anywhere">
          {human.length > 0 && (
            <div>
              <dt className="font-medium text-foreground-secondary">
                {copy.human}
              </dt>
              <dd>{human.map(({ label }) => label).join(", ")}</dd>
            </div>
          )}
          {delegated.length > 0 && (
            <div>
              <dt className="font-medium text-foreground-secondary">
                {copy.delegated}
              </dt>
              <dd>{delegated.map(({ label }) => label).join(", ")}</dd>
            </div>
          )}
        </dl>
      )}
    </details>
  );
}

function ActionabilityInspector({
  projection,
  copy,
}: {
  projection: ActionabilityTask["projection"];
  copy: CardCopy;
}) {
  return (
    <details className={disclosureClass}>
      <summary className={summaryClass}>{copy.inspector}</summary>
      <p className="mt-2 whitespace-pre-wrap wrap-anywhere">
        {projection?.explanation?.trim()
          ? projection.explanation
          : copy.noExplanation}
      </p>
      {projection && (
        <pre className="mt-2 max-h-60 overflow-auto rounded-lg bg-surface-subtle p-2 text-foreground-secondary">
          <code>{JSON.stringify(projection, null, 2)}</code>
        </pre>
      )}
    </details>
  );
}

export function ActionabilityCard({
  task,
  onAction,
}: {
  task: ActionabilityTask;
  onAction: OnActionabilityAction;
}) {
  const headingId = useId();
  const [locale] = useLocale();
  const copy = locale === "ru" ? COPY.ru : COPY.en;
  const action = task.primaryAction;

  return (
    <article
      aria-labelledby={headingId}
      className="min-w-0 space-y-2 rounded-xl border border-border bg-surface p-3"
    >
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="font-mono text-xs text-muted-foreground">
            {task.code}
            {action?.part_key && ` · ${action.part_key}`}
          </div>
          <h3
            id={headingId}
            className="wrap-anywhere text-sm font-medium text-foreground"
          >
            {task.title}
          </h3>
        </div>
        {action && (
          <Button
            variant="primary"
            size="sm"
            className="h-auto min-h-8 max-w-full py-1 whitespace-normal wrap-anywhere"
            onClick={() => onAction(task.id, action)}
          >
            {action.label}
          </Button>
        )}
      </header>
      <ActionabilityDetails task={task} copy={copy} />
      <ActionabilityInspector projection={task.projection} copy={copy} />
    </article>
  );
}

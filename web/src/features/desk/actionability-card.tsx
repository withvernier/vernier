import type { TaskActionability } from "@/api/desk/actionability";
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
    accepted: "Accepted",
    merged: "Merge verified",
    deployed: "Deployment confirmed",
    yes: "Yes",
    no: "No",
    waiting: "Waiting for the next step",
    reasons: {
      plan_due: "A plan is needed.",
      plan_returned: "The plan was returned for changes.",
      plan_review_due: "The plan is awaiting review.",
      result_review_due: "The result is awaiting review.",
      critical_review_due: "A critical decision is awaiting review.",
      critical_returned: "The critical request was returned.",
      critical_renewal_due: "The critical request needs renewal.",
      checks_due: "Required checks are pending.",
      merge_due: "The work is ready to merge.",
      task_not_ready_to_merge: "The merge is blocked by remaining work.",
      dependency_due: "A dependency is pending.",
      active_run: "The run is active.",
      part_ready: "The part is ready to start.",
      part_rework_due: "The part needs rework.",
      evidence_complete: "The required evidence is complete.",
      cancelled: "The task was cancelled.",
      superseded: "The task was superseded.",
    },
  },
  ru: {
    details: "Подробности",
    inspector: "Как выбрано действие",
    noExplanation: "Сервер не предоставил объяснение.",
    human: "Прямое участие человека",
    delegated: "Делегированная автоматизация",
    accepted: "Принято",
    merged: "Слияние подтверждено",
    deployed: "Развёртывание подтверждено",
    yes: "Да",
    no: "Нет",
    waiting: "Ожидается следующий шаг",
    reasons: {
      plan_due: "Нужно подготовить план.",
      plan_returned: "План возвращён на доработку.",
      plan_review_due: "План ожидает ревью.",
      result_review_due: "Результат ожидает ревью.",
      critical_review_due: "Критическое решение ожидает ревью.",
      critical_returned: "Критический запрос возвращён.",
      critical_renewal_due: "Критический запрос нужно обновить.",
      checks_due: "Ожидаются обязательные проверки.",
      merge_due: "Работа готова к слиянию.",
      task_not_ready_to_merge: "Для слияния нужно завершить оставшуюся работу.",
      dependency_due: "Ожидается выполнение зависимости.",
      active_run: "Запуск активен.",
      part_ready: "Можно начать работу над частью.",
      part_rework_due: "Часть нужно доработать.",
      evidence_complete: "Нужные доказательства собраны.",
      cancelled: "Задача отменена.",
      superseded: "Задача замещена.",
    },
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

function formatReason(reason: TaskActionability["reason"], copy: CardCopy) {
  const code = typeof reason === "string" ? reason : reason.code;
  return Object.hasOwn(copy.reasons, code)
    ? copy.reasons[code as keyof CardCopy["reasons"]]
    : copy.waiting;
}

function ActionabilityFacts({
  step,
  copy,
}: {
  step: Pick<
    TaskActionability,
    "completion" | "decision_origin" | "owner" | "reason"
  >;
  copy: CardCopy;
}) {
  const { completion, decision_origin, owner, reason } = step;
  return (
    <div className="space-y-1">
      <p>
        {formatReason(reason, copy)} {owner?.id && <span>· {owner.id}</span>}
      </p>
      {decision_origin && (
        <p>
          {decision_origin === "human_direct" ? copy.human : copy.delegated}
        </p>
      )}
      {completion && (
        <dl className="flex flex-wrap gap-x-4">
          {(
            [
              [copy.accepted, completion.accepted],
              [copy.merged, completion.merge_verified],
              [copy.deployed, completion.deployment_confirmed],
            ] as const
          ).map(([label, confirmed]) => (
            <div key={label}>
              <dt className="font-medium">{label}</dt>
              <dd>{confirmed ? copy.yes : copy.no}</dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  );
}

function ActionabilityInspector({
  projection,
  liveProjection,
  copy,
}: {
  projection: ActionabilityTask["projection"];
  liveProjection?: TaskActionability;
  copy: CardCopy;
}) {
  const diagnostic = liveProjection ?? projection;
  return (
    <details className={disclosureClass}>
      <summary className={summaryClass}>{copy.inspector}</summary>
      <p className="mt-2 whitespace-pre-wrap wrap-anywhere">
        {diagnostic?.explanation?.trim() ||
          (liveProjection
            ? formatReason(liveProjection.reason, copy)
            : copy.noExplanation)}
      </p>
      {diagnostic && (
        <pre className="mt-2 max-h-60 overflow-auto rounded-lg bg-surface-subtle p-2 text-foreground-secondary">
          <code>{JSON.stringify(diagnostic, null, 2)}</code>
        </pre>
      )}
    </details>
  );
}

type CardAction = {
  label: string;
  part?: string;
  disabled?: boolean;
  onClick: () => void;
};

export function ActionabilityCard({
  task,
  onAction,
  liveProjection,
  primaryAction,
}: {
  task: ActionabilityTask;
  onAction?: OnActionabilityAction;
  liveProjection?: TaskActionability;
  primaryAction?: CardAction;
}) {
  const headingId = useId();
  const [locale] = useLocale();
  const copy = COPY[locale as keyof typeof COPY] ?? COPY.en;
  const legacyAction = task.primaryAction;
  const action =
    primaryAction ??
    (legacyAction && onAction
      ? {
          label: legacyAction.label,
          part: legacyAction.part_key ?? undefined,
          disabled: false,
          onClick: () => onAction(task.id, legacyAction),
        }
      : null);
  const part = action?.part ?? liveProjection?.primary_part;

  return (
    <article
      aria-labelledby={headingId}
      className="min-w-0 space-y-2 rounded-xl border border-border bg-surface p-3"
    >
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="font-mono text-xs text-muted-foreground">
            {task.code}
            {part && (
              <>
                {task.code && " · "}
                {part}
              </>
            )}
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
            disabled={action.disabled}
            onClick={action.onClick}
          >
            {action.label}
          </Button>
        )}
      </header>
      {liveProjection ? (
        <div className="space-y-2 text-xs text-muted-foreground">
          <ActionabilityFacts step={liveProjection} copy={copy} />
          {!!liveProjection.secondary_parts?.length && (
            <details className={disclosureClass}>
              <summary className={summaryClass}>{copy.details}</summary>
              <ul className="mt-2 space-y-2">
                {liveProjection.secondary_parts.map((step) => (
                  <li key={step.part}>
                    <span className="font-mono font-medium">{step.part}</span>
                    <ActionabilityFacts step={step} copy={copy} />
                  </li>
                ))}
              </ul>
            </details>
          )}
        </div>
      ) : (
        <ActionabilityDetails task={task} copy={copy} />
      )}
      <ActionabilityInspector
        projection={task.projection}
        liveProjection={liveProjection}
        copy={copy}
      />
    </article>
  );
}

import { useId } from "react";
import type { WaveEconomicsReport } from "@/api/desk/types";
import { Badge } from "@/components/ui/badge";
import { useLocale } from "@/lib/i18n";

const COPY = {
  en: {
    title: "Wave time economics",
    compute: "Agent compute time",
    wall: "Active wall time",
    parallelism: "Useful parallelism gain",
    rework: "Rework time",
    waste: "Waste ratio",
    pending: "Pending outcomes",
    unknownOutcome: "Unknown outcomes",
    verification: "Verification time",
    elapsed: "Elapsed",
    recorded: "Recorded consumption",
    waiting: "Pipeline waiting time",
    touchpoints: "Human decision gates",
    autonomy: "Autonomy leverage",
    policyCohort: "Policy cohort",
    mandatory: "Mandatory human",
    unresolved: "Unresolved",
    unknownEligibility: "Unknown eligibility",
    risk: { low: "Low risk", medium: "Medium risk", high: "High risk" },
    coverage: "Coverage",
    partial: "Partial",
    complete: "Complete",
    unknown: "Unavailable",
    runnerBounds: "Timed attempts",
    outcomes: "Known outcomes",
    sourceGaps: "Source gaps",
    gaps: {
      runner_wait_transitions: "Runner wait transitions",
      verifier_start_finish_transitions: "Check start and finish events",
      dependency_dispatch_readiness_verification_queue_integration_delivery_transitions:
        "Pipeline state transitions",
      gate_policy_and_lineage_for_unaudited_decisions:
        "Policy and lineage for unaudited gates",
      history_of_mutable_audit_rows: "Audit history",
    },
    agentSeconds: "agent-s",
    seconds: "s",
  },
  ru: {
    title: "Экономика времени волн",
    compute: "Время работы агентов",
    wall: "Активное время выполнения",
    parallelism: "Полезный параллелизм",
    rework: "Время доработок",
    waste: "Доля потерянного времени",
    pending: "Результат ожидается",
    unknownOutcome: "Результат неизвестен",
    verification: "Время проверок",
    elapsed: "По часам",
    recorded: "Сумма по проверкам",
    waiting: "Время ожидания в конвейере",
    touchpoints: "Гейты с решением человека",
    autonomy: "Доля автоматических решений",
    policyCohort: "Когорта политики",
    mandatory: "Требуют решения человека",
    unresolved: "Не решены",
    unknownEligibility: "Допуск неизвестен",
    risk: { low: "Низкий риск", medium: "Средний риск", high: "Высокий риск" },
    coverage: "Покрытие",
    partial: "Частичное",
    complete: "Полное",
    unknown: "Нет данных",
    runnerBounds: "Замеренные запуски",
    outcomes: "Известные исходы",
    sourceGaps: "Пробелы в источниках",
    gaps: {
      runner_wait_transitions: "Переходы агентов в ожидание",
      verifier_start_finish_transitions: "Начало и завершение проверок",
      dependency_dispatch_readiness_verification_queue_integration_delivery_transitions:
        "Переходы между этапами конвейера",
      gate_policy_and_lineage_for_unaudited_decisions:
        "Политика и происхождение решений вне аудита",
      history_of_mutable_audit_rows: "История аудита",
    },
    agentSeconds: "агент-с",
    seconds: "с",
  },
};

function isMeasured(value: number | null | undefined): value is number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0;
}

function countDecisionGates(
  touchpoints: WaveEconomicsReport["human_touchpoints"],
): number {
  return Object.values(touchpoints).reduce(
    (total, outcomes) =>
      total + Object.values(outcomes).reduce((sum, count) => sum + count, 0),
    0,
  );
}

function CoverageDetails({
  coverage,
  copy,
  numbers,
}: {
  coverage: WaveEconomicsReport["coverage"];
  copy: (typeof COPY)[keyof typeof COPY];
  numbers: Intl.NumberFormat;
}) {
  const sourceGaps = coverage.source_gaps ?? [];
  const knownGaps = Object.entries(copy.gaps).filter(([code]) =>
    sourceGaps.includes(code),
  );
  const gapCount = `${copy.sourceGaps} · ${numbers.format(sourceGaps.length)}`;
  return (
    <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs tabular-nums text-muted-foreground">
      <span>
        {copy.runnerBounds} ·{" "}
        {numbers.format(coverage.attempts_with_runner_bounds)}/
        {numbers.format(coverage.attempts)}
      </span>
      <span>
        {copy.outcomes} · {numbers.format(coverage.attempts_with_outcome)}/
        {numbers.format(coverage.attempts)}
      </span>
      {knownGaps.length === 0 ? (
        <span>{gapCount}</span>
      ) : (
        <details>
          <summary className="cursor-pointer">{gapCount}</summary>
          <ul className="mt-1 list-disc pl-4">
            {knownGaps.map(([code, label]) => (
              <li key={code}>{label}</li>
            ))}
          </ul>
        </details>
      )}
    </div>
  );
}

function AutonomyLeverage({
  cohorts,
  copy,
  numbers,
  share,
}: {
  cohorts: WaveEconomicsReport["autonomy_leverage"];
  copy: (typeof COPY)[keyof typeof COPY];
  numbers: Intl.NumberFormat;
  share: (value: number | null) => string;
}) {
  const items = cohorts ?? [];
  return (
    <div className="space-y-1 border-t border-border-subtle pt-2 text-xs">
      <h4 className="font-medium text-foreground">{copy.autonomy}</h4>
      {items.length === 0 ? (
        <p className="text-muted-foreground">{copy.unknown}</p>
      ) : (
        <ul className="space-y-1 text-muted-foreground">
          {items.map((cohort, index) => {
            const { gate_kind, risk_class } = cohort;
            const kind =
              gate_kind === "A2" || gate_kind === "A4" ? gate_kind : null;
            const risk =
              risk_class === "low" ||
              risk_class === "medium" ||
              risk_class === "high"
                ? copy.risk[risk_class]
                : null;
            const label = [
              kind,
              risk,
              `${copy.policyCohort} ${numbers.format(index + 1)}`,
            ]
              .filter(Boolean)
              .join(" · ");
            return (
              <li key={label}>
                {label} · {numbers.format(cohort.automated)}/
                {numbers.format(cohort.eligible_resolved)}
                {" · "}
                {share(cohort.share)}
                {" · "}
                {copy.mandatory} {numbers.format(cohort.mandatory_human)}
                {" · "}
                {copy.unresolved} {numbers.format(cohort.unresolved)}
                {" · "}
                {copy.unknownEligibility}{" "}
                {numbers.format(cohort.unknown_eligibility)}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

export function TodayShiftWaveEconomics({
  report,
}: {
  report?: WaveEconomicsReport | null;
}) {
  const [locale] = useLocale();
  const headingId = useId();
  if (!report) return null;

  const copy = COPY[locale as keyof typeof COPY] ?? COPY.en;
  const numbers = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const percentages = new Intl.NumberFormat(locale, {
    style: "percent",
    maximumFractionDigits: 1,
  });
  const measure = (value: number | null | undefined, unit: string) =>
    isMeasured(value) ? `${numbers.format(value)} ${unit}` : copy.unknown;
  const share = (value: number | null) =>
    isMeasured(value) ? percentages.format(value) : copy.unknown;
  const { coverage, verification_time, pipeline_waiting_time } = report;
  const coverageState =
    coverage.state === "partial"
      ? copy.partial
      : coverage.state === "complete"
        ? copy.complete
        : copy.unknown;
  const metrics = [
    {
      label: copy.compute,
      value: measure(report.agent_compute_time, copy.agentSeconds),
    },
    { label: copy.wall, value: measure(report.active_wall_time, copy.seconds) },
    {
      label: copy.parallelism,
      value: measure(report.useful_parallelism_gain, "×"),
    },
    {
      label: copy.rework,
      value: measure(report.rework_time, copy.agentSeconds),
    },
    { label: copy.waste, value: share(report.waste_ratio) },
    {
      label: copy.verification,
      value: `${copy.elapsed} · ${measure(verification_time.elapsed_seconds, copy.seconds)}`,
      detail: `${copy.recorded} · ${measure(verification_time.recorded_seconds, copy.seconds)}`,
    },
    {
      label: copy.waiting,
      value: measure(pipeline_waiting_time.union_seconds, copy.seconds),
    },
    {
      label: copy.touchpoints,
      value: numbers.format(countDecisionGates(report.human_touchpoints)),
    },
  ];
  const unclassified = [
    { label: copy.pending, seconds: report.pending_agent_time },
    { label: copy.unknownOutcome, seconds: report.unknown_outcome_agent_time },
  ].filter(({ seconds }) => seconds > 0);

  return (
    <section
      aria-labelledby={headingId}
      data-today-wave-economics="true"
      className="space-y-3 rounded-2xl border border-border-subtle bg-surface/90 p-4"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3
          id={headingId}
          className="text-[13.5px] font-semibold tracking-tight text-foreground"
        >
          {copy.title}
        </h3>
        <Badge variant={coverage.state === "partial" ? "warning" : "neutral"}>
          {copy.coverage} · {coverageState}
        </Badge>
      </div>
      <dl className="grid grid-cols-2 gap-3 text-xs md:grid-cols-4">
        {metrics.map(({ label, value, detail }) => (
          <div key={label}>
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="mt-1 font-medium tabular-nums text-foreground">
              {value}
            </dd>
            {detail && <dd className="text-muted-foreground">{detail}</dd>}
          </div>
        ))}
      </dl>
      {unclassified.length > 0 && (
        <p className="text-xs text-muted-foreground">
          {unclassified
            .map(
              ({ label, seconds }) =>
                `${label} · ${measure(seconds, copy.agentSeconds)}`,
            )
            .join(" / ")}
        </p>
      )}
      <AutonomyLeverage
        cohorts={report.autonomy_leverage}
        copy={copy}
        numbers={numbers}
        share={share}
      />
      <CoverageDetails coverage={coverage} copy={copy} numbers={numbers} />
    </section>
  );
}

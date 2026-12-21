import { PauseCircle, ShieldCheck } from "lucide-react";
import type { ActivityTimelineOversight } from "@/api/generated/model/activityTimelineOversight";
import { Badge } from "@/components/ui/badge";
import { useT } from "@/lib/i18n";

export interface TodayShiftOversightProps {
  oversight?: ActivityTimelineOversight | null;
}

type RiskTone = "low" | "elevated" | "high";

function normalizeRisk(raw: string): RiskTone {
  if (raw === "high") return "high";
  if (raw === "elevated") return "elevated";
  return "low";
}

function riskBadgeVariant(risk: RiskTone): "success" | "warning" | "danger" {
  if (risk === "high") return "danger";
  if (risk === "elevated") return "warning";
  return "success";
}

function riskTextClass(risk: RiskTone): string {
  if (risk === "high") return "text-danger-fg";
  if (risk === "elevated") return "text-warning-fg";
  return "text-success-fg";
}

function formatReviewSeconds(seconds: number, tr: ReturnType<typeof useT>): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "--";
  const rounded = Math.round(seconds);
  if (rounded < 60) {
    return tr("today.shift.durationS", { seconds: rounded });
  }
  const minutes = Math.floor(rounded / 60);
  const rem = rounded % 60;
  return tr("today.shift.durationMs", { minutes, seconds: rem });
}

function formatInterventionRate(rate: number): string {
  if (!Number.isFinite(rate) || rate <= 0) return "0%";
  const pct = Math.min(100, Math.max(0, Math.round(rate * 100)));
  return `${pct}%`;
}

function OversightMetricTile(props: {
  label: string;
  value: string;
  sub: string;
  valueClassName?: string;
}) {
  const { label, value, sub, valueClassName } = props;
  return (
    <div className="rounded-xl border border-border-subtle bg-surface-subtle/60 px-3 py-2">
      <div className="text-[11px] font-medium text-muted-foreground">{label}</div>
      <div
        className={`mt-1 text-[16px] font-semibold tracking-tight ${valueClassName ?? "font-mono text-foreground"}`}
      >
        {value}
      </div>
      <div className="mt-0.5 truncate text-[10.5px] text-muted-foreground">{sub}</div>
    </div>
  );
}

export function TodayShiftOversight({ oversight }: TodayShiftOversightProps) {
  const tr = useT();
  if (!oversight) return null;

  if (oversight.decisions_total <= 0) {
    return (
      <section
        data-today-oversight-card="true"
        data-oversight-empty="true"
        className="flex flex-wrap items-center justify-between gap-2 rounded-2xl border border-border-subtle bg-surface/90 px-4 py-3"
      >
        <div className="flex items-center gap-2">
          <ShieldCheck className="size-4 text-muted-foreground" />
          <h3 className="text-[13px] font-semibold tracking-tight text-foreground">
            {tr("today.shift.oversightTitle")}
          </h3>
        </div>
        <p className="text-[12px] text-muted-foreground">{tr("today.shift.oversightEmpty")}</p>
      </section>
    );
  }

  const risk = normalizeRisk(oversight.rubber_stamp_risk);
  const riskLabel =
    risk === "high"
      ? tr("today.shift.oversightRiskHigh")
      : risk === "elevated"
        ? tr("today.shift.oversightRiskElevated")
        : tr("today.shift.oversightRiskLow");
  const summary = tr("today.shift.oversightDecisionsSummary", {
    total: oversight.decisions_total,
    approved: oversight.approved_count,
    interventions: oversight.interventions_count,
  });

  return (
    <section
      data-today-oversight-card="true"
      data-oversight-risk={risk}
      className="rounded-2xl border border-border-subtle bg-surface/90 p-4"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <ShieldCheck className="size-4 text-muted-foreground" />
          <h3 className="text-[13.5px] font-semibold tracking-tight text-foreground">
            {tr("today.shift.oversightTitle")}
          </h3>
          <span className="font-mono text-[11px] text-muted-foreground">{summary}</span>
        </div>
        <Badge variant={riskBadgeVariant(risk)} dot className="text-[11px]">
          {riskLabel}
        </Badge>
      </div>

      <div className="mt-3 grid grid-cols-2 gap-2.5 sm:grid-cols-4">
        <OversightMetricTile
          label={tr("today.shift.oversightPaceLabel")}
          value={formatReviewSeconds(oversight.median_review_sec, tr)}
          sub={tr("today.shift.oversightPaceSub")}
        />
        <OversightMetricTile
          label={tr("today.shift.oversightInterventionLabel")}
          value={formatInterventionRate(oversight.intervention_rate)}
          sub={tr("today.shift.oversightInterventionSub", {
            interventions: oversight.interventions_count,
            total: oversight.decisions_total,
          })}
        />
        <OversightMetricTile
          label={tr("today.shift.oversightStreakLabel")}
          value={`${oversight.fast_streak_max}`}
          sub={tr("today.shift.oversightStreakSub")}
        />
        <OversightMetricTile
          label={tr("today.shift.oversightRiskLabel")}
          value={riskLabel}
          sub={summary}
          valueClassName={riskTextClass(risk)}
        />
      </div>

      {oversight.cooldown_recommended && (
        <div
          data-oversight-cooldown="true"
          className="mt-3 flex items-start gap-2.5 rounded-xl border border-warning-border bg-warning-bg px-3 py-2 text-[11.5px] text-warning-fg"
        >
          <PauseCircle className="mt-0.5 size-4 shrink-0" />
          <div className="min-w-0">
            <div className="font-semibold">{tr("today.shift.oversightCooldownTitle")}</div>
            <p className="mt-0.5 opacity-90">{tr("today.shift.oversightCooldownDesc")}</p>
          </div>
        </div>
      )}
    </section>
  );
}

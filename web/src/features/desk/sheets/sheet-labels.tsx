import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { type StreamEntity } from "@/lib/stream-items";

export interface EntityResultRisk {
  tier?: string;
  label?: string;
  sourceLines?: number;
  generatedLines?: number;
  unknownLines?: number;
  reason?: string;
  policyProfile?: string;
  policyLevel?: string;
  matchedRules?: string[];
}

export function runnerStatusMeta(status?: string | null): {
  label: string;
  pillClass: string;
  dotClass: string;
} {
  const s = (status || "").trim().toLowerCase();
  switch (s) {
    case "running":
      return {
        label: "Выполняется",
        pillClass: "border-warning-border/80 bg-warning-bg/65 text-warning-fg",
        dotClass: "bg-warning-fg animate-pulse",
      };
    case "exited":
      return {
        label: "Завершён",
        pillClass: "border-success-border/75 bg-success-bg/60 text-success-fg",
        dotClass: "bg-success-fg",
      };
    case "stopped":
      return {
        label: "Остановлен",
        pillClass: "border-border-subtle bg-surface-subtle/80 text-muted-foreground",
        dotClass: "bg-muted-foreground",
      };
    case "failed":
      return {
        label: "Ошибка",
        pillClass: "border-danger-border/80 bg-danger-bg/70 text-danger-fg",
        dotClass: "bg-danger-fg",
      };
    default:
      return {
        label: status || "Неизвестно",
        pillClass: "border-border-subtle bg-surface-subtle/80 text-muted-foreground",
        dotClass: "bg-muted-foreground",
      };
  }
}

export function PolicyProfileBadge({
  profile,
  level,
  tier,
  matchedRules,
}: {
  profile?: string | null;
  level?: string | null;
  tier?: string | null;
  matchedRules?: string[] | null;
}) {
  const p = (profile || "standard").trim().toLowerCase();
  const lvl = (level || "").trim().toUpperCase();
  const t = (tier || "").trim().toLowerCase();
  const isFailClosed = p === "fail-closed";
  const isStrict = p === "strict" || t === "high" || lvl === "L3" || lvl === "L4";

  const pillTone = isFailClosed
    ? "border-danger-border/80 bg-danger-bg/65 text-danger-fg"
    : "border-border-subtle bg-surface/85 text-foreground-secondary";
  const dotTone = isFailClosed
    ? "bg-danger-fg"
    : isStrict
      ? "bg-warning-fg"
      : "bg-muted-foreground/60";

  const label = lvl ? `Профиль: ${p} · ${lvl}` : `Профиль: ${p}`;
  const tooltipParts = [
    `Профиль риска .vernier/policy.yaml: ${p}`,
    lvl ? `уровень эскалации: ${lvl}` : "",
    matchedRules && matchedRules.length > 0 ? `правила: ${matchedRules.join(", ")}` : "",
  ].filter(Boolean);

  const badge = (
    <span
      data-policy-profile={p}
      data-policy-level={lvl || undefined}
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2 py-0.5 font-mono text-[10.5px] font-medium leading-4",
        pillTone,
      )}
    >
      <span className={cn("size-1.5 shrink-0 rounded-full", dotTone)} aria-hidden="true" />
      <span className="truncate max-w-[160px]">{label}</span>
    </span>
  );

  return <Tooltip content={tooltipParts.join(" · ")}>{badge}</Tooltip>;
}

interface OobDriftEdgeItem {
  from?: string;
  to?: string;
  reason?: string;
  samples?: string[];
}

interface OobDriftStaleClaim {
  id?: string;
  statement?: string;
  claim_state?: string;
}

interface OobDriftOverlapItem {
  task_key?: string;
  task_id?: string;
  overlapping_paths?: string[];
}

export interface OobDriftCheckResult {
  id: number;
  commit_sha: string;
  reflexion_ok?: boolean | null;
  divergences?: Array<OobDriftEdgeItem | string>;
  absences?: Array<OobDriftEdgeItem | string>;
  affected_c4?: string[];
  affected_specs?: string[];
  affected_adrs?: string[];
  stale_claims?: Array<OobDriftStaleClaim | string>;
  active_task_overlaps?: OobDriftOverlapItem[];
}

export type ExtendedStreamEntity = StreamEntity & {
  senderKind?: string;
  suggestedTaskId?: string | null;
  auditFindings?: string[] | null;
  quarantined?: boolean;
  supersededBy?: string | null;
  resultRisk?: EntityResultRisk | null;
};

export function humanPartStateLabel(state?: string | null): string {
  const s = (state || "").trim().toLowerCase();
  if (!s) return "открыт";
  switch (s) {
    case "accepted":
    case "approved":
    case "approve":
      return "принят";
    case "open":
      return "открыт";
    case "in_progress":
    case "running":
    case "active":
      return "в работе";
    case "review":
    case "review_pending":
    case "pending":
      return "на проверке";
    case "stale":
    case "stale_input":
      return "устарел";
    case "blocked":
      return "заблокирован";
    case "returned":
    case "changes_requested":
      return "на доработке";
    default:
      return state || "открыт";
  }
}

export function humanDecisionLabel(decision?: string | null): string {
  const d = (decision || "").trim().toLowerCase();
  if (!d) return "ожидает";
  if (d === "approve" || d === "approved") return "утверждено";
  if (d === "return" || d === "returned") return "на доработке";
  if (d === "rejected" || d === "reject") return "отклонено";
  return decision || "ожидает";
}

export function humanDocStatusMeta(status?: string | null): {
  label: string;
  tooltip: string;
  variant: "success" | "warning" | "neutral";
} {
  const raw = (status || "").trim();
  const s = raw.toLowerCase();
  if (s === "accepted" || s === "принято") {
    return {
      label: "Принято",
      tooltip: "Решение принято и действует для всех связанных компонентов и задач",
      variant: "success",
    };
  }
  if (s === "proposed" || s === "draft" || s === "предложено") {
    return {
      label: "Предложено",
      tooltip: "Черновик решения на обсуждении — ещё не зафиксировано как стандарт",
      variant: "warning",
    };
  }
  if (s === "superseded" || s === "заменено") {
    return {
      label: "Заменено",
      tooltip: "Решение заменено более новым ADR и сохраняется для истории",
      variant: "neutral",
    };
  }
  if (s === "deprecated" || s === "устарело") {
    return {
      label: "Устарело",
      tooltip: "Решение устарело и больше не рекомендуется к применению",
      variant: "neutral",
    };
  }
  if (s.includes("верифицир") || s.includes("актуал") || s.startsWith("live")) {
    return {
      label: raw || "Актуально",
      tooltip: "Актуальный документ базы знаний проекта",
      variant: "success",
    };
  }
  return {
    label: raw || "Принято",
    tooltip: "Статус документа в базе знаний проекта",
    variant: "neutral",
  };
}

export function claimStateMeta(state?: string | null): {
  label: string;
  pillClass: string;
  rank: number;
} {
  const s = (state || "").trim().toLowerCase();
  if (s === "contradicted") {
    return {
      label: "≠ противоречие",
      pillClass: "border-danger-border/80 bg-danger-bg/70 text-danger-fg",
      rank: 0,
    };
  }
  if (s === "stale_input" || s === "stale") {
    return {
      label: "⟳ устарело",
      pillClass: "border-warning-border/80 bg-warning-bg/65 text-warning-fg",
      rank: 1,
    };
  }
  if (s === "verified") {
    return {
      label: "✓ подтверждено",
      pillClass: "border-success-border/75 bg-success-bg/60 text-success-fg",
      rank: 3,
    };
  }
  return {
    label: "? не проверено",
    pillClass: "border-border-subtle bg-surface-subtle/80 text-muted-foreground",
    rank: 2,
  };
}

export function RiskEvidenceChip({ entity }: { entity: StreamEntity }) {
  if (entity.kind === "group") return null;
  const ext = entity as ExtendedStreamEntity;
  const riskTier = (ext.resultRisk?.tier || entity.risk || "low").toLowerCase();
  const rawRiskLabel =
    ext.resultRisk?.label ||
    (riskTier === "high"
      ? "Высокий"
      : riskTier === "medium"
        ? "Средний"
        : "Низкий");
  const riskLabel = rawRiskLabel.replace(/\s+риск$/i, "");
  const failedGuard = entity.parts.some((p) => p.testGuardPassed === false);
  const passedGuard = !failedGuard && entity.parts.some((p) => p.testGuardPassed === true);

  const tooltipLines: string[] = [];
  const reason = ext.resultRisk?.reason || entity.riskReason;
  if (reason) tooltipLines.push(reason);
  if (ext.resultRisk) {
    const parts: string[] = [];
    if (typeof ext.resultRisk.sourceLines === "number") {
      parts.push(`код: ${ext.resultRisk.sourceLines} стр.`);
    }
    if (typeof ext.resultRisk.generatedLines === "number" && ext.resultRisk.generatedLines > 0) {
      parts.push(`ген.: ${ext.resultRisk.generatedLines} стр.`);
    }
    if (typeof ext.resultRisk.unknownLines === "number" && ext.resultRisk.unknownLines > 0) {
      parts.push(`прочее: ${ext.resultRisk.unknownLines} стр.`);
    }
    if (parts.length > 0) tooltipLines.push(parts.join(" · "));
  }
  if (ext.resultRisk?.policyProfile || ext.resultRisk?.policyLevel) {
    const profileLabel = [ext.resultRisk.policyProfile, ext.resultRisk.policyLevel].filter(Boolean).join(" · ");
    tooltipLines.push(`политика: ${profileLabel}`);
  }
  if (failedGuard) tooltipLines.push("test-guard: есть непрошедшие проверки");
  else if (passedGuard) tooltipLines.push("test-guard: проверки пройдены");

  const isSettled =
    !failedGuard &&
    (Boolean(entity.closedStatus) ||
      entity.state === "merged" ||
      entity.state === "evidence_complete");

  const chipTone = isSettled
    ? "border-border-subtle bg-surface-subtle/60 text-foreground-secondary"
    : failedGuard || riskTier === "high"
      ? "border-danger-border/80 bg-danger-bg/65 text-danger-fg"
      : riskTier === "medium"
        ? "border-warning-border/80 bg-warning-bg/55 text-warning-fg"
        : "border-border-subtle bg-surface-subtle/75 text-muted-foreground";

  const dotTone =
    failedGuard || riskTier === "high"
      ? "bg-danger-fg"
      : riskTier === "medium"
        ? "bg-warning-fg"
        : "bg-success-fg";

  const chip = (
    <span
      data-risk-chip={riskTier}
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2 py-0.5 text-[10.5px] font-medium leading-4",
        chipTone,
      )}
    >
      <span className={cn("size-1.5 rounded-full shrink-0", dotTone)} aria-hidden="true" />
      <span className="truncate max-w-[110px]">{riskLabel}</span>
      {failedGuard && (
        <span className="font-mono text-[10px] font-semibold">· guard ✕</span>
      )}
      {passedGuard && (
        <span className="hidden sm:inline font-mono text-[10px] text-success-fg">· ✓</span>
      )}
    </span>
  );

  if (tooltipLines.length === 0) return chip;
  return <Tooltip content={tooltipLines.join(" — ")}>{chip}</Tooltip>;
}

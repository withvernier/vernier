import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { getLocale, type Locale, type MessageKey, t as tr, useT } from "@/lib/i18n";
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

const STATUS_TONES = {
  warning: {
    pillClass: "border-warning-border/80 bg-warning-bg/65 text-warning-fg",
    dotClass: "bg-warning-fg",
  },
  success: {
    pillClass: "border-success-border/75 bg-success-bg/60 text-success-fg",
    dotClass: "bg-success-fg",
  },
  neutral: {
    pillClass: "border-border-subtle bg-surface-subtle/80 text-muted-foreground",
    dotClass: "bg-muted-foreground",
  },
  danger: {
    pillClass: "border-danger-border/80 bg-danger-bg/70 text-danger-fg",
    dotClass: "bg-danger-fg",
  },
};

type StatusTone = keyof typeof STATUS_TONES;

const RUNNER_STATUSES = new Map<string, { label: MessageKey; tone: StatusTone }>([
  ["running", { label: "sheet.runnerRunning", tone: "warning" }],
  ["exited", { label: "sheet.runnerExited", tone: "success" }],
  ["stopped", { label: "sheet.runnerStopped", tone: "neutral" }],
  ["failed", { label: "sheet.runnerFailed", tone: "danger" }],
]);

function normalizeStatus(status?: string | null) {
  return (status || "").trim().toLowerCase();
}

export function runnerStatusMeta(status?: string | null) {
  const meta = RUNNER_STATUSES.get(normalizeStatus(status));
  const { pillClass, dotClass } = STATUS_TONES[meta?.tone ?? "neutral"];
  return {
    label: meta ? tr(meta.label) : status || tr("common.unknown"),
    pillClass,
    dotClass: meta?.tone === "warning" ? `${dotClass} animate-pulse` : dotClass,
  };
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

  const translate = useT();
  const label = lvl
    ? translate("sheet.policyProfileWithLevel", { profile: p, level: lvl })
    : translate("sheet.policyProfileLabel", { profile: p });
  const tooltipParts = [
    translate("sheet.policyProfileTooltip", { profile: p }),
    lvl ? translate("sheet.policyEscalationTooltip", { level: lvl }) : "",
    matchedRules && matchedRules.length > 0
      ? translate("sheet.policyRulesTooltip", { rules: matchedRules.join(", ") })
      : "",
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
  samples?: string[] | null;
}

interface OobDriftStaleClaim {
  id?: string;
  statement?: string;
  claim_state?: string;
}

interface OobDriftOverlapItem {
  task_key?: string;
  task_id?: string;
  overlapping_paths?: string[] | null;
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

const resubmitLabels: Record<Locale, string> = {
  en: "resubmission required",
  ru: "требуется повторная сдача",
  "zh-CN": "需要重新提交",
  ja: "再提出が必要",
  de: "Erneute Einreichung erforderlich",
  es: "se requiere volver a enviar",
  fr: "nouvelle soumission requise",
  ko: "재제출 필요",
  "pt-BR": "reenvio necessário",
};

export function humanPartStateLabel(state?: string | null): string {
  const s = normalizeStatus(state);
  if (!s) return tr("sheet.partWaiting");
  switch (s) {
    case "accepted":
    case "approved":
    case "approve":
      return tr("sheet.partAccepted");
    case "missing":
    case "pending_start":
    case "queued":
    case "todo":
    case "waiting":
      return tr("sheet.partWaiting");
    case "open":
      return tr("sheet.partOpen");
    case "in_progress":
    case "running":
    case "active":
      return tr("sheet.partInProgress");
    case "review":
    case "review_pending":
    case "pending":
      return tr("sheet.partInReview");
    case "stale":
    case "stale_input":
      return tr("sheet.partStale");
    case "blocked":
      return tr("sheet.partBlocked");
    case "returned":
    case "changes_requested":
      return tr("sheet.partReturned");
    case "resubmit":
      return resubmitLabels[getLocale()];
    default:
      return tr("sheet.partWaiting");
  }
}

export function humanDecisionLabel(decision?: string | null): string {
  const d = normalizeStatus(decision);
  if (!d) return tr("sheet.decisionWaiting");
  if (d === "approve" || d === "approved") return tr("sheet.decisionApproved");
  if (d === "return" || d === "returned") return tr("sheet.decisionReturned");
  if (d === "rejected" || d === "reject") return tr("sheet.decisionRejected");
  return decision || tr("sheet.decisionWaiting");
}

const DOC_STATUS_ACCEPTED: ReadonlySet<string> = new Set([
  "accepted",
  "amended",
  "принято",
  "принят",
  "принята",
  "приняты",
  "утверждено",
  "утвержден",
  "утверждён",
  "действует",
  "изменено",
]);

const DOC_STATUS_PROPOSED: ReadonlySet<string> = new Set([
  "proposed",
  "draft",
  "предложено",
  "предложен",
  "предложена",
  "черновик",
  "на рассмотрении",
]);

const DOC_STATUS_SUPERSEDED: ReadonlySet<string> = new Set([
  "superseded",
  "заменено",
  "заменен",
  "заменён",
]);

const DOC_STATUS_DEPRECATED: ReadonlySet<string> = new Set([
  "deprecated",
  "устарело",
  "устаревшее",
  "устаревший",
]);

const DOC_STATUS_CURRENT: ReadonlySet<string> = new Set([
  "verified",
  "верифицировано",
  "верифицирован",
  "верифицирована",
  "верифицирован (live)",
  "current",
  "актуально",
  "актуален",
  "актуальна",
  "live",
  "active",
]);

const DOC_STATUS_INACTIVE: ReadonlySet<string> = new Set([
  "неактуально",
  "не актуально",
  "не верифицировано",
  "не верифицирован",
  "не верифицирована",
  "unverified",
  "outdated",
  "stale",
  "archived",
  "rejected",
  "отклонено",
  "отклонен",
  "отклонён",
]);

const LIVE_BRANCH_PREFIX = "live · ";

function isLiveBranchStatus(normalized: string): boolean {
  return (
    normalized.startsWith(LIVE_BRANCH_PREFIX) &&
    normalized.length > LIVE_BRANCH_PREFIX.length
  );
}

export function humanDocStatusMeta(status?: string | null): {
  label: string;
  tooltip: string;
  variant: "success" | "warning" | "neutral";
} {
  const raw = (status || "").trim();
  const s = raw.toLowerCase().replace(/\s+/g, " ");
  if (DOC_STATUS_ACCEPTED.has(s)) {
    return {
      label: tr("sheet.docAccepted"),
      tooltip: tr("sheet.docAcceptedTooltip"),
      variant: "success",
    };
  }
  if (DOC_STATUS_PROPOSED.has(s)) {
    return {
      label: tr("sheet.docProposed"),
      tooltip: tr("sheet.docProposedTooltip"),
      variant: "warning",
    };
  }
  if (DOC_STATUS_SUPERSEDED.has(s)) {
    return {
      label: tr("sheet.docSuperseded"),
      tooltip: tr("sheet.docSupersededTooltip"),
      variant: "neutral",
    };
  }
  if (DOC_STATUS_DEPRECATED.has(s)) {
    return {
      label: tr("sheet.docDeprecated"),
      tooltip: tr("sheet.docDeprecatedTooltip"),
      variant: "neutral",
    };
  }
  if (DOC_STATUS_INACTIVE.has(s)) {
    return {
      label: raw,
      tooltip: tr("sheet.docStatusTooltip"),
      variant: "neutral",
    };
  }
  if (DOC_STATUS_CURRENT.has(s) || isLiveBranchStatus(s)) {
    return {
      label: raw || tr("sheet.docCurrent"),
      tooltip: tr("sheet.docCurrentTooltip"),
      variant: "success",
    };
  }
  return {
    label: raw || tr("sheet.docAccepted"),
    tooltip: tr("sheet.docStatusTooltip"),
    variant: "neutral",
  };
}

const UNVERIFIED_CLAIM = { label: "sheet.claimUnverified", tone: "neutral", rank: 2 } as const;

const CLAIM_STATES = new Map<string, { label: MessageKey; tone: StatusTone; rank: number }>([
  ["contradicted", { label: "sheet.claimContradicted", tone: "danger", rank: 0 }],
  ["stale", { label: "sheet.claimStale", tone: "warning", rank: 1 }],
  ["verified", { label: "sheet.claimVerified", tone: "success", rank: 3 }],
]);

export function claimStateMeta(state?: string | null) {
  const normalized = normalizeStatus(state);
  const { label, tone, rank } =
    CLAIM_STATES.get(normalized === "stale_input" ? "stale" : normalized) ?? UNVERIFIED_CLAIM;
  return { label: tr(label), pillClass: STATUS_TONES[tone].pillClass, rank };
}

export function RiskEvidenceChip({ entity }: { entity: StreamEntity }) {
  const translate = useT();
  if (entity.kind === "group") return null;
  const ext = entity as ExtendedStreamEntity;
  const riskTier = (ext.resultRisk?.tier || entity.risk || "low").toLowerCase();
  const rawRiskLabel =
    ext.resultRisk?.label ||
    (riskTier === "high"
      ? translate("risk.high.short")
      : riskTier === "medium"
        ? translate("risk.medium.short")
        : translate("risk.low.short"));
  const riskLabel = rawRiskLabel.replace(/\s+(риск|risk)$/i, "");
  const failedGuard = entity.parts.some((p) => p.testGuardPassed === false);
  const passedGuard = !failedGuard && entity.parts.some((p) => p.testGuardPassed === true);

  const tooltipLines: string[] = [];
  const reason = ext.resultRisk?.reason || entity.riskReason;
  if (reason) tooltipLines.push(reason);
  if (ext.resultRisk) {
    const parts: string[] = [];
    if (typeof ext.resultRisk.sourceLines === "number") {
      parts.push(translate("sheet.riskCodeLines", { count: ext.resultRisk.sourceLines }));
    }
    if (typeof ext.resultRisk.generatedLines === "number" && ext.resultRisk.generatedLines > 0) {
      parts.push(translate("sheet.riskGenLines", { count: ext.resultRisk.generatedLines }));
    }
    if (typeof ext.resultRisk.unknownLines === "number" && ext.resultRisk.unknownLines > 0) {
      parts.push(translate("sheet.riskOtherLines", { count: ext.resultRisk.unknownLines }));
    }
    if (parts.length > 0) tooltipLines.push(parts.join(" · "));
  }
  if (ext.resultRisk?.policyProfile || ext.resultRisk?.policyLevel) {
    const profileLabel = [ext.resultRisk.policyProfile, ext.resultRisk.policyLevel].filter(Boolean).join(" · ");
    tooltipLines.push(translate("sheet.riskPolicy", { label: profileLabel }));
  }
  if (failedGuard) tooltipLines.push(translate("sheet.guardFailed"));
  else if (passedGuard) tooltipLines.push(translate("sheet.guardPassed"));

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

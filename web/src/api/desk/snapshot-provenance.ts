import type {
  DeskOobCommit,
  DeskOobOverlap,
  DeskSessionMode,
  MockInboxItem,
  RiskLevel,
} from "@/data/mock-desk-types";
import { RISK_COLOR } from "@/lib/color-coding";
import { formatShortDate, getLocale, INTL_LOCALE_BY_CODE, t } from "@/lib/i18n";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import type {
  DeskResultRisk,
  RawLetter,
  RawOobCommit,
  RawOobOverlap,
  RawProvenance,
  RawResultRisk,
} from "./types";

// A snapshot can format thousands of historical letters and reviews.
const durationFormatters = new Map<string, Intl.NumberFormat>();

function formatDuration(value: number, unit: "minute" | "hour"): string {
  const locale = INTL_LOCALE_BY_CODE[getLocale()];
  const key = `${locale}:${unit}`;
  let formatter = durationFormatters.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(locale, {
      style: "unit",
      unit,
      unitDisplay: "narrow",
    });
    durationFormatters.set(key, formatter);
  }
  return formatter.format(value);
}

export function formatShortTime(iso?: string): string {
  if (!iso) return t("snapshot.timeLive");
  const d = new Date(iso);
  if (Number.isNaN(d.getTime()))
    return iso.slice(11, 16) || t("snapshot.timeLive");
  const diffMs = Date.now() - d.getTime();
  if (diffMs < 0) return formatShortDate(d);
  const diffMin = Math.floor(diffMs / 60_000);
  if (diffMin < 1) return t("snapshot.timeNow");
  if (diffMin < 60) return formatDuration(diffMin, "minute");
  if (diffMin < 1440) return formatDuration(Math.floor(diffMin / 60), "hour");
  return formatShortDate(d);
}

export function shortCommitRef(ref?: string | null): string | undefined {
  if (!ref) return undefined;
  const clean = ref.replace(/^sha256:/i, "").trim();
  return clean ? clean.slice(0, 8) : undefined;
}

const INTERNAL_PROVENANCE_CHANNELS = new Set(["local", "system"]);

function normalizeAuditFindings(
  raw?: RawProvenance["audit_findings"],
): string[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined;
  const out: string[] = [];
  for (const item of raw) {
    if (typeof item === "string") {
      const trimmed = item.trim();
      if (trimmed) out.push(trimmed);
    } else if (item && typeof item === "object") {
      const parts = [
        item.rule_id?.trim(),
        item.description?.trim() || item.message?.trim(),
      ].filter(Boolean);
      const label = parts.join(": ");
      if (label) out.push(label);
    }
  }
  return out.length > 0 ? Array.from(new Set(out)) : undefined;
}

function normalizeSessionMode(
  raw?: string | null,
): DeskSessionMode | undefined {
  const mode = (raw ?? "").trim().toLowerCase();
  if (
    mode === "standard" ||
    mode === "pair" ||
    mode === "wave_worker" ||
    mode === "quarantine_spoke"
  ) {
    return mode;
  }
  return undefined;
}

export function resolveSessionMode(
  runs: Array<{ session_mode?: string | null }>,
): DeskSessionMode | undefined {
  let fallback: DeskSessionMode | undefined;
  for (const r of runs) {
    const m = normalizeSessionMode(r.session_mode);
    if (!m) continue;
    if (m === "pair" || m === "wave_worker" || m === "quarantine_spoke") {
      return m;
    }
    fallback = m;
  }
  return fallback;
}

export function mapRawOobCommit(raw: RawOobCommit): DeskOobCommit {
  const overlaps: DeskOobOverlap[] = Array.isArray(raw.active_task_overlaps)
    ? raw.active_task_overlaps
        .filter((o): o is RawOobOverlap =>
          Boolean(o && (o.task_key || o.task_id)),
        )
        .map((o) => ({
          taskKey: (o.task_key ?? "").trim(),
          taskId: o.task_id?.trim() || undefined,
          overlappingPaths: Array.isArray(o.overlapping_paths)
            ? o.overlapping_paths.filter(
                (p): p is string =>
                  typeof p === "string" && p.trim().length > 0,
              )
            : [],
        }))
    : [];
  const toStrList = (arr?: string[] | null): string[] =>
    Array.isArray(arr)
      ? arr.filter(
          (s): s is string => typeof s === "string" && s.trim().length > 0,
        )
      : [];

  return {
    id: raw.id,
    repo: (raw.repo ?? "").trim(),
    branch: (raw.branch ?? "").trim() || "main",
    commitSha: (raw.commit_sha ?? "").trim(),
    parentSha: raw.parent_sha?.trim() || undefined,
    author: (raw.author ?? "").trim() || "git",
    committedAt: raw.committed_at ?? "",
    subject: (raw.subject ?? "").trim(),
    files: toStrList(raw.files),
    affectedC4: toStrList(raw.affected_c4),
    affectedSpecs: toStrList(raw.affected_specs),
    affectedAdrs: toStrList(raw.affected_adrs),
    activeTaskOverlaps: overlaps,
    reflexionOk:
      typeof raw.reflexion_ok === "boolean"
        ? raw.reflexion_ok
        : (raw.reflexion_ok ?? null),
    letterId: typeof raw.letter_id === "number" ? raw.letter_id : undefined,
    status: (raw.status ?? "").trim() || "unreviewed",
    linkedTaskId: raw.linked_task_id?.trim() || undefined,
    detectedAt: raw.detected_at ?? "",
  };
}

export function buildOobDiscrepancy(
  oob: DeskOobCommit,
): MockInboxItem["discrepancy"] | undefined {
  const st = (oob.status ?? "").trim().toLowerCase();
  if (st === "dismissed") return undefined;
  const hasOverlaps =
    st === "linked" || st === "task_created"
      ? false
      : oob.activeTaskOverlaps.length > 0;
  const hasDrift = oob.reflexionOk === false;
  if (!hasOverlaps && !hasDrift) return undefined;

  const overlapLabels = hasOverlaps
    ? oob.activeTaskOverlaps
        .map((o) => o.taskKey || o.taskId || "")
        .filter(Boolean)
    : [];
  const summary =
    hasOverlaps && hasDrift
      ? `Прямой коммит пересекается с ${overlapLabels.join(", ")} и нарушает границы C4`
      : hasOverlaps
        ? `Пересечение по файлам с активными задачами: ${overlapLabels.join(", ")}`
        : "Прямой коммит мимо harness нарушает связи C4 (reflexion)";

  const firstOverlap = hasOverlaps ? oob.activeTaskOverlaps[0] : undefined;
  if (firstOverlap && (firstOverlap.taskKey || firstOverlap.taskId)) {
    const targetCode = firstOverlap.taskKey || firstOverlap.taskId!;
    return {
      summary,
      codeRef: oob.commitSha ? oob.commitSha.slice(0, 7) : undefined,
      targetKind: "entity",
      targetId: targetCode,
      targetLabel: `Открыть ${targetCode} →`,
    };
  }
  return {
    summary,
    codeRef: oob.commitSha ? oob.commitSha.slice(0, 7) : undefined,
    targetKind: "doc",
    targetId: oob.affectedC4[0] || "C4",
    targetLabel: "Открыть архитектуру →",
  };
}

function formatChannelLabel(
  channel?: string | null,
  origin?: "internal" | "external_human" | "external_ai",
  imported?: boolean,
  branch?: string | null,
): string | undefined {
  const ch = (channel ?? "").trim().toLowerCase();
  const gitBranch = (branch ?? "").trim() || "main";
  const base =
    ch === "git"
      ? `Git · ${gitBranch}`
      : ch === "eml" || ch === "email" || ch === "maildir"
        ? "Email"
        : ch === "slack"
          ? "Slack"
          : ch === "jira"
            ? "Jira"
            : ch === "messenger"
              ? "Мессенджер"
              : ch === "mcp"
                ? "MCP"
                : ch === "external"
                  ? "Внешний канал"
                  : ch && !INTERNAL_PROVENANCE_CHANNELS.has(ch)
                    ? channel!.trim()
                    : imported
                      ? "Email"
                      : undefined;
  if (origin === "external_ai") {
    return base ? `Внешний AI · ${base}` : "Внешний AI";
  }
  return base;
}

function normalizeThreadSenderKind(
  rawSenderKind: string | undefined,
  origin: "internal" | "external_human" | "external_ai",
): DeskThreadLetter["senderKind"] | undefined {
  if (origin === "external_ai") return "external_ai";
  const sk = (rawSenderKind ?? "").trim().toLowerCase();
  if (!sk) return undefined;
  if (sk === "external_ai" || sk === "ai" || sk === "agent_external")
    return "external_ai";
  if (sk === "agent") return "agent";
  if (sk === "human") return "human";
  if (sk === "system") return "system";
  return "unknown";
}

export function normalizeLetterProvenance(
  provenance?: RawLetter["provenance"],
): DeskThreadLetter["provenance"] {
  if (provenance === undefined) return undefined;
  if (provenance === null) return null;
  return {
    channel: provenance.channel ?? null,
    sender_kind: provenance.sender_kind ?? null,
    integrity: provenance.integrity ?? null,
    confidentiality: provenance.confidentiality ?? null,
  };
}

export interface ProjectedProvenance {
  origin: "internal" | "external_human" | "external_ai";
  channelLabel?: string;
  senderKind?: string;
  threadSenderKind?: DeskThreadLetter["senderKind"];
  suggestedTaskId?: string;
  auditFindings?: string[];
  quarantined: boolean;
}

export function projectLetterProvenance(
  letter: RawLetter,
  oobCommit?: DeskOobCommit,
): ProjectedProvenance {
  const prov = letter.provenance ?? undefined;
  const effectiveChannel = prov?.channel ?? (oobCommit ? "git" : undefined);
  const ch = (effectiveChannel ?? "").trim().toLowerCase();
  const sk = (prov?.sender_kind ?? "").trim().toLowerCase();
  const integrity = (prov?.integrity ?? "").trim().toLowerCase();
  const provStatus = (prov?.status ?? "").trim().toLowerCase();

  const isExternalChannel =
    Boolean(letter.imported) ||
    Boolean(oobCommit) ||
    (Boolean(ch) && !INTERNAL_PROVENANCE_CHANNELS.has(ch));
  const isUntrusted = integrity === "untrusted";
  const isExternalAI =
    sk === "external_ai" ||
    ((sk === "ai" || sk === "agent_external") &&
      (isUntrusted || isExternalChannel || !ch));

  const origin: "internal" | "external_human" | "external_ai" = isExternalAI
    ? "external_ai"
    : isExternalChannel || isUntrusted
      ? "external_human"
      : "internal";

  // Quarantine applies strictly to unlinked, active incoming messages — never to
  // letters already attached to an existing task (e.g. VRN-259 maintenance threads).
  const isUnlinkedActive =
    !letter.task && letter.status !== "dismissed" && letter.status !== "taken";
  const oobStatus = (oobCommit?.status ?? "").trim().toLowerCase();
  const oobResolved =
    Boolean(oobCommit) &&
    (oobStatus === "linked" ||
      oobStatus === "dismissed" ||
      oobStatus === "task_created");
  const quarantined = Boolean(
    isUnlinkedActive &&
      !oobResolved &&
      ((prov &&
        (integrity === "untrusted" ||
          provStatus === "quarantined" ||
          provStatus === "pending")) ||
        Boolean(oobCommit)),
  );

  return {
    origin,
    channelLabel: formatChannelLabel(
      effectiveChannel,
      origin,
      letter.imported,
      oobCommit?.branch,
    ),
    senderKind: prov?.sender_kind?.trim() || undefined,
    threadSenderKind: normalizeThreadSenderKind(
      prov?.sender_kind ?? undefined,
      origin,
    ),
    suggestedTaskId: prov?.suggested_task_id?.trim() || undefined,
    auditFindings: normalizeAuditFindings(prov?.audit_findings),
    quarantined,
  };
}

export function mapResultRisk(
  raw?: RawResultRisk | null,
): DeskResultRisk | undefined {
  if (!raw) return undefined;
  const tier = raw.tier?.trim() || undefined;
  const sourceLines =
    typeof raw.source_lines === "number"
      ? raw.source_lines
      : typeof raw.changed_lines === "number"
        ? raw.changed_lines
        : undefined;
  const generatedLines =
    typeof raw.generated_lines === "number" ? raw.generated_lines : undefined;
  const unknownLines =
    typeof raw.unknown_lines === "number" ? raw.unknown_lines : undefined;
  const reason =
    raw.reason?.trim() ||
    (Array.isArray(raw.reasons) && raw.reasons.length > 0
      ? raw.reasons
          .map((r) => (typeof r === "string" ? r.trim() : ""))
          .filter(Boolean)
          .join(" ") || undefined
      : undefined);
  const labelTier = tier?.toLowerCase();
  const label = raw.label?.trim() ||
    (labelTier && Object.hasOwn(RISK_COLOR, labelTier)
      ? RISK_COLOR[labelTier as RiskLevel].label
      : undefined);

  if (
    !tier &&
    !label &&
    sourceLines === undefined &&
    generatedLines === undefined &&
    unknownLines === undefined &&
    !reason
  ) {
    return undefined;
  }

  return {
    tier,
    label,
    sourceLines,
    generatedLines,
    unknownLines,
    reason,
  };
}

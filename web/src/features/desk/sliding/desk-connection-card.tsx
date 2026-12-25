import {
  AlertTriangle,
  ArrowUpRight,
  BookOpen,
  Box,
  Check,
  FileCode2,
  Layers,
  MessageSquare,
} from "lucide-react";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { parsePriorityPrefix } from "@/lib/stream-items";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import type { SlidingDeskState } from "./use-sliding-desk";

export type ConnectionCardItem =
  SlidingDeskState["ghostContext"]["allItems"][number];

export function stripInlineMarkdownTicks(raw: string): string {
  return stripMarkdownInline(raw);
}

function shortConflictPath(raw: string): string {
  const trimmed = raw.trim();
  const isDir = trimmed.endsWith("/");
  const clean = trimmed.replace(/\/+$/, "").replace(/^\.?\//, "");
  const segs = clean.split("/").filter(Boolean);
  const last = segs[segs.length - 1] ?? clean;
  if (!isDir && last.includes(".")) return last;
  return segs.length >= 2 ? segs.slice(-2).join("/") : last;
}

/** Extract a concise 1-line conflict signal (e.g. `≠ workspace-rail.tsx (+2)`) without redundant boilerplate. */
function formatConflictReason(
  relationLabel?: string,
  subtitle?: string,
): string {
  const raw = (relationLabel || subtitle || "").trim();
  if (!raw) return t("connection.pathOverlap");
  const colonIdx = raw.indexOf(":");
  if (colonIdx >= 0) {
    const after = raw.slice(colonIdx + 1).trim();
    const extraMatch = after.match(/\(\+(\d+)\)\s*$/);
    const extraCount = extraMatch ? Number(extraMatch[1]) : 0;
    const withoutExtra = after.replace(/\s*\(\+\d+\)\s*$/, "");
    const parts = withoutExtra
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (parts.length > 0) {
      const first = shortConflictPath(parts[0]);
      const rest = parts.length - 1 + extraCount;
      return rest > 0 ? `≠ ${first} (+${rest})` : `≠ ${first}`;
    }
  }
  const stripped = stripInlineMarkdownTicks(
    raw.replace(/^параллельная правка\s*:?\s*/i, "").trim(),
  );
  return stripped.startsWith("≠") ? stripped : `≠ ${stripped}`;
}

export function formatQuietRole(
  relationLabel: string | undefined,
  badge: string,
): string | null {
  if (!relationLabel) return null;
  const trimmed = relationLabel.trim();
  if (!trimmed) return null;
  if (
    /^(?:прямой\s+коммит|коммит\s+мимо\s+harness)(?:$|\s)/i.test(trimmed) ||
    /прямым\s+коммитом/i.test(trimmed)
  ) {
    return "OOB";
  }
  const cleaned = trimmed
    .replace(/\s+компонент$/i, "")
    .replace(/^регулируется решением$/i, "ADR")
    .replace(/^план\s+затрагивает$/i, "затрагивает")
    .trim();
  if (!cleaned) return null;
  if (
    cleaned.toUpperCase() === "ADR" &&
    badge.toUpperCase().startsWith("ADR")
  ) {
    return null;
  }
  return cleaned;
}

const CARD_SURFACE_CLASS = {
  danger:
    "border-danger-border/75 bg-danger-bg/30 hover:border-danger-fg/60 hover:bg-danger-bg/50",
  warning:
    "border-warning-border/75 bg-warning-bg/25 hover:border-warning-fg/60 hover:bg-warning-bg/45",
  c4: "border-c4-border/70 bg-surface/94 hover:border-c4-bar/70 hover:bg-surface",
  success:
    "border-success-border/70 bg-surface/94 hover:border-success-fg/55 hover:bg-surface",
  default:
    "border-border/85 bg-surface/94 hover:border-border-strong hover:bg-surface",
} as const;

const BADGE_TONE_CLASS = {
  danger: "bg-danger-fg/12 text-danger-fg",
  warning: "bg-warning-bg text-warning-fg",
  c4: "bg-c4-bg text-c4-fg",
  success: "bg-success-fg/10 text-success-fg",
  l1: "bg-l1-bg text-l1-fg",
  l2: "bg-l2-bg text-l2-fg",
  default: "bg-surface-subtle text-foreground-secondary",
} as const;

const FALLBACK_BADGE_BY_TONE: Partial<Record<string, string>> = {
  l1: BADGE_TONE_CLASS.l1,
  l2: BADGE_TONE_CLASS.l2,
};

function resolveCardIcon(
  card: ConnectionCardItem,
  flags: {
    isDanger: boolean;
    isWarning: boolean;
    isSuccess: boolean;
    isC4: boolean;
  },
) {
  if (flags.isDanger || flags.isWarning) return AlertTriangle;
  if (flags.isSuccess) return Check;
  if (flags.isC4) return Box;
  if (card.nodeKind === "diff" || card.id.startsWith("ghost-diff-")) {
    return FileCode2;
  }
  if (card.nodeKind === "plan" || card.id.startsWith("ghost-spec-")) {
    return Layers;
  }
  if (
    card.nodeKind === "adr" ||
    card.nodeKind === "openspec" ||
    card.id.startsWith("ghost-doc-")
  ) {
    return BookOpen;
  }
  return MessageSquare;
}

function resolveCardToneStyle(
  tone: ConnectionCardItem["tone"],
  isC4: boolean,
) {
  if (tone === "danger") {
    return {
      cardSurfaceClass: CARD_SURFACE_CLASS.danger,
      badgeToneClass: BADGE_TONE_CLASS.danger,
    };
  }
  if (tone === "warning") {
    return {
      cardSurfaceClass: CARD_SURFACE_CLASS.warning,
      badgeToneClass: BADGE_TONE_CLASS.warning,
    };
  }
  if (isC4) {
    return {
      cardSurfaceClass: CARD_SURFACE_CLASS.c4,
      badgeToneClass: BADGE_TONE_CLASS.c4,
    };
  }
  if (tone === "success") {
    return {
      cardSurfaceClass: CARD_SURFACE_CLASS.success,
      badgeToneClass: BADGE_TONE_CLASS.success,
    };
  }
  return {
    cardSurfaceClass: CARD_SURFACE_CLASS.default,
    badgeToneClass:
      (tone ? FALLBACK_BADGE_BY_TONE[tone] : undefined) ??
      BADGE_TONE_CLASS.default,
  };
}

function filterPreviewTail(
  previewTail: readonly string[] | undefined,
  badge: string,
): string[] {
  const badgeLower = badge.toLowerCase();
  const badgeTrimmedLower = badge.trim().toLowerCase();
  return (previewTail ?? [])
    .map((t) => stripInlineMarkdownTicks(t))
    .filter((t) => {
      if (!t) return false;
      const lower = t.toLowerCase();
      return lower !== badgeTrimmedLower && !badgeLower.includes(lower);
    })
    .slice(0, 3);
}

function resolveCardPresentation(card: ConnectionCardItem) {
  const isDanger = card.tone === "danger";
  const isWarning = card.tone === "warning";
  const isSuccess = card.tone === "success";
  const isC4 = card.tone === "c4" || card.nodeKind === "c4_component";
  const CardIcon = resolveCardIcon(card, {
    isDanger,
    isWarning,
    isSuccess,
    isC4,
  });

  const { priority, cleanTitle } = parsePriorityPrefix(card.title);
  const sanitizedTitle = stripInlineMarkdownTicks(cleanTitle);
  const sanitizedSubtitle = card.subtitle
    ? stripInlineMarkdownTicks(card.subtitle)
    : undefined;
  const displayTitle =
    sanitizedTitle.toLowerCase() === card.badge.trim().toLowerCase() &&
    sanitizedSubtitle
      ? sanitizedSubtitle
      : sanitizedTitle;
  const quietRole =
    !isDanger && !isWarning
      ? formatQuietRole(card.relationLabel, card.badge)
      : null;
  const filteredTail = filterPreviewTail(card.previewTail, card.badge);
  const { cardSurfaceClass, badgeToneClass } = resolveCardToneStyle(
    card.tone,
    isC4,
  );

  return {
    isDanger,
    isWarning,
    isC4,
    CardIcon,
    priority,
    displayTitle,
    sanitizedSubtitle,
    quietRole,
    filteredTail,
    cardSurfaceClass,
    badgeToneClass,
  };
}

function ConnectionCardDetail({
  isDanger,
  isWarning,
  relationLabel,
  subtitle,
  filteredTail,
  displayTitle,
}: {
  isDanger: boolean;
  isWarning: boolean;
  relationLabel?: string;
  subtitle?: string;
  filteredTail: string[];
  displayTitle: string;
}) {
  if (isDanger || isWarning) {
    return (
      <div
        className={cn(
          "truncate font-mono text-[10.5px] font-medium",
          isDanger ? "text-danger-fg" : "text-warning-fg",
        )}
      >
        {formatConflictReason(relationLabel, subtitle)}
      </div>
    );
  }
  if (filteredTail.length > 0) {
    return (
      <div className="truncate font-mono text-[10px] text-muted-foreground/75">
        → {filteredTail.join(" · ")}
      </div>
    );
  }
  if (subtitle && displayTitle !== subtitle) {
    return (
      <div className="text-[11px] leading-snug text-muted-foreground line-clamp-1">
        {subtitle}
      </div>
    );
  }
  return null;
}

export function DeskConnectionCard({
  card,
  isArchivedRow = false,
  onHoverLinkSheet,
}: {
  card: ConnectionCardItem;
  isArchivedRow?: boolean;
  onHoverLinkSheet: (sheetId: string | null) => void;
}) {
  const tr = useT();
  const {
    isDanger,
    isWarning,
    isC4,
    CardIcon,
    priority,
    displayTitle,
    sanitizedSubtitle,
    quietRole,
    filteredTail,
    cardSurfaceClass,
    badgeToneClass,
  } = resolveCardPresentation(card);

  return (
    <button
      type="button"
      data-flow-ghost-id={card.id}
      data-flow-ghost-tone={card.tone}
      data-flow-ghost-target={card.targetId ?? card.id}
      onMouseEnter={() => onHoverLinkSheet(card.targetId ?? card.id)}
      onMouseLeave={() => onHoverLinkSheet(null)}
      onClick={card.onOpen}
      className={cn(
        "desk-connection-card group relative flex w-full flex-col gap-1.5 overflow-hidden rounded-xl border px-3 py-2 text-left transition-[background-color,border-color,box-shadow] duration-120 cursor-pointer",
        isArchivedRow && "opacity-80 hover:opacity-100",
        cardSurfaceClass,
      )}
    >
      {/* Layer 3 (Meta): Identity badge + priority/quiet role | trail slot or arrow */}
      <div className="flex items-center justify-between gap-1.5 min-w-0">
        <div className="flex items-center gap-1.5 min-w-0 overflow-hidden">
          <span
            className={cn(
              "inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 font-mono text-[10px] font-semibold tracking-tight",
              badgeToneClass,
            )}
          >
            <CardIcon className="size-2.5 shrink-0" />
            {card.badge}
          </span>
          {(priority === "P0" || priority === "P1") && (
            <span
              className={cn(
                "shrink-0 font-mono text-[9.5px] font-semibold",
                priority === "P0"
                  ? "rounded bg-danger-bg/80 px-1 py-0 text-danger-fg"
                  : "text-muted-foreground/85",
              )}
            >
              {priority}
            </span>
          )}
          {quietRole && (
            <span className="truncate text-[10px] text-muted-foreground/85">
              {quietRole}
            </span>
          )}
          {isC4 &&
            (card.c4Status === "verified" || card.c4Status === "missing") && (
              <span
                title={
                  card.c4Status === "verified"
                    ? tr("connection.c4VerifiedTooltip")
                    : tr("connection.c4MissingTooltip")
                }
                className={cn(
                  "inline-flex shrink-0 items-center rounded border px-1 py-0 font-mono text-[9.5px] font-semibold leading-tight",
                  card.c4Status === "verified"
                    ? "border-border-subtle bg-surface-subtle/80 text-muted-foreground"
                    : "border-warning-border/70 bg-warning-bg text-warning-fg",
                )}
              >
                <span
                  className={
                    card.c4Status === "verified" ? "text-success-fg" : undefined
                  }
                >
                  {card.c4Status === "verified" ? "✓" : "?"}
                </span>
              </span>
            )}
        </div>
        {card.inTrailIndex !== undefined ? (
          <span className="inline-flex shrink-0 items-center rounded-md border border-border-subtle bg-surface-subtle px-1.5 py-0.5 font-mono text-[9.5px] font-medium text-muted-foreground">
            #{card.inTrailIndex + 1}
          </span>
        ) : (
          <ArrowUpRight className="size-3.5 shrink-0 text-muted-foreground/55 transition-all duration-150 group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-foreground" />
        )}
      </div>

      {/* Layer 1 (Primary Meaning): Clean flush-left title */}
      <div className="text-[12.5px] font-medium leading-[1.34] tracking-[-0.01em] text-foreground/95 line-clamp-2 group-hover:text-foreground">
        {displayTitle}
      </div>

      {/* Layer 2 (Signal / Reason): 1 concise conflict path OR quiet graph tail */}
      <ConnectionCardDetail
        isDanger={isDanger}
        isWarning={isWarning}
        relationLabel={card.relationLabel}
        subtitle={sanitizedSubtitle}
        filteredTail={filteredTail}
        displayTitle={displayTitle}
      />
    </button>
  );
}

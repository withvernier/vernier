import {
  Check,
  FolderGit2,
  Layers,
  ShieldCheck,
} from "lucide-react";
import { type ReactNode, useState } from "react";
import { CopyChip } from "@/components/ui/copy-chip";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { humanPartStateLabel } from "@/features/desk/sheets/sheet-labels";
import { cn } from "@/lib/cn";
import { plural, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { parseTimelineMarkdown, walkTimelineMarkdown } from "./timeline";

const MAX_INLINE_PART_PATHS = 3;
const PART_TEXT_CLAMP_THRESHOLD = 140;

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

/** Remove a leading duplicated part key prefix (e.g. "R1: ..." when key "R1" is already shown). */
export function stripPartKeyPrefix(key: string, text: string): string {
  const trimmedKey = key.trim();
  const trimmedText = text.trim();
  if (!trimmedKey || !trimmedText) return text;
  const prefixRe = new RegExp(
    `^${escapeRegExp(trimmedKey)}\\s*(?:[:·]|[-–—](?!\\s*[A-Z]+\\d+\\b))\\s*`,
    "i",
  );
  const cleaned = trimmedText.replace(prefixRe, "").trim();
  return cleaned || trimmedText;
}

function renderInlineCodeText(text: string): ReactNode {
  if (!text.includes("`")) return text;
  const segments: ReactNode[] = [];
  let consumed = 0;
  walkTimelineMarkdown(parseTimelineMarkdown(text), (node) => {
    if (node.type !== "inlineCode") return;
    const start = node.position?.start.offset;
    const end = node.position?.end.offset;
    if (start === undefined || end === undefined) return;
    segments.push(
      text.slice(consumed, start),
      <code
        key={start}
        className="rounded border border-border-subtle bg-surface-subtle/90 px-1 py-0 font-mono text-[11px] text-foreground"
      >
        {node.value}
      </code>,
    );
    consumed = end;
  });
  return segments.length ? [...segments, text.slice(consumed)] : text;
}

function capitalizeFirst(value: string): string {
  if (!value) return value;
  return value.charAt(0).toUpperCase() + value.slice(1);
}

function PartScopeText({
  partKey,
  text,
  clamp,
}: {
  partKey: string;
  text: string;
  clamp: boolean;
}) {
  const tr = useT();
  const [expanded, setExpanded] = useState(false);
  const cleaned = stripPartKeyPrefix(partKey, text);
  const needsClamp = clamp && cleaned.length > PART_TEXT_CLAMP_THRESHOLD;

  return (
    <div className="space-y-1">
      <div
        className={cn(
          "text-foreground-secondary leading-[1.5]",
          needsClamp && !expanded && "line-clamp-2",
        )}
      >
        {renderInlineCodeText(cleaned)}
      </div>
      {needsClamp && (
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="inline-flex items-center gap-0.5 text-[11.5px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
        >
          {expanded ? tr("common.collapse") : tr("sheet.planExpandPart")}
        </button>
      )}
    </div>
  );
}

function PartPerimeterChips({ paths }: { paths: string[] }) {
  const tr = useT();
  const [expanded, setExpanded] = useState(false);
  if (paths.length === 0) return null;
  const visible = expanded ? paths : paths.slice(0, MAX_INLINE_PART_PATHS);
  const hiddenCount = Math.max(0, paths.length - MAX_INLINE_PART_PATHS);
  return (
    <div className="flex flex-wrap items-center gap-1 pt-1">
      <FolderGit2 className="size-3 shrink-0 text-muted-foreground/75 mr-0.5" aria-hidden="true" />
      {visible.map((p) => (
        <CopyChip
          key={p}
          kind="path"
          value={p}
          display={p}
          className="h-5 rounded-md border border-border-subtle bg-surface-subtle/65 px-1.5 py-0 font-mono text-[10.5px] text-foreground-secondary hover:border-border hover:text-foreground"
        />
      ))}
      {hiddenCount > 0 && (
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="inline-flex h-5 items-center rounded-md border border-border-subtle bg-surface-subtle/50 px-1.5 font-mono text-[10px] font-medium text-muted-foreground hover:border-border hover:text-foreground transition-colors cursor-pointer"
        >
          {expanded ? tr("common.collapse") : tr("sheet.planMorePaths", { count: hiddenCount })}
        </button>
      )}
    </div>
  );
}

function PartStatusIcon({
  accepted,
  isRunning,
  isAttention,
  pendingIconClassName,
}: {
  accepted: boolean;
  isRunning: boolean;
  isAttention: boolean;
  pendingIconClassName: string;
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-full border text-[9.5px]",
        accepted
          ? "border-success-border bg-success-bg text-success-fg"
          : isRunning
            ? "border-info-border bg-info-bg text-info-fg"
            : isAttention
              ? "border-warning-border bg-warning-bg text-warning-fg"
              : cn("border-border bg-surface-subtle", pendingIconClassName),
      )}
    >
      {accepted ? (
        <Check className="size-2.5" />
      ) : (
        <span
          className={cn(
            "size-1.5 rounded-full",
            isRunning
              ? "bg-info-fg animate-pulse"
              : isAttention
                ? "bg-warning-fg"
                : "bg-current opacity-65",
          )}
        />
      )}
    </span>
  );
}

function PartHeaderBadges({
  partKey,
  statusLabel,
  badgeClass,
  testGuardPassed,
}: {
  partKey: string;
  statusLabel: string;
  badgeClass: string;
  testGuardPassed: boolean | null | undefined;
}) {
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <span className="inline-flex h-5 shrink-0 items-center rounded-md border border-border-subtle bg-surface-subtle px-1.5 font-mono text-[11px] font-semibold leading-none text-foreground">
        {partKey}
      </span>
      <span
        data-part-status-badge={partKey}
        className={cn(
          "inline-flex h-5 shrink-0 items-center rounded-md border px-1.5 py-0 text-[11px] font-medium leading-none",
          badgeClass,
        )}
      >
        {statusLabel}
      </span>
      {testGuardPassed !== null && testGuardPassed !== undefined && (
        <span
          className={cn(
            "inline-flex h-5 shrink-0 items-center gap-1 rounded-md border px-1.5 py-0 font-mono text-[11px] font-medium leading-none",
            testGuardPassed
              ? "border-border-subtle bg-surface-subtle/75 text-muted-foreground"
              : "border-danger-border/75 bg-danger-bg/50 text-danger-fg",
          )}
        >
          <span className={testGuardPassed ? "text-success-fg" : "text-danger-fg"}>
            {testGuardPassed ? "✓" : "✕"}
          </span>
          <span>test-guard</span>
        </span>
      )}
    </div>
  );
}

function TaskPartRow({
  part,
  activeRunParts,
  clampPartText,
  flat,
  itemTextClassName,
  pendingIconClassName,
}: {
  part: StreamEntity["parts"][number];
  activeRunParts: ReadonlySet<string>;
  clampPartText: boolean;
  flat: boolean;
  itemTextClassName: string;
  pendingIconClassName: string;
}) {
  const rawState = part.state.toLowerCase();
  const accepted = ["accepted", "approve", "approved"].includes(rawState);
  const isRunning = !accepted && activeRunParts.has(part.key.trim().toUpperCase());
  const isAttention =
    !accepted &&
    (["review", "review_pending", "pending"].includes(rawState) ||
      ["returned", "changes_requested"].includes(rawState));
  const effectiveState = isRunning ? "in_progress" : part.state;
  const statusLabel = capitalizeFirst(humanPartStateLabel(effectiveState));
  const checks = part.requiredChecks.map((c) => c.trim()).filter(Boolean);
  const badgeClass = accepted
    ? "border-success-border/70 bg-success-bg/50 text-success-fg"
    : isRunning
      ? "border-info-border/75 bg-info-bg/50 text-info-fg"
      : isAttention
        ? "border-warning-border/75 bg-warning-bg/50 text-warning-fg"
        : "border-border-subtle bg-surface-subtle/75 text-muted-foreground";

  return (
    <div
      data-plan-part={part.key}
      className={cn(
        "space-y-1.5 leading-snug",
        flat ? "py-2.5 first:pt-1 last:pb-0" : "px-3 py-2.5",
        itemTextClassName,
      )}
    >
      <div className="flex items-start gap-2.5">
        <PartStatusIcon
          accepted={accepted}
          isRunning={isRunning}
          isAttention={isAttention}
          pendingIconClassName={pendingIconClassName}
        />
        <div className="min-w-0 flex-1 space-y-1.5">
          <PartHeaderBadges
            partKey={part.key}
            statusLabel={statusLabel}
            badgeClass={badgeClass}
            testGuardPassed={part.testGuardPassed}
          />
          <PartScopeText partKey={part.key} text={part.text} clamp={clampPartText} />
          <PartPerimeterChips paths={part.paths} />
          {checks.length > 0 && (
            <div className="flex flex-wrap items-center gap-1 pt-0.5">
              {checks.map((chk) => (
                <span
                  key={chk}
                  className="inline-flex h-5 max-w-full items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/60 px-1.5 py-0 font-mono text-[11px] leading-none text-muted-foreground"
                >
                  <ShieldCheck className="size-3 shrink-0 text-success-fg/80" />
                  <span className="truncate">{chk}</span>
                </span>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

interface TaskPartsListProps {
  parts: StreamEntity["parts"];
  runs?: StreamEntity["runs"];
  showHeader?: boolean;
  clampPartText?: boolean;
  flat?: boolean;
  containerClassName: string;
  itemTextClassName: string;
  pendingIconClassName: string;
}

export function TaskPartsList({
  parts,
  runs,
  showHeader = false,
  clampPartText = true,
  flat = false,
  containerClassName,
  itemTextClassName,
  pendingIconClassName,
}: TaskPartsListProps) {
  const tr = useT();
  if (parts.length === 0) return null;
  const activeRunParts = new Set(
    (runs ?? []).map((r) => (r.part ?? "").trim().toUpperCase()).filter(Boolean),
  );
  const doneCount = parts.filter((p) =>
    ["accepted", "approve", "approved"].includes(p.state.toLowerCase()),
  ).length;

  return (
    <div data-slot="task-parts-list" className={containerClassName}>
      {showHeader && (
        <div
          className={cn(
            "flex items-center justify-between gap-2 text-[12px]",
            flat ? "pb-2" : "bg-surface-subtle/35 px-3 py-1.5",
          )}
        >
          <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-[0.06em] text-muted-foreground">
            <Layers className="size-3.5 text-l2-fg" />
            <span>{tr("sheet.planSectionTitle")}</span>
          </span>
          <span className="inline-flex h-5 items-center rounded-md bg-surface-subtle px-1.5 font-mono text-[11px] font-medium leading-none tabular-nums text-muted-foreground">
            {doneCount}/{parts.length}
          </span>
        </div>
      )}
      {parts.map((part) => (
        <TaskPartRow
          key={part.key}
          part={part}
          activeRunParts={activeRunParts}
          clampPartText={clampPartText}
          flat={flat}
          itemTextClassName={itemTextClassName}
          pendingIconClassName={pendingIconClassName}
        />
      ))}
    </div>
  );
}

export function ActiveWorkProgress({ entity }: { entity: StreamEntity }) {
  const tr = useT();
  if (entity.parts.length === 0) return null;
  const doneCount = entity.parts.filter((p) =>
    ["accepted", "approve", "approved"].includes(p.state.toLowerCase()),
  ).length;
  return (
    <DisclosureSection
      data-inline-plan="true"
      variant="hairline"
      defaultOpen
      divided={false}
      icon={<Layers className="size-3.5 text-l2-fg" />}
      title={tr("sheet.planSectionTitle")}
      count={`${doneCount}/${entity.parts.length}`}
    >
      <TaskPartsList
        parts={entity.parts}
        runs={entity.runs}
        flat
        clampPartText
        containerClassName="divide-y divide-border-subtle/60"
        itemTextClassName="text-[12.5px]"
        pendingIconClassName="text-muted-foreground/50"
      />
    </DisclosureSection>
  );
}

export function CollapsibleTaskPlan({ entity }: { entity: StreamEntity }) {
  const tr = useT();
  if (entity.parts.length === 0) return null;
  const doneCount = entity.parts.filter((p) =>
    ["accepted", "approve", "approved"].includes(p.state.toLowerCase()),
  ).length;
  const uniquePaths = new Set(entity.parts.flatMap((p) => p.paths)).size;
  const uniqueChecks = new Set(
    entity.parts.flatMap((p) => p.requiredChecks.map((c) => c.trim()).filter(Boolean)),
  ).size;

  const summaryBits = [
    tr("sheet.planCriteriaAccepted", { done: doneCount, total: entity.parts.length }),
    uniquePaths > 0
      ? plural(uniquePaths, {
          one: tr("sheet.planPathsCountOne"),
          few: tr("sheet.planPathsCountFew"),
          many: tr("sheet.planPathsCountMany"),
          other: tr("sheet.planPathsCountMany"),
        })
      : "",
    uniqueChecks > 0
      ? plural(uniqueChecks, {
          one: tr("sheet.planChecksCountOne"),
          few: tr("sheet.planChecksCountFew"),
          many: tr("sheet.planChecksCountMany"),
          other: tr("sheet.planChecksCountMany"),
        })
      : "",
  ].filter(Boolean);

  return (
    <DisclosureSection
      data-collapsible-plan={entity.code}
      variant="hairline"
      defaultOpen={false}
      divided={false}
      icon={<Layers className="size-3.5 text-l2-fg" />}
      title={tr("sheet.planSectionTitle")}
      collapsedSummary={summaryBits.join(" · ")}
    >
      <TaskPartsList
        parts={entity.parts}
        runs={entity.runs}
        flat
        clampPartText={false}
        containerClassName="divide-y divide-border-subtle/60"
        itemTextClassName="text-[12.5px]"
        pendingIconClassName="text-muted-foreground/50"
      />
    </DisclosureSection>
  );
}

import {
  ChevronDown,
  ChevronRight,
  Flag,
  ListChecks,
  ListPlus,
  Lock,
  Quote,
  Reply,
  ShieldAlert,
  ShieldCheck,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { MarkdownProse } from "@/components/ui/markdown";
import { PlanRowsView } from "@/components/ui/plan-rows-view";
import { ProposalBody } from "@/features/task-timeline/task-timeline";
import { cn } from "@/lib/cn";
import { parsePlanRows } from "@/lib/plan-rows";
import { hasServerProposalPlanFence } from "@/lib/proposal-plan-draft";
import {
  avatarInitial,
  avatarToneClass,
  type DeskThreadLetter,
  type LetterDiscrepancy,
} from "@/lib/thread-tree";

function ObsoleteThreadRow({
  letter,
  depth,
  setRowRef,
  onToggleObsolete,
}: {
  letter: DeskThreadLetter;
  depth: number;
  setRowRef: (el: HTMLDivElement | null) => void;
  onToggleObsolete: (id: number) => void;
}) {
  return (
    <div
      ref={setRowRef}
      data-obsolete="true"
      style={
        depth > 0 ? { marginLeft: `${Math.min(depth, 3) * 12}px` } : undefined
      }
    >
      <button
        type="button"
        onClick={() => onToggleObsolete(letter.id)}
        className="flex w-full items-center justify-between gap-2 rounded-lg border border-border-subtle/75 bg-surface-subtle/25 px-3 py-1.5 text-left text-[11.5px] text-muted-foreground transition-colors hover:border-border hover:bg-surface-subtle/55 hover:text-foreground cursor-pointer"
      >
        <span className="flex min-w-0 items-center gap-1.5 overflow-hidden">
          <span
            className={cn(
              "inline-flex size-4.5 shrink-0 items-center justify-center rounded-full border text-[9.5px] font-semibold opacity-75",
              avatarToneClass(letter.sender),
            )}
          >
            {avatarInitial(letter.sender)}
          </span>
          <span className="shrink-0 font-medium text-foreground-secondary">
            {letter.sender}
          </span>
          <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground/80">
            #{letter.id} · {letter.timeLabel}
          </span>
          <span className="shrink-0 rounded border border-dashed border-border-subtle px-1 py-0 text-[9.5px] text-muted-foreground">
            устарел
          </span>
          <span className="hidden @[400px]/thread:inline truncate text-[11px] text-muted-foreground/75 line-through">
            {letter.body.replace(/\s+/g, " ").slice(0, 72)}
          </span>
        </span>
        <ChevronRight className="size-3.5 shrink-0 opacity-65" />
      </button>
    </div>
  );
}

interface ThreadMessageHeaderProps {
  letter: DeskThreadLetter;
  depth: number;
  replies: number;
  flatOrder: boolean;
  isFolded: boolean;
  isExternalAI: boolean;
  isObsolete: boolean;
  parentLetter?: DeskThreadLetter;
  onToggleFold: (id: number) => void;
  onToggleObsolete: (id: number) => void;
  onReply: (letter: DeskThreadLetter) => void;
  onQuote: (letter: DeskThreadLetter) => void;
}

function ThreadMessageHeader({
  letter,
  depth,
  replies,
  flatOrder,
  isFolded,
  isExternalAI,
  isObsolete,
  parentLetter,
  onToggleFold,
  onToggleObsolete,
  onReply,
  onQuote,
}: ThreadMessageHeaderProps) {
  return (
    <div className="mb-1.5 flex items-center justify-between gap-2 min-w-0">
      <div className="flex items-center gap-1.5 min-w-0 overflow-hidden">
        <span
          className={cn(
            "inline-flex size-5 shrink-0 items-center justify-center rounded-full border text-[10px] font-semibold",
            avatarToneClass(letter.sender),
          )}
        >
          {avatarInitial(letter.sender)}
        </span>
        <span className="shrink-0 text-[12.5px] font-semibold text-foreground">
          {letter.sender}
        </span>
        <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">
          #{letter.id} · {letter.timeLabel}
        </span>
        {letter.channelLabel && (
          <span
            className={cn(
              "hidden @[380px]/thread:inline-flex truncate items-center rounded-md border px-1.5 py-0 text-[10px] font-medium",
              isExternalAI
                ? "border-dashed border-border-strong/80 bg-surface-subtle/60 text-muted-foreground"
                : "border-border-subtle bg-surface-subtle/50 text-muted-foreground",
            )}
          >
            {letter.channelLabel}
          </span>
        )}
        {parentLetter && depth > 0 && (
          <span className="hidden @[440px]/thread:inline-flex shrink-0 items-center gap-0.5 text-[10.5px] text-muted-foreground">
            <Reply className="size-2.5" />
            <span>{parentLetter.sender}</span>
          </span>
        )}
        {letter.private && (
          <Badge variant="warning" className="shrink-0 px-1.5 py-0 text-[10px]">
            <Lock className="size-2.5" />
            Личное
          </Badge>
        )}
        {isObsolete && (
          <button
            type="button"
            onClick={() => onToggleObsolete(letter.id)}
            title="Свернуть устаревшее сообщение"
            className="inline-flex shrink-0 items-center gap-0.5 rounded border border-dashed border-border-subtle px-1.5 py-0 text-[10px] text-muted-foreground hover:text-foreground cursor-pointer"
          >
            устарел
            <ChevronDown className="size-2.5" />
          </button>
        )}
        {letter.criterion && (
          <Badge
            variant={
              letter.criterion.status === "changed" ? "warning" : "outline"
            }
            mono
            className="shrink-0 px-1.5 py-0 text-[10px]"
          >
            {letter.criterion.status === "changed" && (
              <ShieldAlert className="size-2.5" />
            )}
            {letter.criterion.part} · v{letter.criterion.version}
          </Badge>
        )}
      </div>

      {/* Compact Icon-Only Header Controls (never steals width from sender!) */}
      <div className="flex items-center gap-0.5 shrink-0 opacity-65 transition-opacity group-hover/msg:opacity-100 focus-within:opacity-100">
        {!flatOrder && replies > 0 && (
          <button
            type="button"
            onClick={() => onToggleFold(letter.id)}
            className="inline-flex items-center gap-0.5 rounded-md px-1 py-0.5 text-[10.5px] text-muted-foreground hover:bg-surface-subtle hover:text-foreground transition-colors cursor-pointer"
            title={isFolded ? "Развернуть ответы" : "Свернуть ветку"}
          >
            {isFolded ? (
              <ChevronRight className="size-3" />
            ) : (
              <ChevronDown className="size-3" />
            )}
            <span className="font-mono">{replies}</span>
          </button>
        )}
        <button
          type="button"
          onClick={() => onReply(letter)}
          className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-subtle hover:text-foreground transition-colors cursor-pointer"
          title="Ответить на это сообщение"
        >
          <Reply className="size-3.5" />
        </button>
        <button
          type="button"
          onClick={() => onQuote(letter)}
          className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-subtle hover:text-foreground transition-colors cursor-pointer"
          title="Цитировать в ответ"
        >
          <Quote className="size-3.5" />
        </button>
      </div>
    </div>
  );
}

export function isSystemThreadMessage(letter: DeskThreadLetter): boolean {
  return (
    letter.sender.trim() === "Система" ||
    (letter.senderKind as string | undefined) === "system" ||
    letter.body.trimStart().startsWith("Задача закрыта оператором")
  );
}

function ThreadMessageBody({
  letter,
  timelineLetterId,
  isObsolete,
  onOpenDiscrepancy,
  onVerifyMessage,
  onUseMessageInPlan,
  onDisputeMessage,
}: {
  letter: DeskThreadLetter;
  timelineLetterId?: number;
  isObsolete: boolean;
  onOpenDiscrepancy?: (discrepancy: LetterDiscrepancy) => void;
  onVerifyMessage?: (msg: DeskThreadLetter) => void;
  onUseMessageInPlan?: (msg: DeskThreadLetter) => void;
  onDisputeMessage?: (msg: DeskThreadLetter) => void;
}) {
  const isSystemMessage = isSystemThreadMessage(letter);
  const hasEpistemicActions =
    !isSystemMessage &&
    Boolean(onVerifyMessage || onUseMessageInPlan || onDisputeMessage);
  const planRows = parsePlanRows(letter.body);

  return (
    <div
      className={cn(
        "pl-0 @[440px]/thread:pl-6.5 space-y-2",
        isObsolete &&
          "text-muted-foreground [&_p]:line-through [&_p]:decoration-muted-foreground/45",
      )}
    >
      {letter.id === timelineLetterId ? (
        <button
          type="button"
          className="cursor-pointer text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
          onClick={(event) => {
            const root = event.currentTarget.closest("[data-sheet-id]");
            const original = root?.querySelector<HTMLElement>(
              "[data-timeline-letter]",
            );
            if (!original) return;
            const details = original.querySelector("details");
            if (details) details.open = true;
            original.scrollIntoView({ block: "nearest" });
          }}
        >
          К предложению ↑
        </button>
      ) : letter.status === "accepted" &&
        hasServerProposalPlanFence(letter.body) ? (
        <ProposalBody body={letter.body} original />
      ) : planRows ? (
        <PlanRowsView rows={planRows} />
      ) : (
        <MarkdownProse content={letter.body} className="text-[13px]" />
      )}

      {letter.fluffNote && (
        <div className="text-[11px] text-muted-foreground/80 border-t border-dashed border-border-subtle pt-1.5">
          {letter.fluffNote}
        </div>
      )}

      {hasEpistemicActions && !isObsolete && (
        <div className="flex flex-wrap items-center gap-1 pt-1 opacity-60 transition-opacity group-hover/msg:opacity-100 focus-within:opacity-100">
          {onVerifyMessage && (
            <button
              type="button"
              onClick={() => onVerifyMessage(letter)}
              className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground hover:bg-surface-subtle hover:text-foreground transition-colors cursor-pointer"
              title="Проверить утверждение против реальности"
            >
              <ShieldCheck className="size-3" />
              <span>Проверить</span>
            </button>
          )}
          {onUseMessageInPlan && (
            <button
              type="button"
              onClick={() => onUseMessageInPlan(letter)}
              className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground hover:bg-surface-subtle hover:text-foreground transition-colors cursor-pointer"
              title="Взять в план"
            >
              <ListPlus className="size-3" />
              <span>В план</span>
            </button>
          )}
          {onDisputeMessage && (
            <button
              type="button"
              onClick={() => onDisputeMessage(letter)}
              className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground hover:bg-danger-bg/60 hover:text-danger-fg transition-colors cursor-pointer"
              title="Оспорить утверждение"
            >
              <Flag className="size-3" />
              <span>Оспорить</span>
            </button>
          )}
        </div>
      )}

      {letter.discrepancy && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-danger-border/75 bg-danger-bg/45 px-3 py-2 text-[12px]">
          <span className="font-medium text-danger-fg">
            ≠ {letter.discrepancy.summary}
          </span>
          {onOpenDiscrepancy && (
            <button
              type="button"
              onClick={() => onOpenDiscrepancy(letter.discrepancy!)}
              className="shrink-0 rounded-md border border-danger-border/70 bg-surface px-2 py-0.5 text-[11px] font-medium text-danger-fg hover:bg-danger-bg transition-colors cursor-pointer"
            >
              {letter.discrepancy.targetLabel}
            </button>
          )}
        </div>
      )}
    </div>
  );
}

interface ThreadMessageCardProps {
  letter: DeskThreadLetter;
  depth: number;
  replies: number;
  rowIdx: number;
  taskCode: string;
  taskTitle?: string;
  timelineLetterId?: number;
  flatOrder: boolean;
  isTarget: boolean;
  isFolded: boolean;
  isObsoleteExpanded: boolean;
  parentLetter?: DeskThreadLetter;
  setRowRef: (el: HTMLDivElement | null) => void;
  onToggleFold: (id: number) => void;
  onToggleObsolete: (id: number) => void;
  onReply: (letter: DeskThreadLetter) => void;
  onQuote: (letter: DeskThreadLetter) => void;
  onOpenTask?: () => void;
  onOpenDiscrepancy?: (discrepancy: LetterDiscrepancy) => void;
  onVerifyMessage?: (msg: DeskThreadLetter) => void;
  onUseMessageInPlan?: (msg: DeskThreadLetter) => void;
  onDisputeMessage?: (msg: DeskThreadLetter) => void;
}

export function ThreadMessageCard({
  letter,
  depth,
  replies,
  rowIdx,
  taskCode,
  taskTitle,
  timelineLetterId,
  flatOrder,
  isTarget,
  isFolded,
  isObsoleteExpanded,
  parentLetter,
  setRowRef,
  onToggleFold,
  onToggleObsolete,
  onReply,
  onQuote,
  onOpenTask,
  onOpenDiscrepancy,
  onVerifyMessage,
  onUseMessageInPlan,
  onDisputeMessage,
}: ThreadMessageCardProps) {
  const isExternalAI = letter.senderKind === "external_ai";
  const isObsolete = Boolean(letter.obsolete);

  if (isObsolete && !isObsoleteExpanded) {
    return (
      <ObsoleteThreadRow
        letter={letter}
        depth={depth}
        setRowRef={setRowRef}
        onToggleObsolete={onToggleObsolete}
      />
    );
  }

  return (
    <>
      <div
        ref={setRowRef}
        data-obsolete={isObsolete ? "true" : undefined}
        style={
          depth > 0 ? { marginLeft: `${Math.min(depth, 3) * 12}px` } : undefined
        }
        className={cn(
          "group/msg relative rounded-xl border px-3.5 py-2.5 transition-all",
          isObsolete
            ? "border-border-subtle/80 bg-surface-subtle/30 opacity-85"
            : isExternalAI
              ? "border-dashed border-border-strong/75 bg-surface/90"
              : letter.sender === "Вы"
                ? "border-border bg-surface-subtle/45 shadow-[0_1px_2px_oklch(0_0_0/3%)]"
                : "border-border bg-surface shadow-[0_1px_2px_oklch(0_0_0/3%)]",
          isTarget && "border-l1-border ring-2 ring-l1-border/50",
        )}
      >
        {depth > 0 && (
          <span
            aria-hidden="true"
            className="pointer-events-none absolute -left-2.5 top-4 h-px w-2.5 bg-border"
          />
        )}

        <ThreadMessageHeader
          letter={letter}
          depth={depth}
          replies={replies}
          flatOrder={flatOrder}
          isFolded={isFolded}
          isExternalAI={isExternalAI}
          isObsolete={isObsolete}
          parentLetter={parentLetter}
          onToggleFold={onToggleFold}
          onToggleObsolete={onToggleObsolete}
          onReply={onReply}
          onQuote={onQuote}
        />

        <ThreadMessageBody
          letter={letter}
          timelineLetterId={timelineLetterId}
          isObsolete={isObsolete}
          onOpenDiscrepancy={onOpenDiscrepancy}
          onVerifyMessage={onVerifyMessage}
          onUseMessageInPlan={onUseMessageInPlan}
          onDisputeMessage={onDisputeMessage}
        />
      </div>

      {rowIdx === 0 && onOpenTask && taskTitle && (
        <div className="py-2 pl-8">
          <button
            type="button"
            onClick={onOpenTask}
            className="flex w-full items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface-subtle/45 px-3 py-2 text-left text-[12.5px] hover:border-border hover:bg-surface-subtle transition-colors cursor-pointer"
          >
            <span className="flex items-center gap-2 min-w-0">
              <ListChecks className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="font-mono text-[11.5px] font-medium text-muted-foreground shrink-0">
                {taskCode}
              </span>
              <span className="truncate font-medium text-foreground">
                {taskTitle}
              </span>
            </span>
            <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
          </button>
        </div>
      )}
    </>
  );
}

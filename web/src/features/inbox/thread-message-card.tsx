import * as React from "react";
import {
  ChevronDown,
  ChevronRight,
  Flag,
  ListChecks,
  ListPlus,
  Lock,
  MoreHorizontal,
  Quote,
  Reply,
  ShieldAlert,
  ShieldCheck,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { MarkdownProse } from "@/components/ui/markdown";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuTrigger,
} from "@/components/ui/menu";
import { PlanRowsView } from "@/components/ui/plan-rows-view";
import { ProposalBody } from "@/features/task-timeline/task-timeline";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { parsePlanRows } from "@/lib/plan-rows";
import { hasServerProposalPlanFence } from "@/lib/proposal-plan-draft";
import {
  avatarInitial,
  avatarToneClass,
  type DeskThreadLetter,
  isSystemThreadMessage,
  type LetterDiscrepancy,
} from "@/lib/thread-tree";

export { isSystemThreadMessage } from "@/lib/thread-tree";

const THREAD_CARD_CONTENT_VISIBILITY_CLS =
  "[content-visibility:auto] [contain-intrinsic-size:auto_120px]";
const THREAD_OBSOLETE_CONTENT_VISIBILITY_CLS =
  "[content-visibility:auto] [contain-intrinsic-size:auto_40px]";

function ObsoleteThreadRow({
  letter,
  depth,
  deferOffscreen,
  setRowRef,
  onToggleObsolete,
}: {
  letter: DeskThreadLetter;
  depth: number;
  deferOffscreen?: boolean;
  setRowRef: (el: HTMLDivElement | null) => void;
  onToggleObsolete: (id: number) => void;
}) {
  const t = useT();
  return (
    <div
      ref={setRowRef}
      data-obsolete="true"
      className={deferOffscreen ? THREAD_OBSOLETE_CONTENT_VISIBILITY_CLS : undefined}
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
            {t("thread.obsolete")}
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
  onVerifyMessage?: (msg: DeskThreadLetter) => void;
  onUseMessageInPlan?: (msg: DeskThreadLetter) => void;
  onDisputeMessage?: (msg: DeskThreadLetter) => void;
}

function ThreadMessageHeaderMeta({
  letter,
  depth,
  isObsolete,
  parentLetter,
  onToggleObsolete,
}: Pick<
  ThreadMessageHeaderProps,
  "letter" | "depth" | "isObsolete" | "parentLetter" | "onToggleObsolete"
>) {
  const t = useT();
  return (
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
      <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground/80 tabular-nums">
        {letter.timeLabel} · #{letter.id}
      </span>
      {letter.channelLabel && (
        <span
          className="hidden @[380px]/thread:inline-flex truncate items-center rounded-md border border-border/60 bg-surface-subtle/60 px-1.5 py-0 text-[10px] font-medium text-muted-foreground"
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
          {t("thread.private")}
        </Badge>
      )}
      {isObsolete && (
        <button
          type="button"
          onClick={() => onToggleObsolete(letter.id)}
          title={t("thread.collapseObsolete")}
          className="inline-flex shrink-0 items-center gap-0.5 rounded border border-dashed border-border-subtle px-1.5 py-0 text-[10px] text-muted-foreground hover:text-foreground cursor-pointer"
        >
          {t("thread.obsolete")}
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
  );
}

function ThreadMessageHeaderActions({
  letter,
  replies,
  flatOrder,
  isFolded,
  isExternalAI,
  hasMoreActions,
  onToggleFold,
  onReply,
  onQuote,
  onVerifyMessage,
  onUseMessageInPlan,
  onDisputeMessage,
}: Pick<
  ThreadMessageHeaderProps,
  | "letter"
  | "replies"
  | "flatOrder"
  | "isFolded"
  | "isExternalAI"
  | "onToggleFold"
  | "onReply"
  | "onQuote"
  | "onVerifyMessage"
  | "onUseMessageInPlan"
  | "onDisputeMessage"
> & { hasMoreActions: boolean }) {
  const t = useT();
  return (
    <div
      className={cn(
        "flex items-center gap-0.5 shrink-0 transition-opacity group-hover/msg:opacity-100 focus-within:opacity-100",
        isExternalAI ? "opacity-60" : "opacity-0",
      )}
    >
      {!flatOrder && replies > 0 && (
        <button
          type="button"
          onClick={() => onToggleFold(letter.id)}
          className="inline-flex items-center gap-0.5 rounded-md px-1 py-0.5 text-[10.5px] text-muted-foreground hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
          title={isFolded ? t("thread.expandReplies") : t("thread.collapseThread")}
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
        className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
        title={t("thread.reply")}
      >
        <Reply className="size-3.5" />
      </button>
      <button
        type="button"
        onClick={() => onQuote(letter)}
        className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
        title={t("thread.quote")}
      >
        <Quote className="size-3.5" />
      </button>
      {hasMoreActions && (
        <Menu>
          <MenuTrigger
            render={
              <button
                type="button"
                aria-label={t("thread.actionsAria")}
                className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
              >
                <MoreHorizontal className="size-3.5" />
              </button>
            }
          />
          <MenuContent align="end" className="w-[200px]">
            {onVerifyMessage && (
              <MenuItem onClick={() => onVerifyMessage(letter)}>
                <ShieldCheck className="size-3.5 text-muted-foreground" />
                <span>{t("thread.verify")}</span>
              </MenuItem>
            )}
            {onUseMessageInPlan && (
              <MenuItem onClick={() => onUseMessageInPlan(letter)}>
                <ListPlus className="size-3.5 text-muted-foreground" />
                <span>{t("thread.useInPlan")}</span>
              </MenuItem>
            )}
            {onDisputeMessage && (
              <MenuItem
                onClick={() => onDisputeMessage(letter)}
                className="text-danger-fg focus:text-danger-fg"
              >
                <Flag className="size-3.5" />
                <span>{t("thread.dispute")}</span>
              </MenuItem>
            )}
          </MenuContent>
        </Menu>
      )}
    </div>
  );
}

function ThreadMessageHeader(props: ThreadMessageHeaderProps) {
  const isSystemMessage = isSystemThreadMessage(props.letter);
  const hasMoreActions =
    !isSystemMessage &&
    !props.isObsolete &&
    Boolean(
      props.onVerifyMessage ||
        props.onUseMessageInPlan ||
        props.onDisputeMessage,
    );
  return (
    <div className="mb-1 flex items-center justify-between gap-2 min-w-0">
      <ThreadMessageHeaderMeta
        letter={props.letter}
        depth={props.depth}
        isObsolete={props.isObsolete}
        parentLetter={props.parentLetter}
        onToggleObsolete={props.onToggleObsolete}
      />
      <ThreadMessageHeaderActions
        letter={props.letter}
        replies={props.replies}
        flatOrder={props.flatOrder}
        isFolded={props.isFolded}
        isExternalAI={props.isExternalAI}
        hasMoreActions={hasMoreActions}
        onToggleFold={props.onToggleFold}
        onReply={props.onReply}
        onQuote={props.onQuote}
        onVerifyMessage={props.onVerifyMessage}
        onUseMessageInPlan={props.onUseMessageInPlan}
        onDisputeMessage={props.onDisputeMessage}
      />
    </div>
  );
}

function ThreadMessageBody({
  letter,
  timelineLetterId,
  escalationLetterId,
  isObsolete,
  onOpenDiscrepancy,
}: {
  letter: DeskThreadLetter;
  timelineLetterId?: number;
  escalationLetterId?: number;
  isObsolete: boolean;
  onOpenDiscrepancy?: (discrepancy: LetterDiscrepancy) => void;
}) {
  const t = useT();
  const planRows = React.useMemo(() => parsePlanRows(letter.body), [letter.body]);

  return (
    <div
      className={cn(
        "pl-6.5 space-y-2",
        isObsolete &&
          "text-muted-foreground [&_p]:line-through [&_p]:decoration-muted-foreground/45",
      )}
    >
      {letter.id === escalationLetterId ? (
        <button
          type="button"
          className="cursor-pointer text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
          onClick={(event) => {
            const root = event.currentTarget.closest("[data-sheet-id]");
            const card = root?.querySelector<HTMLElement>(
              "[data-agent-escalation-card]",
            );
            card?.scrollIntoView({ behavior: "smooth", block: "nearest" });
          }}
        >
          {t("thread.jumpToEscalation")}
        </button>
      ) : letter.id === timelineLetterId ? (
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
          {t("thread.jumpToProposal")}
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

export interface ThreadMessageCardProps {
  letter: DeskThreadLetter;
  depth: number;
  replies: number;
  rowIdx?: number;
  showTaskLink?: boolean;
  deferOffscreen?: boolean;
  taskCode: string;
  taskTitle?: string;
  timelineLetterId?: number;
  escalationLetterId?: number;
  flatOrder: boolean;
  isTarget: boolean;
  isFolded: boolean;
  isObsoleteExpanded: boolean;
  parentLetter?: DeskThreadLetter;
  setRowRef?: (el: HTMLDivElement | null) => void;
  onRegisterRowRef?: (id: number, el: HTMLDivElement | null) => void;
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

export const ThreadMessageCard = React.memo(function ThreadMessageCard(
  props: ThreadMessageCardProps,
) {
  const {
    letter, depth, replies, rowIdx, showTaskLink, deferOffscreen, taskCode, taskTitle,
    timelineLetterId, escalationLetterId, flatOrder, isTarget, isFolded, isObsoleteExpanded,
    parentLetter, setRowRef, onRegisterRowRef, onToggleFold, onToggleObsolete, onReply, onQuote,
    onOpenTask, onOpenDiscrepancy, onVerifyMessage, onUseMessageInPlan, onDisputeMessage,
  } = props;
  const isExternalAI = letter.senderKind === "external_ai";
  const isObsolete = Boolean(letter.obsolete);
  const shouldShowTaskLink = showTaskLink ?? rowIdx === 0;
  const handleRowRef = React.useCallback(
    (el: HTMLDivElement | null) => {
      setRowRef?.(el);
      onRegisterRowRef?.(letter.id, el);
    },
    [setRowRef, onRegisterRowRef, letter.id],
  );

  if (isObsolete && !isObsoleteExpanded) {
    return (
      <ObsoleteThreadRow
        letter={letter}
        depth={depth}
        deferOffscreen={deferOffscreen}
        setRowRef={handleRowRef}
        onToggleObsolete={onToggleObsolete}
      />
    );
  }

  return (
    <>
      <div
        ref={handleRowRef}
        data-obsolete={isObsolete ? "true" : undefined}
        style={
          depth > 0 ? { marginLeft: `${Math.min(depth, 3) * 12}px` } : undefined
        }
        className={cn(
          "group/msg relative rounded-xl border border-border/60 px-4 py-3 transition-colors",
          deferOffscreen && THREAD_CARD_CONTENT_VISIBILITY_CLS,
          isObsolete
            ? "bg-surface-subtle/25 opacity-80"
            : letter.senderKind === "human" || letter.sender === "Вы" || letter.sender === "You"
              ? "bg-surface-subtle/35"
              : "bg-surface",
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
          onVerifyMessage={onVerifyMessage}
          onUseMessageInPlan={onUseMessageInPlan}
          onDisputeMessage={onDisputeMessage}
        />

        <ThreadMessageBody
          letter={letter}
          timelineLetterId={timelineLetterId}
          escalationLetterId={escalationLetterId}
          isObsolete={isObsolete}
          onOpenDiscrepancy={onOpenDiscrepancy}
        />
      </div>

      {shouldShowTaskLink && onOpenTask && taskTitle && (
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
});

import * as React from "react";
import {
  ArrowDown,
  ArrowUp,
  CornerDownRight,
  MessagesSquare,
  X,
} from "lucide-react";
import { Kbd } from "@/components/ui/kbd";
import { Tabs, TabsList, TabsTab } from "@/components/ui/tabs";
import { resolveCurrentActorSender, useCurrentUserSnapshot } from "@/api/desk/capabilities";
import { cn } from "@/lib/cn";
import { useLocale, useT, type Locale } from "@/lib/i18n";
import {
  avatarInitial,
  avatarToneClass,
  buildThreadTree,
  defaultReplyTarget,
  formatQuoteMarkdown,
  pluralMessages,
  threadParticipants,
  type DeskThreadLetter,
  type LetterDiscrepancy,
} from "@/lib/thread-tree";
import { ThreadMessageCard } from "./thread-message-card";

function ThreadAvatarStack({
  senders,
  max = 3,
}: {
  senders: string[];
  max?: number;
}) {
  if (senders.length === 0) return null;
  return (
    <span
      className="inline-flex items-center -space-x-1.5 shrink-0"
      aria-hidden="true"
    >
      {senders.slice(0, max).map((s) => (
        <span
          key={s}
          title={s}
          className={cn(
            "inline-flex size-4.5 items-center justify-center rounded-full border text-[9.5px] font-semibold ring-1 ring-surface",
            avatarToneClass(s),
          )}
        >
          {avatarInitial(s)}
        </span>
      ))}
    </span>
  );
}

type ThreadStreamProps = {
  taskCode: string;
  taskTitle?: string;
  timelineLetterId?: number;
  escalationLetterId?: number;
  letters: DeskThreadLetter[];
  replyTargetId: number | null;
  onSelectReplyTarget: (id: number | null) => void;
  onQuoteLetter: (quoteMd: string, letterId: number) => void;
  onOpenTask?: () => void;
  onOpenDiscrepancy?: (discrepancy: LetterDiscrepancy) => void;
  onVerifyMessage?: (msg: DeskThreadLetter) => void;
  onUseMessageInPlan?: (msg: DeskThreadLetter) => void;
  onDisputeMessage?: (msg: DeskThreadLetter) => void;
  composerRef?: React.RefObject<HTMLTextAreaElement | null>;
};

export const THREAD_CONTENT_VISIBILITY_THRESHOLD = 20;

function useThreadStreamModel({
  letters, timelineLetterId, replyTargetId, onSelectReplyTarget, onQuoteLetter, composerRef,
}: ThreadStreamProps) {
  const [flatOrder, setFlatOrder] = React.useState(false);
  const [collapsed, setCollapsed] = React.useState<Set<number>>(() => new Set());
  const [expandedObsolete, setExpandedObsolete] = React.useState<Set<number>>(() => new Set());
  const msgRefs = React.useRef<Map<number, HTMLDivElement>>(new Map());

  const letterById = React.useMemo(
    () => new Map(letters.map((l) => [l.id, l])),
    [letters],
  );
  const sourceLetter = React.useMemo(
    () => (timelineLetterId ? letterById.get(timelineLetterId) : undefined),
    [letterById, timelineLetterId],
  );
  const discussionLetters = React.useMemo(
    () => (timelineLetterId ? letters.filter((l) => l.id !== timelineLetterId) : letters),
    [letters, timelineLetterId],
  );
  const rows = React.useMemo(
    () => buildThreadTree(discussionLetters, flatOrder, collapsed),
    [discussionLetters, flatOrder, collapsed],
  );
  const participants = React.useMemo(
    () => threadParticipants(discussionLetters),
    [discussionLetters],
  );

  const currentUser = useCurrentUserSnapshot();
  const currentActorSender = React.useMemo(
    () => (currentUser ? resolveCurrentActorSender() : resolveCurrentActorSender()),
    [currentUser],
  );
  const activeTarget =
    replyTargetId !== null
      ? discussionLetters.find((l) => l.id === replyTargetId)
      : defaultReplyTarget(letters, currentActorSender);

  const toggleFold = React.useCallback((id: number) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const toggleObsolete = React.useCallback((id: number) => {
    setExpandedObsolete((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const registerRowRef = React.useCallback((id: number, el: HTMLDivElement | null) => {
    if (el) msgRefs.current.set(id, el);
    else msgRefs.current.delete(id);
  }, []);

  const scrollToLetter = React.useCallback((id: number) => {
    const el = msgRefs.current.get(id);
    if (el) el.scrollIntoView({ behavior: "smooth", block: "center" });
  }, []);

  const handleQuote = React.useCallback(
    (letter: DeskThreadLetter) => {
      onSelectReplyTarget(letter.id);
      onQuoteLetter(formatQuoteMarkdown(letter.sender, letter.body), letter.id);
      requestAnimationFrame(() => composerRef?.current?.focus());
    },
    [onSelectReplyTarget, onQuoteLetter, composerRef],
  );

  const handleReplyClick = React.useCallback(
    (letter: DeskThreadLetter) => {
      onSelectReplyTarget(letter.id);
      requestAnimationFrame(() => composerRef?.current?.focus());
    },
    [onSelectReplyTarget, composerRef],
  );

  return {
    flatOrder, setFlatOrder, collapsed, expandedObsolete, letterById,
    sourceLetter, discussionLetters, rows, participants, activeTarget,
    toggleFold, toggleObsolete, registerRowRef, scrollToLetter, handleQuote, handleReplyClick,
  };
}

type ThreadStreamModel = ReturnType<typeof useThreadStreamModel>;

function ThreadStreamHeader({ model }: { model: ThreadStreamModel }) {
  const {
    discussionLetters,
    participants,
    scrollToLetter,
    flatOrder,
    setFlatOrder,
  } = model;
  const [locale] = useLocale();
  const t = useT();
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
      <div className="flex items-center gap-2 min-w-0">
        <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          <MessagesSquare className="size-3.5" />
          {pluralMessages(discussionLetters.length, locale)}
        </span>
        <ThreadAvatarStack senders={participants} />
        {discussionLetters.length >= 2 && (
          <button
            type="button"
            onClick={() =>
              scrollToLetter(discussionLetters[discussionLetters.length - 1].id)
            }
            className="hidden @[440px]/thread:inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-surface-subtle hover:text-foreground transition-colors cursor-pointer"
          >
            <span>{t("thread.toLatest")}</span>
            <ArrowDown className="size-3" />
          </button>
        )}
      </div>

      {discussionLetters.length >= 2 && (
        <Tabs
          value={flatOrder ? "flat" : "tree"}
          onValueChange={(v) => setFlatOrder(v === "flat")}
        >
          <TabsList>
            <TabsTab value="tree" className="px-2 py-0.5 text-[11px]">
              {t("thread.byBranch")}
            </TabsTab>
            <TabsTab value="flat" className="px-2 py-0.5 text-[11px]">
              {t("thread.byTime")}
            </TabsTab>
          </TabsList>
        </Tabs>
      )}
    </div>
  );
}

function ThreadMessageList({
  model,
  props,
}: {
  model: ThreadStreamModel;
  props: ThreadStreamProps;
}) {
  const {
    rows, flatOrder, activeTarget, collapsed, expandedObsolete, letterById,
    registerRowRef, toggleFold, toggleObsolete, handleReplyClick, handleQuote,
  } = model;
  const {
    taskCode, taskTitle, timelineLetterId, escalationLetterId, replyTargetId,
    onOpenTask, onOpenDiscrepancy, onVerifyMessage, onUseMessageInPlan, onDisputeMessage,
  } = props;
  const isLongThread = rows.length >= THREAD_CONTENT_VISIBILITY_THRESHOLD;
  return (
    <div className="space-y-2.5">
      {rows.map(({ letter, depth, replies }, rowIdx) => (
        <ThreadMessageCard
          key={letter.id}
          letter={letter}
          depth={depth}
          replies={replies}
          showTaskLink={rowIdx === 0}
          deferOffscreen={isLongThread}
          taskCode={taskCode}
          taskTitle={taskTitle}
          timelineLetterId={timelineLetterId}
          escalationLetterId={escalationLetterId}
          flatOrder={flatOrder}
          isTarget={activeTarget?.id === letter.id && replyTargetId !== null}
          isFolded={collapsed.has(letter.id)}
          isObsoleteExpanded={expandedObsolete.has(letter.id)}
          parentLetter={letter.parent ? letterById.get(letter.parent) : undefined}
          onRegisterRowRef={registerRowRef}
          onToggleFold={toggleFold}
          onToggleObsolete={toggleObsolete}
          onReply={handleReplyClick}
          onQuote={handleQuote}
          onOpenTask={onOpenTask}
          onOpenDiscrepancy={onOpenDiscrepancy}
          onVerifyMessage={onVerifyMessage}
          onUseMessageInPlan={onUseMessageInPlan}
          onDisputeMessage={onDisputeMessage}
        />
      ))}
    </div>
  );
}

/**
 * Clean, borderless threaded message stream with subtle vertical branch connectors,
 * branch/chronological toggle, folding, per-message reply/quote, and optional task milestone link.
 */
export function ThreadStream(props: ThreadStreamProps) {
  const t = useT();
  const model = useThreadStreamModel(props);
  const { letters } = props;
  const { discussionLetters, sourceLetter } = model;

  if (letters.length === 0) {
    return (
      <div className="rounded-xl border border-dashed border-border-subtle px-4 py-5 text-center text-[12px] text-muted-foreground">
        {t("thread.empty")}
      </div>
    );
  }

  // If the only letter is the task's original proposal, EntityProvenanceFooter already displays it
  // in one calm bottom provenance line — render nothing here (zero empty stub card!).
  if (discussionLetters.length === 0 && sourceLetter) {
    return null;
  }

  return (
    <section className="@container/thread space-y-2.5">
      <ThreadStreamHeader model={model} />
      <ThreadMessageList model={model} props={props} />
    </section>
  );
}

export type ReplySendResult = void | boolean | Promise<boolean | void>;

function isPromiseLike<T>(value: unknown): value is PromiseLike<T> {
  return (
    (typeof value === "object" || typeof value === "function") &&
    value !== null &&
    typeof (value as { then?: unknown }).then === "function"
  );
}

/** Dispatches a reply and clears the draft only after confirmed success (`true`), keeping newer edits. */
export function submitReplyDraft(params: {
  draft: string;
  targetLetterId?: number;
  isBusy?: boolean;
  hasMissingTarget?: boolean;
  onSendReply: (text: string, targetLetterId?: number) => ReplySendResult;
  onDraftChange: (updater: string | ((prev: string) => string)) => void;
  onPendingChange?: (pending: boolean) => void;
}): boolean | Promise<boolean> {
  const { draft, targetLetterId, isBusy, hasMissingTarget, onSendReply, onDraftChange, onPendingChange } = params;
  const trimmed = draft.trim();
  if (!trimmed || isBusy || hasMissingTarget) return false;
  const clearIfUnchanged = () => onDraftChange((prev) => (prev === draft ? "" : prev));
  try {
    const outcome = onSendReply(trimmed, targetLetterId);
    if (isPromiseLike<boolean | void>(outcome)) {
      onPendingChange?.(true);
      return Promise.resolve(outcome)
        .then((ok) => (ok === true ? (clearIfUnchanged(), true) : false))
        .catch(() => false)
        .finally(() => onPendingChange?.(false));
    }
    if (outcome === true) {
      clearIfUnchanged();
      return true;
    }
    return false;
  } catch {
    return false;
  }
}

type StickyReplyComposerProps = {
  taskCode: string;
  topicTitle: string;
  letters: DeskThreadLetter[];
  replyTargetId: number | null;
  onSelectReplyTarget: (id: number | null) => void;
  draft: string;
  onDraftChange: (updater: string | ((prev: string) => string)) => void;
  onSendReply: (text: string, targetLetterId?: number) => ReplySendResult;
  isMutating?: boolean;
  composerRef?: React.RefObject<HTMLTextAreaElement | null>;
  topSlot?: React.ReactNode;
  onClose?: () => void;
};

const MISSING_REPLY_TARGET_LABEL: Partial<Record<Locale, (id: number) => string>> = {
  ru: (id) => `Письмо #${id} не найдено в этом обсуждении`,
  en: (id) => `Message #${id} is no longer in this thread`,
};

function ReplyRecipient({
  activeTarget,
  topicTitle,
  replyTargetId,
  isMissingTarget,
  onSelectReplyTarget,
  onClose,
}: Pick<StickyReplyComposerProps, "topicTitle" | "replyTargetId" | "onSelectReplyTarget" | "onClose"> & {
  activeTarget?: DeskThreadLetter;
  isMissingTarget: boolean;
}) {
  const [locale] = useLocale();
  const t = useT();
  const missingTargetLabel =
    replyTargetId !== null
      ? (MISSING_REPLY_TARGET_LABEL[locale] ?? MISSING_REPLY_TARGET_LABEL.en!)(replyTargetId)
      : "";
  const senderLabel = activeTarget?.sender || "Vernier";
  return (
    <div className="flex items-center justify-between gap-2 text-[12px]">
      {isMissingTarget ? (
        <div data-missing-reply-target={String(replyTargetId)} className="flex items-center gap-2 min-w-0 text-warning-fg">
          <span className="inline-flex size-4.5 shrink-0 items-center justify-center rounded-full border border-warning-border bg-warning-bg text-[9.5px] font-semibold">
            !
          </span>
          <span className="truncate font-medium">{missingTargetLabel}</span>
        </div>
      ) : (
        <div className="flex items-center gap-2 min-w-0">
          <span
            className={cn(
              "inline-flex size-4.5 shrink-0 items-center justify-center rounded-full border text-[9.5px] font-semibold",
              avatarToneClass(senderLabel),
            )}
          >
            {avatarInitial(senderLabel)}
          </span>
          <span className="font-medium text-foreground shrink-0">{senderLabel}</span>
          <span className="truncate text-muted-foreground">
            {replyTargetId !== null && activeTarget ? t("thread.replyToNum", { id: activeTarget.id }) : topicTitle}
          </span>
        </div>
      )}

      <div className="flex items-center gap-1 shrink-0">
        {replyTargetId !== null && (
          <button
            type="button"
            onClick={() => onSelectReplyTarget(null)}
            className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-surface-subtle hover:text-foreground cursor-pointer"
          >
            <span>{t("thread.toThread")}</span>
            <X className="size-3" />
          </button>
        )}
        {onClose && (
          <button
            type="button"
            onClick={onClose}
            title={t("thread.collapseEsc")}
            aria-label={t("thread.collapseAria")}
            className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-subtle hover:text-foreground transition-colors cursor-pointer"
          >
            <X className="size-3.5" />
          </button>
        )}
      </div>
    </div>
  );
}

function ReplyEditor({
  composerRef,
  draft,
  onDraftChange,
  onClose,
  taskCode,
  isMutating,
  submitDisabled,
  onSubmit,
}: Pick<StickyReplyComposerProps, "composerRef" | "draft" | "onDraftChange" | "onClose" | "taskCode" | "isMutating"> & {
  submitDisabled?: boolean;
  onSubmit: (event: React.FormEvent) => void;
}) {
  const t = useT();
  const isDisabled = Boolean(isMutating || submitDisabled || !draft.trim());
  return (
    <div className="flex items-end gap-2 rounded-xl border border-border bg-surface-subtle/50 px-3 py-1.5 focus-within:border-border-strong focus-within:bg-surface transition-colors">
      <textarea
        ref={composerRef}
        rows={draft.includes("\n") ? Math.min(4, draft.split("\n").length) : 1}
        value={draft}
        onChange={(e) => onDraftChange(e.target.value)}
        onKeyDown={(e) => {
          if ((e.metaKey || e.ctrlKey) && e.key === "Enter" && !isDisabled) {
            e.preventDefault();
            onSubmit(e);
          } else if (e.key === "Escape" && onClose) {
            e.preventDefault();
            onClose();
          }
        }}
        placeholder={t("thread.replyPlaceholder", { code: taskCode })}
        className="min-h-[26px] max-h-[120px] flex-1 resize-none bg-transparent py-1 text-[13px] leading-snug text-foreground placeholder:text-muted-foreground focus:outline-none"
      />
      <button
        type="submit"
        disabled={isDisabled}
        title={t("thread.sendShortcut")}
        aria-label={t("thread.sendAria")}
        className="inline-flex size-7 shrink-0 items-center justify-center rounded-full border border-foreground/24 bg-surface-subtle text-foreground transition-all hover:border-foreground/38 hover:bg-surface-hover disabled:opacity-35 cursor-pointer disabled:cursor-default"
      >
        <ArrowUp className="size-3.5 stroke-[2.25]" />
      </button>
    </div>
  );
}

/** Bottom-docked persistent reply composer. */
export function StickyReplyComposer({
  taskCode,
  topicTitle,
  letters,
  replyTargetId,
  onSelectReplyTarget,
  draft,
  onDraftChange,
  onSendReply,
  isMutating,
  composerRef,
  topSlot,
  onClose,
}: StickyReplyComposerProps) {
  const t = useT();
  const currentUser = useCurrentUserSnapshot();
  const currentActorSender = React.useMemo(
    () => (currentUser ? resolveCurrentActorSender() : resolveCurrentActorSender()),
    [currentUser],
  );
  const [isSending, setIsSending] = React.useState(false);
  const sendingRef = React.useRef(false);
  const mountedRef = React.useRef(true);
  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const matchedTarget = replyTargetId !== null ? letters.find((l) => l.id === replyTargetId) : undefined;
  const isMissingTarget = replyTargetId !== null && !matchedTarget;
  const activeTarget = replyTargetId !== null ? matchedTarget : defaultReplyTarget(letters, currentActorSender);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    void submitReplyDraft({
      draft,
      targetLetterId: activeTarget?.id,
      isBusy: Boolean(isMutating || sendingRef.current),
      hasMissingTarget: isMissingTarget,
      onSendReply,
      onDraftChange,
      onPendingChange: (pending) => {
        sendingRef.current = pending;
        if (mountedRef.current) setIsSending(pending);
      },
    });
  };

  return (
    <div className="shrink-0 border-t border-border-subtle bg-surface/95 backdrop-blur-md">
      {topSlot && <div className="border-b border-border-subtle px-5 py-2">{topSlot}</div>}
      <form onSubmit={handleSubmit} className="mx-auto max-w-[740px] px-5 py-2.5 space-y-1.5">
        <ReplyRecipient
          activeTarget={activeTarget}
          topicTitle={topicTitle}
          replyTargetId={replyTargetId}
          isMissingTarget={isMissingTarget}
          onSelectReplyTarget={onSelectReplyTarget}
          onClose={onClose}
        />
        <ReplyEditor
          composerRef={composerRef}
          draft={draft}
          onDraftChange={onDraftChange}
          onClose={onClose}
          taskCode={taskCode}
          isMutating={Boolean(isMutating || isSending)}
          submitDisabled={isMissingTarget}
          onSubmit={handleSubmit}
        />
        {/* Privacy & shortcut hint */}
        <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
          <span className="inline-flex items-center gap-1">
            <CornerDownRight className="size-3" />
            {t("thread.localNote")}
          </span>
          <span className="hidden sm:inline-flex items-center gap-1">
            <Kbd>⌘↵</Kbd> {t("thread.sendHint")}
          </span>
        </div>
      </form>
    </div>
  );
}

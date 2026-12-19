import { AnimatePresence, motion } from "motion/react";
import { Layers, MessageSquareQuote, RotateCcw, Trash2, X } from "lucide-react";
import { Editable } from "@/components/dice/editable";
import { Button } from "@/components/ui/button";
import { StickyReplyComposer } from "@/features/inbox/thread-stream";
import { cn } from "@/lib/cn";
import { computeEntityProgress } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";
import type { DeskPaneProps } from "./pane-props";
import { DeskPaneFooter } from "./desk-pane-footer";

type PaneRemarkItem = SlidingDeskState["remarksByCode"][string][number];

function DeskRemarkItemRow({
  rm,
  onJumpToCode,
  onPromoteToSpec,
  onRemove,
  onUpdate,
}: {
  rm: PaneRemarkItem;
  onJumpToCode: (filePath: string, lineNum?: number) => void;
  onPromoteToSpec: () => void;
  onRemove: () => void;
  onUpdate: (value: string) => void;
}) {
  return (
    <div className="rounded-xl border border-border-subtle bg-surface px-3 py-2 space-y-1">
      <div className="flex items-center justify-between gap-2">
        {rm.source === "code" && rm.filePath ? (
          <button
            type="button"
            onClick={() => onJumpToCode(rm.filePath!, rm.lineNum)}
            title={`Перейти к ${rm.anchor} в диффе`}
            className="truncate font-mono text-[11px] text-l1-fg underline decoration-l1-border underline-offset-2 hover:text-foreground cursor-pointer text-left"
          >
            {rm.anchor}
          </button>
        ) : (
          <span
            className={cn(
              "truncate text-[11px]",
              rm.source === "code"
                ? "font-mono text-l1-fg"
                : "italic text-muted-foreground",
            )}
          >
            {rm.source === "code" ? rm.anchor : `«${rm.anchor}»`}
          </span>
        )}
        <div className="flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            onClick={onPromoteToSpec}
            className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/70 px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground hover:border-l2-border hover:bg-l2-bg/50 hover:text-l2-fg transition-colors cursor-pointer"
            title="Создать черновик критерия OpenSpec из этого замечания"
          >
            <Layers className="size-2.5" />
            <span>В критерий OpenSpec</span>
          </button>
          <button
            type="button"
            onClick={onRemove}
            className="text-muted-foreground hover:text-danger-fg cursor-pointer shrink-0"
            aria-label="Удалить замечание"
          >
            <Trash2 className="size-3" />
          </button>
        </div>
      </div>
      <Editable value={rm.note} onSave={onUpdate} className="text-[12px]" />
    </div>
  );
}

type PaneActionsProps = { props: SlidingDeskProps; state: SlidingDeskState; pane: DeskPaneProps };

type DrawerProps = PaneActionsProps & { sheetEntity: NonNullable<DeskPaneProps["sheetEntity"]> };

function renderRemarksDrawer({ props, state, pane, sheetEntity, sheetRemarks }:
  DrawerProps & { sheetRemarks: PaneRemarkItem[] },
) {
  const { sheet } = pane;
  const {
    setRemarksSheetId, setReturnTargetCode, setDiffFocusByCode,
    handlePromoteRemarkToSpec, removeRemark, updateRemark,
  } = state;
  return (
    <motion.div
      key={`remarks-drawer-${sheet.id}`}
      initial={{ height: 0, opacity: 0 }}
      animate={{ height: "auto", opacity: 1 }}
      exit={{ height: 0, opacity: 0 }}
      transition={{ duration: 0.16, ease: [0.22, 1, 0.36, 1] }}
      className="shrink-0 overflow-hidden border-t border-info-border/70 bg-surface-subtle/55"
    >
      <div className="px-3.5 py-2.5 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-info-fg">
            <MessageSquareQuote className="size-3.5" />
            Замечания · {sheetEntity.code} ({sheetRemarks.length})
          </span>
          <div className="flex items-center gap-1.5">
            {sheetEntity.inboxItem && (
              <Button
                variant="primary"
                size="xs"
                onClick={() => {
                  setRemarksSheetId(null);
                  setReturnTargetCode(sheetEntity.code);
                }}
              >
                <RotateCcw className="size-3" />
                Вернуть с замечаниями
              </Button>
            )}
            <button
              type="button"
              onClick={() => setRemarksSheetId(null)}
              className="rounded-md p-1 text-muted-foreground hover:bg-surface-hover hover:text-foreground cursor-pointer"
              aria-label="Свернуть замечания"
            >
              <X className="size-3.5" />
            </button>
          </div>
        </div>
        <ScrollFade
          fadeSize={16}
          className="max-h-44 space-y-1.5 overflow-y-auto pr-0.5"
        >
          {sheetRemarks.map((rm) => (
            <DeskRemarkItemRow
              key={rm.id}
              rm={rm}
              onJumpToCode={(filePath, lineNum) => {
                setDiffFocusByCode((prev) => ({
                  ...prev,
                  [sheetEntity.code]: {
                    filePath,
                    lineNum,
                    seq: (prev[sheetEntity.code]?.seq ?? 0) + 1,
                  },
                }));
                props.onStackDiffSheet(sheetEntity.code, sheet.id);
              }}
              onPromoteToSpec={() =>
                void handlePromoteRemarkToSpec(sheetEntity, rm)
              }
              onRemove={() => removeRemark(sheetEntity.code, rm.id)}
              onUpdate={(v) => updateRemark(sheetEntity.code, rm.id, v)}
            />
          ))}
        </ScrollFade>
      </div>
    </motion.div>
  );
}

function renderComposerDrawer({ props, state, pane, sheetEntity }: DrawerProps) {
  const { sheet } = pane;
  const {
    replyTargetId, setReplyTargetId, replyDrafts, setReplyTextFor,
    handleSendReplyFor, setComposerSheetId, composerRef,
  } = state;
  return (
    <motion.div
      key={`composer-drawer-${sheet.id}`}
      initial={{ height: 0, opacity: 0 }}
      animate={{ height: "auto", opacity: 1 }}
      exit={{ height: 0, opacity: 0 }}
      transition={{ duration: 0.16, ease: [0.22, 1, 0.36, 1] }}
      className="shrink-0 overflow-hidden border-t border-border bg-surface"
    >
      <StickyReplyComposer
        taskCode={sheetEntity.code}
        topicTitle={sheetEntity.title}
        letters={sheetEntity.letters}
        replyTargetId={replyTargetId}
        onSelectReplyTarget={setReplyTargetId}
        draft={replyDrafts[sheetEntity.code] ?? ""}
        onDraftChange={(next) =>
          setReplyTextFor(sheetEntity.code, next)
        }
        onSendReply={(text, targetId) =>
          handleSendReplyFor(sheetEntity, text, targetId)
        }
        onClose={() => setComposerSheetId(null)}
        isMutating={props.isMutating}
        composerRef={composerRef}
      />
    </motion.div>
  );
}

export function DeskPaneActions({ props, state, pane }: PaneActionsProps) {
  const { entities, sheets } = props;
  const { composerSheetId, remarksSheetId, remarksByCode } = state;
  const { sheet, sheetEntity } = pane;
  const sheetRemarks = sheetEntity
    ? remarksByCode[sheetEntity.code] ?? []
    : [];
  const showRemarks =
    Boolean(sheetEntity) &&
    sheetRemarks.length > 0 &&
    remarksSheetId === sheet.id &&
    composerSheetId !== sheet.id;
  const showComposer =
    Boolean(sheetEntity) &&
    sheetEntity?.kind !== "group" &&
    composerSheetId === sheet.id;
  const diffAlreadyOpen = Boolean(
    sheetEntity &&
      sheets.some((s) => s.id === `diff:${sheetEntity.code}`),
  );
  const specAlreadyOpen = Boolean(
    sheetEntity &&
      sheets.some((s) => s.id === `spec:${sheetEntity.code}`),
  );
  const hasSpecContent = Boolean(
    sheetEntity &&
      (sheetEntity.openspecFiles.length > 0 ||
        sheetEntity.parts.length > 0),
  );
  const groupProg =
    sheetEntity?.kind === "group"
      ? computeEntityProgress(sheetEntity, entities)
      : null;
  const actions = { sheetRemarks, showComposer, diffAlreadyOpen, specAlreadyOpen, hasSpecContent, groupProg };

  return (
    <>
      <AnimatePresence initial={false}>
        {showRemarks && sheetEntity && renderRemarksDrawer({ props, state, pane, sheetEntity, sheetRemarks })}
        {showComposer && sheetEntity && renderComposerDrawer({ props, state, pane, sheetEntity })}
      </AnimatePresence>

      <DeskPaneFooter props={props} state={state} pane={pane} actions={actions} />
    </>
  );
}

import {
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  CornerDownRight,
  Pencil,
  RotateCcw,
  Send,
  Trash2,
} from "lucide-react";
import * as React from "react";
import type {
  EditableHunkNoteStatus,
  OperatorHunkNote,
  PromoteOperatorHunkNoteInput,
} from "@/api/desk/hunk-notes";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import type { DiffHunkNotesLabels } from "./diff-hunk-notes-labels";
import type { HunkNoteTreeNode } from "./diff-hunk-notes-model";

export interface HunkNoteThreadActions {
  onReply: (parentNote: OperatorHunkNote, body: string) => Promise<void>;
  onUpdate: (
    noteId: number,
    input: { body?: string; status?: EditableHunkNoteStatus },
  ) => Promise<void>;
  onDelete: (noteId: number) => Promise<void>;
  onPromote: (
    note: OperatorHunkNote,
    input: PromoteOperatorHunkNoteInput,
  ) => Promise<void>;
  onJumpToLocation: (filePath: string, lineNum?: number) => void;
  resolveJumpLine: (note: OperatorHunkNote) => number | undefined;
  activeRequestId?: number;
  activeCommitSha?: string;
  isBusy: boolean;
}

type NoteEditorMode = "idle" | "reply" | "edit" | "promote";

function formatNoteTime(iso: string): string {
  if (!iso) return "";
  const date = new Date(iso);
  return Number.isNaN(date.getTime())
    ? iso
    : date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

function shortOid(oid?: string): string {
  return oid ? oid.slice(0, 7) : "";
}

function NoteBadges({ note, labels }: { note: OperatorHunkNote; labels: DiffHunkNotesLabels }) {
  const staleTitle =
    note.blob_oid || note.current_blob_oid
      ? `${labels.staleTooltip} (${shortOid(note.blob_oid) || "?"} -> ${shortOid(note.current_blob_oid) || "?"})`
      : labels.staleTooltip;
  return (
    <div className="flex flex-wrap items-center gap-1">
      {note.stale && (
        <Badge variant="warning" mono data-hunk-note-stale="true" title={staleTitle}>
          <AlertTriangle className="size-2.5" aria-hidden="true" />
          {labels.staleBadge}
        </Badge>
      )}
      {note.status === "resolved" && (
        <Badge variant="neutral" mono data-hunk-note-status="resolved">
          {labels.resolvedBadge}
        </Badge>
      )}
      {note.status === "promoted" && (
        <Badge variant="success" mono data-hunk-note-status="promoted">
          {labels.promotedBadge}
        </Badge>
      )}
    </div>
  );
}

function PromoteConfirmDrawer({
  note, defaultLine, targetRequestId, activeCommitSha, labels, isBusy, onCancel, onConfirm,
}: {
  note: OperatorHunkNote;
  defaultLine?: number;
  targetRequestId?: number;
  activeCommitSha?: string;
  labels: DiffHunkNotesLabels;
  isBusy: boolean;
  onCancel: () => void;
  onConfirm: (input: PromoteOperatorHunkNoteInput) => Promise<void>;
}) {
  const [body, setBody] = React.useState(note.body);
  const [lineInput, setLineInput] = React.useState(
    defaultLine && defaultLine > 0 ? String(defaultLine) : "1",
  );
  const canPromote = Boolean(targetRequestId && targetRequestId > 0 && body.trim());

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canPromote || isBusy) return;
    const parsedLine = Number.parseInt(lineInput, 10);
    await onConfirm({
      request_id: targetRequestId,
      line_number: Number.isInteger(parsedLine) && parsedLine > 0 ? parsedLine : 1,
      line_key: note.line_key || undefined,
      commit_sha: activeCommitSha || undefined,
      body: body.trim(),
    });
  };

  return (
    <form
      onSubmit={(e) => void handleSubmit(e)}
      data-hunk-note-promote-confirm={note.id}
      className="mt-2 space-y-2 rounded-lg border border-warning-border bg-warning-bg/35 p-2.5"
    >
      <div className="space-y-0.5">
        <div className="text-[11.5px] font-semibold text-foreground">{labels.promoteConfirmTitle}</div>
        <p className="text-[11px] leading-snug text-foreground-secondary">{labels.promoteConfirmWarning}</p>
      </div>
      {!targetRequestId && (
        <p data-hunk-note-promote-missing-request="true" className="text-[11px] font-medium text-warning-fg">
          {labels.promoteNoRequestHint}
        </p>
      )}
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_88px]">
        <label className="space-y-1">
          <span className="block text-[10.5px] font-medium text-muted-foreground">{labels.promoteBodyLabel}</span>
          <textarea
            value={body}
            onInput={(e) => setBody(e.currentTarget.value)}
            onChange={(e) => setBody(e.target.value)}
            rows={2}
            data-hunk-note-promote-body={note.id}
            className="w-full rounded-md border border-border bg-surface px-2 py-1.5 text-xs text-foreground outline-none focus:border-primary"
          />
        </label>
        <label className="space-y-1">
          <span className="block text-[10.5px] font-medium text-muted-foreground">{labels.promoteLineLabel}</span>
          <input
            type="number"
            min={1}
            value={lineInput}
            onInput={(e) => setLineInput(e.currentTarget.value)}
            onChange={(e) => setLineInput(e.target.value)}
            data-hunk-note-promote-line={note.id}
            className="h-8 w-full rounded-md border border-border bg-surface px-2 font-mono text-xs text-foreground outline-none focus:border-primary"
          />
        </label>
      </div>
      <div className="flex items-center justify-end gap-1.5">
        <Button size="xs" variant="ghost" onClick={onCancel} disabled={isBusy}>{labels.cancelAction}</Button>
        <Button
          type="submit" size="xs" variant="primary" disabled={!canPromote || isBusy}
          data-hunk-note-promote-submit={note.id}
        >
          <Send className="size-3" aria-hidden="true" />
          {labels.promoteConfirmSubmit}
        </Button>
      </div>
    </form>
  );
}

function InlineNoteForm({
  initialValue, placeholder, submitLabel, cancelLabel, dataAttr, isBusy, onSubmit, onCancel,
}: {
  initialValue: string;
  placeholder: string;
  submitLabel: string;
  cancelLabel: string;
  dataAttr: string;
  isBusy: boolean;
  onSubmit: (value: string) => Promise<void>;
  onCancel: () => void;
}) {
  const [text, setText] = React.useState(initialValue);
  const handleFormSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = text.trim();
    if (!cleaned || isBusy) return;
    await onSubmit(cleaned);
  };

  return (
    <form onSubmit={(e) => void handleFormSubmit(e)} data-hunk-note-form={dataAttr} className="mt-2 space-y-1.5">
      <textarea
        value={text}
        onInput={(e) => setText(e.currentTarget.value)}
        onChange={(e) => setText(e.target.value)}
        placeholder={placeholder}
        rows={2}
        className="w-full rounded-md border border-border bg-surface px-2 py-1.5 text-xs text-foreground outline-none focus:border-primary"
      />
      <div className="flex items-center justify-end gap-1.5">
        <Button size="xs" variant="ghost" onClick={onCancel} disabled={isBusy}>{cancelLabel}</Button>
        <Button type="submit" size="xs" variant="primary" disabled={!text.trim() || isBusy} data-hunk-note-form-submit={dataAttr}>
          {submitLabel}
        </Button>
      </div>
    </form>
  );
}

function HunkNoteActionBar({
  note, labels, isBusy, onToggleMode, onToggleStatus, onDelete,
}: {
  note: OperatorHunkNote;
  labels: DiffHunkNotesLabels;
  isBusy: boolean;
  onToggleMode: (target: Exclude<NoteEditorMode, "idle">) => void;
  onToggleStatus: () => void;
  onDelete: () => void;
}) {
  const isPromoted = note.status === "promoted";
  const btnCls =
    "inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-surface-subtle hover:text-foreground cursor-pointer disabled:opacity-45";
  return (
    <div className="mt-2 flex flex-wrap items-center gap-1">
      <button type="button" data-hunk-note-reply={note.id} disabled={isBusy} onClick={() => onToggleMode("reply")} className={btnCls}>
        <CornerDownRight className="size-3" aria-hidden="true" />
        {labels.replyAction}
      </button>
      {!isPromoted && (
        <>
          <button type="button" data-hunk-note-edit={note.id} disabled={isBusy} onClick={() => onToggleMode("edit")} className={btnCls}>
            <Pencil className="size-3" aria-hidden="true" />
            {labels.editAction}
          </button>
          <button type="button" data-hunk-note-toggle-status={note.id} disabled={isBusy} onClick={onToggleStatus} className={btnCls}>
            {note.status === "resolved" ? (
              <><RotateCcw className="size-3" aria-hidden="true" />{labels.reopenAction}</>
            ) : (
              <><CheckCircle2 className="size-3" aria-hidden="true" />{labels.resolveAction}</>
            )}
          </button>
          <button
            type="button" data-hunk-note-promote={note.id} disabled={isBusy}
            onClick={() => onToggleMode("promote")}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-info-fg hover:bg-info-bg/60 cursor-pointer disabled:opacity-45"
          >
            <Send className="size-3" aria-hidden="true" />
            {labels.promoteAction}
          </button>
        </>
      )}
      <button
        type="button" data-hunk-note-delete={note.id} disabled={isBusy} onClick={onDelete}
        className="ml-auto inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-danger-bg/60 hover:text-danger-fg cursor-pointer disabled:opacity-45"
      >
        <Trash2 className="size-3" aria-hidden="true" />
        {labels.deleteAction}
      </button>
    </div>
  );
}

function HunkNoteCardHeader({
  note, depth, jumpLine, labels, onJump,
}: {
  note: OperatorHunkNote;
  depth: number;
  jumpLine?: number;
  labels: DiffHunkNotesLabels;
  onJump: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-1.5">
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <span className="font-mono text-[11px] font-semibold text-foreground">
          {note.author_id || "operator"}
        </span>
        {note.created_at && (
          <span className="font-mono text-[10px] text-muted-foreground">
            {formatNoteTime(note.created_at)}
          </span>
        )}
        <NoteBadges note={note} labels={labels} />
      </div>
      {depth === 0 && (
        <button
          type="button" data-hunk-note-jump={note.id} onClick={onJump} title={labels.jumpToLocation}
          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground hover:bg-surface-subtle hover:text-foreground cursor-pointer"
        >
          <span>{jumpLine ? `L${jumpLine}` : labels.jumpToLocation}</span>
          <ArrowUpRight className="size-3" aria-hidden="true" />
        </button>
      )}
    </div>
  );
}

function HunkNoteModeDrawers({
  mode, note, jumpLine, targetRequestId, labels, actions, onClose,
}: {
  mode: NoteEditorMode;
  note: OperatorHunkNote;
  jumpLine?: number;
  targetRequestId?: number;
  labels: DiffHunkNotesLabels;
  actions: HunkNoteThreadActions;
  onClose: () => void;
}) {
  if (mode === "reply") {
    return (
      <InlineNoteForm
        initialValue="" placeholder={labels.replyPlaceholder} submitLabel={labels.sendReply}
        cancelLabel={labels.cancelAction} dataAttr={`reply-${note.id}`} isBusy={actions.isBusy}
        onCancel={onClose}
        onSubmit={async (replyBody) => { await actions.onReply(note, replyBody); onClose(); }}
      />
    );
  }
  if (mode === "promote" && note.status !== "promoted") {
    return (
      <PromoteConfirmDrawer
        note={note} defaultLine={jumpLine} targetRequestId={targetRequestId}
        activeCommitSha={actions.activeCommitSha} labels={labels} isBusy={actions.isBusy}
        onCancel={onClose}
        onConfirm={async (input) => { await actions.onPromote(note, input); onClose(); }}
      />
    );
  }
  return null;
}

export function HunkNoteThreadNode({
  node, labels, actions,
}: {
  node: HunkNoteTreeNode;
  labels: DiffHunkNotesLabels;
  actions: HunkNoteThreadActions;
}) {
  const { note } = node;
  const [mode, setMode] = React.useState<NoteEditorMode>("idle");
  const isPromoted = note.status === "promoted";
  const jumpLine = actions.resolveJumpLine(note);
  const targetRequestId = actions.activeRequestId ?? note.request_id;
  const toggleMode = (next: Exclude<NoteEditorMode, "idle">) =>
    setMode((curr) => (curr === next ? "idle" : next));

  const handleToggleStatus = () => {
    if (isPromoted || actions.isBusy) return;
    const status: EditableHunkNoteStatus = note.status === "resolved" ? "active" : "resolved";
    void actions.onUpdate(note.id, { status });
  };

  return (
    <div
      data-hunk-note-id={note.id} data-hunk-note-depth={node.depth}
      className={cn("space-y-1.5", node.depth > 0 && "ml-3 border-l-2 border-border-subtle pl-3")}
    >
      <div
        className={cn(
          "rounded-lg border px-2.5 py-2 text-xs transition-colors",
          note.stale
            ? "border-warning-border/80 bg-warning-bg/20"
            : note.status === "resolved"
              ? "border-border-subtle bg-surface-subtle/50 opacity-85"
              : "border-border-subtle bg-surface",
        )}
      >
        <HunkNoteCardHeader
          note={note} depth={node.depth} jumpLine={jumpLine} labels={labels}
          onJump={() => actions.onJumpToLocation(note.file_path, jumpLine)}
        />
        {mode === "edit" ? (
          <InlineNoteForm
            initialValue={note.body} placeholder={labels.notePlaceholder} submitLabel={labels.saveEdit}
            cancelLabel={labels.cancelAction} dataAttr={`edit-${note.id}`} isBusy={actions.isBusy}
            onCancel={() => setMode("idle")}
            onSubmit={async (nextBody) => { await actions.onUpdate(note.id, { body: nextBody }); setMode("idle"); }}
          />
        ) : (
          <p className="mt-1 whitespace-pre-wrap break-words text-[12px] leading-relaxed text-foreground">
            {note.body}
          </p>
        )}
        {isPromoted && note.promoted_comment_id && (
          <div data-hunk-note-promoted-comment={note.promoted_comment_id} className="mt-1.5 font-mono text-[10.5px] text-success-fg">
            {labels.promotedLinkPrefix}{note.promoted_comment_id}
          </div>
        )}
        <HunkNoteActionBar
          note={note} labels={labels} isBusy={actions.isBusy} onToggleMode={toggleMode}
          onToggleStatus={handleToggleStatus} onDelete={() => void actions.onDelete(note.id)}
        />
        <HunkNoteModeDrawers
          mode={mode} note={note} jumpLine={jumpLine} targetRequestId={targetRequestId}
          labels={labels} actions={actions} onClose={() => setMode("idle")}
        />
      </div>
      {node.replies.length > 0 && (
        <div className="space-y-1.5">
          {node.replies.map((reply) => (
            <HunkNoteThreadNode key={reply.note.id} node={reply} labels={labels} actions={actions} />
          ))}
        </div>
      )}
    </div>
  );
}

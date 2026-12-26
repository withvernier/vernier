import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Lock,
  MessageSquarePlus,
  ShieldAlert,
} from "lucide-react";
import * as React from "react";
import { resolveTaskDetailId } from "@/api/desk/detail";
import {
  type CreateOperatorHunkNoteInput,
  type EditableHunkNoteStatus,
  isHunkNotesAccessDenied,
  type OperatorHunkNote,
  type PromoteOperatorHunkNoteInput,
  useTaskHunkNoteMutations,
  useTaskHunkNotes,
} from "@/api/desk/hunk-notes";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { type EntityDiffTarget, resolveTargetBlobOid } from "@/features/stream/stream-diff-comments";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { normalizeDiffPath } from "./diff-flow-order";
import { type DiffHunkNotesLabels, getDiffHunkNotesLabels } from "./diff-hunk-notes-labels";
import {
  buildHunkNoteTree,
  computeHunkFingerprint,
  computeHunkNoteCounts,
  type DiffHunkOption,
  extractDiffFileHunks,
  filterHunkNoteThreads,
  groupThreadsByFileAndHunk,
  type HunkNoteFileGroup,
  type HunkNoteFilter,
  type HunkNoteSummaryCounts,
  resolveNoteJumpLine,
} from "./diff-hunk-notes-model";
import { HunkNoteThreadNode, type HunkNoteThreadActions } from "./diff-hunk-notes-thread";

export interface DiffHunkNotesPanelProps {
  entity: StreamEntity;
  activeTarget: EntityDiffTarget | null;
  diffFiles: readonly MockDiffFile[];
  isLive: boolean;
  activeFilePath?: string;
  onSelectLocation: (filePath: string, lineNum?: number) => void;
  locale?: Locale;
  defaultExpanded?: boolean;
  variant?: "inline" | "pocket";
  notesOverride?: readonly OperatorHunkNote[];
  className?: string;
}

function resolveHunkNotesTaskRef(entity: StreamEntity): string | null {
  return (
    resolveTaskDetailId(entity) ??
    entity.liveRef?.taskId?.trim() ??
    entity.inboxItem?.liveRef?.taskId?.trim() ??
    null
  );
}

function resolveDefaultFilePath(diffFiles: readonly MockDiffFile[], activeFilePath?: string): string {
  if (activeFilePath) {
    const clean = normalizeDiffPath(activeFilePath);
    const match = diffFiles.find((f) => normalizeDiffPath(f.filePath) === clean);
    if (match) return normalizeDiffPath(match.filePath);
  }
  return diffFiles[0] ? normalizeDiffPath(diffFiles[0].filePath) : "";
}

function HunkAnchorSelectors({
  diffFiles, filePath, hunks, selectedHunkId, labels, onFileChange, onHunkChange,
}: {
  diffFiles: readonly MockDiffFile[];
  filePath: string;
  hunks: readonly DiffHunkOption[];
  selectedHunkId: string;
  labels: DiffHunkNotesLabels;
  onFileChange: (path: string) => void;
  onHunkChange: (hunkId: string) => void;
}) {
  const fieldCls =
    "h-7 w-full rounded-md border border-border bg-surface px-2 font-mono text-[11px] text-foreground outline-none focus:border-primary";
  return (
    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
      <label className="space-y-1">
        <span className="block text-[10.5px] font-medium text-muted-foreground">{labels.fileLabel}</span>
        {diffFiles.length > 0 ? (
          <select value={filePath} onChange={(e) => onFileChange(e.target.value)} data-hunk-notes-file-select="true" className={fieldCls}>
            {diffFiles.map((file) => {
              const clean = normalizeDiffPath(file.filePath);
              return <option key={clean} value={clean}>{clean}</option>;
            })}
          </select>
        ) : (
          <input
            type="text" value={filePath}
            onInput={(e) => onFileChange(e.currentTarget.value)} onChange={(e) => onFileChange(e.target.value)}
            data-hunk-notes-file-select="true" placeholder="path/to/file.ts" className={fieldCls}
          />
        )}
      </label>
      <label className="space-y-1">
        <span className="block text-[10.5px] font-medium text-muted-foreground">{labels.hunkLabel}</span>
        <select value={selectedHunkId} onChange={(e) => onHunkChange(e.target.value)} data-hunk-notes-hunk-select="true" className={fieldCls}>
          <option value="">{labels.wholeFileHunk}</option>
          {hunks.map((hunk) => (
            <option key={hunk.id} value={hunk.id}>{hunk.hunkHeader}</option>
          ))}
        </select>
      </label>
    </div>
  );
}

function NewHunkNoteComposer({
  diffFiles, activeFilePath, activeTarget, labels, isBusy, onSubmit, onCancel,
}: {
  diffFiles: readonly MockDiffFile[];
  activeFilePath?: string;
  activeTarget: EntityDiffTarget | null;
  labels: DiffHunkNotesLabels;
  isBusy: boolean;
  onSubmit: (input: CreateOperatorHunkNoteInput) => Promise<void>;
  onCancel: () => void;
}) {
  const [filePath, setFilePath] = React.useState(() => resolveDefaultFilePath(diffFiles, activeFilePath));
  const selectedFile = React.useMemo(
    () => diffFiles.find((f) => normalizeDiffPath(f.filePath) === filePath),
    [diffFiles, filePath],
  );
  const hunks = React.useMemo<DiffHunkOption[]>(
    () => (selectedFile ? extractDiffFileHunks(selectedFile) : []),
    [selectedFile],
  );
  const [selectedHunkId, setSelectedHunkId] = React.useState<string>(() => hunks[0]?.id ?? "");
  const [body, setBody] = React.useState("");

  React.useEffect(() => {
    if (!filePath && diffFiles.length > 0) setFilePath(resolveDefaultFilePath(diffFiles, activeFilePath));
  }, [diffFiles, activeFilePath, filePath]);

  React.useEffect(() => {
    if (hunks.length === 0) setSelectedHunkId("");
    else if (!hunks.some((h) => h.id === selectedHunkId)) setSelectedHunkId(hunks[0].id);
  }, [hunks, selectedHunkId]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleanedBody = body.trim();
    const cleanedPath = normalizeDiffPath(filePath);
    if (!cleanedBody || !cleanedPath || isBusy) return;
    const chosenHunk = hunks.find((h) => h.id === selectedHunkId);
    const fingerprint = chosenHunk ? await computeHunkFingerprint(chosenHunk.contextText) : "";
    await onSubmit({
      part: activeTarget?.partKey || undefined,
      request_id: activeTarget?.requestId || undefined,
      tree_sha: activeTarget?.treeSha || undefined,
      repo: activeTarget?.repo || undefined,
      file_path: cleanedPath,
      blob_oid: resolveTargetBlobOid(activeTarget, cleanedPath),
      hunk_header: chosenHunk?.hunkHeader || undefined,
      hunk_fingerprint: fingerprint || undefined,
      line_key: chosenHunk?.lineKey || undefined,
      body: cleanedBody,
    });
    setBody("");
  };

  return (
    <form onSubmit={(e) => void handleSubmit(e)} data-hunk-notes-composer="true" className="space-y-2 rounded-lg border border-border bg-surface p-2.5">
      <HunkAnchorSelectors
        diffFiles={diffFiles} filePath={filePath} hunks={hunks} selectedHunkId={selectedHunkId}
        labels={labels} onFileChange={setFilePath} onHunkChange={setSelectedHunkId}
      />
      <textarea
        value={body} onInput={(e) => setBody(e.currentTarget.value)} onChange={(e) => setBody(e.target.value)}
        placeholder={labels.notePlaceholder} rows={2} data-hunk-notes-body-input="true"
        className="w-full rounded-md border border-border bg-surface px-2 py-1.5 text-xs text-foreground outline-none focus:border-primary"
      />
      <div className="flex items-center justify-end gap-1.5">
        <Button size="xs" variant="ghost" onClick={onCancel} disabled={isBusy}>{labels.cancelAction}</Button>
        <Button type="submit" size="xs" variant="primary" disabled={!body.trim() || !filePath.trim() || isBusy} data-hunk-notes-submit="true">
          {labels.saveNote}
        </Button>
      </div>
    </form>
  );
}

function HunkNotesFilterBar({
  filter, counts, labels, onChange,
}: {
  filter: HunkNoteFilter;
  counts: HunkNoteSummaryCounts;
  labels: DiffHunkNotesLabels;
  onChange: (next: HunkNoteFilter) => void;
}) {
  const chips: Array<{ id: HunkNoteFilter; label: string; count: number }> = [
    { id: "all", label: labels.filterAll, count: counts.total },
    { id: "active", label: labels.filterActive, count: counts.active },
    { id: "stale", label: labels.filterStale, count: counts.stale },
    { id: "resolved", label: labels.filterResolved, count: counts.resolved },
    { id: "promoted", label: labels.filterPromoted, count: counts.promoted },
  ];
  return (
    <div role="group" aria-label={labels.panelTitle} className="flex flex-wrap items-center gap-1">
      {chips.map((chip) => (
        <button
          key={chip.id} type="button" data-hunk-notes-filter={chip.id} aria-pressed={filter === chip.id}
          disabled={chip.id !== "all" && chip.count === 0} onClick={() => onChange(chip.id)}
          className={cn(
            "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-default",
            filter === chip.id
              ? "border-border-strong bg-surface text-foreground"
              : "border-border-subtle bg-surface-subtle/50 text-muted-foreground hover:text-foreground",
          )}
        >
          <span>{chip.label}</span>
          <span className="font-mono text-[10px] tabular-nums">{chip.count}</span>
        </button>
      ))}
    </div>
  );
}

function HunkNotesPanelHeader({
  expanded, counts, labels, canCreate, onToggleExpanded, onOpenComposer,
}: {
  expanded: boolean;
  counts: HunkNoteSummaryCounts;
  labels: DiffHunkNotesLabels;
  canCreate: boolean;
  onToggleExpanded: () => void;
  onOpenComposer: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-1.5 sm:px-5">
      <button
        type="button" aria-expanded={expanded} data-toggle-hunk-notes="true" onClick={onToggleExpanded}
        className="flex min-w-0 items-center gap-1.5 text-left text-xs font-medium text-foreground hover:text-foreground/80 cursor-pointer"
      >
        {expanded ? (
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        ) : (
          <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        )}
        <Lock className="size-3.5 shrink-0 text-info-fg" aria-hidden="true" />
        <span className="truncate">{labels.panelTitle}</span>
        <Badge variant="info" mono data-hunk-notes-confidentiality="private">{labels.privateBadge}</Badge>
        {counts.total > 0 && <Badge variant="neutral" mono data-hunk-notes-count={counts.total}>{counts.total}</Badge>}
        {counts.stale > 0 && (
          <Badge variant="warning" mono data-hunk-notes-stale-count={counts.stale} title={labels.staleTooltip}>
            <AlertTriangle className="size-2.5" aria-hidden="true" />
            {counts.stale} {labels.staleBadge}
          </Badge>
        )}
      </button>
      {canCreate && (
        <Button size="xs" variant="outline" data-hunk-notes-new="true" onClick={onOpenComposer}>
          <MessageSquarePlus className="size-3" aria-hidden="true" />
          {labels.newNoteAction}
        </Button>
      )}
    </div>
  );
}

function HunkNotesFileGroupList({
  fileGroups, labels, actions,
}: {
  fileGroups: readonly HunkNoteFileGroup[];
  labels: DiffHunkNotesLabels;
  actions: HunkNoteThreadActions;
}) {
  return (
    <div className="space-y-3">
      {fileGroups.map((fileGroup) => (
        <div key={fileGroup.filePath} data-hunk-notes-file={fileGroup.filePath} className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <span className="truncate font-mono text-[11px] font-semibold text-foreground-secondary">
              {fileGroup.filePath}
            </span>
            {fileGroup.staleCount > 0 && (
              <Badge variant="warning" mono>{fileGroup.staleCount} {labels.staleBadge}</Badge>
            )}
          </div>
          {fileGroup.hunks.map((hunkGroup) => (
            <div key={`${fileGroup.filePath}:${hunkGroup.hunkKey}`} className="space-y-1.5">
              {hunkGroup.hunkHeader && (
                <div className="truncate rounded bg-surface-subtle px-2 py-0.5 font-mono text-[10.5px] text-muted-foreground">
                  {hunkGroup.hunkHeader}
                </div>
              )}
              {hunkGroup.threads.map((thread) => (
                <HunkNoteThreadNode key={thread.note.id} node={thread} labels={labels} actions={actions} />
              ))}
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}

function useDiffHunkNotesController({
  taskRef, activeTarget, diffFiles, isLive, notesOverride, labels, onSelectLocation,
}: {
  taskRef: string | null;
  activeTarget: EntityDiffTarget | null;
  diffFiles: readonly MockDiffFile[];
  isLive: boolean;
  notesOverride?: readonly OperatorHunkNote[];
  labels: DiffHunkNotesLabels;
  onSelectLocation: (filePath: string, lineNum?: number) => void;
}) {
  const [filter, setFilter] = React.useState<HunkNoteFilter>("all");
  const [actionError, setActionError] = React.useState<string | null>(null);
  const query = useTaskHunkNotes(
    taskRef,
    { part: activeTarget?.partKey },
    { enabled: notesOverride === undefined && isLive && Boolean(taskRef) },
  );
  const mutations = useTaskHunkNoteMutations(taskRef);
  const accessDenied = notesOverride === undefined && isHunkNotesAccessDenied(query.error);
  const notes = React.useMemo<readonly OperatorHunkNote[]>(
    () => notesOverride ?? query.data?.notes ?? [],
    [notesOverride, query.data?.notes],
  );
  const counts = React.useMemo(() => computeHunkNoteCounts(notes), [notes]);
  const tree = React.useMemo(() => buildHunkNoteTree(notes), [notes]);
  const visibleThreads = React.useMemo(() => filterHunkNoteThreads(tree, filter), [tree, filter]);
  const fileGroups = React.useMemo(() => groupThreadsByFileAndHunk(visibleThreads), [visibleThreads]);
  const isBusy =
    mutations.createNote.isPending || mutations.updateNote.isPending ||
    mutations.deleteNote.isPending || mutations.promoteNote.isPending;

  const runMutation = React.useCallback(
    async (fn: () => Promise<unknown>): Promise<boolean> => {
      setActionError(null);
      try {
        await fn();
        return true;
      } catch (err) {
        setActionError(err instanceof Error && err.message.trim() ? err.message : labels.errorGeneric);
        return false;
      }
    },
    [labels.errorGeneric],
  );

  const threadActions: HunkNoteThreadActions = {
    onReply: async (parentNote, body) => {
      await runMutation(() => mutations.createNote.mutateAsync({ parent_note_id: parentNote.id, body }));
    },
    onUpdate: async (noteId, input: { body?: string; status?: EditableHunkNoteStatus }) => {
      await runMutation(() => mutations.updateNote.mutateAsync({ noteId, input }));
    },
    onDelete: async (noteId) => { await runMutation(() => mutations.deleteNote.mutateAsync(noteId)); },
    onPromote: async (note, input: PromoteOperatorHunkNoteInput) => {
      await runMutation(() => mutations.promoteNote.mutateAsync({ noteId: note.id, input }));
    },
    onJumpToLocation: onSelectLocation,
    resolveJumpLine: (note) => resolveNoteJumpLine(note, diffFiles),
    activeRequestId: activeTarget?.requestId,
    activeCommitSha: activeTarget?.head,
    isBusy,
  };

  return {
    filter, setFilter, actionError, accessDenied, counts, fileGroups, isBusy, threadActions,
    isLoading: query.isLoading && notesOverride === undefined,
    createRootNote: (input: CreateOperatorHunkNoteInput) => runMutation(() => mutations.createNote.mutateAsync(input)),
  };
}

function HunkNotesPanelBody({
  ctrl, diffFiles, activeFilePath, activeTarget, composerOpen, onCloseComposer, labels,
  variant = "inline", canCreate = false, onOpenComposer,
}: {
  ctrl: ReturnType<typeof useDiffHunkNotesController>;
  diffFiles: readonly MockDiffFile[];
  activeFilePath?: string;
  activeTarget: EntityDiffTarget | null;
  composerOpen: boolean;
  onCloseComposer: () => void;
  labels: DiffHunkNotesLabels;
  variant?: "inline" | "pocket";
  canCreate?: boolean;
  onOpenComposer?: () => void;
}) {
  const isPocket = variant === "pocket";
  return (
    <div
      data-hunk-notes-body="true"
      className={cn(
        "space-y-2.5",
        !isPocket && "max-h-[38vh] overflow-y-auto border-t border-border-subtle px-4 py-2.5 sm:px-5",
      )}
    >
      {isPocket ? (
        canCreate && !composerOpen && onOpenComposer && (
          <div className="flex items-center justify-end">
            <Button size="xs" variant="outline" data-hunk-notes-new="true" onClick={onOpenComposer}>
              <MessageSquarePlus className="size-3" aria-hidden="true" />
              {labels.newNoteAction}
            </Button>
          </div>
        )
      ) : (
        <p className="text-[11px] text-muted-foreground">{labels.privateHint}</p>
      )}
      {ctrl.accessDenied ? (
        <div data-hunk-notes-access-denied="true" className="flex items-center gap-2 rounded-lg border border-warning-border bg-warning-bg/40 px-2.5 py-2 text-xs text-warning-fg">
          <ShieldAlert className="size-3.5 shrink-0" aria-hidden="true" />
          <span>{labels.accessDenied}</span>
        </div>
      ) : (
        <>
          {ctrl.actionError && (
            <div role="alert" data-hunk-notes-error="true" className="rounded-lg border border-danger-border bg-danger-bg/50 px-2.5 py-1.5 text-xs text-danger-fg">
              {ctrl.actionError}
            </div>
          )}
          {composerOpen && (
            <NewHunkNoteComposer
              diffFiles={diffFiles} activeFilePath={activeFilePath} activeTarget={activeTarget}
              labels={labels} isBusy={ctrl.isBusy} onCancel={onCloseComposer}
              onSubmit={async (input) => { if (await ctrl.createRootNote(input)) onCloseComposer(); }}
            />
          )}
          {ctrl.counts.total > 0 && (
            <HunkNotesFilterBar filter={ctrl.filter} counts={ctrl.counts} labels={labels} onChange={ctrl.setFilter} />
          )}
          {ctrl.isLoading ? (
            <p className="text-xs text-muted-foreground">{labels.loadingLabel}</p>
          ) : ctrl.fileGroups.length === 0 ? (
            <p data-hunk-notes-empty="true" className="text-xs text-muted-foreground">
              {ctrl.counts.total === 0 ? labels.emptyState : labels.emptyFiltered}
            </p>
          ) : (
            <HunkNotesFileGroupList fileGroups={ctrl.fileGroups} labels={labels} actions={ctrl.threadActions} />
          )}
        </>
      )}
    </div>
  );
}

export function DiffHunkNotesPanel({
  entity, activeTarget, diffFiles, isLive, activeFilePath, onSelectLocation,
  locale: localeProp, defaultExpanded = false, variant = "inline", notesOverride, className,
}: DiffHunkNotesPanelProps) {
  const [ctxLocale] = useLocale();
  const labels = getDiffHunkNotesLabels(localeProp ?? ctxLocale);
  const taskRef = resolveHunkNotesTaskRef(entity);
  const [expanded, setExpanded] = React.useState(defaultExpanded);
  const [composerOpen, setComposerOpen] = React.useState(false);

  const ctrl = useDiffHunkNotesController({
    taskRef, activeTarget, diffFiles, isLive, notesOverride, labels, onSelectLocation,
  });

  if (!taskRef && notesOverride === undefined) return null;

  const canCreate = !ctrl.accessDenied && Boolean(taskRef) && isLive;
  const isPocket = variant === "pocket";

  if (isPocket) {
    return (
      <section
        aria-label={labels.panelAriaLabel}
        data-diff-hunk-notes-panel="true"
        data-hunk-notes-variant="pocket"
        className={cn("min-w-0", className)}
      >
        <HunkNotesPanelBody
          ctrl={ctrl} diffFiles={diffFiles} activeFilePath={activeFilePath} activeTarget={activeTarget}
          composerOpen={composerOpen} onCloseComposer={() => setComposerOpen(false)} labels={labels}
          variant="pocket" canCreate={canCreate} onOpenComposer={() => setComposerOpen(true)}
        />
      </section>
    );
  }

  return (
    <section
      aria-label={labels.panelAriaLabel} data-diff-hunk-notes-panel="true" data-hunk-notes-variant="inline"
      className={cn("shrink-0 border-b border-border-subtle bg-surface-subtle/30", className)}
    >
      <HunkNotesPanelHeader
        expanded={expanded} counts={ctrl.counts} labels={labels}
        canCreate={canCreate}
        onToggleExpanded={() => setExpanded((prev) => !prev)}
        onOpenComposer={() => { setExpanded(true); setComposerOpen(true); }}
      />
      {expanded && (
        <HunkNotesPanelBody
          ctrl={ctrl} diffFiles={diffFiles} activeFilePath={activeFilePath} activeTarget={activeTarget}
          composerOpen={composerOpen} onCloseComposer={() => setComposerOpen(false)} labels={labels}
        />
      )}
    </section>
  );
}

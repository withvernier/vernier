import { Check, ChevronDown, CodeXml, Copy, ExternalLink, Lock, LockOpen, RotateCw, Square } from "lucide-react";
import * as React from "react";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import {
  isRunHeld,
  openInEditorWithHold,
  readPreferredEditor,
  releaseRunHold,
  useRunHoldStoreVersion,
  writePreferredEditor,
} from "@/api/desk/hold";
import { postWorkspace, useGetCoordinatorStatus } from "@/api/generated/desk";
import type {
  WorkspaceAction,
  WorkspaceEditor,
  WorkspaceResponse,
  WorkspaceRow,
} from "@/api/generated/model";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "@/components/ui/menu";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { LiveDiffButton, LiveDiffDrawer, type LiveDiffTarget } from "@/features/coordinator/live-diff-drawer";
import { useLocale } from "@/lib/i18n";
import { formatTaskKey } from "@/lib/task-prefix";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { workspaceLabels } from "./workspace-labels";
import { WorkspaceMacActions } from "./workspace-mac";

const feedbackMs = 1500;

export function previewLink(
  port: number | undefined,
  deskHost: string,
  allowLoopback = true,
) {
  if (!allowLoopback) return undefined;
  const normalizedHost = deskHost.trim().toLowerCase();
  if (
    normalizedHost &&
    normalizedHost !== "127.0.0.1" &&
    normalizedHost !== "localhost" &&
    normalizedHost !== "::1" &&
    normalizedHost !== "[::1]"
  ) {
    return undefined;
  }
  if (!port || !Number.isInteger(port) || port < 1 || port > 65535)
    return undefined;
  const host = normalizedHost === "127.0.0.1" ? "localhost" : "127.0.0.1";
  return "http://" + host + ":" + port + "/";
}

export function buildRemoteCheckoutCommand(branch: string): string {
  const clean = branch.trim();
  if (!clean) return "git fetch";
  return `git fetch && git checkout ${clean}`;
}

export function AgentWorkspace({ task }: { task: number }) {
  const [locale] = useLocale();
  const [open, setOpen] = React.useState(false);
  const [diffTarget, setDiffTarget] = React.useState<LiveDiffTarget | null>(null);
  const trigger = React.useRef<HTMLButtonElement>(null);
  const t = workspaceLabels[locale];
  return (
    <>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger
          render={
            <Button
              ref={trigger}
              variant="ghost"
              size="icon-sm"
              title={t.title + " · " + t.open}
              aria-label={t.open}
              data-agent-workspace
            >
              <CodeXml className="size-4" />
            </Button>
          }
        />
        <PopoverContent
          side="bottom"
          align="end"
          sideOffset={6}
          className="w-[min(360px,calc(100vw-24px))] overflow-hidden rounded-2xl p-0 shadow-2xl"
        >
          <ScrollFade
            fadeSize={18}
            className="max-h-[min(75vh,var(--available-height))] overflow-y-auto overscroll-contain"
          >
            <WorkspacePanel key={task} task={task} onOpenDiff={(target) => {
              setOpen(false);
              setDiffTarget(target);
            }} />
          </ScrollFade>
        </PopoverContent>
      </Popover>
      <LiveDiffDrawer target={diffTarget} onClose={() => setDiffTarget(null)} finalFocus={trigger} />
    </>
  );
}

type Action = Omit<WorkspaceAction, "task">;

export type WorkspaceOpened = {
  run: number;
  kind: "editor" | "mac";
  id: string;
};

type WorkspaceViewProps = {
  data?: WorkspaceResponse;
  editor?: WorkspaceEditor;
  editors: WorkspaceEditor[];
  busy: boolean;
  error: string;
  opened?: WorkspaceOpened;
  localToolsEnabled?: boolean;
  renderLiveDiff?: (row: WorkspaceRow) => React.ReactNode;
  perform: (action: Action) => Promise<void>;
  onReleaseHold?: (row: WorkspaceRow) => Promise<void>;
  select: (id: string) => void;
};

function selectVisibleEditors(data: WorkspaceResponse | undefined) {
  const allEditors = data?.editors ?? [];
  return data?.macTools?.length && allEditors.length > 1
    ? allEditors.filter((e) => e.id !== "folder")
    : allEditors;
}

function useWorkspace(task: number): WorkspaceViewProps {
  const [data, setData] = React.useState<WorkspaceResponse>();
  const [preferred, prefer] = React.useState(readPreferredEditor);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const [opened, setOpened] = React.useState<WorkspaceOpened>();
  const sequence = React.useRef(0);
  const rowsRef = React.useRef<WorkspaceRow[] | undefined>(undefined);
  rowsRef.current = data?.rows;
  const editors = selectVisibleEditors(data);
  const editor = editors.find((e) => e.id === preferred) ?? editors[0];
  const perform = React.useCallback(
    async (action: Action, quiet = false) => {
      const seq = ++sequence.current;
      if (!quiet) { setBusy(true); setError(""); setOpened(undefined); }
      try {
        if (action.action === "editor" && action.run && action.editor) {
          const row = rowsRef.current?.find((r) => r.run === action.run);
          const res = await openInEditorWithHold({
            taskNumber: task, taskCode: formatTaskKey(task), part: row?.part,
            runId: action.run, branch: row?.branch, editorId: action.editor,
            file: action.file, line: action.line, alreadyHeld: Boolean(row?.holdActive),
          });
          if (seq !== sequence.current) return;
          setData(res.workspace);
          setOpened({ run: action.run, kind: "editor", id: action.editor });
          return;
        }
        const result = await postWorkspace({ ...action, task });
        if (seq !== sequence.current) return;
        setData(result);
        if (action.action === "mac" && action.editor && result.macTools?.some((t) => t.id === action.editor)) {
          setOpened({ run: action.run ?? 0, kind: "mac", id: action.editor });
        }
      } catch (err) {
        if (seq === sequence.current) setError(err instanceof Error ? err.message : String(err));
      } finally {
        if (seq === sequence.current) setBusy(false);
      }
    },
    [task],
  );
  const onReleaseHold = React.useCallback(async (row: WorkspaceRow) => {
    const seq = ++sequence.current;
    setBusy(true); setError("");
    try {
      await releaseRunHold({ taskCode: formatTaskKey(task), part: row.part, runId: row.run });
      const result = await postWorkspace({ action: "list", task });
      if (seq === sequence.current) setData(result);
    } catch (err) {
      if (seq === sequence.current) setError(err instanceof Error ? err.message : String(err));
    } finally {
      if (seq === sequence.current) setBusy(false);
    }
  }, [task]);
  React.useEffect(() => {
    void perform({ action: "list" });
    return () => {
      sequence.current++;
    };
  }, [perform]);
  React.useEffect(() => {
    if (!opened) return;
    const id = setTimeout(() => setOpened(undefined), feedbackMs);
    return () => clearTimeout(id);
  }, [opened]);
  React.useEffect(() => {
    if (!data || busy || error) return;
    const states = (data.rows ?? []).flatMap((r) => [r.state.status, r.comparison.status]);
    if (!states.some((s) => s === "starting" || s === "ready")) return;
    const id = setTimeout(
      () => void perform({ action: "list" }, true),
      states.includes("starting") ? 900 : 8000,
    );
    return () => clearTimeout(id);
  }, [data, busy, error, perform]);

  return {
    data, editor, editors, busy, error, opened, perform, onReleaseHold,
    select: (id: string) => { prefer(id); writePreferredEditor(id); setOpened(undefined); },
  };
}

export function WorkspacePanel({ task, onOpenDiff }: {
  task: number;
  onOpenDiff?: (target: LiveDiffTarget) => void;
}) {
  const workspace = useWorkspace(task);
  const status = useGetCoordinatorStatus({
    query: { enabled: !!onOpenDiff && !!workspace.data?.rows?.length, retry: false, staleTime: 10_000 },
  });
  return <WorkspacePanelView {...workspace} renderLiveDiff={(row) => {
    if (!onOpenDiff || row.blocked || !row.head) return null;
    const dispatch = status.data?.dispatches?.find((d) => d.work_run_id === row.run && d.branch === row.branch);
    if (!dispatch) return null;
    return <LiveDiffButton onClick={() => onOpenDiff({ dispatchId: dispatch.id, label: row.branch, taskCode: formatTaskKey(task), partKey: row.part, runId: row.run })} />;
  }} />;
}

export function WorkspacePanelView({
  data, editor, editors, busy, error, opened, localToolsEnabled, renderLiveDiff, perform, onReleaseHold, select,
}: WorkspaceViewProps) {
  const [locale] = useLocale();
  useRunHoldStoreVersion();
  const capabilities = useServerCapabilitiesSnapshot();
  const allowLocalTools =
    localToolsEnabled ??
    (capabilities.mode !== "remote" && capabilities.local_workspace_tools);
  const t = workspaceLabels[locale];
  const rows = data?.rows ?? [];
  const header = rows.length > 1 ? `${t.title} · ${rows.length}` : t.title;
  return (
    <section className="space-y-2.5 p-3.5 text-xs text-foreground" aria-busy={busy}>
      <div className="text-[11px] font-medium text-muted-foreground">{header}</div>
      {error && (
        <p role="alert" className="break-words text-danger-fg">
          {error}
        </p>
      )}
      {!data && !error && <p className="text-muted-foreground">{t.loading}</p>}
      {data && !rows.length && <p className="text-muted-foreground">{t.empty}</p>}
      {rows.map((row, index) => (
        <WorktreeItem
          key={row.run}
          row={row}
          first={index === 0}
          tools={data?.macTools ?? []}
          editor={editor}
          editors={editors}
          opened={opened}
          busy={busy}
          perform={perform}
          onReleaseHold={onReleaseHold}
          select={select}
          configured={Boolean(data?.preview)}
          allowLocalTools={allowLocalTools}
          liveDiff={renderLiveDiff?.(row)}
        />
      ))}
      {allowLocalTools && data?.configError && (
        <p role="alert" className="break-words text-[11px] text-warning-fg">
          {t.invalid} <code>~/.vernier/workspace.yaml</code>
        </p>
      )}
    </section>
  );
}

function EditorSplitButton({
  editor,
  editors,
  busy,
  isOpened,
  onOpen,
  onSelect,
}: {
  editor: WorkspaceEditor;
  editors: WorkspaceEditor[];
  busy: boolean;
  isOpened: boolean;
  onOpen: () => void;
  onSelect: (id: string) => void;
}) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  const label = editor.id === "folder" ? editor.name : `${t.openIn} ${editor.name}`;
  return (
    <div
      data-editor-split
      className="inline-flex w-full items-stretch overflow-hidden rounded-lg bg-primary text-primary-foreground shadow-xs"
    >
      <button
        type="button"
        disabled={busy}
        data-editor-launch={editor.id}
        data-opened={isOpened ? "true" : undefined}
        onClick={onOpen}
        className="flex h-9 min-w-0 flex-1 cursor-pointer select-none items-center justify-center gap-2 px-3 text-[12.5px] font-medium transition-colors hover:bg-primary-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--ring)] disabled:pointer-events-none disabled:opacity-45"
      >
        {isOpened ? (
          <>
            <Check className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">{t.opened}</span>
          </>
        ) : (
          <>
            <CodeXml className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">{label}</span>
          </>
        )}
      </button>
      {editors.length > 1 && (
        <Menu>
          <MenuTrigger
            render={
              <button
                type="button"
                disabled={busy}
                aria-label={t.select}
                title={t.select}
                data-editor-menu-trigger
                className="flex h-9 w-8 shrink-0 cursor-pointer items-center justify-center border-l border-primary-foreground/20 transition-colors hover:bg-primary-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--ring)] disabled:pointer-events-none disabled:opacity-45"
              >
                <ChevronDown className="size-3.5" aria-hidden="true" />
              </button>
            }
          />
          <MenuContent align="end" sideOffset={6} className="min-w-[180px]">
            {editors.map((item) => (
              <MenuItem
                key={item.id}
                data-editor-option={item.id}
                onClick={() => onSelect(item.id)}
                className="justify-between"
              >
                <span className="truncate">{item.name}</span>
                {item.id === editor.id && (
                  <Check className="size-3.5 shrink-0 text-foreground" aria-hidden="true" />
                )}
              </MenuItem>
            ))}
          </MenuContent>
        </Menu>
      )}
    </div>
  );
}

function PreviewControls({
  row,
  base,
  perform,
  busy,
  configured,
}: {
  row: WorkspaceRow;
  base: boolean;
  perform: (a: Action) => Promise<void>;
  busy: boolean;
  configured: boolean;
}) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  const state = base ? row.comparison : row.state;
  const head = base ? row.targetHead : row.head;
  const available = !!head && !!row.head && !row.blocked && configured;
  const running = state.status === "ready" || state.status === "starting";
  if (!available && !running) return null;
  const link = previewLink(
    state.port,
    typeof location === "undefined" ? "" : location.hostname,
  );
  const stale = running && state.head !== head;
  const label = base ? t.compare + " " + row.target : t.preview;
  const act = (action: Action["action"]) => void perform({ action, run: row.run, base, head });
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {running ? (
        <>
          {state.status === "ready" && link && available && !stale ? (
            <a
              className="inline-flex min-w-0 flex-1 items-center gap-1 underline"
              href={link}
              rel="noreferrer"
              target="_blank"
            >
              <span className="truncate">{label}</span>
              <ExternalLink className="size-3 shrink-0" />
            </a>
          ) : (
            <span className="min-w-0 flex-1 truncate text-muted-foreground">
              {stale ? t.stale : t.loading}
            </span>
          )}
          <span className="font-mono text-[11px] text-muted-foreground">:{state.port}</span>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t.restart + " " + label}
            title={t.restart}
            disabled={busy || !available}
            onClick={() => act("restart")}
          >
            <RotateCw className="size-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t.stop + " " + label}
            title={t.stop}
            disabled={busy}
            onClick={() => act("stop")}
          >
            <Square className="size-3" />
          </Button>
        </>
      ) : (
        <>
          <Button variant="ghost" size="xs" className="max-w-full" disabled={busy} onClick={() => act("start")}>
            <span className="truncate">{label}</span>
          </Button>
          {state.status === "failed" && (
            <span role="alert" className="text-danger-fg">
              {t.failed}
            </span>
          )}
        </>
      )}
    </div>
  );
}

function WorktreeHeader({
  row,
  hasCopyPath,
  isCopied,
  busy,
  onCopyPath,
}: {
  row: WorkspaceRow;
  hasCopyPath: boolean;
  isCopied: boolean;
  busy: boolean;
  onCopyPath: () => void;
}) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  return (
    <div className="flex min-w-0 items-center gap-1.5">
      <span className="shrink-0 rounded bg-surface-subtle px-1.5 py-0.5 font-mono text-[10px] font-semibold text-foreground">
        {row.part}
      </span>
      <span className="min-w-0 truncate font-mono text-[11.5px] text-foreground" title={row.branch}>
        {row.branch}
      </span>
      {row.head && (
        <span className="ml-auto shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
          {row.head.slice(0, 7)}
        </span>
      )}
      {hasCopyPath && !!row.head && !row.blocked && (
        <button
          type="button"
          disabled={busy}
          title={t.copyPath}
          aria-label={t.copyPath}
          data-copy-path={row.run}
          data-copied={isCopied ? "true" : undefined}
          onClick={onCopyPath}
          className="inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] disabled:pointer-events-none disabled:opacity-45"
        >
          {isCopied ? (
            <Check className="size-3.5 text-success-fg" aria-hidden="true" />
          ) : (
            <Copy className="size-3.5" aria-hidden="true" />
          )}
        </button>
      )}
    </div>
  );
}

type WorktreeItemProps = {
  tools: WorkspaceEditor[];
  row: WorkspaceRow;
  first: boolean;
  editor?: WorkspaceEditor;
  editors: WorkspaceEditor[];
  opened?: WorkspaceOpened;
  busy: boolean;
  perform: (action: Action) => Promise<void>;
  onReleaseHold?: (row: WorkspaceRow) => Promise<void>;
  select: (id: string) => void;
  configured: boolean;
  allowLocalTools: boolean;
  liveDiff?: React.ReactNode;
};

function WorktreeItem({
  tools, row, first, editor, editors, opened, busy, perform, onReleaseHold, select, configured, allowLocalTools, liveDiff,
}: WorktreeItemProps) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  const hasCopyPath = allowLocalTools && tools.some((tool) => tool.id === "copy-path");
  const isCopied = opened?.run === row.run && opened.kind === "mac" && opened.id === "copy-path";
  const isEditorOpened = opened?.run === row.run && opened.kind === "editor";
  const openedMacTool = opened?.run === row.run && opened.kind === "mac" ? opened.id : undefined;
  const holdActive = isRunHeld(row.run, row.holdActive);
  return (
    <article className={first ? "space-y-2" : "space-y-2 border-t border-border-subtle pt-3"}>
      <WorktreeHeader
        row={row}
        hasCopyPath={hasCopyPath}
        isCopied={isCopied}
        busy={busy}
        onCopyPath={() => void perform({ action: "mac", run: row.run, head: row.head, editor: "copy-path" })}
      />
      {holdActive && (
        <div data-workspace-hold-active={row.run} className="flex items-center justify-between gap-2 rounded-lg border border-warning-border bg-warning-bg/50 px-2.5 py-1.5 text-[11px]">
          <span className="inline-flex items-center gap-1 font-medium text-warning-fg"><Lock className="size-3 shrink-0" />{t.holdActive}</span>
          <Button type="button" variant="outline" size="xs" data-workspace-hold-release={row.run} disabled={busy} onClick={() => void onReleaseHold?.(row)} className="h-6 px-2 text-[10.5px]">
            <LockOpen className="size-3" />{t.releaseHold}
          </Button>
        </div>
      )}
      {liveDiff}
      {!allowLocalTools ? (
        row.blocked || !row.head ? (
          <p className="text-warning-fg">{row.blocked ? t.blocked : t.missing}</p>
        ) : (
          <div data-remote-git-checkout={row.run} className="space-y-1">
            <CopyChip
              value={buildRemoteCheckoutCommand(row.branch)}
              kind="cmd"
              className="w-full justify-between"
            />
          </div>
        )
      ) : (
        <>
          {row.blocked || !row.head ? (
            <p className="text-warning-fg">{row.blocked ? t.blocked : t.missing}</p>
          ) : editor ? (
            <EditorSplitButton
              editor={editor}
              editors={editors}
              busy={busy}
              isOpened={isEditorOpened}
              onOpen={() => void perform({ action: "editor", run: row.run, head: row.head, editor: editor.id })}
              onSelect={select}
            />
          ) : (
            <p className="text-muted-foreground">{t.missing}</p>
          )}
          {!!row.head && !row.blocked && (
            <WorkspaceMacActions
              run={row.run}
              tools={tools}
              busy={busy}
              localToolsEnabled={allowLocalTools}
              openedToolId={openedMacTool}
              onChoose={(id) => void perform({ action: "mac", run: row.run, head: row.head, editor: id })}
            />
          )}
          {[false, true].map((base) => (
            <PreviewControls
              key={String(base)}
              row={row}
              base={base}
              perform={perform}
              busy={busy}
              configured={configured}
            />
          ))}
        </>
      )}
    </article>
  );
}

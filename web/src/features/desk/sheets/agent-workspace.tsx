import {
  CodeXml,
  ExternalLink,
  GitBranch,
  RefreshCw,
  RotateCw,
  Square,
} from "lucide-react";
import * as React from "react";
import { postWorkspace } from "@/api/generated/desk";
import type {
  WorkspaceAction,
  WorkspaceResponse,
  WorkspaceRow,
} from "@/api/generated/model";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { useLocale } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { workspaceLabels } from "./workspace-labels";
import { WorkspaceMacActions } from "./workspace-mac";

const preference = "vernier.workspace.editor";
function readPreference() {
  try {
    return localStorage.getItem(preference) ?? "";
  } catch {
    return "";
  }
}

export function previewLink(port: number | undefined, deskHost: string) {
  if (!port || !Number.isInteger(port) || port < 1 || port > 65535)
    return undefined;
  const host = deskHost === "127.0.0.1" ? "localhost" : "127.0.0.1";
  return "http://" + host + ":" + port + "/";
}

export function AgentWorkspace({ task }: { task: number }) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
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
          <WorkspacePanel key={task} task={task} />
        </ScrollFade>
      </PopoverContent>
    </Popover>
  );
}

type Action = Omit<WorkspaceAction, "task">;
function useWorkspace(task: number) {
  const [data, setData] = React.useState<WorkspaceResponse>();
  const [preferred, prefer] = React.useState(readPreference);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const [opened, setOpened] = React.useState<{
    run: number;
    tool: string;
    copied: boolean;
  }>();
  const sequence = React.useRef(0);
  const allEditors = data?.editors ?? [];
  const editors =
    data?.macTools?.length && allEditors.length > 1
      ? allEditors.filter((e) => e.id !== "folder")
      : allEditors;
  const editor = editors.find((e) => e.id === preferred) ?? editors[0];
  const perform = React.useCallback(
    async (action: Action, quiet = false) => {
      const seq = ++sequence.current;
      if (!quiet) {
        setBusy(true);
        setError("");
        setOpened(undefined);
      }
      try {
        const result = await postWorkspace({ ...action, task });
        if (seq !== sequence.current) return;
        setData(result);
        if (action.action === "mac" && action.editor) {
          const tool = result.macTools?.find((t) => t.id === action.editor);
          if (tool)
            setOpened({
              run: action.run ?? 0,
              tool: tool.name,
              copied: tool.id === "copy-path",
            });
        }
        if (action.action === "editor" && action.editor) {
          setOpened({
            run: action.run ?? 0,
            tool:
              result.editors.find((e) => e.id === action.editor)?.name ?? "",
            copied: false,
          });
          try {
            localStorage.setItem(preference, action.editor);
          } catch {
            /* private storage */
          }
        }
      } catch (err) {
        if (seq === sequence.current)
          setError(err instanceof Error ? err.message : String(err));
      } finally {
        if (seq === sequence.current) setBusy(false);
      }
    },
    [task],
  );
  React.useEffect(() => {
    void perform({ action: "list" });
    return () => {
      sequence.current++;
    };
  }, [perform]);
  React.useEffect(() => {
    if (!data || busy || error) return;
    const states = (data.rows ?? []).flatMap((r) => [
      r.state.status,
      r.comparison.status,
    ]);
    if (!states.some((s) => s === "starting" || s === "ready")) return;
    const id = setTimeout(
      () => void perform({ action: "list" }, true),
      states.includes("starting") ? 900 : 8000,
    );
    return () => clearTimeout(id);
  }, [data, busy, error, perform]);

  return {
    data,
    editor,
    editors,
    busy,
    error,
    opened,
    perform,
    select: (id: string) => {
      prefer(id);
      setOpened(undefined);
    },
  };
}

export function WorkspacePanel({ task }: { task: number }) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  const { data, editor, editors, busy, error, opened, perform, select } =
    useWorkspace(task);
  return (
    <section
      className="space-y-3 p-3.5 text-xs text-foreground"
      aria-busy={busy}
    >
      <div className="flex items-center justify-between">
        <strong className="text-sm">{t.title}</strong>
        <Button
          variant="ghost"
          size="icon-sm"
          disabled={busy}
          onClick={() => void perform({ action: "list" })}
          aria-label={t.refresh}
        >
          <RefreshCw className="size-3.5" />
        </Button>
      </div>
      {error && (
        <p role="alert" className="break-words text-danger-fg">
          {error}
        </p>
      )}
      {!data && !error && <p>{t.loading}</p>}
      {data && !data.rows?.length && <p>{t.empty}</p>}
      {!!data?.rows?.length && (
        <>
          {editor && (
            <label className="flex items-center gap-3 text-muted-foreground">
              {t.select}
              <select
                className="min-w-0 flex-1 rounded-lg border border-border bg-surface px-2 py-1.5 text-foreground"
                value={editor.id}
                disabled={busy}
                onChange={(e) => {
                  select(e.target.value);
                }}
              >
                {editors.map((e) => (
                  <option key={e.id} value={e.id}>
                    {e.name}
                  </option>
                ))}
              </select>
            </label>
          )}
          {data.rows.map((row) => (
            <WorktreeItem
              key={row.run}
              row={row}
              tools={data.macTools ?? []}
              editor={editor}
              opened={opened}
              busy={busy}
              perform={perform}
              configured={data.preview}
            />
          ))}
          {(!data.preview || data.configError) && (
            <p className="break-words text-[11px] text-muted-foreground">
              {data.configError ? t.invalid : t.setup}{" "}
              <code>~/.vernier/workspace.yaml</code>
            </p>
          )}
        </>
      )}
    </section>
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
  const act = (action: Action["action"]) =>
    void perform({ action, run: row.run, base, head });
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
          <span className="font-mono text-[11px] text-muted-foreground">
            :{state.port}
          </span>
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
          <Button
            variant="ghost"
            size="xs"
            className="max-w-full"
            disabled={busy}
            onClick={() => act("start")}
          >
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

function WorktreeItem({
  tools,
  row,
  editor,
  opened,
  busy,
  perform,
  configured,
}: Pick<
  ReturnType<typeof useWorkspace>,
  "editor" | "busy" | "opened" | "perform"
> & {
  tools: NonNullable<WorkspaceResponse["macTools"]>;
  row: WorkspaceRow;
  configured: boolean;
}) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  return (
    <article className="space-y-2 border-t border-border-subtle pt-3">
      <div className="flex items-center gap-1.5 font-mono text-[11px]">
        <GitBranch className="size-3.5 shrink-0 text-muted-foreground" />
        <b>{row.part}</b>
        <span className="truncate" title={row.branch}>
          {row.branch}
        </span>
        <span className="ml-auto text-muted-foreground">
          {row.head.slice(0, 7)}
        </span>
      </div>
      {row.blocked || !row.head ? (
        <p className="text-warning-fg">{row.blocked ? t.blocked : t.missing}</p>
      ) : editor ? (
        <Button
          variant="outline"
          size="sm"
          className="w-full"
          disabled={busy}
          onClick={() =>
            void perform({
              action: "editor",
              run: row.run,
              head: row.head,
              editor: editor.id,
            })
          }
        >
          <CodeXml className="size-3.5" />
          {editor.id === "folder" ? editor.name : t.open}
          <ExternalLink className="size-3" />
        </Button>
      ) : (
        <p>{t.missing}</p>
      )}
      {!!row.head && !row.blocked && (
        <WorkspaceMacActions
          run={row.run}
          tools={tools}
          busy={busy}
          onChoose={(id) =>
            void perform({
              action: "mac",
              run: row.run,
              head: row.head,
              editor: id,
            })
          }
        />
      )}
      {opened?.run === row.run && (
        <p role="status" className="text-success-fg">
          {opened.copied ? t.copied : t.opened + " · " + opened.tool}
        </p>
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
    </article>
  );
}

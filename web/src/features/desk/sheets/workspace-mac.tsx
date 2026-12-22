import { Check, FolderOpen, GitFork, Terminal } from "lucide-react";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import type { WorkspaceEditor } from "@/api/generated/model";
import { cn } from "@/lib/cn";

// The native command only toggles the visible chooser. It cannot launch
// applications or pick a worktree on the user's behalf.
export function toggleVisibleWorkspace(): boolean {
  if (typeof document === "undefined") return false;
  const buttons = Array.from(
    document.querySelectorAll<HTMLButtonElement>(
      "button[data-agent-workspace]",
    ),
  );
  const visible = buttons.filter((button) => {
    if (button.disabled || button.closest('[inert],[aria-hidden="true"]'))
      return false;
    const r = button.getBoundingClientRect();
    if (!r.width || !r.height) return false;
    return button.contains(
      document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2),
    );
  });
  const next =
    visible.find((button) => button === document.activeElement) ??
    visible.find((button) => button.getAttribute("aria-expanded") === "true") ??
    visible.at(-1);
  if (!next) return false;
  next.click();
  return true;
}

export function WorkspaceMacActions({
  tools,
  busy,
  run,
  openedToolId,
  localToolsEnabled,
  onChoose,
}: {
  tools: WorkspaceEditor[];
  busy: boolean;
  run: number;
  openedToolId?: string;
  localToolsEnabled?: boolean;
  onChoose: (tool: string) => void;
}) {
  const capabilities = useServerCapabilitiesSnapshot();
  const allowLocal =
    localToolsEnabled ??
    (capabilities.mode !== "remote" && capabilities.local_workspace_tools);
  if (!allowLocal) return null;
  const visibleTools = tools.filter((tool) => tool.id !== "copy-path");
  if (!visibleTools.length) return null;
  return (
    <div
      data-mac-actions={run}
      className={cn(
        "grid gap-1.5",
        visibleTools.length === 1 ? "grid-cols-1" : "grid-cols-2",
      )}
    >
      {visibleTools.map((tool) => {
        const isOpened = openedToolId === tool.id;
        const Icon =
          tool.id === "finder"
            ? FolderOpen
            : tool.id === "sublime-merge"
              ? GitFork
              : Terminal;
        return (
          <button
            key={tool.id}
            type="button"
            title={tool.name}
            aria-label={tool.name}
            disabled={busy}
            data-opened={isOpened ? "true" : undefined}
            onClick={() => onChoose(tool.id)}
            className="inline-flex h-8 w-full min-w-0 cursor-pointer select-none items-center justify-start gap-2 rounded-lg border border-border-subtle/80 bg-surface-subtle/40 px-2.5 text-[11.5px] font-medium text-foreground transition-colors hover:border-border hover:bg-surface-subtle focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] disabled:pointer-events-none disabled:opacity-45"
          >
            {isOpened ? (
              <Check
                className="size-3.5 shrink-0 text-success-fg"
                aria-hidden="true"
              />
            ) : (
              <Icon
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
            )}
            <span className="truncate">{tool.name}</span>
          </button>
        );
      })}
    </div>
  );
}

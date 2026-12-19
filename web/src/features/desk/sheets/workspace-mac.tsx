import { Copy, FolderOpen, GitFork, Terminal } from "lucide-react";
import type { WorkspaceEditor } from "@/api/generated/model";
import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/i18n";
import { workspaceLabels } from "./workspace-labels";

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
  onChoose,
}: {
  tools: WorkspaceEditor[];
  busy: boolean;
  run: number;
  onChoose: (tool: string) => void;
}) {
  const [locale] = useLocale();
  const t = workspaceLabels[locale];
  if (!tools.length) return null;
  return (
    <div data-mac-actions={run} className="flex flex-wrap items-center gap-1">
      {tools.map((tool) => {
        const Icon =
          tool.id === "finder"
            ? FolderOpen
            : tool.id === "copy-path"
              ? Copy
              : tool.id === "sublime-merge"
                ? GitFork
                : Terminal;
        const label = tool.id === "copy-path" ? t.copyPath : tool.name;
        return (
          <Button
            key={tool.id}
            variant="ghost"
            size="xs"
            title={label}
            aria-label={label}
            disabled={busy}
            onClick={() => onChoose(tool.id)}
          >
            <Icon
              className="size-3.5 text-muted-foreground"
              aria-hidden="true"
            />
            {label}
          </Button>
        );
      })}
    </div>
  );
}

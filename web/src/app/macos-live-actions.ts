import { toast } from "sonner";
import { postWorkspace } from "@/api/generated/desk";
import { workspaceLabels } from "@/features/desk/sheets/workspace-labels";
import { getLocale } from "@/lib/i18n";
import { readScopedStorageItem } from "@/lib/scoped-storage";
import type { StreamEntity } from "@/lib/stream-items";

export function openAgentChanges(code: string) {
  // Follow Desk's existing deep-link route without a reload or synthetic clicks.
  const url = new URL(window.location.href);
  url.hash = "";
  url.searchParams.set("open", `diff:${code}`);
  if (url.href !== window.location.href) window.history.pushState(null, "", url);
  window.dispatchEvent(new PopStateEvent("popstate", { state: window.history.state }));
}

function editorPreference() {
  return readScopedStorageItem("vernier.workspace.editor");
}

export async function launchLiveWorkspace(
  command: string,
  entities: StreamEntity[],
  request = postWorkspace,
  preferred = editorPreference(),
) {
  const [, action, code, part, id] = command.split(":");
  const task = Number(code.slice(4));
  const run = Number(id);
  const t = workspaceLabels[getLocale()];
  const entity = entities.find((e) => e.code === code && !e.closedStatus);
  const active = entity?.runs.find((r) => r.part === part && r.id === run);
  if (!active || !Number.isSafeInteger(run) || !Number.isSafeInteger(task)) {
    throw new Error(t.stale);
  }
  const data = await request({ action: "list", task });
  const row = data.rows.find((r) => r.run === run && r.part === part);
  if (!row || row.branch !== active.branch) throw new Error(t.stale);
  if (row.blocked) throw new Error(t.blocked);
  if (!row.head) throw new Error(t.missing);
  const editors = data.editors.filter((e) => e.id !== "folder");
  const terminal = action === "terminal";
  const tool = terminal
    ? data.macTools?.find((e) => e.id === "terminal")
    : editors.find((e) => e.id === preferred) ?? editors[0];
  if (!tool) throw new Error(t.invalid);
  await request({
    action: terminal ? "mac" : "editor",
    task, run, head: row.head, editor: tool.id,
  });
  return tool.name;
}

export function openLiveWorkspace(command: string, entities: StreamEntity[]) {
  const t = workspaceLabels[getLocale()];
  void launchLiveWorkspace(command, entities)
    .then((name) => toast.success(`${t.opened} · ${name}`))
    .catch((error: unknown) =>
      toast.error(error instanceof Error ? error.message : t.failed),
    );
}

import { toast } from "sonner";
import {
  HoldEditorLaunchError,
  openInEditorWithHold,
  readPreferredEditor,
  releaseRunHold,
} from "@/api/desk/hold";
import { getRevision, postAction, postWorkspace } from "@/api/generated/desk";
import type { Command, WorkspaceAction, WorkspaceResponse } from "@/api/generated/model";
import { workspaceLabels } from "@/features/desk/sheets/workspace-labels";
import { getLocale, t as tr } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

export function openAgentChanges(code: string) {
  // Follow Desk's existing deep-link route without a reload or synthetic clicks.
  const url = new URL(window.location.href);
  url.hash = "";
  url.searchParams.set("open", `diff:${code}`);
  if (url.href !== window.location.href) window.history.pushState(null, "", url);
  window.dispatchEvent(new PopStateEvent("popstate", { state: window.history.state }));
}

function parseTaskNumber(code: string): number {
  const dash = code.lastIndexOf("-");
  if (dash < 0) return Number.NaN;
  return Number(code.slice(dash + 1));
}

export interface LiveWorkspaceDeps {
  requestWorkspace?: (action: WorkspaceAction) => Promise<WorkspaceResponse>;
  executeAction?: (cmd: Command) => Promise<unknown>;
  fetchRevision?: () => Promise<number>;
}

export async function launchLiveWorkspace(
  command: string,
  entities: StreamEntity[],
  requestOrDeps: ((action: WorkspaceAction) => Promise<WorkspaceResponse>) | LiveWorkspaceDeps = postWorkspace,
  preferred = readPreferredEditor(),
) {
  const isCustomWorkspaceMock =
    typeof requestOrDeps === "function" && requestOrDeps !== postWorkspace;
  const deps: LiveWorkspaceDeps =
    typeof requestOrDeps === "function"
      ? { requestWorkspace: requestOrDeps, executeAction: postAction, fetchRevision: () => getRevision() }
      : {
          requestWorkspace: requestOrDeps.requestWorkspace ?? postWorkspace,
          executeAction: requestOrDeps.executeAction ?? postAction,
          fetchRevision: requestOrDeps.fetchRevision ?? (() => getRevision()),
        };

  const [, action, code, part, id] = command.split(":");
  const task = parseTaskNumber(code ?? "");
  const run = Number(id);
  const labels = workspaceLabels[getLocale()];
  const entity = entities.find((e) => e.code === code && !e.closedStatus);
  const active = entity?.runs.find((r) => r.part === part && r.id === run);
  if (!active || !Number.isSafeInteger(run) || !Number.isSafeInteger(task) || task <= 0) {
    throw new Error(labels.stale);
  }

  if (action === "hold-release") {
    await releaseRunHold({
      taskCode: code,
      part,
      runId: run,
      executeAction: deps.executeAction,
      fetchRevision: deps.fetchRevision,
    });
    return { kind: "hold-release" as const, name: labels.releaseHold };
  }

  if (action === "editor") {
    const result = await openInEditorWithHold({
      taskNumber: task,
      taskCode: code,
      part,
      runId: run,
      branch: active.branch,
      preferredEditor: preferred,
      alreadyHeld: isCustomWorkspaceMock || Boolean(active.hold_active),
      persistPreference: !isCustomWorkspaceMock,
      requestWorkspace: deps.requestWorkspace,
      executeAction: deps.executeAction,
      fetchRevision: deps.fetchRevision,
    });
    return { kind: "editor" as const, name: result.editorName };
  }

  const data = await deps.requestWorkspace!({ action: "list", task });
  const row = data.rows.find((r) => r.run === run && r.part === part);
  if (!row || row.branch !== active.branch) throw new Error(labels.stale);
  if (row.blocked) throw new Error(labels.blocked);
  if (!row.head) throw new Error(labels.missing);
  const tool = data.macTools?.find((e) => e.id === "terminal");
  if (!tool) throw new Error(labels.invalid);
  await deps.requestWorkspace!({
    action: "mac",
    task,
    run,
    head: row.head,
    editor: tool.id,
  });
  return { kind: "terminal" as const, name: tool.name };
}

export function openLiveWorkspace(
  command: string,
  entities: StreamEntity[],
  onRefresh?: () => void,
) {
  const labels = workspaceLabels[getLocale()];
  void launchLiveWorkspace(command, entities)
    .then((outcome) => {
      if (outcome.kind === "hold-release") {
        toast.success(tr("diff.hold.releasedToast"));
        onRefresh?.();
        return;
      }
      if (outcome.kind === "editor") {
        toast.success(tr("diff.hold.openedToast", { editor: outcome.name }));
        onRefresh?.();
        return;
      }
      toast.success(`${labels.opened} · ${outcome.name}`);
    })
    .catch((error: unknown) => {
      if (error instanceof HoldEditorLaunchError) {
        toast.warning(tr("diff.hold.editorFailedHeld", { error: error.message }));
        onRefresh?.();
        return;
      }
      toast.error(error instanceof Error ? error.message : labels.failed);
    });
}

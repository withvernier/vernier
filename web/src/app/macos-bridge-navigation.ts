import { toast } from "sonner";
import { requestOpenAgentChat } from "@/features/coordinator/coordinator-events";
import { workspaceLabels } from "@/features/desk/sheets/workspace-labels";
import { toggleVisibleWorkspace } from "@/features/desk/sheets/workspace-mac";
import { getLocale } from "@/lib/i18n";
import type { NativeCommandOptions } from "./use-macos-bridge";

export function dispatchStaticNativeCommand(
  cmd: string,
  opts: NativeCommandOptions,
): boolean {
  switch (cmd) {
    case "coordinator":
    case "chat":
      opts.setKitOpen(false);
      opts.setActiveOverlay(null);
      requestOpenAgentChat();
      return true;
    case "stream":
      opts.setActiveOverlay(null);
      opts.openStreamSheet();
      return true;
    case "today":
      opts.toggleOverlay({ kind: "today" });
      return true;
    case "knowledge":
      opts.toggleOverlay({ kind: "knowledge", tab: "catalog" });
      return true;
    case "graph":
      opts.toggleOverlay({ kind: "graph" });
      return true;
    case "expose":
      opts.toggleOverlay({ kind: "expose" });
      return true;
    case "search":
      opts.setActiveOverlay(null);
      return true;
    case "agent-workspace":
      if (!toggleVisibleWorkspace()) toast.info(workspaceLabels[getLocale()].pickTask);
      return true;
    case "new-task":
      opts.setNewTaskOpen(true);
      return true;
    case "toggle-theme":
      if (opts.toggleTheme) opts.toggleTheme();
      else opts.setDark?.((v) => !v);
      return true;
    case "refresh":
      opts.refresh();
      return true;
    default:
      return false;
  }
}

import { expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ChatLiveAgentsDock } from "@/features/coordinator/chat-live-agents-dock";
import { CoordinatorHeaderPillView } from "@/features/coordinator/coordinator-header-pill";
import { CoordinatorOverlayView } from "@/features/coordinator/coordinator-overlay";
import type { CoordinatorStatusResponse } from "@/features/coordinator/types";
import { t } from "@/lib/i18n";
import { makeCoordStatus } from "./coordinator-ui-fixtures";

const noop = () => {};
function views(status: CoordinatorStatusResponse | null, isError = false, enabled = true) {
  const props = { status, enabled, isError, busyAction: null, runners: [], defaultProfile: "",
    onRefreshPlan: noop, onStopAll: noop, onSetMode: noop };
  return renderToStaticMarkup(<TooltipProvider>
    <CoordinatorHeaderPillView {...props} onSelectMode={noop} onOpenCoordinator={noop} />
    <CoordinatorOverlayView {...props} onClose={noop} onApprove={noop} onSkip={noop}
      onRetryDispatch={noop} onStopDispatch={noop} onSaveRunners={noop} onDryRun={async () => null} />
    <ChatLiveAgentsDock {...props} />
  </TooltipProvider>);
}

it("keeps unavailable, loading, fetch failure and confirmed idle distinct", () => {
  for (const [html, code] of [[views(null), "loading"], [views(null, true), "error"], [views(null, false, false), "off"]] as const) {
    for (const attr of ["coordinator-health", "coordinator-overlay-status", "chat-dock-status"]) {
      expect(html).toContain(`data-${attr}="${code}"`);
    }
    expect(html).not.toContain(t("coordinator.dockIdle"));
    expect(html).not.toContain('data-chat-dock-active-count="0"');
    expect(html).not.toContain('data-chat-dock-refresh-wave="true"');
    expect(html).not.toContain(t("coordinator.noDispatches"));
  }
  expect(views(makeCoordStatus())).toContain('data-chat-dock-status="idle"');
});

it("shows configuration errors and breaker pauses consistently across coordinator views", () => {
  const status = { ...makeCoordStatus(), mode: "armed", paused_by_breaker: true, wave_used: 8 };
  const error = views({ ...status, config_error: "runner" });
  expect(error).toContain('data-chat-dock-status="config-error"');
  expect(error).not.toContain(t("coordinator.statusConnectionError"));
  expect(views(status)).toContain('data-chat-dock-status="breaker"');
  expect(views({ ...status, paused_by_breaker: false })).toContain('data-chat-dock-status="wave-limit"');
});

it("includes manual runs in the header without adding them twice", () => {
  const html = views({ ...makeCoordStatus(), total_active_runs: 1, manual_runs: [{ run_id: 7, task_key: "VRN-7" }] });
  expect(html).toContain('data-coordinator-badge="active"');
  expect(html).toContain('data-chat-dock-active-count="1"');
});

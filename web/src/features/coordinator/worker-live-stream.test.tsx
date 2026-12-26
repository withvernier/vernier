import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { WorkerLiveStreamCheckpoint, WorkerLiveStreamSnapshot } from "@/api/desk/live-stream";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import { DiffSheet } from "@/features/desk/sheets/diff-sheet";
import { SUPPORTED_LOCALES } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../test/with-window";
import { WorkerLiveStreamPanel } from "./worker-live-stream";
import { getWorkerLiveStreamLabels, WORKER_LIVE_STREAM_LABELS } from "./worker-live-stream-labels";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
});

function makeSnapshot(overrides: Partial<WorkerLiveStreamSnapshot> = {}): WorkerLiveStreamSnapshot {
  return {
    schema_version: 1,
    rev: 12602,
    run_id: 2366,
    dispatch_id: 77,
    task_id: "8a99498f-c173-4744-96f4-d35fb16e29f4",
    task_key: "VRN-1222",
    part: "R3",
    repo: "vernier",
    mode: "pair_live_thread",
    topology: "c1_remote",
    active: true,
    status: "hold",
    live_ref: "refs/vernier/live/2366",
    diff_base_url: "/api/runs/2366/snapshots/diff",
    cursor_seq: 4,
    total_events: 4,
    truncated: false,
    sanitized_count: 1,
    redacted_count: 1,
    lease: {
      active: true,
      hold_active: true,
      taint_blocked: false,
      lease_fingerprint: "abc123def456",
      phase: "implement",
    },
    episode: {
      coverage: "full",
      current_phase: "implement",
      total_steps: 4,
      test_runs: 1,
      test_runs_passed: 1,
      test_runs_failed: 0,
      edits_after_last_test: 0,
      phases: [{ phase: "implement", start_step: 1, end_step: 4 }],
      blind_edit_files: ["web/src/api/desk/live-stream.ts"],
    },
    checkpoints: [
      {
        id: 1,
        seq: 1,
        base_sha: "1".repeat(40),
        parent_tree_sha: "2".repeat(40),
        tree_sha: "3".repeat(40),
        trigger_kind: "eval_check",
        origin_kind: "human_direct",
        actor_kind: "operator",
        live_ref: "refs/vernier/live/2366",
        changed_files: ["web/src/api/desk/live-stream.ts"],
        file_count: 1,
        a0_invalidated: true,
        diff_url: `/api/runs/2366/snapshots/diff?from_tree=${"2".repeat(40)}&to_tree=${"3".repeat(40)}`,
      },
    ],
    events: [
      {
        seq: 1,
        id: "mode-phase:pair_live_thread:hold:implement",
        kind: "mode_phase",
        subtype: "pair_live_thread",
        phase: "implement",
        summary: "mode=pair_live_thread status=hold phase=implement",
        paths: [],
        sanitized: false,
        redacted: false,
      },
      {
        seq: 2,
        id: "blob:1",
        kind: "write_blob",
        subtype: "write",
        summary: "write web/src/api/desk/live-stream.ts (agent_observed)",
        file_path: "web/src/api/desk/live-stream.ts",
        paths: [],
        sanitized: false,
        redacted: false,
      },
      {
        seq: 3,
        id: "cp:1",
        kind: "checkpoint",
        subtype: "eval_check",
        summary: "checkpoint #1 (eval_check, human_direct/operator)",
        paths: ["web/src/api/desk/live-stream.ts"],
        snapshot_id: 1,
        snapshot_seq: 1,
        from_tree_sha: "2".repeat(40),
        tree_sha: "3".repeat(40),
        sanitized: true,
        redacted: true,
      },
      {
        seq: 4,
        id: "tp:1",
        kind: "turning_point",
        subtype: "blind_edit",
        summary: "blind_edit: web/src/api/desk/live-stream.ts",
        paths: ["web/src/api/desk/live-stream.ts"],
        sanitized: false,
        redacted: false,
      },
    ],
    ...overrides,
  };
}

describe("WorkerLiveStreamPanel", () => {
  it("covers all 9 supported locales without missing labels", () => {
    expect(SUPPORTED_LOCALES.length).toBe(9);
    for (const meta of SUPPORTED_LOCALES) {
      const labels = WORKER_LIVE_STREAM_LABELS[meta.code];
      expect(labels).toBeDefined();
      expect(labels.panelTitle.length).toBeGreaterThan(0);
      expect(labels.modeLabels.pair_live_thread).toBe("Pair / Live Thread");
      expect(labels.modeLabels.plan_waves).toBe("Plan / Waves");
      expect(labels.checkpointsCount(2).length).toBeGreaterThan(0);
      expect(getWorkerLiveStreamLabels(meta.code)).toBe(labels);
    }
  });

  it("renders collapsed by default with mode, topology, hold badge and counts (Quiet Precision)", () => {
    const html = renderToStaticMarkup(
      <WorkerLiveStreamPanel initialSnapshot={makeSnapshot()} isLive={false} locale="ru" />,
    );
    expect(html).toContain('aria-expanded="false"');
    expect(html).toContain('data-workspace-mode="pair_live_thread"');
    expect(html).toContain('data-live-stream-topology="c1_remote"');
    expect(html).toContain("Pair / Live Thread");
    expect(html).toContain("Удалённый C1");
    expect(html).toContain("Hold");
    expect(html).not.toContain("data-worker-live-stream-body");
  });

  it("expands on toggle, filters structured events, and loads tree..tree checkpoint diff", async () => {
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
      url: "http://127.0.0.1:8791/",
    });
    const restore = overrideGlobals({
      window: dom.window as unknown as Window & typeof globalThis,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      Node: dom.window.Node,
      Element: dom.window.Element,
      MouseEvent: dom.window.MouseEvent,
      KeyboardEvent: dom.window.KeyboardEvent,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const selectedFiles: string[] = [];
    const selectedCheckpoints: WorkerLiveStreamCheckpoint[] = [];

    globalThis.fetch = (async () =>
      new Response(
        JSON.stringify({
          run_id: 2366,
          from_tree: "2".repeat(40),
          to_tree: "3".repeat(40),
          patch: "@@ -1 +1 @@\n-old\n+new\n",
          files: [{ path: "web/src/api/desk/live-stream.ts", status: "modified", added: 1, deleted: 1 }],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      )) as typeof fetch;

    const container = dom.window.document.getElementById("root")!;
    const root = createRoot(container);
    try {
      await React.act(async () => {
        root.render(
          <WorkerLiveStreamPanel
            initialSnapshot={makeSnapshot()}
            isLive
            locale="en"
            onSelectFile={(p) => selectedFiles.push(p)}
            onSelectCheckpoint={(cp) => selectedCheckpoints.push(cp)}
          />,
        );
      });

      const toggle = container.querySelector<HTMLButtonElement>("[data-worker-live-stream-toggle]")!;
      expect(toggle.getAttribute("aria-expanded")).toBe("false");

      await React.act(async () => {
        toggle.click();
      });
      expect(toggle.getAttribute("aria-expanded")).toBe("true");
      expect(container.querySelectorAll("[data-live-stream-event]").length).toBe(4);

      const alertsTab = container.querySelector<HTMLButtonElement>('[data-live-stream-filter="alerts"]')!;
      await React.act(async () => {
        alertsTab.click();
      });
      expect(container.querySelectorAll("[data-live-stream-event]").length).toBe(2);

      const cpBtn = container.querySelector<HTMLButtonElement>('[data-live-stream-checkpoint="1"]')!;
      await React.act(async () => {
        cpBtn.click();
      });
      expect(selectedCheckpoints).toHaveLength(1);
      expect(selectedFiles).toContain("web/src/api/desk/live-stream.ts");
      expect(container.textContent).toContain("+new");
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      restore();
      dom.window.close();
    }
  });

  it("mounts collapsed inside DiffSheet when liveStreamSnapshot is provided", () => {
    const baseSha = "b".repeat(40);
    const headSha = "a".repeat(40);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-1222"), {});
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: "vernier", base: baseSha, head: headSha }), {
      files: [{ path: "web/src/api/desk/live-stream.ts", status: "added", added: 10, deleted: 0, patch: "+export {}" }],
    });

    const entity: StreamEntity = {
      id: "VRN-1222",
      code: "VRN-1222",
      number: 1222,
      title: "Worker live stream UI",
      kind: "work",
      level: "L2",
      risk: "low",
      riskReason: "",
      origin: "internal",
      isPending: true,
      state: "results_due",
      unread: false,
      time: "21:00",
      author: "Agent",
      summary: "Phase 2.4 UI",
      branch: "work/vrn-1222-r3",
      parentTaskId: null,
      part: "R3",
      paths: ["web/src/api/desk/live-stream.ts"],
      unblocks: [],
      openspecFiles: [],
      parts: [{ key: "R3", text: "UI", state: "pending", paths: ["web/src/api/desk/live-stream.ts"], requiredChecks: [] }],
      runs: [],
      inputChecks: [],
      history: [{ id: 3337, key: "R3", decision: "approve", at: "21:00", reason: "auto", repo: "vernier", baseSha, commitSha: headSha }],
      letters: [],
      timeline: [],
      markdownBody: "",
      hasConversation: false,
      hasDiff: true,
    };

    const html = renderToStaticMarkup(
      <QueryClientProvider client={queryClient}>
        <DiffSheet
          entity={entity}
          isLive={false}
          remarks={[]}
          liveStreamSnapshot={makeSnapshot({ mode: "plan_waves", topology: "local" })}
          onAddCodeRemark={() => {}}
          onDeleteRemark={() => {}}
          onOpenSpecSheet={() => {}}
          onCloseSheet={() => {}}
        />
      </QueryClientProvider>,
    );
    expect(html).toContain("data-worker-live-stream");
    expect(html).toContain('data-workspace-mode="plan_waves"');
    expect(html).toContain('aria-expanded="false"');
  });
});

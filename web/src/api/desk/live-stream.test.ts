import { afterEach, describe, expect, it } from "bun:test";
import { DeskApiError } from "@/api/mutator";
import {
  buildDispatchLiveStreamSSEUrl,
  buildRunLiveStreamSSEUrl,
  getDispatchLiveStream,
  getRunCheckpointDiff,
  getRunLiveStream,
  isLiveStreamAccessDenied,
  mergeLiveStreamEvent,
  type WorkerLiveStreamSnapshot,
} from "./live-stream";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
});

function makeRawSnapshot(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    schema_version: 1,
    rev: 12600,
    run_id: 42,
    dispatch_id: 99,
    task_id: "8a99498f-c173-4744-96f4-d35fb16e29f4",
    task_key: "VRN-1222",
    part: "R3",
    repo: "vernier",
    mode: "pair_live_thread",
    topology: "c1_remote",
    active: true,
    status: "running",
    live_ref: "refs/vernier/live/42",
    diff_base_url: "/api/runs/42/snapshots/diff",
    cursor_seq: 2,
    total_events: 2,
    sanitized_count: 1,
    redacted_count: 1,
    lease: {
      active: true,
      hold_active: false,
      taint_blocked: false,
      lease_fingerprint: "abcdef1234567890",
      phase: "implement",
    },
    episode: {
      coverage: "full",
      current_phase: "implement",
      total_steps: 5,
      test_runs: 1,
      test_runs_passed: 1,
      test_runs_failed: 0,
      edits_after_last_test: 0,
      phases: [{ phase: "implement", start_step: 1, end_step: 5 }],
      blind_edit_files: ["web/src/features/coordinator/worker-live-stream.tsx"],
    },
    checkpoints: [
      {
        id: 1,
        seq: 1,
        base_sha: "1".repeat(40),
        parent_tree_sha: "2".repeat(40),
        tree_sha: "3".repeat(40),
        trigger_kind: "eval_check",
        origin_kind: "agent_observed",
        actor_kind: "worker",
        live_ref: "refs/vernier/live/42",
        changed_files: ["web/src/api/desk/live-stream.ts"],
        file_count: 1,
        a0_invalidated: false,
        diff_url: `/api/runs/42/snapshots/diff?from_tree=${"2".repeat(40)}&to_tree=${"3".repeat(40)}`,
      },
    ],
    events: [
      {
        seq: 1,
        id: "mode-phase:pair_live_thread:running:implement",
        kind: "mode_phase",
        subtype: "pair_live_thread",
        phase: "implement",
        summary: "mode=pair_live_thread status=running phase=implement",
      },
      {
        seq: 2,
        id: "cp:1",
        kind: "checkpoint",
        subtype: "eval_check",
        summary: "checkpoint #1 (eval_check, agent_observed/worker)",
        paths: ["web/src/api/desk/live-stream.ts"],
        snapshot_id: 1,
        snapshot_seq: 1,
        from_tree_sha: "2".repeat(40),
        tree_sha: "3".repeat(40),
        sanitized: true,
        redacted: true,
      },
    ],
    ...overrides,
  };
}

describe("live-stream desk api client", () => {
  it("fetches and parses run and dispatch live streams", async () => {
    const requestedUrls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      requestedUrls.push(String(input));
      return new Response(JSON.stringify(makeRawSnapshot()), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    const runSnap = await getRunLiveStream(42, { afterSeq: 1, limit: 50, includeBlobs: false });
    expect(runSnap.run_id).toBe(42);
    expect(runSnap.mode).toBe("pair_live_thread");
    expect(runSnap.topology).toBe("c1_remote");
    expect(runSnap.checkpoints).toHaveLength(1);
    expect(requestedUrls[0]).toContain("/api/runs/42/live-stream");
    expect(requestedUrls[0]).toContain("after_seq=1");
    expect(requestedUrls[0]).toContain("include_blobs=false");

    const dispSnap = await getDispatchLiveStream(99);
    expect(dispSnap.dispatch_id).toBe(99);
    expect(requestedUrls[1]).toContain("/api/coordinator/dispatches/99/live-stream");
  });

  it("fetches tree..tree checkpoint diffs and builds SSE URLs", async () => {
    let seenUrl = "";
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      seenUrl = String(input);
      return new Response(
        JSON.stringify({
          run_id: 42,
          from_tree: "2".repeat(40),
          to_tree: "3".repeat(40),
          patch: "@@ -1 +1 @@\n-old\n+new\n",
          files: [{ path: "web/src/api/desk/live-stream.ts", status: "modified", added: 1, deleted: 1 }],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    const diff = await getRunCheckpointDiff(42, { fromTree: "2".repeat(40), toTree: "3".repeat(40) });
    expect(seenUrl).toContain("/api/runs/42/snapshots/diff");
    expect(seenUrl).toContain(`from_tree=${"2".repeat(40)}`);
    expect(diff.files[0]?.path).toBe("web/src/api/desk/live-stream.ts");
    expect(diff.patch).toContain("+new");

    expect(buildRunLiveStreamSSEUrl(42, { afterSeq: 5 })).toContain("/api/runs/42/live-stream/events?after_seq=5");
    expect(buildDispatchLiveStreamSSEUrl(99, { includeBlobs: false })).toContain(
      "/api/coordinator/dispatches/99/live-stream/events?include_blobs=false",
    );
  });

  it("deduplicates merged SSE events and updates lease/checkpoints", () => {
    const base = makeRawSnapshot() as unknown as WorkerLiveStreamSnapshot;
    const dup = mergeLiveStreamEvent(base, base.events[0]);
    expect(dup).toBe(base);

    const withLease = mergeLiveStreamEvent(base, {
      seq: 3,
      id: "lease:42:hold",
      kind: "lease_state",
      summary: "hold=true",
      paths: [],
      hold_active: true,
      sanitized: false,
      redacted: false,
    });
    expect(withLease.lease.hold_active).toBe(true);
    expect(withLease.cursor_seq).toBe(3);

    const withCp = mergeLiveStreamEvent(withLease, {
      seq: 4,
      id: "cp:2",
      kind: "checkpoint",
      subtype: "test_run",
      summary: "checkpoint #2",
      paths: ["a.ts"],
      snapshot_id: 2,
      snapshot_seq: 2,
      from_tree_sha: "3".repeat(40),
      tree_sha: "4".repeat(40),
      sanitized: true,
      redacted: false,
    });
    expect(withCp.checkpoints).toHaveLength(2);
    expect(withCp.sanitized_count).toBe(base.sanitized_count + 1);
  });

  it("classifies 401/403 DeskApiError as access denied", () => {
    expect(isLiveStreamAccessDenied(new DeskApiError(403, "forbidden"))).toBe(true);
    expect(isLiveStreamAccessDenied(new DeskApiError(401, "unauth"))).toBe(true);
    expect(isLiveStreamAccessDenied(new DeskApiError(404, "not found"))).toBe(false);
    expect(isLiveStreamAccessDenied(new Error("network"))).toBe(false);
  });
});

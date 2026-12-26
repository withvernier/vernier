import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskApiError } from "@/api/mutator";
import {
  type FileProvenance,
  getReviewProvenance,
  getReviewProvenanceQueryKey,
  getTaskProvenance,
  getTaskProvenanceQueryKey,
  indexFileProvenanceByPath,
  isProvenanceAccessDenied,
  normalizeProvenancePath,
  PROVENANCE_LABELS,
  type ProvenanceReport,
  type ReviewProvenanceResponse,
  useReviewProvenance,
  useTaskProvenance,
} from "./hunk-provenance";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
});

function makeResponseFixture(
  overrides: Partial<ReviewProvenanceResponse> = {},
): Record<string, unknown> {
  return {
    rev: 12169,
    task_id: "002ccf47-42df-4c72-b41b-c5395ffe28ac",
    task: "VRN-1221",
    request_id: 3210,
    part: "R3",
    repo: "vernier",
    base_sha: "1".repeat(40),
    base_tree_sha: "2".repeat(40),
    head_sha: "3".repeat(40),
    tree_sha: "4".repeat(40),
    prev_request_id: 3154,
    run_id: 2247,
    has_snapshot: true,
    provenance: {
      epistemic: "observed_fact",
      coverage: "full",
      run_id: 2247,
      has_unobserved_diff: true,
      unobserved_paths: ["internal/desk/rogue.go"],
      summary: {
        total_files: 5,
        agent_observed: 1,
        blind_edit: 1,
        carried_over: 1,
        human_direct: 1,
        unobserved_diff: 1,
        not_observed: 0,
      },
      files: [
        {
          path: "internal/desk/api_provenance.go",
          status: "M",
          old_blob_oid: "a".repeat(40),
          new_blob_oid: "b".repeat(40),
          label: "agent_observed",
          epistemic: "observed_fact",
          reason: "blob_snapshot_matched",
          run_id: 2247,
          hunks: [
            {
              path: "internal/desk/api_provenance.go",
              old_blob_oid: "a".repeat(40),
              new_blob_oid: "b".repeat(40),
              hunk_header: "@@ -10,4 +10,9 @@ func registerProvenanceAPI",
              hunk_fingerprint: "f".repeat(64),
              label: "agent_observed",
              epistemic: "observed_fact",
              reason: "blob_snapshot_matched",
              run_id: 2247,
            },
          ],
        },
        {
          path: "internal/desk/blind.go",
          label: "blind_edit",
          epistemic: "observed_fact",
          reason: "blind_edit_tp",
        },
        {
          path: "internal/desk/keep.go",
          label: "carried_over",
          epistemic: "observed_fact",
          reason: "matched_prev_decision_blob",
        },
        {
          path: "internal/desk/human.go",
          label: "human_direct",
          epistemic: "observed_fact",
          reason: "confirmed_human_direct",
        },
        {
          path: "internal/desk/rogue.go",
          label: "unobserved_diff",
          epistemic: "observed_fact",
          reason: "no_observed_write_event",
        },
      ],
    },
    ...overrides,
  };
}

describe("hunk-provenance API client", () => {
  it("builds deterministic query keys for review and task provenance endpoints", () => {
    expect(getReviewProvenanceQueryKey(3210)).toEqual([
      "desk",
      "provenance",
      "review",
      "3210",
    ]);
    expect(getReviewProvenanceQueryKey(" 3210 ")).toEqual([
      "desk",
      "provenance",
      "review",
      "3210",
    ]);
    expect(getReviewProvenanceQueryKey(0)).toEqual([
      "desk",
      "provenance",
      "review",
      "",
    ]);
    expect(getTaskProvenanceQueryKey(" VRN-1221 ", { part: " r4 ", requestId: 3210 })).toEqual([
      "desk",
      "provenance",
      "task",
      "VRN-1221",
      { part: "R4", requestId: 3210 },
    ]);
    expect(getTaskProvenanceQueryKey("VRN-1221", { part: "  ", requestId: 0 })).toEqual([
      "desk",
      "provenance",
      "task",
      "VRN-1221",
      { part: undefined, requestId: undefined },
    ]);
  });

  it("fetches and validates review provenance from GET /api/reviews/{id}/provenance", async () => {
    const seen: Array<{ url: string; method?: string; cache?: RequestCache }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      seen.push({ url, method: init?.method, cache: init?.cache });
      return new Response(JSON.stringify(makeResponseFixture()), {
        status: 200,
        headers: { "Content-Type": "application/json", "Cache-Control": "no-store" },
      });
    }) as unknown as typeof fetch;

    const resp = await getReviewProvenance(3210);
    expect(seen).toHaveLength(1);
    expect(seen[0].method).toBe("GET");
    expect(seen[0].cache).toBe("no-store");
    expect(seen[0].url).toContain("/api/reviews/3210/provenance");

    expect(resp.task).toBe("VRN-1221");
    expect(resp.request_id).toBe(3210);
    expect(resp.prev_request_id).toBe(3154);
    expect(resp.run_id).toBe(2247);
    expect(resp.has_snapshot).toBe(true);
    expect(resp.provenance.coverage).toBe("full");
    expect(resp.provenance.epistemic).toBe("observed_fact");
    expect(resp.provenance.has_unobserved_diff).toBe(true);
    expect(resp.provenance.unobserved_paths).toEqual(["internal/desk/rogue.go"]);
    expect(resp.provenance.summary.total_files).toBe(5);
    expect(resp.provenance.files).toHaveLength(5);
    expect(resp.provenance.files[0].hunks).toHaveLength(1);
    expect(resp.provenance.files[0].hunks[0].hunk_fingerprint).toBe("f".repeat(64));
  });

  it("fetches task provenance with part and request_id query parameters", async () => {
    const seen: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      seen.push(url);
      return new Response(JSON.stringify(makeResponseFixture({ part: "R4" })), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;

    const resp = await getTaskProvenance("VRN-1221", { part: "r4", requestId: 3210 });
    expect(seen).toHaveLength(1);
    expect(seen[0]).toContain("/api/tasks/VRN-1221/provenance");
    expect(seen[0]).toContain("part=R4");
    expect(seen[0]).toContain("request_id=3210");
    expect(resp.part).toBe("R4");
  });

  it("normalizes empty/degraded provenance response with null slices and zero request_id", async () => {
    globalThis.fetch = (async () =>
      new Response(
        JSON.stringify({
          rev: 12169,
          task_id: "task-uuid-1221",
          task: "VRN-1221",
          request_id: 0,
          has_snapshot: false,
          provenance: {
            epistemic: "not_observed",
            coverage: "unknown",
            files: null,
            unobserved_paths: null,
            has_unobserved_diff: false,
            summary: {},
          },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      )) as unknown as typeof fetch;

    const resp = await getTaskProvenance("VRN-1221");
    expect(resp.request_id).toBe(0);
    expect(resp.run_id).toBeUndefined();
    expect(resp.prev_request_id).toBeUndefined();
    expect(resp.has_snapshot).toBe(false);
    expect(resp.provenance.epistemic).toBe("not_observed");
    expect(resp.provenance.coverage).toBe("unknown");
    expect(resp.provenance.files).toEqual([]);
    expect(resp.provenance.unobserved_paths).toEqual([]);
    expect(resp.provenance.summary).toEqual({
      total_files: 0,
      agent_observed: 0,
      blind_edit: 0,
      carried_over: 0,
      human_direct: 0,
      unobserved_diff: 0,
      not_observed: 0,
    });
  });

  it("rejects invalid arguments and corrupt provenance labels fail-closed", async () => {
    const expectRejects = async (promise: Promise<unknown>, messagePart?: string) => {
      let caught: unknown;
      try {
        await promise;
      } catch (err) {
        caught = err;
      }
      expect(caught).toBeInstanceOf(Error);
      if (messagePart) {
        expect((caught as Error).message).toContain(messagePart);
      }
    };

    await expectRejects(getReviewProvenance(0), "Positive review request ID");
    await expectRejects(getReviewProvenance("abc"), "Positive review request ID");
    await expectRejects(getTaskProvenance("   "), "Task reference is required");

    globalThis.fetch = (async () =>
      new Response(
        JSON.stringify({
          rev: 1,
          task_id: "t-1",
          request_id: 5,
          provenance: {
            epistemic: "observed_fact",
            coverage: "full",
            files: [{ path: "a.go", label: "unknown_label", epistemic: "observed_fact" }],
          },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      )) as unknown as typeof fetch;

    await expectRejects(getReviewProvenance(5));
  });

  it("normalizes provenance paths and indexes files into a lookup map", () => {
    expect(normalizeProvenancePath("./web/src//api\\desk/hunk-provenance.ts")).toBe(
      "web/src/api/desk/hunk-provenance.ts",
    );
    expect(normalizeProvenancePath("/internal/desk/api.go")).toBe("internal/desk/api.go");
    expect(normalizeProvenancePath("../escape.go")).toBe("");
    expect(normalizeProvenancePath("  ")).toBe("");

    const files: FileProvenance[] = PROVENANCE_LABELS.map((label, idx) => ({
      path: idx === 0 ? "./src/a.ts" : `src/f${idx}.ts`,
      label,
      epistemic: label === "not_observed" ? "not_observed" : "observed_fact",
      reason: "",
      hunks: [],
    }));
    const report: ProvenanceReport = {
      epistemic: "observed_fact",
      coverage: "full",
      files,
      unobserved_paths: [],
      has_unobserved_diff: false,
      summary: {
        total_files: files.length,
        agent_observed: 1,
        blind_edit: 1,
        carried_over: 1,
        human_direct: 1,
        unobserved_diff: 1,
        not_observed: 1,
      },
    };

    const indexed = indexFileProvenanceByPath(report);
    expect(indexed.size).toBe(PROVENANCE_LABELS.length);
    expect(indexed.get("src/a.ts")?.label).toBe("agent_observed");
    expect(indexFileProvenanceByPath(null).size).toBe(0);
  });

  it("identifies 401/403 access-denied responses fail-closed", () => {
    expect(isProvenanceAccessDenied(new DeskApiError(403, "Forbidden"))).toBe(true);
    expect(isProvenanceAccessDenied(new DeskApiError(401, "Unauthorized"))).toBe(true);
    expect(isProvenanceAccessDenied(new DeskApiError(404, "Not Found"))).toBe(false);
    expect(isProvenanceAccessDenied(new DeskApiError(500, "Server Error"))).toBe(false);
    expect(isProvenanceAccessDenied(new Error("offline"))).toBe(false);
  });

  it("renders hooks safely in SSR without QueryClientProvider", () => {
    function Probe() {
      const rev = useReviewProvenance(3210);
      const task = useTaskProvenance("VRN-1221", { part: "R4" });
      return React.createElement("div", {
        "data-rev-pending": String(rev.isFetching),
        "data-task-pending": String(task.isFetching),
      });
    }

    const html = renderToStaticMarkup(React.createElement(Probe));
    expect(html).toContain('data-rev-pending="false"');
    expect(html).toContain('data-task-pending="false"');
  });
});

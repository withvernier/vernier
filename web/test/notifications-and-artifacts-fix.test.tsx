import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToReadableStream, renderToStaticMarkup } from "react-dom/server";
import {
  createMacosNotificationTracker,
  type MacosNotifyPayload,
} from "@/app/use-macos-bridge";
import {
  EntityProvenanceFooter,
  resolveTaskReviewContexts,
} from "@/features/desk/sheets/entity-provenance-footer";
import {
  ReviewArtifactsPanel,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-panel";
import {
  formatBrowserNotification,
  type PendingNotificationCandidate,
} from "@/lib/browser-notifications";
import type { DecisionLevel } from "@/lib/color-coding";
import type { StreamEntity } from "@/lib/stream-items";

const TREE_R1 = "233968b511112222333344445555666677778888";
const TREE_R2 = "10b81d8699990000aaaabbbbccccddddeeeeffff";
const TREE_R2_OLD = "deadbeef00001111222233334444555566667777";

function makeEntity(
  overrides: Partial<StreamEntity> & { id: string; code: string; level: DecisionLevel },
): StreamEntity {
  return {
    id: overrides.id,
    code: overrides.code,
    number: overrides.number ?? 569,
    title: overrides.title ?? `Задача ${overrides.code}`,
    kind: overrides.kind ?? "merge",
    level: overrides.level,
    risk: overrides.risk ?? "low",
    riskReason: overrides.riskReason ?? "Ожидает решения",
    origin: overrides.origin ?? "internal",
    isPending: overrides.isPending ?? true,
    state: overrides.state ?? "review",
    closedStatus: overrides.closedStatus ?? null,
    unread: overrides.unread ?? true,
    time: overrides.time ?? "сейчас",
    author: overrides.author ?? "Vernier",
    summary: overrides.summary ?? "Сводка",
    branch: overrides.branch ?? "feat/vrn-569-r1",
    sha: overrides.sha,
    part: overrides.part,
    parentTaskId: overrides.parentTaskId ?? null,
    paths: overrides.paths ?? [],
    unblocks: overrides.unblocks ?? [],
    openspecFiles: overrides.openspecFiles ?? [],
    parts: overrides.parts ?? [],
    runs: overrides.runs ?? [],
    inputChecks: overrides.inputChecks ?? [],
    history: overrides.history ?? [],
    letters: overrides.letters ?? [],
    timeline: overrides.timeline ?? [],
    markdownBody: overrides.markdownBody ?? "",
    hasConversation: overrides.hasConversation ?? false,
    hasDiff: overrides.hasDiff ?? true,
    liveRef: overrides.liveRef,
    reviewItem: overrides.reviewItem,
  };
}

function makeArtifact(overrides: Partial<ReviewArtifact> = {}): ReviewArtifact {
  return {
    id: 1,
    request_id: null,
    run_id: 700,
    task_key: "VRN-569",
    part_key: "R1",
    tree_sha: TREE_R1,
    kind: "command_log",
    provenance: "harness_captured",
    caption: "evaluate PASS: bun test",
    group_key: "",
    variant: "",
    media_type: "text/plain",
    size_bytes: 1024,
    blob_sha256: "blob123",
    content_url: "/api/review-artifacts/1/content",
    created_at: "2026-12-19T02:00:00Z",
    ...overrides,
  };
}

describe("VRN-593: public gate codes A1-A4 in macOS and browser notifications", () => {
  it("emits A1-A4 instead of L1-L4 in macOS native notification titles", () => {
    const sent: MacosNotifyPayload[] = [];
    const handlers = {
      notify: { postMessage: (payload: MacosNotifyPayload) => sent.push(payload) },
    };
    const tracker = createMacosNotificationTracker();
    tracker.sync({
      ready: true,
      scopeKey: "vernier:main",
      entities: [],
      enabled: true,
      handlers,
    });

    const cases: Array<{ level: DecisionLevel; gate: string; code: string; req: number }> = [
      { level: "L1", gate: "A1", code: "VRN-566", req: 1001 },
      { level: "L2", gate: "A2", code: "VRN-567", req: 1002 },
      { level: "L3", gate: "A3", code: "VRN-568", req: 1003 },
      { level: "L4", gate: "A4", code: "VRN-569", req: 1004 },
    ];
    const entities = cases.map((c) =>
      makeEntity({
        id: c.code,
        code: c.code,
        level: c.level,
        title: `P1 · Проверка ${c.gate}`,
        liveRef: { requestId: c.req },
      }),
    );

    const res = tracker.sync({
      ready: true,
      scopeKey: "vernier:main",
      entities,
      enabled: true,
      handlers,
    });

    expect(res.dispatched).toHaveLength(4);
    cases.forEach((c, idx) => {
      expect(sent[idx].title).toBe(`${c.code} · ${c.gate} ждёт решения`);
      expect(sent[idx].title).not.toContain(c.level);
    });
  });

  it("emits A1-A4 instead of L1-L4 in browser notification titles", () => {
    const pairs: Array<[DecisionLevel, string]> = [
      ["L1", "A1"],
      ["L2", "A2"],
      ["L3", "A3"],
      ["L4", "A4"],
    ];
    for (const [level, gate] of pairs) {
      const candidate: PendingNotificationCandidate = {
        key: `live-req-${level}`,
        code: "VRN-569",
        level,
        part: "R1",
        title: "Слияние ветки",
        summary: "Готово к решению",
      };
      const formatted = formatBrowserNotification(candidate, "live:vernier", "vernier", "main");
      expect(formatted.title).toBe(`vernier · main · ${gate} · VRN-569 (R1) — Слияние ветки`);
      expect(formatted.title).not.toContain(` ${level} `);
    }
  });
});

describe("VRN-593: multi-part expectedTreeShaByPart avoids false stale tree warnings", () => {
  it("resolves expectedTreeShaByPart for R1 and R2 and avoids false stale badge when request_id is null or mismatched", async () => {
    const evidenceFor = (sha: string) => [
      { scenario: "checks", required: true, status: "passed" as const, tree_sha: sha },
    ];
    const multiPartEntity = makeEntity({
      id: "VRN-569",
      code: "VRN-569",
      level: "L4",
      kind: "merge",
      state: "done",
      isPending: true,
      part: "R1",
      parts: [
        { key: "R1", text: "Part 1", state: "approved", paths: [], requiredChecks: [], requestId: 1101 },
        { key: "R2", text: "Part 2", state: "approved", paths: [], requiredChecks: [], requestId: 1102 },
      ],
      history: [
        { id: 1100, key: "plan", decision: "approve", at: "10:00", reason: "План" },
        { id: 1101, key: "R1", decision: "approve", at: "11:00", reason: "Ок R1", commitSha: "11111111", evidence: evidenceFor(TREE_R1) },
        { id: 1102, key: "R2", decision: "return", at: "11:30", reason: "Правка R2", commitSha: "22222222", evidence: evidenceFor(TREE_R2_OLD) },
        { id: 1103, key: "R2", decision: "approve", at: "12:00", reason: "Ок R2", commitSha: "33333333", evidence: evidenceFor(TREE_R2) },
      ],
      liveRef: {
        taskId: "VRN-569",
        requestId: 1101,
        partKey: "R1",
        evidence: evidenceFor(TREE_R1),
      },
    });

    const ctx = resolveTaskReviewContexts(multiPartEntity);
    expect(ctx.expectedTreeSha).toBe(TREE_R1);
    expect(ctx.expectedTreeShaByPart).toEqual({
      R1: TREE_R1,
      R2: TREE_R2,
    });

    const validArtifacts: ReviewArtifact[] = [
      makeArtifact({
        id: 1,
        request_id: null,
        part_key: "R1",
        tree_sha: TREE_R1,
        caption: "evaluate PASS: R1 checks",
        content_url: "/api/review-artifacts/1/content",
      }),
      makeArtifact({
        id: 2,
        request_id: 9999,
        part_key: "R2",
        tree_sha: TREE_R2,
        caption: "evaluate PASS: R2 checks",
        content_url: "/api/review-artifacts/2/content",
      }),
    ];

    const stream = await renderToReadableStream(
      React.createElement(EntityProvenanceFooter, {
        entity: multiPartEntity,
        initialArtifacts: validArtifacts,
      }),
    );
    await stream.allReady;
    const cleanHtml = await new Response(stream).text();

    expect(cleanHtml).not.toContain("дерево устарело");
    expect(cleanHtml).not.toContain("data-artifact-stale");
    expect(cleanHtml).not.toContain("data-artifacts-stale-summary");
    expect(cleanHtml).toContain("tree:233968b5, 10b81d86");

    const withStaleR2Html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestIds: ctx.requestIds,
        expectedTreeSha: ctx.expectedTreeSha,
        expectedTreeShaByRequest: ctx.expectedTreeShaByRequest,
        expectedTreeShaByPart: ctx.expectedTreeShaByPart,
        initialArtifacts: [
          validArtifacts[0],
          makeArtifact({
            id: 3,
            request_id: null,
            part_key: "R2",
            tree_sha: TREE_R2_OLD,
            caption: "evaluate PASS: stale R2",
            content_url: "/api/review-artifacts/3/content",
          }),
        ],
      }),
    );

    expect(withStaleR2Html).toContain('data-artifacts-stale-summary="true"');
    expect(withStaleR2Html).toContain("дерево устарело");
    expect(withStaleR2Html).toContain('data-artifact-stale="true"');
    expect(withStaleR2Html).toContain("(tree:deadbeef)");
  });

  it("does not compare an unmapped part against another part's expectedTreeSha in a multi-part task", () => {
    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestIds: [1101],
        expectedTreeSha: TREE_R1,
        expectedTreeShaByRequest: { 1101: TREE_R1 },
        expectedTreeShaByPart: { R1: TREE_R1 },
        initialArtifacts: [
          makeArtifact({
            id: 10,
            request_id: null,
            part_key: "R2",
            tree_sha: TREE_R2,
            caption: "evaluate PASS: R2 before R2 evidence arrives",
            content_url: "/api/review-artifacts/10/content",
          }),
        ],
      }),
    );

    expect(html).not.toContain("дерево устарело");
    expect(html).not.toContain("data-artifact-stale");
    expect(html).not.toContain("data-artifacts-stale-summary");
  });
});

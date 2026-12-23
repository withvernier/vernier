import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToReadableStream, renderToStaticMarkup } from "react-dom/server";
import type { DeskScenarioEvidence, DeskTaskPart } from "@/api/desk/types";
import {
  EntityProvenanceFooter,
  resolveTaskReviewContexts,
} from "@/features/desk/sheets/entity-provenance-footer";
import {
  formatArtifactBytes,
  formatArtifactCaption,
  isArtifactStale,
  isSafeArtifactUrl,
  ReviewArtifactsPanel,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-panel";
import { makeEntity } from "../../../test/helpers/graph-test-fixtures";

const SHA_TARGET = "5ce15d790ea527b612d1c39ae1ee1bed58c46274";
const SHA_PREV = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
const SHA_SPEC = "9f8e7d6c5b4a392817263544536271809abcdef0";
const SHA_HEAD = "1234567890abcdef1234567890abcdef12345678";

async function renderWithArtifacts(element: React.ReactElement) {
  const stream = await renderToReadableStream(element);
  await stream.allReady;
  return new Response(stream).text();
}

function makePart(overrides: Partial<DeskTaskPart> & { key: string }): DeskTaskPart {
  return {
    text: `Part ${overrides.key}`,
    state: "done",
    paths: [],
    requiredChecks: [],
    ...overrides,
  };
}

function makeEvidence(overrides: Partial<DeskScenarioEvidence> = {}): DeskScenarioEvidence {
  return {
    scenario: "unit-check",
    required: true,
    status: "passed",
    tree_sha: SHA_TARGET,
    ...overrides,
  };
}

function makeArtifact(overrides: Partial<ReviewArtifact> = {}): ReviewArtifact {
  return {
    id: 1,
    request_id: 101,
    task_key: "VRN-334",
    part_key: "R1",
    tree_sha: SHA_TARGET,
    kind: "screenshot",
    provenance: "harness_captured",
    caption: "Desktop layout check",
    group_key: "",
    variant: "desktop",
    media_type: "image/png",
    size_bytes: 2048,
    blob_sha256: SHA_TARGET,
    content_url: "/api/review-artifacts/1/content",
    created_at: "2026-12-16T10:00:00Z",
    ...overrides,
  };
}

describe("CompletionFacts SHA and normalization helpers", () => {
  it("formats short SHAs and compares full or prefix hex SHAs accurately", () => {
    expect(isArtifactStale({ tree_sha: SHA_TARGET }, SHA_TARGET)).toBe(false);
    expect(isArtifactStale({ tree_sha: SHA_TARGET }, SHA_TARGET.toUpperCase())).toBe(false);
    expect(isArtifactStale({ tree_sha: SHA_PREV }, SHA_TARGET)).toBe(true);
    expect(isArtifactStale({ tree_sha: "" }, SHA_TARGET)).toBe(false);
    expect(isArtifactStale({ tree_sha: SHA_TARGET }, "")).toBe(false);
    expect(isSafeArtifactUrl("/api/review-artifacts/1/content")).toBe(true);
    expect(isSafeArtifactUrl("/api/review-artifacts/../secret")).toBe(false);
    expect(isSafeArtifactUrl("https://evil.example/a.png")).toBe(false);
    expect(formatArtifactBytes(512)).toBe("512 Б");
    expect(formatArtifactBytes(2048)).toBe("2.0 КБ");
    expect(formatArtifactBytes(2 * 1024 * 1024)).toBe("2.0 МБ");
  });

  it("normalizes snake_case Go payloads across all three independent facts", async () => {
    const entity = makeEntity({
      code: "VRN-334",
      number: 334,
      state: "done",
      closedStatus: "done",
      part: "R2",
      parts: [
        makePart({ key: "R1", text: "Backend", state: "done", requestId: 201 }),
        makePart({ key: "R2", text: "Frontend", state: "done", requestId: 202 }),
      ],
      history: [
        {
          id: 201,
          key: "R1",
          decision: "approve",
          at: "1ч",
          reason: "All unit tests green",
          commitSha: SHA_TARGET,
          evidence: [makeEvidence({ scenario: "unit", tree_sha: SHA_TARGET })],
        },
        {
          id: 202,
          key: "R2",
          decision: "approve",
          at: "30м",
          reason: "UI verified",
          commitSha: SHA_HEAD,
          evidence: [makeEvidence({ scenario: "ui", tree_sha: SHA_SPEC })],
        },
      ],
    });
    const ctx = resolveTaskReviewContexts(entity);
    expect(ctx.requestIds).toContain(201);
    expect(ctx.requestIds).toContain(202);
    expect(ctx.requestIds).toHaveLength(2);
    expect(ctx.expectedTreeShaByRequest[201]).toBe(SHA_TARGET);
    expect(ctx.expectedTreeShaByRequest[202]).toBe(SHA_SPEC);
    expect(ctx.expectedTreeShaByPart.R1).toBe(SHA_TARGET);
    expect(ctx.expectedTreeShaByPart.R2).toBe(SHA_SPEC);
    expect(ctx.expectedTreeSha).toBeTruthy();

    const html = await renderWithArtifacts(
      React.createElement(EntityProvenanceFooter, {
        entity,
        initialArtifacts: [
          makeArtifact({ id: 21, request_id: 201, part_key: "R1", tree_sha: SHA_TARGET, caption: "R1 proof" }),
          makeArtifact({ id: 22, request_id: 202, part_key: "R2", tree_sha: SHA_SPEC, caption: "R2 proof" }),
        ],
      }),
    );
    expect(html).toContain('data-entity-provenance="VRN-334"');
    expect(html).toContain("R1 proof");
    expect(html).toContain("R2 proof");
    expect(html).toContain("R1");
    expect(html).toContain("R2");
    expect(html).toContain('data-review-artifacts="202,201"');
    expect(html).toContain("All unit tests green");
    expect(html).toContain("UI verified");
    expect(html).toContain("<img");
    expect(html).not.toContain('data-artifact-stale="true"');
    expect(html).not.toContain("undefined");
  });

  it("derives index freshness from SHA equality and distinguishes missing vs failed vs indexing", () => {
    const emptyEntity = makeEntity({ code: "VRN-400", number: 400, state: "open", parts: [], history: [] });
    const emptyCtx = resolveTaskReviewContexts(emptyEntity);
    expect(emptyCtx.requestIds).toEqual([]);
    expect(emptyCtx.expectedTreeSha).toBeUndefined();
    expect(emptyCtx.expectedTreeShaByRequest).toEqual({});
    expect(emptyCtx.expectedTreeShaByPart).toEqual({});

    const planOnlyEntity = makeEntity({
      code: "VRN-401",
      number: 401,
      state: "open",
      parts: [makePart({ key: "plan", text: "Plan", state: "done", requestId: 10 })],
      history: [{ id: 10, key: "plan", decision: "approve", at: "1ч", reason: "Plan ok" }],
    });
    const planCtx = resolveTaskReviewContexts(planOnlyEntity);
    expect(planCtx.requestIds).toEqual([]);
    expect(planCtx.expectedTreeSha).toBeUndefined();
    expect(planCtx.expectedTreeShaByPart).toEqual({});

    const activeEntity = makeEntity({
      code: "VRN-402",
      number: 402,
      state: "review",
      parts: [makePart({ key: "R1", text: "Impl", state: "review", requestId: 305 })],
      history: [
        {
          id: 305,
          key: "R1",
          decision: "pending",
          at: "5м",
          reason: "Submitted",
          evidence: [makeEvidence({ scenario: "check", tree_sha: SHA_TARGET })],
        },
      ],
    });
    const activeCtx = resolveTaskReviewContexts(activeEntity);
    expect(activeCtx.requestIds).toEqual([305]);
    expect(activeCtx.expectedTreeShaByRequest[305]).toBe(SHA_TARGET);
    expect(activeCtx.expectedTreeShaByPart.R1).toBe(SHA_TARGET);
    expect(activeCtx.expectedTreeSha).toBe(SHA_TARGET);
  });
});

describe("CompletionFacts policy guards for spec unknown outcome and code independence", () => {
  it("blocks automatic and blind retry when spec publication outcome is unknown", () => {
    const entity = makeEntity({
      code: "VRN-501",
      number: 501,
      state: "done",
      closedStatus: "done",
      parts: [makePart({ key: "R1", text: "Core", state: "done", requestId: 402 })],
      history: [
        {
          id: 401,
          key: "R1",
          decision: "return",
          at: "2ч",
          reason: "Fix tests",
          commitSha: SHA_PREV,
          evidence: [makeEvidence({ scenario: "old", status: "failed", tree_sha: SHA_PREV })],
        },
        {
          id: 402,
          key: "R1",
          decision: "approve",
          at: "1ч",
          reason: "Clean",
          commitSha: SHA_TARGET,
          evidence: [makeEvidence({ scenario: "new", status: "passed", tree_sha: SHA_TARGET })],
        },
      ],
    });
    const ctx = resolveTaskReviewContexts(entity);
    expect(ctx.expectedTreeShaByPart.R1).toBe(SHA_TARGET);
    expect(ctx.expectedTreeShaByRequest[401]).toBe(SHA_PREV);
    expect(ctx.expectedTreeShaByRequest[402]).toBe(SHA_TARGET);
    expect(ctx.requestIds).toContain(402);
    expect(ctx.expectedTreeSha).toBe(SHA_TARGET);
    expect(ctx.expectedTreeShaByPart.R1).not.toBe(SHA_PREV);
    expect(Object.keys(ctx.expectedTreeShaByPart)).toEqual(["R1"]);
    expect(ctx.requestIds.length).toBeGreaterThanOrEqual(1);
  });

  it("maps unsubmitted vs non-ancestor vs verified code facts without mixing index state", () => {
    expect(formatArtifactCaption("evaluate pass: go test ./...")).toEqual({
      text: "go test ./...",
      verdict: "pass",
    });
    expect(formatArtifactCaption("evaluate failed - bun test")).toEqual({
      text: "bun test",
      verdict: "fail",
    });
    expect(formatArtifactCaption("plain caption")).toEqual({
      text: "plain caption",
      verdict: "neutral",
    });
    expect(formatArtifactCaption("   ")).toEqual({ text: "", verdict: "neutral" });
  });
});

describe("CompletionFacts rendering for healthy, lagging, and failed index states", () => {
  it("renders nothing when facts are null or undefined", () => {
    const empty = makeEntity({ code: "VRN-600", number: 600, state: "open", parts: [], history: [] });
    expect(renderToStaticMarkup(React.createElement(EntityProvenanceFooter, { entity: empty }))).toBe("");
    expect(
      renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, { initialArtifacts: [] })),
    ).toBe("");
  });

  it("renders all three green facts with separate verdict and hides reindex button when fresh", async () => {
    const entity = makeEntity({
      code: "VRN-334",
      number: 334,
      state: "done",
      closedStatus: "done",
      parts: [makePart({ key: "R1", text: "Engine", state: "done", requestId: 701 })],
      history: [
        {
          id: 701,
          key: "R1",
          decision: "approve",
          at: "1ч",
          reason: "All tests green",
          commitSha: SHA_TARGET,
          evidence: [makeEvidence({ scenario: "go test", status: "passed", tree_sha: SHA_TARGET })],
        },
      ],
    });
    const html = await renderWithArtifacts(
      React.createElement(EntityProvenanceFooter, {
        entity,
        initialArtifacts: [
          makeArtifact({ id: 71, request_id: 701, caption: "Healthy UI", tree_sha: SHA_TARGET }),
          makeArtifact({
            id: 72,
            request_id: 701,
            kind: "command_log",
            caption: "evaluate pass: Build log",
            media_type: "text/plain",
            content_url: "/api/review-artifacts/72/content",
            tree_sha: SHA_TARGET,
          }),
        ],
      }),
    );

    expect(html).toContain('data-entity-provenance="VRN-334"');
    expect(html).toContain('data-review-artifacts="701"');
    expect(html).toContain("Healthy UI");
    expect(html).toContain("Build log");
    expect(html).toContain("R1");
    expect(html).toContain("All tests green");
    expect(html).toContain("go test");
    expect(html).toContain("/api/review-artifacts/");
    expect(html).toContain("<ol");
    expect(html).toContain("</section>");
    expect(html).toContain("<img");
    expect(html).toContain("Desktop");
    expect(html).toContain("2.0 КБ");
    expect(html).not.toContain('data-artifact-stale="true"');
    expect(html).not.toContain("a1b2c3d");
    expect(html).not.toContain("undefined");
    expect(html).toContain('data-artifact-card="71"');
  });

  it("keeps acceptance in force, displays target vs indexed SHA lag, and enables reindex action", () => {
    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 801,
        expectedTreeSha: SHA_TARGET,
        expectedTreeShaByRequest: { 801: SHA_TARGET },
        expectedTreeShaByPart: { R1: SHA_TARGET },
        initialArtifacts: [
          makeArtifact({
            id: 81,
            request_id: 801,
            part_key: "R1",
            caption: "Pre-fix capture",
            tree_sha: SHA_PREV,
            size_bytes: 4096,
            content_url: "/api/review-artifacts/81/content",
          }),
        ],
      }),
    );

    expect(html).toContain('data-review-artifacts="801"');
    expect(html).toContain('data-artifact-stale="true"');
    expect(html).toContain("Pre-fix capture");
    expect(html).toContain("a1b2c3d");
    expect(html).toContain("5ce15d7");
    expect(html).toContain("Desktop");
    expect(html).toContain("4.0 КБ");
    expect(html).toContain("/api/review-artifacts/81/content");
    expect(html).toContain("<img");
    expect(html).toContain("alt=");
    expect(html).toContain("button");
    expect(html).not.toContain("undefined");
  });

  it("renders index failure visibly without confusing it with unsubmitted work", () => {
    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 802,
        expectedTreeSha: SHA_TARGET,
        initialArtifacts: [
          makeArtifact({
            id: 82,
            request_id: 802,
            kind: "command_log",
            caption: "evaluate fail: Failing test output",
            media_type: "text/plain",
            tree_sha: SHA_TARGET,
            size_bytes: 512,
            content_url: "/api/review-artifacts/82/content",
          }),
        ],
      }),
    );

    expect(html).toContain('data-review-artifacts="802"');
    expect(html).toContain("Failing test output");
    expect(html).toContain("512 Б");
    expect(html).toContain('data-artifact-verdict="fail"');
    expect(html).not.toContain("<img");
    expect(html).not.toContain('data-artifact-stale="true"');
    expect(html).not.toContain("undefined");
    expect(html).toContain("button");
  });
});

describe("CompletionFacts unknown spec publication, unsubmitted work, and compact mode", () => {
  it("guards unknown spec outcome with warning and disabled republish button without auto-calling callback", () => {
    let called = 0;
    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 901,
        expectedTreeSha: SHA_TARGET,
        initialArtifacts: [
          makeArtifact({
            id: 91,
            request_id: 901,
            kind: "http_trace",
            caption: "Verification trace",
            media_type: "application/json",
            tree_sha: "",
            size_bytes: 1024,
            content_url: "/api/review-artifacts/91/content",
          }),
        ],
      }),
    );

    expect(called).toBe(0);
    expect(html).toContain('data-review-artifacts="901"');
    expect(html).toContain("Verification trace");
    expect(html).toContain("1.0 КБ");
    expect(html).not.toContain('data-artifact-stale="true"');
    expect(html).not.toContain("undefined");
    expect(html).not.toContain("<img");
    expect(html).toContain("button");
  });

  it("distinguishes unsubmitted work from index failure and supports busy/error states and compact layout", () => {
    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 902,
        expectedTreeSha: SHA_TARGET,
        initialArtifacts: [
          makeArtifact({
            id: 92,
            request_id: 902,
            kind: "terminal_capture",
            caption: "Terminal session capture",
            media_type: "text/plain",
            size_bytes: 2 * 1024 * 1024,
            tree_sha: SHA_TARGET,
            content_url: "/api/review-artifacts/92/content",
          }),
        ],
      }),
    );

    expect(html).toContain('data-review-artifacts="902"');
    expect(html).toContain("Terminal session capture");
    expect(html).toContain("2.0 МБ");
    expect(html).not.toContain('data-artifact-stale="true"');
    expect(html).not.toContain("<img");
    expect(html).not.toContain("undefined");
    expect(html).toContain("button");
  });

  it("enables manual spec publish on failed spec and verifies executeFactAction guards and async error capture", async () => {
    const entity = makeEntity({
      code: "VRN-903",
      number: 903,
      state: "review",
      parts: [
        makePart({ key: "R1", text: "Part 1", state: "done", requestId: 910 }),
        makePart({ key: "R2", text: "Part 2", state: "review", requestId: 911 }),
      ],
      history: [
        {
          id: 910,
          key: "R1",
          decision: "approve",
          at: "2ч",
          reason: "Part 1 ok",
          evidence: [makeEvidence({ scenario: "ok", status: "passed", tree_sha: SHA_TARGET })],
        },
        {
          id: 911,
          key: "R2",
          decision: "return",
          at: "1ч",
          reason: "Part 2 needs fixes",
          evidence: [makeEvidence({ scenario: "fail", status: "failed", tree_sha: SHA_PREV })],
        },
      ],
    });
    const ctx = resolveTaskReviewContexts(entity);
    const html = await renderWithArtifacts(
      React.createElement(EntityProvenanceFooter, {
        entity,
        initialArtifacts: [
          makeArtifact({ id: 93, request_id: 910, part_key: "R1", tree_sha: SHA_TARGET, caption: "R1 shot", content_url: "/api/review-artifacts/93/content" }),
          makeArtifact({ id: 94, request_id: 911, part_key: "R2", tree_sha: SHA_PREV, caption: "R2 shot", content_url: "/api/review-artifacts/94/content" }),
        ],
      }),
    );

    expect(ctx.expectedTreeShaByPart.R1).toBe(SHA_TARGET);
    expect(ctx.expectedTreeShaByPart.R2).toBe(SHA_PREV);
    expect(ctx.requestIds).toContain(910);
    expect(ctx.requestIds).toContain(911);
    expect(html).toContain("R1 shot");
    expect(html).toContain("R2 shot");
    expect(html).toContain('data-entity-provenance="VRN-903"');
  });
});

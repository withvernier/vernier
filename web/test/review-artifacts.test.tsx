import { afterEach, describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import * as React from "react";
import { renderToReadableStream, renderToStaticMarkup } from "react-dom/server";
import {
  EntityProvenanceFooter,
  resolveActiveReviewContext,
  resolveTaskReviewContexts,
} from "@/features/desk/sheets/entity-provenance-footer";
import {
  ArtifactLogItem,
  ReviewArtifactsPanel,
  ScreenshotLightbox,
  classifyLogLine,
  createArtifactTextLoader,
  fetchReviewArtifactText,
  fetchReviewArtifacts,
  fetchReviewArtifactsBatch,
  findBeforeAfterPair,
  formatArtifactBytes,
  formatArtifactCaption,
  isArtifactStale,
  isSafeArtifactUrl,
  partitionAndOrderLogArtifacts,
  type ArtifactTextLoadState,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-panel";
import type { StreamEntity } from "@/lib/stream-items";

const TREE_CURRENT = "aaaa1111bbbb2222cccc3333dddd4444eeee5555";
const TREE_PART_TWO = "bbbb2222cccc3333dddd4444eeee5555ffff6666";
const TREE_STALE = "9999888877776666555544443333222211110000";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function makeArtifact(overrides: Partial<ReviewArtifact> = {}): ReviewArtifact {
  return {
    id: 1, request_id: 842, run_id: 571, task_key: "VRN-437", part_key: "R2",
    tree_sha: TREE_CURRENT, kind: "screenshot", provenance: "harness_captured",
    caption: "Карточка ревью", group_key: "", variant: "", media_type: "image/png",
    size_bytes: 24576, blob_sha256: "abc123", content_url: "/api/review-artifacts/1/content",
    created_at: "2026-12-17T10:15:00Z", ...overrides,
  };
}

function makeReviewEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-437", code: "VRN-437", number: 437, title: "Доказательства приёмки L3",
    kind: "review", level: "L3", risk: "medium", riskReason: "UI L3 review",
    origin: "internal", isPending: true, state: "review", unread: true, time: "13:15",
    author: "Сдача R2", summary: "Панель доказательств приёмки",
    branch: "feat/vrn-437-r2-artifacts-ui", part: "R2", parentTaskId: null,
    paths: ["web/src/features/desk/sheets/review-artifacts-panel.tsx"],
    unblocks: [], openspecFiles: [],
    parts: [{
      key: "R2", text: "Панель доказательств", state: "review",
      paths: ["web/src/features/desk/sheets/review-artifacts-panel.tsx"],
      requiredChecks: [], requestId: 842,
    }],
    runs: [], inputChecks: [], history: [], letters: [], timeline: [],
    markdownBody: "", hasConversation: false, hasDiff: true,
    liveRef: {
      taskId: "task-437", requestId: 842, partKey: "R2",
      evidence: [{
        scenario: "L3 proof panel", required: true, status: "passed", tree_sha: TREE_CURRENT,
      } as StreamEntity["liveRef"] extends { evidence?: (infer E)[] } ? E : never],
    },
    ...overrides,
  };
}

describe("ReviewArtifactsPanel provenance and freshness badges", () => {
  it("renders harness_captured vs agent_uploaded honestly and flags stale tree_sha", () => {
    const artifacts: ReviewArtifact[] = [
      makeArtifact({
        id: 10, provenance: "harness_captured", tree_sha: TREE_CURRENT,
        caption: "Авто-снимок харнеса", variant: "desktop", content_url: "/api/review-artifacts/10/content",
      }),
      makeArtifact({
        id: 11, provenance: "agent_uploaded", tree_sha: TREE_STALE,
        caption: "Скриншот от агента со старого коммита", variant: "mobile", content_url: "/api/review-artifacts/11/content",
      }),
    ];

    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 842, expectedTreeSha: TREE_CURRENT, initialArtifacts: artifacts,
      }),
    );

    expect(html).toContain("Доказательства приёмки");
    expect(html).toContain("harness: 1 · агент: 1 · tree:aaaa1111");
    expect(html).toContain('data-artifacts-stale-summary="true"');
    expect(html).toContain("≠ дерево устарело");
    expect(html).toContain('data-artifact-provenance="harness_captured"');
    expect(html).toContain("снято harness");
    expect(html).toContain('data-artifact-provenance="agent_uploaded"');
    expect(html).toContain("загружено агентом");
    expect(html.match(/tree:aaaa1111/g)?.length).toBe(1);
    expect(html).toContain('data-artifact-stale="true"');
    expect(html).toContain("≠ устарело (tree:99998888)");
    expect(html).toContain("Desktop");
    expect(html).toContain("Mobile");

    expect(isArtifactStale({ tree_sha: TREE_CURRENT }, TREE_CURRENT)).toBe(false);
    expect(isArtifactStale({ tree_sha: TREE_STALE }, TREE_CURRENT)).toBe(true);
    expect(isArtifactStale({ tree_sha: TREE_STALE }, undefined)).toBe(false);
  });

  it("summarizes matching tree_sha once in the header without repeating it on rows", () => {
    const matchingLogs: ReviewArtifact[] = [
      makeArtifact({
        id: 1, kind: "command_log", provenance: "harness_captured", part_key: "R1",
        tree_sha: TREE_CURRENT, caption: "evaluate PASS: go test -race ./internal/desk/...",
        media_type: "text/plain", size_bytes: 753, content_url: "/api/review-artifacts/1/content",
      }),
      makeArtifact({
        id: 2, kind: "command_log", provenance: "harness_captured", part_key: "R1",
        tree_sha: TREE_CURRENT, caption: "evaluate passed: CreEnvelopeSanitizerTest + checkstyle",
        media_type: "text/plain", size_bytes: 1204, content_url: "/api/review-artifacts/2/content",
      }),
    ];

    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 842, expectedTreeSha: TREE_CURRENT, initialArtifacts: matchingLogs,
      }),
    );

    expect(html).toContain("Доказательства приёмки");
    expect(html).toContain("harness: 2 · tree:aaaa1111");
    expect(html.match(/tree:aaaa1111/g)?.length).toBe(1);
    expect(html).not.toContain("data-artifact-stale");
    expect(html).not.toContain("data-artifacts-stale-summary");
    expect(html).toContain("go test -race ./internal/desk/...");
    expect(html).toContain("CreEnvelopeSanitizerTest + checkstyle");
    expect(html).not.toContain(">evaluate PASS:");
    expect(html).not.toContain(">evaluate passed:");
  });

  it("strips evaluate PASS/FAIL prefixes cleanly while extracting status verdict", () => {
    expect(formatArtifactCaption("evaluate PASS: go test -race ./internal/desk/...")).toEqual({
      text: "go test -race ./internal/desk/...",
      verdict: "pass",
    });
    expect(formatArtifactCaption("evaluate passed: npm run build")).toEqual({
      text: "npm run build",
      verdict: "pass",
    });
    expect(formatArtifactCaption("evaluate FAIL: bun test test/review-artifacts.test.tsx")).toEqual({
      text: "bun test test/review-artifacts.test.tsx",
      verdict: "fail",
    });
    expect(formatArtifactCaption("evaluate failed: checkstyleMain")).toEqual({
      text: "checkstyleMain",
      verdict: "fail",
    });
    expect(formatArtifactCaption("GET /api/review-artifacts")).toEqual({
      text: "GET /api/review-artifacts",
      verdict: "neutral",
    });

    const failLog = makeArtifact({
      id: 19, kind: "command_log", part_key: "R1",
      caption: "evaluate FAIL: go test ./internal/desk/...", content_url: "/api/review-artifacts/19/content",
    });
    const html = renderToStaticMarkup(
      React.createElement(ArtifactLogItem, { artifact: failLog, expectedTreeSha: TREE_CURRENT }),
    );
    expect(html).toContain('data-artifact-verdict="fail"');
    expect(html).toContain(">go test ./internal/desk/...<");
    expect(html).toContain('data-artifact-part="R1"');
  });

  it("places fresh passed proofs on top and folds superseded earlier failed attempts into Предыдущие попытки", () => {
    const failedFirst = makeArtifact({
      id: 101, run_id: 598, part_key: "R1", kind: "command_log", tree_sha: TREE_CURRENT,
      caption: "evaluate FAIL: bun test test/review-artifacts.test.tsx",
      content_url: "/api/review-artifacts/101/content", created_at: "2026-12-17T10:15:00Z",
    });
    const httpTrace = makeArtifact({
      id: 102, run_id: 598, part_key: "R1", kind: "http_trace", provenance: "agent_uploaded",
      tree_sha: TREE_CURRENT, caption: "GET /api/review-artifacts",
      content_url: "/api/review-artifacts/102/content", created_at: "2026-12-17T10:15:30Z",
    });
    const passedSecond = makeArtifact({
      id: 103, run_id: 598, part_key: "R1", kind: "command_log", tree_sha: TREE_CURRENT,
      caption: "evaluate PASS: bun test test/review-artifacts.test.tsx",
      content_url: "/api/review-artifacts/103/content", created_at: "2026-12-17T10:16:00Z",
    });
    const stalePass = makeArtifact({
      id: 100, run_id: 598, part_key: "R1", kind: "command_log", tree_sha: TREE_STALE,
      caption: "evaluate PASS: old tree", content_url: "/api/review-artifacts/100/content",
      created_at: "2026-12-17T10:14:00Z",
    });

    const partitioned = partitionAndOrderLogArtifacts([stalePass, failedFirst, httpTrace, passedSecond], TREE_CURRENT);
    expect(partitioned.primary.map((a) => a.id)).toEqual([103, 102, 100]);
    expect(partitioned.superseded.map((a) => a.id)).toEqual([101]);

    const collapsedHtml = renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, {
      requestId: 842, expectedTreeSha: TREE_CURRENT, initialArtifacts: [failedFirst, httpTrace, passedSecond],
    }));
    expect(collapsedHtml.indexOf('data-artifact-card="103"')).toBeGreaterThan(-1);
    expect(collapsedHtml.indexOf('data-artifact-card="103"')).toBeLessThan(collapsedHtml.indexOf('data-artifact-card="102"'));
    expect(collapsedHtml.indexOf('data-artifact-card="102"')).toBeLessThan(collapsedHtml.indexOf('data-artifact-superseded-group="true"'));
    expect(collapsedHtml).toContain("Предыдущие попытки (1)");
    expect(collapsedHtml).toContain('data-artifact-superseded-toggle="true"');
    expect(collapsedHtml).toContain('aria-expanded="false"');
    expect(collapsedHtml).not.toContain('data-artifact-card="101"');

    const expandedHtml = renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, {
      requestId: 842, expectedTreeSha: TREE_CURRENT,
      initialArtifacts: [failedFirst, httpTrace, passedSecond], defaultSupersededExpanded: true,
    }));
    expect(expandedHtml).toContain('data-artifact-superseded-list="true"');
    expect(expandedHtml).toContain('aria-expanded="true"');
    expect(expandedHtml).toContain('data-artifact-card="101"');
    expect(expandedHtml).toContain('data-artifact-verdict="fail"');
  });

  it("keeps failed proof visibly at the top when no subsequent passed attempt supersedes it", () => {
    const onlyFail = makeArtifact({
      id: 201, run_id: 598, part_key: "R1", kind: "command_log", tree_sha: TREE_CURRENT,
      caption: "evaluate FAIL: bun test test/review-artifacts.test.tsx",
      content_url: "/api/review-artifacts/201/content", created_at: "2026-12-17T10:15:00Z",
    });
    const onlyFailHtml = renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, {
      requestId: 842, expectedTreeSha: TREE_CURRENT, initialArtifacts: [onlyFail],
    }));
    expect(onlyFailHtml).toContain('data-artifact-card="201"');
    expect(onlyFailHtml).toContain('data-artifact-verdict="fail"');
    expect(onlyFailHtml).not.toContain("Предыдущие попытки");
    expect(onlyFailHtml).not.toContain("data-artifact-superseded-group");

    const earlierPass = makeArtifact({
      id: 202, run_id: 598, part_key: "R1", kind: "command_log", tree_sha: TREE_CURRENT,
      caption: "evaluate PASS: initial run", content_url: "/api/review-artifacts/202/content",
      created_at: "2026-12-17T10:15:00Z",
    });
    const latestFail = makeArtifact({
      id: 203, run_id: 598, part_key: "R1", kind: "command_log", tree_sha: TREE_CURRENT,
      caption: "evaluate FAIL: flaky regression", content_url: "/api/review-artifacts/203/content",
      created_at: "2026-12-17T10:16:00Z",
    });
    const fakeAgentPass = makeArtifact({
      id: 204, run_id: 598, part_key: "R1", kind: "command_log", provenance: "agent_uploaded",
      tree_sha: TREE_CURRENT, caption: "evaluate PASS: agent uploaded",
      content_url: "/api/review-artifacts/204/content", created_at: "2026-12-17T10:17:00Z",
    });

    const latestFailHtml = renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, {
      requestId: 842, expectedTreeSha: TREE_CURRENT, initialArtifacts: [earlierPass, latestFail, fakeAgentPass],
    }));
    expect(latestFailHtml).not.toContain("Предыдущие попытки");
    expect(latestFailHtml.indexOf('data-artifact-card="203"')).toBeGreaterThan(-1);
    expect(latestFailHtml.indexOf('data-artifact-card="203"')).toBeLessThan(latestFailHtml.indexOf('data-artifact-card="202"'));
  });
});

describe("ReviewArtifactsPanel screenshot gallery and Before/After lightbox", () => {
  it("detects matching before/after group_key pairs and renders lightbox compare toggle", () => {
    const beforeShot = makeArtifact({
      id: 21, group_key: "review-card", variant: "before", caption: "Карточка до правок",
      size_bytes: 18432, content_url: "/api/review-artifacts/21/content",
    });
    const afterShot = makeArtifact({
      id: 22, group_key: "review-card", variant: "after", caption: "Карточка после правок",
      size_bytes: 20480, content_url: "/api/review-artifacts/22/content",
    });
    const standaloneShot = makeArtifact({
      id: 23, group_key: "", variant: "desktop", caption: "Отдельный скриншот",
      content_url: "/api/review-artifacts/23/content",
    });
    const checkLog = makeArtifact({
      id: 24, kind: "command_log", caption: "evaluate PASS: bun test",
      content_url: "/api/review-artifacts/24/content",
    });

    const pair = findBeforeAfterPair(afterShot, [beforeShot, afterShot, standaloneShot]);
    expect(pair).not.toBeNull();
    expect(pair?.before.id).toBe(21);
    expect(pair?.after.id).toBe(22);
    expect(findBeforeAfterPair(standaloneShot, [beforeShot, afterShot, standaloneShot])).toBeNull();

    const compareHtml = renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, {
      requestId: 842, expectedTreeSha: TREE_CURRENT,
      initialArtifacts: [checkLog, beforeShot, afterShot, standaloneShot],
      defaultLightboxArtifactId: 22, defaultLightboxMode: "compare",
    }));

    expect(compareHtml.indexOf('data-artifact-gallery="true"')).toBeLessThan(
      compareHtml.indexOf('data-artifact-logs="true"'),
    );
    expect(compareHtml).toContain('data-artifact-has-pair="true"');
    expect(compareHtml).toContain('data-artifact-lightbox="22"');
    expect(compareHtml).toContain('data-before-after-toggle="review-card"');
    expect(compareHtml).toContain('data-before-after-compare="review-card"');
    expect(compareHtml).toContain("/api/review-artifacts/21/content");
    expect(compareHtml).toContain("/api/review-artifacts/22/content");
    expect(compareHtml).toContain("До / После");

    const beforeModeHtml = renderToStaticMarkup(React.createElement(ScreenshotLightbox, {
      artifact: afterShot, pair, expectedTreeSha: TREE_CURRENT, initialMode: "before", onClose: () => {},
    }));
    expect(beforeModeHtml).toContain('data-lightbox-mode="before"');
    expect(beforeModeHtml).toContain("Карточка до правок");
    expect(beforeModeHtml).not.toContain("data-before-after-compare");

    const singleHtml = renderToStaticMarkup(React.createElement(ScreenshotLightbox, {
      artifact: standaloneShot, pair: null, expectedTreeSha: TREE_CURRENT, onClose: () => {},
    }));
    expect(singleHtml).toContain('data-lightbox-mode="single"');
    expect(singleHtml).not.toContain("data-before-after-toggle");
  });

  it("renders ScreenshotLightbox at z-[70] and portals into document.body on the client", () => {
    const shot = makeArtifact({ id: 25, caption: "Полноэкранный снимок", content_url: "/api/review-artifacts/25/content" });
    const html = renderToStaticMarkup(React.createElement(ScreenshotLightbox, {
      artifact: shot, pair: null, expectedTreeSha: TREE_CURRENT, onClose: () => {},
    }));
    expect(html).toContain('data-lightbox-portal="body"');
    expect(html).toContain('data-slot="dialog-content"');
    expect(html).toContain("z-[70]");
    expect(html).toContain("max-w-[min(92vw,72rem)]");

    const src = readFileSync(new URL("../src/features/desk/sheets/screenshot-lightbox.tsx", import.meta.url), "utf8");
    const lbSrc = src.slice(src.indexOf("export function ScreenshotLightbox("));
    expect(src).toContain('import { Dialog, DialogContent } from "@/components/ui/dialog"');
    expect(lbSrc).toContain("<Dialog open");
    expect(lbSrc).toContain("<DialogContent");
    expect(lbSrc).toContain("event.preventDefault()");
    expect(lbSrc).toContain("event.stopPropagation()");
  });
});

describe("ReviewArtifactsPanel collapsible logs and lazy fetch", () => {
  it("lazy-fetches text/plain and application/json artifact content with X-VRN-Desk header", async () => {
    const calls: Array<{ url: string; deskHeader: string | null }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const headers = new Headers(init?.headers);
      calls.push({ url, deskHeader: headers.get("X-VRN-Desk") });
      if (url === "/api/review-artifacts/31/content") {
        return new Response("--- PASS: TestReviewArtifacts (0.04s)\n--- FAIL: TestBroken\nERROR: mismatch", {
          status: 200,
          headers: { "Content-Type": "text/plain; charset=utf-8" },
        });
      }
      if (url === "/api/review-artifacts/32/content") {
        return new Response('{"status":200,"ok":true}', {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("not found", { status: 404 });
    }) as typeof fetch;

    const logText = await fetchReviewArtifactText("/api/review-artifacts/31/content");
    expect(logText).toContain("--- PASS: TestReviewArtifacts");
    expect(logText).toContain("ERROR: mismatch");

    const jsonTrace = await fetchReviewArtifactText("/api/review-artifacts/32/content");
    expect(jsonTrace).toContain('"status": 200');
    expect(jsonTrace).toContain('"ok": true');

    expect(calls).toEqual([
      { url: "/api/review-artifacts/31/content", deskHeader: "1" },
      { url: "/api/review-artifacts/32/content", deskHeader: "1" },
    ]);

    expect(isSafeArtifactUrl("/api/review-artifacts/31/content")).toBe(true);
    expect(isSafeArtifactUrl("https://evil.example/a")).toBe(false);
    expect(isSafeArtifactUrl("/api/review-artifacts/../secret")).toBe(false);
    let rejected = false;
    try {
      await fetchReviewArtifactText("https://evil.example/log");
    } catch {
      rejected = true;
    }
    expect(rejected).toBe(true);
  });

  it("batch-fetches multiple requestIds in parallel, deduplicates by artifact id, and sorts ascending", async () => {
    const requestedUrls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      requestedUrls.push(url);
      if (url === "/api/review-artifacts?request_id=901") {
        return new Response(JSON.stringify({ artifacts: [makeArtifact({ id: 52 }), makeArtifact({ id: 50 })] }), { status: 200 });
      }
      if (url === "/api/review-artifacts?request_id=902") {
        return new Response(JSON.stringify({ artifacts: [makeArtifact({ id: 52 }), makeArtifact({ id: 51 })] }), { status: 200 });
      }
      return new Response(JSON.stringify({ artifacts: [] }), { status: 200 });
    }) as typeof fetch;

    const loaded = await fetchReviewArtifactsBatch([901, 902, 901]);
    expect(requestedUrls).toEqual([
      "/api/review-artifacts?request_id=901",
      "/api/review-artifacts?request_id=902",
    ]);
    expect(loaded.map((a) => a.id)).toEqual([50, 51, 52]);
  });

  it("resolves lazy log loading from loading=true to content without self-cancelling and supports retry", async () => {
    let attempts = 0;
    const states: ArtifactTextLoadState[] = [];
    const loader = createArtifactTextLoader(async (url) => {
      attempts += 1;
      if (attempts === 1) throw new Error("temporary 503");
      return `ok loaded ${url}`;
    });

    loader.load("/api/review-artifacts/44/content", (s) => states.push(s));
    await Promise.resolve();
    await Promise.resolve();
    expect(states).toEqual([
      { loading: true, error: null },
      { loading: false, error: "Не удалось загрузить содержимое лога" },
    ]);

    loader.load("/api/review-artifacts/44/content", (s) => states.push(s), true);
    await Promise.resolve();
    await Promise.resolve();
    expect(states.at(-2)).toEqual({ loading: true, error: null });
    expect(states.at(-1)).toEqual({
      content: "ok loaded /api/review-artifacts/44/content",
      loading: false,
      error: null,
    });

    // Re-opening an already loaded URL does not re-fetch or flicker loading state.
    loader.load("/api/review-artifacts/44/content", (s) => states.push(s));
    expect(attempts).toBe(2);

    // Regression guard: ArtifactLogItem effect must not depend on `loading` (would self-cancel on setState).
    const panelSrc = readFileSync(
      new URL("../src/features/desk/sheets/review-artifacts-panel.tsx", import.meta.url),
      "utf8",
    );
    const logItemSrc = panelSrc.slice(panelSrc.indexOf("export function ArtifactLogItem("));
    const loadEffectMatch = logItemSrc.match(/loaderRef\.current\?\.load\([\s\S]*?\}, \[([^\]]+)\]\);/);
    expect(loadEffectMatch).not.toBeNull();
    expect(loadEffectMatch?.[1]).not.toContain("loading");
    expect(logItemSrc).toContain('t("common.retry")');
  });

  it("renders command_log, http_trace, terminal_capture and highlights PASS/FAIL/ERROR lines", () => {
    const cmdLog = makeArtifact({
      id: 31, kind: "command_log", provenance: "harness_captured", caption: "bun test && tsc --noEmit",
      media_type: "text/plain", size_bytes: 1536, content_url: "/api/review-artifacts/31/content",
    });
    const httpTrace = makeArtifact({
      id: 32, kind: "http_trace", provenance: "agent_uploaded", caption: "GET /api/review-artifacts",
      media_type: "application/json", size_bytes: 512, content_url: "/api/review-artifacts/32/content",
    });
    const cliCapture = makeArtifact({
      id: 33, kind: "terminal_capture", provenance: "agent_uploaded", caption: "vrn agent evaluate",
      media_type: "text/plain", size_bytes: 2048, content_url: "/api/review-artifacts/33/content",
    });

    const sampleOutput = [
      "ok  github.com/vernier/internal/desk 0.12s",
      "--- PASS: TestReviewArtifacts (0.04s)",
      "--- FAIL: TestStaleTree (0.01s)",
      "ERROR: expected clean tree",
      "info: done",
    ].join("\n");

    const html = renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, {
      requestId: 842, expectedTreeSha: TREE_CURRENT, initialArtifacts: [cmdLog, httpTrace, cliCapture],
      preloadedContent: { 31: sampleOutput }, defaultExpandedLogIds: [31],
    }));

    expect(html).toContain("Лог проверки");
    expect(html).toContain("HTTP-трейс");
    expect(html).toContain("CLI-вывод");
    expect(html).toContain('data-artifact-log-output="31"');
    expect(html).toContain('data-log-line-tone="pass"');
    expect(html).toContain('data-log-line-tone="error"');
    expect(html).toContain("TestReviewArtifacts");
    expect(html).toContain("ERROR: expected clean tree");
    expect(html).toContain("Копировать");
    expect(formatArtifactBytes(1536)).toBe("1.5 КБ");
    expect(classifyLogLine("--- PASS: TestA")).toBe("pass");
    expect(classifyLogLine("FAIL: something broke")).toBe("error");
    expect(classifyLogLine("plain output")).toBe("normal");

    const collapsedHtml = renderToStaticMarkup(
      React.createElement(ArtifactLogItem, { artifact: httpTrace, expectedTreeSha: TREE_CURRENT }),
    );
    expect(collapsedHtml).toContain('aria-expanded="false"');
    expect(collapsedHtml).not.toContain('data-artifact-log-output="32"');
  });
});

describe("ReviewArtifactsPanel graceful empty and 404 degradation", () => {
  it("returns [] on 404 or network failure and renders nothing when empty", async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ title: "Not Found" }), { status: 404 })) as typeof fetch;
    expect(await fetchReviewArtifacts(842)).toEqual([]);

    globalThis.fetch = (async () => {
      throw new Error("connection refused");
    }) as typeof fetch;
    expect(await fetchReviewArtifacts(842)).toEqual([]);

    globalThis.fetch = (async (input: RequestInfo | URL) => {
      expect(String(input)).toBe("/api/review-artifacts?request_id=842");
      return new Response(JSON.stringify({ artifacts: [makeArtifact({ id: 55 })] }), { status: 200 });
    }) as typeof fetch;
    const loaded = await fetchReviewArtifacts(842);
    expect(loaded).toHaveLength(1);
    expect(loaded[0].id).toBe(55);

    const emptyHtml = renderToStaticMarkup(React.createElement(ReviewArtifactsPanel, { requestId: 842, initialArtifacts: [] }));
    expect(emptyHtml).toBe("");
  });
});

describe("EntityProvenanceFooter integration with ReviewArtifactsPanel", () => {
  it("resolves requestId and expectedTreeSha and mounts ReviewArtifactsPanel in L3 review cards", async () => {
    const entity = makeReviewEntity();
    const ctx = resolveActiveReviewContext(entity);
    expect(ctx.requestId).toBe(842);
    expect(ctx.expectedTreeSha).toBe(TREE_CURRENT);

    const stream = await renderToReadableStream(React.createElement(EntityProvenanceFooter, {
      entity, initialArtifacts: [makeArtifact({ id: 70, provenance: "harness_captured", tree_sha: TREE_CURRENT })],
    }));
    await stream.allReady;
    const html = await new Response(stream).text();
    expect(html).toContain('data-review-artifacts="842"');
    expect(html).toContain("Доказательства приёмки");
    expect(html).toContain("снято harness");

    const noReviewEntity = makeReviewEntity({ liveRef: undefined, reviewItem: undefined, parts: [], history: [] });
    expect(renderToStaticMarkup(React.createElement(EntityProvenanceFooter, { entity: noReviewEntity }))).toBe("");
  });

  it("resolves all final approved result requestIds for completed/archived multi-part tasks and deduplicates history", async () => {
    const evidenceFor = (sha: string) => [
      { scenario: "check", required: true, status: "passed" as const, tree_sha: sha } as StreamEntity["history"][number]["evidence"] extends (infer E)[] | undefined ? E : never,
    ];
    const archivedEntity = makeReviewEntity({
      kind: "work", isPending: false, state: "merged", closedStatus: "done",
      liveRef: undefined, reviewItem: undefined, part: undefined,
      parts: [
        { key: "R1", text: "Backend", state: "approved", paths: [], requiredChecks: [] },
        { key: "R2", text: "Frontend", state: "approved", paths: [], requiredChecks: [] },
      ],
      history: [
        { id: 900, key: null, decision: "approve", at: "10:00", reason: "План утверждён" },
        { id: 901, key: "R1", decision: "return", at: "11:00", reason: "Исправить тест", commitSha: "11111111" },
        { id: 902, key: "R1", decision: "approve", at: "11:30", reason: "Ок", commitSha: "22222222", evidence: evidenceFor(TREE_CURRENT) },
        { id: 903, key: "R2", decision: "return", at: "12:00", reason: "Подправить UI", commitSha: "33333333" },
        { id: 904, key: "R2", decision: "approve", at: "12:30", reason: "Ок", commitSha: "44444444", evidence: evidenceFor(TREE_PART_TWO) },
      ],
    });

    const contexts = resolveTaskReviewContexts(archivedEntity);
    expect(contexts.requestIds).toEqual([902, 904]);
    expect(contexts.expectedTreeShaByRequest).toEqual({ 902: TREE_CURRENT, 904: TREE_PART_TWO });

    const footer = React.createElement(EntityProvenanceFooter, {
      entity: archivedEntity,
      initialArtifacts: [
        makeArtifact({
          id: 81, request_id: 902, part_key: "R1", kind: "command_log", tree_sha: TREE_CURRENT,
          caption: "evaluate PASS: go test ./internal/desk/...", content_url: "/api/review-artifacts/81/content",
        }),
        makeArtifact({
          id: 82, request_id: 904, part_key: "R2", kind: "command_log", tree_sha: TREE_PART_TWO,
          caption: "evaluate PASS: bun test test/review-artifacts.test.tsx", content_url: "/api/review-artifacts/82/content",
        }),
      ],
    });

    const stream = await renderToReadableStream(footer);
    await stream.allReady;
    await stream.cancel();
    // Render in DOM order after the lazy boundary resolves.
    const html = renderToStaticMarkup(footer);
    expect(html).toContain('data-review-artifacts="902,904"');
    expect(html.indexOf('data-review-artifacts="902,904"')).toBeLessThan(html.indexOf(">История<"));
    expect(html).not.toContain("data-artifact-stale");
    expect(html).toContain("harness: 2 · tree:aaaa1111, bbbb2222");
    expect(html).toContain('data-provenance-review="902" data-artifacts-shown-top-level="true"');
    expect(html).toContain('data-provenance-review="904" data-artifacts-shown-top-level="true"');
    expect(html).toContain('data-provenance-review="901" class=');
    expect(html).toContain('data-provenance-review="903" class=');
  });
});

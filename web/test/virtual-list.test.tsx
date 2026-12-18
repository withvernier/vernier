import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { VirtualList } from "@/components/ui/virtual-list";
import {
  ReviewArtifactsPanel,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-panel";
import { StreamSheet } from "@/features/desk/stream-sheet";
import type { StreamEntity } from "@/lib/stream-items";

function makeArchivedEntity(index: number): StreamEntity {
  const code = `VRN-${1000 + index}`;
  return {
    id: code,
    code,
    number: 1000 + index,
    title: `Archived task ${index}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "ok",
    origin: "internal",
    isPending: false,
    state: "done",
    closedStatus: "done",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "Completed work",
    branch: `feat/vrn-${1000 + index}`,
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: false,
  };
}

function makeLogArtifact(id: number): ReviewArtifact {
  return {
    id,
    request_id: 900,
    run_id: 587,
    task_key: "VRN-447",
    part_key: "R1",
    tree_sha: "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
    kind: "command_log",
    provenance: "harness_captured",
    caption: "evaluate PASS: gradle test",
    group_key: "",
    variant: "",
    media_type: "text/plain",
    size_bytes: 65536,
    blob_sha256: "deadbeef",
    content_url: `/api/review-artifacts/${id}/content`,
    created_at: "2026-12-17T12:00:00Z",
  };
}

describe("VirtualList", () => {
  it("renders all items directly below and at threshold without virtualization overhead", () => {
    const items = Array.from({ length: 12 }, (_, i) => ({ id: `row-${i}`, label: `Row ${i}` }));
    const html = renderToStaticMarkup(
      <VirtualList
        items={items}
        estimateSize={48}
        threshold={30}
        getItemKey={(item) => item.id}
        renderItem={(item) => <div data-row={item.id}>{item.label}</div>}
      />,
    );

    expect(html).toContain('data-virtual-list="false"');
    expect(html).toContain('data-virtual-count="12"');
    expect(html).not.toContain("data-virtual-spacer");
    expect(html).not.toContain("data-virtual-item");
    expect(html.match(/data-row="row-\d+"/g)?.length).toBe(12);
    expect(html).toContain("Row 0");
    expect(html).toContain("Row 11");
  });

  it("virtualizes large lists above threshold and bounds rendered DOM rows", () => {
    const items = Array.from({ length: 400 }, (_, i) => ({ id: `item-${i}`, label: `Item ${i}` }));
    const html = renderToStaticMarkup(
      <VirtualList
        items={items}
        estimateSize={68}
        threshold={30}
        overscan={8}
        measureDynamic
        maxHeightClassName="max-h-96"
        getItemKey={(item) => item.id}
        renderItem={(item) => <div data-row={item.id}>{item.label}</div>}
      />,
    );

    expect(html).toContain('data-virtual-list="true"');
    expect(html).toContain('data-virtual-count="400"');
    expect(html).toContain('data-virtual-spacer="true"');
    expect(html).toContain("height:27200px");
    expect(html).toContain("overflow-y-auto");
    expect(html).toContain("Item 0");
    expect(html).not.toContain("Item 399");

    const renderedRows = html.match(/data-row="item-\d+"/g)?.length ?? 0;
    expect(renderedRows).toBeGreaterThanOrEqual(10);
    expect(renderedRows).toBeLessThanOrEqual(35);
  });

  it("supports external scrollRef without adding nested overflow-y-auto", () => {
    const externalScrollRef = React.createRef<HTMLDivElement | null>();
    const items = Array.from({ length: 200 }, (_, i) => `entry-${i}`);
    const html = renderToStaticMarkup(
      <VirtualList
        items={items}
        estimateSize={50}
        threshold={30}
        overscan={6}
        scrollRef={externalScrollRef}
        renderItem={(item) => <div data-entry={item}>{item}</div>}
      />,
    );

    expect(html).toContain('data-virtual-list="true"');
    expect(html).not.toContain("overflow-y-auto");
    const rendered = html.match(/data-entry="entry-\d+"/g)?.length ?? 0;
    expect(rendered).toBeGreaterThan(0);
    expect(rendered).toBeLessThan(40);
  });
});

describe("StreamSheet archive virtualization", () => {
  it("virtualizes 360 expanded archive tasks into a bounded DOM window", () => {
    const qc = new QueryClient();
    const entities = Array.from({ length: 360 }, (_, i) => makeArchivedEntity(i));

    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(StreamSheet, {
          entities,
          sheets: [{ id: "stream:root", kind: "stream" }],
          focusedSheetId: "stream:root",
          scope: "all",
          query: "",
          levels: [],
          risks: [],
          canClose: false,
          isLive: false,
          onScopeChange: () => {},
          onQueryChange: () => {},
          onLevelsChange: () => {},
          onRisksChange: () => {},
          onOpenEntity: () => {},
          onStackEntity: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );

    expect(html).toContain('aria-label="Архив"');
    expect(html).toContain('data-virtual-list="true"');
    // 3 newest completed items go to "Недавно в main", remaining 357 stay in Archive.
    expect(html).toContain('data-virtual-count="357"');
    const virtualArchiveRows = html.match(/data-virtual-item="\d+"/g)?.length ?? 0;
    expect(virtualArchiveRows).toBeGreaterThanOrEqual(10);
    expect(virtualArchiveRows).toBeLessThanOrEqual(30);
    const mountedCards = html.match(/data-flow-stream-card="VRN-\d+"/g)?.length ?? 0;
    expect(mountedCards).toBe(virtualArchiveRows + 3);
    expect(html).not.toContain("VRN-1000");
  });
});

describe("ReviewArtifactsPanel LogOutputViewer virtualization", () => {
  it("virtualizes 1,000-line logs into a bounded window while preserving PASS/FAIL tones", () => {
    const logLines = Array.from({ length: 1000 }, (_, i) => {
      if (i === 0) return "--- PASS: TestVirtualizationBootstrap (0.01s)";
      if (i === 1) return "--- FAIL: TestExpectedFailureHighlight (0.02s)";
      if (i === 2) return "ERROR: synthetic failure marker";
      return `line ${i}: normal build output`;
    });

    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 900,
        expectedTreeSha: "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
        initialArtifacts: [makeLogArtifact(77)],
        preloadedContent: { 77: logLines.join("\n") },
        defaultExpandedLogIds: [77],
      }),
    );

    expect(html).toContain('data-artifact-log-output="77"');
    expect(html).toContain('data-virtual-list="true"');
    expect(html).toContain('data-virtual-count="1000"');
    expect(html).toContain("1000 строк");
    expect(html).toContain('data-log-line-tone="pass"');
    expect(html).toContain('data-log-line-tone="error"');
    expect(html).toContain("TestVirtualizationBootstrap");
    expect(html).toContain("TestExpectedFailureHighlight");
    expect(html).not.toContain("line 999: normal build output");

    const renderedSpans = html.match(/data-log-line-tone="(?:pass|error|normal)"/g)?.length ?? 0;
    expect(renderedSpans).toBeGreaterThanOrEqual(20);
    expect(renderedSpans).toBeLessThanOrEqual(60);
  });

  it("keeps short logs below threshold non-virtualized", () => {
    const shortLog = [
      "--- PASS: TestShortLog (0.01s)",
      "--- FAIL: TestShortError (0.01s)",
      "plain tail",
    ].join("\n");

    const html = renderToStaticMarkup(
      React.createElement(ReviewArtifactsPanel, {
        requestId: 900,
        expectedTreeSha: "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
        initialArtifacts: [makeLogArtifact(78)],
        preloadedContent: { 78: shortLog },
        defaultExpandedLogIds: [78],
      }),
    );

    expect(html).toContain('data-artifact-log-output="78"');
    expect(html).toContain('data-virtual-list="false"');
    expect(html).toContain('data-virtual-count="3"');
    expect(html.match(/data-log-line-tone="(?:pass|error|normal)"/g)?.length).toBe(3);
  });
});

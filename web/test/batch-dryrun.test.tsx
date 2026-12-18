import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Integration, StateSnapshot } from "@/api/generated/model";
import { BatchMergeCandidateList, BatchMergeDialog } from "@/features/desk/batch-merge-dialog";
import {
  buildMergeBatchPayload,
  selectCompatibleMergeBatch,
} from "@/features/desk/batch-selection";
import {
  countStreamBatchActions,
  StreamBatchControls,
  type StreamBatchState,
} from "@/features/desk/stream-batch-panel";
import { StreamSheet } from "@/features/desk/stream-sheet";
import { StreamSectionsBody } from "@/features/desk/stream-sheet-sections";
import type { StreamEntity } from "@/lib/stream-items";

const SHA_HEAD = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const SHA_A = "1111111111111111111111111111111111111111";
const SHA_B = "2222222222222222222222222222222222222222";
const SHA_C = "3333333333333333333333333333333333333333";

function makeMerge(overrides: Partial<Integration> = {}): Integration {
  return {
    canMerge: true,
    commits: [SHA_A],
    conflicts: [],
    warnings: [],
    mergeBlocked: "",
    repo: "proj-1",
    sha: SHA_A,
    source: "feat/vrn-1",
    target: "main",
    targetHead: SHA_HEAD,
    tasks: ["VRN-1"],
    updateCheckout: true,
    ...overrides,
  };
}

function makeSnapshot(merges: Integration[]): StateSnapshot {
  return {
    project: "proj-1",
    scope: "project",
    repos: {},
    unblocks: {},
    merges,
    risks: {},
    data: { rev: 55, tasks: [], letters: [] },
  };
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-101",
    code: "VRN-101",
    number: 101,
    title: "Waiting task",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "ok",
    origin: "internal",
    isPending: true,
    state: "review",
    unread: false,
    time: "12:00",
    author: "Агент",
    summary: "ok",
    branch: "feat/a",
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
    hasConversation: true,
    hasDiff: true,
    ...overrides,
  };
}

function makeBatchState(overrides: Partial<StreamBatchState> = {}): StreamBatchState {
  return {
    compatibleMergeBatch: null,
    greenCandidates: [],
    greenByTaskCode: new Map(),
    excludedCount: 0,
    rev: 55,
    selectedIds: new Set(),
    allGreenSelected: false,
    selectionActive: false,
    toggleSelectAllGreen: () => {},
    toggleGreenRequest: () => {},
    toggleGreenRequests: () => {},
    clearSelection: () => {},
    ...overrides,
  };
}

describe("dry-run merge-tree batch compatibility in Desk", () => {
  it("keeps dry-run compatible branches in batch and excludes merge-tree conflicting branch with reason and files", () => {
    const snapshot = makeSnapshot([
      makeMerge({
        source: "feat/a",
        sha: SHA_A,
        tasks: ["VRN-101"],
        batchCompatible: true,
        batchSize: 2,
      }),
      makeMerge({
        source: "feat/b",
        sha: SHA_B,
        tasks: ["VRN-102"],
        batchCompatible: true,
        batchSize: 2,
      }),
      makeMerge({
        source: "feat/c-conflict",
        sha: SHA_C,
        tasks: ["VRN-103"],
        batchCompatible: false,
        batchConflicts: ["shared.txt"],
        batchReason: "конфликт при пакетной проверке 3-way слияния",
      }),
    ]);

    const batch = selectCompatibleMergeBatch(snapshot, 2);
    expect(batch).not.toBeNull();
    expect(batch!.dryRunVerified).toBe(true);
    expect(batch!.items.map((m) => m.source)).toEqual(["feat/a", "feat/b"]);
    expect(batch!.excluded).toHaveLength(1);
    expect(batch!.excluded[0].plan.source).toBe("feat/c-conflict");
    expect(batch!.excluded[0].conflicts).toEqual(["shared.txt"]);
    expect(batch!.excluded[0].reason).toContain("3-way");

    const payload = buildMergeBatchPayload(batch!, 55, { commandId: "dry-batch-1" });
    expect(payload.items?.map((it) => it.source)).toEqual(["feat/a", "feat/b"]);
  });

  it("returns null when all ready branches conflict in dry-run merge-tree", () => {
    const snapshot = makeSnapshot([
      makeMerge({
        source: "feat/c1",
        sha: SHA_A,
        tasks: ["VRN-201"],
        batchCompatible: false,
      }),
      makeMerge({
        source: "feat/c2",
        sha: SHA_B,
        tasks: ["VRN-202"],
        batchCompatible: false,
        batchConflicts: ["collision"],
        batchReason: "конфликт при пакетной проверке 3-way слияния",
      }),
    ]);

    expect(selectCompatibleMergeBatch(snapshot, 2)).toBeNull();
  });

  it("renders dry-run merge-tree badge and excluded conflicting branch details in controls and dialog list", () => {
    const batch = selectCompatibleMergeBatch(
      makeSnapshot([
        makeMerge({
          source: "feat/a",
          sha: SHA_A,
          tasks: ["VRN-101"],
          batchCompatible: true,
          batchSize: 2,
        }),
        makeMerge({
          source: "feat/b",
          sha: SHA_B,
          tasks: ["VRN-102"],
          batchCompatible: true,
          batchSize: 2,
        }),
        makeMerge({
          source: "feat/c-conflict",
          sha: SHA_C,
          tasks: ["VRN-103"],
          batchCompatible: false,
          batchConflicts: ["collision/child.txt"],
          batchReason: "конфликт при пакетной проверке 3-way слияния",
        }),
      ]),
      2,
    )!;

    const qc = new QueryClient();
    const batchState: StreamBatchState = {
      compatibleMergeBatch: batch,
      greenCandidates: [],
      greenByTaskCode: new Map(),
      excludedCount: 0,
      rev: 55,
      selectedIds: new Set(),
      allGreenSelected: false,
      selectionActive: false,
      toggleSelectAllGreen: () => {},
      toggleGreenRequest: () => {},
      toggleGreenRequests: () => {},
      clearSelection: () => {},
    };

    const controlsHtml = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(StreamBatchControls, { batchState }),
      ),
    );
    expect(controlsHtml).toContain("Слить (2)");
    expect(controlsHtml).toContain('data-batch-merge-trigger="true"');
    expect(controlsHtml).toContain('data-batch-dryrun-verified="true"');
    expect(controlsHtml).toContain("Проверено merge-tree (dry-run)");
    expect(controlsHtml).toContain("исключено из-за конфликта: 1");
    expect(controlsHtml).not.toContain('data-batch-dryrun-badge="true"');

    const dialogBodyHtml = renderToStaticMarkup(
      React.createElement(BatchMergeCandidateList, { batch }),
    );
    expect(dialogBodyHtml).toContain('data-batch-dryrun-verified="true"');
    expect(dialogBodyHtml).toContain("Проверено merge-tree (dry-run)");
    expect(dialogBodyHtml).toContain('data-batch-merge-excluded="true"');
    expect(dialogBodyHtml).toContain("Исключены из пакета (1)");
    expect(dialogBodyHtml).toContain("feat/c-conflict");
    expect(dialogBodyHtml).toContain("collision/child.txt");
    expect(dialogBodyHtml).toContain("конфликт при пакетной проверке 3-way слияния");
  });
});

describe("auto-adaptive batch controls inside StreamWaitingSection", () => {
  const greenCandidate = {
    requestId: 101,
    taskId: "t-101",
    taskCode: "VRN-101",
    partKey: "R1",
    title: "Waiting task",
    riskTier: "low" as const,
    riskSource: "diff",
  };

  function makeDryRunBatch() {
    return selectCompatibleMergeBatch(
      makeSnapshot([
        makeMerge({
          source: "feat/a",
          sha: SHA_A,
          tasks: ["VRN-101"],
          batchCompatible: true,
          batchSize: 2,
        }),
        makeMerge({
          source: "feat/b",
          sha: SHA_B,
          tasks: ["VRN-102"],
          batchCompatible: true,
          batchSize: 2,
        }),
      ]),
      2,
    )!;
  }

  function renderStreamSheet(snapshotOverride: StateSnapshot, entities: StreamEntity[]) {
    const qc = new QueryClient();
    return renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(StreamSheet, {
          entities,
          sheets: [{ id: "stream", kind: "stream" }],
          focusedSheetId: "stream",
          scope: "all",
          query: "",
          levels: [],
          risks: [],
          canClose: false,
          snapshotOverride,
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
  }

  it("counts active batch actions as 0, 1, or 2", () => {
    const batch = makeDryRunBatch();
    expect(countStreamBatchActions(makeBatchState())).toBe(0);
    expect(countStreamBatchActions(makeBatchState({ compatibleMergeBatch: batch }))).toBe(1);
    expect(countStreamBatchActions(makeBatchState({ greenCandidates: [greenCandidate] }))).toBe(1);
    expect(
      countStreamBatchActions(
        makeBatchState({ compatibleMergeBatch: batch, greenCandidates: [greenCandidate] }),
      ),
    ).toBe(2);
  });

  it("renders inline button in Waiting header when only 1 action is active (merge-only or green-only)", () => {
    const waitingEntity = makeEntity({ code: "VRN-101", id: "VRN-101" });

    const mergeOnlyHtml = renderStreamSheet(
      makeSnapshot([
        makeMerge({
          source: "feat/a",
          sha: SHA_A,
          tasks: ["VRN-101"],
          batchCompatible: true,
          batchSize: 2,
        }),
        makeMerge({
          source: "feat/b",
          sha: SHA_B,
          tasks: ["VRN-102"],
          batchCompatible: true,
          batchSize: 2,
        }),
      ]),
      [waitingEntity],
    );
    expect(mergeOnlyHtml).toContain('aria-label="Ждут решения"');
    expect(mergeOnlyHtml).toContain('data-stream-batch-inline="true"');
    expect(mergeOnlyHtml).toContain("Слить (2)");
    expect(mergeOnlyHtml).toContain('data-batch-dryrun-verified="true"');
    expect(mergeOnlyHtml).toContain('data-stream-triage-btn="true"');
    expect(mergeOnlyHtml).not.toContain('data-stream-batch-bar="true"');
    expect(mergeOnlyHtml).not.toContain('data-batch-dryrun-badge="true"');
    expect(mergeOnlyHtml.indexOf('data-stream-batch-inline="true"')).toBeGreaterThan(
      mergeOnlyHtml.indexOf('aria-label="Ждут решения"'),
    );
    expect(mergeOnlyHtml.indexOf('data-stream-batch-inline="true"')).toBeLessThan(
      mergeOnlyHtml.indexOf('data-stream-triage-btn="true"'),
    );

    const greenOnlySnap: StateSnapshot = {
      ...makeSnapshot([]),
      risks: {
        "review:101": {
          tier: "low",
          source: "diff",
          route: "standard",
          lightweight_eligible: true,
          file_count: 1,
          changed_lines: 10,
          reasons: [],
        },
      },
      data: {
        rev: 55,
        letters: [],
        tasks: [
          {
            id: "t-101",
            number: 101,
            title: "Waiting task",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 101 }],
            history: [{ id: 101, key: "R1", decision: "" }],
          },
        ],
      },
    };
    const greenOnlyHtml = renderStreamSheet(greenOnlySnap, [waitingEntity]);
    expect(greenOnlyHtml).toContain('data-stream-batch-inline="true"');
    expect(greenOnlyHtml).toContain("Зелёные (1)");
    expect(greenOnlyHtml).not.toContain('data-stream-batch-bar="true"');
    expect(greenOnlyHtml.indexOf('data-stream-batch-inline="true"')).toBeLessThan(
      greenOnlyHtml.indexOf('data-stream-triage-btn="true"'),
    );
  });

  it("renders single-line subbar inside Waiting section when 2 actions are active and no outer card above Waiting", () => {
    const waitingEntity = makeEntity({ code: "VRN-101", id: "VRN-101" });
    const bothSnap: StateSnapshot = {
      ...makeSnapshot([
        makeMerge({
          source: "feat/a",
          sha: SHA_A,
          tasks: ["VRN-101"],
          batchCompatible: true,
          batchSize: 2,
        }),
        makeMerge({
          source: "feat/b",
          sha: SHA_B,
          tasks: ["VRN-102"],
          batchCompatible: true,
          batchSize: 2,
        }),
      ]),
      risks: {
        "review:101": {
          tier: "low",
          source: "diff",
          route: "standard",
          lightweight_eligible: true,
          file_count: 1,
          changed_lines: 10,
          reasons: [],
        },
      },
      data: {
        rev: 55,
        letters: [],
        tasks: [
          {
            id: "t-101",
            number: 101,
            title: "Waiting task",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 101 }],
            history: [{ id: 101, key: "R1", decision: "" }],
          },
        ],
      },
    };

    const html = renderStreamSheet(bothSnap, [waitingEntity]);
    const sectionIdx = html.indexOf('aria-label="Ждут решения"');
    const barIdx = html.indexOf('data-stream-batch-bar="true"');
    const triageIdx = html.indexOf('data-stream-triage-btn="true"');

    expect(sectionIdx).toBeGreaterThan(-1);
    expect(barIdx).toBeGreaterThan(sectionIdx);
    expect(barIdx).toBeGreaterThan(triageIdx);
    expect(html.slice(0, sectionIdx)).not.toContain("data-stream-batch-bar");
    expect(html).not.toContain('data-stream-batch-inline="true"');
    expect(html).not.toContain('data-batch-dryrun-badge="true"');
    expect(html).toContain("Слить (2)");
    expect(html).toContain("Зелёные (1)");
    expect(html).toContain('data-batch-dryrun-verified="true"');
  });

  it("places Waiting count on the left and keeps StreamSectionsBody clean when waiting has inline/subbar slots", () => {
    const qc = new QueryClient();
    const batch = makeDryRunBatch();
    const waitingEntity = makeEntity({ code: "VRN-101", id: "VRN-101" });
    const batchState = makeBatchState({
      compatibleMergeBatch: batch,
      greenCandidates: [greenCandidate],
    });
    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(StreamSectionsBody, {
          isQuietDay: false,
          totalEntities: 1,
          waitingSubbarControls: React.createElement(StreamBatchControls, {
            batchState,
            placement: "subbar",
          }),
          groups: {
            waiting: [waitingEntity],
            external: [],
            inWork: [],
            maintenance: [],
            recentTail: [],
            restArchive: [],
          },
          isArchiveExpanded: false,
          totalMatched: 1,
          pendingOnly: false,
          hasSearch: false,
          hasActiveFilters: false,
          renderRow: (item) => React.createElement("div", { "data-row": item.code }, item.title),
          onOpenEntity: () => {},
          onToggleArchive: () => {},
          onResetFiltersAndQuery: () => {},
        }),
      ),
    );

    const waitingTitleIdx = html.indexOf("Ждут решения");
    const triageIdx = html.indexOf('data-stream-triage-btn="true"');
    const barIdx = html.indexOf('data-stream-batch-bar="true"');
    const rowIdx = html.indexOf('data-row="VRN-101"');

    expect(waitingTitleIdx).toBeGreaterThan(-1);
    expect(barIdx).toBeGreaterThan(triageIdx);
    expect(barIdx).toBeLessThan(rowIdx);
  });

  function collectElements(node: React.ReactNode, out: React.ReactElement[] = []): React.ReactElement[] {
    if (Array.isArray(node)) {
      for (const child of node) collectElements(child, out);
    } else if (React.isValidElement(node)) {
      out.push(node);
      const props = node.props as Record<string, unknown>;
      for (const value of Object.values(props)) {
        if (React.isValidElement(value) || Array.isArray(value)) collectElements(value, out);
      }
    }
    return out;
  }

  function captureRenderedElement(renderFn: () => React.ReactElement | null): React.ReactElement | null {
    const qc = new QueryClient();
    let captured: React.ReactElement | null = null;
    function Probe() {
      captured = renderFn();
      return null;
    }
    renderToStaticMarkup(
      React.createElement(QueryClientProvider, { client: qc }, React.createElement(Probe)),
    );
    return captured;
  }

  it("delegates merge trigger to external onOpenMergeDialog and keeps BatchMergeDialog mounted in StreamSheet when batch empties", () => {
    const batch = makeDryRunBatch();
    let opened = 0;
    const onOpenMergeDialog = () => {
      opened += 1;
    };

    const delegatedTree = captureRenderedElement(() =>
      StreamBatchControls({
        batchState: makeBatchState({ compatibleMergeBatch: batch }),
        onOpenMergeDialog,
      }),
    );
    const delegatedEls = collectElements(delegatedTree);
    expect(delegatedEls.some((el) => el.type === BatchMergeDialog)).toBe(false);
    const mergeBtn = delegatedEls.find(
      (el) => (el.props as Record<string, unknown>).mergeCount === 2,
    );
    expect(mergeBtn).toBeDefined();
    ((mergeBtn!.props as Record<string, unknown>).onClick as () => void)();
    expect(opened).toBe(1);

    const fallbackTree = captureRenderedElement(() =>
      StreamBatchControls({ batchState: makeBatchState({ compatibleMergeBatch: batch }) }),
    );
    expect(collectElements(fallbackTree).some((el) => el.type === BatchMergeDialog)).toBe(true);

    const streamSheetRender = (
      StreamSheet as unknown as {
        type: (p: React.ComponentProps<typeof StreamSheet>) => React.ReactElement;
      }
    ).type;
    const baseSheetProps = (snapshotOverride: StateSnapshot): React.ComponentProps<typeof StreamSheet> => ({
      entities: [makeEntity({ code: "VRN-101", id: "VRN-101" })],
      sheets: [{ id: "stream", kind: "stream" }],
      focusedSheetId: "stream",
      scope: "all",
      query: "",
      levels: [],
      risks: [],
      canClose: false,
      snapshotOverride,
      onScopeChange: () => {},
      onQueryChange: () => {},
      onLevelsChange: () => {},
      onRisksChange: () => {},
      onOpenEntity: () => {},
      onStackEntity: () => {},
      onCloseSheet: () => {},
    });

    const activeSheetEls = collectElements(
      captureRenderedElement(() =>
        streamSheetRender(baseSheetProps(makeSnapshot(batch.items))),
      ),
    );
    const controlsEl = activeSheetEls.find((el) => el.type === StreamBatchControls);
    expect(controlsEl).toBeDefined();
    expect(typeof (controlsEl!.props as Record<string, unknown>).onOpenMergeDialog).toBe("function");
    expect(activeSheetEls.some((el) => el.type === BatchMergeDialog)).toBe(true);

    const emptySheetEls = collectElements(
      captureRenderedElement(() => streamSheetRender(baseSheetProps(makeSnapshot([])))),
    );
    expect(emptySheetEls.some((el) => el.type === StreamBatchControls)).toBe(false);
    const dialogAfterMerge = emptySheetEls.find((el) => el.type === BatchMergeDialog);
    expect(dialogAfterMerge).toBeDefined();
    expect((dialogAfterMerge!.props as Record<string, unknown>).batch).toBeNull();
  });
});

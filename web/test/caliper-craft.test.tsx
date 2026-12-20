import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { VernierCaliperBar } from "@/features/desk/sheets/vernier-caliper-bar";
import { CaliperMergeErrorBanner } from "@/features/desk/sheets/vernier-caliper-error";
import {
  CaliperArtifactDock,
  CaliperCollisionsList,
  CaliperHeaderButton,
  CaliperMergeBar,
  PrimaryCollisionStrip,
} from "@/features/desk/sheets/vernier-caliper-sections";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type {
  EntityBlastRadius,
  EntityCalibration,
  StreamCollision,
} from "@/lib/vernier-insights";

const INITIAL_LOCALE = getLocale();
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-594",
    code: "VRN-594",
    number: 594,
    title: "Calm caliper harmonization",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "ui polish",
    origin: "internal",
    isPending: true,
    state: "review_due",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "ok",
    branch: "feat/vrn-594-r1",
    parentTaskId: null,
    paths: ["web/src/features/desk/sheets/vernier-caliper-bar.tsx"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      {
        key: "R1",
        text: "Redesign caliper",
        state: "review",
        paths: ["web/src/features/desk/sheets/vernier-caliper-bar.tsx"],
        requiredChecks: [],
      },
    ],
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

function makeCalibration(
  overrides: Partial<EntityCalibration> = {},
): EntityCalibration {
  return {
    status: "pending",
    vernierOffset: 0.4,
    driftCount: 0,
    pendingCount: 1,
    axes: [
      {
        id: "scope",
        label: "Scope",
        intent: "1 path",
        reality: "pending",
        status: "pending",
        target: "diff",
      },
    ],
    activeCollisions: [],
    plannedOverlaps: [],
    ...overrides,
  };
}

const SAMPLE_BLAST_RADIUS: EntityBlastRadius = {
  c4Nodes: [
    { id: "ui-desk", label: "Sliding Desk UI", tech: "React", layer: "client" },
    { id: "mailbox", label: "Desk API", tech: "Go", layer: "core" },
  ],
  boundaries: [],
};

const SAMPLE_COLLISION: StreamCollision = {
  id: "col-1",
  kind: "active_run",
  aCode: "VRN-594",
  bCode: "VRN-600",
  sharedPaths: ["web/src/features/desk/sheets/vernier-caliper-bar.tsx"],
};

describe("VernierCaliperBar calm Quiet Luxury / ADR-0025 grammar", () => {
  it("renders pending state with calm DisclosureSection border, no warning frame, no SVG ruler, and no delta readout", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const hiddenHtml = renderToStaticMarkup(
      React.createElement(VernierCaliperBar, {
        entity: makeEntity(),
        calibration: makeCalibration({ status: "pending" }),
        blastRadius: SAMPLE_BLAST_RADIUS,
        hasSpecOrPlan: true,
        diffOpen: false,
        specOpen: false,
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onOpenRelatedTask: noop,
      }),
    );
    expect(hiddenHtml).toBe("");

    const html = renderToStaticMarkup(
      React.createElement(VernierCaliperBar, {
        entity: makeEntity(),
        calibration: makeCalibration({
          status: "pending",
          plannedOverlaps: [
            { ...SAMPLE_COLLISION, id: "plan-ov", kind: "planned_overlap" },
          ],
        }),
        blastRadius: SAMPLE_BLAST_RADIUS,
        hasSpecOrPlan: true,
        diffOpen: false,
        specOpen: false,
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onOpenRelatedTask: noop,
      }),
    );

    expect(html).toContain('data-task-passport="VRN-594"');
    expect(html).toContain('data-calibration-status="pending"');
    expect(html).toContain("rounded-xl border bg-surface divide-y divide-border-subtle/70");
    expect(html).toContain("border-border-subtle");
    expect(html).not.toContain("border-warning-border");
    expect(html).not.toContain("bg-warning-bg");
    expect(html).not.toContain('width="46"');
    expect(html).not.toContain("Δ ");
    expect(html).toContain("text-muted-foreground");
    expect(html).toContain("px-3.5 py-2.5");
  });

  it("reserves danger alert chrome for real drift, active collisions, and merge errors", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const driftHtml = renderToStaticMarkup(
      React.createElement(VernierCaliperBar, {
        entity: makeEntity(),
        calibration: makeCalibration({
          status: "drift",
          driftCount: 1,
          pendingCount: 0,
          activeCollisions: [SAMPLE_COLLISION],
          axes: [
            {
              id: "scope",
              label: "Scope",
              intent: "1 path",
              reality: "2 outside",
              status: "drift",
              target: "diff",
            },
          ],
        }),
        blastRadius: { c4Nodes: [], boundaries: [] },
        hasSpecOrPlan: true,
        diffOpen: false,
        specOpen: false,
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onOpenRelatedTask: noop,
        onOpenPeerDiff: noop,
      }),
    );

    expect(driftHtml).toContain("border-danger-border/75");
    expect(driftHtml).toContain("text-danger-fg");
    expect(driftHtml).toContain('data-passport-link="entity:VRN-600"');

    const mergeErrorHtml = renderToStaticMarkup(
      React.createElement(VernierCaliperBar, {
        entity: makeEntity(),
        calibration: makeCalibration({ status: "pending" }),
        blastRadius: { c4Nodes: [], boundaries: [] },
        hasSpecOrPlan: false,
        diffOpen: false,
        specOpen: false,
        mergeError: "non-fast-forward update rejected",
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onOpenRelatedTask: noop,
        onRetryMerge: noop,
        onReturnWithError: noop,
        onDismissMergeError: noop,
      }),
    );

    expect(mergeErrorHtml).toContain("border-danger-border/75");
    expect(mergeErrorHtml).toContain('data-merge-error-banner="true"');
    expect(mergeErrorHtml).toContain("Merge failed");
    expect(mergeErrorHtml).toContain("Retry merge");
    expect(mergeErrorHtml).toContain("Return with this error");
  });

  it("renders C4 chips as calm neutral monochrome rounded-md chips and neutral Plan/Diff launchers", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      React.createElement(CaliperArtifactDock, {
        entity: makeEntity({ parts: [] }),
        blastRadius: SAMPLE_BLAST_RADIUS,
        progress: { done: 2, total: 3, percent: 67 },
        hasSpecOrPlan: true,
        diffOpen: true,
        specOpen: false,
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onOpenC4Node: noop,
      }),
    );

    expect(html).toContain("bg-transparent px-3.5 py-2");
    expect(html).not.toContain("bg-surface-subtle/20");
    expect(html).not.toContain('data-flow-launcher="spec:VRN-594"');
    expect(html).toContain('data-flow-launcher="diff:VRN-594"');
    expect(html).not.toContain("text-l1-fg");
    expect(html).not.toContain("text-l2-fg");
    expect(html).toContain('data-passport-link="c4:ui-desk"');
    expect(html).toContain(
      "rounded-md border border-border-subtle bg-surface-subtle/50 px-2 py-0.5 font-mono text-[10.5px] font-medium text-foreground-secondary",
    );
    expect(html).not.toContain("bg-c4-bg");
    expect(html).not.toContain("border-c4-border");
    expect(html).not.toContain("text-c4-fg");
    expect(html).not.toContain("rounded-full");
  });

  it("localizes all caliper subcomponents cleanly in both English and Russian with zero Cyrillic leaks in en", () => {
    const renderBundle = () =>
      renderToStaticMarkup(
        React.createElement(
          "div",
          null,
          React.createElement(CaliperHeaderButton, {
            expanded: false,
            onToggle: noop,
            summaryPhrase: "Scope: pending",
            calibration: makeCalibration({
              plannedOverlaps: [
                {
                  ...SAMPLE_COLLISION,
                  id: "plan-1",
                  kind: "planned_overlap",
                },
              ],
            }),
          }),
          React.createElement(PrimaryCollisionStrip, {
            primaryCollision: SAMPLE_COLLISION,
            primaryPeer: "VRN-600",
            activeCollisionCount: 1,
            hasDiff: true,
            onOpenDiffSheet: noop,
            onOpenRelatedTask: noop,
            onOpenPeerDiff: noop,
          }),
          React.createElement(CaliperCollisionsList, {
            entityCode: "VRN-594",
            activeCollisions: [SAMPLE_COLLISION],
            plannedOverlaps: [],
            onOpenRelatedTask: noop,
            onOpenPeerDiff: noop,
          }),
          React.createElement(CaliperMergeBar, {
            mergeMode: "fast_forward",
            cleanupWorktree: true,
          }),
          React.createElement(CaliperArtifactDock, {
            entity: makeEntity({ parts: [] }),
            blastRadius: SAMPLE_BLAST_RADIUS,
            progress: { done: 1, total: 2, percent: 50 },
            hasSpecOrPlan: true,
            diffOpen: false,
            specOpen: false,
            onOpenDiffSheet: noop,
            onOpenSpecSheet: noop,
          }),
          React.createElement(CaliperMergeErrorBanner, {
            mergeError: "conflict on main",
            onRetryMerge: noop,
            onReturnWithError: noop,
            onDismissMergeError: noop,
          }),
        ),
      );

    setLocale("en", { persist: false, notifyBridge: false });
    const enHtml = renderBundle();
    expect(enHtml).toContain("Verify");
    expect(enHtml).toContain("queue: 1");
    expect(enHtml).toContain("Path overlaps");
    expect(enHtml).toContain("File");
    expect(enHtml).toContain("Open");
    expect(enHtml).toContain("Delete worktree and branch after merge");
    expect(enHtml).toContain("Boundaries");
    expect(enHtml).toContain("Result");
    expect(enHtml).toContain("Merge failed");
    expect(enHtml).toContain("Return with this error");
    expect(enHtml).toContain("Retry merge");
    expect(enHtml).toContain("VRN-600");
    expect(enHtml).not.toMatch(/[А-Яа-яЁё]/);

    setLocale("ru", { persist: false, notifyBridge: false });
    const ruHtml = renderBundle();
    expect(ruHtml).toContain("Сверка");
    expect(ruHtml).toContain("очередь: 1");
    expect(ruHtml).toContain("Пересечения путей");
    expect(ruHtml).toContain("Файл");
    expect(ruHtml).toContain("Открыть");
    expect(ruHtml).toContain("Удалить worktree и ветку после слияния");
    expect(ruHtml).toContain("Границы");
    expect(ruHtml).toContain("Результат");
    expect(ruHtml).toContain("Слияние не прошло");
    expect(ruHtml).toContain("Вернуть с этой ошибкой");
    expect(ruHtml).toContain("Повторить слияние");
    expect(ruHtml).toContain("VRN-600");
  });
});

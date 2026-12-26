import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import {
  type FileProvenance,
  PROVENANCE_COVERAGES,
  PROVENANCE_EPISTEMICS,
  PROVENANCE_LABELS,
  PROVENANCE_REASONS,
  type ProvenanceReport,
} from "@/api/desk/hunk-provenance";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { SUPPORTED_LOCALES } from "@/lib/i18n";
import { overrideGlobals } from "../../../../test/with-window";
import { orderDiffFiles } from "./diff-flow-order";
import { DiffFlowOutline } from "./diff-flow-outline";
import {
  buildProvenanceLineAnnotations,
  DiffFileHunkProvenanceList,
  DiffProvenanceSummaryStrip,
  getProvenanceBadgeVariant,
  PROVENANCE_BADGE_ORDER,
  ProvenanceLabelBadge,
} from "./diff-provenance-badges";
import {
  DIFF_PROVENANCE_LABELS,
  formatProvenanceReason,
  getDiffProvenanceLabels,
} from "./diff-provenance-labels";

function makeMockFile(filePath: string, additions = 12, deletions = 3): MockDiffFile {
  return {
    filePath,
    additions,
    deletions,
    tag: "modified",
    lines: [{ type: "hunk", text: "@@ -1,2 +1,4 @@" }],
  };
}

function makeFullReport(): ProvenanceReport {
  return {
    epistemic: "observed_fact",
    coverage: "full",
    run_id: 2248,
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
        path: "web/src/api/desk/hunk-provenance.ts",
        status: "A",
        new_blob_oid: "1".repeat(40),
        label: "agent_observed",
        epistemic: "observed_fact",
        reason: "blob_snapshot_matched",
        run_id: 2248,
        hunks: [
          {
            path: "web/src/api/desk/hunk-provenance.ts",
            new_blob_oid: "1".repeat(40),
            hunk_header: "@@ -0,0 +1,40 @@",
            hunk_fingerprint: "a".repeat(64),
            label: "agent_observed",
            epistemic: "observed_fact",
            reason: "blob_snapshot_matched",
            run_id: 2248,
          },
        ],
      },
      {
        path: "web/src/features/desk/sheets/diff-flow-outline.tsx",
        status: "M",
        new_blob_oid: "2".repeat(40),
        label: "blind_edit",
        epistemic: "observed_fact",
        reason: "blind_edit_tp",
        run_id: 2248,
        hunks: [
          {
            path: "web/src/features/desk/sheets/diff-flow-outline.tsx",
            new_blob_oid: "2".repeat(40),
            hunk_header: "@@ -42,4 +45,10 @@ function FlowFileButton",
            hunk_fingerprint: "b".repeat(64),
            label: "blind_edit",
            epistemic: "observed_fact",
            reason: "blind_edit_tp",
            run_id: 2248,
          },
        ],
      },
      {
        path: "docs/adr/ADR-0061.md",
        status: "M",
        new_blob_oid: "3".repeat(40),
        label: "carried_over",
        epistemic: "observed_fact",
        reason: "matched_prev_decision_blob",
        hunks: [],
      },
      {
        path: "web/src/features/desk/sheets/diff-provenance-badges.tsx",
        status: "A",
        new_blob_oid: "4".repeat(40),
        label: "human_direct",
        epistemic: "observed_fact",
        reason: "confirmed_human_direct",
        hunks: [
          {
            path: "web/src/features/desk/sheets/diff-provenance-badges.tsx",
            new_blob_oid: "4".repeat(40),
            hunk_header: "@@ -0,0 +12,18 @@",
            hunk_fingerprint: "c".repeat(64),
            label: "human_direct",
            epistemic: "observed_fact",
            reason: "confirmed_human_direct",
          },
        ],
      },
      {
        path: "internal/desk/rogue.go",
        status: "M",
        new_blob_oid: "5".repeat(40),
        label: "unobserved_diff",
        epistemic: "observed_fact",
        reason: "no_observed_write_event",
        run_id: 2248,
        hunks: [
          {
            path: "internal/desk/rogue.go",
            new_blob_oid: "5".repeat(40),
            hunk_header: "@@ -100,2 +104,7 @@ func sneaky()",
            hunk_fingerprint: "d".repeat(64),
            label: "unobserved_diff",
            epistemic: "observed_fact",
            reason: "no_observed_write_event",
            run_id: 2248,
          },
        ],
      },
    ],
  };
}

function makeDegradedReport(): ProvenanceReport {
  return {
    epistemic: "not_observed",
    coverage: "partial",
    run_id: 2248,
    has_unobserved_diff: false,
    unobserved_paths: [],
    summary: {
      total_files: 2,
      agent_observed: 0,
      blind_edit: 0,
      carried_over: 1,
      human_direct: 0,
      unobserved_diff: 0,
      not_observed: 1,
    },
    files: [
      {
        path: "docs/adr/ADR-0061.md",
        label: "carried_over",
        epistemic: "observed_fact",
        reason: "matched_prev_decision_blob",
        hunks: [],
      },
      {
        path: "web/src/features/desk/sheets/diff-flow-outline.tsx",
        label: "not_observed",
        epistemic: "not_observed",
        reason: "incomplete_trace_coverage",
        hunks: [],
      },
    ],
  };
}

describe("9-locale provenance dictionary completeness", () => {
  it("provides complete non-empty labels, descriptions, coverage, epistemic, and reasons for all 9 locales", () => {
    expect(Object.keys(DIFF_PROVENANCE_LABELS).sort()).toEqual(
      SUPPORTED_LOCALES.map((l) => l.code).sort(),
    );
    expect([...PROVENANCE_BADGE_ORDER].sort()).toEqual([...PROVENANCE_LABELS].sort());

    for (const meta of SUPPORTED_LOCALES) {
      const dict = getDiffProvenanceLabels(meta.code);
      expect(dict.sectionTitle.trim().length).toBeGreaterThan(0);
      expect(dict.summaryAriaLabel.trim().length).toBeGreaterThan(0);
      expect(dict.degradedNotice.trim().length).toBeGreaterThan(0);
      expect(dict.unobservedAlert.trim().length).toBeGreaterThan(0);
      expect(dict.unobservedCountNote.trim().length).toBeGreaterThan(0);
      expect(dict.blindEditCountNote.trim().length).toBeGreaterThan(0);
      expect(dict.unavailableNotice.trim().length).toBeGreaterThan(0);
      expect(dict.hunksLabel.trim().length).toBeGreaterThan(0);

      for (const label of PROVENANCE_LABELS) {
        expect(dict.labels[label].trim().length).toBeGreaterThan(0);
        expect(dict.descriptions[label].trim().length).toBeGreaterThan(0);
      }
      for (const cov of PROVENANCE_COVERAGES) {
        expect(dict.coverage[cov].trim().length).toBeGreaterThan(0);
      }
      for (const ep of PROVENANCE_EPISTEMICS) {
        expect(dict.epistemic[ep].trim().length).toBeGreaterThan(0);
      }
      for (const reason of PROVENANCE_REASONS) {
        expect(dict.reasons[reason].trim().length).toBeGreaterThan(0);
      }
    }

    const ru = getDiffProvenanceLabels("ru");
    expect(formatProvenanceReason("blind_edit_tp", ru)).toBe(ru.reasons.blind_edit_tp);
    expect(formatProvenanceReason("future_server_reason", ru)).toBe("future_server_reason");
    expect(formatProvenanceReason("   ", ru)).toBeUndefined();
  });
});

describe("ProvenanceLabelBadge, DiffProvenanceSummaryStrip, and DiffFileHunkProvenanceList", () => {
  it("renders all 6 provenance labels in default and compact modes with semantic tones", () => {
    expect(getProvenanceBadgeVariant("agent_observed")).toBe("success");
    expect(getProvenanceBadgeVariant("blind_edit")).toBe("warning");
    expect(getProvenanceBadgeVariant("carried_over")).toBe("neutral");
    expect(getProvenanceBadgeVariant("human_direct")).toBe("info");
    expect(getProvenanceBadgeVariant("unobserved_diff")).toBe("danger");
    expect(getProvenanceBadgeVariant("not_observed")).toBe("outline");

    const ru = getDiffProvenanceLabels("ru");
    for (const label of PROVENANCE_LABELS) {
      const fullHtml = renderToStaticMarkup(
        <ProvenanceLabelBadge
          label={label}
          epistemic={label === "not_observed" ? "not_observed" : "observed_fact"}
          reason="confirmed_human_direct"
          count={2}
          locale="ru"
        />,
      );
      expect(fullHtml).toContain(`data-provenance-badge="${label}"`);
      expect(fullHtml).toContain(ru.labels[label]);
      expect(fullHtml).toContain(">2<");

      const compactHtml = renderToStaticMarkup(
        <ProvenanceLabelBadge label={label} compact locale="en" />,
      );
      expect(compactHtml).toContain(`data-provenance-badge="${label}"`);
      expect(compactHtml).toContain(getDiffProvenanceLabels("en").labels[label]);
    }
  });

  it("renders full summary strip with unobserved alert and calm degraded strip without false alarms", () => {
    const fullHtml = renderToStaticMarkup(
      <DiffProvenanceSummaryStrip report={makeFullReport()} onSelectFile={() => {}} locale="en" />,
    );
    expect(fullHtml).toContain('data-provenance-summary="observed_fact"');
    expect(fullHtml).toContain('data-provenance-coverage="full"');
    expect(fullHtml).toContain('data-provenance-summary-count="unobserved_diff"');
    expect(fullHtml).toContain('data-provenance-summary-count="blind_edit"');
    expect(fullHtml).toContain('data-provenance-summary-count="human_direct"');
    expect(fullHtml).toContain('data-provenance-summary-count="agent_observed"');
    expect(fullHtml).toContain('data-provenance-summary-count="carried_over"');
    expect(fullHtml).toContain('data-provenance-unobserved-alert="true"');
    expect(fullHtml).toContain('data-provenance-unobserved-file="internal/desk/rogue.go"');
    expect(fullHtml).not.toContain('data-provenance-degraded="true"');

    // Honest degradation (ADR-0027): incomplete coverage must never show an unobserved_diff alert.
    const degradedHtml = renderToStaticMarkup(
      <DiffProvenanceSummaryStrip
        report={{ ...makeDegradedReport(), has_unobserved_diff: true, unobserved_paths: ["x.go"] }}
        locale="ru"
      />,
    );
    expect(degradedHtml).toContain('data-provenance-summary="not_observed"');
    expect(degradedHtml).toContain('data-provenance-coverage="partial"');
    expect(degradedHtml).toContain('data-provenance-degraded="true"');
    expect(degradedHtml).toContain("частичная трасса");
    expect(degradedHtml).not.toContain('data-provenance-unobserved-alert="true"');
  });

  it("renders hunk-level provenance list and invokes click handler on hunk selection", () => {
    const file = makeFullReport().files[4];
    const html = renderToStaticMarkup(<DiffFileHunkProvenanceList file={file} locale="en" />);
    expect(html).toContain('data-provenance-file="internal/desk/rogue.go"');
    expect(html).toContain('data-provenance-file-label="unobserved_diff"');
    expect(html).toContain(`data-provenance-hunk="${"d".repeat(64)}"`);
    expect(html).toContain("@@ -100,2 +104,7 @@ func sneaky()");
    expect(html).toContain("#dddddddd");

    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
    const restore = overrideGlobals({
      IS_REACT_ACT_ENVIRONMENT: true,
      window: dom.window as unknown as Window & typeof globalThis,
      document: dom.window.document,
      HTMLElement: dom.window.HTMLElement,
    });
    try {
      const container = dom.window.document.getElementById("root");
      if (!container) throw new Error("missing root");
      const picked: string[] = [];
      const root = createRoot(container);
      React.act(() => {
        root.render(
          <DiffFileHunkProvenanceList
            file={file}
            onSelectHunk={(h) => picked.push(h.hunk_fingerprint)}
            locale="en"
          />,
        );
      });
      const btn = container.querySelector("button");
      expect(btn).not.toBeNull();
      React.act(() => {
        btn?.click();
      });
      expect(picked).toEqual(["d".repeat(64)]);
      React.act(() => {
        root.unmount();
      });
    } finally {
      restore();
      dom.window.close();
    }
  });

  it("builds DiffLineAnnotationsByFile only for high-signal provenance labels anchored on hunk new lines", () => {
    const labels = getDiffProvenanceLabels("en");
    const annotations = buildProvenanceLineAnnotations(makeFullReport(), labels);

    expect(annotations.has("web/src/api/desk/hunk-provenance.ts")).toBe(false);
    expect(annotations.has("docs/adr/ADR-0061.md")).toBe(false);

    const rogueLine = annotations.get("internal/desk/rogue.go")?.get(104);
    expect(rogueLine).toHaveLength(1);
    expect(rogueLine?.[0].tone).toBe("danger");
    expect(rogueLine?.[0].status).toBe("unobserved_diff");

    const blindLine = annotations.get("web/src/features/desk/sheets/diff-flow-outline.tsx")?.get(45);
    expect(blindLine).toHaveLength(1);
    expect(blindLine?.[0].tone).toBe("warning");
    expect(blindLine?.[0].status).toBe("blind_edit");

    const humanLine = annotations
      .get("web/src/features/desk/sheets/diff-provenance-badges.tsx")
      ?.get(12);
    expect(humanLine).toHaveLength(1);
    expect(humanLine?.[0].tone).toBe("info");
    expect(humanLine?.[0].status).toBe("human_direct");
  });
});

describe("DiffFlowOutline provenance integration", () => {
  const sampleFiles = [
    makeMockFile("docs/adr/ADR-0061.md", 10, 0),
    makeMockFile("internal/desk/rogue.go", 15, 2),
    makeMockFile("web/src/api/desk/hunk-provenance.ts", 120, 0),
    makeMockFile("web/src/features/desk/sheets/diff-flow-outline.tsx", 45, 5),
    makeMockFile("web/src/features/desk/sheets/diff-provenance-badges.tsx", 90, 0),
  ];

  it("renders per-file provenance badges, header counters, and summary strip in flow and alpha modes", () => {
    const report = makeFullReport();

    const flowHtml = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={orderDiffFiles(sampleFiles, "flow")}
        orderMode="flow"
        hideGenerated={false}
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        provenanceReport={report}
        onSelectFile={() => {}}
        locale="ru"
      />,
    );
    expect(flowHtml).toContain('data-diff-provenance-unobserved="1"');
    expect(flowHtml).toContain("1 ненаблюд.");
    expect(flowHtml).toContain('data-diff-provenance-blind-edit="1"');
    expect(flowHtml).toContain("1 вслепую");
    expect(flowHtml).toContain('data-provenance-summary="observed_fact"');
    expect(flowHtml).toContain(
      'data-flow-file="internal/desk/rogue.go" data-flow-provenance="unobserved_diff"',
    );
    expect(flowHtml).toContain(
      'data-flow-file="web/src/features/desk/sheets/diff-flow-outline.tsx" data-flow-provenance="blind_edit"',
    );
    expect(flowHtml).toContain(
      'data-flow-file="web/src/features/desk/sheets/diff-provenance-badges.tsx" data-flow-provenance="human_direct"',
    );
    expect(flowHtml).toContain(
      'data-flow-file="web/src/api/desk/hunk-provenance.ts" data-flow-provenance="agent_observed"',
    );
    expect(flowHtml).toContain(
      'data-flow-file="docs/adr/ADR-0061.md" data-flow-provenance="carried_over"',
    );

    const alphaHtml = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={orderDiffFiles(sampleFiles, "alpha")}
        orderMode="alpha"
        hideGenerated={false}
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        provenanceReport={report}
        onSelectFile={() => {}}
        locale="en"
      />,
    );
    expect(alphaHtml).toContain('data-diff-flow-outline="alpha"');
    expect(alphaHtml).toContain('data-flow-provenance="unobserved_diff"');
    expect(alphaHtml).toContain("Unobserved diff");
    expect(alphaHtml).toContain("Human edit");
  });

  it("shows honest degraded coverage pill and not_observed badge without unobserved alarm", () => {
    const degraded = makeDegradedReport();
    const html = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={orderDiffFiles(sampleFiles.slice(0, 4), "flow")}
        orderMode="flow"
        hideGenerated={false}
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        provenanceReport={degraded}
        onSelectFile={() => {}}
        locale="en"
      />,
    );
    expect(html).toContain('data-diff-provenance-coverage="partial"');
    expect(html).toContain("partial trace");
    expect(html).toContain('data-flow-provenance="not_observed"');
    expect(html).not.toContain("data-diff-provenance-unobserved");
  });

  it("supports direct provenanceByFile map with leading ./ path normalization and stays inert when omitted", () => {
    const directMap = new Map<string, FileProvenance>([
      [
        "./web/src/features/desk/sheets/diff-flow-outline.tsx",
        {
          path: "web/src/features/desk/sheets/diff-flow-outline.tsx",
          label: "human_direct",
          epistemic: "observed_fact",
          reason: "confirmed_human_direct",
          hunks: [],
        },
      ],
    ]);

    const withMapHtml = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={orderDiffFiles([sampleFiles[3]], "flow")}
        orderMode="flow"
        hideGenerated={false}
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        provenanceByFile={directMap}
        onSelectFile={() => {}}
        locale="en"
      />,
    );
    expect(withMapHtml).toContain('data-flow-provenance="human_direct"');
    expect(withMapHtml).toContain("Human edit");

    const withoutProvHtml = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={orderDiffFiles([sampleFiles[3]], "flow")}
        orderMode="flow"
        hideGenerated={false}
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        onSelectFile={() => {}}
        locale="en"
      />,
    );
    expect(withoutProvHtml).not.toContain("data-flow-provenance");
    expect(withoutProvHtml).not.toContain("data-provenance-badge");
    expect(withoutProvHtml).not.toContain("data-provenance-summary");
  });
});

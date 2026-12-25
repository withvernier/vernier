import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetGitDiffQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import { getLocale, SUPPORTED_LOCALES, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { DiffFilterBar, getDiffFilterLabels } from "./sheets/diff-filter-bar";
import { getDiffFlowLabels } from "./sheets/diff-flow-order";
import { DiffSheet, DiffSheetHeader } from "./sheets/diff-sheet";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeTestEntity(): StreamEntity {
  return {
    id: "task:VRN-888",
    code: "VRN-888",
    number: 888,
    title: "Accessible DiffSheet order buttons",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "12:00",
    author: "agent",
    summary: "",
    branch: "feat/vrn-888-r1",
    parentTaskId: null,
    parts: [],
    paths: ["web/src/features/desk/sheets/diff-sheet.tsx"],
    unblocks: [],
    blockedBy: [],
    hasEvidence: false,
    evidenceCount: 0,
    checksPassed: 0,
    checksTotal: 0,
    timeline: [],
    diffFiles: [],
    remarks: [],
    relatedSpecs: [],
    relatedAdrs: [],
    relatedC4: [],
    meta: {},
  } as unknown as StreamEntity;
}

describe("DiffSheetHeader mobile accessibility", () => {
  it("exposes explicit aria-label on flow and alpha order buttons for narrow viewports", () => {
    const entity = makeTestEntity();
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale.code, { persist: false, notifyBridge: false });
      const labels = getDiffFlowLabels(locale.code);
      const html = renderToStaticMarkup(
        React.createElement(DiffSheetHeader, {
          entity,
          diffFilesCount: 2,
          totalAdd: 4,
          totalDel: 1,
          codeRemarksCount: 0,
          orderMode: "flow",
          onOrderModeChange: () => {},
          labels,
          onCloseSheet: () => {},
        }),
      );
      const dom = new JSDOM(html);
      const flowBtn = dom.window.document.querySelector('[data-diff-order-mode="flow"]');
      const alphaBtn = dom.window.document.querySelector('[data-diff-order-mode="alpha"]');
      expect(flowBtn?.getAttribute("aria-label")).toBe(labels.orderFlow);
      expect(alphaBtn?.getAttribute("aria-label")).toBe(labels.orderAlpha);
      expect(flowBtn?.getAttribute("aria-pressed")).toBe("true");
      expect(alphaBtn?.getAttribute("aria-pressed")).toBe("false");
    }
  });

  it("advertises Alt+[ / ] file navigation hint in DiffFilterBar across all supported locales", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const labels = getDiffFilterLabels(locale.code);
      const html = renderToStaticMarkup(
        React.createElement(DiffFilterBar, {
          activeFilter: "all",
          counts: { all: 2, out_of_plan: 0, high_risk: 0, code_only: 2, mutants: 0 },
          onChangeFilter: () => {},
          locale: locale.code,
        }),
      );
      expect(html).toContain('data-diff-keynav-hint="true"');
      expect(html).toContain("Alt+[ / ]");
      expect(labels.navShortcutHint).toContain("Alt+[ / ]");
      expect(labels.navShortcutTitle).toContain("Alt+[");
      expect(labels.navShortcutTitle).toContain("Alt+]");
    }
  });

  it("renders DiffSheet cleanly without duplicate ribbon, toolbar plan badge, or auto-expanded outline", () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const entity: StreamEntity = {
      id: "VRN-900", code: "VRN-900", number: 900, title: "Compact DiffSheet",
      kind: "work", level: "L2", risk: "low", riskReason: "", origin: "internal",
      isPending: true, state: "results_due", unread: false, time: "12:00", author: "Agent",
      summary: "", branch: "feat/vrn-900-r1", parentTaskId: null, part: "R1",
      paths: ["internal/desk/a.go"], unblocks: [], openspecFiles: [],
      parts: [{ key: "R1", text: "Part R1", state: "pending", paths: ["internal/desk/a.go"], requiredChecks: [] }],
      runs: [], inputChecks: [],
      history: [{ id: 1, key: "R1", decision: "", at: "12:00", reason: "rev1", baseSha: "1111111", commitSha: "2222222" }],
      letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: true,
    };
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-900"), {});
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "2222222" }), {
      files: [
        { path: "internal/desk/a.go", status: "modified", additions: 3, deletions: 1, patch: "@@ -1,1 +1,2 @@\n package desk\n+const A = 1" },
        { path: "internal/desk/b.go", status: "modified", additions: 2, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package desk\n+const B = 2" },
      ],
    });
    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: queryClient },
        React.createElement(DiffSheet, {
          entity,
          isLive: true,
          remarks: [],
          onAddCodeRemark: () => {},
          onDeleteRemark: () => {},
          onOpenSpecSheet: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );
    expect(html).toContain('data-diff-sheet="VRN-900"');
    expect(html).toContain('data-diff-flow-outline="flow"');
    expect(html).not.toContain('data-flow-file="internal/desk/a.go"');
    expect(html).not.toContain("data-plan-check-badge");
    expect(html).not.toContain("n / p");
    expect(html).toContain("internal/desk/a.go");
    expect(html).toContain("internal/desk/b.go");
    queryClient.clear();
  });

  it("renders DiffHoldBanner and per-file/line open-in-editor buttons when an active worktree run exists", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    const entity: StreamEntity = {
      id: "VRN-1223", code: "VRN-1223", number: 1223, title: "Open in editor with hold",
      kind: "work", level: "L2", risk: "low", riskReason: "", origin: "internal",
      isPending: false, state: "in_progress", unread: false, time: "12:00", author: "Agent",
      summary: "", branch: "coord/vrn-1223-r3", parentTaskId: null, part: "R3",
      paths: ["internal/desk/workspace/workspace.go"], unblocks: [], openspecFiles: [],
      parts: [{ key: "R3", text: "Part R3", state: "missing", paths: ["internal/desk/workspace/workspace.go"], requiredChecks: [] }],
      runs: [{ id: 2196, part: "R3", branch: "coord/vrn-1223-r3", base: "1111111", root: "/tmp/wt", hold_active: true, lease_fingerprint: "deadbeef1234" }],
      inputChecks: [],
      history: [{ id: 1, key: "R3", decision: "", at: "12:00", reason: "rev1", baseSha: "1111111", commitSha: "2222222" }],
      letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: true,
    };
    queryClient.setQueryData(getGetTaskDetailQueryKey("VRN-1223"), {});
    queryClient.setQueryData(getGetGitDiffQueryKey({ repo: undefined, base: "1111111", head: "2222222" }), {
      files: [
        { path: "internal/desk/workspace/workspace.go", status: "modified", additions: 1, deletions: 0, patch: "@@ -1,1 +1,2 @@\n package workspace\n+// line 2" },
      ],
    });
    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: queryClient },
        React.createElement(DiffSheet, {
          entity,
          isLive: true,
          remarks: [],
          onAddCodeRemark: () => {},
          onDeleteRemark: () => {},
          onOpenSpecSheet: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );
    expect(html).toContain('data-diff-hold-banner="true"');
    expect(html).toContain('data-hold-active="true"');
    expect(html).toContain('data-diff-hold-release="true"');
    expect(html).toContain('data-diff-open-editor="internal/desk/workspace/workspace.go"');
    expect(html).toContain('data-diff-open-line="2"');
    queryClient.clear();
  });
});

import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getLocale, SUPPORTED_LOCALES, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { getDiffFlowLabels } from "./sheets/diff-flow-order";
import { DiffSheetHeader } from "./sheets/diff-sheet";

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
});

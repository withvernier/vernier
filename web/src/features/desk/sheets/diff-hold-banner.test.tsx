import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getLocale, SUPPORTED_LOCALES, setLocale, t } from "@/lib/i18n";
import { DiffHoldBannerView, resolveActiveHoldRun } from "./diff-hold-banner";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("DiffHoldBanner", () => {
  it("renders Open in editor action when idle and Finish editing (release hold) button when hold is active across all 9 locales", () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale.code, { persist: false, notifyBridge: false });

      const idleHtml = renderToStaticMarkup(
        React.createElement(DiffHoldBannerView, {
          runId: 2196,
          part: "R3",
          branch: "coord/vrn-1223-r3",
          holdActive: false,
          leaseFingerprint: "abcdef1234567890",
          allowLocalTools: true,
          busy: null,
          targetFile: "web/src/features/desk/sheets/diff-sheet.tsx",
          targetLine: 42,
          onOpenInEditor: () => {},
          onReleaseHold: () => {},
        }),
      );
      expect(idleHtml).toContain('data-diff-hold-banner="true"');
      expect(idleHtml).toContain('data-hold-active="false"');
      expect(idleHtml).toContain('data-diff-hold-open-editor="true"');
      expect(idleHtml).toContain(t("diff.hold.openInEditor"));
      expect(idleHtml).toContain("lease:abcdef12");
      expect(idleHtml).not.toContain('data-diff-hold-release="true"');

      const heldHtml = renderToStaticMarkup(
        React.createElement(DiffHoldBannerView, {
          runId: 2196,
          part: "R3",
          branch: "coord/vrn-1223-r3",
          holdActive: true,
          leaseFingerprint: "fedcba9876543210",
          allowLocalTools: true,
          busy: null,
          onOpenInEditor: () => {},
          onReleaseHold: () => {},
        }),
      );
      expect(heldHtml).toContain('data-hold-active="true"');
      expect(heldHtml).toContain('data-diff-hold-release="true"');
      expect(heldHtml).toContain(t("diff.hold.releaseButton"));
      expect(heldHtml).toContain(t("diff.hold.activeBadge"));
      expect(heldHtml).toContain("lease:fedcba98");
    }
  });

  it("hides local editor launch in remote mode while keeping remote hold release available", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      React.createElement(DiffHoldBannerView, {
        runId: 2196,
        part: "R3",
        branch: "coord/vrn-1223-r3",
        holdActive: true,
        allowLocalTools: false,
        busy: null,
        onOpenInEditor: () => {},
        onReleaseHold: () => {},
      }),
    );
    expect(html).not.toContain('data-diff-hold-open-editor="true"');
    expect(html).toContain('data-diff-hold-release="true"');
    expect(html).toContain("Завершить правку (снять hold)");
  });

  it("shows A0 re-check notice with short tree SHA after releasing hold", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      React.createElement(DiffHoldBannerView, {
        runId: 2196,
        part: "R3",
        branch: "coord/vrn-1223-r3",
        holdActive: false,
        allowLocalTools: true,
        busy: null,
        lastRelease: { changedCount: 2, treeSha: "1234567890abcdef", a0Invalidated: true },
        onOpenInEditor: () => {},
        onReleaseHold: () => {},
      }),
    );
    expect(html).toContain('data-diff-hold-released-notice="true"');
    expect(html).toContain("2");
    expect(html).toContain("1234567");
  });

  it("resolves active run matching target part and returns null for closed entities", () => {
    const run1 = { id: 10, part: "R1", branch: "b1", base: "aaa", root: "/tmp/1" };
    const run3 = { id: 30, part: "R3", branch: "b3", base: "bbb", root: "/tmp/3" };
    expect(
      resolveActiveHoldRun(
        { runs: [run1, run3], part: "R1", closedStatus: null },
        { id: "t3", kind: "history", label: "R3", partKey: "R3", head: "ccc" },
      )?.id,
    ).toBe(30);
    expect(
      resolveActiveHoldRun({ runs: [run1], part: "R1", closedStatus: "done" }),
    ).toBeNull();
  });
});

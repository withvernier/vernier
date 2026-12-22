import { afterEach, describe, expect, it } from "bun:test";
import { getLocale, setLocale, t as tr } from "@/lib/i18n";
import { humanDocStatusMeta } from "./sheet-labels";

const INITIAL_LOCALE = getLocale();
const LOCALES = ["ru", "en"] as const;

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("humanDocStatusMeta", () => {
  for (const locale of LOCALES) {
    describe(`locale=${locale}`, () => {
      it("classifies negative and stale statuses as neutral without current tooltip", () => {
        setLocale(locale, { persist: false, notifyBridge: false });
        const currentTooltip = tr("sheet.docCurrentTooltip");
        const statusTooltip = tr("sheet.docStatusTooltip");

        for (const status of [
          "Неактуально",
          "Не актуально",
          "Не   актуально",
          "Не верифицировано",
          "Не верифицирован",
          "unverified",
          "outdated",
          "stale",
          "archived",
        ]) {
          const meta = humanDocStatusMeta(status);
          expect(meta.variant).toBe("neutral");
          expect(meta.tooltip).toBe(statusTooltip);
          expect(meta.tooltip).not.toBe(currentTooltip);
        }

        const deprecated = humanDocStatusMeta("deprecated");
        expect(deprecated.variant).toBe("neutral");
        expect(deprecated.tooltip).toBe(tr("sheet.docDeprecatedTooltip"));
        expect(deprecated.tooltip).not.toBe(currentTooltip);

        const deprecatedRu = humanDocStatusMeta("устарело");
        expect(deprecatedRu.variant).toBe("neutral");
        expect(deprecatedRu.tooltip).toBe(tr("sheet.docDeprecatedTooltip"));
        expect(deprecatedRu.tooltip).not.toBe(currentTooltip);

        const superseded = humanDocStatusMeta("superseded");
        expect(superseded.variant).toBe("neutral");
        expect(superseded.tooltip).toBe(tr("sheet.docSupersededTooltip"));
        expect(superseded.tooltip).not.toBe(currentTooltip);

        const supersededRu = humanDocStatusMeta("заменено");
        expect(supersededRu.variant).toBe("neutral");
        expect(supersededRu.tooltip).toBe(tr("sheet.docSupersededTooltip"));
        expect(supersededRu.tooltip).not.toBe(currentTooltip);
      });

      it("classifies positive statuses as success", () => {
        setLocale(locale, { persist: false, notifyBridge: false });
        const currentTooltip = tr("sheet.docCurrentTooltip");

        for (const status of [
          "Актуально",
          "Актуален",
          "Актуальна",
          "Верифицировано",
          "Верифицирован",
          "Верифицирована",
          "Верифицирован (live)",
          "  Верифицирован   (live)  ",
          "verified",
          "current",
          "live",
          "active",
          "Live · main",
          "Live · feat/vrn-978-r3",
        ]) {
          const meta = humanDocStatusMeta(status);
          expect(meta.variant).toBe("success");
          expect(meta.tooltip).toBe(currentTooltip);
        }

        for (const status of ["accepted", "Принято"]) {
          const meta = humanDocStatusMeta(status);
          expect(meta.variant).toBe("success");
          expect(meta.label).toBe(tr("sheet.docAccepted"));
          expect(meta.tooltip).toBe(tr("sheet.docAcceptedTooltip"));
        }
      });

      it("classifies proposed and draft statuses as warning", () => {
        setLocale(locale, { persist: false, notifyBridge: false });

        for (const status of ["proposed", "draft", "Предложено"]) {
          const meta = humanDocStatusMeta(status);
          expect(meta.variant).toBe("warning");
          expect(meta.label).toBe(tr("sheet.docProposed"));
          expect(meta.tooltip).toBe(tr("sheet.docProposedTooltip"));
        }
      });

      it("falls back to neutral with generic tooltip for unknown or empty statuses", () => {
        setLocale(locale, { persist: false, notifyBridge: false });
        const currentTooltip = tr("sheet.docCurrentTooltip");
        const statusTooltip = tr("sheet.docStatusTooltip");

        for (const status of [
          "custom-unknown",
          "livelihood",
          "live-deprecated",
          "Актуально ли?",
          "Верифицировать позже",
        ]) {
          const meta = humanDocStatusMeta(status);
          expect(meta.variant).toBe("neutral");
          expect(meta.label).toBe(status);
          expect(meta.tooltip).toBe(statusTooltip);
          expect(meta.tooltip).not.toBe(currentTooltip);
        }

        for (const status of ["", "   ", null, undefined]) {
          const meta = humanDocStatusMeta(status);
          expect(meta.variant).toBe("neutral");
          expect(meta.tooltip).toBe(statusTooltip);
          expect(meta.tooltip).not.toBe(currentTooltip);
        }
      });
    });
  }
});

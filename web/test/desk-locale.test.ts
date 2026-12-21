import { afterEach, beforeEach, expect, it } from "bun:test";
import { formatShortTime } from "@/api/desk/snapshot-provenance";
import { describeEmbedderStatus, type RAGEmbedderStatus } from "@/features/desk/knowledge-rag-section";
import { getLocale, setLocale } from "@/lib/i18n";

let previousLocale: ReturnType<typeof getLocale>;

beforeEach(() => {
  previousLocale = getLocale();
  setLocale("en", { persist: false, notifyBridge: false });
});

afterEach(() => {
  setLocale(previousLocale, { persist: false, notifyBridge: false });
});

it("formats snapshot timestamps in the active locale", () => {
  const recent = new Date(Date.now() - 12 * 60_000).toISOString();
  const old = "2024-01-15T12:00:00Z";
  const minutes = (locale: string) =>
    new Intl.NumberFormat(locale, { style: "unit", unit: "minute", unitDisplay: "narrow" }).format(12);
  const date = (locale: string) =>
    new Intl.DateTimeFormat(locale, { day: "numeric", month: "short" }).format(new Date(old));

  expect(formatShortTime()).toBe("Live");
  expect(formatShortTime(new Date().toISOString())).toBe("Now");
  expect(formatShortTime(recent)).toBe(minutes("en"));
  expect(formatShortTime(old)).toBe(date("en"));

  setLocale("ru", { persist: false, notifyBridge: false });
  expect(formatShortTime()).toBe("В реальном времени");
  expect(formatShortTime(recent)).toBe(minutes("ru"));
  expect(formatShortTime(old)).toBe(date("ru"));
});

it("reports an available embedding model using its actual name or the localized hybrid label", () => {
  const embedder: RAGEmbedderStatus = { available: true, mode: "hybrid", provider: "ollama", model: " custom-model " };
  expect(describeEmbedderStatus(embedder).label).toBe("Hybrid · custom-model");
  expect(describeEmbedderStatus({ ...embedder, model: "  " })).toEqual({
    label: "Hybrid",
    mode: "hybrid",
    variant: "success",
  });

  setLocale("ru", { persist: false, notifyBridge: false });
  expect(describeEmbedderStatus({ ...embedder, model: "" }).label).toBe("Гибридный");
});

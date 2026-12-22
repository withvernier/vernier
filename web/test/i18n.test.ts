import { afterEach, describe, expect, it } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { normalizeCapabilities } from "@/api/desk/capabilities";
import { AuthLoginScreen } from "@/app/auth-login-screen";
import { BinaryStaleToastCard } from "@/app/binary-stale-banner";
import {
  deriveLiveConnectionState,
  LiveConnectionBanner,
  LiveConnectionFallback,
} from "@/app/live-connection-fallback";
import { LocaleMenu, LocaleMenuBody } from "@/app/locale-menu";
import { THEME_PRESET_BY_ID } from "@/app/theme";
import { ThemeMenu } from "@/app/theme-menu";
import { extractLocaleFromBridgeEvent } from "@/app/use-macos-bridge";
import { UserAccountBadge, UserAccountBadgeMenuBody } from "@/app/user-account-badge";
import { Menu } from "@/components/ui/menu";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ChatActionCardMessage } from "@/features/coordinator/chat-action-card-message";
import { CoordinatorIntakePanel } from "@/features/coordinator/coordinator-intake-panel";
import { ChatLiveAgentsDock } from "@/features/coordinator/chat-live-agents-dock";
import {
  SettingsJournalSection,
  SettingsModeBlock,
  SettingsRunnersSection,
} from "@/features/coordinator/chat-settings-drawer";
import { ControlLevelSelector } from "@/features/coordinator/control-level-switcher";
import { PlanMergeWarnings } from "@/features/desk/components/plan-merge-warnings";
import { GraphOverlayHeader, GraphOverlayLegendFooter } from "@/features/desk/graph-overlay-controls";
import { KnowledgeCatalogTab, KnowledgeZonesTab } from "@/features/desk/knowledge-sheet-sections";
import { EntityProvenanceFooter } from "@/features/desk/sheets/entity-provenance-footer";
import { DeskAdrStack } from "@/features/desk/sliding/desk-connections-rail";
import { DeskTaskFooter } from "@/features/desk/sliding/desk-task-footer";
import type { SlidingDeskProps } from "@/features/desk/sliding/desk-props";
import type { DeskPaneActionProps, DeskPaneProps } from "@/features/desk/sliding/pane-props";
import type { SlidingDeskState } from "@/features/desk/sliding/use-sliding-desk";
import { StreamHeaderBar, StreamSearchBar } from "@/features/desk/stream-header-bar";
import { StreamWaitingSection } from "@/features/desk/stream-sheet-sections";
import { LEVEL_COLOR, RISK_COLOR } from "@/lib/color-coding";
import {
  applyExternalLocale, BUNDLED_LOCALES, DEFAULT_LOCALE, detectInitialLocale,
  formatDateTime, formatShortDate, formatTime, getLocale, LOCALE_STORAGE_KEY,
  normalizeLocale, plural, SUPPORTED_LOCALES, setLocale, subscribeLocale, t,
} from "@/lib/i18n";
import enMessages from "@/lib/i18n/locales/en.json";
import ruMessages from "@/lib/i18n/locales/ru.json";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";
import { withWindow } from "./with-window";

const CYRILLIC_RE = /[А-Яа-яЁё]/;

const noop = () => {};
const asyncNoop = async () => {};

function makeI18nEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  const reviewItem = {
    id: "rev-560", kind: "review" as const, level: "L2" as const, risk: "low" as const,
    taskCode: "VRN-560", title: "Approve plan", summary: "Plan ready for review",
    sender: "agent", timeLabel: "14:30", status: "pending" as const,
  };
  return {
    id: "VRN-560", code: "VRN-560", number: 560, title: "Localize Sliding Desk surfaces",
    kind: "review", state: "plan_review", level: "L2", risk: "low", riskReason: "",
    isPending: true, unread: false, time: "14:30", author: "agent", summary: "Plan ready",
    branch: "feat/vrn-560-r2", parentTaskId: null, origin: "internal", part: "plan",
    paths: [], unblocks: [], openspecFiles: [], parts: [], runs: [], inputChecks: [],
    history: [{ id: 11, decision: "approved", reviewer: "reviewer", key: "plan", timeLabel: "14:00", reason: "ok" }],
    letters: [], timeline: [], markdownBody: "", inboxItem: reviewItem, reviewItem,
    hasConversation: true, hasDiff: true, ...overrides,
  } as StreamEntity;
}

const PLACEHOLDER_RE = /\{([a-zA-Z0-9_.-]+)\}/g;

function extractPlaceholders(value: string): string[] {
  const found = new Set<string>();
  for (const match of value.matchAll(PLACEHOLDER_RE)) {
    if (match[1]) found.add(match[1]);
  }
  return Array.from(found).sort();
}

const INITIAL_TEST_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_TEST_LOCALE, { persist: false, notifyBridge: false });
});

describe("i18n dictionary completeness and parity", () => {
  it("has 100% key parity between en.json and ru.json with zero empty values", () => {
    const enKeys = Object.keys(enMessages).sort();
    const ruKeys = Object.keys(ruMessages).sort();

    const missingInRu = enKeys.filter((k) => !Object.hasOwn(ruMessages, k));
    const extraInRu = ruKeys.filter((k) => !Object.hasOwn(enMessages, k));

    expect(enKeys.length).toBeGreaterThan(100);
    expect(missingInRu).toEqual([]);
    expect(extraInRu).toEqual([]);

    const emptyEn = Object.entries(enMessages)
      .filter(([, val]) => typeof val !== "string" || val.trim().length === 0)
      .map(([key]) => key);
    const emptyRu = Object.entries(ruMessages)
      .filter(([, val]) => typeof val !== "string" || val.trim().length === 0)
      .map(([key]) => key);
    expect(emptyEn).toEqual([]);
    expect(emptyRu).toEqual([]);
  });

  it("keeps identical {placeholder} sets across en.json and ru.json for every key", () => {
    const mismatches: Array<{ key: string; en: string[]; ru: string[] }> = [];
    for (const key of Object.keys(enMessages) as Array<keyof typeof enMessages>) {
      const enPh = extractPlaceholders(enMessages[key]);
      const ruPh = extractPlaceholders(ruMessages[key]);
      if (JSON.stringify(enPh) !== JSON.stringify(ruPh)) {
        mismatches.push({ key, en: enPh, ru: ruPh });
      }
    }
    expect(mismatches).toEqual([]);
  });

  it("exposes supported locale metadata with en/ru bundled in tier 1", () => {
    expect(SUPPORTED_LOCALES.length).toBe(9);
    expect(BUNDLED_LOCALES.filter((l) => l.tier === 1).map((l) => l.code)).toEqual(["en", "ru"]);
    expect(BUNDLED_LOCALES.map((l) => l.code)).toEqual([
      "en", "ru", "zh-CN", "ja", "de", "es", "fr", "ko", "pt-BR",
    ]);
    expect(DEFAULT_LOCALE).toBe("en");
  });
});

describe("normalizeLocale and detectInitialLocale", () => {
  it("normalizes BCP-47 tags, underscores, script tags, and unknown values", () => {
    expect(normalizeLocale("en")).toBe("en"); expect(normalizeLocale("en-US")).toBe("en"); expect(normalizeLocale("en_GB")).toBe("en");
    expect(normalizeLocale("ru-RU")).toBe("ru"); expect(normalizeLocale("ru_RU")).toBe("ru");
    expect(normalizeLocale("zh_CN")).toBe("zh-CN"); expect(normalizeLocale("zh-Hans")).toBe("zh-CN"); expect(normalizeLocale("zh-Hans-CN")).toBe("zh-CN"); expect(normalizeLocale("zh")).toBe("zh-CN");
    expect(normalizeLocale("ja-JP")).toBe("ja"); expect(normalizeLocale("de-AT")).toBe("de"); expect(normalizeLocale("es-419")).toBe("es"); expect(normalizeLocale("fr-CA")).toBe("fr");
    expect(normalizeLocale("ko-KR")).toBe("ko"); expect(normalizeLocale("pt_BR")).toBe("pt-BR"); expect(normalizeLocale("pt-PT")).toBe("pt-BR");
    expect(normalizeLocale("xx-YY")).toBe("en"); expect(normalizeLocale("")).toBe("en"); expect(normalizeLocale(null)).toBe("en"); expect(normalizeLocale(undefined, "ru")).toBe("ru");
  });

  it("resolves locale in strict priority: localStorage -> __VERNIER_LOCALE__ -> navigator.language -> en", () => {
    const storageWithRu = { getItem: (k: string) => (k === LOCALE_STORAGE_KEY ? "ru" : null) };
    const emptyStorage = { getItem: () => null };

    expect(detectInitialLocale({ storage: storageWithRu, nativeLocale: "en", navigatorLanguage: "en-US" })).toBe("ru");
    expect(detectInitialLocale({ storage: emptyStorage, nativeLocale: "ru-RU", navigatorLanguage: "en-US" })).toBe("ru");
    expect(detectInitialLocale({ storage: emptyStorage, nativeLocale: undefined, navigatorLanguage: "ru-RU" })).toBe("ru");
    expect(detectInitialLocale({ storage: emptyStorage, nativeLocale: undefined, navigatorLanguage: "en-GB" })).toBe("en");
    // Bundled Tier-2 browser locale resolves directly; unsupported falls back to English
    expect(detectInitialLocale({ storage: emptyStorage, nativeLocale: undefined, navigatorLanguage: "de-DE" })).toBe("de");
    expect(detectInitialLocale({ storage: emptyStorage, nativeLocale: undefined, navigatorLanguage: "it-IT" })).toBe("en");
    expect(detectInitialLocale({ storage: emptyStorage, nativeLocale: undefined, navigatorLanguage: "" })).toBe("en");
  });
});

describe("translation interpolation, pluralization, and Intl formatters", () => {
  it("interpolates placeholders and falls back to en for tier-2 locales", () => {
    expect(t("header.project", { name: "Vernier" }, "en")).toBe("Project: Vernier");
    expect(t("header.project", { name: "Vernier" }, "ru")).toBe("Проект: Vernier");
    expect(t("header.project", { name: "Vernier" }, "zh-CN")).toContain("Vernier");
    expect(t("header.project", { name: "Vernier" }, "zh-CN")).not.toBe("Project: Vernier");
    expect(t("header.project", {}, "en")).toBe("Project: {name}");
  });

  it("formats plural forms with Intl.PluralRules for en and ru", () => {
    const enForms = { one: "{count} task", other: "{count} tasks" };
    const ruForms = { one: "{count} задача", few: "{count} задачи", many: "{count} задач", other: "{count} задачи" };
    expect(plural(1, enForms, "en")).toBe("1 task"); expect(plural(3, enForms, "en")).toBe("3 tasks");
    expect(plural(1, ruForms, "ru")).toBe("1 задача"); expect(plural(2, ruForms, "ru")).toBe("2 задачи");
    expect(plural(5, ruForms, "ru")).toBe("5 задач"); expect(plural(21, ruForms, "ru")).toBe("21 задача");
  });

  it("formats dates and times cleanly via Intl and rejects invalid dates", () => {
    const sample = new Date("2026-04-15T14:30:00Z");
    expect(formatShortDate(sample, "en").length).toBeGreaterThan(0);
    expect(formatShortDate(sample, "ru").length).toBeGreaterThan(0);
    expect(formatTime(sample, "en").length).toBeGreaterThan(0);
    expect(formatDateTime(sample, "en").length).toBeGreaterThan(0);
    expect(formatShortDate("not-a-date", "en")).toBe("");
    expect(formatTime("not-a-date", "en")).toBe("");
    expect(formatDateTime("not-a-date", "en")).toBe("");
  });
});

describe("setLocale persistence, document lang, subscribers, and macOS bridge", () => {
  it("persists to localStorage, updates document.documentElement.lang, notifies listeners and posts vernierSetLocale", () => {
    const prevDocument = Object.getOwnPropertyDescriptor(globalThis, "document");
    const docRoot = { lang: "" };
    Object.defineProperty(globalThis, "document", {
      value: { documentElement: docRoot },
      configurable: true,
    });

    const storageMap = new Map<string, string>();
    const posted: string[] = [];
    let notifyCount = 0;
    const unsubscribe = subscribeLocale(() => {
      notifyCount += 1;
    });

    try {
      withWindow(
        {
          localStorage: {
            getItem: (k: string) => storageMap.get(k) ?? null,
            setItem: (k: string, v: string) => { storageMap.set(k, v); },
          },
          webkit: {
            messageHandlers: {
              vernierSetLocale: { postMessage: (loc: string) => { posted.push(loc); } },
            },
          },
        },
        () => {
          setLocale("en");
          expect(getLocale()).toBe("en");
          expect(storageMap.get(LOCALE_STORAGE_KEY)).toBe("en");
          expect(docRoot.lang).toBe("en");
          expect(posted).toEqual(["en"]);
          // Inbound native locale applies without echoing back to vernierSetLocale
          applyExternalLocale("ru-RU");
          expect(getLocale()).toBe("ru");
          expect(storageMap.get(LOCALE_STORAGE_KEY)).toBe("ru");
          expect(docRoot.lang).toBe("ru");
          expect(posted).toEqual(["en"]);
          expect(notifyCount).toBeGreaterThanOrEqual(1);
        },
      );
    } finally {
      unsubscribe();
      if (prevDocument) Object.defineProperty(globalThis, "document", prevDocument);
      else Reflect.deleteProperty(globalThis, "document");
    }
  });

  it("extracts locale payloads from bridge strings, objects, and CustomEvents", () => {
    expect(extractLocaleFromBridgeEvent("en")).toBe("en");
    expect(extractLocaleFromBridgeEvent({ locale: "ru-RU" })).toBe("ru-RU");
    expect(extractLocaleFromBridgeEvent({ detail: "en-US" })).toBe("en-US");
    expect(extractLocaleFromBridgeEvent({ detail: { locale: "ru" } })).toBe("ru");
    expect(extractLocaleFromBridgeEvent({})).toBeNull();
    expect(extractLocaleFromBridgeEvent(null)).toBeNull();
  });
});

describe("LocaleMenu and localized shell components", () => {
  it("renders LocaleMenu trigger and options cleanly in English and Russian", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const triggerEn = renderToStaticMarkup(
      React.createElement(TooltipProvider, null, React.createElement(LocaleMenu)),
    );
    expect(triggerEn).toContain('data-locale-menu-trigger="true"');
    expect(triggerEn).toContain('data-active-locale="en"');
    expect(triggerEn).toContain('aria-label="Choose language"');
    expect(triggerEn).toContain(">EN<");

    const bodyEn = renderToStaticMarkup(
      React.createElement(Menu, { open: true }, React.createElement(LocaleMenuBody, { activeLocale: "en", onSelect: noop })),
    );
    expect(bodyEn).toContain("Available languages");
    expect(bodyEn).toContain('data-locale-option="en" data-selected="true"');
    expect(bodyEn).toContain('data-locale-option="ru" data-selected="false"');
    expect(bodyEn).toContain("English");
    expect(bodyEn).toContain("Русский");

    setLocale("ru", { persist: false, notifyBridge: false });
    const triggerRu = renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(LocaleMenu)));
    expect(triggerRu).toContain('data-active-locale="ru"');
    expect(triggerRu).toContain('aria-label="Выбор языка"');
    expect(triggerRu).toContain(">RU<");
  });

  it("renders shell components in English when locale is en", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const themeHtml = renderToStaticMarkup(
      React.createElement(TooltipProvider, null, React.createElement(ThemeMenu, {
        preference: "midnight", activePreset: THEME_PRESET_BY_ID.midnight,
        systemPreset: THEME_PRESET_BY_ID.graphite, onSelect: noop,
      })),
    );
    expect(themeHtml).toContain('aria-label="Choose theme"');

    const fallbackHtml = renderToStaticMarkup(
      React.createElement(LiveConnectionFallback, { onRetry: noop, onOpenDemo: noop }),
    );
    expect(fallbackHtml).toContain("Cannot connect to vrn-desk");
    expect(fallbackHtml).toContain("Retry");
    expect(fallbackHtml).toContain("Open Demo");

    const staleHtml = renderToStaticMarkup(
      React.createElement(BinaryStaleToastCard, { onDismiss: noop }),
    );
    expect(staleHtml).toContain("Update binary");
    expect(staleHtml).toContain("Dismiss notification");
  });
});

describe("R2 localized Sliding Desk surfaces (en without Cyrillic leakage + ru round-trip)", () => {
  it("renders Stream header, search, waiting section, and color/state metadata in English and Russian", () => {
    const entity = makeI18nEntity();
    setLocale("en", { persist: false, notifyBridge: false });
    const streamEn = renderToStaticMarkup(
      React.createElement(
        TooltipProvider, null,
        React.createElement(StreamHeaderBar, {
          internalPendingTotal: 2, pendingOnly: false, filterOpen: false, onFilterOpenChange: noop,
          activeFilterCount: 1, hasActiveFilters: true, originFilter: "external", onOriginFilterChange: noop,
          levels: ["L2", "L4"], risks: ["high"], discrepancyOnly: true, canClose: true,
          onScopeChange: noop, onToggleLevel: noop, onToggleRisk: noop,
          onToggleDiscrepancyOnly: noop, onResetAllFilters: noop, onCloseSheet: noop,
        }),
        React.createElement(StreamSearchBar, {
          query: "", onQueryChange: noop, hasActiveFilters: true, pendingOnly: true,
          originFilter: "external", levels: ["L2", "L4"], risks: ["high"], discrepancyOnly: true,
          onScopeChange: noop, onOriginFilterChange: noop, onLevelsChange: noop,
          onRisksChange: noop, onClearDiscrepancy: noop,
        }),
        React.createElement(StreamWaitingSection, {
          items: [entity],
          renderRow: (e) => React.createElement("div", { key: e.code }, e.code),
          onOpenEntity: noop,
        }),
      ),
    );
    expect(streamEn).toContain("Stream");
    expect(streamEn).toContain("Search threads, tasks and history");
    expect(streamEn).toContain("Waiting for decision");
    expect(streamEn).toContain("External");
    expect(streamEn).toContain("Discrepancies");
    expect(LEVEL_COLOR.L2.label).toBe("A2 · Plan & review");
    expect(LEVEL_COLOR.L4.short).toBe("Merge");
    expect(RISK_COLOR.high.short).toBe("High");
    expect(entityStateMeta(entity).label).toBe("Waiting for decision");
    expect(streamEn).not.toMatch(CYRILLIC_RE);

    setLocale("ru", { persist: false, notifyBridge: false });
    const streamRu = renderToStaticMarkup(
      React.createElement(
        TooltipProvider, null,
        React.createElement(StreamWaitingSection, {
          items: [entity], renderRow: (e) => React.createElement("div", { key: e.code }, e.code), onOpenEntity: noop,
        }),
      ),
    );
    expect(streamRu).toContain("Ждут решения");
    expect(LEVEL_COLOR.L2.short).toBe("План / приёмка");
  });

  it("renders EntitySheet warnings, provenance history, and DeskTaskFooter in English and Russian", () => {
    const planEntity = makeI18nEntity();
    const blockedMerge = makeI18nEntity({
      kind: "merge", state: "merge_ready", level: "L4",
      inboxItem: { ...planEntity.inboxItem!, kind: "merge", level: "L4" },
      liveRef: {
        taskId: "task-560",
        merge: {
          repo: "vernier", target: "main", sha: "a".repeat(40), mergeMode: "fast_forward",
          commits: ["a".repeat(40)], tasks: ["VRN-560"], canMerge: false, mergeBlocked: "Behind main",
        },
      },
    });
    const makeFooter = (e: StreamEntity) =>
      DeskTaskFooter({
        props: { isMutating: false, onRefresh: noop, onFocusSheet: noop } as unknown as SlidingDeskProps,
        state: {
          requestApprove: noop, setReturnTargetCode: noop, openComposerFor: noop,
          remarksSheetId: null, setRemarksSheetId: noop, setCloseTargetCode: noop,
          handleQuarantineAction: asyncNoop, handleOpenDiscrepancy: noop,
          setReplyTextFor: noop, handleUseInPlan: noop,
        } as unknown as SlidingDeskState,
        pane: {
          sheet: { id: "s1", kind: "entity", code: e.code }, idx: 1, isFocused: true,
          sheetEntity: e, sheetNav: {} as DeskPaneProps["sheetNav"],
        } as DeskPaneProps,
        actions: {
          sheetRemarks: [], showComposer: false, diffAlreadyOpen: false, specAlreadyOpen: false,
          hasSpecContent: true, groupProg: null, replyValue: "", replySending: false, replyError: null,
        } as unknown as DeskPaneActionProps,
      });

    setLocale("en", { persist: false, notifyBridge: false });
    const sheetEn = renderToStaticMarkup(
      React.createElement(
        "div", null,
        React.createElement(PlanMergeWarnings, {
          warnings: [{ code: "MERGE_CONFLICT", part: "R2", path: "web/src/lib/i18n/index.ts", message: "Conflict in i18n" }],
        }),
        React.createElement(EntityProvenanceFooter, { entity: planEntity }),
        makeFooter(planEntity),
        makeFooter(blockedMerge),
      ),
    );
    expect(sheetEn).toContain("A4 preflight warning");
    expect(sheetEn).toContain("History");
    expect(sheetEn).toContain("Approve plan");
    expect(sheetEn).toContain("Request changes");
    expect(sheetEn).toContain("Merge (blocked)");
    expect(sheetEn).not.toMatch(CYRILLIC_RE);

    setLocale("ru", { persist: false, notifyBridge: false });
    const sheetRu = renderToStaticMarkup(
      React.createElement("div", null, makeFooter(planEntity), makeFooter(blockedMerge)),
    );
    expect(sheetRu).toContain("Утвердить план");
    expect(sheetRu).toContain("Слить (блок)");
  });

  it("renders Coordinator dock, settings sections, action cards, and intake panel in English and Russian", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const card = {
      id: 42, session_id: 7, turn_id: 1, title: "Run targeted lint check", kind: "dispatch_action",
      risk_level: "low", status: "pending", rationale: ["Keeps the working tree clean"],
      foil: "Confirm zero warnings", created_at: "2026-04-15T14:30:00Z", updated_at: "2026-04-15T14:30:00Z",
      confidentiality: "public", dedupe_key: "lint-42", priority: 1, proposed_action: "lint",
      state_digest: "abc", summary: "", target_task: "VRN-560",
    };
    const settingsProps = {
      section: "settings" as const, onSectionChange: noop,
      status: null, runners: [], defaultProfile: "codex", enabled: false, busyAction: null,
      onSetMode: noop, onRefreshPlan: noop, onStopAll: noop,
      onSaveRunners: noop, onDryRun: async () => null, onClose: noop,
    };
    const coordEn = renderToStaticMarkup(
      React.createElement(
        TooltipProvider, null,
        React.createElement(ControlLevelSelector, {
          currentLevel: "a0", disabled: false, compact: true, onSelectLevel: noop,
        }),
        React.createElement(ChatActionCardMessage, { card, enabled: true, busyAction: null, onDecide: noop }),
        React.createElement(ChatLiveAgentsDock, {
          status: null, runners: [], defaultProfile: "codex", enabled: false, busyAction: null,
        }),
        React.createElement(SettingsModeBlock, settingsProps),
        React.createElement(SettingsRunnersSection, { ...settingsProps, section: "runners" }),
        React.createElement(SettingsJournalSection, { ...settingsProps, section: "journal" }),
        React.createElement(CoordinatorIntakePanel, { jobs: [], enabled: false, busyAction: null, onEnqueue: asyncNoop }),
      ),
    );
    expect(coordEn).toContain("Advisor");
    expect(coordEn).toContain("Accept");
    expect(coordEn).toContain("Dismiss");
    expect(coordEn).toContain("Rationale");
    expect(coordEn).toContain("What to check");
    expect(coordEn).toContain("Coordinator mode");
    expect(coordEn).toContain("Wave preview (MWIS)");
    expect(coordEn).toContain("Recent dispatches");
    expect(coordEn).toContain("Quarantined Intake");
    expect(coordEn).not.toMatch(CYRILLIC_RE);

    setLocale("ru", { persist: false, notifyBridge: false });
    const coordRu = renderToStaticMarkup(
      React.createElement(
        TooltipProvider, null,
        React.createElement(ChatActionCardMessage, { card, enabled: true, busyAction: null, onDecide: noop }),
      ),
    );
    expect(coordRu).toContain("Принять");
    expect(coordRu).toContain("Отклонить");
  });

  it("renders Knowledge tabs, Reality Graph controls, and ADR rail stack in English and Russian", () => {
    const graphHeaderProps = {
      embedded: false, nodeCount: 12, edgeCount: 18, hiddenArchiveCount: 2,
      viewMode: "horizon" as const, hasWavesData: true,
      onViewModeChange: noop, onClose: noop,
    };
    setLocale("en", { persist: false, notifyBridge: false });
    const kgEn = renderToStaticMarkup(
      React.createElement(
        TooltipProvider, null,
        React.createElement(KnowledgeCatalogTab, {
          filteredDocs: [], openDocIds: [], filter: "", isOverlay: true, onFilterChange: noop, onOpenDoc: noop,
        }),
        React.createElement(KnowledgeZonesTab, {
          zoneKind: "confirmed", zoneRecords: [], isOverlay: true, onZoneKindChange: noop, onOpenAddDialog: noop,
        }),
        React.createElement(GraphOverlayHeader, graphHeaderProps),
        React.createElement(GraphOverlayLegendFooter, { embedded: false, viewMode: "horizon" }),
        React.createElement(DeskAdrStack, {
          cards: [{
            id: "adr-1", badge: "ADR", title: "ADR-001", subtitle: "i18n engine",
            group: "architecture", tone: "l2", nodeKind: "adr", onOpen: noop,
          }],
          expanded: false, onToggleExpanded: noop, onHoverLinkSheet: noop,
        }),
      ),
    );
    expect(kgEn).toContain("Filter OpenSpec, ADR, C4");
    expect(kgEn).toContain("Reality Graph");
    expect(kgEn).toContain("Horizon");
    expect(kgEn).toContain("Waves");
    expect(kgEn).toContain("Layers");
    expect(kgEn).toContain("HTTP");
    expect(kgEn).not.toContain('aria-label="Graph lens"');
    expect(kgEn).toContain("ADR-001");
    expect(kgEn).not.toMatch(CYRILLIC_RE);

    setLocale("ru", { persist: false, notifyBridge: false });
    const kgRu = renderToStaticMarkup(
      React.createElement(TooltipProvider, null, React.createElement(GraphOverlayHeader, graphHeaderProps)),
    );
    expect(kgRu).toContain("Граф реальности");
    expect(kgRu).toContain("Горизонт");
    expect(kgRu).toContain("Волны");
    expect(kgRu).toContain("Слои");
    expect(kgRu).not.toContain('aria-label="Перспектива графа"');
  });
});

describe("remote auth and live connection components in en without Cyrillic leakage", () => {
  it("renders AuthLoginScreen, UserAccountBadge, LiveConnectionBanner, and LiveConnectionFallback in English with zero Cyrillic", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const caps = normalizeCapabilities({
      mode: "remote", auth_required: true, token_login_enabled: true, auth_providers: ["github", "gitlab"],
    });
    const user = {
      authenticated: true, actor_id: "usr:1", display_name: "Alice Johnson",
      login: "ajohnson", git_email: "alice@example.com", provider: "github", role: "maintainer",
    };
    const loginHtml = renderToStaticMarkup(
      React.createElement(AuthLoginScreen, {
        capabilities: caps, detail: { status: 401, detail: "session expired", at: 1 },
        onAuthenticated: noop, onOpenDemo: noop,
      }),
    );
    expect(loginHtml).toContain("Sign in to Vernier");
    expect(loginHtml).toContain("Sign in with GitHub");
    expect(loginHtml).not.toMatch(CYRILLIC_RE);

    const badgeHtml = renderToStaticMarkup(
      React.createElement(
        "div", null,
        React.createElement(UserAccountBadge, { user, isRemote: true }),
        React.createElement(Menu, { open: true }, React.createElement(UserAccountBadgeMenuBody, { user, onLogout: noop })),
      ),
    );
    expect(badgeHtml).toContain("User profile Alice Johnson");
    expect(badgeHtml).toContain("Sign out");
    expect(badgeHtml).not.toMatch(CYRILLIC_RE);

    const degraded = deriveLiveConnectionState({ dataMode: "live", sseConnected: false, liveReady: true, liveError: false });
    const errored = deriveLiveConnectionState({ dataMode: "live", sseConnected: false, liveReady: false, liveError: true });
    const bannersHtml = renderToStaticMarkup(
      React.createElement(
        "div", null,
        React.createElement(LiveConnectionBanner, { state: degraded, onRefresh: noop }),
        React.createElement(LiveConnectionBanner, { state: errored, onRefresh: noop }),
        React.createElement(LiveConnectionFallback, { isRemote: true, onRetry: noop, onOpenDemo: noop }),
      ),
    );
    expect(bannersHtml).toContain("SSE disconnected");
    expect(bannersHtml).toContain("Disconnected from vrn-desk");
    expect(bannersHtml).toContain("Refresh");
    expect(bannersHtml).toContain("Sign in again");
    expect(bannersHtml).toContain("Change server");
    expect(bannersHtml).not.toMatch(CYRILLIC_RE);

    const germanState = deriveLiveConnectionState({
      dataMode: "live", sseConnected: false, liveReady: true, liveError: false, locale: "de",
    });
    expect(germanState.label).toBe("SSE getrennt");
    expect(germanState.label).not.toMatch(CYRILLIC_RE);
  });
});

describe('no hardcoded locale === "ru" branches in web/src', () => {
  const srcDir = fileURLToPath(new URL("../src", import.meta.url));
  const scanSrc = (re: RegExp, allow = new Set<string>()) => {
    const offenders: string[] = [];
    for (const rel of readdirSync(srcDir, { recursive: true })) {
      const p = String(rel).replaceAll("\\", "/");
      if (!/\.tsx?$/.test(p) || /\.test\.tsx?$/.test(p) || allow.has(p)) continue;
      if (re.test(readFileSync(join(srcDir, p), "utf8"))) offenders.push(p);
    }
    return offenders;
  };
  it("forbids locale === / !== 'ru' checks in production TypeScript files", () => {
    expect(scanSrc(/\blocale\s*[!=]==?\s*["']ru["']/)).toEqual([]);
  });
  it("forbids hardcoded locale literal comparisons for any locale in production TypeScript files outside selector allowlist", () => {
    const allowlist = new Set(["lib/i18n/index.ts", "app/locale-menu.tsx", "features/onboarding/onboarding-preferences-section.tsx"]);
    const forbidden = /\blocale\s*[!=]==?\s*["'](?!string|number|boolean|undefined|object|function|symbol|bigint)[a-zA-Z]{2,}(?:-[a-zA-Z0-9]+)*["']/;
    expect(scanSrc(forbidden, allowlist)).toEqual([]);
  });
});

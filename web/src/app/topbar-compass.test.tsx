import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { Menu } from "@/components/ui/menu";
import { TooltipProvider } from "@/components/ui/tooltip";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { getLocale, setLocale } from "@/lib/i18n";
import {
  DeskCommands,
  DeskUtilitiesMenuBody,
  type UtilitiesMenuPanel,
} from "./desk-commands";
import { resolveTheme } from "./theme";
import {
  formatProjectConnectionLabel,
  WorkspaceRail,
} from "./workspace-rail";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function renderDeskCommands(
  overrides: Partial<React.ComponentProps<typeof DeskCommands>> = {},
) {
  const qc = new QueryClient();
  return renderToStaticMarkup(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <DeskCommands
          activeOverlay={null}
          closeOverlay={() => {}}
          toggleOverlay={() => {}}
          openOverlay={() => {}}
          activeRunsCount={0}
          dark={false}
          notifyEnabled={false}
          toggleNotifications={async () => {}}
          setShortcutsOpen={() => {}}
          {...overrides}
        />
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

function renderWorkspaceRail(
  overrides: Partial<React.ComponentProps<typeof WorkspaceRail>> = {},
) {
  const qc = new QueryClient();
  const project = { id: "vernier", name: "vernier", branch: "main" };
  const sheets = [
    { id: "stream:root", kind: "stream" as const },
    { id: "entity:VRN-1231", kind: "entity" as const, code: "VRN-1231" },
  ];
  return renderToStaticMarkup(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <WorkspaceRail
          availableProjects={[project]}
          project={project}
          setProject={() => {}}
          displayProject="vernier"
          activeBranch="main"
          baseBranch="main"
          checkoutBranch="main"
          checkoutDirty={false}
          statusDotClass="bg-success-fg"
          dataMode="live"
          liveReady={true}
          setDataMode={() => {}}
          kitOpen={false}
          setKitOpen={() => {}}
          rev={12028}
          pendingCount={2}
          setLinkedSheetId={() => {}}
          activeOverlay={null}
          setActiveOverlay={() => {}}
          navigation={{
            sheets,
            sheetsRef: { current: sheets },
            focusedSheetId: "entity:VRN-1231",
            evictedMidSheets: [],
            openStreamSheet: () => {},
            focusAndUnfold: () => {},
            closeSheet: () => {},
            reorderSheet: () => {},
            restoreEvictedSheet: () => {},
            keepOnlyFocused: () => {},
          }}
          {...overrides}
        />
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

function renderUtilitiesBody(panel: UtilitiesMenuPanel = "main") {
  const preset = resolveTheme("alabaster", false);
  return renderToStaticMarkup(
    <TooltipProvider>
      <Menu open={true}>
        <DeskUtilitiesMenuBody
          panel={panel}
          setPanel={() => {}}
          onSelectDesk={() => {}}
          toggleOverlay={() => {}}
          activeRunsCount={0}
          themePreference="alabaster"
          activeThemePreset={preset}
          systemThemePreset={preset}
          activeThemeLabel="Алебастр"
          onSelectTheme={() => {}}
          notifyEnabled={false}
          toggleNotifications={async () => {}}
          setShortcutsOpen={() => {}}
        />
      </Menu>
    </TooltipProvider>,
  );
}

describe("TopBar 3-level compass & utilities collapse (VRN-1231 R1)", () => {
  it("renders 3-level compass with Пульс, Стол, Территория (Знания + Граф) and Chat triggers", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const html = renderDeskCommands({ activeOverlay: null, activeRunsCount: 2 });

    expect(html).toContain('data-topbar-compass="true"');
    expect(html).toContain('data-topbar-compass-territory="true"');
    expect(html).toContain('data-desk-today-trigger="true"');
    expect(html).toContain('data-desk-today-active="false"');
    expect(html).toContain('data-desk-desk-trigger="true"');
    expect(html).toContain('data-desk-desk-active="true"');
    expect(html).toContain('data-desk-knowledge-trigger="true"');
    expect(html).toContain('data-desk-knowledge-active="false"');
    expect(html).toContain('data-desk-graph-trigger="true"');
    expect(html).toContain('data-desk-graph-active="false"');
    expect(html).toContain('data-desk-chat-trigger="true"');
    expect(html).toContain('data-desk-chat-active="false"');
    expect(html).toContain('data-desk-chat-live-runs="2"');
    expect(html).toContain("Пульс");
    expect(html).toContain("Стол");
    expect(html).toContain("Знания");
    expect(html).toContain("Граф");
    expect(html).toContain("Чат");

    setLocale("en", { persist: false, notifyBridge: false });
    const enHtml = renderDeskCommands({ activeOverlay: null });
    expect(enHtml).toContain("Pulse");
    expect(enHtml).toContain("Desk");
    expect(enHtml).toContain("Knowledge");
    expect(enHtml).toContain("Graph");
    expect(enHtml).toContain("Chat");
  });

  it("highlights the matching zoom level in the compass for every overlay mode", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const cases: Array<{
      overlay: DeskOverlayMode;
      activeAttr: string;
      territoryActive: "true" | "false";
    }> = [
      { overlay: null, activeAttr: 'data-desk-desk-active="true"', territoryActive: "false" },
      { overlay: { kind: "today" }, activeAttr: 'data-desk-today-active="true"', territoryActive: "false" },
      { overlay: { kind: "knowledge", tab: "catalog" }, activeAttr: 'data-desk-knowledge-active="true"', territoryActive: "true" },
      { overlay: { kind: "graph" }, activeAttr: 'data-desk-graph-active="true"', territoryActive: "true" },
      { overlay: { kind: "chat" }, activeAttr: 'data-desk-chat-active="true"', territoryActive: "false" },
    ];

    for (const c of cases) {
      const html = renderDeskCommands({ activeOverlay: c.overlay });
      expect(html).toContain(c.activeAttr);
      expect(html).toContain(`data-territory-active="${c.territoryActive}"`);
      if (c.overlay !== null) {
        expect(html).toContain('data-desk-desk-active="false"');
      }
    }
  });

  it("collapses right-side utilities into a single compact menu trigger", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const topbarHtml = renderDeskCommands();

    expect(topbarHtml).toContain('data-desk-utilities-trigger="true"');
    expect(topbarHtml).toContain('data-control-level-switcher="true"');
    // Standalone right-side utility wall buttons are no longer rendered on the primary bar.
    expect(topbarHtml).not.toContain('data-locale-menu-trigger="true"');
    expect(topbarHtml).not.toContain('data-theme-menu-trigger="true"');
    expect(topbarHtml).not.toContain('data-desk-global-settings-trigger="true"');

    // Inside the menu body, all utilities are cleanly grouped.
    const mainMenuHtml = renderUtilitiesBody("main");
    expect(mainMenuHtml).toContain('data-desk-utilities-menu="true"');
    expect(mainMenuHtml).toContain('data-desk-global-settings-trigger="true"');
    expect(mainMenuHtml).toContain('data-desk-utility-locale="true"');
    expect(mainMenuHtml).toContain('data-desk-utility-theme="true"');
    expect(mainMenuHtml).toContain('data-desk-utility-notifications="true"');
    expect(mainMenuHtml).toContain('data-desk-utility-shortcuts="true"');
    expect(mainMenuHtml).toContain('data-desk-utility-onboarding="true"');
    expect(mainMenuHtml).toContain("?");

    const localeMenuHtml = renderUtilitiesBody("locale");
    expect(localeMenuHtml).toContain('data-locale-option="ru"');
    expect(localeMenuHtml).toContain('data-locale-option="en"');

    const themeMenuHtml = renderUtilitiesBody("theme");
    expect(themeMenuHtml).toContain('data-theme-option="system"');
    expect(themeMenuHtml).toContain('data-theme-option="alabaster"');
  });

  it("omits raw r{rev} from WorkspaceRail primary layer and displays Подключено / Connected", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    expect(formatProjectConnectionLabel("live", "ru")).toBe("Подключено");
    expect(formatProjectConnectionLabel("live", "en")).toBe("Connected");

    const singleRuHtml = renderWorkspaceRail({ rev: 12028 });
    expect(singleRuHtml).not.toContain("r12028");
    expect(singleRuHtml).toContain('data-connection-status="Подключено"');
    expect(singleRuHtml).toContain('aria-label="vernier · Подключено"');

    const multiRuHtml = renderWorkspaceRail({
      rev: 12028,
      availableProjects: [
        { id: "vernier", name: "vernier", branch: "main" },
        { id: "core", name: "core", branch: "dev" },
      ],
    });
    expect(multiRuHtml).not.toContain("r12028");
    expect(multiRuHtml).toContain('data-project-switcher-trigger="true"');
    expect(multiRuHtml).toContain('data-connection-status="Подключено"');

    setLocale("en", { persist: false, notifyBridge: false });
    const singleEnHtml = renderWorkspaceRail({ rev: 12028 });
    expect(singleEnHtml).not.toContain("r12028");
    expect(singleEnHtml).toContain('data-connection-status="Connected"');
  });

  it("quiets WorkspaceSheetTabs when an overlay is active and highlights them on Стол", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const onDeskHtml = renderWorkspaceRail({ activeOverlay: null });
    expect(onDeskHtml).toContain('data-sheets-muted="false"');
    expect(onDeskHtml).toContain('data-active-tab="true"');

    const onOverlayHtml = renderWorkspaceRail({ activeOverlay: { kind: "graph" } });
    expect(onOverlayHtml).toContain('data-sheets-muted="true"');
    expect(onOverlayHtml).not.toContain('data-active-tab="true"');
  });

  it("renders compass, utilities menu, and WorkspaceRail connection status in Tier-2 locales", () => {
    const cases = [
      {
        locale: "de" as const,
        compassAria: "Ebenennavigation",
        pulse: "Puls",
        desk: "Arbeitstisch",
        deskAria: "Arbeitstisch (H)",
        territory: "Territorium",
        workspaceGroup: "Oberfläche",
        helpGroup: "Hilfe",
        language: "Sprache",
        theme: "Design",
        back: "Zurück",
        connected: "Verbunden",
      },
      {
        locale: "ja" as const,
        compassAria: "ズームレベルナビゲーション",
        pulse: "パルス",
        desk: "デスク",
        deskAria: "デスク (H)",
        territory: "テリトリー",
        workspaceGroup: "ワークスペース",
        helpGroup: "ヘルプ",
        language: "言語",
        theme: "テーマ",
        back: "戻る",
        connected: "接続済み",
      },
    ];

    for (const c of cases) {
      setLocale(c.locale, { persist: false, notifyBridge: false });

      const topbarHtml = renderDeskCommands({ activeOverlay: null });
      expect(topbarHtml).toContain(`aria-label="${c.compassAria}"`);
      expect(topbarHtml).toContain(c.pulse);
      expect(topbarHtml).toContain(`aria-label="${c.deskAria}"`);
      expect(topbarHtml).toContain(c.desk);
      expect(topbarHtml).toContain(`aria-label="${c.territory}"`);

      const mainMenuHtml = renderUtilitiesBody("main");
      expect(mainMenuHtml).toContain(c.workspaceGroup);
      expect(mainMenuHtml).toContain(c.helpGroup);
      expect(mainMenuHtml).toContain(c.language);
      expect(mainMenuHtml).toContain(c.theme);

      const subMenuHtml = renderUtilitiesBody("locale");
      expect(subMenuHtml).toContain(c.back);

      expect(formatProjectConnectionLabel("live", c.locale)).toBe(c.connected);
      const railHtml = renderWorkspaceRail({ rev: 12028 });
      expect(railHtml).toContain(`data-connection-status="${c.connected}"`);
      expect(railHtml).toContain(`aria-label="vernier · ${c.connected}"`);
    }
  });
});

import * as React from "react";
import {
  Bell, BellOff, BookOpen, CalendarClock, ChevronLeft, ChevronRight,
  Compass, Globe, Keyboard, Layers, MessageSquare, Network, Palette,
  Settings, SlidersHorizontal,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import {
  Menu, MenuContent, MenuGroup, MenuGroupLabel, MenuItem, MenuSeparator, MenuTrigger,
} from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { ControlLevelSwitcher } from "@/features/coordinator/control-level-switcher";
import {
  getCoordinatorLiveMode,
  requestOpenCoordinatorSettings,
  subscribeCoordinatorLiveMode,
} from "@/features/coordinator/coordinator-events";
import { getTotalActiveRuns } from "@/features/coordinator/types";
import { useCoordinatorUIStore } from "@/features/coordinator/ui-store";
import { useChiefCoordinatorBadge } from "@/features/coordinator/use-chief-coordinator";
import { useCoordinator } from "@/features/coordinator/use-coordinator";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { openOnboardingModal } from "@/features/onboarding/onboarding-store";
import { cn } from "@/lib/cn";
import {
  getLocale, getLocaleMetadata, plural, type Locale, type MessageKey,
  type PluralForms, SUPPORTED_LOCALES, t as translate, useLocale, useT,
} from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { LocaleMenuBody } from "./locale-menu";
import { resolveTheme, type ThemePreference, type ThemePreset } from "./theme";
import { ThemeMenuBody } from "./theme-menu";
import { UserAccountBadge } from "./user-account-badge";
import type { WorkspaceMaturityState } from "./workspace-maturity";

export interface DeskCommandsProps {
  activeOverlay: DeskOverlayMode;
  closeOverlay?: () => void;
  toggleOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
  openOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
  activeRunsCount: number;
  dark: boolean;
  setDark?: React.Dispatch<React.SetStateAction<boolean>>;
  themePreference?: ThemePreference;
  activeThemePreset?: ThemePreset;
  systemThemePreset?: ThemePreset;
  setThemePreference?: (next: ThemePreference) => void;
  toggleTheme?: () => void;
  notifyEnabled: boolean;
  toggleNotifications: () => Promise<void>;
  setNewTaskOpen?: (open: boolean) => void;
  setShortcutsOpen: (open: boolean) => void;
  workspaceMaturity?: WorkspaceMaturityState;
}

export function getNextSupportedLocale(current: Locale): Locale {
  const idx = SUPPORTED_LOCALES.findIndex((item) => item.code === current);
  return SUPPORTED_LOCALES[idx >= 0 ? (idx + 1) % SUPPORTED_LOCALES.length : 0].code;
}

const ACTIVE_AGENT_RUNS_PLURAL_FORMS: Partial<Record<Locale, PluralForms>> = {
  en: { one: "{count} active agent run", other: "{count} active agent runs" },
  de: { one: "{count} aktiver Agentenlauf", other: "{count} aktive Agentenläufe" },
  es: { one: "{count} ejecución activa de agente", other: "{count} ejecuciones activas de agentes" },
  fr: { one: "{count} exécution d'agent active", other: "{count} exécutions d'agents actives" },
  "pt-BR": { one: "{count} execução ativa de agente", other: "{count} execuções ativas de agentes" },
};

export function formatActiveAgentRunsTooltip(
  count: number,
  locale: Locale = getLocale(),
): string {
  const forms = ACTIVE_AGENT_RUNS_PLURAL_FORMS[locale];
  return forms ? plural(count, forms, locale) : translate("nav.chatActiveRunsTooltip", { count }, locale);
}

function getCompassCopy(locale: Locale) {
  if (locale === "ru") {
    return {
      compassAria: "Компас навигации",
      pulse: "Пульс",
      desk: "Стол",
      deskAria: "Стол (H)",
      deskTooltip: "Стол — активные листы (H)",
      territory: "Территория",
      utilitiesTooltip: "Настройки и утилиты",
      utilitiesBack: "Назад",
      utilitiesWorkspaceGroup: "Интерфейс",
      utilitiesHelpGroup: "Справка",
      languageLabel: "Язык",
      themeLabel: "Тема",
    };
  }
  return {
    compassAria: "Zoom level navigation",
    pulse: "Pulse",
    desk: "Desk",
    deskAria: "Desk (H)",
    deskTooltip: "Desk — active sheets (H)",
    territory: "Territory",
    utilitiesTooltip: "Settings & utilities",
    utilitiesBack: "Back",
    utilitiesWorkspaceGroup: "Workspace",
    utilitiesHelpGroup: "Help",
    languageLabel: "Language",
    themeLabel: "Theme",
  };
}

function compassSegmentClass(active: boolean) {
  return cn(
    "inline-flex h-6 items-center gap-1 rounded-[8px] px-2 text-[11.5px] font-medium whitespace-nowrap",
    "transition-[background-color,color,box-shadow] duration-150 cursor-pointer outline-none",
    "focus-visible:ring-2 focus-visible:ring-[var(--ring)] active:scale-[0.98]",
    active
      ? "bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/8%)] dark:bg-surface-hover dark:shadow-[0_1px_3px_oklch(0_0_0/35%)]"
      : "text-muted-foreground hover:text-foreground",
  );
}

function TopbarCompass({
  activeOverlay,
  onSelectDesk,
  toggleOverlay,
  hideSecondaryLevels = false,
}: {
  activeOverlay: DeskOverlayMode;
  onSelectDesk: () => void;
  toggleOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
  hideSecondaryLevels?: boolean;
}) {
  const t = useT();
  const [locale] = useLocale();
  const copy = getCompassCopy(locale);
  const isTodayActive = activeOverlay?.kind === "today";
  const isDeskActive = activeOverlay === null;
  const isKnowledgeActive = activeOverlay?.kind === "knowledge";
  const isGraphActive = activeOverlay?.kind === "graph";
  const isTerritoryActive = isKnowledgeActive || isGraphActive;

  return (
    <nav
      data-topbar-compass="true"
      aria-label={copy.compassAria}
      className="hidden md:inline-flex h-7 items-center gap-0.5 rounded-xl bg-surface-subtle/70 p-0.5 select-none"
    >
      {!hideSecondaryLevels && (
        <Tooltip content={t("nav.todayTooltip")}>
          <button
            type="button"
            aria-label={t("nav.today")}
            aria-pressed={isTodayActive}
            data-desk-today-trigger="true"
            data-desk-today-active={isTodayActive ? "true" : "false"}
            onClick={() => toggleOverlay({ kind: "today" })}
            className={compassSegmentClass(isTodayActive)}
          >
            <CalendarClock className="size-3.5 text-l4-fg shrink-0" />
            <span className="hidden xl:inline">{copy.pulse}</span>
            <Kbd className="hidden 2xl:inline-flex ml-0.5">S</Kbd>
          </button>
        </Tooltip>
      )}

      <Tooltip content={copy.deskTooltip}>
        <button
          type="button"
          aria-label={copy.deskAria}
          aria-pressed={isDeskActive}
          data-desk-desk-trigger="true"
          data-desk-desk-active={isDeskActive ? "true" : "false"}
          onClick={onSelectDesk}
          className={compassSegmentClass(isDeskActive)}
        >
          <Layers className="size-3.5 shrink-0" />
          <span className="hidden xl:inline">{copy.desk}</span>
          <Kbd className="hidden 2xl:inline-flex ml-0.5">H</Kbd>
        </button>
      </Tooltip>

      {!hideSecondaryLevels && (
        <div
          role="group"
          aria-label={copy.territory}
          data-topbar-compass-territory="true"
          data-territory-active={isTerritoryActive ? "true" : "false"}
          className={cn(
            "inline-flex items-center rounded-[8px] transition-colors",
            isTerritoryActive && "bg-surface/45 dark:bg-surface-hover/40",
          )}
        >
          <Tooltip content={t("nav.knowledgeTooltip")}>
            <button
              type="button"
              aria-label={t("nav.knowledgeBase")}
              aria-pressed={isKnowledgeActive}
              data-desk-knowledge-trigger="true"
              data-desk-knowledge-active={isKnowledgeActive ? "true" : "false"}
              onClick={() => toggleOverlay({ kind: "knowledge", tab: "catalog" })}
              className={compassSegmentClass(isKnowledgeActive)}
            >
              <BookOpen className="size-3.5 text-l1-fg shrink-0" />
              <span className="hidden xl:inline">{t("nav.knowledge")}</span>
              <Kbd className="hidden 2xl:inline-flex ml-0.5">B</Kbd>
            </button>
          </Tooltip>

          {!isKnowledgeActive && !isGraphActive && (
            <span aria-hidden="true" className="h-3 w-px bg-border-subtle/75 shrink-0" />
          )}

          <Tooltip content={t("nav.graphTooltip")}>
            <button
              type="button"
              aria-label={t("nav.graphTitle")}
              aria-pressed={isGraphActive}
              data-desk-graph-trigger="true"
              data-desk-graph-active={isGraphActive ? "true" : "false"}
              onClick={() => toggleOverlay({ kind: "graph" })}
              className={compassSegmentClass(isGraphActive)}
            >
              <Network className="size-3.5 text-l2-fg shrink-0" />
              <span className="hidden xl:inline">{t("nav.graph")}</span>
              <Kbd className="hidden 2xl:inline-flex ml-0.5">G</Kbd>
            </button>
          </Tooltip>
        </div>
      )}
    </nav>
  );
}

function ChatOverlayButton({
  active, activeRunsCount, stalledCount, hasError, isBreakerPaused, unreadCount, onClick,
}: {
  active: boolean;
  activeRunsCount: number;
  stalledCount: number;
  hasError: boolean;
  isBreakerPaused: boolean;
  unreadCount: number;
  onClick: () => void;
}) {
  const t = useT();
  const [locale] = useLocale();
  const tooltipText = activeRunsCount > 0
    ? `${t("nav.chatAgentTooltip")} · ${formatActiveAgentRunsTooltip(activeRunsCount, locale)}`
    : t("nav.chatAgentTooltip");
  const liveVariant = hasError ? "danger" : stalledCount > 0 || isBreakerPaused ? "warning" : "success";
  const dotClass = hasError ? "bg-danger-fg" : stalledCount > 0 || isBreakerPaused ? "bg-warning-fg" : "bg-success-fg";

  return (
    <Tooltip content={tooltipText}>
      <Button
        variant={active ? "secondary" : "ghost"}
        size="xs"
        aria-label={t("nav.chatAgent")}
        aria-pressed={active}
        data-desk-chat-trigger="true"
        data-desk-chat-active={active ? "true" : "false"}
        onClick={onClick}
        className="hidden md:inline-flex active:scale-[0.97]"
      >
        <MessageSquare className="size-3.5" />
        <span className="hidden xl:inline">{t("nav.chat")}</span>
        {activeRunsCount > 0 && (
          <Badge variant={liveVariant} mono data-desk-chat-live-runs={activeRunsCount} className="h-4 gap-1 px-1.5 py-0 text-[10px] leading-none">
            <span aria-hidden="true" className={`size-1.5 rounded-full ${dotClass} ${!hasError && !isBreakerPaused ? "animate-pulse" : ""}`} />
            {activeRunsCount}
          </Badge>
        )}
        {unreadCount > 0 && (
          <Badge variant="info" mono data-desk-chat-unread={unreadCount} className="h-4 px-1 py-0 text-[10px] leading-none">
            {unreadCount}
          </Badge>
        )}
        <Kbd className="hidden 2xl:inline-flex ml-0.5">M</Kbd>
      </Button>
    </Tooltip>
  );
}

export type UtilitiesMenuPanel = "main" | "locale" | "theme";

export interface DeskUtilitiesMenuBodyProps {
  panel: UtilitiesMenuPanel;
  setPanel: (panel: UtilitiesMenuPanel) => void;
  onSelectDesk: () => void;
  toggleOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
  activeRunsCount: number;
  themePreference: ThemePreference;
  activeThemePreset: ThemePreset;
  systemThemePreset: ThemePreset;
  activeThemeLabel: string;
  onSelectTheme: (pref: ThemePreference) => void;
  notifyEnabled: boolean;
  toggleNotifications: () => Promise<void>;
  setShortcutsOpen: (open: boolean) => void;
}

function DeskUtilitiesSubPanel({
  panel,
  setPanel,
  backLabel,
  themePreference,
  activeThemePreset,
  systemThemePreset,
  onSelectTheme,
}: Pick<
  DeskUtilitiesMenuBodyProps,
  "setPanel" | "themePreference" | "activeThemePreset" | "systemThemePreset" | "onSelectTheme"
> & {
  panel: "locale" | "theme";
  backLabel: string;
}) {
  const [locale, setLocale] = useLocale();
  return (
    <>
      <MenuItem closeOnClick={false} onClick={() => setPanel("main")}>
        <ChevronLeft />
        <span>{backLabel}</span>
      </MenuItem>
      <MenuSeparator />
      {panel === "locale" ? (
        <LocaleMenuBody
          activeLocale={locale}
          onSelect={(next) => {
            setLocale(next);
            setPanel("main");
          }}
        />
      ) : (
        <ScrollFade fadeSize={16} className="max-h-[min(65vh,420px)] overflow-y-auto overscroll-contain">
          <ThemeMenuBody
            preference={themePreference}
            activePreset={activeThemePreset}
            systemPreset={systemThemePreset}
            onSelect={(pref) => {
              onSelectTheme(pref);
              setPanel("main");
            }}
          />
        </ScrollFade>
      )}
    </>
  );
}

function DeskUtilitiesMobileNav({
  pulseLabel,
  deskLabel,
  onSelectDesk,
  toggleOverlay,
  activeRunsCount,
}: {
  pulseLabel: string;
  deskLabel: string;
  onSelectDesk: () => void;
  toggleOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
  activeRunsCount: number;
}) {
  const t = useT();
  return (
    <div className="md:hidden">
      <MenuItem onClick={() => toggleOverlay({ kind: "today" })}><CalendarClock className="text-l4-fg" /><span className="flex-1">{pulseLabel}</span><Kbd>S</Kbd></MenuItem>
      <MenuItem onClick={onSelectDesk}><Layers /><span className="flex-1">{deskLabel}</span><Kbd>H</Kbd></MenuItem>
      <MenuItem onClick={() => toggleOverlay({ kind: "knowledge", tab: "catalog" })}><BookOpen className="text-l1-fg" /><span className="flex-1">{t("nav.knowledge")}</span><Kbd>B</Kbd></MenuItem>
      <MenuItem onClick={() => toggleOverlay({ kind: "graph" })}><Network className="text-l2-fg" /><span className="flex-1">{t("nav.graph")}</span><Kbd>G</Kbd></MenuItem>
      <MenuItem onClick={() => toggleOverlay({ kind: "chat" })}>
        <MessageSquare />
        <span className="flex-1">{t("nav.chatAgent")}</span>
        {activeRunsCount > 0 && <span className="size-1.5 rounded-full bg-success-fg" />}
        <Kbd>M</Kbd>
      </MenuItem>
      <MenuSeparator />
    </div>
  );
}

export function DeskUtilitiesMenuBody({
  panel, setPanel, onSelectDesk, toggleOverlay, activeRunsCount,
  themePreference, activeThemePreset, systemThemePreset, activeThemeLabel,
  onSelectTheme, notifyEnabled, toggleNotifications, setShortcutsOpen,
}: DeskUtilitiesMenuBodyProps) {
  const t = useT();
  const [locale] = useLocale();
  const localeMeta = getLocaleMetadata(locale);
  const copy = getCompassCopy(locale);

  if (panel === "locale" || panel === "theme") {
    return (
      <DeskUtilitiesSubPanel
        panel={panel}
        setPanel={setPanel}
        backLabel={copy.utilitiesBack}
        themePreference={themePreference}
        activeThemePreset={activeThemePreset}
        systemThemePreset={systemThemePreset}
        onSelectTheme={onSelectTheme}
      />
    );
  }

  return (
    <div data-desk-utilities-menu="true">
      <DeskUtilitiesMobileNav
        pulseLabel={copy.pulse}
        deskLabel={copy.desk}
        onSelectDesk={onSelectDesk}
        toggleOverlay={toggleOverlay}
        activeRunsCount={activeRunsCount}
      />

      <MenuGroup>
        <MenuGroupLabel>{copy.utilitiesWorkspaceGroup}</MenuGroupLabel>
        <MenuItem data-desk-global-settings-trigger="true" aria-label={t("coordinator.chatSettingsOpenAria")} onClick={() => requestOpenCoordinatorSettings()}>
          <Settings />
          <span className="flex-1">{t("coordinator.chatSettingsOpen")}</span>
          <Kbd>⌘,</Kbd>
        </MenuItem>
        <MenuItem closeOnClick={false} data-desk-utility-locale="true" aria-label={t("locale.menuAriaLabel")} onClick={() => setPanel("locale")}>
          <Globe />
          <span className="flex-1">{copy.languageLabel}</span>
          <span className="font-mono text-[10.5px] text-muted-foreground">{localeMeta.shortLabel}</span>
          <ChevronRight className="size-3 text-muted-foreground" />
        </MenuItem>
        <MenuItem closeOnClick={false} data-desk-utility-theme="true" aria-label={t("theme.menuAriaLabel")} onClick={() => setPanel("theme")}>
          <Palette />
          <span className="flex-1">{copy.themeLabel}</span>
          <span className="max-w-[92px] truncate text-[11px] text-muted-foreground">{activeThemeLabel}</span>
          <ChevronRight className="size-3 text-muted-foreground" />
        </MenuItem>
        <MenuItem
          data-desk-utility-notifications="true"
          aria-label={notifyEnabled ? t("header.disableNotifications") : t("header.enableNotifications")}
          onClick={toggleNotifications}
        >
          {notifyEnabled ? <Bell /> : <BellOff />}
          <span className="flex-1">{notifyEnabled ? t("header.disableNotifications") : t("header.notifications")}</span>
        </MenuItem>
      </MenuGroup>

      <MenuSeparator />

      <MenuGroup>
        <MenuGroupLabel>{copy.utilitiesHelpGroup}</MenuGroupLabel>
        <MenuItem data-desk-utility-shortcuts="true" aria-label={t("header.shortcuts")} onClick={() => setShortcutsOpen(true)}>
          <Keyboard />
          <span className="flex-1">{t("header.shortcuts")}</span>
          <Kbd>?</Kbd>
        </MenuItem>
        <MenuItem data-desk-utility-onboarding="true" aria-label={t("onboarding.openButtonAria")} onClick={() => openOnboardingModal()}>
          <Compass />
          <span className="flex-1">{t("onboarding.openButtonTooltip")}</span>
        </MenuItem>
      </MenuGroup>
    </div>
  );
}

function DeskUtilitiesMenu(
  props: Omit<DeskUtilitiesMenuBodyProps, "panel" | "setPanel"> & { settingsOpen: boolean },
) {
  const { settingsOpen, activeRunsCount, ...bodyProps } = props;
  const t = useT();
  const [locale] = useLocale();
  const copy = getCompassCopy(locale);
  const [menuOpen, setMenuOpen] = React.useState(false);
  const [panel, setPanel] = React.useState<UtilitiesMenuPanel>("main");
  const triggerRef = React.useRef<HTMLButtonElement | null>(null);

  const handleOpenChange = (next: boolean) => {
    setMenuOpen(next);
    if (!next) {
      setPanel("main");
      requestAnimationFrame(() => triggerRef.current?.blur());
    }
  };

  return (
    <Menu open={menuOpen} onOpenChange={handleOpenChange}>
      <Tooltip content={copy.utilitiesTooltip} disabled={menuOpen}>
        <MenuTrigger
          render={
            <Button
              ref={triggerRef}
              variant={settingsOpen || menuOpen ? "secondary" : "ghost"}
              size="icon-sm"
              aria-label={t("header.moreActions")}
              data-desk-utilities-trigger="true"
              data-onboarding-trigger="true"
              className="relative active:scale-[0.95]"
            >
              <SlidersHorizontal className="size-3.5" />
              {activeRunsCount > 0 && (
                <span className="absolute right-1 top-1 size-1.5 rounded-full bg-info-fg animate-pulse md:hidden" />
              )}
            </Button>
          }
        />
      </Tooltip>
      <MenuContent align="end" className="w-[248px]">
        <DeskUtilitiesMenuBody {...bodyProps} activeRunsCount={activeRunsCount} panel={panel} setPanel={setPanel} />
      </MenuContent>
    </Menu>
  );
}

export function DeskCommands({
  activeOverlay, closeOverlay, toggleOverlay, openOverlay, activeRunsCount,
  dark, setDark, themePreference, activeThemePreset, systemThemePreset,
  setThemePreference, notifyEnabled, toggleNotifications, setShortcutsOpen,
  workspaceMaturity,
}: DeskCommandsProps) {
  const t = useT();
  const isChatActive = activeOverlay?.kind === "chat" || activeOverlay?.kind === "coordinator";
  const chiefUnreadCount = useCoordinatorUIStore((s) => s.chiefUnreadCount);
  const globalSettingsOpen = useCoordinatorUIStore((s) => s.settingsOpen);
  const liveFromStore = React.useSyncExternalStore(
    subscribeCoordinatorLiveMode,
    getCoordinatorLiveMode,
    () => true,
  );
  const coord = useCoordinator(liveFromStore, { loadRunners: false });
  const chief = useChiefCoordinatorBadge(liveFromStore);
  const totalActiveRuns = Math.max(activeRunsCount, getTotalActiveRuns(coord.status));
  const chatBadgeUnread = Math.max(chiefUnreadCount, chief.pendingCards);
  const stalledCount = coord.status?.stalled_count ?? 0;
  const hasCoordError = Boolean(liveFromStore && (coord.isError || coord.status?.config_error?.trim()));
  const isBreakerPaused = Boolean(liveFromStore && coord.status?.paused_by_breaker);
  const resolvedPreset = activeThemePreset ?? resolveTheme(dark ? "graphite" : "alabaster", dark);
  const resolvedPreference = themePreference ?? resolvedPreset.id;
  const resolvedSystemPreset = systemThemePreset ?? resolveTheme("system", dark);
  const activeThemeLabel = t(`theme.preset.${resolvedPreset.id}.label` as MessageKey);
  const handleSelectTheme = setThemePreference ?? ((pref: ThemePreference) => {
    setDark?.(resolveTheme(pref, dark).isDark);
  });
  const handleSelectDesk = () => {
    if (closeOverlay) { closeOverlay(); return; }
    if (activeOverlay) toggleOverlay(activeOverlay);
  };
  const handleToggleChat = () => {
    if (activeOverlay?.kind === "coordinator") { toggleOverlay(activeOverlay); return; }
    toggleOverlay({ kind: "chat" });
  };

  const hideSecondaryLevels = Boolean(
    workspaceMaturity && workspaceMaturity.layer === "day1_pair" && !workspaceMaturity.showTerritorySpecs,
  );

  return (
    <div
      data-desk-commands="true"
      data-workspace-maturity-layer={workspaceMaturity?.layer}
      className="desk-glass-island pointer-events-auto flex h-[38px] items-center gap-1 rounded-2xl px-1.5 shrink-0"
    >
      <TopbarCompass
        activeOverlay={activeOverlay}
        onSelectDesk={handleSelectDesk}
        toggleOverlay={toggleOverlay}
        hideSecondaryLevels={hideSecondaryLevels}
      />
      <span className="mx-0.5 h-3.5 w-px bg-border-subtle/80 hidden md:inline-block" />
      <ChatOverlayButton
        active={isChatActive}
        activeRunsCount={totalActiveRuns}
        stalledCount={stalledCount}
        hasError={hasCoordError}
        isBreakerPaused={isBreakerPaused}
        unreadCount={chatBadgeUnread}
        onClick={handleToggleChat}
      />
      <ControlLevelSwitcher onOpenChat={() => openOverlay({ kind: "chat" })} />
      <UserAccountBadge />
      <DeskUtilitiesMenu
        settingsOpen={globalSettingsOpen}
        onSelectDesk={handleSelectDesk}
        toggleOverlay={toggleOverlay}
        activeRunsCount={totalActiveRuns}
        themePreference={resolvedPreference}
        activeThemePreset={resolvedPreset}
        systemThemePreset={resolvedSystemPreset}
        activeThemeLabel={activeThemeLabel}
        onSelectTheme={handleSelectTheme}
        notifyEnabled={notifyEnabled}
        toggleNotifications={toggleNotifications}
        setShortcutsOpen={setShortcutsOpen}
      />
    </div>
  );
}

import * as React from "react";
import { Bell, BellOff, BookOpen, CalendarClock, Compass, Globe, Keyboard, MessageSquare, Moon, MoreHorizontal, Network, Search, Settings, Sun } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { ControlLevelSwitcher } from "@/features/coordinator/control-level-switcher";
import {
  getCoordinatorLiveMode,
  requestOpenCoordinatorSettings,
  subscribeCoordinatorLiveMode,
} from "@/features/coordinator/coordinator-events";
import { getTotalActiveRuns } from "@/features/coordinator/types";
import { useCoordinatorUIStore } from "@/features/coordinator/ui-store";
import { useChiefCoordinator } from "@/features/coordinator/use-chief-coordinator";
import { useCoordinator } from "@/features/coordinator/use-coordinator";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { openOnboardingModal } from "@/features/onboarding/onboarding-store";
import { getLocaleMetadata, type MessageKey, useLocale, useT } from "@/lib/i18n";
import { LocaleMenu } from "./locale-menu";
import { resolveTheme, type ThemePreference, type ThemePreset } from "./theme";
import { ThemeMenu } from "./theme-menu";

interface DeskCommandsProps {
  activeOverlay: DeskOverlayMode;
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
}

function DeskCommandsOverflowMenu({
  toggleOverlay,
  activeRunsCount,
  dark,
  activeThemeLabel,
  onToggleTheme,
  notifyEnabled,
  toggleNotifications,
  setShortcutsOpen,
}: Pick<
  DeskCommandsProps,
  | "toggleOverlay"
  | "activeRunsCount"
  | "dark"
  | "notifyEnabled"
  | "toggleNotifications"
  | "setShortcutsOpen"
> & {
  activeThemeLabel: string;
  onToggleTheme: () => void;
}) {
  const t = useT();
  const [locale, setLocale] = useLocale();
  const localeMeta = getLocaleMetadata(locale);
  const nextLocale = locale === "en" ? "ru" : "en";
  return (
    <Menu>
      <MenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("header.moreActions")}
            className="relative md:hidden active:scale-[0.95]"
          >
            <MoreHorizontal className="size-3.5" />
            {activeRunsCount > 0 && (
              <span className="absolute right-1 top-1 size-1.5 rounded-full bg-info-fg animate-pulse" />
            )}
          </Button>
        }
      />
      <MenuContent align="end">
        <MenuItem
          onClick={() => toggleOverlay({ kind: "graph" })}
          className="sm:hidden"
        >
          <Network className="text-l2-fg" />
          <span className="flex-1">{t("graph.title")}</span>
          <Kbd>G</Kbd>
        </MenuItem>
        <MenuItem onClick={() => toggleOverlay({ kind: "chat" })}>
          <MessageSquare />
          <span className="flex-1">{t("nav.chatAgent")}</span>
          {activeRunsCount > 0 && (
            <span className="size-1.5 rounded-full bg-success-fg" />
          )}
          <Kbd>M</Kbd>
        </MenuItem>
        <MenuItem onClick={() => toggleOverlay({ kind: "today" })}>
          <CalendarClock className="text-emerald-600 dark:text-emerald-400" />
          <span className="flex-1">{t("nav.today")}</span>
          <Kbd>S</Kbd>
        </MenuItem>
        <MenuItem
          onClick={() => toggleOverlay({ kind: "knowledge", tab: "catalog" })}
        >
          <BookOpen className="text-l1-fg" />
          <span className="flex-1">{t("nav.knowledge")}</span>
          <Kbd>B</Kbd>
        </MenuItem>
        <MenuSeparator />
        <MenuItem
          onClick={() => setLocale(nextLocale)}
          className="sm:hidden"
        >
          <Globe />
          <span className="flex-1 truncate">
            {t("locale.mobileItem", { name: localeMeta.nativeName })}
          </span>
        </MenuItem>
        <MenuItem
          onClick={onToggleTheme}
          className="sm:hidden"
        >
          {dark ? <Sun /> : <Moon />}
          <span className="flex-1 truncate">
            {t("theme.mobileLabel", { label: activeThemeLabel })}
          </span>
          <Kbd>T</Kbd>
        </MenuItem>
        <MenuItem onClick={() => requestOpenCoordinatorSettings()}>
          <Settings />
          <span className="flex-1">{t("coordinator.chatSettingsOpen")}</span>
        </MenuItem>
        <MenuItem onClick={toggleNotifications}>
          {notifyEnabled ? <Bell /> : <BellOff />}
          <span className="flex-1">
            {notifyEnabled ? t("header.disableNotifications") : t("header.notifications")}
          </span>
        </MenuItem>
        <MenuItem onClick={() => setShortcutsOpen(true)}>
          <Keyboard />
          <span className="flex-1">{t("header.shortcuts")}</span>
          <Kbd>?</Kbd>
        </MenuItem>
        <MenuItem onClick={() => openOnboardingModal()}>
          <Compass />
          <span className="flex-1">{t("onboarding.openButtonTooltip")}</span>
        </MenuItem>
      </MenuContent>
    </Menu>
  );
}

function ChatOverlayButton({
  active,
  activeRunsCount,
  stalledCount,
  hasError,
  isBreakerPaused,
  unreadCount,
  onClick,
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
  const tooltipText =
    activeRunsCount > 0
      ? `${t("nav.chatAgentTooltip")} · ${t("nav.chatActiveRunsTooltip", { count: activeRunsCount })}`
      : t("nav.chatAgentTooltip");
  const liveVariant = hasError
    ? "danger"
    : stalledCount > 0 || isBreakerPaused
      ? "warning"
      : "success";
  const dotClass = hasError
    ? "bg-danger-fg"
    : stalledCount > 0 || isBreakerPaused
      ? "bg-warning-fg"
      : "bg-success-fg";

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
          <Badge
            variant={liveVariant}
            mono
            data-desk-chat-live-runs={activeRunsCount}
            className="h-4 gap-1 px-1.5 py-0 text-[10px] leading-none"
          >
            <span
              aria-hidden="true"
              className={`size-1.5 rounded-full ${dotClass} ${!hasError && !isBreakerPaused ? "animate-pulse" : ""}`}
            />
            {activeRunsCount}
          </Badge>
        )}
        {unreadCount > 0 && (
          <Badge
            variant="info"
            mono
            data-desk-chat-unread={unreadCount}
            className="h-4 px-1 py-0 text-[10px] leading-none"
          >
            {unreadCount}
          </Badge>
        )}
        <Kbd className="hidden xl:inline-flex ml-0.5">M</Kbd>
      </Button>
    </Tooltip>
  );
}

function DeskCommandsNavButtons({
  activeOverlay,
  toggleOverlay,
}: {
  activeOverlay: DeskOverlayMode;
  toggleOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
}) {
  const t = useT();
  const isTodayActive = activeOverlay?.kind === "today";
  return (
    <>
      <Tooltip content={t("nav.todayTooltip")}>
        <Button
          variant={isTodayActive ? "secondary" : "ghost"}
          size="xs"
          aria-label={t("nav.today")}
          aria-pressed={isTodayActive}
          data-desk-today-trigger="true"
          data-desk-today-active={isTodayActive ? "true" : "false"}
          onClick={() => toggleOverlay({ kind: "today" })}
          className="hidden md:inline-flex active:scale-[0.97]"
        >
          <CalendarClock className="size-3.5 text-emerald-600 dark:text-emerald-400" />
          <span className="hidden xl:inline">{t("nav.today")}</span>
          <Kbd className="hidden xl:inline-flex ml-0.5">S</Kbd>
        </Button>
      </Tooltip>

      <Tooltip content={t("nav.knowledgeTooltip")}>
        <Button
          variant={activeOverlay?.kind === "knowledge" ? "secondary" : "ghost"}
          size="xs"
          aria-label={t("nav.knowledgeBase")}
          onClick={() => toggleOverlay({ kind: "knowledge", tab: "catalog" })}
          className="hidden md:inline-flex active:scale-[0.97]"
        >
          <BookOpen className="size-3.5 text-l1-fg" />
          <span className="hidden xl:inline">{t("nav.knowledge")}</span>
          <Kbd className="hidden xl:inline-flex ml-0.5">B</Kbd>
        </Button>
      </Tooltip>

      <Tooltip content={t("nav.graphTooltip")}>
        <Button
          variant={activeOverlay?.kind === "graph" ? "secondary" : "ghost"}
          size="xs"
          aria-label={t("nav.graphTitle")}
          onClick={() => toggleOverlay({ kind: "graph" })}
          className="hidden sm:inline-flex active:scale-[0.97]"
        >
          <Network className="size-3.5 text-l2-fg" />
          <span className="hidden xl:inline">{t("nav.graph")}</span>
          <Kbd className="hidden xl:inline-flex ml-0.5">G</Kbd>
        </Button>
      </Tooltip>

      <Tooltip content={t("nav.searchTooltip")}>
        <Button
          variant={activeOverlay?.kind === "search" ? "secondary" : "ghost"}
          size="xs"
          aria-label={t("nav.searchTitle")}
          onClick={() => toggleOverlay({ kind: "search" })}
          className="active:scale-[0.97]"
        >
          <Search className="size-3.5" />
          <span className="hidden xl:inline">{t("nav.search")}</span>
          <Kbd className="hidden xl:inline-flex ml-0.5">⌘K</Kbd>
        </Button>
      </Tooltip>
    </>
  );
}

function DeskUtilityButtons({
  settingsOpen,
  notifyEnabled,
  toggleNotifications,
  setShortcutsOpen,
}: Pick<
  DeskCommandsProps,
  "notifyEnabled" | "toggleNotifications" | "setShortcutsOpen"
> & {
  settingsOpen: boolean;
}) {
  const t = useT();
  return (
    <>
      <Tooltip content={t("coordinator.chatSettingsOpenAria")}>
        <Button
          variant={settingsOpen ? "secondary" : "ghost"}
          size="icon-sm"
          aria-label={t("coordinator.chatSettingsOpenAria")}
          aria-pressed={settingsOpen}
          data-desk-global-settings-trigger="true"
          onClick={() => requestOpenCoordinatorSettings()}
          className="hidden md:inline-flex active:scale-[0.95]"
        >
          <Settings className="size-3.5" />
        </Button>
      </Tooltip>

      <Tooltip content={notifyEnabled ? t("header.disableNotifications") : t("header.notifications")}>
        <Button
          variant={notifyEnabled ? "secondary" : "ghost"}
          size="icon-sm"
          aria-label={notifyEnabled ? t("header.disableNotifications") : t("header.enableNotifications")}
          onClick={toggleNotifications}
          className="hidden md:inline-flex active:scale-[0.95]"
        >
          {notifyEnabled ? <Bell className="size-3.5" /> : <BellOff className="size-3.5" />}
        </Button>
      </Tooltip>

      <Tooltip content={t("header.shortcutsTooltip")}>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t("header.shortcuts")}
          onClick={() => setShortcutsOpen(true)}
          className="hidden md:inline-flex active:scale-[0.95]"
        >
          <Keyboard className="size-3.5" />
        </Button>
      </Tooltip>

      <Tooltip content={t("onboarding.openButtonTooltip")}>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t("onboarding.openButtonAria")}
          data-onboarding-trigger="true"
          onClick={() => openOnboardingModal()}
          className="hidden md:inline-flex active:scale-[0.95]"
        >
          <Compass className="size-3.5" />
        </Button>
      </Tooltip>
    </>
  );
}

export function DeskCommands({
  activeOverlay, toggleOverlay, openOverlay, activeRunsCount,
  dark, setDark, themePreference, activeThemePreset, systemThemePreset,
  setThemePreference, toggleTheme,
  notifyEnabled, toggleNotifications, setShortcutsOpen,
}: DeskCommandsProps) {
  const t = useT();
  const isChatActive =
    activeOverlay?.kind === "chat" ||
    activeOverlay?.kind === "coordinator";
  const chiefUnreadCount = useCoordinatorUIStore((s) => s.chiefUnreadCount);
  const globalSettingsOpen = useCoordinatorUIStore((s) => s.settingsOpen);
  const liveFromStore = React.useSyncExternalStore(
    subscribeCoordinatorLiveMode,
    getCoordinatorLiveMode,
    () => true,
  );
  const coord = useCoordinator(liveFromStore);
  const chief = useChiefCoordinator(liveFromStore);
  const totalActiveRuns = Math.max(activeRunsCount, getTotalActiveRuns(coord.status));
  const pendingCardsCount =
    chief.chiefStatus?.pending_cards ??
    chief.cards.filter((c) => c.status === "pending").length;
  const chatBadgeUnread = Math.max(chiefUnreadCount, pendingCardsCount);
  const stalledCount = coord.status?.stalled_count ?? 0;
  const hasCoordError = Boolean(
    liveFromStore && (coord.isError || coord.status?.config_error?.trim()),
  );
  const isBreakerPaused = Boolean(liveFromStore && coord.status?.paused_by_breaker);
  const resolvedPreset = activeThemePreset ?? resolveTheme(dark ? "graphite" : "alabaster", dark);
  const resolvedPreference = themePreference ?? resolvedPreset.id;
  const resolvedSystemPreset = systemThemePreset ?? resolveTheme("system", dark);
  const activeThemeLabel = t(`theme.preset.${resolvedPreset.id}.label` as MessageKey);
  const handleSelectTheme = setThemePreference ?? ((pref: ThemePreference) => {
    setDark?.(resolveTheme(pref, dark).isDark);
  });
  const handleToggleTheme = toggleTheme ?? (() => {
    setDark?.((v) => !v);
  });
  const handleToggleChat = () => {
    if (activeOverlay?.kind === "coordinator") {
      toggleOverlay(activeOverlay);
      return;
    }
    toggleOverlay({ kind: "chat" });
  };
  return (
    <div data-desk-commands="true" className="desk-glass-island pointer-events-auto flex h-[38px] items-center gap-1 rounded-2xl px-1.5 shrink-0">
      <ChatOverlayButton
        active={isChatActive}
        activeRunsCount={totalActiveRuns}
        stalledCount={stalledCount}
        hasError={hasCoordError}
        isBreakerPaused={isBreakerPaused}
        unreadCount={chatBadgeUnread}
        onClick={handleToggleChat}
      />

      <DeskCommandsNavButtons activeOverlay={activeOverlay} toggleOverlay={toggleOverlay} />

      <span className="mx-0.5 h-3.5 w-px bg-border-subtle hidden md:inline-block" />

      <ControlLevelSwitcher onOpenChat={() => openOverlay({ kind: "chat" })} />

      <DeskUtilityButtons
        settingsOpen={globalSettingsOpen}
        notifyEnabled={notifyEnabled}
        toggleNotifications={toggleNotifications}
        setShortcutsOpen={setShortcutsOpen}
      />

      <LocaleMenu />

      <ThemeMenu
        preference={resolvedPreference}
        activePreset={resolvedPreset}
        systemPreset={resolvedSystemPreset}
        onSelect={handleSelectTheme}
      />

      <DeskCommandsOverflowMenu
        toggleOverlay={toggleOverlay}
        activeRunsCount={totalActiveRuns}
        dark={dark}
        activeThemeLabel={activeThemeLabel}
        onToggleTheme={handleToggleTheme}
        notifyEnabled={notifyEnabled}
        toggleNotifications={toggleNotifications}
        setShortcutsOpen={setShortcutsOpen}
      />
    </div>
  );
}

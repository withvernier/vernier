import * as React from "react";
import { BookOpen, CalendarClock, Compass, Cpu, Layers, LayoutGrid, MessageSquare, Monitor, Moon, Network, OctagonX, Palette, Pause, Play, Plus, Radio, RefreshCw, Settings2, Sparkles, Sun } from "lucide-react";
import { copyWithFeedback } from "@/components/ui/use-clipboard";
import type { UniversalSearchHit } from "@/api/generated/model";
import type { DataMode } from "@/api/use-desk-data";
import type { CommandAction } from "@/features/search/types";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { requestOpenCoordinatorSettings } from "@/features/coordinator/coordinator-events";
import {
  getCoordinatorModeMeta,
  type CoordinatorMode,
} from "@/features/coordinator/types";
import { useCoordinator } from "@/features/coordinator/use-coordinator";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { openOnboardingModal } from "@/features/onboarding/onboarding-store";
import { useSpotlightBridge } from "@/features/search/spotlight-bridge";
import { useCodeSuggestions } from "@/features/search/code-suggestions";
import type { DeskNavigator } from "@/lib/nav-graph";
import { registerUniversalSearchBridge } from "@/features/search/universal-search-bridge";
import { useT } from "@/lib/i18n";
import type { RealityGraph } from "@/lib/reality-graph";
import { entityStateMeta, parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";
import { THEME_PRESETS, type ThemePreference, type ThemePreset } from "./theme";

export interface DeskPaletteOptions {
  openFile: DeskNavigator["openFile"];
  entities: StreamEntity[];
  c4Nodes: RealityGraph["c4Nodes"];
  docs: KnowledgeDoc[];
  dataMode: DataMode;
  dark: boolean;
  themePreference: ThemePreference;
  activeThemePreset: ThemePreset;
  setActiveOverlay: (overlay: DeskOverlayMode) => void;
  setNewTaskOpen: (open: boolean) => void;
  setDataMode: React.Dispatch<React.SetStateAction<DataMode>>;
  setThemePreference: (next: ThemePreference) => void;
  toggleTheme: () => void;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
  openStreamSheet: () => void;
  openPrimaryEntity: (code: string) => void;
  stackC4Sheet: (nodeId: string) => void;
  stackDocSheet: (query: string) => void;
}

function isTaskClosed(ent: StreamEntity): boolean {
  return (
    Boolean(ent.closedStatus) ||
    (!ent.isPending &&
      (ent.state === "evidence_complete" ||
        ent.state === "done" ||
        ent.state === "completed"))
  );
}

const STALE_DOC_STATUSES = new Set([
  "superseded",
  "deprecated",
  "rejected",
  "archived",
  "obsolete",
]);

function isDocStaleStatus(status?: string): boolean {
  const normalized = (status ?? "").trim().toLowerCase();
  if (!normalized) return false;
  if (STALE_DOC_STATUSES.has(normalized)) return true;
  const firstToken = normalized.split(/[\s·:/(-]+/, 1)[0];
  return STALE_DOC_STATUSES.has(firstToken);
}

function seedCoordinatorChatInput(query: string): void {
  if (typeof window === "undefined" || typeof document === "undefined") return;
  const trimmed = query.trim();
  if (!trimmed) return;
  let attempts = 0;
  const trySeed = () => {
    const input = document.querySelector<HTMLTextAreaElement>(
      'textarea[data-agent-chat-input="true"]',
    );
    if (!input) {
      if (attempts++ < 12) window.setTimeout(trySeed, 40);
      return;
    }
    if (!input.value.trim()) {
      const setter = Object.getOwnPropertyDescriptor(
        HTMLTextAreaElement.prototype,
        "value",
      )?.set;
      setter?.call(input, trimmed);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    }
    input.focus();
  };
  window.requestAnimationFrame(trySeed);
}

type TranslateFn = ReturnType<typeof useT>;

function openUniversalSearchHit(
  hit: UniversalSearchHit,
  handlers: Pick<
    DeskPaletteOptions,
    "openPrimaryEntity" | "stackC4Sheet" | "stackDocSheet" | "setActiveOverlay"
  >,
  tr: TranslateFn,
): void {
  const targetKind = (hit.target_kind || hit.kind || "").toLowerCase();
  if (targetKind === "task") {
    handlers.openPrimaryEntity(hit.target_id || hit.code || hit.id);
    return;
  }
  if (targetKind === "c4") {
    handlers.stackC4Sheet(hit.target_id || hit.code || hit.id);
    return;
  }
  if (targetKind === "doc") {
    handlers.stackDocSheet(hit.path || hit.target_id || hit.code || hit.title);
    return;
  }
  if (targetKind === "zone") {
    handlers.setActiveOverlay({ kind: "knowledge", tab: "zones" });
    return;
  }
  const location =
    hit.path && hit.line && hit.line > 0
      ? `${hit.path}:${hit.line}`
      : hit.path || hit.target_id || hit.title;
  void copyWithFeedback(location, tr("search.copiedPathToast", { path: location }));
}

function buildEntityPaletteActions(
  entities: StreamEntity[],
  openPrimaryEntity: (code: string) => void,
): CommandAction[] {
  const sortedEntities = [...entities].sort((a, b) => {
    const aRank = a.isPending ? 0 : !isTaskClosed(a) ? 1 : 2;
    const bRank = b.isPending ? 0 : !isTaskClosed(b) ? 1 : 2;
    if (aRank !== bRank) return aRank - bRank;
    return b.number - a.number;
  });

  return sortedEntities.map((ent) => {
    const { cleanTitle } = parsePriorityPrefix(ent.taskItem?.title || ent.title);
    const stateLabel = ent.closedStatus ? "закрыта" : entityStateMeta(ent).label;
    const latestLetter = ent.letters[ent.letters.length - 1];
    const letterTitles = ent.letters.map((l) => l.title).filter(Boolean).join(" ");
    return {
      id: `ent-${ent.code}`,
      group: "Открыть задачу листом",
      label: `${ent.code} · ${cleanTitle}`,
      hint: `${stateLabel}${ent.letters.length > 0 ? ` · ${ent.letters.length} сообщ.` : ""}`,
      icon: <Sparkles />,
      category: "tasks",
      kind: "task",
      code: ent.code,
      title: cleanTitle,
      status: stateLabel,
      snippet:
        latestLetter?.body?.trim().slice(0, 220) ||
        latestLetter?.title ||
        undefined,
      canonicalKey: `task:${ent.code.toLowerCase()}`,
      searchText: `${ent.code} ${cleanTitle} ${letterTitles}`,
      onSelect: () => openPrimaryEntity(ent.code),
    };
  });
}

function buildDocPaletteActions(
  docs: KnowledgeDoc[],
  stackDocSheet: (query: string) => void,
): CommandAction[] {
  return docs.map((doc) => {
    const shortCode =
      doc.category === "spec"
        ? doc.code.replace(/^openspec\/specs\//, "").replace(/\/spec\.md$/, "")
        : doc.code;
    const label =
      shortCode.toLowerCase() === doc.title.trim().toLowerCase()
        ? `OpenSpec · ${shortCode}`
        : `${shortCode} · ${doc.title}`;
    const kind = doc.category === "adr" ? "adr" : doc.category === "spec" ? "spec" : "c4";
    return {
      id: `doc-${doc.id}`,
      group: "Открыть документ листом",
      label,
      hint:
        doc.category === "adr"
          ? doc.status
          : doc.category === "spec"
            ? "OpenSpec"
            : "C4",
      icon: <BookOpen />,
      category: "docs",
      kind,
      code: shortCode,
      title: doc.title,
      snippet: doc.summary,
      path: doc.filePath || (doc.code.includes("/") ? doc.code : undefined),
      status: doc.status,
      stale: isDocStaleStatus(doc.status),
      searchText: `${doc.code} ${shortCode} ${doc.title} ${doc.summary ?? ""}`,
      onSelect: () => stackDocSheet(doc.code),
    };
  });
}

type CoordinatorPaletteState = Pick<
  ReturnType<typeof useCoordinator>,
  "enabled" | "status" | "setMode" | "refreshPlan" | "stopAll"
>;

function buildCoordinatorPaletteActions(
  coord: CoordinatorPaletteState,
  tr: TranslateFn,
): CommandAction[] {
  const modeMeta = getCoordinatorModeMeta(coord.enabled && coord.status ? coord.status.mode : "off");
  const actions: CommandAction[] = [
    {
      id: "coord-settings",
      group: tr("nav.chat"),
      label: tr("coordinator.paletteChatSettings"),
      hint: `${modeMeta.label} · codex · claude · agy`,
      icon: <Settings2 />,
      category: "commands",
      kind: "command",
      onSelect: () => requestOpenCoordinatorSettings("runners"),
    },
  ];
  if (!coord.enabled) return actions;

  const switchMode = (mode: CoordinatorMode, label: string, hint: string, icon: React.ReactNode): CommandAction => ({
    id: `coord-mode-${mode}`,
    group: "Координатор",
    label,
    hint,
    icon,
    category: "commands",
    kind: "command",
    onSelect: () => void coord.setMode({ mode }),
  });

  actions.push(
    switchMode("suggest", "Координатор: режим «Совет»", "Предлагать запуски с подтверждением", <Cpu />),
    switchMode("armed", "Координатор: режим «Авто»", "Автоматический запуск совместимых задач", <Play />),
    switchMode("paused", "Координатор: поставить на паузу", "Приостановить новые запуски", <Pause />),
    {
      id: "coord-refresh",
      group: "Координатор",
      label: "Координатор: обновить план (MWIS)",
      hint: "Пересчитать совместимые задачи",
      icon: <RefreshCw />,
      category: "commands",
      kind: "command",
      onSelect: () => void coord.refreshPlan(),
    },
  );
  if ((coord.status?.active_count ?? 0) > 0) {
    actions.push({
      id: "coord-stop-all",
      group: "Координатор",
      label: `Координатор: остановить все запуски (${coord.status?.active_count})`,
      hint: "Аварийная остановка и пауза",
      icon: <OctagonX />,
      category: "commands",
      kind: "command",
      onSelect: () => void coord.stopAll(),
    });
  }
  return actions;
}

function buildThemePaletteActions(
  dark: boolean,
  themePreference: ThemePreference,
  activeThemePreset: ThemePreset,
  setThemePreference: (next: ThemePreference) => void,
  toggleTheme: () => void,
): CommandAction[] {
  return [
    {
      id: "a-theme-toggle",
      group: "Оформление",
      label: dark
        ? "Переключить на светлую тему"
        : "Переключить на тёмную тему",
      hint: `Сейчас: ${activeThemePreset.label}`,
      shortcut: "T",
      icon: dark ? <Sun /> : <Moon />,
      category: "commands",
      kind: "command",
      onSelect: toggleTheme,
    },
    {
      id: "a-theme-system",
      group: "Оформление",
      label: "Тема: Системная",
      hint:
        themePreference === "system"
          ? "Активна · по настройке ОС"
          : "Автоматически по настройке ОС",
      icon: <Monitor />,
      category: "commands",
      kind: "command",
      onSelect: () => setThemePreference("system"),
    },
    ...THEME_PRESETS.map((preset): CommandAction => ({
      id: `a-theme-${preset.id}`,
      group: "Оформление",
      label: `Тема: ${preset.label}`,
      hint: `${preset.isDark ? "Тёмная" : "Светлая"} · ${preset.description}${themePreference === preset.id ? " · активна" : ""}`,
      icon: preset.isDark ? <Moon /> : <Sun />,
      category: "commands",
      kind: "command",
      onSelect: () => setThemePreference(preset.id),
    })),
  ];
}

function buildPanelPaletteActions(
  setActiveOverlay: (overlay: DeskOverlayMode) => void,
  openStreamSheet: () => void,
  tr: TranslateFn,
): CommandAction[] {
  return [
    {
      id: "a-stream",
      group: "Панели и стол",
      label: "Вернуть лист «Поток» (список задач и тредов)",
      hint: "Открывает и фокусирует основной поток задач, ожидающих решений и архива",
      shortcut: "H",
      icon: <Layers />,
      category: "commands",
      kind: "command",
      onSelect: () => {
        setActiveOverlay(null);
        openStreamSheet();
      },
    },
    {
      id: "a-expose",
      group: "Панели и стол",
      label: "Обзор всех открытых листов (Exposé)",
      hint: "Показывает сетку всех открытых карточек для быстрого переключения и сортировки",
      shortcut: "O",
      icon: <LayoutGrid />,
      category: "commands",
      kind: "command",
      onSelect: () => setActiveOverlay({ kind: "expose" }),
    },
    {
      id: "a-today",
      group: "Панели и стол",
      label: tr("today.shift.title"),
      hint: tr("today.shift.hint"),
      shortcut: "S",
      icon: <CalendarClock />,
      category: "commands",
      kind: "command",
      onSelect: () => setActiveOverlay({ kind: "today" }),
    },
    {
      id: "a-chat",
      group: "Панели и стол",
      label: tr("nav.chatAgent"),
      shortcut: "M",
      hint: tr("coordinator.paletteChatHint"),
      icon: <MessageSquare />,
      category: "commands",
      kind: "command",
      onSelect: () => setActiveOverlay({ kind: "chat" }),
    },
    {
      id: "a-knowledge",
      group: "Панели и стол",
      label: tr("search.paletteKnowledgeLabel"),
      hint: "Открывает каталог ADR, спецификаций OpenSpec, C4-карты и индекса знаний",
      shortcut: "B",
      icon: <BookOpen />,
      category: "commands",
      kind: "command",
      onSelect: () => setActiveOverlay({ kind: "knowledge", tab: "catalog" }),
    },
    {
      id: "a-graph",
      group: "Панели и стол",
      label: "Живой граф реальности (Горизонт / Карта слоёв)",
      hint: "Показывает связи между задачами, компонентами C4, ADR, спецификациями и утверждениями",
      shortcut: "G",
      icon: <Network />,
      category: "commands",
      kind: "command",
      onSelect: () => setActiveOverlay({ kind: "graph" }),
    },
  ];
}

function buildC4PaletteActions(
  c4Nodes: RealityGraph["c4Nodes"],
  stackC4Sheet: (nodeId: string) => void,
): CommandAction[] {
  return c4Nodes.map((c4): CommandAction => ({
    id: `c4-${c4.id}`,
    group: "Компоненты C4",
    label: `C4 · ${c4.id}`,
    title: c4.label || c4.id,
    code: c4.id,
    hint: c4.label,
    path: "openspec/architecture.yaml",
    icon: <Network />,
    category: "docs",
    kind: "c4",
    canonicalKey: `c4:${c4.id.toLowerCase()}`,
    onSelect: () => stackC4Sheet(c4.id),
  }));
}

export function useDeskPalette({
  openFile,
  entities, c4Nodes, docs, dataMode, dark, themePreference, activeThemePreset,
  setActiveOverlay, setNewTaskOpen, setDataMode, setThemePreference, toggleTheme,
  setKitOpen, openStreamSheet, openPrimaryEntity, stackC4Sheet, stackDocSheet,
}: DeskPaletteOptions) {
  const tr = useT();
  const { key, suggestions } = useCodeSuggestions(dataMode === "live", entities);
  const workspace = key || dataMode;
  const { enabled: coordEnabled, status: coordStatus, setMode: coordSetMode, refreshPlan: coordRefreshPlan, stopAll: coordStopAll } =
    useCoordinator(dataMode === "live", { loadRunners: false });
  const palette = React.useMemo<CommandAction[]>(() => {
    const actions: CommandAction[] = [
      ...buildPanelPaletteActions(setActiveOverlay, openStreamSheet, tr),
      ...buildCoordinatorPaletteActions(
        { enabled: coordEnabled, status: coordStatus, setMode: coordSetMode, refreshPlan: coordRefreshPlan, stopAll: coordStopAll },
        tr,
      ),
      {
        id: "a-new-task",
        group: "Действия",
        label: "Создать новую задачу",
        shortcut: "C",
        icon: <Plus />,
        category: "commands",
        kind: "command",
        onSelect: () => setNewTaskOpen(true),
      },
      ...buildEntityPaletteActions(entities, openPrimaryEntity),
      ...buildC4PaletteActions(c4Nodes, stackC4Sheet),
      ...buildDocPaletteActions(docs, stackDocSheet),
      ...buildThemePaletteActions(
        dark,
        themePreference,
        activeThemePreset,
        setThemePreference,
        toggleTheme,
      ),
      {
        id: "a-onboarding",
        group: "Настройки",
        label: tr("onboarding.paletteLabel"),
        hint: tr("onboarding.paletteHint"),
        icon: <Compass />,
        category: "commands",
        kind: "command",
        onSelect: () => openOnboardingModal(),
      },
      {
        id: "a-mode",
        group: "Настройки",
        label:
          dataMode === "live"
            ? "Переключиться на Demo-данные"
            : "Подключиться к Live vrn-desk",
        icon: <Radio />,
        category: "commands",
        kind: "command",
        onSelect: () => setDataMode((m) => (m === "live" ? "demo" : "live")),
      },
      {
        id: "a-kit",
        group: "Настройки",
        label: "UI Kit · Dice UI + Base UI",
        icon: <Palette />,
        category: "commands",
        kind: "command",
        onSelect: () => setKitOpen((v) => !v),
      },
    ];

    return registerUniversalSearchBridge(actions, {
      isLive: dataMode === "live",
      workspace,
      code: dataMode === "live" && openFile ? { suggestions, openFile } : undefined,
      onOpenHit: (hit) =>
        openUniversalSearchHit(hit, {
          openPrimaryEntity,
          stackC4Sheet,
          stackDocSheet,
          setActiveOverlay,
        }, tr),
      onAskCoordinator: (query) => {
        setActiveOverlay({ kind: "chat" });
        seedCoordinatorChatInput(query);
      },
    });
  }, [
    tr, workspace, suggestions, openFile,
    entities, c4Nodes, docs, dataMode, dark, themePreference, activeThemePreset,
    setActiveOverlay, setNewTaskOpen, setDataMode, setThemePreference, toggleTheme, setKitOpen,
    openStreamSheet, openPrimaryEntity, stackC4Sheet, stackDocSheet,
    coordEnabled, coordStatus, coordSetMode, coordRefreshPlan, coordStopAll,
  ]);
  useSpotlightBridge(palette, workspace);
  return palette;
}

/**
 * Isolated leaf bridge that builds command-palette actions and drives the
 * native Spotlight bridge without bubbling coordinator/suggestion updates
 * into the root App component.
 */
export const DeskSpotlightBridge = React.memo(function DeskSpotlightBridge(
  props: DeskPaletteOptions,
): null {
  useDeskPalette(props);
  return null;
});

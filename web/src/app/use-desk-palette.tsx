import * as React from "react";
import { BookOpen, Cpu, Layers, LayoutGrid, MessageSquare, Monitor, Moon, Network, OctagonX, Palette, Pause, Play, Plus, Radio, RefreshCw, Search, Settings2, Sparkles, Sun } from "lucide-react";
import type { DataMode } from "@/api/use-desk-data";
import type { CommandAction } from "@/components/ui/command-palette";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import {
  getCoordinatorModeMeta,
  type CoordinatorMode,
} from "@/features/coordinator/types";
import { useCoordinator } from "@/features/coordinator/use-coordinator";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { RealityGraph } from "@/lib/reality-graph";
import { entityStateMeta, parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";
import { THEME_PRESETS, type ThemePreference, type ThemePreset } from "./theme";

interface DeskPaletteOptions {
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
    return {
      id: `ent-${ent.code}`,
      group: "Открыть задачу листом",
      label: `${ent.code} · ${cleanTitle}`,
      hint: `${stateLabel}${ent.letters.length > 0 ? ` · ${ent.letters.length} сообщ.` : ""}`,
      icon: <Sparkles />,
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
  setActiveOverlay: (overlay: DeskOverlayMode) => void,
): CommandAction[] {
  const modeMeta = getCoordinatorModeMeta(coord.enabled && coord.status ? coord.status.mode : "off");
  const openCoord = (tab: "dispatches" | "runners" = "dispatches") => {
    setActiveOverlay({ kind: "coordinator", tab });
  };
  const actions: CommandAction[] = [
    {
      id: "coord-open",
      group: "Штаб",
      label: "Открыть Штаб (Сегодня и Координатор)",
      shortcut: "S",
      hint: `Режим: ${modeMeta.label} · #day / #coordinator`,
      icon: <Cpu />,
      onSelect: () => openCoord("dispatches"),
    },
    {
      id: "coord-runners",
      group: "Штаб",
      label: "Штаб: настройки агентов и Dry-run",
      hint: "codex · claude · agy",
      icon: <Settings2 />,
      onSelect: () => openCoord("runners"),
    },
  ];
  if (!coord.enabled) return actions;

  const switchMode = (mode: CoordinatorMode, label: string, hint: string, icon: React.ReactNode) => ({
    id: `coord-mode-${mode}`,
    group: "Координатор",
    label,
    hint,
    icon,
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
      onSelect: () => setThemePreference("system"),
    },
    ...THEME_PRESETS.map((preset) => ({
      id: `a-theme-${preset.id}`,
      group: "Оформление",
      label: `Тема: ${preset.label}`,
      hint: `${preset.isDark ? "Тёмная" : "Светлая"} · ${preset.description}${themePreference === preset.id ? " · активна" : ""}`,
      icon: preset.isDark ? <Moon /> : <Sun />,
      onSelect: () => setThemePreference(preset.id),
    })),
  ];
}

export function useDeskPalette({
  entities, c4Nodes, docs, dataMode, dark, themePreference, activeThemePreset,
  setActiveOverlay, setNewTaskOpen, setDataMode, setThemePreference, toggleTheme,
  setKitOpen, openStreamSheet, openPrimaryEntity, stackC4Sheet, stackDocSheet,
}: DeskPaletteOptions) {
  const { enabled: coordEnabled, status: coordStatus, setMode: coordSetMode, refreshPlan: coordRefreshPlan, stopAll: coordStopAll } =
    useCoordinator(dataMode === "live");
  return React.useMemo<CommandAction[]>(() => {
    return [
      {
        id: "a-semantic-search",
        group: "Панели и стол",
        label: "Искать по смыслу в базе знаний (гибридный поиск)",
        hint: "BM25 + семантика по ADR, OpenSpec, задачам",
        icon: <Search />,
        onSelect: () => setActiveOverlay({ kind: "knowledge", tab: "search" }),
      },
      {
        id: "a-stream",
        group: "Панели и стол",
        label: "Вернуть лист «Поток» (список задач и тредов)",
        shortcut: "H",
        icon: <Layers />,
        onSelect: () => {
          setActiveOverlay(null);
          openStreamSheet();
        },
      },
      {
        id: "a-expose",
        group: "Панели и стол",
        label: "Обзор всех открытых листов (Exposé)",
        shortcut: "O",
        icon: <LayoutGrid />,
        onSelect: () => setActiveOverlay({ kind: "expose" }),
      },
      {
        id: "a-chat",
        group: "Панели и стол",
        label: "Чат с агентом",
        shortcut: "M",
        hint: "#chat · диалог, история сессий и Action Cards",
        icon: <MessageSquare />,
        onSelect: () => setActiveOverlay({ kind: "chat" }),
      },
      {
        id: "a-knowledge",
        group: "Панели и стол",
        label: "База «Знания» (OpenSpec, ADR, C4, Поиск, Зоны)",
        shortcut: "B",
        icon: <BookOpen />,
        onSelect: () => setActiveOverlay({ kind: "knowledge", tab: "catalog" }),
      },
      {
        id: "a-graph",
        group: "Панели и стол",
        label: "Живой граф реальности (Горизонт / Карта слоёв)",
        shortcut: "G",
        icon: <Network />,
        onSelect: () => setActiveOverlay({ kind: "graph" }),
      },
      ...buildCoordinatorPaletteActions(
        { enabled: coordEnabled, status: coordStatus, setMode: coordSetMode, refreshPlan: coordRefreshPlan, stopAll: coordStopAll },
        setActiveOverlay,
      ),
      {
        id: "a-new-task",
        group: "Действия",
        label: "Создать новую задачу",
        shortcut: "C",
        icon: <Plus />,
        onSelect: () => setNewTaskOpen(true),
      },
      ...buildEntityPaletteActions(entities, openPrimaryEntity),
      ...c4Nodes.map((c4) => ({
        id: `c4-${c4.id}`,
        group: "Компоненты C4",
        label: `C4 · ${c4.id}`,
        hint: c4.label,
        icon: <Network />,
        onSelect: () => stackC4Sheet(c4.id),
      })),
      ...buildDocPaletteActions(docs, stackDocSheet),
      ...buildThemePaletteActions(
        dark,
        themePreference,
        activeThemePreset,
        setThemePreference,
        toggleTheme,
      ),
      {
        id: "a-mode",
        group: "Настройки",
        label:
          dataMode === "live"
            ? "Переключиться на Demo-данные"
            : "Подключиться к Live vrn-desk",
        icon: <Radio />,
        onSelect: () => setDataMode((m) => (m === "live" ? "demo" : "live")),
      },
      {
        id: "a-kit",
        group: "Настройки",
        label: "UI Kit · Dice UI + Base UI",
        icon: <Palette />,
        onSelect: () => setKitOpen((v) => !v),
      },
    ];
  }, [
    entities, c4Nodes, docs, dataMode, dark, themePreference, activeThemePreset,
    setActiveOverlay, setNewTaskOpen, setDataMode, setThemePreference, toggleTheme, setKitOpen,
    openStreamSheet, openPrimaryEntity, stackC4Sheet, stackDocSheet,
    coordEnabled, coordStatus, coordSetMode, coordRefreshPlan, coordStopAll,
  ]);
}

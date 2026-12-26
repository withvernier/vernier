import { AnimatePresence, motion } from "motion/react";
import { BookOpen, Compass, Database, Globe, Layers, Network, Waves } from "lucide-react";
import * as React from "react";
import type { KnowledgeSpecDocument } from "@/api/generated/model";
import { OverlayHeader, OverlaySubBar, OverlaySurface } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { GraphViewMode } from "@/features/desk/graph-adr-coverage";
import { GraphOverlay, type GraphOverlayMetrics } from "@/features/desk/graph-overlay";
import { HTTPRegistryPanel } from "@/features/desk/http-registry";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { type Locale, useLocale, useT } from "@/lib/i18n";
import { OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import type { GraphLens, GraphNode, RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { useDeskHotkeys } from "@/lib/use-desk-hotkeys";

export type TerritoryLens = "work" | "architecture" | "waves" | "contracts";
export type TerritoryArchitectureView = "layers" | "catalog";
export type TerritoryContractsView = "http" | "rag" | "zones";

export type TerritoryOverlayMode =
  | { kind: "graph" }
  | { kind: "knowledge"; tab: "catalog" | "search" | "zones" | "rag" };

export const TERRITORY_LENSES: readonly TerritoryLens[] = [
  "work",
  "architecture",
  "waves",
  "contracts",
];

interface TerritoryCopy {
  title: string;
  lensesAria: string;
  subViewsAria: string;
  lenses: Record<TerritoryLens, string>;
  subLayers: string;
  subCatalogSuffix: string;
  subHttp: string;
  subRagJoin: string;
  subZones: string;
  desc: Record<"layers" | "catalog" | "http" | "rag" | "zones", string>;
  hintWaves: string;
  hintKnowledge: string;
}

type CopyTuple = [
  title: string, lensesAria: string, subViewsAria: string,
  work: string, arch: string, waves: string, contracts: string,
  subLayers: string, subCatalogSuffix: string, subHttp: string, subRagJoin: string, subZones: string,
  descLayers: string, descCatalog: string, descHttp: string, descRag: string, descZones: string,
  hintWaves: string, hintKnowledge: string,
];

const RAW_TERRITORY_COPY: Record<Locale, CopyTuple> = {
  ru: [
    "Территория", "Линзы Территории", "Разделы линзы", "Рабочий срез", "Архитектура / Каталог / INV", "Волны", "Контракты и Знания",
    "Слои C4", "и INV", "HTTP-контракты", " и ", "Зоны",
    "Карта слоёв C4 → ADR → OpenSpec и покрытие решениями", "Каталог OpenSpec, ADR, C4 и системные инварианты INV",
    "Реестр HTTP-маршрутов и расхождения с кодом", "Источники индекса, гибридный поиск и импорт материалов",
    "Личные, подтверждённые и производные зоны контекста", "причинно-следственные волны выполнения · V — линза", "единый поиск по документам, зонам и RAG · V — линза",
  ],
  en: [
    "Territory", "Territory lenses", "Lens views", "Working slice", "Architecture / Catalog / INV", "Waves", "Contracts & Knowledge",
    "C4 Layers", "& INV", "HTTP contracts", " & ", "Zones",
    "Stratified C4 → ADR → OpenSpec layers and ADR coverage", "OpenSpec, ADR, C4 catalog and system invariants (INV)",
    "HTTP route contracts and snapshot drift inspection", "Indexed sources, hybrid search and knowledge ingest",
    "Private, confirmed and derived context memory zones", "causal execution waves · V — switch lens", "unified search across docs, zones & RAG · V — switch lens",
  ],
  de: [
    "Territorium", "Territorium-Linsen", "Linsenansichten", "Arbeitsschnitt", "Architektur / Katalog / INV", "Wellen", "Verträge & Wissen",
    "C4-Ebenen", "& INV", "HTTP-Verträge", " & ", "Zonen",
    "C4 → ADR → OpenSpec Schichten und ADR-Abdeckung", "OpenSpec-, ADR-, C4-Katalog und Systeminvarianten (INV)",
    "HTTP-Routenverträge und Snapshot-Abweichungen", "Indexquellen, Hybridsuche und Wissensimport",
    "Private, bestätigte und abgeleitete Kontextzonen", "kausale Ausführungswellen · V — Linse wechseln", "Suche in Dokumenten, Zonen & RAG · V — Linse wechseln",
  ],
  es: [
    "Territorio", "Lentes del Territorio", "Vistas de lente", "Corte de trabajo", "Arquitectura / Catálogo / INV", "Olas", "Contratos y Conocimiento",
    "Capas C4", "e INV", "Contratos HTTP", " y ", "Zonas",
    "Capas C4 → ADR → OpenSpec y cobertura ADR", "Catálogo OpenSpec, ADR, C4 e invariantes del sistema (INV)",
    "Registro de rutas HTTP y desvíos frente al código", "Fuentes indexadas, búsqueda híbrida e importación",
    "Zonas de contexto privadas, confirmadas y derivadas", "olas causales de ejecución · V — cambiar lente", "búsqueda en documentos, zonas y RAG · V — cambiar lente",
  ],
  fr: [
    "Territoire", "Lentilles du Territoire", "Vues de la lentille", "Coupe active", "Architecture / Catalogue / INV", "Vagues", "Contrats et Connaissances",
    "Couches C4", "et INV", "Contrats HTTP", " et ", "Zones",
    "Couches C4 → ADR → OpenSpec et couverture ADR", "Catalogue OpenSpec, ADR, C4 et invariants système (INV)",
    "Registre des routes HTTP et écarts avec le code", "Sources indexées, recherche hybride et import",
    "Zones de contexte privées, confirmées et dérivées", "vagues causales d'exécution · V — changer de lentille", "recherche unifiée docs, zones et RAG · V — changer de lentille",
  ],
  ja: [
    "テリトリー", "テリトリーのレンズ", "レンズ表示", "作業スライス", "アーキテクチャ / カタログ / INV", "ウェーブ", "契約とナレッジ",
    "C4レイヤー", "とINV", "HTTP契約", "と", "ゾーン",
    "C4 → ADR → OpenSpec レイヤーとADRカバレッジ", "OpenSpec・ADR・C4カタログとシステム不変条件 (INV)",
    "HTTPルート契約とスナップショット差分", "インデックスソース・ハイブリッド検索・取り込み",
    "個人・確定・派生コンテキストゾーン", "因果実行ウェーブ · V — レンズ切替", "ドキュメント・ゾーン・RAG横断検索 · V — レンズ切替",
  ],
  ko: [
    "테리토리", "테리토리 렌즈", "렌즈 보기", "작업 슬라이스", "아키텍처 / 카탈로그 / INV", "웨이브", "계약 및 지식",
    "C4 레이어", "및 INV", "HTTP 계약", " 및 ", "영역",
    "C4 → ADR → OpenSpec 계층과 ADR 커버리지", "OpenSpec·ADR·C4 카탈로그와 시스템 불변식 (INV)",
    "HTTP 라우트 계약과 스냅샷 차이 검사", "인덱스 소스, 하이브리드 검색 및 자료 가져오기",
    "개인·확정·파생 컨텍스트 영역", "인과 실행 웨이브 · V — 렌즈 전환", "문서·영역·RAG 통합 검색 · V — 렌즈 전환",
  ],
  "pt-BR": [
    "Território", "Lentes do Território", "Visões da lente", "Recorte ativo", "Arquitetura / Catálogo / INV", "Ondas", "Contratos e Conhecimento",
    "Camadas C4", "e INV", "Contratos HTTP", " e ", "Zonas",
    "Camadas C4 → ADR → OpenSpec e cobertura ADR", "Catálogo OpenSpec, ADR, C4 e invariantes do sistema (INV)",
    "Registro de rotas HTTP e desvios em relação ao código", "Fontes indexadas, busca híbrida e importação",
    "Zonas de contexto privadas, confirmadas e derivadas", "ondas causais de execução · V — trocar lente", "busca unificada em docs, zonas e RAG · V — trocar lente",
  ],
  "zh-CN": [
    "全景域", "全景域透镜", "透镜视图", "工作切片", "架构 / 目录 / INV", "波次", "契约与知识",
    "C4 分层", "与 INV", "HTTP 契约", "和", "分区",
    "C4 → ADR → OpenSpec 分层与 ADR 覆盖率", "OpenSpec、ADR、C4 目录与系统不变量 (INV)",
    "HTTP 路由契约与快照漂移检查", "索引源、混合检索与知识导入",
    "私有、已确认与派生上下文分区", "因果执行波次 · V — 切换透镜", "文档、分区与 RAG 统一搜索 · V — 切换透镜",
  ],
};

function getTerritoryCopy(locale: Locale): TerritoryCopy {
  const c = RAW_TERRITORY_COPY[locale] ?? RAW_TERRITORY_COPY.en;
  return {
    title: c[0], lensesAria: c[1], subViewsAria: c[2],
    lenses: { work: c[3], architecture: c[4], waves: c[5], contracts: c[6] },
    subLayers: c[7], subCatalogSuffix: c[8], subHttp: c[9], subRagJoin: c[10], subZones: c[11],
    desc: { layers: c[12], catalog: c[13], http: c[14], rag: c[15], zones: c[16] },
    hintWaves: c[17], hintKnowledge: c[18],
  };
}

export interface TerritoryViewState {
  lens: TerritoryLens;
  archView: TerritoryArchitectureView;
  contractsView: TerritoryContractsView;
}

export function territoryModeKey(mode: TerritoryOverlayMode): string {
  return mode.kind === "knowledge" ? `knowledge:${mode.tab}` : "graph";
}

export function resolveTerritoryStateFromMode(mode: TerritoryOverlayMode): TerritoryViewState {
  if (mode.kind === "graph") return { lens: "work", archView: "layers", contractsView: "http" };
  if (mode.tab === "rag" || mode.tab === "zones") {
    return { lens: "contracts", archView: "catalog", contractsView: mode.tab };
  }
  return { lens: "architecture", archView: "catalog", contractsView: "http" };
}

export function resolveOverlayModeFromTerritory(state: TerritoryViewState): TerritoryOverlayMode {
  if (state.lens === "architecture" && state.archView === "catalog") {
    return { kind: "knowledge", tab: "catalog" };
  }
  if (state.lens === "contracts" && (state.contractsView === "rag" || state.contractsView === "zones")) {
    return { kind: "knowledge", tab: state.contractsView };
  }
  return { kind: "graph" };
}

export function nextTerritoryLens(current: TerritoryLens): TerritoryLens {
  const idx = TERRITORY_LENSES.indexOf(current);
  return TERRITORY_LENSES[(idx + 1) % TERRITORY_LENSES.length];
}

export interface TerritoryOverlayProps {
  open: boolean;
  mode: TerritoryOverlayMode;
  graph: RealityGraph;
  sheets: DeskSheet[];
  focusedSheetId: string;
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  specs?: readonly KnowledgeSpecDocument[] | null;
  isLive: boolean;
  openDocIds?: string[];
  lens?: GraphLens;
  embedded?: boolean;
  onClose: () => void;
  onSwitchMode?: (next: TerritoryOverlayMode) => void;
  onSelectNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenEntity: (code: string) => void;
  onOpenDoc: (docQuery: string) => void;
  onOpenFile?: (filePath: string) => void;
}

function TerritoryLensTabs({
  id, lens, copy, onSelectLens,
}: {
  id: string; lens: TerritoryLens; copy: TerritoryCopy; onSelectLens: (next: TerritoryLens) => void;
}) {
  const onKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    const current = TERRITORY_LENSES.indexOf(lens);
    const nextIdx = {
      ArrowLeft: (current + TERRITORY_LENSES.length - 1) % TERRITORY_LENSES.length,
      ArrowRight: (current + 1) % TERRITORY_LENSES.length,
      Home: 0,
      End: TERRITORY_LENSES.length - 1,
    }[event.key];
    if (typeof nextIdx !== "number") return;
    event.preventDefault();
    event.stopPropagation();
    onSelectLens(TERRITORY_LENSES[nextIdx]);
    event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]')[nextIdx]?.focus();
  };

  return (
    <SegmentedTrack
      role="tablist" aria-label={copy.lensesAria} title={`${copy.lensesAria} (V)`}
      data-territory-lens-tabs="true" onKeyDown={onKeyDown}
    >
      {TERRITORY_LENSES.map((item) => (
        <SegmentedItem
          key={item} id={`${id}-${item}`} role="tab" tabIndex={lens === item ? 0 : -1}
          active={lens === item} aria-selected={lens === item} aria-controls={`${id}-panel`}
          data-territory-lens={item} onClick={() => onSelectLens(item)}
        >
          {copy.lenses[item]}
        </SegmentedItem>
      ))}
    </SegmentedTrack>
  );
}

function TerritorySubViewBar({
  state, copy, onSelectArchView, onSelectContractsView,
}: {
  state: TerritoryViewState; copy: TerritoryCopy;
  onSelectArchView: (next: TerritoryArchitectureView) => void;
  onSelectContractsView: (next: TerritoryContractsView) => void;
}) {
  const tr = useT();
  if (state.lens === "architecture") {
    return (
      <OverlaySubBar data-territory-subbar="architecture" onClick={(e) => e.stopPropagation()}>
        <SegmentedTrack role="group" aria-label={copy.subViewsAria} data-territory-subtabs="architecture">
          <SegmentedItem active={state.archView === "layers"} aria-pressed={state.archView === "layers"} data-territory-subview="layers" onClick={() => onSelectArchView("layers")}>
            <Network className="size-3 text-l2-fg" /><span>{copy.subLayers}</span>
          </SegmentedItem>
          <SegmentedItem active={state.archView === "catalog"} aria-pressed={state.archView === "catalog"} data-territory-subview="catalog" onClick={() => onSelectArchView("catalog")}>
            <BookOpen className="size-3 text-l1-fg" /><span>{`${tr("knowledge.catalog")} ${copy.subCatalogSuffix}`}</span>
          </SegmentedItem>
        </SegmentedTrack>
        <span className="hidden sm:inline truncate text-[11px] text-muted-foreground">{copy.desc[state.archView]}</span>
      </OverlaySubBar>
    );
  }
  if (state.lens === "contracts") {
    return (
      <OverlaySubBar data-territory-subbar="contracts" onClick={(e) => e.stopPropagation()}>
        <SegmentedTrack role="group" aria-label={copy.subViewsAria} data-territory-subtabs="contracts">
          <SegmentedItem active={state.contractsView === "http"} aria-pressed={state.contractsView === "http"} data-territory-subview="http" onClick={() => onSelectContractsView("http")}>
            <Globe className="size-3 text-l2-fg" /><span>{copy.subHttp}</span>
          </SegmentedItem>
          <SegmentedItem active={state.contractsView === "rag"} aria-pressed={state.contractsView === "rag"} data-territory-subview="rag" onClick={() => onSelectContractsView("rag")}>
            <Database className="size-3 text-l1-fg" /><span>{`${tr("rag.sourcesHeading")}${copy.subRagJoin}RAG`}</span>
          </SegmentedItem>
          <SegmentedItem active={state.contractsView === "zones"} aria-pressed={state.contractsView === "zones"} data-territory-subview="zones" onClick={() => onSelectContractsView("zones")}>
            <Layers className="size-3 text-l3-fg" /><span>{copy.subZones}</span>
          </SegmentedItem>
        </SegmentedTrack>
        <span className="hidden sm:inline truncate text-[11px] text-muted-foreground">{copy.desc[state.contractsView]}</span>
      </OverlaySubBar>
    );
  }
  return null;
}

function useTerritoryStateSync(
  mode: TerritoryOverlayMode,
  onSwitchMode: ((next: TerritoryOverlayMode) => void) | undefined,
) {
  const [state, setState] = React.useState<TerritoryViewState>(() => resolveTerritoryStateFromMode(mode));
  const stateRef = React.useRef(state);
  stateRef.current = state;
  const propModeKey = territoryModeKey(mode);
  const prevPropModeKeyRef = React.useRef(propModeKey);
  const pendingSyncedKeyRef = React.useRef<string | null>(null);

  React.useEffect(() => {
    if (propModeKey === prevPropModeKeyRef.current) return;
    prevPropModeKeyRef.current = propModeKey;
    if (propModeKey === pendingSyncedKeyRef.current) {
      pendingSyncedKeyRef.current = null;
      return;
    }
    pendingSyncedKeyRef.current = null;
    const next = resolveTerritoryStateFromMode(mode);
    stateRef.current = next;
    setState(next);
  }, [propModeKey, mode]);

  const applyState = React.useCallback(
    (updater: (prev: TerritoryViewState) => TerritoryViewState) => {
      const next = updater(stateRef.current);
      stateRef.current = next;
      setState(next);
      const nextOverlayMode = resolveOverlayModeFromTerritory(next);
      const nextKey = territoryModeKey(nextOverlayMode);
      if (nextKey !== prevPropModeKeyRef.current) {
        pendingSyncedKeyRef.current = nextKey;
        onSwitchMode?.(nextOverlayMode);
      } else {
        pendingSyncedKeyRef.current = null;
      }
    },
    [onSwitchMode],
  );

  return { state, applyState };
}

function useTerritoryHotkeys({
  open, embedded, hasGraphBody, state, applyState, onClose,
}: {
  open: boolean; embedded: boolean; hasGraphBody: boolean; state: TerritoryViewState;
  applyState: (updater: (prev: TerritoryViewState) => TerritoryViewState) => void;
  onClose: () => void;
}) {
  useDeskHotkeys(
    "v",
    (event) => {
      event.preventDefault();
      applyState((prev) => ({ ...prev, lens: nextTerritoryLens(prev.lens) }));
    },
    { enabled: open },
  );

  useDeskHotkeys(
    "b",
    (event) => {
      event.preventDefault();
      if (state.lens === "architecture" && state.archView === "catalog") { onClose(); return; }
      applyState((prev) => ({ ...prev, lens: "architecture", archView: "catalog" }));
    },
    { enabled: open && !embedded },
  );

  useDeskHotkeys(
    "g",
    (event) => {
      event.preventDefault();
      if (state.lens === "work") { onClose(); return; }
      applyState((prev) => ({ ...prev, lens: "work" }));
    },
    { enabled: open && !embedded },
  );

  React.useEffect(() => {
    if (!open || embedded || hasGraphBody || typeof window === "undefined") return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.repeat || event.key !== "Escape") return;
      if (typeof document !== "undefined" && typeof document.querySelector === "function") {
        if (document.querySelector('[data-slot="dialog-content"], [data-popup-open], [role="menu"]')) return;
      }
      event.preventDefault();
      event.stopPropagation();
      onClose();
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [open, embedded, hasGraphBody, onClose]);
}

function resolveGraphViewMode(state: TerritoryViewState): GraphViewMode | null {
  if (state.lens === "work") return "horizon";
  if (state.lens === "architecture" && state.archView === "layers") return "layers";
  if (state.lens === "waves") return "waves";
  return null;
}

function resolveActiveSubView(state: TerritoryViewState): string {
  if (state.lens === "work") return "horizon";
  if (state.lens === "architecture") return state.archView;
  if (state.lens === "waves") return "waves";
  return state.contractsView;
}

function renderTerritoryMeta(
  state: TerritoryViewState,
  metrics: GraphOverlayMetrics,
  docsCount: number,
  entitiesCount: number,
  tr: ReturnType<typeof useT>,
): React.ReactNode {
  const pill = "rounded-md bg-surface-subtle px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground tabular-nums";
  if (state.lens === "work" || (state.lens === "architecture" && state.archView === "layers")) {
    return (
      <span className={pill}>
        {metrics.nodeCount} · {metrics.edgeCount}
        {metrics.hiddenArchiveCount > 0 ? tr("graph.hiddenArchive", { count: metrics.hiddenArchiveCount }) : ""}
      </span>
    );
  }
  if (state.lens === "waves") {
    return <span className={`inline-flex items-center gap-1 ${pill}`}><Waves className="size-3" />{entitiesCount}</span>;
  }
  if (state.lens === "contracts" && state.contractsView === "http") return <span className={pill}>HTTP</span>;
  return <span className={pill}>{docsCount}</span>;
}

function resolveTerritoryHint(
  state: TerritoryViewState,
  copy: TerritoryCopy,
  tr: ReturnType<typeof useT>,
): string {
  if (state.lens === "work" || (state.lens === "architecture" && state.archView === "layers")) {
    return tr("graph.hintDefault");
  }
  if (state.lens === "waves") return copy.hintWaves;
  if (state.lens === "contracts" && state.contractsView === "http") return tr("graph.hintHttp");
  return copy.hintKnowledge;
}

type TerritoryBodyProps = Pick<
  TerritoryOverlayProps,
  "open" | "graph" | "sheets" | "focusedSheetId" | "entities" | "docs" | "specs" | "isLive" | "onClose" | "onSelectNode" | "onOpenEntity" | "onOpenDoc" | "onOpenFile"
> & {
  state: TerritoryViewState;
  activeGraphViewMode: GraphViewMode | null;
  resolvedOpenDocIds: string[];
  graphLens?: GraphLens;
  onGraphViewModeChange: (next: GraphViewMode) => void;
  onSceneMetricsChange: (metrics: GraphOverlayMetrics) => void;
};

function TerritoryOverlayBody({
  open, state, activeGraphViewMode, graph, sheets, focusedSheetId, entities, docs, specs,
  isLive, resolvedOpenDocIds, graphLens, onGraphViewModeChange, onSceneMetricsChange,
  onClose, onSelectNode, onOpenEntity, onOpenDoc, onOpenFile,
}: TerritoryBodyProps) {
  if (activeGraphViewMode !== null) {
    return (
      <GraphOverlay
        embedded hideHeader disableViewShortcut open={open} graph={graph} sheets={sheets}
        focusedSheetId={focusedSheetId} entities={entities} docs={docs} lens={graphLens}
        viewMode={activeGraphViewMode} onViewModeChange={onGraphViewModeChange}
        onSceneMetricsChange={onSceneMetricsChange} onClose={onClose}
        onSelectNode={onSelectNode} onOpenEntity={onOpenEntity}
      />
    );
  }
  if (state.lens === "contracts" && state.contractsView === "http") {
    return (
      <div
        data-territory-http-panel="true"
        onClick={(e) => e.stopPropagation()}
        className="flex min-h-0 flex-1 flex-col overflow-hidden bg-surface"
      >
        <HTTPRegistryPanel />
      </div>
    );
  }
  const knowledgeTab =
    state.lens === "architecture" && state.archView === "catalog"
      ? "catalog"
      : state.lens === "contracts" && (state.contractsView === "rag" || state.contractsView === "zones")
        ? state.contractsView
        : null;
  if (!knowledgeTab) return null;
  return (
    <KnowledgeNavigatorSheet
      layout="overlay" hideHeader controlledTab={knowledgeTab} docs={docs} specs={specs}
      isLive={isLive} openDocIds={resolvedOpenDocIds} onOpenDoc={onOpenDoc}
      onOpenFile={onOpenFile} onCloseSheet={onClose}
    />
  );
}

export function TerritoryOverlay({
  open, mode, graph, sheets, focusedSheetId, entities, docs, specs, isLive, openDocIds,
  lens: graphLens, embedded = false, onClose, onSwitchMode, onSelectNode, onOpenEntity,
  onOpenDoc, onOpenFile,
}: TerritoryOverlayProps) {
  const [locale] = useLocale();
  const tr = useT();
  const copy = getTerritoryCopy(locale);
  const tabsId = React.useId();
  const { state, applyState } = useTerritoryStateSync(mode, onSwitchMode);
  const [graphMetrics, setGraphMetrics] = React.useState<GraphOverlayMetrics>(() => ({
    nodeCount: graph.nodesById.size, edgeCount: graph.edgesById.size, hiddenArchiveCount: 0,
  }));

  const resolvedOpenDocIds = React.useMemo(
    () => openDocIds ?? sheets
      .filter((s): s is Extract<DeskSheet, { kind: "doc" }> => s.kind === "doc")
      .map((s) => s.docQuery),
    [openDocIds, sheets],
  );

  const activeGraphViewMode = resolveGraphViewMode(state);
  useTerritoryHotkeys({
    open, embedded, hasGraphBody: activeGraphViewMode !== null, state, applyState, onClose,
  });

  const handleGraphViewModeChange = React.useCallback((next: GraphViewMode) => {
    if (next === "horizon") applyState((prev) => ({ ...prev, lens: "work" }));
    else if (next === "layers") applyState((prev) => ({ ...prev, lens: "architecture", archView: "layers" }));
    else if (next === "waves") applyState((prev) => ({ ...prev, lens: "waves" }));
    else if (next === "http") applyState((prev) => ({ ...prev, lens: "contracts", contractsView: "http" }));
  }, [applyState]);

  const panel = (
    <div
      role="dialog" aria-modal="true" aria-label={copy.title}
      data-territory-overlay="true" data-territory-active-lens={state.lens}
      data-territory-active-subview={resolveActiveSubView(state)}
      onClick={(e) => e.stopPropagation()}
      className="flex h-full min-h-0 w-full flex-col overflow-hidden"
    >
      <OverlayHeader
        framed icon={<Compass className="size-4 text-l2-fg" />} title={copy.title}
        meta={renderTerritoryMeta(state, graphMetrics, docs.length, entities.length, tr)}
        hint={resolveTerritoryHint(state, copy, tr)}
        tabs={
          <TerritoryLensTabs
            id={tabsId} lens={state.lens} copy={copy}
            onSelectLens={(nextLens) => applyState((prev) => ({ ...prev, lens: nextLens }))}
          />
        }
        onClose={onClose}
      />
      <TerritorySubViewBar
        state={state} copy={copy}
        onSelectArchView={(archView) => applyState((prev) => ({ ...prev, lens: "architecture", archView }))}
        onSelectContractsView={(contractsView) => applyState((prev) => ({ ...prev, lens: "contracts", contractsView }))}
      />
      <div
        id={`${tabsId}-panel`} role="tabpanel" aria-labelledby={`${tabsId}-${state.lens}`}
        className="flex min-h-0 flex-1 flex-col overflow-hidden"
      >
        <TerritoryOverlayBody
          open={open} state={state} activeGraphViewMode={activeGraphViewMode} graph={graph}
          sheets={sheets} focusedSheetId={focusedSheetId} entities={entities} docs={docs}
          specs={specs} isLive={isLive} resolvedOpenDocIds={resolvedOpenDocIds}
          graphLens={graphLens} onGraphViewModeChange={handleGraphViewModeChange}
          onSceneMetricsChange={setGraphMetrics} onClose={onClose} onSelectNode={onSelectNode}
          onOpenEntity={onOpenEntity} onOpenDoc={onOpenDoc} onOpenFile={onOpenFile}
        />
      </div>
    </div>
  );

  if (embedded) return open ? panel : null;
  return (
    <AnimatePresence>
      {open && (
        <motion.div
          key="territory-overlay-backdrop" data-territory-overlay-backdrop="true"
          variants={OVERLAY_BACKDROP_VARIANTS} initial="hidden" animate="visible" exit="exit"
          onClick={onClose}
          className="fixed inset-0 z-50 flex items-center justify-center bg-canvas/85 backdrop-blur-md p-4 sm:p-6"
        >
          <motion.div
            key="territory-overlay-panel" variants={OVERLAY_PANEL_VARIANTS}
            initial="hidden" animate="visible" exit="exit" onClick={(e) => e.stopPropagation()}
            className="flex h-[min(88vh,860px)] w-[min(96vw,1440px)] flex-col"
          >
            <OverlaySurface>{panel}</OverlaySurface>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}

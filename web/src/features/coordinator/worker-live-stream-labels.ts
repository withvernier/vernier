import type {
  LiveStreamEventKind,
  LiveStreamTopology,
  WorkspaceMode,
} from "@/api/desk/live-stream";
import type { Locale } from "@/lib/i18n";

export type LiveStreamFilterTab = "all" | "checkpoints" | "writes" | "alerts";

export interface WorkerLiveStreamLabels {
  panelTitle: string;
  expandLabel: string;
  collapseLabel: string;
  modeLabels: Record<WorkspaceMode, string>;
  topologyLabels: Record<LiveStreamTopology, string>;
  filters: Record<LiveStreamFilterTab, string>;
  eventKinds: Record<LiveStreamEventKind, string>;
  checkpointsHeading: string;
  checkpointsCount: (n: number) => string;
  alertsCount: (n: number) => string;
  eventsCount: (n: number) => string;
  holdBadge: string;
  taintBadge: string;
  criticalBadge: string;
  sanitizedBadge: string;
  redactedBadge: string;
  a0InvalidatedBadge: string;
  openTreeDiff: string;
  closeTreeDiff: string;
  loadingDiff: string;
  diffLoadError: string;
  emptyEvents: string;
  emptyDiff: string;
  accessDenied: string;
  loadError: string;
  phaseLabel: string;
}

const EN_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "Worker live stream",
  expandLabel: "Show stream",
  collapseLabel: "Hide stream",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "Local", c1_remote: "Remote C1" },
  filters: { all: "All", checkpoints: "Checkpoints", writes: "Writes", alerts: "Alerts" },
  eventKinds: {
    mode_phase: "Mode & phase",
    tool_call: "Tool",
    write_blob: "Write",
    checkpoint: "Checkpoint",
    lease_state: "Lease",
    turning_point: "Turning point",
  },
  checkpointsHeading: "Tree checkpoints",
  checkpointsCount: (n) => `${n} ckpt`,
  alertsCount: (n) => `${n} alerts`,
  eventsCount: (n) => `${n} events`,
  holdBadge: "Hold",
  taintBadge: "Tainted",
  criticalBadge: "Critical",
  sanitizedBadge: "Sanitized",
  redactedBadge: "Redacted",
  a0InvalidatedBadge: "A0 invalidated",
  openTreeDiff: "tree..tree diff",
  closeTreeDiff: "Hide diff",
  loadingDiff: "Loading checkpoint diff…",
  diffLoadError: "Failed to load tree..tree diff.",
  emptyEvents: "No structured events for this filter yet.",
  emptyDiff: "No textual changes between these trees.",
  accessDenied: "Operator access is required to view worker live stream.",
  loadError: "Could not load worker live stream.",
  phaseLabel: "Phase",
};

const RU_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "Live-стрим воркера",
  expandLabel: "Развернуть стрим",
  collapseLabel: "Свернуть стрим",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "Локальный", c1_remote: "Удалённый C1" },
  filters: { all: "Все", checkpoints: "Чекпоинты", writes: "Записи", alerts: "Сигналы" },
  eventKinds: {
    mode_phase: "Режим и фаза",
    tool_call: "Инструмент",
    write_blob: "Запись",
    checkpoint: "Чекпоинт",
    lease_state: "Lease",
    turning_point: "Поворотная точка",
  },
  checkpointsHeading: "Чекпоинты tree..tree",
  checkpointsCount: (n) => `${n} чекп.`,
  alertsCount: (n) => `${n} сигн.`,
  eventsCount: (n) => `${n} соб.`,
  holdBadge: "Hold",
  taintBadge: "Taint",
  criticalBadge: "Критично",
  sanitizedBadge: "Санитизировано",
  redactedBadge: "Скрыто",
  a0InvalidatedBadge: "A0 сброшен",
  openTreeDiff: "дифф tree..tree",
  closeTreeDiff: "Скрыть дифф",
  loadingDiff: "Загрузка диффа чекпоинта…",
  diffLoadError: "Не удалось загрузить дифф tree..tree.",
  emptyEvents: "Нет структурированных событий по выбранному фильтру.",
  emptyDiff: "Текстовых изменений между этими деревьями нет.",
  accessDenied: "Для просмотра live-стрима воркера требуются права оператора.",
  loadError: "Не удалось загрузить live-стрим воркера.",
  phaseLabel: "Фаза",
};

const ZH_CN_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "工作节点实时流",
  expandLabel: "展开实时流",
  collapseLabel: "收起实时流",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "本地", c1_remote: "远程 C1" },
  filters: { all: "全部", checkpoints: "检查点", writes: "写入", alerts: "告警" },
  eventKinds: {
    mode_phase: "模式与阶段",
    tool_call: "工具",
    write_blob: "写入",
    checkpoint: "检查点",
    lease_state: "租约",
    turning_point: "转折点",
  },
  checkpointsHeading: "树检查点",
  checkpointsCount: (n) => `${n} 检查点`,
  alertsCount: (n) => `${n} 告警`,
  eventsCount: (n) => `${n} 事件`,
  holdBadge: "暂停",
  taintBadge: "污染",
  criticalBadge: "关键",
  sanitizedBadge: "已净化",
  redactedBadge: "已脱敏",
  a0InvalidatedBadge: "A0 已失效",
  openTreeDiff: "tree..tree 差异",
  closeTreeDiff: "隐藏差异",
  loadingDiff: "正在加载检查点差异…",
  diffLoadError: "无法加载 tree..tree 差异。",
  emptyEvents: "当前筛选条件下暂无结构化事件。",
  emptyDiff: "这两个树之间没有文本变更。",
  accessDenied: "需要操作员权限才能查看工作节点实时流。",
  loadError: "无法加载工作节点实时流。",
  phaseLabel: "阶段",
};

const JA_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "ワーカーライブストリーム",
  expandLabel: "ストリームを展開",
  collapseLabel: "ストリームを閉じる",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "ローカル", c1_remote: "リモート C1" },
  filters: { all: "すべて", checkpoints: "チェックポイント", writes: "書き込み", alerts: "警告" },
  eventKinds: {
    mode_phase: "モード・フェーズ",
    tool_call: "ツール",
    write_blob: "書き込み",
    checkpoint: "チェックポイント",
    lease_state: "リース",
    turning_point: "転換点",
  },
  checkpointsHeading: "ツリーチェックポイント",
  checkpointsCount: (n) => `${n} 件`,
  alertsCount: (n) => `${n} 警告`,
  eventsCount: (n) => `${n} イベント`,
  holdBadge: "保留",
  taintBadge: "汚染",
  criticalBadge: "重要",
  sanitizedBadge: "無害化済",
  redactedBadge: "秘匿済",
  a0InvalidatedBadge: "A0 無効化",
  openTreeDiff: "tree..tree 差分",
  closeTreeDiff: "差分を隠す",
  loadingDiff: "チェックポイント差分を読み込み中…",
  diffLoadError: "tree..tree 差分の読み込みに失敗しました。",
  emptyEvents: "このフィルタに一致する構造化イベントはありません。",
  emptyDiff: "ツリー間にテキスト差分はありません。",
  accessDenied: "ライブストリームの表示にはオペレーター権限が必要です。",
  loadError: "ワーカーライブストリームを読み込めませんでした。",
  phaseLabel: "フェーズ",
};

const DE_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "Worker-Livestream",
  expandLabel: "Stream anzeigen",
  collapseLabel: "Stream ausblenden",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "Lokal", c1_remote: "Remote C1" },
  filters: { all: "Alle", checkpoints: "Checkpoints", writes: "Schreibvorgänge", alerts: "Hinweise" },
  eventKinds: {
    mode_phase: "Modus & Phase",
    tool_call: "Werkzeug",
    write_blob: "Schreibvorgang",
    checkpoint: "Checkpoint",
    lease_state: "Lease",
    turning_point: "Wendepunkt",
  },
  checkpointsHeading: "Tree-Checkpoints",
  checkpointsCount: (n) => `${n} Ckpt`,
  alertsCount: (n) => `${n} Hinweise`,
  eventsCount: (n) => `${n} Ereignisse`,
  holdBadge: "Hold",
  taintBadge: "Tainted",
  criticalBadge: "Kritisch",
  sanitizedBadge: "Bereinigt",
  redactedBadge: "Geschwärzt",
  a0InvalidatedBadge: "A0 ungültig",
  openTreeDiff: "tree..tree Diff",
  closeTreeDiff: "Diff schließen",
  loadingDiff: "Checkpoint-Diff wird geladen…",
  diffLoadError: "tree..tree Diff konnte nicht geladen werden.",
  emptyEvents: "Noch keine strukturierten Ereignisse für diesen Filter.",
  emptyDiff: "Keine Textänderungen zwischen diesen Bäumen.",
  accessDenied: "Operator-Berechtigung für den Worker-Livestream erforderlich.",
  loadError: "Worker-Livestream konnte nicht geladen werden.",
  phaseLabel: "Phase",
};

const ES_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "Flujo en vivo del worker",
  expandLabel: "Mostrar flujo",
  collapseLabel: "Ocultar flujo",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "Local", c1_remote: "Remoto C1" },
  filters: { all: "Todos", checkpoints: "Checkpoints", writes: "Escrituras", alerts: "Alertas" },
  eventKinds: {
    mode_phase: "Modo y fase",
    tool_call: "Herramienta",
    write_blob: "Escritura",
    checkpoint: "Checkpoint",
    lease_state: "Lease",
    turning_point: "Punto de giro",
  },
  checkpointsHeading: "Checkpoints de árbol",
  checkpointsCount: (n) => `${n} ckpt`,
  alertsCount: (n) => `${n} alertas`,
  eventsCount: (n) => `${n} eventos`,
  holdBadge: "En pausa",
  taintBadge: "Contaminado",
  criticalBadge: "Crítico",
  sanitizedBadge: "Saneado",
  redactedBadge: "Redactado",
  a0InvalidatedBadge: "A0 invalidado",
  openTreeDiff: "diff tree..tree",
  closeTreeDiff: "Ocultar diff",
  loadingDiff: "Cargando diff del checkpoint…",
  diffLoadError: "No se pudo cargar el diff tree..tree.",
  emptyEvents: "Aún no hay eventos estructurados para este filtro.",
  emptyDiff: "No hay cambios textuales entre estos árboles.",
  accessDenied: "Se requiere acceso de operador para ver el flujo en vivo.",
  loadError: "No se pudo cargar el flujo en vivo del worker.",
  phaseLabel: "Fase",
};

const FR_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "Flux en direct du worker",
  expandLabel: "Afficher le flux",
  collapseLabel: "Masquer le flux",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "Local", c1_remote: "Distant C1" },
  filters: { all: "Tous", checkpoints: "Points d'étape", writes: "Écritures", alerts: "Alertes" },
  eventKinds: {
    mode_phase: "Mode & phase",
    tool_call: "Outil",
    write_blob: "Écriture",
    checkpoint: "Point d'étape",
    lease_state: "Bail",
    turning_point: "Point charnière",
  },
  checkpointsHeading: "Points d'étape d'arbre",
  checkpointsCount: (n) => `${n} étapes`,
  alertsCount: (n) => `${n} alertes`,
  eventsCount: (n) => `${n} événements`,
  holdBadge: "Pause",
  taintBadge: "Marqué",
  criticalBadge: "Critique",
  sanitizedBadge: "Assaini",
  redactedBadge: "Masqué",
  a0InvalidatedBadge: "A0 invalidé",
  openTreeDiff: "diff tree..tree",
  closeTreeDiff: "Masquer diff",
  loadingDiff: "Chargement du diff…",
  diffLoadError: "Échec du chargement du diff tree..tree.",
  emptyEvents: "Aucun événement structuré pour ce filtre.",
  emptyDiff: "Aucune modification textuelle entre ces arbres.",
  accessDenied: "Accès opérateur requis pour consulter le flux en direct.",
  loadError: "Impossible de charger le flux en direct du worker.",
  phaseLabel: "Phase",
};

const KO_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "워커 라이브 스트림",
  expandLabel: "스트림 펼치기",
  collapseLabel: "스트림 접기",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "로컬", c1_remote: "원격 C1" },
  filters: { all: "전체", checkpoints: "체크포인트", writes: "쓰기", alerts: "경고" },
  eventKinds: {
    mode_phase: "모드·단계",
    tool_call: "도구",
    write_blob: "쓰기",
    checkpoint: "체크포인트",
    lease_state: "리스",
    turning_point: "전환점",
  },
  checkpointsHeading: "트리 체크포인트",
  checkpointsCount: (n) => `${n} 체크포인트`,
  alertsCount: (n) => `${n} 경고`,
  eventsCount: (n) => `${n} 이벤트`,
  holdBadge: "보류",
  taintBadge: "오염",
  criticalBadge: "중요",
  sanitizedBadge: "정화됨",
  redactedBadge: "가림 처리",
  a0InvalidatedBadge: "A0 무효화",
  openTreeDiff: "tree..tree 비교",
  closeTreeDiff: "비교 닫기",
  loadingDiff: "체크포인트 비교 불러오는 중…",
  diffLoadError: "tree..tree 비교를 불러오지 못했습니다.",
  emptyEvents: "선택한 필터에 해당하는 구조화 이벤트가 없습니다.",
  emptyDiff: "두 트리 간 텍스트 변경 사항이 없습니다.",
  accessDenied: "워커 라이브 스트림을 보려면 운영자 권한이 필요합니다.",
  loadError: "워커 라이브 스트림을 불러오지 못했습니다.",
  phaseLabel: "단계",
};

const PT_BR_LABELS: WorkerLiveStreamLabels = {
  panelTitle: "Stream ao vivo do worker",
  expandLabel: "Mostrar stream",
  collapseLabel: "Ocultar stream",
  modeLabels: { pair_live_thread: "Pair / Live Thread", plan_waves: "Plan / Waves" },
  topologyLabels: { local: "Local", c1_remote: "Remoto C1" },
  filters: { all: "Todos", checkpoints: "Checkpoints", writes: "Escritas", alerts: "Alertas" },
  eventKinds: {
    mode_phase: "Modo e fase",
    tool_call: "Ferramenta",
    write_blob: "Escrita",
    checkpoint: "Checkpoint",
    lease_state: "Lease",
    turning_point: "Ponto de virada",
  },
  checkpointsHeading: "Checkpoints de árvore",
  checkpointsCount: (n) => `${n} ckpt`,
  alertsCount: (n) => `${n} alertas`,
  eventsCount: (n) => `${n} eventos`,
  holdBadge: "Pausa",
  taintBadge: "Contaminado",
  criticalBadge: "Crítico",
  sanitizedBadge: "Saneado",
  redactedBadge: "Ocultado",
  a0InvalidatedBadge: "A0 invalidado",
  openTreeDiff: "diff tree..tree",
  closeTreeDiff: "Ocultar diff",
  loadingDiff: "Carregando diff do checkpoint…",
  diffLoadError: "Falha ao carregar o diff tree..tree.",
  emptyEvents: "Ainda não há eventos estruturados para este filtro.",
  emptyDiff: "Nenhuma alteração textual entre essas árvores.",
  accessDenied: "Acesso de operador necessário para ver o stream ao vivo.",
  loadError: "Não foi possível carregar o stream ao vivo do worker.",
  phaseLabel: "Fase",
};

export const WORKER_LIVE_STREAM_LABELS: Record<Locale, WorkerLiveStreamLabels> = {
  en: EN_LABELS,
  ru: RU_LABELS,
  "zh-CN": ZH_CN_LABELS,
  ja: JA_LABELS,
  de: DE_LABELS,
  es: ES_LABELS,
  fr: FR_LABELS,
  ko: KO_LABELS,
  "pt-BR": PT_BR_LABELS,
};

export function getWorkerLiveStreamLabels(locale: Locale): WorkerLiveStreamLabels {
  return WORKER_LIVE_STREAM_LABELS[locale] ?? EN_LABELS;
}

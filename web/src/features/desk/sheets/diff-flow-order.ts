import type { Locale } from "@/lib/i18n/types";

export type DiffLayer = "contracts" | "domain" | "adapters" | "tests" | "other";
export type DiffOrderMode = "flow" | "alpha";
export type DiffFileLike = { filePath: string } | { path: string };

export interface OrderedDiffFile<T extends DiffFileLike = DiffFileLike> {
  file: T;
  path: string;
  layer: DiffLayer;
  group: string;
  isGenerated: boolean;
}

export interface DiffLayerSection<T extends DiffFileLike = DiffFileLike> {
  layer: DiffLayer;
  groups: { group: string; items: OrderedDiffFile<T>[] }[];
  totalFiles: number;
}

export interface IntentDriftReport {
  hasPlan: boolean;
  inPlan: string[];
  outOfPlan: string[];
  missingFromDiff: string[];
  highRiskOutOfPlan: string[];
  generatedNoiseCount: number;
}

export const DIFF_LAYER_ORDER: readonly DiffLayer[] = [
  "contracts",
  "domain",
  "adapters",
  "tests",
  "other",
] as const;

const LAYER_RANK: Record<DiffLayer, number> = {
  contracts: 0,
  domain: 1,
  adapters: 2,
  tests: 3,
  other: 4,
};

const GENERATED_NOISE_RE =
  /(\.sql\.go$|(^|\/)api\/generated\/|(^|\/)(bun\.lockb?|go\.sum|package-lock\.json|yarn\.lock|pnpm-lock\.yaml)$|\.min\.[^/]+$)/i;
const TEST_FILE_RE =
  /(_test\.(go|py|rs)$|(^|\/)test_[^/]+\.py$|\.(test|spec)\.[^/]+$|(^|\/)(tests|__tests__|e2e|web\/test|src\/test)\/)/i;
const TEST_SUFFIX_CASE_RE = /(Tests?\.(java|kt)|Tests\.swift)$/;
const CONTRACT_FILE_RE =
  /((^|\/)openspec\/|(^|\/)docs\/adr\/|(^|\/)openapi\.(json|ya?ml)$|\.(sql|proto|graphql|gql|avsc)$|(^|\/)schema\.prisma$|(^|\/)(api\/generated\/model|api\/v\d[^/]*|schemas|contracts|types|dto|model)\/)/i;
const DOMAIN_FILE_RE =
  /((^|\/)internal\/desk\/(orchestration|transaction|runtime)\/|(^|\/)internal\/(eval|spec|arch|gitcheck)\/|(^|\/)(domain|core|services?|usecases?|pkg)\/|(^|\/)src\/lib\/)/gi;
const ADAPTER_FILE_RE =
  /((^|\/)(cmd|handlers?|controllers?|adapters?|repositor(?:y|ies)|infra|cli|routes|components|pages|views|ui|macos|skills)\/|(^|\/)internal\/agentcli\/|(^|\/)internal\/desk\/api([/_.-]|$)|(^|\/)web\/src\/(features|styles)\/)/gi;
const SUBSYSTEM_CONTAINER_ROOTS = new Set([
  "src", "packages", "services", "apps", "crates", "cmd", "pkg", "libs", "modules",
]);
const HIGH_RISK_PREFIX_RE =
  /(^|\/)(openspec|docs\/adr|sql|migrations|\.github\/workflows)(\/|$)/i;
const HIGH_RISK_SEGMENT_RE =
  /(security|testguard|test_guard|test-guard|transaction)/i;
const HIGH_RISK_WORD_RE = /(^|[/_.-])(auth|eval)([/_.-]|$)/i;

export function normalizeDiffPath(raw: string): string {
  return raw
    .trim()
    .replace(/\\/g, "/")
    .replace(/^(\.\/)+/, "")
    .replace(/^\/+/, "");
}

export function getDiffFilePath(file: DiffFileLike): string {
  return "filePath" in file ? file.filePath : file.path;
}

export function isGeneratedNoise(filePath: string): boolean {
  return GENERATED_NOISE_RE.test(normalizeDiffPath(filePath));
}

export function isHighRiskPath(filePath: string): boolean {
  const normalized = normalizeDiffPath(filePath);
  return (
    HIGH_RISK_PREFIX_RE.test(normalized) ||
    HIGH_RISK_SEGMENT_RE.test(normalized) ||
    HIGH_RISK_WORD_RE.test(normalized)
  );
}

function lastMatchIndex(re: RegExp, value: string): number {
  let last = -1;
  for (const match of value.matchAll(re)) {
    if (match.index !== undefined) last = match.index;
  }
  return last;
}

export function classifyDiffLayer(filePath: string): DiffLayer {
  const path = normalizeDiffPath(filePath);
  if (TEST_FILE_RE.test(path) || TEST_SUFFIX_CASE_RE.test(path)) return "tests";
  if (CONTRACT_FILE_RE.test(path)) return "contracts";
  if (GENERATED_NOISE_RE.test(path)) return "other";
  const domainIdx = lastMatchIndex(DOMAIN_FILE_RE, path);
  const adapterIdx = lastMatchIndex(ADAPTER_FILE_RE, path);
  if (domainIdx >= 0 || adapterIdx >= 0) {
    return adapterIdx > domainIdx ? "adapters" : "domain";
  }
  return "other";
}

function detectInternalGroup(parts: readonly string[]): string {
  const [, second, third] = parts;
  if (second === "desk") {
    if (third?.startsWith("api")) return "desk/api";
    return parts.length >= 4 && third ? `desk/${third}` : "desk";
  }
  return parts.length >= 3 && second ? second : "internal";
}

function detectWebGroup(parts: readonly string[]): string {
  const [, second, third, fourth] = parts;
  if (second === "src" && third === "features" && fourth) return `web/${fourth}`;
  if (second === "src" && third) return `web/${third}`;
  return second === "test" ? "web/test" : "web";
}

export function detectSubsystemGroup(filePath: string): string {
  const path = normalizeDiffPath(filePath);
  if (!path) return "root";
  const parts = path.split("/");
  if (parts.length === 1) return "root";

  const [first, second] = parts;
  if (first === "docs") return second === "adr" ? "docs/adr" : "docs";
  if (first === "internal") return detectInternalGroup(parts);
  if (first === "web") return detectWebGroup(parts);
  if (SUBSYSTEM_CONTAINER_ROOTS.has(first) && parts.length >= 3 && second) {
    return `${first}/${second}`;
  }
  return first;
}

function compareLex(a: string, b: string): number {
  if (a < b) return -1;
  if (a > b) return 1;
  return 0;
}

export function orderDiffFiles<T extends DiffFileLike>(
  files: readonly T[],
  mode: DiffOrderMode = "flow",
): OrderedDiffFile<T>[] {
  const mapped: OrderedDiffFile<T>[] = files.map((file) => {
    const path = normalizeDiffPath(getDiffFilePath(file));
    return {
      file,
      path,
      layer: classifyDiffLayer(path),
      group: detectSubsystemGroup(path),
      isGenerated: isGeneratedNoise(path),
    };
  });

  if (mode === "alpha") {
    return mapped.sort((a, b) => compareLex(a.path, b.path));
  }

  return mapped.sort((a, b) => {
    const layerDiff = LAYER_RANK[a.layer] - LAYER_RANK[b.layer];
    if (layerDiff !== 0) return layerDiff;
    const groupDiff = compareLex(a.group, b.group);
    if (groupDiff !== 0) return groupDiff;
    return compareLex(a.path, b.path);
  });
}

export function groupOrderedDiffFiles<T extends DiffFileLike>(
  items: readonly OrderedDiffFile<T>[],
): DiffLayerSection<T>[] {
  const byLayer = new Map<DiffLayer, Map<string, OrderedDiffFile<T>[]>>();

  for (const item of items) {
    let groups = byLayer.get(item.layer);
    if (!groups) {
      groups = new Map();
      byLayer.set(item.layer, groups);
    }
    let list = groups.get(item.group);
    if (!list) {
      list = [];
      groups.set(item.group, list);
    }
    list.push(item);
  }

  const sections: DiffLayerSection<T>[] = [];
  for (const layer of DIFF_LAYER_ORDER) {
    const groups = byLayer.get(layer);
    if (!groups || groups.size === 0) continue;
    const groupList = [...groups.entries()].map(([group, groupItems]) => ({
      group,
      items: groupItems,
    }));
    const totalFiles = groupList.reduce((sum, g) => sum + g.items.length, 0);
    sections.push({ layer, groups: groupList, totalFiles });
  }
  return sections;
}

function globToRegExp(pattern: string): RegExp {
  let regex = "";
  for (let i = 0; i < pattern.length; i++) {
    const ch = pattern[i];
    if (ch === "*") {
      if (pattern[i + 1] === "*") {
        if (pattern[i + 2] === "/") {
          regex += "(?:.*/)?";
          i += 2;
        } else {
          regex += ".*";
          i += 1;
        }
      } else {
        regex += "[^/]*";
      }
    } else if (ch === "?") {
      regex += "[^/]";
    } else {
      regex += ch.replace(/[.+^${}()|[\]\\]/g, "\\$&");
    }
  }
  return new RegExp(`^${regex}$`);
}

function isGitSegment(segment: string): boolean {
  return segment.replace(/[ .]+$/, "").toLowerCase() === ".git";
}

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

function isValidPlannedRule(pattern: string): boolean {
  if (!pattern || pattern === "." || hasControlChars(pattern)) return false;
  const trimmed = pattern.endsWith("/") ? pattern.slice(0, -1) : pattern;
  if (!trimmed) return false;
  const segments = trimmed.split("/");
  return segments.every(
    (seg) => seg.trim() !== "" && seg !== "." && seg !== ".." && !isGitSegment(seg),
  );
}

export function matchesPlannedPath(filePath: string, rule: string): boolean {
  const fp = normalizeDiffPath(filePath);
  const pattern = normalizeDiffPath(rule);
  if (!fp || !pattern || !isValidPlannedRule(pattern)) return false;
  if (hasControlChars(fp) || fp.split("/").some((seg) => seg === "..")) return false;
  if (pattern.includes("*") || pattern.includes("?")) return globToRegExp(pattern).test(fp);
  if (pattern.endsWith("/")) return fp.startsWith(pattern);
  return fp === pattern;
}

function dedupeNormalized(paths: readonly string[]): string[] {
  const seen = new Set<string>();
  const result: string[] = [];
  for (const raw of paths) {
    const clean = normalizeDiffPath(raw);
    if (!clean || seen.has(clean)) continue;
    seen.add(clean);
    result.push(clean);
  }
  return result;
}

export function analyzeIntentDrift(
  diffPaths: readonly string[],
  plannedPaths: readonly string[],
  serverOutside?: readonly string[],
): IntentDriftReport {
  const normalizedDiff = dedupeNormalized(diffPaths);
  const normalizedPlan = dedupeNormalized(plannedPaths);
  const generatedNoiseCount = normalizedDiff.filter(isGeneratedNoise).length;

  if (serverOutside !== undefined) {
    const outOfPlan = dedupeNormalized(serverOutside);
    const outOfPlanSet = new Set(outOfPlan);
    const inPlan = normalizedDiff.filter((fp) => !outOfPlanSet.has(fp));
    const missingFromDiff = normalizedPlan.filter(
      (pattern) => !normalizedDiff.some((fp) => matchesPlannedPath(fp, pattern)),
    );
    const highRiskOutOfPlan = outOfPlan.filter(isHighRiskPath);
    return {
      hasPlan: true,
      inPlan,
      outOfPlan,
      missingFromDiff,
      highRiskOutOfPlan,
      generatedNoiseCount,
    };
  }

  if (normalizedPlan.length === 0) {
    return {
      hasPlan: false,
      inPlan: [],
      outOfPlan: [],
      missingFromDiff: [],
      highRiskOutOfPlan: [],
      generatedNoiseCount,
    };
  }

  const inPlan: string[] = [];
  const outOfPlan: string[] = [];
  for (const fp of normalizedDiff) {
    if (normalizedPlan.some((pattern) => matchesPlannedPath(fp, pattern))) {
      inPlan.push(fp);
    } else {
      outOfPlan.push(fp);
    }
  }

  const missingFromDiff = normalizedPlan.filter(
    (pattern) => !normalizedDiff.some((fp) => matchesPlannedPath(fp, pattern)),
  );
  const highRiskOutOfPlan = outOfPlan.filter(isHighRiskPath);

  return {
    hasPlan: true,
    inPlan,
    outOfPlan,
    missingFromDiff,
    highRiskOutOfPlan,
    generatedNoiseCount,
  };
}

export interface DiffFlowLabels {
  orderAriaLabel: string;
  orderFlow: string;
  orderAlpha: string;
  layers: Record<DiffLayer, string>;
  driftTitle: string;
  driftAligned: string;
  driftDetected: string;
  driftHighRisk: string;
  driftNoPlan: string;
  inPlan: string;
  outOfPlan: string;
  highRisk: string;
  missing: string;
  generated: string;
  hideGenerated: string;
  showGenerated: string;
  showOutOfPlan: string;
  hideOutOfPlan: string;
  missingHeading: string;
  jumpToFile: string;
  flowMapTitle: string;
  generatedHiddenNote: string;
}

export const DIFF_FLOW_LABELS: Record<Locale, DiffFlowLabels> = {
  en: {
    orderAriaLabel: "Diff file order",
    orderFlow: "By architecture",
    orderAlpha: "Alphabetical",
    layers: { contracts: "Contracts", domain: "Domain", adapters: "Adapters", tests: "Tests", other: "Other" },
    driftTitle: "Intent vs. Diff",
    driftAligned: "Aligned with plan",
    driftDetected: "Scope drift",
    driftHighRisk: "High-risk drift",
    driftNoPlan: "Layer overview",
    inPlan: "in plan",
    outOfPlan: "out of plan",
    highRisk: "high-risk",
    missing: "untouched",
    generated: "generated",
    hideGenerated: "Hide noise",
    showGenerated: "Show noise",
    showOutOfPlan: "Out-of-plan paths",
    hideOutOfPlan: "Hide paths",
    missingHeading: "Planned but untouched",
    jumpToFile: "Jump to file",
    flowMapTitle: "Review flow",
    generatedHiddenNote: "generated hidden",
  },
  ru: {
    orderAriaLabel: "Порядок файлов в диффе",
    orderFlow: "По архитектуре",
    orderAlpha: "По алфавиту",
    layers: { contracts: "Контракты", domain: "Домен", adapters: "Адаптеры", tests: "Тесты", other: "Прочее" },
    driftTitle: "План и дифф",
    driftAligned: "В рамках плана",
    driftDetected: "Отклонение от плана",
    driftHighRisk: "Критичное отклонение",
    driftNoPlan: "Сводка по слоям",
    inPlan: "в плане",
    outOfPlan: "вне плана",
    highRisk: "критичных",
    missing: "не затронуто",
    generated: "шум",
    hideGenerated: "Скрыть шум",
    showGenerated: "Показать шум",
    showOutOfPlan: "Внеплановые пути",
    hideOutOfPlan: "Скрыть пути",
    missingHeading: "Запланировано, нет в диффе",
    jumpToFile: "Перейти к файлу",
    flowMapTitle: "Маршрут ревью",
    generatedHiddenNote: "сгенерированных скрыто",
  },
  de: {
    orderAriaLabel: "Dateireihenfolge im Diff",
    orderFlow: "Nach Architektur",
    orderAlpha: "Alphabetisch",
    layers: { contracts: "Verträge", domain: "Domäne", adapters: "Adapter", tests: "Tests", other: "Sonstiges" },
    driftTitle: "Plan vs. Diff",
    driftAligned: "Im Plan",
    driftDetected: "Planabweichung",
    driftHighRisk: "Kritisches Drift",
    driftNoPlan: "Schichtenübersicht",
    inPlan: "im Plan",
    outOfPlan: "außerhalb",
    highRisk: "kritisch",
    missing: "unberührt",
    generated: "generiert",
    hideGenerated: "Rauschen ausblenden",
    showGenerated: "Rauschen zeigen",
    showOutOfPlan: "Pfade außerhalb",
    hideOutOfPlan: "Pfade ausblenden",
    missingHeading: "Geplant, nicht im Diff",
    jumpToFile: "Zur Datei springen",
    flowMapTitle: "Review-Reihenfolge",
    generatedHiddenNote: "generierte ausgeblendet",
  },
  es: {
    orderAriaLabel: "Orden de archivos del diff",
    orderFlow: "Por arquitectura",
    orderAlpha: "Alfabético",
    layers: { contracts: "Contratos", domain: "Dominio", adapters: "Adaptadores", tests: "Pruebas", other: "Otros" },
    driftTitle: "Plan vs. Diff",
    driftAligned: "Alineado al plan",
    driftDetected: "Desviación del plan",
    driftHighRisk: "Desviación crítica",
    driftNoPlan: "Resumen por capas",
    inPlan: "en plan",
    outOfPlan: "fuera de plan",
    highRisk: "críticos",
    missing: "sin tocar",
    generated: "generados",
    hideGenerated: "Ocultar ruido",
    showGenerated: "Mostrar ruido",
    showOutOfPlan: "Rutas fuera de plan",
    hideOutOfPlan: "Ocultar rutas",
    missingHeading: "Planeados sin cambios",
    jumpToFile: "Ir al archivo",
    flowMapTitle: "Flujo de revisión",
    generatedHiddenNote: "generados ocultos",
  },
  fr: {
    orderAriaLabel: "Ordre des fichiers du diff",
    orderFlow: "Par architecture",
    orderAlpha: "Alphabétique",
    layers: { contracts: "Contrats", domain: "Domaine", adapters: "Adaptateurs", tests: "Tests", other: "Autres" },
    driftTitle: "Plan vs Diff",
    driftAligned: "Conforme au plan",
    driftDetected: "Écart au plan",
    driftHighRisk: "Écart critique",
    driftNoPlan: "Vue par couches",
    inPlan: "dans le plan",
    outOfPlan: "hors plan",
    highRisk: "critiques",
    missing: "non touchés",
    generated: "générés",
    hideGenerated: "Masquer le bruit",
    showGenerated: "Afficher le bruit",
    showOutOfPlan: "Chemins hors plan",
    hideOutOfPlan: "Masquer les chemins",
    missingHeading: "Prévus mais absents",
    jumpToFile: "Aller au fichier",
    flowMapTitle: "Parcours de revue",
    generatedHiddenNote: "générés masqués",
  },
  ja: {
    orderAriaLabel: "差分の並び順",
    orderFlow: "アーキテクチャ順",
    orderAlpha: "アルファベット順",
    layers: { contracts: "コントラクト", domain: "ドメイン", adapters: "アダプター", tests: "テスト", other: "その他" },
    driftTitle: "計画と差分",
    driftAligned: "計画どおり",
    driftDetected: "スコープ逸脱",
    driftHighRisk: "高リスク逸脱",
    driftNoPlan: "レイヤー概要",
    inPlan: "計画内",
    outOfPlan: "計画外",
    highRisk: "高リスク",
    missing: "未変更",
    generated: "自動生成",
    hideGenerated: "ノイズを隠す",
    showGenerated: "ノイズを表示",
    showOutOfPlan: "計画外のパス",
    hideOutOfPlan: "パスを隠す",
    missingHeading: "計画済み・未変更",
    jumpToFile: "ファイルへ移動",
    flowMapTitle: "レビュー順序",
    generatedHiddenNote: "生成ファイルを非表示",
  },
  ko: {
    orderAriaLabel: "Diff 파일 정렬 순서",
    orderFlow: "아키텍처 순",
    orderAlpha: "알파벳 순",
    layers: { contracts: "계약", domain: "도메인", adapters: "어댑터", tests: "테스트", other: "기타" },
    driftTitle: "계획 vs Diff",
    driftAligned: "계획과 일치",
    driftDetected: "범위 이탈",
    driftHighRisk: "고위험 이탈",
    driftNoPlan: "레이어 요약",
    inPlan: "계획 내",
    outOfPlan: "계획 외",
    highRisk: "고위험",
    missing: "미변경",
    generated: "자동생성",
    hideGenerated: "노이즈 숨기기",
    showGenerated: "노이즈 표시",
    showOutOfPlan: "계획 외 경로",
    hideOutOfPlan: "경로 숨기기",
    missingHeading: "계획되었으나 미변경",
    jumpToFile: "파일로 이동",
    flowMapTitle: "리뷰 흐름",
    generatedHiddenNote: "생성 파일 숨김",
  },
  "pt-BR": {
    orderAriaLabel: "Ordem dos arquivos no diff",
    orderFlow: "Por arquitetura",
    orderAlpha: "Alfabética",
    layers: { contracts: "Contratos", domain: "Domínio", adapters: "Adaptadores", tests: "Testes", other: "Outros" },
    driftTitle: "Plano vs. Diff",
    driftAligned: "Alinhado ao plano",
    driftDetected: "Desvio do plano",
    driftHighRisk: "Desvio crítico",
    driftNoPlan: "Resumo por camadas",
    inPlan: "no plano",
    outOfPlan: "fora do plano",
    highRisk: "críticos",
    missing: "intocados",
    generated: "gerados",
    hideGenerated: "Ocultar ruído",
    showGenerated: "Mostrar ruído",
    showOutOfPlan: "Caminhos fora do plano",
    hideOutOfPlan: "Ocultar caminhos",
    missingHeading: "Planejados sem alterações",
    jumpToFile: "Ir para o arquivo",
    flowMapTitle: "Fluxo de revisão",
    generatedHiddenNote: "gerados ocultos",
  },
  "zh-CN": {
    orderAriaLabel: "差异文件排序",
    orderFlow: "按架构顺序",
    orderAlpha: "按字母顺序",
    layers: { contracts: "契约", domain: "领域", adapters: "适配器", tests: "测试", other: "其他" },
    driftTitle: "计划与差异",
    driftAligned: "符合计划",
    driftDetected: "范围偏离",
    driftHighRisk: "高风险偏离",
    driftNoPlan: "分层概览",
    inPlan: "计划内",
    outOfPlan: "计划外",
    highRisk: "高风险",
    missing: "未涉及",
    generated: "自动生成",
    hideGenerated: "隐藏噪音",
    showGenerated: "显示噪音",
    showOutOfPlan: "计划外路径",
    hideOutOfPlan: "隐藏路径",
    missingHeading: "已计划但未改动",
    jumpToFile: "跳转到文件",
    flowMapTitle: "审查路径",
    generatedHiddenNote: "个生成文件已隐藏",
  },
};

export function getDiffFlowLabels(locale: Locale): DiffFlowLabels {
  return DIFF_FLOW_LABELS[locale] ?? DIFF_FLOW_LABELS.en;
}

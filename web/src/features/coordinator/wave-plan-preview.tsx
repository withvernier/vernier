import {
  AlertTriangle, ArrowRight, Check, ChevronDown, ChevronRight, Copy,
  Layers, Play, Plus, ShieldCheck, Sparkles, Trash2,
} from "lucide-react";
import * as React from "react";
import { postWavePlan } from "@/api/generated/desk";
import type {
  WavePlanRequest as ApiWavePlanRequest,
  WavePlanResponse as ApiWavePlanResponse,
} from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { useClipboard } from "@/components/ui/use-clipboard";
import { type Locale, useLocale } from "@/lib/i18n";

export type WaveWorkerRole = "wave_worker" | "quarantine_spoke";
export type WaveOverlapKind = "exact" | "nested" | "glob";

export interface WavePlanWorkerInput {
  label?: string; holder?: string; role?: WaveWorkerRole;
  branch?: string; root?: string; allowed_paths: string[];
}
export interface WavePlanRequest {
  task_key?: string; part?: string; parent_scope?: string[];
  shared_boundaries?: string[]; workers: WavePlanWorkerInput[];
}
export interface WavePlanWorkerSummary {
  label: string; holder?: string; role: string;
  branch?: string; root?: string; allowed_paths: string[];
}
export interface WavePathOverlap {
  left_worker?: string; right_worker?: string; left_path?: string; right_path?: string;
  conflict?: string; worker_a?: string; worker_b?: string; path_a?: string; path_b?: string;
  kind: WaveOverlapKind;
}
export interface WavePlanResponse {
  task_key?: string; part?: string; workers: WavePlanWorkerSummary[];
  overlaps: WavePathOverlap[]; suggested_layers: string[][];
  recommend_sequential: boolean; reason?: string; package_coupling?: number;
  convention_block: string;
}
export interface WavePlanSeedWorker {
  label: string; role?: WaveWorkerRole; branch?: string; allowedPaths: string[];
}
export interface WavePlanPreviewProps {
  enabled: boolean; taskKey?: string; part?: string;
  activeWorkers?: WavePlanSeedWorker[];
  planWaveFn?: (req: WavePlanRequest) => Promise<WavePlanResponse>;
  initialWorkers?: WavePlanSeedWorker[];
  initialPlan?: WavePlanResponse | null;
}
export interface WavePlanCopy {
  triggerLabel: string; title: string; addWorker: string; fillFromActive: string;
  computePlan: string; computing: string; pathsPlaceholder: string; removeWorkerAria: string;
  layerPrefix: string; overlapsHeading: string; recommendSequential: string; safeParallel: string;
  packageCoupling: string; conventionHeading: string; copyConvention: string; copied: string; readOnly: string; emptyError: string;
}

const COPY_TUPLE = (
  triggerLabel: string, title: string, addWorker: string, fillFromActive: string,
  computePlan: string, computing: string, pathsPlaceholder: string, removeWorkerAria: string,
  layerPrefix: string, overlapsHeading: string, recommendSequential: string, safeParallel: string,
  packageCoupling: string, copyConvention: string, copied: string, readOnly: string, emptyError: string,
): WavePlanCopy => ({
  triggerLabel, title, addWorker, fillFromActive, computePlan, computing, pathsPlaceholder,
  removeWorkerAria, layerPrefix, overlapsHeading, recommendSequential, safeParallel,
  packageCoupling, conventionHeading: "Shared Convention Block", copyConvention, copied, readOnly, emptyError,
});

export const WAVE_PLAN_COPY: Record<Locale, WavePlanCopy> = {
  en: COPY_TUPLE(
    "Wave plan", "Wave Plan Preview", "Add worker", "Fill from active", "Calculate wave plan", "Calculating...",
    "paths (comma or newline separated)", "Remove worker", "Layer", "Path overlaps",
    "Sequential execution recommended", "Safe parallel launch", "Package coupling", "Copy", "Copied", "read-only",
    "Add at least one worker to calculate a wave plan.",
  ),
  ru: COPY_TUPLE(
    "План волны", "Предпросмотр плана волны", "Добавить воркера", "Заполнить из активных", "Рассчитать план волны", "Расчёт...",
    "пути через запятую или перенос строки", "Удалить воркера", "Слой", "Пересечения путей",
    "Рекомендуется последовательный запуск", "Безопасный параллельный запуск", "Связность пакетов", "Копировать", "Скопировано", "только чтение",
    "Добавьте хотя бы одного воркера для расчёта плана волны.",
  ),
  de: COPY_TUPLE(
    "Wellenplan", "Wellenplan-Vorschau", "Worker hinzufügen", "Aus aktiven füllen", "Wellenplan berechnen", "Berechne...",
    "Pfade (Komma oder Zeilenumbruch)", "Worker entfernen", "Ebene", "Pfadüberschneidungen",
    "Sequentielle Ausführung empfohlen", "Sicherer Parallelstart", "Paketkopplung", "Kopieren", "Kopiert", "schreibgeschützt",
    "Fügen Sie mindestens einen Worker hinzu.",
  ),
  es: COPY_TUPLE(
    "Plan de ola", "Vista previa del plan de ola", "Añadir worker", "Rellenar desde activos", "Calcular plan de ola", "Calculando...",
    "rutas (coma o salto de línea)", "Eliminar worker", "Capa", "Solapamientos de rutas",
    "Ejecución secuencial recomendada", "Inicio paralelo seguro", "Acoplamiento de paquetes", "Copiar", "Copiado", "solo lectura",
    "Añade al menos un worker para calcular el plan.",
  ),
  fr: COPY_TUPLE(
    "Plan de vague", "Aperçu du plan de vague", "Ajouter un worker", "Remplir depuis actifs", "Calculer le plan", "Calcul...",
    "chemins (virgule ou retour à la ligne)", "Supprimer le worker", "Couche", "Chevauchements de chemins",
    "Exécution séquentielle recommandée", "Lancement parallèle sûr", "Couplage de paquets", "Copier", "Copié", "lecture seule",
    "Ajoutez au moins un worker pour calculer le plan.",
  ),
  ja: COPY_TUPLE(
    "ウェーブ計画", "ウェーブ計画プレビュー", "ワーカーを追加", "実行中から入力", "ウェーブ計画を計算", "計算中...",
    "パス（カンマまたは改行区切り）", "ワーカーを削除", "レイヤー", "パスの競合",
    "順次実行を推奨", "安全な並列起動", "パッケージ結合度", "コピー", "コピー済み", "読み取り専用",
    "ワーカーを1つ以上追加してください。",
  ),
  ko: COPY_TUPLE(
    "웨이브 계획", "웨이브 계획 미리보기", "워커 추가", "활성 작업에서 채우기", "웨이브 계획 계산", "계산 중...",
    "경로 (쉼표 또는 줄바꿈 구분)", "워커 제거", "레이어", "경로 충돌",
    "순차 실행 권장", "안전한 병렬 실행", "패키지 결합도", "복사", "복사됨", "읽기 전용",
    "워커를 하나 이상 추가하세요.",
  ),
  "pt-BR": COPY_TUPLE(
    "Plano de onda", "Prévia do plano de onda", "Adicionar worker", "Preencher dos ativos", "Calcular plano de onda", "Calculando...",
    "caminhos (vírgula ou nova linha)", "Remover worker", "Camada", "Sobreposições de caminhos",
    "Execução sequencial recomendada", "Execução paralela segura", "Acoplamento de pacotes", "Copiar", "Copiado", "somente leitura",
    "Adicione pelo menos um worker para calcular o plano.",
  ),
  "zh-CN": COPY_TUPLE(
    "波次计划", "波次计划预览", "添加工作单元", "从活动任务填充", "计算波次计划", "计算中...",
    "路径（逗号或换行分隔）", "移除工作单元", "层级", "路径冲突",
    "建议顺序执行", "可安全并行启动", "包耦合度", "复制", "已复制", "只读",
    "请至少添加一个工作单元以计算波次计划。",
  ),
};

export const getWavePlanCopy = (locale: Locale): WavePlanCopy => WAVE_PLAN_COPY[locale] ?? WAVE_PLAN_COPY.en;

const GLOB_META_RE = /[*?[]/;
const foldPath = (p: string): string => p.normalize("NFC").toLowerCase();
const globLiteralPrefix = (p: string): string => { const idx = p.search(GLOB_META_RE); return idx >= 0 ? p.slice(0, idx) : p; };
const globBaseDir = (p: string): string => { const lit = globLiteralPrefix(p); const s = lit.lastIndexOf("/"); return s >= 0 ? lit.slice(0, s + 1) : ""; };

function normalizePath(raw: string): string {
  let p = raw.trim().replaceAll("\\", "/");
  while (p.startsWith("./")) p = p.slice(2);
  while (p.includes("//")) p = p.replaceAll("//", "/");
  return p;
}

function uniqueSorted(items: string[] | undefined, clean: (s: string) => string): string[] {
  const seen = new Set<string>();
  for (const raw of items ?? []) { const s = clean(raw); if (s) seen.add(s); }
  return Array.from(seen).sort();
}

function matchGlobSegment(pattern: string, value: string): boolean {
  let regex = "^";
  for (let i = 0; i < pattern.length; i += 1) {
    const ch = pattern[i];
    if (ch === "*") regex += "[^/]*";
    else if (ch === "?") regex += "[^/]";
    else if (ch === "[") {
      const end = pattern.indexOf("]", i + 1);
      if (end > i + 1) {
        const cls = pattern.slice(i, end + 1);
        if (cls === "[^]" || cls === "[!]") return false;
        regex += cls;
        i = end;
      } else {
        regex += "\\[";
      }
    } else regex += ch.replace(/[.+^${}()|\\]/g, "\\$&");
  }
  try {
    return new RegExp(`${regex}$`).test(value);
  } catch {
    return false;
  }
}

function globSegmentsOverlap(a: string, b: string): boolean {
  const aGlob = GLOB_META_RE.test(a);
  const bGlob = GLOB_META_RE.test(b);
  if (!aGlob && !bGlob) return a === b;
  if (aGlob && !bGlob) return matchGlobSegment(a, b);
  if (!aGlob && bGlob) return matchGlobSegment(b, a);
  const edge = (seg: string): [string, string] => {
    const first = seg.search(GLOB_META_RE);
    let last = first;
    for (let i = seg.length - 1; i >= first; i -= 1) {
      if ("*?]".includes(seg[i])) {
        last = i;
        break;
      }
    }
    return [seg.slice(0, first), seg.slice(last + 1)];
  };
  const [preA, sufA] = edge(a);
  const [preB, sufB] = edge(b);
  return (preA.startsWith(preB) || preB.startsWith(preA)) && (sufA.endsWith(sufB) || sufB.endsWith(sufA));
}

function globsOverlap(a: string, b: string): boolean {
  const pa = foldPath(a);
  const pb = foldPath(b);
  if (pa === pb) return true;
  const aSegs = pa.replace(/\/$/, "").split("/");
  const bSegs = pb.replace(/\/$/, "").split("/");
  const dp = Array.from({ length: aSegs.length + 1 }, () => Array.from({ length: bSegs.length + 1 }, () => false));
  dp[0][0] = true;
  for (let i = 0; i <= aSegs.length; i += 1) {
    for (let j = 0; j <= bSegs.length; j += 1) {
      if (i > 0 && aSegs[i - 1] === "**") dp[i][j] = dp[i][j] || dp[i - 1][j] || (j > 0 && dp[i][j - 1]);
      if (j > 0 && bSegs[j - 1] === "**") dp[i][j] = dp[i][j] || dp[i][j - 1] || (i > 0 && dp[i - 1][j]);
      if (i > 0 && j > 0 && dp[i - 1][j - 1] && globSegmentsOverlap(aSegs[i - 1], bSegs[j - 1])) dp[i][j] = true;
    }
  }
  return dp[aSegs.length][bSegs.length];
}

function globMatchesConcrete(pattern: string, target: string): boolean {
  const p = foldPath(pattern);
  const tgt = foldPath(target);
  if (!tgt.endsWith("/")) return globsOverlap(p, tgt);
  const pDir = globBaseDir(p);
  if (pDir === tgt || pDir.startsWith(tgt)) return true;
  if (!tgt.startsWith(pDir)) return false;
  if (p.includes("**")) return true;
  const pSegs = p.replace(/\/$/, "").split("/");
  const tSegs = tgt.replace(/\/$/, "").split("/");
  return pSegs.length >= tSegs.length && tSegs.every((seg, idx) => matchGlobSegment(pSegs[idx], seg));
}

function detectPathOverlap(a: string, b: string): { conflict: string; kind: WaveOverlapKind } | null {
  const aGlob = GLOB_META_RE.test(a);
  const bGlob = GLOB_META_RE.test(b);
  if (!aGlob && !bGlob) {
    const fa = foldPath(a);
    const fb = foldPath(b);
    if (fa === fb) return { conflict: a, kind: "exact" };
    if (fb.startsWith(fa.endsWith("/") ? fa : `${fa}/`)) return { conflict: b, kind: "nested" };
    if (fa.startsWith(fb.endsWith("/") ? fb : `${fb}/`)) return { conflict: a, kind: "nested" };
    return null;
  }
  if (aGlob && !bGlob) return globMatchesConcrete(a, b) ? { conflict: b, kind: "glob" } : null;
  if (!aGlob && bGlob) return globMatchesConcrete(b, a) ? { conflict: a, kind: "glob" } : null;
  if (!globsOverlap(a, b)) return null;
  const la = globLiteralPrefix(a).length;
  const lb = globLiteralPrefix(b).length;
  return { conflict: la !== lb ? (la > lb ? a : b) : a < b ? a : b, kind: "glob" };
}

function buildConventionBlock(req: WavePlanRequest, workers: WavePlanWorkerSummary[]): string {
  const lines = ["## Wave Shared Convention Block"];
  if (req.task_key?.trim()) lines.push(`- Task: ${req.task_key.trim()}`);
  if (req.part?.trim()) lines.push(`- Part: ${req.part.trim()}`);
  lines.push(`- Workers: ${workers.length}`, "", "### Worker Path Ownership");
  if (workers.length === 0) lines.push("(no workers assigned)");
  else {
    lines.push("| Worker | Role | Branch | Worktree | Allowed Paths |", "| --- | --- | --- | --- | --- |");
    for (const w of workers) {
      const cell = w.role !== "quarantine_spoke" && w.allowed_paths.length > 0 ? w.allowed_paths.join(", ") : "(read-only)";
      lines.push(`| ${w.label} | ${w.role} | ${w.branch || "-"} | ${w.root || "-"} | ${cell} |`);
    }
  }
  const parentScope = uniqueSorted(req.parent_scope, normalizePath);
  const shared = uniqueSorted(req.shared_boundaries, (s) => s.trim());
  lines.push("", "### Shared Architectural Boundaries");
  if (parentScope.length > 0) lines.push(`- Parent write scope: ${parentScope.join(", ")}`);
  lines.push(
    shared.length > 0 ? `- Shared read-only contracts: ${shared.join("; ")}` : "- Shared read-only contracts: all files outside your assigned row remain read-only.",
    "", "### Cross-Worker Isolation Rules",
    "- No cross-worker path intrusion: never modify files assigned to another worker above.",
    "- Treat out-of-scope paths as read-only context and report required changes instead of editing directly.",
  );
  return lines.join("\n");
}

function canonicalizeWorkers(inputs: WavePlanWorkerInput[]): WavePlanWorkerSummary[] {
  const normalized = inputs.map((w) => {
    const role: WaveWorkerRole = w.role === "quarantine_spoke" ? "quarantine_spoke" : "wave_worker";
    const holder = (w.label || w.holder || "").trim();
    return {
      holder, role, branch: (w.branch || "").trim(), root: (w.root || "").trim(),
      allowed_paths: role === "quarantine_spoke" ? [] : uniqueSorted(w.allowed_paths, normalizePath),
    };
  });
  normalized.sort(
    (a, b) =>
      a.holder.localeCompare(b.holder) || a.branch.localeCompare(b.branch) ||
      a.role.localeCompare(b.role) || a.allowed_paths.join("\0").localeCompare(b.allowed_paths.join("\0")),
  );
  const used = new Set<string>();
  return normalized.map((w, idx) => {
    const base = w.holder || `worker-${idx + 1}`;
    let label = base;
    for (let suffix = 2; used.has(label); suffix += 1) label = `${base}#${suffix}`;
    used.add(label);
    return {
      label, holder: w.holder || undefined, role: w.role,
      branch: w.branch || undefined, root: w.root || undefined, allowed_paths: w.allowed_paths,
    };
  });
}

function collectPairOverlaps(left: WavePlanWorkerSummary, right: WavePlanWorkerSummary): WavePathOverlap[] {
  const hits: WavePathOverlap[] = [];
  for (const lp of left.allowed_paths) {
    for (const rp of right.allowed_paths) {
      const hit = detectPathOverlap(lp, rp);
      if (!hit) continue;
      hits.push({
        left_worker: left.label, right_worker: right.label, left_path: lp, right_path: rp, conflict: hit.conflict,
        worker_a: left.label, worker_b: right.label, path_a: lp, path_b: rp, kind: hit.kind,
      });
    }
  }
  return hits;
}

export function computeLocalWavePlan(req: WavePlanRequest): WavePlanResponse {
  const workers = canonicalizeWorkers(req.workers);
  const overlaps: WavePathOverlap[] = [];
  const edges = new Map<number, Set<number>>();
  const seen = new Set<string>();
  for (let i = 0; i < workers.length; i += 1) {
    for (let j = i + 1; j < workers.length; j += 1) {
      for (const ov of collectPairOverlaps(workers[i], workers[j])) {
        if (!edges.has(i)) edges.set(i, new Set());
        if (!edges.has(j)) edges.set(j, new Set());
        edges.get(i)?.add(j);
        edges.get(j)?.add(i);
        const key = `${ov.left_worker}\0${ov.right_worker}\0${ov.left_path}\0${ov.right_path}\0${ov.kind}`;
        if (!seen.has(key)) { seen.add(key); overlaps.push(ov); }
      }
    }
  }
  const indexLayers: number[][] = [];
  for (let idx = 0; idx < workers.length; idx += 1) {
    const adj = edges.get(idx);
    const layerIdx = indexLayers.findIndex((layer) => !layer.some((m) => adj?.has(m)));
    if (layerIdx >= 0) indexLayers[layerIdx].push(idx);
    else indexLayers.push([idx]);
  }
  return {
    task_key: req.task_key?.trim() || undefined,
    part: req.part?.trim() || undefined,
    workers,
    overlaps,
    suggested_layers: indexLayers.map((layer) => layer.map((i) => workers[i].label)),
    recommend_sequential: overlaps.length > 0,
    convention_block: buildConventionBlock(req, workers),
  };
}

function toApiWavePlanRequest(req: WavePlanRequest): ApiWavePlanRequest {
  return {
    ...(req.task_key ? { task_key: req.task_key } : {}),
    ...(req.part ? { part: req.part } : {}),
    ...(req.parent_scope ? { parent_scope: req.parent_scope } : {}),
    ...(req.shared_boundaries ? { shared_boundaries: req.shared_boundaries } : {}),
    workers: req.workers.map((w) => ({
      holder: (w.holder || w.label || "").trim(), role: w.role ?? "wave_worker",
      branch: (w.branch ?? "").trim(), root: (w.root ?? "").trim(),
      base_sha: "", allowed_paths: w.allowed_paths,
    })),
  };
}

function normalizeApiWavePlanResponse(res: ApiWavePlanResponse): WavePlanResponse {
  return {
    task_key: res.task_key, part: res.part,
    workers: (res.workers ?? []).map((w) => ({
      label: w.label, holder: w.holder, role: w.role,
      branch: w.branch, root: w.root, allowed_paths: w.allowed_paths ?? [],
    })),
    overlaps: (res.overlaps ?? []).map((ov) => ({
      left_worker: ov.left_worker, right_worker: ov.right_worker,
      left_path: ov.left_path, right_path: ov.right_path, conflict: ov.conflict,
      kind: ov.kind === "exact" || ov.kind === "nested" ? ov.kind : "glob",
    })),
    suggested_layers: (res.suggested_layers ?? []).map((layer) => layer ?? []),
    recommend_sequential: res.recommend_sequential,
    reason: res.reason, package_coupling: res.package_coupling, convention_block: res.convention_block,
  };
}

async function resolveWavePlan(
  req: WavePlanRequest, enabled: boolean,
  planWaveFn?: (req: WavePlanRequest) => Promise<WavePlanResponse>,
): Promise<WavePlanResponse> {
  if (planWaveFn) return planWaveFn(req);
  if (enabled) return normalizeApiWavePlanResponse(await postWavePlan(toApiWavePlanRequest(req)));
  return computeLocalWavePlan(req);
}

interface DraftWorker { id: number; label: string; role: WaveWorkerRole; pathsText: string; }
const parsePathsInput = (raw: string): string[] => raw.split(/[,\n]+/).map((s) => s.trim()).filter(Boolean);
const seedsToDrafts = (seeds: WavePlanSeedWorker[]): DraftWorker[] =>
  seeds.map((w, idx) => ({ id: idx + 1, label: w.label, role: w.role ?? "wave_worker", pathsText: w.allowedPaths.join(", ") }));

function WaveDagLayers({ plan, copy }: { plan: WavePlanResponse; copy: WavePlanCopy }) {
  const byLabel = new Map(plan.workers.map((w) => [w.label, w]));
  return (
    <div data-wave-dag-layers="true" className="flex flex-wrap items-stretch gap-2">
      {plan.suggested_layers.map((layer, layerIdx) => (
        <React.Fragment key={`layer-${layerIdx}`}>
          {layerIdx > 0 && <div className="flex items-center text-muted-foreground" aria-hidden="true"><ArrowRight className="size-3.5" /></div>}
          <div data-wave-layer={layerIdx + 1} className="min-w-[140px] flex-1 rounded-lg border border-border-subtle bg-surface p-2">
            <div className="mb-1.5 flex items-center justify-between gap-1.5">
              <span className="text-[10.5px] font-semibold uppercase tracking-[0.05em] text-muted-foreground">{copy.layerPrefix} {layerIdx + 1}</span>
              <Badge variant="outline" mono className="h-4 px-1 text-[10px]">{layer.length}</Badge>
            </div>
            <div className="space-y-1">
              {layer.map((label) => {
                const w = byLabel.get(label);
                return (
                  <div key={label} data-wave-layer-worker={label} className="rounded border border-border-subtle/80 bg-surface-subtle/40 px-2 py-1">
                    <div className="font-mono text-[11px] font-semibold text-foreground">{label}</div>
                    <div className="truncate font-mono text-[10px] text-muted-foreground">{w && w.allowed_paths.length > 0 ? w.allowed_paths.join(", ") : copy.readOnly}</div>
                  </div>
                );
              })}
            </div>
          </div>
        </React.Fragment>
      ))}
    </div>
  );
}

function WaveOverlapsList({ overlaps, copy }: { overlaps: WavePathOverlap[]; copy: WavePlanCopy }) {
  if (overlaps.length === 0) return null;
  return (
    <div data-wave-overlaps="true" className="space-y-1.5">
      <div className="text-[10.5px] font-semibold uppercase tracking-[0.05em] text-muted-foreground">
        {copy.overlapsHeading} ({overlaps.length})
      </div>
      <div className="space-y-1">
        {overlaps.map((ov, idx) => {
          const leftW = ov.left_worker ?? ov.worker_a ?? "";
          const rightW = ov.right_worker ?? ov.worker_b ?? "";
          const leftP = ov.left_path ?? ov.path_a ?? "";
          const rightP = ov.right_path ?? ov.path_b ?? "";
          return (
            <div key={`${leftW}-${rightW}-${idx}`} data-wave-overlap-kind={ov.kind} className="flex flex-wrap items-center gap-1.5 rounded-md border border-warning-border/70 bg-warning-bg/50 px-2 py-1 text-[11px]">
              <Badge variant={ov.kind === "exact" ? "danger" : "warning"} mono className="h-4 px-1.5 text-[10px]">{ov.kind}</Badge>
              <span className="font-mono font-semibold text-foreground">{leftW} / {rightW}</span>
              <span className="min-w-0 truncate font-mono text-[10.5px] text-muted-foreground">{leftP === rightP ? leftP : `${leftP} ↔ ${rightP}`}</span>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function WaveConventionSection({ conventionBlock, copy }: { conventionBlock: string; copy: WavePlanCopy }) {
  const [open, setOpen] = React.useState(false);
  const { copied, copy: copyText } = useClipboard(conventionBlock);
  if (!conventionBlock) return null;
  return (
    <div data-wave-convention-block="true" className="rounded-lg border border-border-subtle bg-surface">
      <div className="flex items-center justify-between gap-2 px-2.5 py-1.5">
        <button
          type="button" data-wave-convention-toggle="true" aria-expanded={open} onClick={() => setOpen((v) => !v)}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left text-[11px] font-medium text-foreground-secondary hover:text-foreground cursor-pointer"
        >
          {open ? <ChevronDown className="size-3.5 shrink-0" /> : <ChevronRight className="size-3.5 shrink-0" />}
          <span className="truncate">{copy.conventionHeading}</span>
        </button>
        <Button type="button" variant="ghost" size="xs" data-wave-convention-copy="true" onClick={() => void copyText()} className="h-6 px-1.5 text-[10.5px]">
          {copied ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
          <span>{copied ? copy.copied : copy.copyConvention}</span>
        </Button>
      </div>
      <SmoothCollapse open={open}>
        {open && <pre data-wave-convention-content="true" className="max-h-48 overflow-auto border-t border-border-subtle bg-surface-subtle/50 p-2.5 font-mono text-[10.5px] leading-relaxed text-foreground-secondary whitespace-pre-wrap">{conventionBlock}</pre>}
      </SmoothCollapse>
    </div>
  );
}

function WaveWorkerRow({
  draft, idx, canRemove, copy, onChange, onRemove,
}: {
  draft: DraftWorker; idx: number; canRemove: boolean; copy: WavePlanCopy;
  onChange: (patch: Partial<DraftWorker>) => void; onRemove: () => void;
}) {
  return (
    <div data-wave-worker-row={idx} className="flex items-start gap-1.5">
      <Input
        value={draft.label} placeholder={`worker-${idx + 1}`} onChange={(e) => onChange({ label: e.target.value })}
        className="h-7 w-28 shrink-0 px-2 font-mono text-[11px]"
      />
      <textarea
        rows={1} value={draft.pathsText} placeholder={copy.pathsPlaceholder} onChange={(e) => onChange({ pathsText: e.target.value })}
        className="min-h-7 min-w-0 flex-1 resize-y rounded-lg border border-border bg-surface px-2 py-1 font-mono text-[11px] text-foreground placeholder:text-muted-foreground/75 outline-none focus:border-border-strong"
      />
      {canRemove && (
        <Button type="button" variant="ghost" size="icon-sm" aria-label={copy.removeWorkerAria} data-wave-remove-worker={idx} onClick={onRemove} className="size-7 shrink-0 text-muted-foreground hover:text-danger-fg">
          <Trash2 className="size-3" />
        </Button>
      )}
    </div>
  );
}

export function WavePlanPreview({
  enabled, taskKey, part, activeWorkers = [], planWaveFn, initialWorkers, initialPlan = null,
}: WavePlanPreviewProps) {
  const [locale] = useLocale();
  const copy = getWavePlanCopy(locale);
  const [drafts, setDrafts] = React.useState<DraftWorker[]>(() => {
    if (initialWorkers && initialWorkers.length > 0) return seedsToDrafts(initialWorkers);
    if (activeWorkers.length > 0) return seedsToDrafts(activeWorkers);
    return [
      { id: 1, label: "worker-a", role: "wave_worker", pathsText: "" },
      { id: 2, label: "worker-b", role: "wave_worker", pathsText: "" },
    ];
  });
  const nextIdRef = React.useRef(drafts.length + 1);
  const [plan, setPlan] = React.useState<WavePlanResponse | null>(initialPlan);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);

  const handleCompute = async () => {
    if (drafts.length === 0) { setError(copy.emptyError); return; }
    setBusy(true);
    setError(null);
    const req: WavePlanRequest = {
      task_key: taskKey, part,
      workers: drafts.map((d) => ({
        label: d.label.trim() || undefined, holder: d.label.trim() || undefined,
        role: d.role, allowed_paths: parsePathsInput(d.pathsText),
      })),
    };
    try { setPlan(await resolveWavePlan(req, enabled, planWaveFn)); }
    catch (err) { setPlan(null); setError(err instanceof Error ? err.message : String(err)); }
    finally { setBusy(false); }
  };

  return (
    <div data-wave-plan-preview="true" className="space-y-2.5 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-foreground"><Layers className="size-3.5 text-info-fg" /><span>{copy.title}</span></div>
        <div className="flex flex-wrap items-center gap-1.5">
          {activeWorkers.length > 0 && (
            <Button type="button" variant="ghost" size="xs" data-wave-seed-active="true" className="h-6 px-2 text-[10.5px]" onClick={() => { setDrafts(seedsToDrafts(activeWorkers)); nextIdRef.current = activeWorkers.length + 1; }}>
              <Sparkles className="size-3" /><span>{copy.fillFromActive}</span>
            </Button>
          )}
          <Button type="button" variant="outline" size="xs" data-wave-add-worker="true" className="h-6 px-2 text-[10.5px]" onClick={() => { const id = nextIdRef.current++; setDrafts((cur) => [...cur, { id, label: `worker-${id}`, role: "wave_worker", pathsText: "" }]); }}>
            <Plus className="size-3" /><span>{copy.addWorker}</span>
          </Button>
          <Button type="button" variant="primary" size="xs" data-wave-compute="true" disabled={busy} onClick={() => void handleCompute()} className="h-6 px-2 text-[10.5px]">
            <Play className="size-3" /><span>{busy ? copy.computing : copy.computePlan}</span>
          </Button>
        </div>
      </div>

      <div className="space-y-1.5">
        {drafts.map((draft, idx) => (
          <WaveWorkerRow key={draft.id} draft={draft} idx={idx} canRemove={drafts.length > 1} copy={copy}
            onChange={(patch) => setDrafts((cur) => cur.map((w) => (w.id === draft.id ? { ...w, ...patch } : w)))}
            onRemove={() => setDrafts((cur) => cur.filter((w) => w.id !== draft.id))}
          />
        ))}
      </div>

      {error && <div data-wave-plan-error="true" className="rounded-md border border-danger-border bg-danger-bg px-2.5 py-1.5 text-[11px] text-danger-fg">{error}</div>}

      {plan && (
        <div data-wave-plan-result="true" className="space-y-2.5 border-t border-border-subtle pt-2.5">
          <div className="flex flex-wrap items-center gap-2">
            {plan.recommend_sequential ? (
              <Badge variant={plan.overlaps.length > 0 ? "danger" : "warning"} data-wave-recommend-sequential="true" className="h-5 px-2 text-[11px]">
                <AlertTriangle className="size-3" /><span>{copy.recommendSequential}</span>
              </Badge>
            ) : (
              <Badge variant="success" data-wave-safe-parallel="true" className="h-5 px-2 text-[11px]">
                <ShieldCheck className="size-3" /><span>{copy.safeParallel}</span>
              </Badge>
            )}
            {typeof plan.package_coupling === "number" && plan.package_coupling > 0 && (
              <Badge variant="outline" mono data-wave-package-coupling={plan.package_coupling} className="h-5 px-2 text-[10.5px]">
                {copy.packageCoupling}: {Math.round(plan.package_coupling * 100)}%
              </Badge>
            )}
          </div>
          {plan.reason && (
            <p data-wave-plan-reason="true" className="text-[11px] text-muted-foreground">
              {plan.reason}
            </p>
          )}
          <WaveDagLayers plan={plan} copy={copy} />
          <WaveOverlapsList overlaps={plan.overlaps} copy={copy} />
          <WaveConventionSection conventionBlock={plan.convention_block} copy={copy} />
        </div>
      )}
    </div>
  );
}

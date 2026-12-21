import { AlertTriangle, Bug, ChevronDown, ChevronRight, Clock, ShieldAlert } from "lucide-react";
import * as React from "react";
import type { EntityDiffTarget } from "@/features/stream/stream-diff-pane";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { normalizeDiffPath } from "./diff-flow-order";
import {
  type DiffMutationMarker,
  type DiffMutationSummary,
  extractInlineMutationText,
  isMutationArtifact,
  parseMutationSummary,
} from "./diff-mutation-summary";
import {
  fetchReviewArtifactsBatch,
  fetchReviewArtifactText,
  normalizeRequestIds,
} from "./review-artifacts-model";

export interface DiffMutationLabels {
  bannerTitle: string;
  bannerAriaLabel: string;
  scoreLabel: string;
  killed: string;
  survived: string;
  timedOut: string;
  skipped: string;
  errored: string;
  incomplete: string;
  badgeSurvived: string;
  badgeTimeout: string;
  badgeError: string;
  showFindings: string;
  hideFindings: string;
  jumpToMutant: string;
}

export const DIFF_MUTATION_LABELS: Record<Locale, DiffMutationLabels> = {
  en: {
    bannerTitle: "Mutation gate",
    bannerAriaLabel: "Diff mutation testing summary",
    scoreLabel: "score",
    killed: "killed",
    survived: "survived",
    timedOut: "timeout",
    skipped: "skipped",
    errored: "errored",
    incomplete: "incomplete",
    badgeSurvived: "mutant survived",
    badgeTimeout: "mutant timeout",
    badgeError: "mutant error",
    showFindings: "Show mutants",
    hideFindings: "Hide mutants",
    jumpToMutant: "Jump to mutant line",
  },
  ru: {
    bannerTitle: "Мутационный гейт",
    bannerAriaLabel: "Сводка мутационного тестирования диффа",
    scoreLabel: "балл",
    killed: "убито",
    survived: "выжило",
    timedOut: "таймаут",
    skipped: "пропущено",
    errored: "ошибок",
    incomplete: "не завершён",
    badgeSurvived: "мутант выжил",
    badgeTimeout: "таймаут мутанта",
    badgeError: "ошибка мутанта",
    showFindings: "Показать мутантов",
    hideFindings: "Скрыть мутантов",
    jumpToMutant: "Перейти к строке мутанта",
  },
  de: {
    bannerTitle: "Mutations-Gate",
    bannerAriaLabel: "Zusammenfassung der Diff-Mutationstests",
    scoreLabel: "Score",
    killed: "getötet",
    survived: "überlebt",
    timedOut: "Zeitlimit",
    skipped: "übersprungen",
    errored: "Fehler",
    incomplete: "unvollständig",
    badgeSurvived: "Mutant überlebt",
    badgeTimeout: "Mutant Zeitlimit",
    badgeError: "Mutant Fehler",
    showFindings: "Mutanten zeigen",
    hideFindings: "Mutanten ausblenden",
    jumpToMutant: "Zur Mutanten-Zeile springen",
  },
  es: {
    bannerTitle: "Puerta de mutación",
    bannerAriaLabel: "Resumen de pruebas de mutación del diff",
    scoreLabel: "puntaje",
    killed: "eliminados",
    survived: "sobrevivieron",
    timedOut: "tiempo agotado",
    skipped: "omitidos",
    errored: "errores",
    incomplete: "incompleto",
    badgeSurvived: "mutante vivo",
    badgeTimeout: "mutante agotado",
    badgeError: "error mutante",
    showFindings: "Mostrar mutantes",
    hideFindings: "Ocultar mutantes",
    jumpToMutant: "Ir a la línea del mutante",
  },
  fr: {
    bannerTitle: "Porte de mutation",
    bannerAriaLabel: "Résumé des tests de mutation du diff",
    scoreLabel: "score",
    killed: "tués",
    survived: "survivants",
    timedOut: "expirés",
    skipped: "ignorés",
    errored: "erreurs",
    incomplete: "incomplet",
    badgeSurvived: "mutant survivant",
    badgeTimeout: "mutant expiré",
    badgeError: "erreur mutant",
    showFindings: "Afficher les mutants",
    hideFindings: "Masquer les mutants",
    jumpToMutant: "Aller à la ligne du mutant",
  },
  ja: {
    bannerTitle: "ミューテーションゲート",
    bannerAriaLabel: "差分ミューテーションテストの概要",
    scoreLabel: "スコア",
    killed: "検出",
    survived: "生存",
    timedOut: "タイムアウト",
    skipped: "スキップ",
    errored: "エラー",
    incomplete: "未完了",
    badgeSurvived: "生存ミュータント",
    badgeTimeout: "ミュータント遅延",
    badgeError: "ミュータントエラー",
    showFindings: "ミュータント表示",
    hideFindings: "ミュータント非表示",
    jumpToMutant: "ミュータント行へ移動",
  },
  ko: {
    bannerTitle: "뮤테이션 게이트",
    bannerAriaLabel: "Diff 뮤테이션 테스트 요약",
    scoreLabel: "점수",
    killed: "제거됨",
    survived: "생존",
    timedOut: "시간 초과",
    skipped: "건너뜀",
    errored: "오류",
    incomplete: "미완료",
    badgeSurvived: "뮤턴트 생존",
    badgeTimeout: "뮤턴트 시간초과",
    badgeError: "뮤턴트 오류",
    showFindings: "뮤턴트 보기",
    hideFindings: "뮤턴트 숨기기",
    jumpToMutant: "뮤턴트 줄로 이동",
  },
  "pt-BR": {
    bannerTitle: "Portão de mutação",
    bannerAriaLabel: "Resumo dos testes de mutação do diff",
    scoreLabel: "pontuação",
    killed: "eliminados",
    survived: "sobreviveram",
    timedOut: "tempo esgotado",
    skipped: "pulados",
    errored: "erros",
    incomplete: "incompleto",
    badgeSurvived: "mutante vivo",
    badgeTimeout: "mutante esgotado",
    badgeError: "erro mutante",
    showFindings: "Mostrar mutantes",
    hideFindings: "Ocultar mutantes",
    jumpToMutant: "Ir para a linha do mutante",
  },
  "zh-CN": {
    bannerTitle: "变异测试门禁",
    bannerAriaLabel: "差异变异测试摘要",
    scoreLabel: "得分",
    killed: "已击杀",
    survived: "存活",
    timedOut: "超时",
    skipped: "跳过",
    errored: "错误",
    incomplete: "未完成",
    badgeSurvived: "变异体存活",
    badgeTimeout: "变异体超时",
    badgeError: "变异体错误",
    showFindings: "显示变异体",
    hideFindings: "隐藏变异体",
    jumpToMutant: "跳转到变异体代码行",
  },
};

export function getDiffMutationLabels(locale: Locale): DiffMutationLabels {
  return DIFF_MUTATION_LABELS[locale] ?? DIFF_MUTATION_LABELS.en;
}

function fileBasename(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx === -1 ? path : path.slice(idx + 1);
}

async function loadMutationSummaryFromArtifacts(
  requestIds: readonly number[],
): Promise<DiffMutationSummary | null> {
  let artifacts: Awaited<ReturnType<typeof fetchReviewArtifactsBatch>>;
  try {
    artifacts = await fetchReviewArtifactsBatch(requestIds);
  } catch {
    return null;
  }
  const candidates = artifacts.filter(isMutationArtifact);
  if (candidates.length === 0) return null;
  const latest = candidates[candidates.length - 1];
  try {
    const content = await fetchReviewArtifactText(latest.content_url);
    return parseMutationSummary(content, latest.caption);
  } catch {
    return parseMutationSummary("", latest.caption);
  }
}

function resolveMutationRequestIds(
  entity: StreamEntity,
  explicitRequestId: number | null,
): number[] {
  if (
    typeof explicitRequestId === "number" &&
    Number.isFinite(explicitRequestId) &&
    explicitRequestId > 0
  ) {
    return [explicitRequestId];
  }
  const latestHistoryId = (() => {
    for (let i = entity.history.length - 1; i >= 0; i -= 1) {
      if (entity.history[i].id > 0) return entity.history[i].id;
    }
    return undefined;
  })();
  const fallbackId =
    entity.reviewItem?.requestId ?? entity.liveRef?.requestId ?? latestHistoryId;
  return normalizeRequestIds(fallbackId);
}

export function useDiffMutationSummary({
  entity,
  activeTarget,
  activeRequestId,
  isLive,
  overrideSummary,
  overrideOutput,
}: {
  entity: StreamEntity;
  activeTarget?: EntityDiffTarget | null;
  activeRequestId?: number | null;
  isLive: boolean;
  overrideSummary?: DiffMutationSummary | null;
  overrideOutput?: string | null;
}): DiffMutationSummary | null {
  const explicitRequestId = activeRequestId ?? activeTarget?.requestId ?? null;
  const requestIds = React.useMemo(
    () => resolveMutationRequestIds(entity, explicitRequestId),
    [entity, explicitRequestId],
  );

  const requestIdsKey = requestIds.join(",");
  const shouldFetch =
    isLive &&
    requestIds.length > 0 &&
    overrideSummary === undefined &&
    overrideOutput === undefined;

  const [fetchedState, setFetchedState] = React.useState<{
    key: string;
    summary: DiffMutationSummary | null;
  }>({ key: "", summary: null });

  React.useEffect(() => {
    if (!shouldFetch || typeof window === "undefined") {
      setFetchedState({ key: "", summary: null });
      return;
    }
    let cancelled = false;
    const ids = requestIdsKey.split(",").map(Number);
    void loadMutationSummaryFromArtifacts(ids).then((parsed) => {
      if (!cancelled && typeof window !== "undefined") {
        setFetchedState({ key: requestIdsKey, summary: parsed });
      }
    });
    return () => {
      cancelled = true;
    };
  }, [shouldFetch, requestIdsKey]);

  const inlineSummary = React.useMemo(() => {
    if (overrideSummary !== undefined) return overrideSummary;
    if (overrideOutput !== undefined) {
      return overrideOutput ? parseMutationSummary(overrideOutput) : null;
    }
    const matchingHistory =
      explicitRequestId && entity.history.some((h) => h.id === explicitRequestId)
        ? entity.history.filter((h) => h.id === explicitRequestId)
        : null;
    const inlineSource = matchingHistory
      ? { history: matchingHistory, letters: [], markdownBody: "" }
      : entity;
    const inlineText = extractInlineMutationText(inlineSource);
    return inlineText ? parseMutationSummary(inlineText) : null;
  }, [overrideSummary, overrideOutput, entity, explicitRequestId]);

  if (overrideSummary !== undefined) return overrideSummary;
  if (overrideOutput !== undefined) return inlineSummary;
  const activeFetched = fetchedState.key === requestIdsKey ? fetchedState.summary : null;
  return activeFetched ?? inlineSummary;
}

type BannerTone = "danger" | "warning" | "info";

function resolveMutationBannerTone(summary: DiffMutationSummary): BannerTone {
  if (summary.survived > 0 || summary.errored > 0) return "danger";
  if (summary.timedOut > 0 || summary.incomplete || summary.skipped > 0 || summary.failureReason) {
    return "warning";
  }
  return "info";
}

function MutantFindingChip({
  finding,
  isActive,
  labels,
  onSelectFinding,
}: {
  finding: DiffMutationMarker;
  isActive: boolean;
  labels: DiffMutationLabels;
  onSelectFinding?: (filePath: string, lineNum: number) => void;
}) {
  const isSurvived = finding.status === "survived";
  const statusLabel = isSurvived
    ? labels.badgeSurvived
    : finding.status === "timeout"
      ? labels.badgeTimeout
      : labels.badgeError;
  const chipClass = cn(
    "inline-flex max-w-full items-center gap-1.5 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
    isSurvived
      ? "border-[var(--danger-border)] bg-[var(--danger-bg)] text-[var(--danger-fg)]"
      : "border-[var(--warning-border)] bg-[var(--warning-bg)] text-[var(--warning-fg)]",
    isActive && "ring-1 ring-[var(--info-border)]",
    onSelectFinding && "cursor-pointer hover:bg-[var(--surface-hover)]",
  );
  const inner = (
    <>
      {isSurvived ? (
        <Bug className="size-3 shrink-0" aria-hidden="true" />
      ) : (
        <Clock className="size-3 shrink-0" aria-hidden="true" />
      )}
      <span className="truncate font-semibold">
        {fileBasename(finding.file)}:{finding.line}
      </span>
      <span className="opacity-80">[{finding.kind}]</span>
      <span className="truncate">
        {finding.original} -&gt; {finding.mutated}
      </span>
      <span className="sr-only">{statusLabel}</span>
    </>
  );

  if (onSelectFinding) {
    return (
      <button
        type="button"
        data-mutation-finding={finding.id}
        data-mutation-status={finding.status}
        data-mutation-file={finding.file}
        data-mutation-line={finding.line}
        title={`${labels.jumpToMutant}: ${finding.file}:${finding.line} (${statusLabel})`}
        onClick={() => onSelectFinding(finding.file, finding.line)}
        className={chipClass}
      >
        {inner}
      </button>
    );
  }
  return (
    <span
      data-mutation-finding={finding.id}
      data-mutation-status={finding.status}
      data-mutation-file={finding.file}
      data-mutation-line={finding.line}
      title={`${finding.file}:${finding.line} (${statusLabel})`}
      className={chipClass}
    >
      {inner}
    </span>
  );
}

function MutationBannerMetrics({
  summary,
  tone,
  scorePercent,
  labels,
}: {
  summary: DiffMutationSummary;
  tone: BannerTone;
  scorePercent: number | null;
  labels: DiffMutationLabels;
}) {
  return (
    <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
      {scorePercent !== null && (
        <span
          data-mutation-score={scorePercent}
          className={cn(
            "inline-flex items-center rounded-md border px-1.5 py-0.5 tabular-nums font-semibold",
            tone === "danger" &&
              "border-[var(--danger-border)] bg-[var(--danger-bg)] text-[var(--danger-fg)]",
            tone === "warning" &&
              "border-[var(--warning-border)] bg-[var(--warning-bg)] text-[var(--warning-fg)]",
            tone === "info" &&
              "border-[var(--info-border)] bg-[var(--info-bg)] text-[var(--info-fg)]",
          )}
        >
          {scorePercent}% {labels.scoreLabel}
        </span>
      )}
      <span className="inline-flex items-center rounded-md border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 tabular-nums text-[var(--muted-foreground)]">
        {summary.killed} {labels.killed}
      </span>
      <span
        className={cn(
          "inline-flex items-center rounded-md border px-1.5 py-0.5 tabular-nums",
          summary.survived > 0
            ? "border-[var(--danger-border)] bg-[var(--danger-bg)] text-[var(--danger-fg)] font-semibold"
            : "border-[var(--border)] bg-[var(--surface)] text-[var(--muted-foreground)]",
        )}
      >
        {summary.survived} {labels.survived}
      </span>
      <span
        className={cn(
          "inline-flex items-center rounded-md border px-1.5 py-0.5 tabular-nums",
          summary.timedOut > 0
            ? "border-[var(--warning-border)] bg-[var(--warning-bg)] text-[var(--warning-fg)] font-semibold"
            : "border-[var(--border)] bg-[var(--surface)] text-[var(--muted-foreground)]",
        )}
      >
        {summary.timedOut} {labels.timedOut}
      </span>
      {summary.errored > 0 && (
        <span
          data-mutation-errored={summary.errored}
          className="inline-flex items-center rounded-md border border-[var(--danger-border)] bg-[var(--danger-bg)] px-1.5 py-0.5 tabular-nums font-semibold text-[var(--danger-fg)]"
        >
          {summary.errored} {labels.errored}
        </span>
      )}
      {summary.skipped > 0 && (
        <span className="inline-flex items-center rounded-md border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 tabular-nums text-[var(--muted-foreground)]">
          {summary.skipped} {labels.skipped}
        </span>
      )}
      {summary.incomplete && (
        <span
          data-mutation-incomplete="true"
          className="inline-flex items-center rounded-md border border-[var(--warning-border)] bg-[var(--warning-bg)] px-1.5 py-0.5 font-sans text-[10.5px] font-medium text-[var(--warning-fg)]"
        >
          {labels.incomplete}
        </span>
      )}
    </div>
  );
}

export interface DiffMutationBannerProps {
  summary: DiffMutationSummary | null;
  onSelectFinding?: (filePath: string, lineNum: number) => void;
  activeFilePath?: string;
  activeLineNum?: number;
  defaultExpanded?: boolean;
  locale?: Locale;
  className?: string;
}

export function DiffMutationBanner({
  summary,
  onSelectFinding,
  activeFilePath,
  activeLineNum,
  defaultExpanded = false,
  locale: localeProp,
  className,
}: DiffMutationBannerProps) {
  const [activeLocale] = useLocale();
  const labels = getDiffMutationLabels(localeProp ?? activeLocale);
  const [expanded, setExpanded] = React.useState(defaultExpanded);

  if (!summary) return null;

  const tone = resolveMutationBannerTone(summary);
  const scorePercent = summary.score !== null ? Math.round(summary.score * 100) : null;
  const normalizedActiveFile = activeFilePath ? normalizeDiffPath(activeFilePath) : undefined;
  const hasFindings = summary.actionableFindings.length > 0;

  return (
    <section
      data-diff-mutation-banner={tone}
      aria-label={labels.bannerAriaLabel}
      className={cn(
        "shrink-0 border-b px-3 sm:px-5 py-2",
        tone === "danger" && "border-[var(--danger-border)] bg-[var(--danger-bg)]/45",
        tone === "warning" && "border-[var(--warning-border)] bg-[var(--warning-bg)]/45",
        tone === "info" && "border-[var(--info-border)] bg-[var(--info-bg)]/35",
        className,
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 text-[11.5px]">
        <div className="inline-flex items-center gap-1.5 font-medium text-[var(--foreground)]">
          {tone === "danger" ? (
            <ShieldAlert className="size-3.5 shrink-0 text-[var(--danger-fg)]" aria-hidden="true" />
          ) : tone === "warning" ? (
            <AlertTriangle className="size-3.5 shrink-0 text-[var(--warning-fg)]" aria-hidden="true" />
          ) : (
            <Bug className="size-3.5 shrink-0 text-[var(--info-fg)]" aria-hidden="true" />
          )}
          <span>{labels.bannerTitle}</span>
        </div>

        <MutationBannerMetrics
          summary={summary}
          tone={tone}
          scorePercent={scorePercent}
          labels={labels}
        />

        {hasFindings && (
          <button
            type="button"
            data-toggle-mutation-findings="true"
            aria-expanded={expanded}
            onClick={() => setExpanded((prev) => !prev)}
            className="ml-auto inline-flex h-6 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--surface)] px-2 text-[11px] font-medium text-[var(--muted-foreground)] transition-colors hover:bg-[var(--surface-hover)] hover:text-[var(--foreground)] cursor-pointer"
          >
            {expanded ? (
              <ChevronDown className="size-3 shrink-0" aria-hidden="true" />
            ) : (
              <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
            )}
            <span>{expanded ? labels.hideFindings : labels.showFindings}</span>
          </button>
        )}
      </div>

      {summary.failureReason && (
        <p className="mt-1 truncate text-[11px] text-[var(--muted-foreground)]" title={summary.failureReason}>
          {summary.failureReason}
        </p>
      )}

      {expanded && hasFindings && (
        <ul
          data-mutation-findings-list="true"
          className="mt-2 flex flex-wrap gap-1.5 border-t border-[var(--border)]/70 pt-2"
        >
          {summary.actionableFindings.map((finding) => (
            <li key={finding.id} className="max-w-full">
              <MutantFindingChip
                finding={finding}
                isActive={
                  normalizedActiveFile === finding.file &&
                  (activeLineNum === undefined || activeLineNum === finding.line)
                }
                labels={labels}
                onSelectFinding={onSelectFinding}
              />
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

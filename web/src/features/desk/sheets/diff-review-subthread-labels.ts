import { createLazyLocaleResolver, type Locale, t } from "@/lib/i18n";

export interface DiffReviewSubthreadLabels {
  panelTitle: string;
  panelAriaLabel: string;
  readOnlyBadge: string;
  ephemeralBadge: string;
  privateExcludedBadge: string;
  advisorBoundaryHint: string;
  scopeLabel: string;
  scopeHunk: string;
  scopeFile: string;
  scopeDecisionDelta: string;
  fileLabel: string;
  hunkLabel: string;
  wholeFileOption: string;
  allDeltaFilesOption: string;
  questionPlaceholder: string;
  askAction: string;
  dryRunAction: string;
  clearAction: string;
  loadingLabel: string;
  emptyState: string;
  missingSnapshotHint: string;
  accessDenied: string;
  serviceUnavailable: string;
  errorGeneric: string;
  summaryTitle: string;
  dryRunBadge: string;
  observedFactsTitle: string;
  hypothesesTitle: string;
  unknownsTitle: string;
  groundingSourcesTitle: string;
  citedBadge: string;
  showAllFactsAction: string;
  showCitedOnlyAction: string;
  noHypothesesHint: string;
  jumpToAnchorAction: string;
  confidenceGrounded: string;
  confidenceTentative: string;
  confidenceSpeculative: string;
  statusObserved: string;
  statusNotObserved: string;
  statusUnknown: string;
}

function buildDiffReviewSubthreadLabels(
  locale: Locale,
): DiffReviewSubthreadLabels {
  const tr = (key: Parameters<typeof t>[0]) => t(key, undefined, locale);
  return {
    panelTitle: tr("diffReviewSubthread.panelTitle"),
    panelAriaLabel: tr("diffReviewSubthread.panelAriaLabel"),
    readOnlyBadge: tr("diffReviewSubthread.readOnlyBadge"),
    ephemeralBadge: tr("diffReviewSubthread.ephemeralBadge"),
    privateExcludedBadge: tr("diffReviewSubthread.privateExcludedBadge"),
    advisorBoundaryHint: tr("diffReviewSubthread.advisorBoundaryHint"),
    scopeLabel: tr("diffReviewSubthread.scopeLabel"),
    scopeHunk: tr("diffReviewSubthread.scopeHunk"),
    scopeFile: tr("diffReviewSubthread.scopeFile"),
    scopeDecisionDelta: tr("diffReviewSubthread.scopeDecisionDelta"),
    fileLabel: tr("diffReviewSubthread.fileLabel"),
    hunkLabel: tr("diffReviewSubthread.hunkLabel"),
    wholeFileOption: tr("diffReviewSubthread.wholeFileOption"),
    allDeltaFilesOption: tr("diffReviewSubthread.allDeltaFilesOption"),
    questionPlaceholder: tr("diffReviewSubthread.questionPlaceholder"),
    askAction: tr("diffReviewSubthread.askAction"),
    dryRunAction: tr("diffReviewSubthread.dryRunAction"),
    clearAction: tr("diffReviewSubthread.clearAction"),
    loadingLabel: tr("diffReviewSubthread.loadingLabel"),
    emptyState: tr("diffReviewSubthread.emptyState"),
    missingSnapshotHint: tr("diffReviewSubthread.missingSnapshotHint"),
    accessDenied: tr("diffReviewSubthread.accessDenied"),
    serviceUnavailable: tr("diffReviewSubthread.serviceUnavailable"),
    errorGeneric: tr("diffReviewSubthread.errorGeneric"),
    summaryTitle: tr("diffReviewSubthread.summaryTitle"),
    dryRunBadge: tr("diffReviewSubthread.dryRunBadge"),
    observedFactsTitle: tr("diffReviewSubthread.observedFactsTitle"),
    hypothesesTitle: tr("diffReviewSubthread.hypothesesTitle"),
    unknownsTitle: tr("diffReviewSubthread.unknownsTitle"),
    groundingSourcesTitle: tr("diffReviewSubthread.groundingSourcesTitle"),
    citedBadge: tr("diffReviewSubthread.citedBadge"),
    showAllFactsAction: tr("diffReviewSubthread.showAllFactsAction"),
    showCitedOnlyAction: tr("diffReviewSubthread.showCitedOnlyAction"),
    noHypothesesHint: tr("diffReviewSubthread.noHypothesesHint"),
    jumpToAnchorAction: tr("diffReviewSubthread.jumpToAnchorAction"),
    confidenceGrounded: tr("diffReviewSubthread.confidenceGrounded"),
    confidenceTentative: tr("diffReviewSubthread.confidenceTentative"),
    confidenceSpeculative: tr("diffReviewSubthread.confidenceSpeculative"),
    statusObserved: tr("diffReviewSubthread.statusObserved"),
    statusNotObserved: tr("diffReviewSubthread.statusNotObserved"),
    statusUnknown: tr("diffReviewSubthread.statusUnknown"),
  };
}

const diffReviewSubthreadResolver = createLazyLocaleResolver(
  buildDiffReviewSubthreadLabels,
);

export const DIFF_REVIEW_SUBTHREAD_LABELS: Readonly<
  Record<Locale, DiffReviewSubthreadLabels>
> = diffReviewSubthreadResolver.map;

export function getDiffReviewSubthreadLabels(
  locale: Locale,
): DiffReviewSubthreadLabels {
  return diffReviewSubthreadResolver.get(locale);
}

import { createLazyLocaleResolver, type Locale, t } from "@/lib/i18n";
import type { DiffLayer } from "./diff-flow-order";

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
  staleBadge: string;
  staleCountNote: string;
  staleFileTitle: string;
  decisionDeltaBadge: string;
}

function buildDiffFlowLabels(locale: Locale): DiffFlowLabels {
  const tr = (key: Parameters<typeof t>[0]) => t(key, undefined, locale);
  return {
    orderAriaLabel: tr("diffFlow.orderAriaLabel"),
    orderFlow: tr("diffFlow.orderFlow"),
    orderAlpha: tr("diffFlow.orderAlpha"),
    layers: {
      contracts: tr("diffFlow.layers.contracts"),
      domain: tr("diffFlow.layers.domain"),
      adapters: tr("diffFlow.layers.adapters"),
      tests: tr("diffFlow.layers.tests"),
      other: tr("diffFlow.layers.other"),
    },
    driftTitle: tr("diffFlow.driftTitle"),
    driftAligned: tr("diffFlow.driftAligned"),
    driftDetected: tr("diffFlow.driftDetected"),
    driftHighRisk: tr("diffFlow.driftHighRisk"),
    driftNoPlan: tr("diffFlow.driftNoPlan"),
    inPlan: tr("diffFlow.inPlan"),
    outOfPlan: tr("diffFlow.outOfPlan"),
    highRisk: tr("diffFlow.highRisk"),
    missing: tr("diffFlow.missing"),
    generated: tr("diffFlow.generated"),
    hideGenerated: tr("diffFlow.hideGenerated"),
    showGenerated: tr("diffFlow.showGenerated"),
    showOutOfPlan: tr("diffFlow.showOutOfPlan"),
    hideOutOfPlan: tr("diffFlow.hideOutOfPlan"),
    missingHeading: tr("diffFlow.missingHeading"),
    jumpToFile: tr("diffFlow.jumpToFile"),
    flowMapTitle: tr("diffFlow.flowMapTitle"),
    generatedHiddenNote: tr("diffFlow.generatedHiddenNote"),
    staleBadge: tr("diffFlow.staleBadge"),
    staleCountNote: tr("diffFlow.staleCountNote"),
    staleFileTitle: tr("diffFlow.staleFileTitle"),
    decisionDeltaBadge: tr("diffFlow.decisionDeltaBadge"),
  };
}

const diffFlowResolver = createLazyLocaleResolver(buildDiffFlowLabels);

export const DIFF_FLOW_LABELS: Readonly<Record<Locale, DiffFlowLabels>> =
  diffFlowResolver.map;

export function getDiffFlowLabels(locale: Locale): DiffFlowLabels {
  return diffFlowResolver.get(locale);
}

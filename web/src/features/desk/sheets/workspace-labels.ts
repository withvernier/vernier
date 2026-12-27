import { createLazyLocaleResolver, type Locale, t } from "@/lib/i18n";

export interface WorkspaceLabels {
  copyPath: string;
  copied: string;
  pickTask: string;
  title: string;
  open: string;
  openIn: string;
  select: string;
  empty: string;
  missing: string;
  blocked: string;
  preview: string;
  compare: string;
  restart: string;
  stop: string;
  failed: string;
  refresh: string;
  setup: string;
  opened: string;
  stale: string;
  loading: string;
  invalid: string;
  holdActive: string;
  releaseHold: string;
}

function buildWorkspaceLabels(locale: Locale): WorkspaceLabels {
  const tr = (key: Parameters<typeof t>[0]) => t(key, undefined, locale);
  return {
    copyPath: tr("workspacePanel.copyPath"),
    copied: tr("workspacePanel.copied"),
    pickTask: tr("workspacePanel.pickTask"),
    title: tr("workspacePanel.title"),
    open: tr("workspacePanel.open"),
    openIn: tr("workspacePanel.openIn"),
    select: tr("workspacePanel.select"),
    empty: tr("workspacePanel.empty"),
    missing: tr("workspacePanel.missing"),
    blocked: tr("workspacePanel.blocked"),
    preview: tr("workspacePanel.preview"),
    compare: tr("workspacePanel.compare"),
    restart: tr("workspacePanel.restart"),
    stop: tr("workspacePanel.stop"),
    failed: tr("workspacePanel.failed"),
    refresh: tr("workspacePanel.refresh"),
    setup: tr("workspacePanel.setup"),
    opened: tr("workspacePanel.opened"),
    stale: tr("workspacePanel.stale"),
    loading: tr("workspacePanel.loading"),
    invalid: tr("workspacePanel.invalid"),
    holdActive: tr("workspacePanel.holdActive"),
    releaseHold: tr("workspacePanel.releaseHold"),
  };
}

const workspaceResolver = createLazyLocaleResolver(buildWorkspaceLabels);

export const workspaceLabels: Readonly<Record<Locale, WorkspaceLabels>> =
  workspaceResolver.map;

export function getWorkspaceLabels(locale: Locale): WorkspaceLabels {
  return workspaceResolver.get(locale);
}

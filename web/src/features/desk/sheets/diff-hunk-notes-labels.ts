import { createLazyLocaleResolver, type Locale, t } from "@/lib/i18n";

export interface DiffHunkNotesLabels {
  panelTitle: string;
  panelAriaLabel: string;
  privateBadge: string;
  privateHint: string;
  expandPanel: string;
  collapsePanel: string;
  newNoteAction: string;
  filterAll: string;
  filterActive: string;
  filterStale: string;
  filterResolved: string;
  filterPromoted: string;
  staleBadge: string;
  staleTooltip: string;
  activeBadge: string;
  resolvedBadge: string;
  promotedBadge: string;
  repliesLabel: string;
  emptyState: string;
  emptyFiltered: string;
  loadingLabel: string;
  accessDenied: string;
  fileLabel: string;
  hunkLabel: string;
  wholeFileHunk: string;
  notePlaceholder: string;
  saveNote: string;
  cancelAction: string;
  replyAction: string;
  replyPlaceholder: string;
  sendReply: string;
  editAction: string;
  saveEdit: string;
  resolveAction: string;
  reopenAction: string;
  deleteAction: string;
  jumpToLocation: string;
  promotedLinkPrefix: string;
  promoteAction: string;
  promoteConfirmTitle: string;
  promoteConfirmWarning: string;
  promoteBodyLabel: string;
  promoteLineLabel: string;
  promoteConfirmSubmit: string;
  promoteNoRequestHint: string;
  errorGeneric: string;
}

function buildDiffHunkNotesLabels(locale: Locale): DiffHunkNotesLabels {
  const tr = (key: Parameters<typeof t>[0]) => t(key, undefined, locale);
  return {
    panelTitle: tr("diffHunkNotes.panelTitle"),
    panelAriaLabel: tr("diffHunkNotes.panelAriaLabel"),
    privateBadge: tr("diffHunkNotes.privateBadge"),
    privateHint: tr("diffHunkNotes.privateHint"),
    expandPanel: tr("diffHunkNotes.expandPanel"),
    collapsePanel: tr("diffHunkNotes.collapsePanel"),
    newNoteAction: tr("diffHunkNotes.newNoteAction"),
    filterAll: tr("diffHunkNotes.filterAll"),
    filterActive: tr("diffHunkNotes.filterActive"),
    filterStale: tr("diffHunkNotes.filterStale"),
    filterResolved: tr("diffHunkNotes.filterResolved"),
    filterPromoted: tr("diffHunkNotes.filterPromoted"),
    staleBadge: tr("diffHunkNotes.staleBadge"),
    staleTooltip: tr("diffHunkNotes.staleTooltip"),
    activeBadge: tr("diffHunkNotes.activeBadge"),
    resolvedBadge: tr("diffHunkNotes.resolvedBadge"),
    promotedBadge: tr("diffHunkNotes.promotedBadge"),
    repliesLabel: tr("diffHunkNotes.repliesLabel"),
    emptyState: tr("diffHunkNotes.emptyState"),
    emptyFiltered: tr("diffHunkNotes.emptyFiltered"),
    loadingLabel: tr("diffHunkNotes.loadingLabel"),
    accessDenied: tr("diffHunkNotes.accessDenied"),
    fileLabel: tr("diffHunkNotes.fileLabel"),
    hunkLabel: tr("diffHunkNotes.hunkLabel"),
    wholeFileHunk: tr("diffHunkNotes.wholeFileHunk"),
    notePlaceholder: tr("diffHunkNotes.notePlaceholder"),
    saveNote: tr("diffHunkNotes.saveNote"),
    cancelAction: tr("diffHunkNotes.cancelAction"),
    replyAction: tr("diffHunkNotes.replyAction"),
    replyPlaceholder: tr("diffHunkNotes.replyPlaceholder"),
    sendReply: tr("diffHunkNotes.sendReply"),
    editAction: tr("diffHunkNotes.editAction"),
    saveEdit: tr("diffHunkNotes.saveEdit"),
    resolveAction: tr("diffHunkNotes.resolveAction"),
    reopenAction: tr("diffHunkNotes.reopenAction"),
    deleteAction: tr("diffHunkNotes.deleteAction"),
    jumpToLocation: tr("diffHunkNotes.jumpToLocation"),
    promotedLinkPrefix: tr("diffHunkNotes.promotedLinkPrefix"),
    promoteAction: tr("diffHunkNotes.promoteAction"),
    promoteConfirmTitle: tr("diffHunkNotes.promoteConfirmTitle"),
    promoteConfirmWarning: tr("diffHunkNotes.promoteConfirmWarning"),
    promoteBodyLabel: tr("diffHunkNotes.promoteBodyLabel"),
    promoteLineLabel: tr("diffHunkNotes.promoteLineLabel"),
    promoteConfirmSubmit: tr("diffHunkNotes.promoteConfirmSubmit"),
    promoteNoRequestHint: tr("diffHunkNotes.promoteNoRequestHint"),
    errorGeneric: tr("diffHunkNotes.errorGeneric"),
  };
}

const diffHunkNotesResolver = createLazyLocaleResolver(
  buildDiffHunkNotesLabels,
);

export const DIFF_HUNK_NOTES_LABELS: Readonly<
  Record<Locale, DiffHunkNotesLabels>
> = diffHunkNotesResolver.map;

export function getDiffHunkNotesLabels(locale: Locale): DiffHunkNotesLabels {
  return diffHunkNotesResolver.get(locale);
}

export const retrospectiveCopy = {
  title: "Retrospective candidates",
  loading: "Checking the journal for current candidates…",
  empty: "No fresh retrospective candidates.",
  offline: "Connect to Desk to view retrospective candidates.",
  readForbidden: "Journal access is required to view retrospective candidates.",
  writeForbidden: "Task creation requires an operator with write access.",
  loadFailed: "Could not load retrospective candidates.",
  evidenceLoading: "Loading journal evidence…",
  evidenceUnavailable: "This journal entry is unavailable.",
  refresh: "Retry journal query",
  create: "Create follow-up task",
  pending: "Saving follow-up…",
  created: "Follow-up created",
  retry: "Retry follow-up",
  saveUnconfirmed: "Desk has not confirmed the follow-up. Retry to finish saving it.",
  recurrence: (count: number) => `${count} independent incidents`,
  journal: (id: number) => `Journal #${id}`,
};

export const retrospectiveTypes = {
  "INV-*": "INV-* invariant",
  holdout: "Holdout test",
  ProtectedPaths: "ProtectedPaths review",
};

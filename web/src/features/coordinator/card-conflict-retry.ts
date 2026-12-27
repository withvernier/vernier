import { DeskApiError } from "@/api/mutator";
import type {
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
  CoordinatorCardDecideResponse,
  CoordinatorCardsListResponse,
} from "./types";

const DEFAULT_CONFLICT_MESSAGE =
  "Состояние проекта изменилось (409). Пересоберите карточку.";

const IN_PROGRESS_PATTERNS = [
  "уже обрабатывается",
  "already being processed",
  "already processing",
  "in progress",
  "in-progress",
] as const;

export const ALREADY_DECIDED_CARD_STATUSES = new Set([
  "accepted",
  "executed",
  "auto_executed",
  "rejected",
]);

export const TERMINAL_CARD_STATUSES = new Set([
  "accepted",
  "executed",
  "auto_executed",
  "rejected",
  "superseded",
  "overridden",
]);

export function isTerminalCardStatus(status?: string | null): boolean {
  return TERMINAL_CARD_STATUSES.has((status || "").trim().toLowerCase());
}

export function isAlreadyDecidedCardStatus(status?: string | null): boolean {
  return ALREADY_DECIDED_CARD_STATUSES.has((status || "").trim().toLowerCase());
}

export function extractConflictErrorMessage(err: unknown): string {
  if (typeof err === "string") return err.trim();
  if (err instanceof Error) return err.message.trim();
  if (err && typeof err === "object") {
    const record = err as { message?: unknown; detail?: unknown };
    if (typeof record.message === "string" && record.message.trim()) {
      return record.message.trim();
    }
    if (typeof record.detail === "string" && record.detail.trim()) {
      return record.detail.trim();
    }
  }
  return "";
}

function getExplicitErrorStatus(err: unknown): number | undefined {
  if (err instanceof DeskApiError) return err.status;
  if (!err || typeof err !== "object") return undefined;
  const record = err as { status?: unknown; code?: unknown };
  if (typeof record.status === "number") return record.status;
  if (typeof record.code === "number") return record.code;
  return undefined;
}

export function isCardInProgressConflictError(err: unknown): boolean {
  const status = getExplicitErrorStatus(err);
  if (status !== undefined && status !== 409) return false;
  const msg = extractConflictErrorMessage(err).toLowerCase();
  if (!msg) return false;
  return IN_PROGRESS_PATTERNS.some((pattern) => msg.includes(pattern));
}

export function isConflict409Error(err: unknown): boolean {
  if (err instanceof DeskApiError && err.status === 409) return true;
  if (!err || typeof err !== "object") return false;
  const record = err as { status?: unknown; code?: unknown; message?: unknown };
  if (record.status === 409 || record.code === 409) return true;
  if (
    typeof record.code === "string" &&
    record.code.toLowerCase() === "conflict"
  ) {
    return true;
  }
  const msg =
    typeof record.message === "string" ? record.message.toLowerCase() : "";
  return (
    msg.includes("409") ||
    msg.includes("conflict") ||
    msg.includes("expired") ||
    msg.includes("state_digest") ||
    isCardInProgressConflictError(err)
  );
}

export type DecideCardOutcome =
  | { kind: "ok"; res: CoordinatorCardDecideResponse; retried: boolean }
  | { kind: "in_progress"; message: string }
  | { kind: "already_decided"; card: CoordinatorActionCardView }
  | { kind: "expired"; message: string };

export interface DecideCardWithConflictRetryDeps {
  decide: (
    id: number,
    req: CoordinatorCardDecideRequest,
  ) => Promise<CoordinatorCardDecideResponse>;
  refreshCards: () => Promise<CoordinatorCardsListResponse | null | undefined>;
}

export async function decideCardWithConflictRetry(
  id: number,
  req: CoordinatorCardDecideRequest,
  deps: DecideCardWithConflictRetryDeps,
): Promise<DecideCardOutcome> {
  try {
    const res = await deps.decide(id, req);
    return { kind: "ok", res, retried: false };
  } catch (err) {
    if (!isConflict409Error(err)) throw err;
    const conflictMessage =
      extractConflictErrorMessage(err) || DEFAULT_CONFLICT_MESSAGE;
    if (isCardInProgressConflictError(err)) {
      return { kind: "in_progress", message: conflictMessage };
    }

    let fresh: CoordinatorCardsListResponse | null | undefined;
    try {
      fresh = await deps.refreshCards();
    } catch {
      return { kind: "expired", message: conflictMessage };
    }

    const freshCards = Array.isArray(fresh?.cards) ? fresh.cards : [];
    const freshCard = freshCards.find((card) => card.id === id);
    if (!freshCard) {
      return { kind: "expired", message: conflictMessage };
    }

    const freshStatus = (freshCard.status || "").trim().toLowerCase();
    if (isAlreadyDecidedCardStatus(freshStatus)) {
      return { kind: "already_decided", card: freshCard };
    }
    if (freshStatus !== "pending") {
      return { kind: "expired", message: conflictMessage };
    }

    const freshDigest = (
      freshCard.state_digest ||
      fresh?.state_digest ||
      ""
    ).trim();
    const prevDigest = (req.expected_state_digest || "").trim();
    if (!freshDigest || (freshDigest === prevDigest && !prevDigest)) {
      return { kind: "expired", message: conflictMessage };
    }

    try {
      const res = await deps.decide(id, {
        ...req,
        expected_state_digest: freshDigest,
      });
      return { kind: "ok", res, retried: true };
    } catch (retryErr) {
      if (!isConflict409Error(retryErr)) throw retryErr;
      const retryMessage =
        extractConflictErrorMessage(retryErr) || conflictMessage;
      if (isCardInProgressConflictError(retryErr)) {
        return { kind: "in_progress", message: retryMessage };
      }
      return { kind: "expired", message: retryMessage };
    }
  }
}

export interface DecideCardFeedback {
  res: CoordinatorCardDecideResponse | null;
  expiredAction: "clear" | "keep" | "set";
  expiredMessage?: string;
  invalidateDesk: boolean;
  toastKind: "success" | "info" | "warning";
  toastMessage: string;
}

export function describeDecideCardOutcome(
  outcome: DecideCardOutcome,
  req: Pick<CoordinatorCardDecideRequest, "decision">,
): DecideCardFeedback {
  if (outcome.kind === "ok") {
    return {
      res: outcome.res,
      expiredAction: "clear",
      invalidateDesk: req.decision === "accept",
      toastKind: "success",
      toastMessage:
        req.decision === "accept"
          ? outcome.res.execution_note || "Карточка принята"
          : "Карточка отклонена",
    };
  }
  if (outcome.kind === "in_progress") {
    return {
      res: null,
      expiredAction: "keep",
      invalidateDesk: false,
      toastKind: "info",
      toastMessage: outcome.message || "Карточка уже обрабатывается…",
    };
  }
  if (outcome.kind === "already_decided") {
    return {
      res: null,
      expiredAction: "clear",
      invalidateDesk: true,
      toastKind: "info",
      toastMessage: "Карточка уже обработана",
    };
  }
  return {
    res: null,
    expiredAction: "set",
    expiredMessage: outcome.message,
    invalidateDesk: true,
    toastKind: "warning",
    toastMessage: "Карточка устарела (409) — пересоберите план Шефа",
  };
}

export function clearExpiredCardId(
  expiredCardIds: Record<number, string>,
  id: number,
): Record<number, string> {
  if (!(id in expiredCardIds)) return expiredCardIds;
  const next = { ...expiredCardIds };
  delete next[id];
  return next;
}

export function pruneTerminalExpiredCards(
  expiredCardIds: Record<number, string>,
  cards: ReadonlyArray<Pick<CoordinatorActionCardView, "id" | "status">>,
): Record<number, string> {
  if (Object.keys(expiredCardIds).length === 0 || cards.length === 0) {
    return expiredCardIds;
  }
  const terminalIds = new Set<number>();
  for (const card of cards) {
    if (isTerminalCardStatus(card.status)) {
      terminalIds.add(card.id);
    }
  }
  if (terminalIds.size === 0) return expiredCardIds;

  let changed = false;
  const next: Record<number, string> = {};
  for (const [rawId, reason] of Object.entries(expiredCardIds)) {
    const id = Number(rawId);
    if (terminalIds.has(id)) {
      changed = true;
      continue;
    }
    next[id] = reason;
  }
  return changed ? next : expiredCardIds;
}

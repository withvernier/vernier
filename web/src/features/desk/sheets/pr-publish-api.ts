import {
  getPrPreview,
  getPrRemoteStatus,
  postPrPublish,
  postPrRemoteCreate,
  postPrRemoteImportComments,
  postPrSync,
} from "@/api/generated/desk";
import type {
  PRInfo,
  PRPreviewCheck,
  PRPreviewCommit,
  PrCommentAuditFinding,
  PrDeliveryDTO,
  PrDeliveryTaskDTO,
  PrPreviewResponse,
  PrPublishRequest,
  PrPublishResponse,
  PrRemoteCreateRequest,
  PrRemoteImportCommentsRequest,
  PrRemoteImportCommentsResponse,
  PrRemoteStatusResponse,
  PrSyncRequest,
  PrSyncResponse,
  SanitizedPRComment,
} from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";

export type PRProvider = "gitlab" | "bitbucket" | "github" | "unknown";
export type PRDeliveryStatus = "draft" | "published" | "merged";
export type PRPublishMode = "task" | "branch";
export type PRSyncMergeMethod = "ancestor" | "cherry" | "patch_id" | "manual_squash";
export type PRCIStatus = "success" | "running" | "failed" | "unknown" | string;

export type PRDeliveryTask = PrDeliveryTaskDTO;
export type { PRPreviewCheck, PRPreviewCommit };
export type PRDeliveryRecord = Omit<PrDeliveryDTO, "status" | "provider"> & {
  status: PRDeliveryStatus;
  provider?: PRProvider;
};
export type PRPreviewResponse = Omit<PrPreviewResponse, "provider" | "delivery"> & {
  provider: PRProvider;
  delivery?: PRDeliveryRecord | null;
};
export type PRPublishRequest = Omit<PrPublishRequest, "source" | "target" | "confirm_l4" | "mode"> & {
  source: string;
  target: string;
  confirm_l4: true;
  mode?: PRPublishMode;
};
export type PRPublishResponse = Omit<PrPublishResponse, "provider" | "delivery"> & {
  provider?: PRProvider | string;
  delivery?: PRDeliveryRecord;
};
export type PRSyncRequest = Omit<PrSyncRequest, "source" | "target"> & {
  source: string;
  target: string;
};
export type PRSyncResponse = Omit<PrSyncResponse, "status" | "method" | "delivery"> & {
  status: "published" | "merged" | "not_found";
  method?: PRSyncMergeMethod | string;
  delivery?: PRDeliveryRecord | null;
};
export interface PRPreviewResult {
  preview: PRPreviewResponse | null;
  unavailable: boolean;
  error?: string;
}
export type PRRemoteStatusResponse = PrRemoteStatusResponse;
export interface PRRemoteStatusResult {
  status: PRRemoteStatusResponse | null;
  unavailable: boolean;
  error?: string;
}
export type PRRemoteCreateRequest = Omit<PrRemoteCreateRequest, "confirm_l4"> & {
  confirm_l4: true;
};
export type PRRemoteCreateResponse = PRInfo;
export type PRCommentAuditFinding = PrCommentAuditFinding;
export type PRImportedComment = SanitizedPRComment;
export type PRRemoteImportCommentsRequest = PrRemoteImportCommentsRequest;
export type PRRemoteImportCommentsResponse = PrRemoteImportCommentsResponse;

const PROVIDER_LABELS: Record<PRProvider, string> = {
  gitlab: "GitLab",
  bitbucket: "Bitbucket",
  github: "GitHub",
  unknown: "Git",
};

const CI_BADGES: Record<
  string,
  { label: string; variant: "success" | "warning" | "danger"; code: "ok" | "running" | "failed" }
> = {
  success: { label: "CI: ok", variant: "success", code: "ok" },
  ok: { label: "CI: ok", variant: "success", code: "ok" },
  passed: { label: "CI: ok", variant: "success", code: "ok" },
  successful: { label: "CI: ok", variant: "success", code: "ok" },
  running: { label: "CI: running", variant: "warning", code: "running" },
  pending: { label: "CI: running", variant: "warning", code: "running" },
  in_progress: { label: "CI: running", variant: "warning", code: "running" },
  failed: { label: "CI: failed", variant: "danger", code: "failed" },
  failure: { label: "CI: failed", variant: "danger", code: "failed" },
  error: { label: "CI: failed", variant: "danger", code: "failed" },
  canceled: { label: "CI: failed", variant: "danger", code: "failed" },
  cancelled: { label: "CI: failed", variant: "danger", code: "failed" },
};

export function formatProviderLabel(provider?: string | null): string {
  return PROVIDER_LABELS[(provider ?? "").trim().toLowerCase() as PRProvider] ?? "Git";
}

export function isSafeExternalPRUrl(url?: string | null): boolean {
  const trimmed = (url ?? "").trim();
  if (!trimmed) return false;
  try {
    const p = new URL(trimmed);
    return p.protocol === "https:" || p.protocol === "http:";
  } catch {
    return false;
  }
}

export function formatPRError(err: unknown): string {
  if (err instanceof DeskApiError) return err.message || `HTTP ${err.status}`;
  return err instanceof Error && err.message ? err.message : "Не удалось выполнить запрос PR";
}

function normalizeAPIProvider(provider?: string | null): string | undefined {
  const key = (provider ?? "").trim().toLowerCase();
  return key === "gitlab" || key === "bitbucket" || key === "github" ? key : undefined;
}

export function extractPRNumberFromUrl(url?: string | null): number | undefined {
  const match = (url ?? "").match(/\/(?:merge_requests|pull-requests|pull)\/([1-9]\d*)(?:[/?#]|$)/);
  const num = match ? Number.parseInt(match[1], 10) : 0;
  return Number.isFinite(num) && num > 0 ? num : undefined;
}

export function formatCIStatus(ciStatus?: string | null) {
  return CI_BADGES[(ciStatus ?? "").trim().toLowerCase()] ?? null;
}

const SAME_ORIGIN: RequestInit = { credentials: "same-origin" };

export async function fetchPRPreview(params: {
  task?: string;
  source: string;
  target: string;
  mode?: PRPublishMode;
}): Promise<PRPreviewResult> {
  const trimmedTask = params.task?.trim();
  try {
    const preview = (await getPrPreview(
      {
        ...(trimmedTask ? { task: trimmedTask } : {}),
        source: params.source,
        target: params.target,
        ...(params.mode ? { mode: params.mode } : {}),
      },
      SAME_ORIGIN,
    )) as PRPreviewResponse;
    return { preview, unavailable: false };
  } catch (err) {
    if (err instanceof DeskApiError && err.status === 404) {
      return { preview: null, unavailable: true };
    }
    return { preview: null, unavailable: false, error: formatPRError(err) };
  }
}

export function publishPRDelivery(req: PRPublishRequest): Promise<PRPublishResponse> {
  return postPrPublish({ ...req, confirm_l4: true }, SAME_ORIGIN) as Promise<PRPublishResponse>;
}

export function syncPRDelivery(req: PRSyncRequest): Promise<PRSyncResponse> {
  return postPrSync(req, SAME_ORIGIN) as Promise<PRSyncResponse>;
}

export async function fetchPRRemoteStatus(params: {
  prNumber?: number;
  remoteUrl?: string;
  provider?: string;
}): Promise<PRRemoteStatusResult> {
  const prov = normalizeAPIProvider(params.provider);
  const trimmedRemote = params.remoteUrl?.trim();
  try {
    const status = await getPrRemoteStatus(
      {
        ...(params.prNumber && params.prNumber > 0 ? { pr_number: String(params.prNumber) } : {}),
        ...(trimmedRemote ? { remote_url: trimmedRemote } : {}),
        ...(prov ? { provider: prov } : {}),
      },
      SAME_ORIGIN,
    );
    return { status, unavailable: false };
  } catch (err) {
    if (err instanceof DeskApiError && (err.status === 404 || err.status === 412)) {
      return { status: null, unavailable: true };
    }
    if (
      err instanceof DeskApiError &&
      err.status === 400 &&
      !params.prNumber &&
      /pr_number/i.test(err.message)
    ) {
      return {
        status: {
          provider: prov ?? "unknown",
          number: 0,
          state: "unknown",
          approvals: 0,
          ci_status: "unknown",
          web_url: "",
          token_configured: true,
        },
        unavailable: false,
      };
    }
    return { status: null, unavailable: false, error: formatPRError(err) };
  }
}

export function createPRRemote(req: PRRemoteCreateRequest): Promise<PRRemoteCreateResponse> {
  const prov = normalizeAPIProvider(req.provider);
  return postPrRemoteCreate(
    {
      confirm_l4: true,
      source_branch: req.source_branch,
      target_branch: req.target_branch,
      title: req.title,
      ...(req.remote_url?.trim() ? { remote_url: req.remote_url.trim() } : {}),
      ...(prov ? { provider: prov } : {}),
      ...(req.description ? { description: req.description } : {}),
      ...(req.draft ? { draft: true } : {}),
      ...(req.reviewers?.length ? { reviewers: req.reviewers } : {}),
    },
    SAME_ORIGIN,
  );
}

export function importPRRemoteComments(
  req: PRRemoteImportCommentsRequest,
): Promise<PRRemoteImportCommentsResponse> {
  const prov = normalizeAPIProvider(req.provider);
  return postPrRemoteImportComments(
    {
      pr_number: req.pr_number,
      ...(req.remote_url?.trim() ? { remote_url: req.remote_url.trim() } : {}),
      ...(prov ? { provider: prov } : {}),
      ...(req.task_key?.trim() ? { task_key: req.task_key.trim() } : {}),
      ...(req.part_key?.trim() ? { part_key: req.part_key.trim() } : {}),
    },
    SAME_ORIGIN,
  );
}

export async function copyPRDescription(
  text: string,
  clipboard?: Pick<Clipboard, "writeText">,
): Promise<boolean> {
  const target = clipboard ?? (typeof navigator !== "undefined" ? navigator.clipboard : undefined);
  if (!target?.writeText) return false;
  await target.writeText(text);
  return true;
}

export function openExternalPRUrl(
  url?: string | null,
  opener?: (url: string, target?: string, features?: string) => unknown,
): boolean {
  if (!isSafeExternalPRUrl(url) || !url) return false;
  const openFn = opener ?? (typeof window !== "undefined" ? window.open : undefined);
  if (!openFn) return false;
  openFn(url, "_blank", "noopener,noreferrer");
  return true;
}

function mergeDeliveryTasks(
  nextTasks?: PRDeliveryTask[],
  prevTasks?: PRDeliveryTask[],
): PRDeliveryTask[] | undefined {
  if (nextTasks && nextTasks.length > 0) return nextTasks;
  return prevTasks;
}

export function applyPublishResult(
  prev: PRPreviewResponse | null,
  res: PRPublishResponse,
  fallback: { source: string; target: string },
): PRPreviewResponse | null {
  if (!prev) return null;
  const nextUrl = res.create_pr_url || res.delivery?.create_pr_url || prev.create_pr_url;
  const nextStatus: PRDeliveryStatus =
    res.delivery?.status ?? (res.published ? "published" : "draft");
  const nextTasks = mergeDeliveryTasks(res.delivery?.tasks, prev.tasks ?? prev.delivery?.tasks);
  const nextDelivery: PRDeliveryRecord = {
    source: res.delivery?.source || prev.delivery?.source || fallback.source,
    target: res.delivery?.target || prev.delivery?.target || fallback.target,
    provider: (res.delivery?.provider ?? prev.delivery?.provider ?? prev.provider) as PRProvider,
    ...prev.delivery,
    ...res.delivery,
    status: nextStatus,
    head_sha: res.head_sha || res.delivery?.head_sha || prev.delivery?.head_sha,
    create_pr_url: nextUrl,
    ...(nextTasks ? { tasks: nextTasks } : {}),
  };
  return {
    ...prev,
    create_pr_url: nextUrl,
    ...(nextTasks ? { tasks: nextTasks } : {}),
    delivery: nextDelivery,
  };
}

export function applySyncResult(
  prev: PRPreviewResponse | null,
  res: PRSyncResponse,
  fallback: { source: string; target: string },
): PRPreviewResponse | null {
  if (!prev || res.status === "not_found") return prev;
  const nextStatus: PRDeliveryStatus =
    res.merged || res.status === "merged" ? "merged" : "published";
  const nextTasks = mergeDeliveryTasks(res.delivery?.tasks, prev.tasks ?? prev.delivery?.tasks);
  const nextDelivery: PRDeliveryRecord = {
    source: res.delivery?.source || prev.delivery?.source || fallback.source,
    target: res.delivery?.target || prev.delivery?.target || fallback.target,
    provider: (res.delivery?.provider ?? prev.delivery?.provider ?? prev.provider) as PRProvider,
    ...prev.delivery,
    ...res.delivery,
    status: nextStatus,
    ...(nextTasks ? { tasks: nextTasks } : {}),
  };
  return {
    ...prev,
    create_pr_url: nextDelivery.create_pr_url || prev.create_pr_url,
    ...(nextTasks ? { tasks: nextTasks } : {}),
    delivery: nextDelivery,
  };
}

export function applyRemoteCreateResult(
  prev: PRPreviewResponse | null,
  res: PRRemoteCreateResponse,
  fallback: { source: string; target: string },
): { preview: PRPreviewResponse | null; remoteStatus: PRRemoteStatusResponse } {
  const remoteStatus: PRRemoteStatusResponse = {
    provider: res.provider,
    number: res.number,
    state: res.state || "open",
    approvals: 0,
    ci_status: "unknown",
    web_url: res.web_url,
    title: res.title,
    token_configured: true,
  };
  if (!prev) return { preview: null, remoteStatus };
  const nextUrl = res.web_url || prev.create_pr_url;
  const nextStatus: PRDeliveryStatus =
    prev.delivery?.status === "merged" ? "merged" : "published";
  const nextDelivery: PRDeliveryRecord = {
    source: prev.delivery?.source || fallback.source,
    target: prev.delivery?.target || fallback.target,
    provider: (res.provider || prev.delivery?.provider || prev.provider) as PRProvider,
    ...prev.delivery,
    status: nextStatus,
    create_pr_url: nextUrl,
  };
  return { preview: { ...prev, create_pr_url: nextUrl, delivery: nextDelivery }, remoteStatus };
}

export function buildPRPreviewQuery(params: {
  mode: PRPublishMode;
  task?: string;
  source: string;
  target: string;
}): { task?: string; source: string; target: string; mode?: PRPublishMode } {
  const trimmedTask = params.task?.trim();
  if (params.mode === "branch") {
    return {
      ...(trimmedTask ? { task: trimmedTask } : {}),
      source: params.source,
      target: params.target,
      mode: "branch",
    };
  }
  return { task: trimmedTask ?? "", source: params.source, target: params.target };
}

export function buildPRPublishPayload(params: {
  mode: PRPublishMode;
  task?: string;
  source: string;
  target: string;
  rev: number;
  title: string;
  previewTitle?: string;
  description: string;
}): PRPublishRequest {
  const trimmedTask = params.task?.trim();
  const fallbackTitle = trimmedTask ? `${trimmedTask}: ${params.source}` : `${params.source} -> ${params.target}`;
  return {
    ...(params.rev > 0 || params.mode === "task" ? { rev: params.rev } : {}),
    ...(trimmedTask ? { task: trimmedTask } : {}),
    source: params.source,
    target: params.target,
    title: params.title.trim() || params.previewTitle || fallbackTitle,
    description: params.description,
    confirm_l4: true,
    mode: params.mode,
  };
}

export function describePRSyncOutcome(
  res: PRSyncResponse,
  target: string,
): { notice: string | null; offerSquashConfirm: boolean } {
  if (res.status === "not_found") {
    return { notice: "Ветка не найдена на remote", offerSquashConfirm: false };
  }
  if (res.merged || res.status === "merged") {
    return {
      notice:
        res.method === "manual_squash"
          ? "Слияние подтверждено вручную (Squash & Merge)"
          : `PR влит в ${target}`,
      offerSquashConfirm: false,
    };
  }
  return {
    notice: "Слияние пока не обнаружено. Если PR влит через Squash & Merge, подтвердите вручную.",
    offerSquashConfirm: true,
  };
}

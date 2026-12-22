import { DeskApiError, deskFetch } from "@/api/mutator";
import { t } from "@/lib/i18n";
import { getDeskBaseUrl } from "./auth-session";

export type CreateTokenRoleOption = "operator" | "member" | "agent";
export type GitSecretProvider = "github" | "gitlab" | "gitea";
export type ProjectMemberRole = "admin" | "maintainer" | "member" | "viewer";

export interface ApiTokenSummary {
  id: number;
  prefix: string;
  actor_id: string;
  role: string;
  project_ids: string[];
  scopes: string[];
  label: string;
  expires_at?: string | null;
  revoked_at?: string | null;
  last_used_at?: string | null;
  created_at: string;
}

export interface CreateApiTokenParams {
  label: string;
  role: CreateTokenRoleOption;
  expiresInDays?: number;
}

export interface CreatedApiTokenResponse {
  token: string;
  record: ApiTokenSummary;
}

export interface GitSecretSummary {
  id?: number;
  provider: string;
  host: string;
  scope_kind: string;
  key_id?: string;
  expires_at?: string | null;
  updated_at?: string;
  created_at?: string;
}

export interface UpsertGitSecretParams {
  provider: GitSecretProvider;
  host: string;
  scope_kind?: string;
  token: string;
}

export interface ProjectMemberSummary {
  actor_id: string;
  role: ProjectMemberRole;
  display_name: string;
  login?: string;
  email?: string;
  synced_from_git_perm?: string;
  updated_at?: string;
}

export type AuthManagementScope = "tokens" | "git-secrets" | "members";

interface ApiTokenListResponse {
  tokens?: Partial<ApiTokenSummary>[];
}

interface CreateApiTokenRequestBody {
  label: string;
  kind: "agent" | "pat";
  role?: "agent" | "member";
  expires_in_days?: number;
}

interface CreatedApiTokenPayload {
  token?: string;
  record?: Partial<ApiTokenSummary>;
}

interface GitSecretListResponse {
  secrets?: Partial<GitSecretSummary>[];
  items?: Partial<GitSecretSummary>[];
}

interface SaveGitSecretResponse extends Partial<GitSecretSummary> {
  secret?: Partial<GitSecretSummary>;
}

interface RawMemberRecord {
  actor_id?: string;
  role?: string;
  display_name?: string;
  actor_display_name?: string;
  login?: string;
  email?: string;
  git_email?: string;
  actor_git_email?: string;
  git_name?: string;
  actor_git_name?: string;
  synced_from_git_perm?: string;
  updated_at?: string;
}

interface ProjectMemberListResponse {
  members?: RawMemberRecord[];
}

const DEFAULT_GIT_HOSTS: Record<GitSecretProvider, string> = {
  github: "github.com",
  gitlab: "gitlab.com",
  gitea: "",
};

export function isProjectMemberRole(value: string): value is ProjectMemberRole {
  return (
    value === "admin" ||
    value === "maintainer" ||
    value === "member" ||
    value === "viewer"
  );
}

export function isGitSecretProvider(value: string): value is GitSecretProvider {
  return value === "github" || value === "gitlab" || value === "gitea";
}

export function isCreateTokenRoleOption(value: string): value is CreateTokenRoleOption {
  return value === "operator" || value === "member" || value === "agent";
}

export function defaultGitHostForProvider(provider: GitSecretProvider): string {
  return DEFAULT_GIT_HOSTS[provider] ?? "";
}

export function resolveCliServerOrigin(originOverride?: string): string {
  if (originOverride?.trim()) {
    return originOverride.trim().replace(/\/+$/, "");
  }
  const base = getDeskBaseUrl();
  if (/^https?:\/\//i.test(base)) return base.replace(/\/+$/, "");
  if (typeof window !== "undefined" && window.location?.origin) {
    return `${window.location.origin}${base}`.replace(/\/+$/, "");
  }
  return base || "https://vernier.example.com";
}

export function buildCliLoginCommand(token: string, originOverride?: string): string {
  const origin = resolveCliServerOrigin(originOverride);
  return `vrn login --server ${origin} --token ${token}`;
}

export function formatAuthManagementError(
  err: unknown,
  scope: AuthManagementScope,
  fallback: string,
): string {
  if (err instanceof DeskApiError) {
    const rawDetail = (err.detail || err.message || "").trim();
    const isGeneric =
      !rawDetail ||
      /^HTTP \d+$/.test(rawDetail) ||
      /^(Unauthorized|Forbidden|Service Unavailable)$/i.test(rawDetail);

    if (err.status === 401) {
      return isGeneric ? t("auth.errorSessionExpired") : rawDetail;
    }
    if (err.status === 403) {
      return isGeneric ? t("auth.errorForbidden") : rawDetail;
    }
    if (err.status === 503) {
      if (scope === "git-secrets") {
        if (/VRN_MASTER_KEY|master/i.test(rawDetail)) return rawDetail;
        const base = t("auth.errorMasterKeyMissing");
        return isGeneric ? base : `${base} (${rawDetail})`;
      }
      return isGeneric ? t("auth.errorServiceUnavailable") : rawDetail;
    }
    return isGeneric ? fallback : rawDetail;
  }
  return err instanceof Error && err.message ? err.message : fallback;
}

function normalizeToken(raw: Partial<ApiTokenSummary>): ApiTokenSummary | null {
  if (typeof raw.id !== "number") return null;
  return {
    id: raw.id,
    prefix: (raw.prefix ?? "vrn_pat_").trim(),
    actor_id: (raw.actor_id ?? "").trim(),
    role: (raw.role ?? "member").trim(),
    project_ids: Array.isArray(raw.project_ids) ? raw.project_ids : [],
    scopes: Array.isArray(raw.scopes) ? raw.scopes : [],
    label: (raw.label ?? "").trim(),
    expires_at: raw.expires_at ?? null,
    revoked_at: raw.revoked_at ?? null,
    last_used_at: raw.last_used_at ?? null,
    created_at: (raw.created_at ?? "").trim(),
  };
}

export async function listApiTokens(): Promise<ApiTokenSummary[]> {
  const data = await deskFetch<ApiTokenListResponse | Partial<ApiTokenSummary>[] | undefined>(
    "/api/auth/tokens",
    {
      method: "GET",
      credentials: "same-origin",
    },
  );
  const rawList = Array.isArray(data) ? data : (data?.tokens ?? []);
  return rawList
    .map(normalizeToken)
    .filter((item): item is ApiTokenSummary => item !== null && !item.revoked_at);
}

export async function createApiToken(
  params: CreateApiTokenParams,
): Promise<CreatedApiTokenResponse> {
  const payload: CreateApiTokenRequestBody = {
    label: params.label.trim(),
    kind: params.role === "agent" ? "agent" : "pat",
  };
  if (params.role === "agent" || params.role === "member") {
    payload.role = params.role;
  }
  if (params.expiresInDays && params.expiresInDays > 0) {
    payload.expires_in_days = params.expiresInDays;
  }

  const data = await deskFetch<CreatedApiTokenPayload | undefined>("/api/auth/tokens", {
    method: "POST",
    credentials: "same-origin",
    body: JSON.stringify(payload),
  });
  const token = (data?.token ?? "").trim();
  const record = normalizeToken(data?.record ?? {}) ?? {
    id: Date.now(),
    prefix: params.role === "agent" ? "vrn_agt_" : "vrn_pat_",
    actor_id: "",
    role: params.role,
    project_ids: [],
    scopes: [],
    label: params.label.trim(),
    created_at: new Date().toISOString(),
  };
  return { token, record };
}

export async function revokeApiToken(id: number): Promise<void> {
  await deskFetch<void>(`/api/auth/tokens/${encodeURIComponent(String(id))}`, {
    method: "DELETE",
    credentials: "same-origin",
  });
}

function normalizeGitSecret(raw: Partial<GitSecretSummary>): GitSecretSummary | null {
  const provider = (raw.provider ?? "").trim();
  const host = (raw.host ?? "").trim();
  if (!provider || !host) return null;
  return {
    id: typeof raw.id === "number" ? raw.id : undefined,
    provider,
    host,
    scope_kind: (raw.scope_kind ?? "pr_publish").trim() || "pr_publish",
    key_id: raw.key_id?.trim() || undefined,
    expires_at: raw.expires_at ?? null,
    updated_at: raw.updated_at?.trim() || raw.created_at?.trim() || undefined,
    created_at: raw.created_at?.trim() || undefined,
  };
}

export async function listGitSecrets(): Promise<GitSecretSummary[]> {
  const data = await deskFetch<GitSecretListResponse | Partial<GitSecretSummary>[] | undefined>(
    "/api/auth/git-secrets",
    {
      method: "GET",
      credentials: "same-origin",
    },
  );
  const rawList = Array.isArray(data) ? data : (data?.secrets ?? data?.items ?? []);
  return rawList
    .map(normalizeGitSecret)
    .filter((item): item is GitSecretSummary => item !== null);
}

export async function saveGitSecret(
  params: UpsertGitSecretParams,
): Promise<GitSecretSummary | null> {
  const data = await deskFetch<SaveGitSecretResponse | undefined>("/api/auth/git-secrets", {
    method: "PUT",
    credentials: "same-origin",
    body: JSON.stringify({
      provider: params.provider,
      host: params.host.trim(),
      scope_kind: params.scope_kind?.trim() || "pr_publish",
      token: params.token.trim(),
    }),
  });
  if (!data) return null;
  return normalizeGitSecret(data.secret ?? data);
}

export async function deleteGitSecret(target: {
  provider: string;
  host: string;
  scope_kind: string;
}): Promise<void> {
  const query = new URLSearchParams({
    provider: target.provider,
    host: target.host,
    scope_kind: target.scope_kind || "pr_publish",
  });
  await deskFetch<void>(`/api/auth/git-secrets?${query.toString()}`, {
    method: "DELETE",
    credentials: "same-origin",
  });
}

function normalizeMember(raw: RawMemberRecord): ProjectMemberSummary | null {
  const actorId = (raw.actor_id ?? "").trim();
  if (!actorId) return null;
  const rawRole = (raw.role ?? "member").trim().toLowerCase();
  const role: ProjectMemberRole = isProjectMemberRole(rawRole) ? rawRole : "member";
  const displayName = (
    raw.display_name ||
    raw.actor_display_name ||
    raw.git_name ||
    raw.actor_git_name ||
    raw.login ||
    actorId
  ).trim();
  const email = (raw.email || raw.git_email || raw.actor_git_email || "").trim() || undefined;
  return {
    actor_id: actorId,
    role,
    display_name: displayName,
    login: raw.login?.trim() || undefined,
    email,
    synced_from_git_perm: raw.synced_from_git_perm?.trim() || undefined,
    updated_at: raw.updated_at?.trim() || undefined,
  };
}

export async function listProjectMembers(): Promise<ProjectMemberSummary[]> {
  const data = await deskFetch<ProjectMemberListResponse | RawMemberRecord[] | undefined>(
    "/api/auth/members",
    {
      method: "GET",
      credentials: "same-origin",
    },
  );
  const rawList = Array.isArray(data) ? data : (data?.members ?? []);
  return rawList
    .map(normalizeMember)
    .filter((item): item is ProjectMemberSummary => item !== null);
}

export async function upsertProjectMember(
  actorId: string,
  role: ProjectMemberRole,
): Promise<void> {
  await deskFetch<void>("/api/auth/members", {
    method: "POST",
    credentials: "same-origin",
    body: JSON.stringify({
      actor_id: actorId.trim(),
      role,
    }),
  });
}

export async function deleteProjectMember(actorId: string): Promise<void> {
  await deskFetch<void>(`/api/auth/members/${encodeURIComponent(actorId.trim())}`, {
    method: "DELETE",
    credentials: "same-origin",
  });
}

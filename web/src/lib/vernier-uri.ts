/** Wire grammar and address types from ADR-0057. */
export const MAX_URI_BYTES = 8192;
const MAX_ACTION_URI_BYTES = 64 * 1024;

export type VernierUriErrorCode = "invalid_uri" | "revision_unavailable";

export class VernierUriError extends Error {
  constructor(public readonly code: VernierUriErrorCode) {
    super(code);
    this.name = "VernierUriError";
  }
}

export type Authority = {
  kind: "self" | "local" | "instance" | "channel" | "dns";
  value?: string;
  port?: number;
};

type NumericKind = "task" | "request" | "run" | "wave" | "letter";
const GIT_KEY_KINDS = { adr: "adr", c4: "c4_component", specs: "spec" } as const;
type GitKind = "file" | (typeof GIT_KEY_KINDS)[keyof typeof GIT_KEY_KINDS];

export type ResourceKind =
  NumericKind | GitKind | "signal" | "published_result" | "knowledge_document" | "memory_entry";

export interface ObjectId {
  number?: number;
  key?: string;
  path?: string[];
}

/** An omitted revision selects the current version. */
export type Revision =
  | { kind: "git_ref" | "git_commit"; value: string }
  | { kind: "signal_revision" | "result_revision"; number: number };

interface Resource {
  kind: ResourceKind;
  object_id: ObjectId;
  revision?: Revision;
}

export interface ParsedUri extends Resource {
  authority: Authority;
  project?: string;
  repository?: string;
  task_prefix?: string;
  tier?: "l0" | "l1" | "l2";
  view?: string;
  fragment?: string;
}

/** A trusted resolution supplies stable IDs for the parsed selectors. */
export interface ResourceRef extends Resource {
  instance_id?: string;
  project_id?: string;
  repository_id?: string;
  channel_id?: string;
}

export type ActionUri =
  | { kind: "show" | "search"; project?: string }
  | { kind: "new"; project?: string; title?: string; body?: string }
  | { kind: "open"; target: ParsedUri }
  | { kind: "auth-callback"; state: string; code?: string; error?: string };

export interface LegacyAlias {
  kind: "viking_resources" | "vernier_resources" | "rag" | "task" | "result";
  scope?: "git" | "local";
  repo_key?: string;
  scope_only?: true;
  project?: string;
  object_id?: ObjectId;
  revision?: Revision;
  fragment?: string;
}

const UUID = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i;
const NIL_UUID = "00000000-0000-0000-0000-000000000000";
const CHANNEL_ID = /^[0-9a-f]{32}$/i;
const DECIMAL = /^[0-9]+$/;
const OID = /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/i;

function invalid(): never {
  throw new VernierUriError("invalid_uri");
}

function cut(value: string, separator: string): [string, string?] {
  const index = value.indexOf(separator);
  return index < 0 ? [value] : [value.slice(0, index), value.slice(index + separator.length)];
}

function splitUri(raw: string, limit: number) {
  // On the wire only printable ASCII is legal, so code units equal bytes.
  if (raw.length > limit || /[^!-~]|\\/.test(raw)) invalid();
  const [scheme, rest] = cut(raw, "://");
  if (rest === undefined) invalid();
  const [beforeFragment, fragment] = cut(rest, "#");
  const [beforeQuery, query] = cut(beforeFragment, "?");
  const [authority, path] = cut(beforeQuery, "/");
  if (!authority) invalid();
  return { scheme: scheme.toLowerCase(), authority, path, query, fragment };
}

function isUuid(value: string): boolean {
  return UUID.test(value) && value !== NIL_UUID;
}

function positiveNumber(value: string): number {
  const number = Number(value);
  if (!/^[1-9][0-9]*$/.test(value) || !Number.isSafeInteger(number)) invalid();
  return number;
}

function parseAuthority(raw: string): Authority {
  const [host, rawPort] = cut(raw.toLowerCase(), ":");
  if (!host.includes(".")) {
    if (rawPort !== undefined) invalid();
    if (host === "self" || host === "local") return { kind: host };
    const value = host.slice(2);
    if (host.startsWith("s-") && isUuid(value)) return { kind: "instance", value };
    if (host.startsWith("c-") && CHANNEL_ID.test(value)) return { kind: "channel", value };
    invalid();
  }
  const labels = host.split(".");
  if (
    host.length > 253 ||
    labels.some((label) => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label)) ||
    DECIMAL.test(labels[labels.length - 1]) ||
    (labels.length <= 4 && labels.every((label) => /^(?:[0-9]+|0x[0-9a-f]+)$/.test(label)))
  ) {
    invalid();
  }
  const port = rawPort === undefined ? 443 : positiveNumber(rawPort);
  if (port > 65535) invalid();
  return { kind: "dns", value: host, ...(port !== 443 && { port }) };
}

function decodeValue(raw: string, clientQuery = false): string {
  const allowed = clientQuery ? /^[A-Za-z0-9._~%!$'()*+,;=:@/?-]*$/ : /^[A-Za-z0-9._~%-]*$/;
  if (!allowed.test(raw) || (!clientQuery && /%(?:2d|2f|5c|25)/i.test(raw))) invalid();
  let decoded: string;
  try {
    decoded = decodeURIComponent(raw);
  } catch {
    invalid();
  }
  const controlCheck = clientQuery ? decoded.replace(/[\t\r\n]/g, "") : decoded;
  if (/\p{Cc}/u.test(controlCheck)) invalid();
  return decoded;
}

function decodeSegment(raw: string): string {
  const value = decodeValue(raw);
  if (!value || value === "." || value === ".." || value.includes(":")) invalid();
  return value;
}

function slug(value: string, local = false): string {
  if (!/^[a-z0-9][a-z0-9._~-]*$/.test(value) || (!local && value.includes("~"))) invalid();
  return value;
}

function parseProject(parts: string[], local: boolean): string | undefined {
  if (parts.length === 0) return undefined;
  if (parts[0] === "this" && parts.length === 1) return "this";
  if (parts[0] === "id" && parts.length === 2) {
    const id = decodeSegment(parts[1]);
    if (!isUuid(id)) invalid();
    return `id/${id.toLowerCase()}`;
  }
  const names = parts.map(decodeSegment);
  if (names[0] === "id" || names[0] === "this") invalid();
  return names.map((name) => slug(name, local)).join("/");
}

function parseNumeric(kind: NumericKind, parts: string[]): Resource & { task_prefix?: string } {
  if (parts.length !== 2) invalid();
  const id = decodeSegment(parts[1]);
  if (kind === "task" && id.includes("-")) {
    const [prefix, number = ""] = cut(id, "-");
    if (!/^[A-Z][A-Z0-9]{1,9}$/.test(prefix) || prefix === "MAIL") invalid();
    return { kind, object_id: { number: positiveNumber(number) }, task_prefix: prefix };
  }
  return { kind, object_id: { number: positiveNumber(id) } };
}

function parseRevisionResource(kind: "signal" | "published_result", parts: string[]): Resource {
  if (parts.length !== 2 && (parts.length !== 4 || parts[2] !== "revisions")) invalid();
  const resource: Resource = { kind, object_id: { key: decodeSegment(parts[1]) } };
  if (parts.length === 4) {
    resource.revision = {
      kind: kind === "signal" ? "signal_revision" : "result_revision",
      number: positiveNumber(decodeSegment(parts[3])),
    };
  }
  return resource;
}

function parseGitResource(parts: string[]): Resource {
  if (parts.length < 2) invalid();
  const [branch, rawKey] = parts;
  if (branch === "files") return { kind: "file", object_id: { path: parts.slice(1).map(decodeSegment) } };
  if (parts.length !== 2 || !Object.hasOwn(GIT_KEY_KINDS, branch)) invalid();
  const kind = GIT_KEY_KINDS[branch as keyof typeof GIT_KEY_KINDS];
  const key = decodeSegment(rawKey);
  if (kind === "adr" && !/^ADR-[0-9]{4}$/.test(key)) invalid();
  return { kind, object_id: { key: kind === "adr" ? key : slug(key) } };
}

function parseResource(parts: string[], local: boolean): Omit<ParsedUri, "authority"> {
  if (parts.length < 2) invalid();
  const branch = parts[0];
  switch (branch) {
    case "repos": {
      const key = decodeSegment(parts[1]);
      if (key === NIL_UUID) invalid();
      const repository = isUuid(key) ? key.toLowerCase() : slug(key, local);
      return { ...parseGitResource(parts.slice(2)), repository };
    }
    case "tasks":
    case "requests":
    case "runs":
    case "waves":
    case "letters":
      return parseNumeric(branch.slice(0, -1) as NumericKind, parts);
    case "signals":
    case "results":
      return parseRevisionResource(branch === "signals" ? "signal" : "published_result", parts);
    case "knowledge":
    case "memory": {
      if (branch === "knowledge" && parts[1] !== "sources") invalid();
      const start = branch === "knowledge" ? 2 : 1;
      if (parts.length < start + 2) invalid();
      return {
        kind: branch === "knowledge" ? "knowledge_document" : "memory_entry",
        object_id: {
          key: slug(decodeSegment(parts[start])),
          path: parts.slice(start + 1).map(decodeSegment),
        },
      };
    }
    default:
      return parseGitResource(parts);
  }
}

function queryPairs(query: string): Map<string, string> {
  const pairs = new Map<string, string>();
  for (const pair of query.split("&")) {
    const [key, value] = cut(pair, "=");
    if (value === undefined || pairs.has(key)) invalid();
    pairs.set(key, value);
  }
  return pairs;
}

function isGit(kind: ResourceKind): boolean {
  return kind === "file" || kind === "adr" || kind === "c4_component" || kind === "spec";
}

function parseGitRef(raw: string): string {
  const parts = raw.split("/");
  if (parts.length < 2 || parts[0] !== "refs") invalid();
  const names = parts.map(decodeSegment);
  const ref = names.join("/");
  // Git rejects dot-prefixed/lock components, reflog syntax and reserved bytes.
  const invalidComponent = /^\.|\.lock$|\.\.|@\{|[ ~^?*\[]/;
  if (names.some((name) => invalidComponent.test(name)) || ref.endsWith(".")) invalid();
  return ref;
}

function parseResourceQuery(query: string, parsed: ParsedUri): void {
  for (const [key, raw] of queryPairs(query)) {
    switch (key) {
      case "at":
      case "ref": {
        if (!isGit(parsed.kind) || parsed.revision) invalid();
        if (key === "ref") {
          parsed.revision = { kind: "git_ref", value: parseGitRef(raw) };
        } else {
          const value = decodeSegment(raw);
          if (!OID.test(value)) invalid();
          parsed.revision = { kind: "git_commit", value: value.toLowerCase() };
        }
        break;
      }
      case "tier": {
        const tier = decodeSegment(raw);
        if (tier !== "l0" && tier !== "l1" && tier !== "l2") invalid();
        parsed.tier = tier;
        break;
      }
      case "view":
        parsed.view = slug(decodeSegment(raw));
        break;
      default:
        invalid();
    }
  }
}

function parseFragment(raw: string): string {
  const [key, tail] = cut(raw, "=");
  if (tail !== undefined && (key === "chunk" || key === "sym")) {
    const value = decodeValue(tail);
    if (!value) invalid();
    return `${key}=${value}`;
  }
  const anchor = decodeValue(raw);
  if (!anchor || anchor === "s-" || /^(?:chunk|sym)=/.test(anchor)) invalid();
  if (anchor === "L" || /^L[0-9]/.test(anchor)) {
    const [first, last] = cut(anchor.slice(1), "-L");
    const start = positiveNumber(first);
    if (last !== undefined && start > positiveNumber(last)) invalid();
  }
  return anchor;
}

/** Parses a resource link from its original wire text. */
export function parseVernierUri(raw: string): ParsedUri {
  const wire = splitUri(raw, MAX_URI_BYTES);
  if (wire.scheme !== "vernier" || wire.path === undefined) invalid();
  const authority = parseAuthority(wire.authority);
  const parts = wire.path.split("/");
  const marker = parts.indexOf("-");
  if (marker < 0) invalid();
  const local = authority.kind === "local";
  const project = parseProject(parts.slice(0, marker), local);
  const resource = parseResource(parts.slice(marker + 1), local);
  if (authority.kind === "channel" && (marker !== 0 || resource.kind !== "published_result")) invalid();
  const parsed: ParsedUri = { authority, ...resource, ...(project && { project }) };
  if (wire.query !== undefined) parseResourceQuery(wire.query, parsed);
  if (wire.fragment !== undefined) parsed.fragment = parseFragment(wire.fragment);
  return parsed;
}

function encode(value: string): string {
  try {
    return encodeURIComponent(value).replace(
      /[!'()*]/g,
      (char) => `%${char.charCodeAt(0).toString(16).toUpperCase()}`,
    );
  } catch {
    return invalid();
  }
}

function encodePath(parts: string[]): string {
  return parts.map(encode).join("/");
}

function formatAuthority({ kind, value, port }: Authority): string {
  if (kind === "self" || kind === "local") return kind;
  if (!value) invalid();
  if (kind === "instance") return `s-${value}`;
  if (kind === "channel") return `c-${value}`;
  return port === undefined ? value : `${value}:${port}`;
}

function formatResource(uri: ParsedUri): string {
  const { kind, object_id: id, revision, task_prefix: prefix } = uri;
  const key = encode(id.key ?? "");
  switch (kind) {
    case "task":
      return `tasks/${prefix ? `${encode(prefix)}-` : ""}${id.number}`;
    case "request":
    case "run":
    case "wave":
    case "letter":
      return `${kind}s/${id.number}`;
    case "signal":
    case "published_result": {
      const branch = kind === "signal" ? "signals" : "results";
      const hasRevision = revision?.kind === "signal_revision" || revision?.kind === "result_revision";
      return `${branch}/${key}${hasRevision ? `/revisions/${revision.number}` : ""}`;
    }
    case "knowledge_document":
      return `knowledge/sources/${key}/${encodePath(id.path ?? [])}`;
    case "memory_entry":
      return `memory/${key}/${encodePath(id.path ?? [])}`;
    case "file":
      return `files/${encodePath(id.path ?? [])}`;
    case "adr":
      return `adr/${key}`;
    case "c4_component":
      return `c4/${key}`;
    case "spec":
      return `specs/${key}`;
  }
}

function sameAddress(a: ParsedUri, b: ParsedUri): boolean {
  const fields = ["project", "repository", "kind", "task_prefix", "tier", "view", "fragment"] as const;
  const aPath = a.object_id.path ?? [];
  const bPath = b.object_id.path ?? [];
  return (
    fields.every((field) => a[field] === b[field]) &&
    a.authority.kind === b.authority.kind &&
    a.authority.value === b.authority.value &&
    a.authority.port === b.authority.port &&
    a.object_id.number === b.object_id.number &&
    a.object_id.key === b.object_id.key &&
    aPath.length === bPath.length &&
    aPath.every((part, index) => part === bPath[index]) &&
    a.revision?.kind === b.revision?.kind &&
    (a.revision && "value" in a.revision ? a.revision.value : undefined) ===
      (b.revision && "value" in b.revision ? b.revision.value : undefined) &&
    (a.revision && "number" in a.revision ? a.revision.number : undefined) ===
      (b.revision && "number" in b.revision ? b.revision.number : undefined)
  );
}

/** Serializes a resource link with its selectors and presentation options. */
export function displayVernierUri(uri: ParsedUri): string {
  const { project, repository, revision, tier, view, fragment } = uri;
  const scope = project ? `/${encodePath(project.split("/"))}` : "";
  const repo = repository ? `repos/${encode(repository)}/` : "";
  const query = [];
  if (revision?.kind === "git_commit") query.push(`at=${encode(revision.value)}`);
  if (revision?.kind === "git_ref") query.push(`ref=${encodePath(revision.value.split("/"))}`);
  if (tier) query.push(`tier=${encode(tier)}`);
  if (view) query.push(`view=${encode(view)}`);
  let formatted = `vernier://${formatAuthority(uri.authority)}${scope}/-/${repo}${formatResource(uri)}`;
  if (query.length) formatted += `?${query.join("&")}`;
  if (fragment) {
    const [key, tail] = cut(fragment, "=");
    formatted +=
      tail !== undefined && (key === "chunk" || key === "sym")
        ? `#${key}=${encode(tail)}`
        : `#${encode(fragment)}`;
  }
  if (!sameAddress(uri, parseVernierUri(formatted))) invalid();
  return formatted;
}

/** Serializes the stable scope, resource ID and revision of a resolved address. */
export function canonicalVernierUri(ref: ResourceRef): string {
  const { channel_id, instance_id, project_id, repository_id, kind, object_id } = ref;
  const revision =
    ref.revision?.kind === "git_commit"
      ? { ...ref.revision, value: ref.revision.value.toLowerCase() }
      : ref.revision;
  const resource = { kind, object_id, revision };
  if (channel_id !== undefined) {
    const internalId = instance_id ?? project_id ?? repository_id;
    if (!CHANNEL_ID.test(channel_id) || internalId !== undefined) invalid();
    return displayVernierUri({
      ...resource,
      authority: { kind: "channel", value: channel_id.toLowerCase() },
    });
  }
  if (!instance_id || !isUuid(instance_id) || !project_id || !isUuid(project_id)) invalid();
  if (isGit(kind) ? !repository_id || !isUuid(repository_id) : repository_id !== undefined) invalid();
  return displayVernierUri({
    ...resource,
    authority: { kind: "instance", value: instance_id.toLowerCase() },
    project: `id/${project_id.toLowerCase()}`,
    repository: repository_id?.toLowerCase(),
  });
}

/** The caller supplies an immutable revision confirmed by the authoritative source. */
export function pinnedVernierUri(ref: ResourceRef): string {
  const canonical = canonicalVernierUri(ref);
  const kind = ref.revision?.kind;
  if (kind !== "git_commit" && kind !== "signal_revision" && kind !== "result_revision") {
    throw new VernierUriError("revision_unavailable");
  }
  return canonical;
}

function projectKey(value: string): string {
  if (!/^[0-9a-f]{64}$/.test(value)) invalid();
  return value;
}

const OAUTH_ERRORS = new Set([
  "invalid_request",
  "unauthorized_client",
  "access_denied",
  "unsupported_response_type",
  "invalid_scope",
  "server_error",
  "temporarily_unavailable",
]);

function parseAuthCallback(pairs: Map<string, string>): ActionUri {
  const state = decodeValue(pairs.get("state") ?? "", true);
  if (pairs.size !== 2 || !state || /\p{White_Space}/u.test(state)) invalid();
  if (pairs.has("error")) {
    const error = decodeValue(pairs.get("error") ?? "", true);
    if (!OAUTH_ERRORS.has(error)) invalid();
    return { kind: "auth-callback", state, error };
  }
  const code = decodeValue(pairs.get("code") ?? "", true);
  if (!code || /\p{White_Space}/u.test(code)) invalid();
  return { kind: "auth-callback", state, code };
}

/** Parses OS actions separately from resource links. OAuth fields are transient. */
export function parseVernierAction(raw: string): ActionUri {
  const wire = splitUri(raw, MAX_ACTION_URI_BYTES);
  if (wire.scheme !== "vernier" || wire.path !== undefined || wire.fragment !== undefined) invalid();
  const kind = wire.authority.toLowerCase();
  const pairs = wire.query === undefined ? new Map<string, string>() : queryPairs(wire.query);
  switch (kind) {
    case "open": {
      const uri = pairs.get("uri");
      if (pairs.size !== 1 || uri === undefined) invalid();
      return { kind, target: parseVernierUri(decodeValue(uri, true)) };
    }
    case "auth-callback":
      return parseAuthCallback(pairs);
    case "show":
    case "search":
    case "new": {
      const action: Extract<ActionUri, { kind: "show" | "search" | "new" }> = { kind };
      for (const [key, value] of pairs) {
        const decoded = decodeValue(value, true);
        if (key === "project") action.project = projectKey(decoded);
        else if (action.kind === "new" && key === "title") {
          if ([...decoded].length > 160 || /\p{Cc}/u.test(decoded)) invalid();
          if (decoded) action.title = decoded;
        } else if (action.kind === "new" && key === "body") {
          if (decoded) action.body = decoded;
        } else invalid();
      }
      return action;
    }
    default:
      return invalid();
  }
}

function parseLegacyResource(wire: ReturnType<typeof splitUri>, parts: string[]): LegacyAlias {
  const [scope, ...rest] = parts;
  if (
    (scope !== "local" && scope !== "git") ||
    wire.query !== undefined ||
    wire.fragment !== undefined ||
    /%2e/i.test(wire.path ?? "")
  )
    invalid();
  const scopeOnly = rest[rest.length - 1] === "";
  if (scopeOnly) rest.pop();
  const path = rest.map(decodeSegment);
  const alias: LegacyAlias = {
    kind: wire.scheme === "viking" ? "viking_resources" : "vernier_resources",
    scope,
  };
  if (scope === "git") {
    const key = path.shift();
    if (!key) invalid();
    alias.repo_key = key;
  }
  if (scopeOnly || (scope === "git" && !path.length)) alias.scope_only = true;
  if (path.length) alias.object_id = { path };
  else if (!alias.scope_only) invalid();
  return alias;
}

/** Parses historical aliases at their original entry points. */
export function parseVernierLegacy(raw: string): LegacyAlias {
  const wire = splitUri(raw, MAX_URI_BYTES);
  if (wire.path === undefined) invalid();
  const parts = wire.path.split("/");
  const host = wire.authority.toLowerCase();
  if (wire.scheme === "vernier" && parts.includes("-")) invalid();
  if (wire.scheme === "rag") {
    if (wire.query !== undefined || !/^[A-Za-z0-9][A-Za-z0-9._~-]*$/.test(wire.authority)) invalid();
    const alias: LegacyAlias = {
      kind: "rag",
      object_id: { key: wire.authority, path: parts.map(decodeSegment) },
    };
    if (wire.fragment !== undefined) alias.fragment = parseFragment(wire.fragment);
    return alias;
  }
  if ((wire.scheme === "vernier" || wire.scheme === "viking") && host === "resources") {
    return parseLegacyResource(wire, parts);
  }
  if (wire.scheme !== "vernier" || wire.fragment !== undefined) invalid();
  if (host === "task" && parts.length === 1) {
    const alias: LegacyAlias = { kind: "task", object_id: { number: positiveNumber(parts[0]) } };
    if (wire.query !== undefined) {
      const pairs = queryPairs(wire.query);
      const project = pairs.get("project");
      if (pairs.size !== 1 || project === undefined) invalid();
      alias.project = projectKey(decodeValue(project, true));
    }
    return alias;
  }
  if (host === "results" && wire.query === undefined) {
    const { object_id, revision } = parseRevisionResource("published_result", [host, ...parts]);
    return { kind: "result", object_id, ...(revision && { revision }) };
  }
  return invalid();
}

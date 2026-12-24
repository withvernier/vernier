import { describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import {
  type ActionUri,
  canonicalVernierUri,
  displayVernierUri,
  type LegacyAlias,
  MAX_URI_BYTES,
  type ParsedUri,
  parseVernierAction,
  parseVernierLegacy,
  parseVernierUri,
  pinnedVernierUri,
  type ResourceRef,
  VernierUriError,
  type VernierUriErrorCode,
} from "./vernier-uri";

type Vector = {
  name: string;
  input: string;
} & (
  | {
      stage: "parse";
      code?: VernierUriErrorCode;
      parsed?: ParsedUri;
      display?: string;
      ref?: ResourceRef;
      canonical?: string;
      pinned?: string;
      pin_code?: VernierUriErrorCode;
    }
  | { stage: "action"; code?: VernierUriErrorCode; action?: ActionUri }
  | { stage: "legacy"; code?: VernierUriErrorCode; alias?: LegacyAlias }
  | { stage: "resolve" | "read"; code: string }
);

const vectors = JSON.parse(
  readFileSync(new URL("../../../internal/vernieruri/testdata/vectors.json", import.meta.url), "utf8"),
) as Vector[];

function checkResult<T>(run: () => T, code?: VernierUriErrorCode): T | undefined {
  let result: T;
  try {
    result = run();
  } catch (error) {
    if (!code || !(error instanceof VernierUriError)) throw error;
    expect(error.code).toBe(code);
    expect(error.message).toBe(code);
    return undefined;
  }
  expect(code).toBeUndefined();
  return result;
}

function refFromCanonical(parsed: ParsedUri): ResourceRef {
  const { authority, kind, object_id, project, repository, revision } = parsed;
  const resource = { kind, object_id, ...(revision && { revision }) };
  if (authority.kind === "channel") return { ...resource, channel_id: authority.value };
  expect(authority.kind).toBe("instance");
  expect(project?.startsWith("id/")).toBe(true);
  return {
    ...resource,
    instance_id: authority.value,
    project_id: project?.slice(3),
    ...(repository && { repository_id: repository }),
  };
}

function checkResourceVector(vector: Extract<Vector, { stage: "parse" }>): void {
  const parsed = checkResult(() => parseVernierUri(vector.input), vector.code);
  expect(parsed).toStrictEqual(vector.parsed);
  if (!parsed) return;

  const display = displayVernierUri(parsed);
  expect(display).toBe(vector.display);
  expect(parseVernierUri(display)).toStrictEqual(parsed);
  expect(() => parseVernierAction(vector.input)).toThrow("invalid_uri");
  expect(() => parseVernierLegacy(vector.input)).toThrow("invalid_uri");
  if (!vector.ref) return;

  const ref = vector.ref;
  expect(parsed.kind).toBe(ref.kind);
  expect(parsed.object_id).toStrictEqual(ref.object_id);
  expect(parsed.revision).toStrictEqual(ref.revision);

  const canonical = canonicalVernierUri(ref);
  expect(canonical).toBe(vector.canonical);
  expect(refFromCanonical(parseVernierUri(canonical))).toStrictEqual(ref);

  const pinned = checkResult(() => pinnedVernierUri(ref), vector.pin_code);
  expect(pinned).toBe(vector.pinned);
  if (pinned) expect(refFromCanonical(parseVernierUri(pinned))).toStrictEqual(ref);
}

describe("ADR-0057 shared URI vectors", () => {
  for (const vector of vectors) {
    it(`${vector.stage}: ${vector.name}`, () => {
      switch (vector.stage) {
        case "parse":
          checkResourceVector(vector);
          break;
        case "action":
          expect(checkResult(() => parseVernierAction(vector.input), vector.code)).toStrictEqual(
            vector.action,
          );
          expect(() => parseVernierUri(vector.input)).toThrow("invalid_uri");
          break;
        case "legacy":
          expect(checkResult(() => parseVernierLegacy(vector.input), vector.code)).toStrictEqual(
            vector.alias,
          );
          expect(() => parseVernierUri(vector.input)).toThrow("invalid_uri");
          break;
        case "resolve":
        case "read": {
          // As in the Go suite, the URI library checks syntax for downstream cases.
          const parsed = parseVernierUri(vector.input);
          expect(parseVernierUri(displayVernierUri(parsed))).toStrictEqual(parsed);
          break;
        }
        default:
          throw new Error(`Unknown URI vector stage: ${JSON.stringify(vector)}`);
      }
    });
  }
});

describe("URI parser and serializer boundaries", () => {
  it("enforces the resource wire-byte limit", () => {
    const prefix = "vernier://self/-/files/";
    const atLimit = prefix + "x".repeat(MAX_URI_BYTES - prefix.length);
    expect(displayVernierUri(parseVernierUri(atLimit))).toBe(atLimit);
    checkResult(() => parseVernierUri(atLimit + "x"), "invalid_uri");
  });

  it("accepts the maximum exact object ID and rejects an unsafe integer", () => {
    const prefix = "vernier://self/-/letters/";
    expect(parseVernierUri(prefix + "9007199254740991").object_id.number).toBe(Number.MAX_SAFE_INTEGER);
    checkResult(() => parseVernierUri(prefix + "9007199254740992"), "invalid_uri");
  });

  it("preserves UTF-8 bytes and handles astral code points in draft titles", () => {
    const uri = "vernier://self/-/files/%EF%BB%BF/e%CC%81/%C3%A9/%F0%9F%98%80";
    expect(parseVernierUri(uri).object_id.path).toStrictEqual(["\uFEFF", "e\u0301", "é", "😀"]);
    expect(displayVernierUri(parseVernierUri(uri))).toBe(uri);

    const title = "😀".repeat(160);
    expect(parseVernierAction("vernier://new?title=" + encodeURIComponent(title))).toStrictEqual({
      kind: "new",
      title,
    });
    checkResult(
      () => parseVernierAction("vernier://new?title=" + encodeURIComponent(title + "😀")),
      "invalid_uri",
    );
  });

  it("keeps literal plus in client query values", () => {
    expect(parseVernierAction("vernier://new?title=C++")).toStrictEqual({ kind: "new", title: "C++" });
    checkResult(() => parseVernierAction("vernier://auth-callback?code=c&state=%20"), "invalid_uri");
  });

  it("prevents canonical serializers from changing scope, object ID or revision", () => {
    const ref: ResourceRef = {
      channel_id: "726bd2aa5ae7017bd0ad69d09e783167",
      kind: "published_result",
      object_id: { key: "QA-17" },
    };
    expect(() => pinnedVernierUri(ref)).toThrow(/^revision_unavailable$/);
    expect(() => canonicalVernierUri({ ...ref, project_id: "22222222-2222-4222-8222-222222222222" })).toThrow(
      /^invalid_uri$/,
    );
    expect(() => canonicalVernierUri({ ...ref, object_id: { key: "QA-17/revisions/3" } })).toThrow(
      /^invalid_uri$/,
    );
    expect(() => canonicalVernierUri({ ...ref, revision: { kind: "signal_revision", number: 3 } })).toThrow(
      /^invalid_uri$/,
    );
  });
});

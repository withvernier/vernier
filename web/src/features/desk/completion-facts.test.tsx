import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  CompletionFacts,
  canReindexSearch,
  canRetrySpecPublication,
  deriveCompletionFacts,
  executeFactAction,
  normalizeCodeFact,
  normalizeIndexFact,
  normalizeSpecFact,
  shasMatch,
  shortSha,
  type CompletionFactsInput,
} from "@/features/desk/completion-facts";

const SHA_TARGET = "5ce15d790ea527b612d1c39ae1ee1bed58c46274";
const SHA_PREV = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
const SHA_SPEC = "9f8e7d6c5b4a392817263544536271809abcdef0";
const SHA_HEAD = "1234567890abcdef1234567890abcdef12345678";

describe("CompletionFacts SHA and normalization helpers", () => {
  it("formats short SHAs and compares full or prefix hex SHAs accurately", () => {
    expect(shortSha(SHA_TARGET)).toBe("5ce15d7");
    expect(shortSha("abc1234")).toBe("abc1234");
    expect(shortSha("  ")).toBeNull();
    expect(shortSha(null)).toBeNull();

    expect(shasMatch(SHA_TARGET, SHA_TARGET.toUpperCase())).toBe(true);
    expect(shasMatch("5ce15d7", SHA_TARGET)).toBe(true);
    expect(shasMatch(SHA_TARGET, "5ce15d7")).toBe(true);
    expect(shasMatch(SHA_TARGET, SHA_PREV)).toBe(false);
    expect(shasMatch("5ce15d", SHA_TARGET)).toBe(false);
    expect(shasMatch("not-hex!", "not-hex!extra")).toBe(false);
    expect(shasMatch(null, SHA_TARGET)).toBe(false);
  });

  it("normalizes snake_case Go payloads across all three independent facts", () => {
    const model = deriveCompletionFacts({
      acceptance_verdict: "approve",
      code: {
        commit_sha: SHA_TARGET,
        target_branch: "main",
        observed_head: SHA_HEAD,
        is_ancestor: true,
        verified_at: "2026-12-15T15:00:00Z",
      },
      publication: {
        status: "sent",
        spec_revision: 14,
        published_sha: SHA_SPEC,
        spec_ref: "openspec/changes/vrn-334",
      },
      search_index: {
        target_sha: SHA_TARGET,
        indexed_sha: SHA_PREV,
        lag_commits: 2,
        backend: "local-hybrid",
      },
    });

    expect(model.verdict).toBe("approve");
    expect(model.code.status).toBe("verified");
    expect(model.code.isAncestor).toBe(true);
    expect(model.code.sha).toBe(SHA_TARGET);
    expect(model.code.targetBranch).toBe("main");
    expect(model.code.observedHead).toBe(SHA_HEAD);

    expect(model.spec.status).toBe("published");
    expect(model.spec.revision).toBe("14");
    expect(model.spec.sha).toBe(SHA_SPEC);
    expect(model.spec.autoRetryBlocked).toBe(false);

    expect(model.index.status).toBe("lagging");
    expect(model.index.targetSha).toBe(SHA_TARGET);
    expect(model.index.indexedSha).toBe(SHA_PREV);
    expect(model.index.lagCommits).toBe(2);

    expect(model.acceptanceInForce).toBe(true);
    expect(model.indexLagging).toBe(true);
    expect(model.canReindex).toBe(true);
    expect(model.canRetrySpec).toBe(false);
  });

  it("derives index freshness from SHA equality and distinguishes missing vs failed vs indexing", () => {
    expect(normalizeIndexFact({ targetSha: SHA_TARGET, indexedSha: "5ce15d7" }).status).toBe("fresh");
    expect(normalizeIndexFact({ targetSha: SHA_TARGET, indexedSha: SHA_PREV }).status).toBe("lagging");
    expect(normalizeIndexFact({ targetSha: SHA_TARGET, indexedSha: null }).status).toBe("missing");
    expect(normalizeIndexFact({ targetSha: SHA_TARGET, indexedSha: SHA_PREV, error: "pg timeout" }).status).toBe("failed");
    expect(normalizeIndexFact({ status: "indexing", targetSha: SHA_TARGET, indexedSha: SHA_PREV }).status).toBe("indexing");
    expect(normalizeIndexFact({}).status).toBe("unknown");

    expect(canReindexSearch(normalizeIndexFact({ targetSha: SHA_TARGET, indexedSha: SHA_TARGET }))).toBe(false);
    expect(canReindexSearch(normalizeIndexFact({ targetSha: SHA_TARGET, indexedSha: SHA_PREV }))).toBe(true);
    expect(canReindexSearch(normalizeIndexFact({ targetSha: SHA_TARGET, error: "disk full" }))).toBe(true);
    expect(canReindexSearch(normalizeIndexFact({ targetSha: SHA_TARGET }))).toBe(true);
    expect(canReindexSearch(normalizeIndexFact({ status: "indexing", targetSha: SHA_TARGET }))).toBe(false);
  });
});

describe("CompletionFacts policy guards for spec unknown outcome and code independence", () => {
  it("blocks automatic and blind retry when spec publication outcome is unknown", () => {
    const unknownSpec = normalizeSpecFact({
      status: "unknown",
      revision: "rev-7",
      sha: SHA_SPEC,
    });
    expect(unknownSpec.status).toBe("unknown");
    expect(unknownSpec.autoRetryBlocked).toBe(true);
    expect(canRetrySpecPublication(unknownSpec)).toBe(false);

    const claimedSpec = normalizeSpecFact({ status: "claimed", revision: "rev-8" });
    expect(claimedSpec.status).toBe("unknown");
    expect(canRetrySpecPublication(claimedSpec)).toBe(false);

    const failedSpec = normalizeSpecFact({ status: "failed", revision: "rev-8", sha: SHA_SPEC });
    expect(failedSpec.autoRetryBlocked).toBe(false);
    expect(canRetrySpecPublication(failedSpec)).toBe(true);

    const explicitBlocked = normalizeSpecFact({ status: "failed", autoRetryBlocked: true });
    expect(canRetrySpecPublication(explicitBlocked)).toBe(false);
  });

  it("maps unsubmitted vs non-ancestor vs verified code facts without mixing index state", () => {
    expect(normalizeCodeFact({}).status).toBe("missing");
    expect(normalizeCodeFact({ sha: SHA_TARGET, isAncestor: false }).status).toBe("pending");
    expect(normalizeCodeFact({ sha: SHA_TARGET, status: "not_ancestor" }).status).toBe("failed");
    expect(normalizeCodeFact({ sha: SHA_TARGET, isAncestor: true, targetBranch: "main" }).status).toBe("verified");
  });
});

describe("CompletionFacts rendering for healthy, lagging, and failed index states", () => {
  it("renders nothing when facts are null or undefined", () => {
    expect(renderToStaticMarkup(React.createElement(CompletionFacts, { facts: null }))).toBe("");
    expect(renderToStaticMarkup(React.createElement(CompletionFacts, {}))).toBe("");
  });

  it("renders all three green facts with separate verdict and hides reindex button when fresh", () => {
    const facts: CompletionFactsInput = {
      code: { status: "verified", sha: SHA_TARGET, targetBranch: "main", isAncestor: true },
      spec: { status: "published", revision: "v12", sha: SHA_SPEC, target: "openspec/specs/work-review" },
      index: { targetSha: SHA_TARGET, indexedSha: SHA_TARGET, backend: "local-hybrid" },
    };

    const html = renderToStaticMarkup(
      React.createElement(CompletionFacts, {
        facts,
        taskCode: "VRN-334",
        acceptanceVerdict: "approve",
        onReindex: () => {},
      }),
    );

    expect(html).toContain('data-completion-facts="true"');
    expect(html).toContain("Факты сдачи · VRN-334");
    expect(html).toContain("вердикт: одобрено");
    expect(html).toContain('data-fact-card="code"');
    expect(html).toContain('data-fact-status="verified"');
    expect(html).toContain('data-acceptance-intact="true"');
    expect(html).toContain("предок main");
    expect(html).toContain("5ce15d7");
    expect(html).toContain('data-fact-card="spec"');
    expect(html).toContain("Опубликована");
    expect(html).toContain("v12");
    expect(html).toContain("9f8e7d6");
    expect(html).toContain('data-fact-card="index"');
    expect(html).toContain('data-fact-status="fresh"');
    expect(html).toContain('data-index-lag="false"');
    expect(html).not.toContain('data-acceptance-intact-notice="true"');
    expect(html).not.toContain('data-reindex-action="true"');
  });

  it("keeps acceptance in force, displays target vs indexed SHA lag, and enables reindex action", () => {
    const html = renderToStaticMarkup(
      React.createElement(CompletionFacts, {
        taskCode: "VRN-334",
        facts: {
          code: { sha: SHA_TARGET, targetBranch: "main", isAncestor: true },
          spec: { status: "published", revision: "rev-42", sha: SHA_SPEC },
          index: { targetSha: SHA_TARGET, indexedSha: SHA_PREV, lagCommits: 3 },
        },
        onReindex: () => {},
      }),
    );

    expect(html).toContain('data-acceptance-intact="true"');
    expect(html).toContain('data-acceptance-intact-notice="true"');
    expect(html).toContain("Приёмка кода остаётся в силе");
    expect(html).toContain('data-index-lag="true"');
    expect(html).toContain("Отстаёт");
    expect(html).toContain("−3 комм.");
    expect(html).toContain("Целевой");
    expect(html).toContain("5ce15d7");
    expect(html).toContain("В индексе");
    expect(html).toContain("a1b2c3d");
    expect(html).toContain('data-reindex-action="true"');
    expect(html).toContain("Повторить индексацию");
  });

  it("renders index failure visibly without confusing it with unsubmitted work", () => {
    const html = renderToStaticMarkup(
      React.createElement(CompletionFacts, {
        facts: {
          code: { sha: SHA_TARGET, targetBranch: "main", isAncestor: true },
          spec: { status: "published", revision: "rev-42", sha: SHA_SPEC },
          index: {
            status: "failed",
            targetSha: SHA_TARGET,
            indexedSha: SHA_PREV,
            error: "Ошибка подключения к PostgreSQL FTS",
          },
        },
        onReindex: () => {},
      }),
    );

    expect(html).toContain('data-fact-card="code"');
    expect(html).toContain('data-acceptance-intact="true"');
    expect(html).toContain("сбой поискового индекса не отменяет сдачу");
    expect(html).toContain('data-fact-status="failed"');
    expect(html).toContain("Сбой индекса");
    expect(html).toContain('data-index-error="true"');
    expect(html).toContain("Ошибка подключения к PostgreSQL FTS");
    expect(html).toContain('data-reindex-action="true"');
  });
});

describe("CompletionFacts unknown spec publication, unsubmitted work, and compact mode", () => {
  it("guards unknown spec outcome with warning and disabled republish button without auto-calling callback", () => {
    let called = 0;
    const html = renderToStaticMarkup(
      React.createElement(CompletionFacts, {
        facts: {
          code: { sha: SHA_TARGET, targetBranch: "main", isAncestor: true },
          spec: { status: "unknown", revision: "rev-9", sha: SHA_SPEC },
          index: { targetSha: SHA_TARGET, indexedSha: SHA_TARGET },
        },
        onRepublishSpec: () => {
          called += 1;
        },
      }),
    );

    expect(called).toBe(0);
    expect(html).toContain('data-fact-card="spec"');
    expect(html).toContain('data-fact-status="unknown"');
    expect(html).toContain("Исход неизвестен");
    expect(html).toContain('data-spec-unknown-guard="true"');
    expect(html).toContain("повторная отправка автоматически не уходит");
    expect(html).toContain('data-republish-spec-action="true"');
    expect(html).toMatch(/data-republish-spec-action="true"[^>]*disabled=""|disabled=""[^>]*data-republish-spec-action="true"/);
  });

  it("distinguishes unsubmitted work from index failure and supports busy/error states and compact layout", () => {
    const unsubmittedHtml = renderToStaticMarkup(
      React.createElement(CompletionFacts, {
        facts: {
          code: { status: "missing", targetBranch: "main" },
          spec: { status: "unpublished" },
          index: { status: "missing", targetSha: SHA_TARGET, indexedSha: null },
        },
        onReindex: () => {},
        reindexing: true,
        reindexError: "Сервис индексации занят",
        compact: true,
      }),
    );

    expect(unsubmittedHtml).toContain('data-completion-facts-compact="true"');
    expect(unsubmittedHtml).toContain('data-acceptance-intact="false"');
    expect(unsubmittedHtml).not.toContain('data-acceptance-intact-notice="true"');
    expect(unsubmittedHtml).toContain("Нет SHA");
    expect(unsubmittedHtml).toContain("не проиндексирован");
    expect(unsubmittedHtml).toContain("Индексация…");
    expect(unsubmittedHtml).toContain("Сервис индексации занят");
  });

  it("enables manual spec publish on failed spec and verifies executeFactAction guards and async error capture", async () => {
    const failedSpecHtml = renderToStaticMarkup(
      React.createElement(CompletionFacts, {
        facts: {
          code: { sha: SHA_TARGET, targetBranch: "main", isAncestor: true },
          spec: { status: "failed", revision: "rev-10", sha: SHA_SPEC, detail: "HTTP 502" },
          index: { targetSha: SHA_TARGET, indexedSha: SHA_TARGET },
        },
        onRepublishSpec: () => {},
      }),
    );

    expect(failedSpecHtml).toContain('data-republish-spec-action="true"');
    expect(failedSpecHtml).not.toMatch(/data-republish-spec-action="true"[^>]*disabled=""|disabled=""[^>]*data-republish-spec-action="true"/);
    expect(failedSpecHtml).toContain("HTTP 502");

    let blockedCalls = 0;
    const busyTrace: boolean[] = [];
    const errors: Array<string | null> = [];
    executeFactAction(() => { blockedCalls += 1; }, false, false, (v) => busyTrace.push(v), (e) => errors.push(e));
    executeFactAction(() => { blockedCalls += 1; }, true, true, (v) => busyTrace.push(v), (e) => errors.push(e));
    expect(blockedCalls).toBe(0);
    expect(busyTrace).toEqual([]);

    executeFactAction(
      async () => {
        throw new Error("index worker unreachable");
      },
      true,
      false,
      (v) => busyTrace.push(v),
      (e) => errors.push(e),
    );
    await new Promise((resolve) => setTimeout(resolve, 10));
    expect(busyTrace).toEqual([true, false]);
    expect(errors).toEqual([null, "index worker unreachable"]);
  });
});

import { afterEach, describe, expect, it } from "bun:test";
import { DeskApiError } from "@/api/mutator";
import {
  askReviewSubthread,
  isReviewSubthreadAccessDenied,
  isReviewSubthreadUnavailable,
  type ReviewSubthreadResponse,
} from "./review-subthread";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
});

async function didReject(promise: Promise<unknown>): Promise<boolean> {
  try {
    await promise;
    return false;
  } catch {
    return true;
  }
}

function makeResponseFixture(
  overrides: Partial<ReviewSubthreadResponse> = {},
): ReviewSubthreadResponse {
  return {
    anchor: {
      scope_kind: "hunk",
      task_id: "task-uuid-1224",
      task_key: "VRN-1224",
      part: "R2",
      repo: "vernier",
      request_id: 3155,
      tree_sha: "a".repeat(40),
      file_path: "web/src/features/desk/sheets/diff-sheet.tsx",
      blob_oid: "b".repeat(40),
      hunk_header: "@@ -10,4 +10,8 @@ export function DiffSheet()",
      line_key: "web/src/features/desk/sheets/diff-sheet.tsx:12",
    },
    ephemeral: true,
    read_only: true,
    zero_tool_verified: true,
    private_notes_excluded: true,
    executed: true,
    profile_id: "claude",
    summary: "Изменение добавляет панель read-only советника без доступа к приватным заметкам.",
    observed_facts: [
      {
        id: "F1",
        epistemic_class: "observed_fact",
        source: "fact_sheet",
        anchor: "a".repeat(40),
        statement: "FactSheet: files=2, unwired_exports=0, breaking_surface=false.",
        cited: true,
      },
      {
        id: "F2",
        epistemic_class: "observed_fact",
        source: "episode_trace",
        anchor: "run#2194",
        statement: "EpisodeTrace (coverage=full): steps=8, failed_tests=0, blind_edits=0.",
        cited: false,
      },
    ],
    agent_hypotheses: [
      {
        epistemic_class: "agent_hypothesis",
        statement: "Поверхность остаётся обратно совместимой с текущим DiffSheet.",
        grounded_by: ["F1"],
        confidence_note: "grounded",
      },
    ],
    unknowns: [
      {
        topic: "run_write_blob_snapshot",
        status: "not_observed",
        reason: "Пофайловые blob-снимки Уровня 1 не зафиксированы.",
        source: "server",
      },
    ],
    grounding_status: {
      git_snapshot: "observed",
      fact_sheet: "observed",
      episode_trace: "observed",
      write_blob_snapshot: "not_observed",
      evaluator: "observed",
    },
    ...overrides,
  };
}

describe("review-subthread API client", () => {
  it("posts normalized payload to POST /api/tasks/{id}/review-subthread and parses structured grounding", async () => {
    const calls: Array<{ url: string; method?: string; cache?: RequestCache; body: unknown }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      calls.push({ url, method: init?.method, cache: init?.cache, body });
      return new Response(JSON.stringify(makeResponseFixture()), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;

    const resp = await askReviewSubthread(" VRN-1224 ", {
      scope_kind: "hunk",
      part: " R2 ",
      request_id: 3155,
      repo: "vernier",
      tree_sha: "A".repeat(40),
      file_path: "web/src/features/desk/sheets/diff-sheet.tsx",
      blob_oid: "B".repeat(40),
      hunk_header: "@@ -10,4 +10,8 @@ export function DiffSheet()",
      hunk_fingerprint: "F".repeat(64),
      line_key: "web/src/features/desk/sheets/diff-sheet.tsx:12",
      question: "  Есть ли риск регрессии по FactSheet?  ",
      history: [
        { role: "operator", text: "   " },
        { role: "operator", text: "Что изменилось?" },
        { role: "advisor", text: "Добавлена панель субтреда." },
      ],
    });

    expect(calls).toHaveLength(1);
    expect(calls[0].method).toBe("POST");
    expect(calls[0].cache).toBe("no-store");
    expect(calls[0].url).toContain("/api/tasks/VRN-1224/review-subthread");
    expect(calls[0].body).toEqual({
      scope_kind: "hunk",
      part: "R2",
      request_id: 3155,
      repo: "vernier",
      tree_sha: "a".repeat(40),
      file_path: "web/src/features/desk/sheets/diff-sheet.tsx",
      blob_oid: "b".repeat(40),
      hunk_header: "@@ -10,4 +10,8 @@ export function DiffSheet()",
      hunk_fingerprint: "f".repeat(64),
      line_key: "web/src/features/desk/sheets/diff-sheet.tsx:12",
      question: "Есть ли риск регрессии по FactSheet?",
      history: [
        { role: "operator", text: "Что изменилось?" },
        { role: "advisor", text: "Добавлена панель субтреда." },
      ],
    });
    expect(resp.read_only).toBe(true);
    expect(resp.zero_tool_verified).toBe(true);
    expect(resp.private_notes_excluded).toBe(true);
    expect(resp.observed_facts).toHaveLength(2);
    expect(resp.agent_hypotheses[0].grounded_by).toEqual(["F1"]);
    expect(resp.unknowns[0].status).toBe("not_observed");
  });

  it("supports dry_run and decision_delta while normalizing null arrays and maps", async () => {
    let seenBody: unknown;
    globalThis.fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
      seenBody = init?.body ? JSON.parse(String(init.body)) : undefined;
      return new Response(
        JSON.stringify({
          anchor: {
            scope_kind: "decision_delta",
            request_id: 3155,
            compare_request_id: 3140,
            tree_sha: "a".repeat(40),
          },
          ephemeral: true,
          read_only: true,
          zero_tool_verified: true,
          private_notes_excluded: true,
          executed: false,
          summary: "Режим dry_run: собраны только проверенные серверные факты.",
          observed_facts: null,
          agent_hypotheses: null,
          unknowns: null,
          grounding_status: null,
          prompt: "# Read-only Review Subthread",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;

    const resp = await askReviewSubthread("VRN-1224", {
      scope_kind: "decision_delta",
      request_id: 3155,
      compare_request_id: 3140,
      question: "Сравни с предыдущим возвратом",
      dry_run: true,
    });

    expect(seenBody).toEqual({
      scope_kind: "decision_delta",
      request_id: 3155,
      compare_request_id: 3140,
      question: "Сравни с предыдущим возвратом",
      dry_run: true,
    });
    expect(resp.executed).toBe(false);
    expect(resp.observed_facts).toEqual([]);
    expect(resp.agent_hypotheses).toEqual([]);
    expect(resp.unknowns).toEqual([]);
    expect(resp.grounding_status).toEqual({});
    expect(resp.prompt).toBe("# Read-only Review Subthread");
  });

  it("rejects fail-closed when server response violates 0-write-tool, read_only, IFC, or epistemic invariants", async () => {
    const tamperedPayloads = [
      { ...makeResponseFixture(), read_only: false },
      { ...makeResponseFixture(), zero_tool_verified: false },
      { ...makeResponseFixture(), private_notes_excluded: false },
      {
        ...makeResponseFixture(),
        agent_hypotheses: [
          {
            epistemic_class: "observed_fact",
            statement: "Forged fact",
            grounded_by: [],
            confidence_note: "grounded",
          },
        ],
      },
    ];

    for (const payload of tamperedPayloads) {
      globalThis.fetch = (async () =>
        new Response(JSON.stringify(payload), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })) as unknown as typeof fetch;
      expect(
        await didReject(
          askReviewSubthread("VRN-1224", {
            scope_kind: "file",
            file_path: "a.ts",
            question: "Check",
          }),
        ),
      ).toBe(true);
    }
  });

  it("validates non-empty taskRef and question before issuing fetch and classifies 401/403/503 errors", async () => {
    let called = false;
    globalThis.fetch = (async () => {
      called = true;
      return new Response("{}", { status: 200 });
    }) as unknown as typeof fetch;

    expect(
      await didReject(
        askReviewSubthread("  ", { scope_kind: "file", file_path: "a.ts", question: "q" }),
      ),
    ).toBe(true);
    expect(
      await didReject(
        askReviewSubthread("VRN-1224", { scope_kind: "file", file_path: "a.ts", question: "   " }),
      ),
    ).toBe(true);
    expect(called).toBe(false);

    expect(isReviewSubthreadAccessDenied(new DeskApiError(403, "Forbidden"))).toBe(true);
    expect(isReviewSubthreadAccessDenied(new DeskApiError(401, "Unauthorized"))).toBe(true);
    expect(isReviewSubthreadAccessDenied(new DeskApiError(503, "Unavailable"))).toBe(false);
    expect(isReviewSubthreadUnavailable(new DeskApiError(503, "Unavailable"))).toBe(true);
    expect(isReviewSubthreadUnavailable(new DeskApiError(500, "Internal"))).toBe(false);
  });
});

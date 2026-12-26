import { describe, expect, it } from "bun:test";
import type { ClaimView, Command, KnowledgeResponse, MergeRequest, StateSnapshot } from "@/api/generated/model";
import { taskProvenanceSnapshot, archiveSnapshot, gitActivitySnapshot } from "./desk-data-fixtures";
import { DeskApiError } from "@/api/mutator";
import {
  attachDeskSSE,
  buildClaimAttestPayloads,
  executeDecideItemsBatch,
  isConflictError,
  mapKnowledgeToDocs,
  mapSnapshotToLiveItems,
  shouldInvalidateKnowledgeForSSEKind,
  type DeskEventSourceLike,
  type DeskInboxItem,
  type DeskMergeRequest,
} from "@/api/use-desk-data";
import { LEVEL_COLOR, LEVEL_TOOLTIP } from "@/lib/color-coding";
import { parsePlanRows } from "@/lib/plan-rows";
import { buildStreamEntities } from "@/lib/stream-items";

class FakeEventSource implements DeskEventSourceLike {
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  closed = false;
  listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(listener);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    this.listeners.get(type)?.delete(listener);
  }

  close(): void {
    this.closed = true;
  }

  emitNamed(type: string, payload: unknown): void {
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    const ev = { type, data } as unknown as MessageEvent;
    for (const listener of this.listeners.get(type) ?? []) {
      if (typeof listener === "function") {
        listener(ev);
      } else {
        listener.handleEvent(ev);
      }
    }
  }

  emitDefaultMessage(payload: unknown): void {
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    const ev = { type: "message", data } as unknown as MessageEvent;
    this.onmessage?.(ev);
  }
}

function wait(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function makeInboxItem(overrides: Partial<DeskInboxItem>): DeskInboxItem {
  return {
    id: "item-1",
    task: "VRN-280",
    title: "Задача",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "План L2",
    unread: true,
    status: "pending",
    author: "agent",
    time: "1м",
    summary: "Сводка",
    body: ["Текст"],
    messages: [],
    unblocks: [],
    paths: [],
    timeline: [],
    ...overrides,
  };
}

describe("use-desk-data SSE controller, batch rev progression, and knowledge mapping", () => {
  it("handles named event: update frames, ignores kind=connected, debounces bursts, and scopes /api/knowledge", async () => {
    const source = new FakeEventSource();
    let stateInvalidations = 0;
    const stateRevs: Array<number | undefined> = [];
    let knowledgeInvalidations = 0;
    const connectionStates: boolean[] = [];

    const detach = attachDeskSSE(
      source,
      {
        invalidateState: (minRev) => {
          stateInvalidations += 1;
          stateRevs.push(minRev);
        },
        invalidateKnowledge: () => {
          knowledgeInvalidations += 1;
        },
        onConnectionChange: (connected) => {
          connectionStates.push(connected);
        },
      },
      25,
    );

    source.onopen?.(new Event("open"));
    expect(connectionStates).toEqual([true]);

    // 1. Handshake without rev MUST NOT trigger invalidations; handshake with rev forwards minRev to state only
    source.emitNamed("update", { kind: "connected" });
    await wait(50);
    expect(stateInvalidations).toBe(0);
    expect(knowledgeInvalidations).toBe(0);

    source.emitNamed("update", { rev: 100, kind: "connected" });
    await wait(50);
    expect(stateInvalidations).toBe(1);
    expect(stateRevs).toEqual([100]);
    expect(knowledgeInvalidations).toBe(0);

    // 2. Burst of non-git state events collapses into ONE state invalidation and ZERO knowledge invalidations
    source.emitNamed("update", { rev: 101, kind: "mail" });
    source.emitDefaultMessage({ rev: 101, kind: "mail" });
    source.emitNamed("update", { rev: 102, kind: "decision" });
    source.emitNamed("update", { rev: 103, kind: "state" });
    expect(stateInvalidations).toBe(1);
    await wait(50);
    expect(stateInvalidations).toBe(2);
    expect(stateRevs).toEqual([100, 103]);
    expect(knowledgeInvalidations).toBe(0);

    // 3. Burst containing a git/catalog event invalidates both state AND knowledge once
    source.emitNamed("update", { rev: 104, kind: "git" });
    source.emitNamed("update", { rev: 105, kind: "mail" });
    await wait(50);
    expect(stateInvalidations).toBe(3);
    expect(stateRevs).toEqual([100, 103, 105]);
    expect(knowledgeInvalidations).toBe(1);

    // 4. Fallback unnamed message still works
    source.emitDefaultMessage({ rev: 106, kind: "catalog" });
    await wait(50);
    expect(stateInvalidations).toBe(4);
    expect(stateRevs).toEqual([100, 103, 105, 106]);
    expect(knowledgeInvalidations).toBe(2);

    // 5. Cleanup cancels pending timer, removes update listener, and closes EventSource
    source.emitNamed("update", { rev: 107, kind: "git" });
    detach();
    expect(source.closed).toBe(true);
    expect(source.listeners.get("update")?.size ?? 0).toBe(0);
    expect(connectionStates[connectionStates.length - 1]).toBe(false);
    await wait(50);
    expect(stateInvalidations).toBe(4);
    expect(knowledgeInvalidations).toBe(2);

    expect(shouldInvalidateKnowledgeForSSEKind("git")).toBe(true);
    expect(shouldInvalidateKnowledgeForSSEKind("catalog")).toBe(true);
    expect(shouldInvalidateKnowledgeForSSEKind("mail")).toBe(false);
    expect(shouldInvalidateKnowledgeForSSEKind("connected")).toBe(false);
  });

  it("advances rev sequentially across batch decideItems (server rev + increment fallback)", async () => {
    const actionCalls: Command[] = [];
    const mergeCalls: MergeRequest[] = [];

    const targets: DeskInboxItem[] = [
      makeInboxItem({
        id: "req-1",
        task: "VRN-280",
        level: "L2",
        liveRef: { requestId: 11, taskId: "task-280" },
      }),
      makeInboxItem({
        id: "msg-2",
        task: "VRN-281",
        level: "L1",
        liveRef: { letterId: 42, taskId: "task-281" },
      }),
      makeInboxItem({
        id: "merge-3",
        task: "VRN-282",
        level: "L4",
        liveRef: {
          merge: {
            repo: "main-repo",
            target: "main",
            sha: "abc1234",
            source: "feat/vrn-282",
            targetHead: "000111",
            syncHead: "000111",
            updateCheckout: true,
            commits: [],
            tasks: ["VRN-282"],
          },
        },
      }),
      makeInboxItem({
        id: "req-4",
        task: "VRN-283",
        level: "L3",
        liveRef: { requestId: 19, taskId: "task-283" },
      }),
    ];

    const finalRev = await executeDecideItemsBatch({
      targets,
      verdict: "approved",
      reason: "LGTM",
      initialRev: 500,
      postAction: async (cmd) => {
        actionCalls.push(cmd);
        // First action returns explicit server rev (jumping +2); second omits rev -> fallback +1
        if (cmd.ID === 11) return { task: "task-280", rev: 502 };
        return { task: cmd.Task ?? "" };
      },
      postMerge: async (req) => {
        mergeCalls.push(req);
        return { merged: true, verified: true, rev: 510 };
      },
    });

    expect(actionCalls.map((c) => c.Rev)).toEqual([500, 502, 510]);
    expect(mergeCalls.map((m) => m.rev)).toEqual([503]);
    expect(finalRev).toBe(511);
  });

  it("prefers per-file updated_at / updated_sha over repo head sha in mapKnowledgeToDocs", () => {
    const response = {
      branch: "main",
      sha: "abcdef1234567890",
      architecture: {
        system: { name: "Vernier", id: "ctx", description: "" },
        containers: [],
        components: [],
        relations: [],
        traces: [],
      },
      checklists: {},
      specs: [
        {
          name: "mail",
          path: "openspec/specs/mail/spec.md",
          body: "# Mail Spec\nOverview",
          requirements: [],
          updated_at: "2026-04-12T08:30:00Z",
          updated_sha: "112233445566",
        },
        {
          name: "desk",
          path: "openspec/specs/desk/spec.md",
          body: "# Desk Spec\nOverview",
          requirements: [],
        },
      ],
      adrs: [
        {
          id: "ADR-0015",
          title: "Sliding Desk",
          status: "Accepted",
          path: "docs/adr/0015.md",
          body: "Decision text",
          affects_c4: [],
          capabilities: [],
          updated_at: "2026-04-10",
        },
      ],
    } as unknown as KnowledgeResponse;

    const docs = mapKnowledgeToDocs(response);
    const mailSpec = docs.find((d) => d.code === "openspec/specs/mail/spec.md");
    const deskSpec = docs.find((d) => d.code === "openspec/specs/desk/spec.md");
    const adr = docs.find((d) => d.code === "ADR-0015");

    expect(mailSpec?.updated).toBe("2026-04-12 · 1122334");
    expect(deskSpec?.updated).toBe("abcdef1");
    expect(adr?.updated).toBe("2026-04-10");
  });

  it("maps live provenance, quarantined, obsolete, superseded_by, result_risk, risks['task:id'], and ADR-0002 L2 labels", () => {
    const snapshot = taskProvenanceSnapshot();

    const mapped = mapSnapshotToLiveItems(snapshot);

    // 1. Thread linked to task-301 resolves risks["task:task-301"] + obsolete + supersededBy
    const taskThread = mapped.items.find((i) => i.id === "live-thread-thread-301");
    expect(taskThread?.risk).toBe("high");
    expect(taskThread?.supersededBy).toBe("VRN-305");
    expect(taskThread?.threadLetters?.[0]?.obsolete).toBe(true);
    expect(taskThread?.origin).toBe("internal");

    // 2. Pending CP2 part review uses ADR-0002 L2 label & projects result_risk
    const reviewItem = mapped.items.find((i) => i.id === "live-req-901");
    expect(reviewItem?.level).toBe("L2");
    expect(reviewItem?.timeline[1]?.label).toBe("Приёмка части A2");
    expect(reviewItem?.resultRisk).toEqual({
      tier: "high",
      label: "Строгое ревью",
      sourceLines: 180,
      generatedLines: 420,
      unknownLines: 12,
      reason: "Затронуты критические пути.",
    });
    expect(mapped.reviews[0]?.resultRisk?.sourceLines).toBe(180);

    // 3. External human letter provenance projection
    const extHuman = mapped.items.find((i) => i.id === "live-thread-thread-ext-human");
    expect(extHuman?.origin).toBe("external_human");
    expect(extHuman?.channelLabel).toBe("Slack");
    expect(extHuman?.senderKind).toBe("human");
    expect(extHuman?.quarantined).toBe(true);
    expect(extHuman?.suggestedTaskId).toBe("task-301");
    expect(extHuman?.auditFindings).toEqual([
      "link-stripped",
      "secret-token: Замаскирован токен",
    ]);

    // 4. External AI letter provenance projection
    const extAI = mapped.items.find((i) => i.id === "live-thread-thread-ext-ai");
    expect(extAI?.origin).toBe("external_ai");
    expect(extAI?.channelLabel).toBe("Внешний AI · Внешний канал");
    expect(extAI?.senderKind).toBe("agent_external");
    expect(extAI?.quarantined).toBe(true);
    expect(extAI?.auditFindings).toEqual(["unverified-claim"]);

    // 5. buildStreamEntities preserves all shared fields without resetting origin
    const entities = buildStreamEntities(mapped.tasks, mapped.items, mapped.reviews);
    const taskEntity = entities.find((e) => e.code === "VRN-301");
    expect(taskEntity?.supersededBy).toBe("VRN-305");
    expect(taskEntity?.resultRisk?.generatedLines).toBe(420);
    expect(taskEntity?.letters.find((l) => l.id === 10)?.obsolete).toBe(true);

    const extHumanEntity = entities.find((e) => e.id === "live-thread-thread-ext-human");
    expect(extHumanEntity?.origin).toBe("external_human");
    expect(extHumanEntity?.quarantined).toBe(true);
    expect(extHumanEntity?.suggestedTaskId).toBe("task-301");
    expect(extHumanEntity?.auditFindings).toContain("link-stripped");

    const extAIEntity = entities.find((e) => e.id === "live-thread-thread-ext-ai");
    expect(extAIEntity?.origin).toBe("external_ai");
    expect(extAIEntity?.quarantined).toBe(true);

    // 6. Canonical ADR-0002 level labels & tooltips
    expect(LEVEL_COLOR.L2.label).toContain("План");
    expect(LEVEL_COLOR.L3.label).toContain("Критический");
    expect(LEVEL_TOOLTIP.L2).toContain("План и приёмка части");
    expect(LEVEL_TOOLTIP.L2).not.toContain("CP1/CP2");
    expect(LEVEL_TOOLTIP.L3).toContain("Критический гейт");
  });

  it("preserves all external and pending threads beyond 40 closed archive threads", () => {
    const snapshot = archiveSnapshot();

    const mapped = mapSnapshotToLiveItems(snapshot);
    const ids = new Set(mapped.items.map((i) => i.id));
    expect(ids.has("live-thread-old-pending-thread")).toBe(true);
    expect(ids.has("live-thread-old-external-thread")).toBe(true);
    // Closed archive threads are capped at 40, plus the 2 preserved priority threads
    expect(mapped.items.length).toBe(42);
  });

  it("maps channel='git' to 'Git · main' / branch, projects oob_commits (paths, discrepancy), and propagates active run session_mode", () => {
    const snapshot = gitActivitySnapshot();

    const mapped = mapSnapshotToLiveItems(snapshot);

    // 1. OOB commit with overlap: channelLabel="Git · main", real file paths, discrepancy set
    const overlapItem = mapped.items.find((i) => i.task === "MAIL-701");
    expect(overlapItem?.origin).toBe("external_human");
    expect(overlapItem?.channelLabel).toBe("Git · main");
    expect(overlapItem?.paths).toEqual(["internal/desk/api.go", "internal/desk/router.go"]);
    expect(overlapItem?.oobCommit?.commitSha).toBe("abc1234567890");
    expect(overlapItem?.oobCommit?.affectedC4).toEqual(["desk"]);
    expect(overlapItem?.discrepancy).toBeDefined();
    expect(overlapItem?.discrepancy?.targetKind).toBe("entity");
    expect(overlapItem?.discrepancy?.targetId).toBe("VRN-601");

    // 2. OOB commit with reflexion_ok === false & custom branch
    const driftItem = mapped.items.find((i) => i.task === "MAIL-702");
    expect(driftItem?.channelLabel).toBe("Git · release/v2");
    expect(driftItem?.paths).toEqual(["web/src/app.tsx"]);
    expect(driftItem?.discrepancy).toBeDefined();
    expect(driftItem?.discrepancy?.summary).toContain("C4");

    // 3. Clean OOB commit: no discrepancy, real file paths preserved
    const cleanItem = mapped.items.find((i) => i.task === "MAIL-703");
    expect(cleanItem?.channelLabel).toBe("Git · main");
    expect(cleanItem?.paths).toEqual(["README.md"]);
    expect(cleanItem?.discrepancy).toBeUndefined();

    // 4. Session mode propagated from task.runs and top-level data.runs into tasks and StreamEntity
    expect(mapped.tasks.find((t) => t.code === "VRN-601")?.sessionMode).toBe("pair");
    expect(mapped.tasks.find((t) => t.code === "VRN-602")?.sessionMode).toBe("wave_worker");

    const entities = buildStreamEntities(mapped.tasks, mapped.items, mapped.reviews);
    expect(entities.find((e) => e.code === "VRN-601")?.sessionMode).toBe("pair");
    expect(entities.find((e) => e.code === "VRN-602")?.sessionMode).toBe("wave_worker");
    const mail701 = entities.find((e) => e.code === "MAIL-701");
    expect(mail701?.oobCommit?.id).toBe(11);
    expect(mail701?.paths).toEqual(["internal/desk/api.go", "internal/desk/router.go"]);
    expect(mail701?.discrepancy?.targetId).toBe("VRN-601");
  });

  it("supersedes active contradicts evidence before posting supports when clearing a contradicted claim", () => {
    const claim = {
      id: "claim-1",
      statement: "Rebrand to Vernier",
      claim_state: "contradicted",
      integrity: "trusted",
      confidentiality: "public",
      created_at: "2026-12-15T04:00:00Z",
      source_locator: {},
      scope: {},
      evidence: [
        { id: "ev-old-superseded", claim_id: "claim-1", kind: "attestation", relation: "contradicts", source_ref: {}, integrity: "trusted", confidentiality: "public", recorded_at: "2026-12-15T04:01:00Z", superseded: true },
        { id: "ev-active-contra", claim_id: "claim-1", kind: "attestation", relation: "contradicts", source_ref: {}, integrity: "trusted", confidentiality: "public", recorded_at: "2026-12-15T04:02:00Z", superseded: false },
        { id: "ev-support", claim_id: "claim-1", kind: "attestation", relation: "supports", source_ref: {}, integrity: "trusted", confidentiality: "public", recorded_at: "2026-12-15T04:03:00Z" },
      ],
    } as unknown as ClaimView;

    const clearPayloads = buildClaimAttestPayloads(claim, "supports", "cmd-1");
    expect(clearPayloads).toHaveLength(2);
    expect(clearPayloads[0]).toEqual({
      command_id: "cmd-1-sup-0",
      kind: "attestation",
      relation: "supersedes",
      supersedes_id: "ev-active-contra",
      source_ref: { note: "Противоречие снято с рабочего стола" },
    });
    expect(clearPayloads[1]).toEqual({
      command_id: "cmd-1",
      kind: "attestation",
      relation: "supports",
      source_ref: { note: "Подтверждено с рабочего стола" },
    });

    const disputePayloads = buildClaimAttestPayloads(claim, "contradicts", "cmd-2");
    expect(disputePayloads).toHaveLength(1);
    expect(disputePayloads[0].relation).toBe("contradicts");
    expect(disputePayloads[0].supersedes_id).toBeUndefined();

    // Dismiss supersedes all active supports/contradicts evidence and skips already-superseded ones
    const dismissPayloads = buildClaimAttestPayloads(claim, "dismiss", "cmd-3");
    expect(dismissPayloads).toHaveLength(2);
    expect(dismissPayloads.map((p) => p.relation)).toEqual(["supersedes", "supersedes"]);
    expect(dismissPayloads.map((p) => p.supersedes_id)).toEqual(["ev-active-contra", "ev-support"]);

    const emptyDismiss = buildClaimAttestPayloads(
      { ...claim, claim_state: "unverified", evidence: [] } as unknown as ClaimView,
      "dismiss",
      "cmd-4",
    );
    expect(emptyDismiss).toEqual([]);
  });

  it("forwards cleanup_worktree in executeDecideItemsBatch L4 merge payloads and detects 409 conflicts", async () => {
    const mergePayloads: DeskMergeRequest[] = [];
    const mergeItem = makeInboxItem({
      id: "merge-289",
      task: "VRN-289",
      kind: "merge",
      level: "L4",
      liveRef: {
        merge: {
          repo: "vernier",
          target: "main",
          sha: "abcdef123456",
          source: "feat/vrn-289-r4",
          targetHead: "000011112222",
          syncHead: "000011112222",
          updateCheckout: true,
          commits: [],
          tasks: ["VRN-289"],
        },
      },
    });

    // Without explicit opt-in the worktree must be preserved.
    await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "approved",
      initialRev: 100,
      postAction: async () => ({}),
      postMerge: async (req) => {
        mergePayloads.push(req);
        return { merged: true, rev: 101 };
      },
    });

    // Explicit false: cleanup_worktree === false
    await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "approved",
      initialRev: 101,
      cleanupWorktree: false,
      postAction: async () => ({}),
      postMerge: async (req) => {
        mergePayloads.push(req);
        return { merged: true, rev: 102 };
      },
    });

    expect(mergePayloads).toHaveLength(2);
    expect(mergePayloads[0].cleanup_worktree).toBe(false);
    expect(mergePayloads[0].confirm_l4).toBe(true);
    expect(mergePayloads[1].cleanup_worktree).toBe(false);

    // Returning a merge card dispatches Action=return_merge instead of postMerge or Action=return
    const returnCommands: Command[] = [];
    const returnRev = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "returned",
      reason: "Слияние L4 не прошло: rebase required",
      initialRev: 102,
      postAction: async (cmd) => {
        returnCommands.push(cmd);
        return { rev: 103 };
      },
      postMerge: async () => {
        throw new Error("postMerge must not be called on returned verdict");
      },
    });
    expect(returnRev).toBe(103);
    expect(returnCommands).toHaveLength(1);
    expect(returnCommands[0].Action).toBe("return_merge");
    expect(returnCommands[0].Task).toBe("VRN-289");
    expect(returnCommands[0].SHA).toBe("abcdef123456");
    expect(returnCommands[0].Repo).toBe("vernier");
    expect(returnCommands[0].Body).toBe("Слияние L4 не прошло: rebase required");

    // 409 Conflict detection helper
    expect(isConflictError(new DeskApiError(409, "stale rev"))).toBe(true);
    expect(isConflictError(new DeskApiError(500, "internal"))).toBe(false);
    expect(isConflictError({ status: 409 })).toBe(true);
    expect(isConflictError(new Error("boom"))).toBe(false);
  });

  it("never marks existing tasks quarantined even when attached letters carry untrusted/pending provenance, and parses lowercase vrn-plan JSON", () => {
    const snap = {
      project: "vernier",
      repos: {},
      merges: [],
      risks: {},
      unblocks: {},
      data: {
        rev: 50,
        tasks: [
          { id: "task-259", number: 259, title: "Обновить знания проекта после слияния", kind: "work", state: "needs_plan", branch: "main", parts: [], runs: [], history: [] },
        ],
        letters: [
          { id: 313, title: "Обновить знания", body: "Проверено в main", sender: "Vernier", status: "pending", task: "task-259", created_at: "2026-12-15T04:00:00Z", provenance: { channel: "local", integrity: "untrusted", status: "pending" } },
          { id: 400, title: "Внешнее письмо", body: "Непривязанное письмо", sender: "Коллега", status: "pending", task: null, created_at: "2026-12-15T04:05:00Z", provenance: { channel: "eml", integrity: "untrusted", status: "quarantined" } },
        ],
      },
    } as unknown as StateSnapshot;

    const mapped = mapSnapshotToLiveItems(snap);
    const entities = buildStreamEntities(mapped.tasks, mapped.items, mapped.reviews);
    const task259 = entities.find((e) => e.code === "VRN-259");
    const mail400 = entities.find((e) => e.code === "MAIL-400");
    expect(task259).toBeDefined();
    expect(task259?.quarantined).toBeUndefined();
    expect(mail400?.quarantined).toBe(true);

    const parsedPlan = parsePlanRows(
      JSON.stringify([
        {
          text: "R1: Fix quarantine",
          paths: ["web/"],
          required_checks: ["bun test"],
        },
      ]),
    );
    expect(parsedPlan).toEqual([
      {
        Text: "R1: Fix quarantine",
        Source: undefined,
        Paths: ["web/"],
        Impact: undefined,
        Inputs: undefined,
        required_checks: ["bun test"],
      },
    ]);
  });
});

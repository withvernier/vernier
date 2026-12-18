import { describe, expect, it } from "bun:test";
import type { KnowledgeResponse, PlanPreflightWarning, StateSnapshot } from "@/api/generated/model";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import { mapKnowledgeToDocs } from "@/api/use-desk-data";
import { buildOobDiscrepancy, projectLetterProvenance } from "@/api/desk/snapshot-provenance";

describe("Desk knowledge and OOB projections", () => {
  it("scrubs GET /api/knowledge from C4 summary in mapKnowledgeToDocs", () => {
    const response = {
      branch: "main",
      sha: "abcdef1234567890",
      architecture: {
        system: { name: "Vernier", id: "ctx", description: "" },
        containers: [{ id: "desk", name: "Desk" }],
        components: [],
        relations: [],
        traces: [],
      },
      checklists: {},
      specs: [],
      adrs: [],
    } as unknown as KnowledgeResponse;

    const docs = mapKnowledgeToDocs(response);
    const c4 = docs.find((d) => d.id === "live-c4");
    expect(c4?.summary).toContain("Документ из базы знаний");
    expect(c4?.summary).not.toContain("GET /api/knowledge");
  });

  it("honors oob.status in buildOobDiscrepancy and marks task_created non-quarantined in projectLetterProvenance", () => {
    const baseOob = {
      id: 42, repo: "sdd-harness-next", branch: "main", commitSha: "abc1234567890", author: "Алексей",
      committedAt: "2026-12-16T10:00:00Z", subject: "hotfix: direct commit", files: ["internal/desk/api.go"],
      affectedC4: ["desk"], affectedSpecs: [], affectedAdrs: [], detectedAt: "2026-12-16T10:00:05Z",
      activeTaskOverlaps: [{ taskKey: "VRN-601", taskId: "task-601", overlappingPaths: ["internal/desk/api.go"] }],
      reflexionOk: true as boolean | null, status: "unreviewed",
    };

    // dismissed clears discrepancy even if historical overlaps and reflexionOk=false remain stored
    expect(buildOobDiscrepancy({ ...baseOob, status: "dismissed", reflexionOk: false })).toBeUndefined();
    expect(buildOobDiscrepancy({ ...baseOob, status: "  DISMISSED  ", reflexionOk: true })).toBeUndefined();

    // linked and task_created clear historical overlap discrepancy when reflexionOk !== false
    expect(buildOobDiscrepancy({ ...baseOob, status: "linked", reflexionOk: true })).toBeUndefined();
    expect(buildOobDiscrepancy({ ...baseOob, status: "linked", reflexionOk: null })).toBeUndefined();
    expect(buildOobDiscrepancy({ ...baseOob, status: "task_created", reflexionOk: true })).toBeUndefined();
    expect(buildOobDiscrepancy({ ...baseOob, status: "task_created", reflexionOk: null })).toBeUndefined();

    // linked and task_created still surface genuine C4 drift when reflexionOk === false (pointing to C4, not stale overlap)
    const linkedDrift = buildOobDiscrepancy({ ...baseOob, status: "linked", reflexionOk: false });
    expect(linkedDrift).toBeDefined();
    expect(linkedDrift?.targetKind).toBe("doc");
    expect(linkedDrift?.targetId).toBe("desk");
    expect(linkedDrift?.summary).toContain("C4");

    const taskCreatedDrift = buildOobDiscrepancy({ ...baseOob, status: "task_created", reflexionOk: false });
    expect(taskCreatedDrift).toBeDefined();
    expect(taskCreatedDrift?.targetKind).toBe("doc");
    expect(taskCreatedDrift?.summary).toContain("C4");

    // unreviewed keeps overlap discrepancy
    const unreviewed = buildOobDiscrepancy({ ...baseOob, status: "unreviewed", reflexionOk: true });
    expect(unreviewed?.targetKind).toBe("entity");
    expect(unreviewed?.targetId).toBe("VRN-601");

    // projectLetterProvenance treats task_created alongside linked/dismissed as non-quarantined
    const rawLetter = {
      id: 900, title: "Прямой коммит", body: "body", sender: "Алексей", status: "open", task: null,
      created_at: "2026-12-16T10:00:00Z",
      provenance: { channel: "git", sender_kind: "human", integrity: "untrusted", status: "quarantined" },
    };
    expect(projectLetterProvenance(rawLetter, { ...baseOob, status: "task_created" }).quarantined).toBe(false);
    expect(projectLetterProvenance(rawLetter, { ...baseOob, status: "linked" }).quarantined).toBe(false);
    expect(projectLetterProvenance(rawLetter, { ...baseOob, status: "dismissed" }).quarantined).toBe(false);
    expect(projectLetterProvenance(rawLetter, { ...baseOob, status: "unreviewed" }).quarantined).toBe(true);
  });
});

it("projects current L4 warnings into the plan sheet task", () => {
  const warning = {
    code: "merge_check_unavailable",
    part: "R2",
    path: "~/.vernier/merge-checks/project.json",
    message: "Для сценария «current» нужна разрешённая команда L4.",
  };
  const rawTask = {
    id: "task-482",
    number: 482,
    title: "L4",
    kind: "work",
    state: "plan_review",
  };
  const snapshot = (warnings?: PlanPreflightWarning[]): StateSnapshot => ({
    data: { tasks: [{ ...rawTask, merge_check_warnings: warnings }] },
    merges: [],
    unblocks: {},
    project: "project",
    repos: {},
    scope: "local",
  });

  expect(mapSnapshotToLiveItems(snapshot([warning])).tasks[0]?.mergeCheckWarnings).toEqual([warning]);
  expect(mapSnapshotToLiveItems(snapshot()).tasks[0]?.mergeCheckWarnings).toBeUndefined();
});

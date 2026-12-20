import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import type { DeskScenarioEvidence } from "@/api/desk/types";
import type { ReviewArtifact } from "@/features/desk/sheets/review-artifacts-panel";
import { buildStreamEntities } from "@/lib/stream-items";
import { currentProof, EvidenceList, matchingLogs, summarizeProof } from "./review-proof";
import { MergeAirlockProof } from "./task-timeline-gate";

const sha = "a".repeat(40);
const tree = "b".repeat(40);
const digest = "d".repeat(64);
const report = `eval=passed commit=${sha} tree=${tree} dirty=false checks=1 evidence_sha256=${digest} facts_v1=bun:PGHOST:${digest}`;
const row: DeskScenarioEvidence = {
  status: "passed", scenario: "acceptance", required: true, test: "bun", sha, tree_sha: tree, report,
};
const merge = { repo: "local", sha, target: "main", commits: [sha], tasks: ["VRN-630"], canMerge: true };
const outcome = {
  run: 55, code_sha: sha, source: "evaluate", check_key: "eval-1",
  passed: true, exit_code: 0, duration_ms: 23, output_excerpt: "sensitive-output",
};
function fixture(check = outcome, evidence = [row]) {
  const snapshot = mapSnapshotToLiveItems({
    project: "test", repos: {}, scope: "project", unblocks: {}, merges: [merge],
    data: { tasks: [{
      id: "local-task", number: 630, title: "Proof", kind: "work", state: "evidence_complete",
      parts: [{ key: "R1", text: "First", request: 42, required_checks: ["acceptance"],
        commits: { local: sha }, state: "accepted", check_outcomes: [check],
        test_guard: { request: 42, passed: true, code_sha: sha } }],
      history: [
        { id: 42, key: "R1", at: "", decision: "approve", commits: { local: sha }, evidence,
          checkout: { run: 55, base: tree, branch: "feat" } },
        { id: 43, key: "R2", at: "", decision: "approve", commits: { local: sha },
          evidence: [{ ...row, scenario: "wrong part" }] },
      ],
    }] },
  });
  return buildStreamEntities(snapshot.tasks, snapshot.items, snapshot.reviews)[0];
}

describe("Review proof", () => {
  it("binds a merge to the exact request and exposes the run without raw report or output", () => {
    const proof = currentProof(fixture());
    expect(proof.evidence).toEqual([row]);
    expect(summarizeProof(proof).complete).toBe(true);
    expect(JSON.stringify(proof)).not.toContain("sensitive-output");
    const html = renderToStaticMarkup(<EvidenceList {...proof} />);
    for (const value of [
      "1/1",
      "test-guard",
      "eval-1",
      "evaluate",
      "23 мс",
      "exit 0",
      "PGHOST",
      "bun",
      sha.slice(0, 12),
      tree.slice(0, 12),
      "Лог проверки",
    ]) {
      expect(html).toContain(value);
    }
    expect(html).not.toContain(digest);
  });

  it("does not borrow a newer approval when a result has no evidence", () => {
    const proof = currentProof(fixture(outcome, []));
    expect(summarizeProof(proof).rows[0].state).toBe("missing");
    const html = renderToStaticMarkup(<MergeAirlockProof merge={merge} parts={[]} context={proof} mergeEvidence={proof.evidence} />);
    expect(html).toContain("Нет данных");
    expect(html).not.toContain("wrong part");
    expect(html).not.toContain("data-merge-proof-toggle");
  });

  it("keeps manual attestation distinct and ignores runs on another request or commit", () => {
    const manual = { ...outcome, source: "pair_finish", check_key: "pair_checks" };
    const proof = currentProof(fixture(manual, []));
    expect(summarizeProof(proof).complete).toBe(false);
    const html = renderToStaticMarkup(<EvidenceList {...proof} />);
    expect(html).toContain("ручная отметка");
    expect(html).toContain(">pair<");
    expect(html).toContain('data-proof-state="missing"');
    expect(currentProof(fixture({ ...manual, run: 54 })).outcomes).toEqual([]);
    expect(currentProof(fixture({ ...manual, code_sha: tree })).outcomes).toEqual([]);
    const task = fixture();
    task.liveRef = { ...task.liveRef, requestId: 43, partKey: "R1" };
    expect(currentProof(task).evidence).toEqual([]);
  });

  it("rejects stale, skipped, failed, malformed, missing or inconsistent results", () => {
    const base = { evidence: [row], expectedSha: sha };
    for (const patch of [
      { sha: tree }, { tree_sha: sha }, { report: "passed" }, { status: "skipped" },
      { status: "failed" }, { report: report.replace("dirty=false", "dirty=true") },
      { report: report.replace("checks=1", "checks=0") }, { test: "" },
    ] as Partial<DeskScenarioEvidence>[]) {
      expect(summarizeProof({ ...base, evidence: [{ ...row, ...patch }] }).complete).toBe(false);
    }
    expect(summarizeProof({ ...base, expectedSha: undefined }).complete).toBe(false);
    expect(summarizeProof({ ...base, guardPassed: false }).complete).toBe(false);
    expect(summarizeProof({ ...base, outcomes: [{ ...outcome, exit_code: 1 }] }).complete).toBe(false);
    expect(summarizeProof({ ...base, requiredChecks: ["unreported"] }).complete).toBe(false);
    expect(summarizeProof({ ...base, evidence: [row, { ...row, tree_sha: sha }] }).passed).toBe(0);
  });

  it("recognizes an isolated regression and checks the head tree", () => {
    const regression = `regression=confirmed test=TestProof test_sha256=${digest} base=${tree}(tree:${sha},assertion_failed) head=${sha}(tree:${tree},passed) overlay=true evidence_sha256=${digest}`;
    const evidence = [{ ...row, test: "TestProof", report: regression }];
    expect(summarizeProof({ evidence, expectedSha: sha }).complete).toBe(true);
    expect(summarizeProof({ evidence, expectedSha: tree }).complete).toBe(false);
  });

  it("only lists command logs recorded by the runner on the matching part and tree", () => {
    const item = { kind: "command_log", request_id: 42, part_key: "R1", tree_sha: tree, provenance: "harness_captured" } as ReviewArtifact;
    const items: ReviewArtifact[] = [item, { ...item, tree_sha: sha }, { ...item, request_id: 13 },
      { ...item, part_key: "R2" }, { ...item, provenance: "agent_uploaded" }, { ...item, kind: "screenshot" }];
    expect(matchingLogs(items, { requestId: 42, partKey: "R1", tree })).toEqual([item]);
  });
});

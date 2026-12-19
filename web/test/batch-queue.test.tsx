import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { Integration } from "@/api/generated/model";
import { QueueChanges, queueChanges, queueKey } from "@/features/desk/batch-queue";
import { buildMergeBatchPayload, selectCompatibleMergeBatch } from "@/features/desk/batch-selection";

function branch(id: number, patch: Partial<Integration> = {}): Integration {
  const sha = String(id).repeat(40);
  return {
    repo: "project", target: "main", targetHead: "a".repeat(40), canMerge: true,
    source: `feat/${id}`, sha, commits: [sha], tasks: [`VRN-${id}`], ...patch,
  };
}

function batch(merges = [branch(1), branch(2)], tasks: unknown[] = []) {
  const result = selectCompatibleMergeBatch({
    project: "project", scope: "project", repos: {}, unblocks: {}, merges, data: { tasks },
  });
  if (!result) throw new Error("Expected batch");
  return result;
}

describe("live merge queue", () => {
  it("explains all simultaneous branch changes and keeps conflicts outside the new payload", () => {
    const before = batch();
    const after = batch([
      branch(1, { sha: "b".repeat(40), batchCompatible: true }),
      branch(2, { batchConflicts: ["main.go"] }),
      branch(3, { batchCompatible: true }),
    ]);
    const changes = queueChanges(before, after);
    expect(changes.added).toEqual(["feat/3"]);
    expect(changes.removed).toEqual(["feat/2"]);
    expect(changes.updated).toEqual(["feat/1 1111111 → bbbbbbb"]);
    expect(after.excluded[0].conflicts).toEqual(["main.go"]);
    expect(buildMergeBatchPayload(after, 77).items?.map((item) => item.source)).toEqual(["feat/1", "feat/3"]);
  });

  it("compares entire revision pins, checkout, order, sync metadata and dry run state", () => {
    const before = batch();
    const changed = { ...before, targetHead: "a".repeat(39) + "b" };
    expect(queueChanges(before, changed).targetChanged).toBe(true);
    expect(queueChanges(before, changed).updated).toEqual([]);
    expect(renderToStaticMarkup(
      <QueueChanges before={before} after={changed} submitting={false} onReview={() => {}} />,
    )).toContain(changed.targetHead);
    const reordered = batch([branch(2), branch(1)]);
    expect(queueChanges(before, reordered).reordered).toBe(true);
    for (const next of [changed, reordered, batch([branch(1, { syncHead: "d".repeat(40) }), branch(2)]),
      { ...before, updateCheckout: true }, { ...before, dryRunVerified: true }]) {
      expect(queueKey(before)).not.toEqual(queueKey(next));
    }
  });

  it("shows a separate review action only when a new batch exists", () => {
    const before = batch();
    expect(queueChanges(before, null).removed).toEqual(["feat/1", "feat/2"]);
    const html = (after: typeof before | null) => renderToStaticMarkup(
      <QueueChanges before={before} after={after} submitting={false} onReview={() => {}} />,
    );
    expect(html(null)).not.toContain("data-queue-review");
    expect(html(batch([branch(2), branch(3)]))).toContain("data-queue-review");
    expect(html(batch([branch(2), branch(3)]))).not.toContain("data-batch-merge-confirm");
  });

  it("shows only pending dependencies on whole tasks and ignores unrelated changes", () => {
    const task = { number: 7, state: "results_due", verdict: "approve", parts: [
      { key: "R1", state: "missing", depends: ["VRN-1", "VRN-1", "VRN-2:R1", "VRN-3"] },
      { key: "R2", state: "accepted", depends: ["VRN-2"] },
      { key: "R3", state: "returned", depends: null },
    ] };
    const after = batch(undefined, [task, { ...task, number: 9, state: "closed" }, { ...task, verdict: "" }]);
    expect([...after.waiting!]).toEqual([["VRN-1", ["VRN-7:R1"]]]);
    expect(queueKey(batch())).toEqual(queueKey(after));
    expect("waiting" in buildMergeBatchPayload(after, 1)).toBe(false);
  });
});

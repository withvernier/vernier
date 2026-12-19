import { RefreshCw } from "lucide-react";
import type { Integration } from "@/api/generated/model";
import { Button } from "@/components/ui/button";
import { integrationKey } from "@/features/task-timeline/decision";
import { useQueueLabels } from "./batch-queue-copy";
import type { CompatibleMergeBatch } from "./batch-selection";

type Batch = CompatibleMergeBatch | null;

// Compare the exact Git inputs. A Desk revision by itself is not a change.
export function queueKey(batch: Batch) {
  return batch && JSON.stringify([
    batch.repo, batch.target, batch.targetHead, batch.updateCheckout,
    batch.dryRunVerified, batch.items.map(integrationKey),
  ]);
}

function revision(sha: string, other: string) {
  const short = sha.slice(0, 7);
  return sha !== other && other.startsWith(short) ? sha : short;
}

function sourceKey(item: Integration) {
  return integrationKey({ ...item, target: "", targetHead: "", updateCheckout: false });
}

export function queueChanges(before: Batch, after: Batch) {
  const prior = new Map(before?.items.map((item) => [item.source, item]));
  const next = new Map(after?.items.map((item) => [item.source, item]));
  const added = [...next.keys()].filter((name) => !prior.has(name));
  const removed = [...prior.keys()].filter((name) => !next.has(name));
  const updated: string[] = [];
  for (const [name, item] of next) {
    const old = prior.get(name);
    if (!old || sourceKey(old) === sourceKey(item)) continue;
    const rev = old.sha === item.sha ? "" : ` ${revision(old.sha, item.sha)} → ${revision(item.sha, old.sha)}`;
    updated.push(`${name}${rev}`);
  }
  return {
    added, removed, updated,
    reordered: !added.length && !removed.length &&
      before?.items.some((item, index) => item.source !== after?.items[index]?.source),
    targetChanged: before && after &&
      (before.target !== after.target || before.targetHead !== after.targetHead || before.repo !== after.repo),
  };
}

function targetLabel(batch: CompatibleMergeBatch, other: CompatibleMergeBatch) {
  return `${batch.repo !== other.repo ? batch.repo + " / " : ""}${batch.target} @ ${revision(batch.targetHead, other.targetHead)}`;
}

export function QueueChanges({
  before, after, onReview, submitting,
}: {
  before: Batch;
  after: Batch;
  onReview: () => void;
  submitting: boolean;
}) {
  const copy = useQueueLabels();
  const diff = queueChanges(before, after);
  return (
    <section className="space-y-2 rounded-xl border border-warning-border bg-warning-bg/50 p-3 text-xs text-warning-fg">
      <div role="status" className="space-y-1 [overflow-wrap:anywhere]">
        <h3 className="font-semibold">{copy.title}</h3>
        {before && after && <>
          {diff.targetChanged && <p className="font-mono">{targetLabel(before, after)} → {targetLabel(after, before)}</p>}
          {before.updateCheckout !== after.updateCheckout && <p>{copy.checkout}</p>}
          {before.dryRunVerified !== after.dryRunVerified && <p>{copy.check}</p>}
        </>}
        {diff.reordered && <p>{copy.order}</p>}
        {(["removed", "added", "updated"] as const).map((key) => diff[key].length > 0 && (
          <p key={key} data-queue-change={key}>
            {copy[key]} · <span className="font-mono">{diff[key].join(", ")}</span>
          </p>
        ))}
        {after && <p>{copy.recheck}</p>}
      </div>
      {after && (
        <Button size="sm" variant="outline" data-queue-review="true" disabled={submitting} onClick={onReview}>
          <RefreshCw className="size-3" />{copy.review}
        </Button>
      )}
    </section>
  );
}

export function QueueDependencies({ waiting }: Pick<CompatibleMergeBatch, "waiting">) {
  const copy = useQueueLabels();
  if (!waiting?.size) return null;
  return (
    <div className="space-y-1 text-[11.5px] text-muted-foreground">
      <p>{copy.waiting}</p>
      {[...waiting].map(([task, parts]) => (
        <p key={task} className="font-mono [overflow-wrap:anywhere]">{parts.join(", ")} ← {task}</p>
      ))}
    </div>
  );
}

import { CheckCircle2, CircleAlert } from "lucide-react";
import { useEffect, useState } from "react";
import type { DeskCheckOutcome, DeskScenarioEvidence } from "@/api/desk/types";
import { deskFetch } from "@/api/mutator";
import {
  ArtifactLogItem,
  type ReviewArtifact,
  type ReviewArtifactsResponse,
} from "@/features/desk/sheets/review-artifacts-panel";
import { cn } from "@/lib/cn";
import { useLocale, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { proofLabels } from "./review-proof-labels";

type Row = Pick<DeskScenarioEvidence, "scenario" | "status"> & Partial<DeskScenarioEvidence>;
export interface ProofProps {
  evidence: Row[];
  expectedSha?: string;
  requestId?: number;
  partKey?: string;
  requiredChecks?: string[];
  outcomes?: DeskCheckOutcome[];
  guardPassed?: boolean;
}

const gitId = /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/;

export function currentProof(entity: StreamEntity): ProofProps {
  const ref = entity.liveRef;
  const requestId = ref?.requestId;
  // A merge inbox item can use a fallback request from another part.
  // Never substitute the most recently approved result for this request.
  const review = requestId ? entity.history.find((h) => h.id === requestId) : undefined;
  const partKey = ref?.partKey || review?.key || undefined;
  const part = entity.parts.find((p) => p.key === partKey);
  const mismatch = Boolean(
    (part?.requestId && part.requestId !== requestId) ||
    (review && review.key !== partKey) ||
    (ref?.merge && review && !["approve", "approved"].includes(review.decision)),
  );
  const boundReview = mismatch || (ref?.merge && ref.merge.sha !== review?.commitSha) ? undefined : review;
  return {
    evidence: mismatch ? [] : ref?.evidence ?? review?.evidence ?? [],
    expectedSha: ref?.merge?.sha ?? boundReview?.commitSha,
    requiredChecks: part?.requiredChecks,
    partKey,
    requestId: boundReview ? requestId : undefined,
    outcomes: boundReview?.checkOutcomes,
    guardPassed: boundReview?.guardPassed,
  };
}

// Desk validates submitted reports. Here check that the displayed commit, tree
// and verdict still describe that same run, without rendering the raw report.
function verdict(row: Row, expectedSha?: string): Row["status"] | "uncertain" | "stale" | "dirty" {
  const report = row.report ?? "";
  if (row.sha && expectedSha && row.sha !== expectedSha) return "stale";
  if (report.includes(" dirty=true ")) return "dirty";
  if (row.status !== "passed") return row.status;
  if (!expectedSha || !gitId.test(expectedSha) || !row.sha || !row.tree_sha ||
      !gitId.test(row.tree_sha) || !row.test?.trim() ||
      !/ evidence_sha256=[a-f0-9]{64}(?: |$)/.test(report)) return "uncertain";
  if (report.startsWith("eval=passed ")) {
    if (!report.includes(" dirty=false ") || !/ checks=[1-9]\d* /.test(report)) return "uncertain";
    return report.includes(` commit=${row.sha} tree=${row.tree_sha} `) ? "passed" : "stale";
  }
  if (report.startsWith("regression=confirmed ") && / test_sha256=[a-f0-9]{64} /.test(report) &&
      / base=[a-f0-9]{40,64}\(tree:[a-f0-9]{40,64},assertion_failed\) /.test(report)) {
    return report.includes(` head=${row.sha}(tree:${row.tree_sha},passed) `) ? "passed" : "stale";
  }
  return "uncertain";
}

export function summarizeProof({ evidence, expectedSha, guardPassed, outcomes, requiredChecks = [] }: ProofProps) {
  const missing = [...new Set(requiredChecks)].filter(
    (name) => !evidence.some((row) => row.scenario === name),
  );
  const all: Row[] = [...evidence, ...missing.map((scenario) => ({ scenario, status: "missing" as const }))];
  const trees = new Set(all.map((row) => row.tree_sha).filter(Boolean));
  const rows = all.map((row) => ({
    row,
    state: trees.size > 1 && row.status === "passed" ? "stale" as const : verdict(row, expectedSha),
    required: row.required || requiredChecks.includes(row.scenario),
  }));
  const passed = rows.filter(({ state }) => state === "passed").length;
  const [tree] = trees;
  return {
    rows, passed,
    complete: passed > 0 && passed === rows.length && guardPassed !== false &&
      !outcomes?.some((o) => o.source === "pair_finish" || !o.passed || o.exit_code !== 0),
    tree: trees.size === 1 && tree && gitId.test(tree) ? tree : undefined,
  };
}

const commands = new Set(
  "shell go bun node npm pnpm yarn deno java gradle gradlew mvn mvnw python python3 pytest cargo make sh bash".split(" "),
);
const settings = new Set(
  "DATABASE_URL PGHOST PGPORT PGDATABASE REDIS_URL DOCKER_HOST MOCK_SERVER_URL MOCK_MODE".split(" "),
);

function RunConditions({ check }: { check: Row }) {
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  const facts = / facts_v1=([a-z0-9,]+):([A-Z_,]*):[a-f0-9]{64}$/.exec(check.report ?? "");
  const tools = facts?.[1].split(",") ?? [];
  const env = facts?.[2] ? facts[2].split(",") : [];
  const known = tools.length > 0 && tools.every((t) => commands.has(t)) && env.every((k) => settings.has(k));
  return (
    <span className="mt-1 block text-[11px] leading-relaxed text-muted-foreground">
      {known ? <>{labels.run} · {tools.join(", ")}</> : labels.unknown}
      {known && env.length > 0 && <span className="block">{labels.env} {env.join(", ")}. {labels.note}</span>}
    </span>
  );
}

interface LogContext {
  requestId: number;
  partKey: string;
  tree: string;
}

export function matchingLogs(items: ReviewArtifact[], { requestId, partKey, tree }: LogContext) {
  return items.filter((a) =>
    a.kind === "command_log" && a.provenance === "harness_captured" && a.tree_sha === tree &&
    a.part_key === partKey && (!a.request_id || a.request_id === requestId),
  );
}

function RunLogs({ requestId, partKey, tree }: LogContext) {
  const [locale] = useLocale();
  const tr = useT();
  const [open, setOpen] = useState(false);
  const [items, setItems] = useState<ReviewArtifact[] | "error">();
  useEffect(() => {
    if (!open) return;
    let active = true;
    setItems(undefined);
    deskFetch<ReviewArtifactsResponse>(`/api/review-artifacts?request_id=${requestId}`)
      .then(({ artifacts }) => {
        if (active) setItems(matchingLogs(artifacts ?? [], { requestId, partKey, tree }));
      })
      .catch(() => { if (active) setItems("error"); });
    return () => { active = false; };
  }, [open, requestId, partKey, tree]);
  return (
    <details className="p-2 text-[12px]" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer text-foreground-secondary">{tr("sheet.artifactsLogCommand")} · {partKey} · tree {tree.slice(0, 9)}</summary>
      {open && <div role="status" className="mt-2 text-muted-foreground">
        {!items ? tr("sheet.artifactsLoadingOutput") : items === "error" ? tr("sheet.artifactsLoadError")
          : !items.length ? proofLabels[locale].noLogs
          : items.map((item) => <ArtifactLogItem key={item.id} artifact={item} expectedTreeSha={tree} />)}
      </div>}
    </details>
  );
}

function OutcomeSummary({ outcomes, guardPassed }: Pick<ProofProps, "outcomes" | "guardPassed">) {
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  const tr = useT();
  return (
    <>
      {guardPassed != null && <p className={cn("px-3 py-2", guardPassed ? "text-muted-foreground" : "text-danger-fg")}>
        {tr(guardPassed ? "sheet.guardPassed" : "sheet.guardFailed")}
      </p>}
      {outcomes?.map((check) => {
        const manual = check.source === "pair_finish";
        const ok = check.passed === true && check.exit_code === 0;
        const source = manual ? "vrn pair finish" : check.source === "evaluate" ? "vrn agent evaluate" : check.source;
        return (
          <p key={check.check_key} className={cn("px-3 py-2", ok ? "text-muted-foreground" : "text-danger-fg")}>
            <code>{source}{manual ? ` --checks-passed=${check.passed}` : ""}</code>
            {!manual && <> · {ok ? labels.passed : labels.failed}</>}
            {manual ? <span className="block">{labels.pair}</span>
              : <span className="block font-mono text-[11px]">{check.check_key} · exit {check.exit_code} · {check.duration_ms} ms</span>}
          </p>
        );
      })}
    </>
  );
}

export function EvidenceList(props: ProofProps) {
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  const { rows, passed, tree } = summarizeProof(props);
  const { partKey, requestId, expectedSha } = props;
  if (!rows.length && !partKey) return null;
  return (
    <section className="min-w-0 divide-y divide-border-subtle/70 rounded-xl border border-border-subtle bg-surface-subtle/30 text-[12px] [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline gap-2 px-3 py-2">
        <strong>{labels.checks} · {rows.length ? `${passed}/${rows.length}` : labels.missing}</strong>
        <span className="font-mono text-[11px] text-muted-foreground">
          {[partKey, requestId && `#${requestId}`, expectedSha && gitId.test(expectedSha) && expectedSha.slice(0, 9)].filter(Boolean).join(" · ")}
        </span>
      </div>
      <OutcomeSummary outcomes={props.outcomes} guardPassed={props.guardPassed} />
      {rows.map(({ row, state, required }, i) => {
        const ok = state === "passed";
        const danger = state === "failed" || state === "dirty";
        const Icon = ok ? CheckCircle2 : CircleAlert;
        return (
          <details key={i} data-proof-state={state} className="px-3 py-2">
            <summary className="cursor-pointer text-foreground-secondary">
              <span className={cn("mr-2 inline-flex items-center gap-1 align-middle font-medium",
                ok ? "text-success-fg" : danger ? "text-danger-fg" : "text-warning-fg")}>
                <Icon className="size-3.5 shrink-0" />
                {labels[state] ?? labels.uncertain}
              </span>
              {row.scenario}
            </summary>
            <div className="mt-1 pl-4 text-[11px] text-muted-foreground">
              {required && <p>{labels.required}</p>}
              {row.sha && gitId.test(row.sha) && <code className="block">commit {row.sha}</code>}
              {row.tree_sha && gitId.test(row.tree_sha) && <code className="block">tree {row.tree_sha}</code>}
              {row.report?.startsWith("regression=") && row.test && /^[a-zA-Z0-9_/.+-]+$/.test(row.test) && <code className="block">{row.test}</code>}
              {row.status === "passed" && !ok && !expectedSha && <p>{labels.passed} · {labels.uncertain}</p>}
              <RunConditions check={row} />
            </div>
          </details>
        );
      })}
      {tree && requestId && partKey && <RunLogs key={`${requestId}/${partKey}/${tree}`} requestId={requestId} partKey={partKey} tree={tree} />}
    </section>
  );
}

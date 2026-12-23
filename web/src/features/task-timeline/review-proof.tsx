import { CheckCircle2, ChevronRight, CircleAlert, ShieldCheck, XCircle } from "lucide-react";
import { lazy, Suspense, useEffect, useState } from "react";
import type { DeskCheckOutcome, DeskScenarioEvidence } from "@/api/desk/types";
import { getReviewArtifacts } from "@/api/desk/review-artifacts";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import type { ReviewArtifact } from "@/features/desk/sheets/review-artifacts-model";
import { formatDurationHuman } from "@/features/desk/sheets/result-summary-format";
import { cn } from "@/lib/cn";
import { useLocale, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { proofLabels } from "./review-proof-labels";

const LazyArtifactLogItem = lazy(() =>
  import("@/features/desk/sheets/review-artifacts-panel").then((m) => ({ default: m.ArtifactLogItem })),
);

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

function normalizeScenarioKey(value?: string | null): string {
  return (value ?? "").trim().toLowerCase();
}

export function summarizeProof({ evidence, expectedSha, guardPassed, outcomes, requiredChecks = [] }: ProofProps) {
  const evidenceKeys = new Set(
    evidence.map((row) => normalizeScenarioKey(row.scenario)).filter(Boolean),
  );
  const requiredKeys = new Set<string>();
  const missing: string[] = [];
  for (const name of requiredChecks) {
    const key = normalizeScenarioKey(name);
    if (!key || requiredKeys.has(key)) continue;
    requiredKeys.add(key);
    if (!evidenceKeys.has(key)) missing.push(name);
  }
  const all: Row[] = [...evidence, ...missing.map((scenario) => ({ scenario, status: "missing" as const }))];
  const trees = new Set(all.map((row) => row.tree_sha).filter(Boolean));
  const rows = all.map((row) => ({
    row,
    state: trees.size > 1 && row.status === "passed" ? "stale" as const : verdict(row, expectedSha),
    required: Boolean(row.required) || requiredKeys.has(normalizeScenarioKey(row.scenario)),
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
    getReviewArtifacts(requestId)
      .then(({ artifacts }) => {
        if (active) setItems(matchingLogs(artifacts ?? [], { requestId, partKey, tree }));
      })
      .catch(() => { if (active) setItems("error"); });
    return () => { active = false; };
  }, [open, requestId, partKey, tree]);
  return (
    <div className="py-1.5 text-[12px]">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1 text-left text-foreground-secondary transition-colors hover:bg-surface-hover/40 hover:text-foreground cursor-pointer"
      >
        <span className="truncate font-mono text-[11.5px]">
          {tr("sheet.artifactsLogCommand")} · {partKey} · tree {tree.slice(0, 8)}
        </span>
        <ChevronRight
          className={cn(
            "size-3.5 shrink-0 text-muted-foreground transition-transform duration-150",
            open && "rotate-90",
          )}
        />
      </button>
      <SmoothCollapse open={open}>
        {open && (
          <div role="status" className="mt-1.5 px-2 text-muted-foreground">
            {!items ? tr("sheet.artifactsLoadingOutput") : items === "error" ? tr("sheet.artifactsLoadError")
              : !items.length ? proofLabels[locale].noLogs
              : (
                <Suspense fallback={tr("sheet.artifactsLoadingOutput")}>
                  {items.map((item) => <LazyArtifactLogItem key={item.id} artifact={item} expectedTreeSha={tree} />)}
                </Suspense>
              )}
          </div>
        )}
      </SmoothCollapse>
    </div>
  );
}

function OutcomeSummary({ outcomes, guardPassed }: Pick<ProofProps, "outcomes" | "guardPassed">) {
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  return (
    <>
      {guardPassed != null && (
        <div className="flex items-center justify-between gap-2 px-2 py-2">
          <div className="flex min-w-0 items-center gap-2">
            <ShieldCheck className={cn("size-3.5 shrink-0", guardPassed ? "text-success-fg" : "text-danger-fg")} />
            <span className="font-mono text-[12px] font-medium text-foreground">test-guard</span>
          </div>
          <span
            className={cn(
              "inline-flex h-5 items-center rounded-md border px-1.5 text-[11px] font-medium leading-none",
              guardPassed
                ? "border-success-border/65 bg-success-bg/50 text-success-fg"
                : "border-danger-border/75 bg-danger-bg/50 text-danger-fg",
            )}
          >
            {guardPassed ? labels.passed : labels.failed}
          </span>
        </div>
      )}
      {outcomes?.map((check) => {
        const manual = check.source === "pair_finish";
        const ok = check.passed === true && check.exit_code === 0;
        const sourceTag = manual ? "pair" : check.source === "evaluate" ? "evaluate" : check.source;
        const dur = formatDurationHuman(check.duration_ms, locale);
        return (
          <div key={check.check_key} className="flex items-center justify-between gap-2 px-2 py-2">
            <div className="flex min-w-0 items-center gap-2">
              {manual ? (
                <CircleAlert className="size-3.5 shrink-0 text-warning-fg" />
              ) : ok ? (
                <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" />
              ) : (
                <XCircle className="size-3.5 shrink-0 text-danger-fg" />
              )}
              <span className="truncate font-mono text-[12px] text-foreground">
                {manual ? labels.pair : check.check_key}
              </span>
              <span className="inline-flex h-5 shrink-0 items-center rounded-md border border-border-subtle bg-surface-subtle/70 px-1.5 text-[10.5px] font-medium leading-none text-muted-foreground">
                {sourceTag}
              </span>
            </div>
            <span className={cn("shrink-0 font-mono text-[11px] tabular-nums", ok ? "text-muted-foreground" : "text-danger-fg")}>
              {manual ? (ok ? labels.passed : labels.failed) : [dur, `exit ${check.exit_code}`].filter(Boolean).join(" · ")}
            </span>
          </div>
        );
      })}
    </>
  );
}

function ProofScenarioRow({
  row,
  state,
  required,
  expectedSha,
}: {
  row: Row;
  state: string;
  required?: boolean;
  expectedSha?: string;
}) {
  const [open, setOpen] = useState(false);
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  const ok = state === "passed";
  const danger = state === "failed" || state === "dirty";
  const Icon = ok ? CheckCircle2 : danger ? XCircle : CircleAlert;
  return (
    <div data-proof-state={state} className="py-1">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-surface-hover/40 cursor-pointer"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <Icon
            className={cn(
              "size-3.5 shrink-0",
              ok ? "text-success-fg" : danger ? "text-danger-fg" : "text-warning-fg",
            )}
          />
          <span className="min-w-0 truncate font-mono text-[12px] font-medium text-foreground">
            {row.scenario}
          </span>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <span
            className={cn(
              "inline-flex h-5 items-center rounded-md border px-1.5 text-[11px] font-medium leading-none",
              ok
                ? "border-success-border/65 bg-success-bg/50 text-success-fg"
                : danger
                  ? "border-danger-border/75 bg-danger-bg/50 text-danger-fg"
                  : "border-warning-border/75 bg-warning-bg/50 text-warning-fg",
            )}
          >
            {labels[state as keyof typeof labels] ?? labels.uncertain}
          </span>
          <ChevronRight
            className={cn(
              "size-3.5 shrink-0 text-muted-foreground transition-transform duration-150",
              open && "rotate-90",
            )}
          />
        </div>
      </button>
      <SmoothCollapse open={open}>
        <div className="mt-1 space-y-0.5 pl-7 pr-2 pb-1.5 text-[11px] text-muted-foreground">
          {required && <p>{labels.required}</p>}
          {row.sha && gitId.test(row.sha) && <code className="block">commit {row.sha.slice(0, 12)}</code>}
          {row.tree_sha && gitId.test(row.tree_sha) && <code className="block">tree {row.tree_sha.slice(0, 12)}</code>}
          {row.report?.startsWith("regression=") && row.test && /^[a-zA-Z0-9_/.+-]+$/.test(row.test) && <code className="block">{row.test}</code>}
          {row.status === "passed" && !ok && !expectedSha && <p>{labels.passed} · {labels.uncertain}</p>}
          <RunConditions check={row} />
        </div>
      </SmoothCollapse>
    </div>
  );
}

export function EvidenceList(props: ProofProps) {
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  const { rows, passed, tree } = summarizeProof(props);
  const { partKey, requestId, expectedSha } = props;
  if (!rows.length && !partKey) return null;
  return (
    <section className="min-w-0 divide-y divide-border/50 border-t border-border/60 pt-2.5 text-[12px] [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center justify-between gap-2 pb-2">
        <div className="flex items-center gap-2">
          <span className="text-[11px] font-semibold uppercase tracking-[0.06em] text-muted-foreground">
            {labels.checks}
          </span>
          <span className="inline-flex h-5 items-center rounded-md border border-border-subtle bg-surface-subtle px-1.5 font-mono text-[11px] font-medium leading-none tabular-nums text-foreground-secondary">
            {rows.length ? `${passed}/${rows.length}` : labels.missing}
          </span>
        </div>
        <span className="font-mono text-[11px] text-muted-foreground">
          {[partKey, requestId && `#${requestId}`, expectedSha && gitId.test(expectedSha) && expectedSha.slice(0, 8)].filter(Boolean).join(" · ")}
        </span>
      </div>
      {rows.map(({ row, state, required }, i) => (
        <ProofScenarioRow
          key={i}
          row={row}
          state={state}
          required={required}
          expectedSha={expectedSha}
        />
      ))}
      <OutcomeSummary outcomes={props.outcomes} guardPassed={props.guardPassed} />
      {tree && requestId && partKey && <RunLogs key={`${requestId}/${partKey}/${tree}`} requestId={requestId} partKey={partKey} tree={tree} />}
    </section>
  );
}

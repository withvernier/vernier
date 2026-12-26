import {
  Activity,
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  FileCode2,
  GitCommitHorizontal,
  Layers,
  Lock,
  Radio,
  ShieldAlert,
  Wrench,
} from "lucide-react";
import * as React from "react";
import {
  getRunCheckpointDiff,
  isLiveStreamAccessDenied,
  type RunCheckpointDiffResponse,
  useWorkerLiveStream,
  type WorkerLiveStreamCheckpoint,
  type WorkerLiveStreamEvent,
  type WorkerLiveStreamSnapshot,
} from "@/api/desk/live-stream";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import {
  getWorkerLiveStreamLabels,
  type LiveStreamFilterTab,
  type WorkerLiveStreamLabels,
} from "./worker-live-stream-labels";

export interface WorkerLiveStreamPanelProps {
  runId?: number | null;
  dispatchId?: number | null;
  isLive?: boolean;
  locale?: Locale;
  defaultExpanded?: boolean;
  initialSnapshot?: WorkerLiveStreamSnapshot | null;
  onSelectFile?: (filePath: string) => void;
  onSelectCheckpoint?: (checkpoint: WorkerLiveStreamCheckpoint) => void;
  className?: string;
}

function shortSha(sha?: string): string {
  return sha ? sha.slice(0, 7) : "";
}

function filterLiveEvents(
  events: readonly WorkerLiveStreamEvent[],
  tab: LiveStreamFilterTab,
): WorkerLiveStreamEvent[] {
  if (tab === "all") return [...events];
  if (tab === "checkpoints") return events.filter((ev) => ev.kind === "checkpoint");
  if (tab === "writes") return events.filter((ev) => ev.kind === "write_blob" || ev.kind === "tool_call");
  return events.filter(
    (ev) => ev.kind === "turning_point" || ev.kind === "lease_state" || ev.sanitized || ev.redacted,
  );
}

function eventKindIcon(kind: WorkerLiveStreamEvent["kind"]) {
  switch (kind) {
    case "checkpoint":
      return <GitCommitHorizontal className="size-3.5 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />;
    case "write_blob":
      return <FileCode2 className="size-3.5 text-sky-600 dark:text-sky-400" aria-hidden="true" />;
    case "tool_call":
      return <Wrench className="size-3.5 text-muted-foreground" aria-hidden="true" />;
    case "lease_state":
      return <Lock className="size-3.5 text-amber-600 dark:text-amber-400" aria-hidden="true" />;
    case "turning_point":
      return <AlertTriangle className="size-3.5 text-rose-600 dark:text-rose-400" aria-hidden="true" />;
    default:
      return <Activity className="size-3.5 text-muted-foreground" aria-hidden="true" />;
  }
}

function CheckpointDiffPreview({
  checkpoint,
  diff,
  loading,
  error,
  labels,
  onSelectFile,
  onClose,
}: {
  checkpoint: WorkerLiveStreamCheckpoint;
  diff: RunCheckpointDiffResponse | null;
  loading: boolean;
  error: string;
  labels: WorkerLiveStreamLabels;
  onSelectFile?: (filePath: string) => void;
  onClose: () => void;
}) {
  const fromShort = shortSha(checkpoint.parent_tree_sha || checkpoint.base_sha) || "base";
  const toShort = shortSha(checkpoint.tree_sha);

  return (
    <div
      data-live-stream-checkpoint-diff={checkpoint.seq}
      className="mt-2 rounded-md border border-border/70 bg-muted/30 p-2 text-xs"
    >
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <span className="font-mono text-[11px] text-muted-foreground">
          #{checkpoint.seq} · {fromShort}..{toShort}
        </span>
        <Button type="button" variant="ghost" size="xs" onClick={onClose}>
          {labels.closeTreeDiff}
        </Button>
      </div>
      {loading && <p className="text-muted-foreground">{labels.loadingDiff}</p>}
      {!loading && error && <p className="text-destructive">{error}</p>}
      {!loading && !error && diff && (
        <div className="space-y-1.5">
          {diff.files.length > 0 && (
            <div className="flex flex-wrap gap-1">
              {diff.files.map((f) => (
                <button
                  key={f.path}
                  type="button"
                  onClick={() => onSelectFile?.(f.path)}
                  className="rounded border border-border/70 bg-background px-1.5 py-0.5 font-mono text-[11px] hover:bg-accent"
                >
                  {f.path} (+{f.added}/-{f.deleted})
                </button>
              ))}
            </div>
          )}
          {diff.patch ? (
            <pre className="max-h-48 overflow-auto rounded bg-background p-2 font-mono text-[11px] leading-relaxed">
              {diff.patch}
            </pre>
          ) : (
            <p className="text-muted-foreground">{labels.emptyDiff}</p>
          )}
        </div>
      )}
    </div>
  );
}

function LiveStreamEventRow({
  event,
  labels,
  onSelectFile,
}: {
  event: WorkerLiveStreamEvent;
  labels: WorkerLiveStreamLabels;
  onSelectFile?: (filePath: string) => void;
}) {
  const paths = event.paths.length > 0 ? event.paths : event.file_path ? [event.file_path] : [];
  return (
    <li
      data-live-stream-event={event.kind}
      className="flex items-start gap-2 rounded px-2 py-1 text-xs hover:bg-muted/40"
    >
      <span className="mt-0.5 shrink-0">{eventKindIcon(event.kind)}</span>
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="font-mono text-[10px] text-muted-foreground">#{event.seq}</span>
          <Badge variant="outline" className="h-4 px-1 text-[10px]">
            {labels.eventKinds[event.kind]}
          </Badge>
          {event.sanitized && (
            <Badge variant="info" className="h-4 px-1 text-[10px]">
              {event.redacted ? labels.redactedBadge : labels.sanitizedBadge}
            </Badge>
          )}
          <span className="truncate text-foreground">{event.summary}</span>
        </div>
        {paths.length > 0 && (
          <div className="flex flex-wrap gap-1">
            {paths.slice(0, 4).map((p) => (
              <button
                key={p}
                type="button"
                onClick={() => onSelectFile?.(p)}
                className="truncate rounded bg-muted/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground hover:text-foreground"
              >
                {p}
              </button>
            ))}
          </div>
        )}
      </div>
    </li>
  );
}

function WorkerLiveStreamHeader({
  snapshot,
  mode,
  topology,
  phase,
  alertsCount,
  expanded,
  labels,
  onToggle,
}: {
  snapshot: WorkerLiveStreamSnapshot | null;
  mode: WorkerLiveStreamSnapshot["mode"];
  topology: WorkerLiveStreamSnapshot["topology"];
  phase: string;
  alertsCount: number;
  expanded: boolean;
  labels: WorkerLiveStreamLabels;
  onToggle: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <button
        type="button"
        aria-expanded={expanded}
        data-worker-live-stream-toggle
        onClick={onToggle}
        className="inline-flex items-center gap-1.5 text-xs font-medium text-foreground hover:text-foreground/80"
      >
        {expanded ? <ChevronDown className="size-3.5" aria-hidden="true" /> : <ChevronRight className="size-3.5" aria-hidden="true" />}
        <Radio className="size-3.5 text-muted-foreground" aria-hidden="true" />
        <span>{labels.panelTitle}</span>
        <Badge variant={mode === "pair_live_thread" ? "info" : "neutral"} className="h-4 px-1.5 text-[10px]">
          <Layers className="mr-1 size-2.5" aria-hidden="true" />
          {labels.modeLabels[mode]}
        </Badge>
        <Badge variant="outline" className="h-4 px-1.5 text-[10px]">
          {labels.topologyLabels[topology]}
        </Badge>
        {phase && (
          <span className="font-mono text-[11px] text-muted-foreground">
            {labels.phaseLabel}: {phase}
          </span>
        )}
      </button>

      <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
        {snapshot?.lease.hold_active && (
          <Badge variant="warning" className="h-4 px-1.5 text-[10px]">
            <Lock className="mr-1 size-2.5" aria-hidden="true" />
            {labels.holdBadge}
          </Badge>
        )}
        {snapshot?.lease.taint_blocked && (
          <Badge variant="danger" className="h-4 px-1.5 text-[10px]">
            <ShieldAlert className="mr-1 size-2.5" aria-hidden="true" />
            {labels.taintBadge}
          </Badge>
        )}
        {snapshot?.lease.critical_status && (
          <Badge variant="danger" className="h-4 px-1.5 text-[10px]">
            {labels.criticalBadge}: {snapshot.lease.critical_status}
          </Badge>
        )}
        {snapshot && <span>{labels.checkpointsCount(snapshot.checkpoints.length)}</span>}
        {alertsCount > 0 && <span className="text-rose-600 dark:text-rose-400">{labels.alertsCount(alertsCount)}</span>}
        {snapshot && <span>{labels.eventsCount(snapshot.total_events)}</span>}
      </div>
    </div>
  );
}

function WorkerLiveStreamCheckpointsSection({
  checkpoints,
  selectedCheckpoint,
  diffState,
  labels,
  onOpenCheckpoint,
  onCloseDiff,
  onSelectFile,
}: {
  checkpoints: readonly WorkerLiveStreamCheckpoint[];
  selectedCheckpoint: WorkerLiveStreamCheckpoint | null;
  diffState: { loading: boolean; error: string; data: RunCheckpointDiffResponse | null };
  labels: WorkerLiveStreamLabels;
  onOpenCheckpoint: (cp: WorkerLiveStreamCheckpoint) => void;
  onCloseDiff: () => void;
  onSelectFile?: (filePath: string) => void;
}) {
  if (checkpoints.length === 0) return null;
  return (
    <div className="space-y-1">
      <div className="text-[11px] font-medium text-muted-foreground">{labels.checkpointsHeading}</div>
      <div className="flex flex-wrap gap-1.5">
        {checkpoints.map((cp) => {
          const active = selectedCheckpoint?.seq === cp.seq;
          return (
            <button
              key={`${cp.id}-${cp.seq}`}
              type="button"
              data-live-stream-checkpoint={cp.seq}
              onClick={() => onOpenCheckpoint(cp)}
              className={cn(
                "inline-flex items-center gap-1 rounded border px-2 py-0.5 font-mono text-[11px] transition-colors",
                active
                  ? "border-primary bg-primary/10 text-foreground"
                  : "border-border/70 bg-background text-muted-foreground hover:text-foreground",
              )}
            >
              <GitCommitHorizontal className="size-3" aria-hidden="true" />
              <span>
                #{cp.seq} {shortSha(cp.parent_tree_sha || cp.base_sha)}..{shortSha(cp.tree_sha)}
              </span>
              <span className="text-[10px] opacity-80">({cp.trigger_kind})</span>
              {cp.a0_invalidated && (
                <Badge variant="danger" className="h-3.5 px-1 text-[9px]">
                  {labels.a0InvalidatedBadge}
                </Badge>
              )}
            </button>
          );
        })}
      </div>
      {selectedCheckpoint && (
        <CheckpointDiffPreview
          checkpoint={selectedCheckpoint}
          diff={diffState.data}
          loading={diffState.loading}
          error={diffState.error}
          labels={labels}
          onSelectFile={onSelectFile}
          onClose={onCloseDiff}
        />
      )}
    </div>
  );
}

function WorkerLiveStreamEventsSection({
  events,
  activeTab,
  onSelectTab,
  labels,
  onSelectFile,
}: {
  events: readonly WorkerLiveStreamEvent[];
  activeTab: LiveStreamFilterTab;
  onSelectTab: (tab: LiveStreamFilterTab) => void;
  labels: WorkerLiveStreamLabels;
  onSelectFile?: (filePath: string) => void;
}) {
  return (
    <>
      <div className="flex flex-wrap gap-1" role="tablist" aria-label={labels.panelTitle}>
        {(["all", "checkpoints", "writes", "alerts"] as const).map((tab) => (
          <button
            key={tab}
            type="button"
            role="tab"
            aria-selected={activeTab === tab}
            data-live-stream-filter={tab}
            onClick={() => onSelectTab(tab)}
            className={cn(
              "rounded px-2 py-0.5 text-[11px] transition-colors",
              activeTab === tab
                ? "bg-foreground text-background"
                : "bg-background text-muted-foreground hover:text-foreground",
            )}
          >
            {labels.filters[tab]}
          </button>
        ))}
      </div>
      {events.length === 0 ? (
        <p className="py-1 text-xs text-muted-foreground">{labels.emptyEvents}</p>
      ) : (
        <ul className="max-h-56 space-y-0.5 overflow-auto rounded-md border border-border/60 bg-background p-1">
          {events.map((ev) => (
            <LiveStreamEventRow key={ev.id} event={ev} labels={labels} onSelectFile={onSelectFile} />
          ))}
        </ul>
      )}
    </>
  );
}

export const WorkerLiveStreamPanel = React.memo(function WorkerLiveStreamPanel({
  runId,
  dispatchId,
  isLive = true,
  locale: localeProp,
  defaultExpanded = false,
  initialSnapshot,
  onSelectFile,
  onSelectCheckpoint,
  className,
}: WorkerLiveStreamPanelProps) {
  const [ctxLocale] = useLocale();
  const labels = getWorkerLiveStreamLabels(localeProp ?? ctxLocale);
  const [expanded, setExpanded] = React.useState(defaultExpanded);
  const [activeTab, setActiveTab] = React.useState<LiveStreamFilterTab>("all");
  const [selectedCheckpoint, setSelectedCheckpoint] = React.useState<WorkerLiveStreamCheckpoint | null>(null);
  const [diffState, setDiffState] = React.useState<{
    loading: boolean;
    error: string;
    data: RunCheckpointDiffResponse | null;
  }>({ loading: false, error: "", data: null });

  const { snapshot, error } = useWorkerLiveStream({ runId, dispatchId, enabled: isLive, initialSnapshot });

  const handleOpenCheckpoint = React.useCallback(
    async (cp: WorkerLiveStreamCheckpoint) => {
      setSelectedCheckpoint(cp);
      onSelectCheckpoint?.(cp);
      if (cp.changed_files.length > 0) onSelectFile?.(cp.changed_files[0]);
      const targetRunId = snapshot?.run_id || runId || 0;
      if (!isLive || targetRunId <= 0) {
        setDiffState({ loading: false, error: "", data: null });
        return;
      }
      setDiffState({ loading: true, error: "", data: null });
      try {
        const res = await getRunCheckpointDiff(targetRunId, {
          fromTree: cp.parent_tree_sha || cp.base_sha,
          toTree: cp.tree_sha,
          toSeq: cp.seq,
        });
        setDiffState({ loading: false, error: "", data: res });
      } catch {
        setDiffState({ loading: false, error: labels.diffLoadError, data: null });
      }
    },
    [isLive, labels.diffLoadError, onSelectCheckpoint, onSelectFile, runId, snapshot?.run_id],
  );

  if (!snapshot && !error) return null;

  const mode = snapshot?.mode ?? "plan_waves";
  const topology = snapshot?.topology ?? "local";
  const phase = snapshot?.episode.current_phase || snapshot?.lease.phase || snapshot?.status || "";
  const alertsCount =
    snapshot?.events.filter((ev) => ev.kind === "turning_point" || ev.sanitized || ev.redacted).length ?? 0;
  const visibleEvents = snapshot ? filterLiveEvents(snapshot.events, activeTab) : [];

  return (
    <section
      aria-label={labels.panelTitle}
      data-worker-live-stream
      data-workspace-mode={mode}
      data-live-stream-topology={topology}
      className={cn("border-b border-border/60 bg-muted/20 px-3 py-1.5", className)}
    >
      <WorkerLiveStreamHeader
        snapshot={snapshot}
        mode={mode}
        topology={topology}
        phase={phase}
        alertsCount={alertsCount}
        expanded={expanded}
        labels={labels}
        onToggle={() => setExpanded((prev) => !prev)}
      />
      {expanded && (
        <div data-worker-live-stream-body className="mt-2 space-y-2">
          {error && (
            <p className="text-xs text-destructive">
              {isLiveStreamAccessDenied(error) ? labels.accessDenied : labels.loadError}
            </p>
          )}
          {snapshot && (
            <>
              <WorkerLiveStreamCheckpointsSection
                checkpoints={snapshot.checkpoints}
                selectedCheckpoint={selectedCheckpoint}
                diffState={diffState}
                labels={labels}
                onOpenCheckpoint={(cp) => void handleOpenCheckpoint(cp)}
                onCloseDiff={() => setSelectedCheckpoint(null)}
                onSelectFile={onSelectFile}
              />
              <WorkerLiveStreamEventsSection
                events={visibleEvents}
                activeTab={activeTab}
                onSelectTab={setActiveTab}
                labels={labels}
                onSelectFile={onSelectFile}
              />
            </>
          )}
        </div>
      )}
    </section>
  );
});

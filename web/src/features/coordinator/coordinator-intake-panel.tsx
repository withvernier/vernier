import * as React from "react";
import {
  AlertTriangle,
  ChevronDown,
  ExternalLink,
  Inbox,
  Lock,
  Plus,
  Send,
  Shield,
  ShieldCheck,
  X,
} from "lucide-react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { type Locale, t, useLocale, useT } from "@/lib/i18n";
import type {
  CoordinatorIntakeEnqueueRequest,
  CoordinatorIntakeJobView,
  DiceStatusVariant,
  IntakeBrief,
} from "./types";

export interface CoordinatorIntakePanelProps {
  jobs: CoordinatorIntakeJobView[];
  enabled: boolean;
  busyAction: string | null;
  initialFormOpen?: boolean;
  onEnqueue: (req: CoordinatorIntakeEnqueueRequest) => Promise<unknown> | void;
  onOpenTask?: (taskKey: string) => void;
}

const JOB_STATUS_META: Record<string, { label: string; variant: DiceStatusVariant }> = {
  queued: { get label() { return t("coordinator.intakeStatusQueued"); }, variant: "info" },
  running: { get label() { return t("coordinator.intakeStatusRunning"); }, variant: "info" },
  completed: { get label() { return t("coordinator.intakeStatusCompleted"); }, variant: "success" },
  failed: { get label() { return t("coordinator.intakeStatusFailed"); }, variant: "danger" },
  rejected: { get label() { return t("coordinator.intakeStatusRejected"); }, variant: "warning" },
};

const INTEGRITY_VARIANT: Record<string, DiceStatusVariant> = {
  untrusted: "warning",
  sanitized: "info",
  verified: "success",
};

const IFC_BADGE_LABELS: Partial<Record<Locale, {
  untrusted: string; sanitized: string; verified: string; private: string; public: string;
}>> = {
  ru: { untrusted: "Внешний источник", sanitized: "Очищено", verified: "Проверено", private: "Только для команды", public: "Видно агентам" },
  en: { untrusted: "External input", sanitized: "Sanitized", verified: "Verified", private: "Team only", public: "Visible to agents" },
};

function IfcBadges({ integrity, confidentiality }: { integrity: string; confidentiality: string }) {
  const [locale] = useLocale();
  const labels = IFC_BADGE_LABELS[locale] ?? IFC_BADGE_LABELS.en!;
  const intKey = (integrity || "untrusted").toLowerCase();
  const confKey = (confidentiality || "public").toLowerCase();
  const intVariant = INTEGRITY_VARIANT[intKey] ?? "neutral";
  const intLabel = intKey === "untrusted"
    ? labels.untrusted
    : intKey === "sanitized"
      ? labels.sanitized
      : intKey === "verified"
        ? labels.verified
        : intKey;
  const isPrivate = confKey === "private";
  const confLabel = isPrivate ? labels.private : confKey === "public" ? labels.public : confKey;

  return (
    <div className="inline-flex flex-wrap items-center gap-1" data-intake-ifc="true">
      <Badge variant={intVariant} title={`integrity:${intKey}`} className="text-[10px]">
        {intKey === "verified" ? <ShieldCheck className="size-2.5" /> : <Shield className="size-2.5" />}
        {intLabel}
      </Badge>
      <Badge variant={isPrivate ? "warning" : "outline"} title={confKey} className="text-[10px]">
        {isPrivate && <Lock className="size-2.5" />}
        {confLabel}
      </Badge>
    </div>
  );
}

function IntakeBriefDetails({
  brief,
  onOpenTask,
}: {
  brief: IntakeBrief;
  onOpenTask?: (taskKey: string) => void;
}) {
  const claims = Array.isArray(brief.claims) ? brief.claims : [];
  const entities = Array.isArray(brief.entities) ? brief.entities : [];
  const risks = Array.isArray(brief.risk_signals) ? brief.risk_signals : [];

  return (
    <div
      data-intake-brief="true"
      className="space-y-2.5 rounded-xl border border-border-subtle bg-surface-subtle/35 p-3 text-[12px]"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant="info">{brief.intent || "intake"}</Badge>
          <IfcBadges integrity={brief.integrity} confidentiality={brief.confidentiality} />
        </div>
        {brief.suggested_task_key && (
          onOpenTask ? (
            <button
              type="button"
              onClick={() => onOpenTask(brief.suggested_task_key!)}
              className="inline-flex items-center gap-1 font-mono text-[11px] font-semibold text-foreground hover:underline cursor-pointer"
            >
              {brief.suggested_task_key}
              <ExternalLink className="size-2.5 text-muted-foreground" />
            </button>
          ) : (
            <span className="font-mono text-[11px] font-semibold text-foreground">
              {brief.suggested_task_key}
            </span>
          )
        )}
      </div>

      <p className="leading-relaxed text-foreground">{brief.summary}</p>

      {claims.length > 0 && (
        <div className="space-y-1">
          <div className="text-[10.5px] font-medium uppercase tracking-wider text-muted-foreground">
            {t("coordinator.intakeExtractedFacts")}
          </div>
          <ul className="space-y-1 text-[11.5px] text-foreground-secondary">
            {claims.map((claim, idx) => (
              <li key={idx} className="flex items-start gap-1.5">
                <span className="mt-1.5 size-1 shrink-0 rounded-full bg-muted-foreground/70" />
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                  {claim.statement}
                  {claim.polarity && (
                    <Badge variant="outline" mono className="ml-1.5 text-[9.5px]">
                      {claim.polarity}
                    </Badge>
                  )}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {entities.length > 0 && (
        <div className="flex flex-wrap items-center gap-1">
          {entities.map((entity) => (
            <Badge key={entity} variant="outline" mono className="text-[10px]">
              {entity}
            </Badge>
          ))}
        </div>
      )}

      {risks.length > 0 && (
        <div className="rounded-lg border border-warning-border/80 bg-warning-bg/35 px-2.5 py-1.5 text-[11px] text-warning-fg space-y-0.5">
          <div className="flex items-center gap-1 font-semibold">
            <AlertTriangle className="size-3" />
            {t("coordinator.intakeRiskSignals")}
          </div>
          <ul className="list-disc pl-4">
            {risks.map((r, idx) => (
              <li key={idx}>{r}</li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

function IntakeFormMetaFields({
  sourceKind, sourceRef, confidentiality, disabled,
  onChangeKind, onChangeRef, onChangeConf,
}: {
  sourceKind: string; sourceRef: string; confidentiality: string; disabled: boolean;
  onChangeKind: (v: string) => void; onChangeRef: (v: string) => void; onChangeConf: (v: string) => void;
}) {
  const selectCls =
    "h-7.5 w-full appearance-none rounded-lg border border-border-subtle bg-surface pl-2.5 pr-6 font-mono text-[11.5px] text-foreground outline-none hover:border-border focus:border-border-strong cursor-pointer";
  return (
    <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
      <label className="space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">{t("stream.filterSourceHeading")}</span>
        <span className="relative flex items-center">
          <select aria-label={t("coordinator.intakeSourceKindAria")} value={sourceKind} onChange={(e) => onChangeKind(e.target.value)} disabled={disabled} className={selectCls}>
            <option value="eml">{t("coordinator.intakeSourceEml")}</option>
            <option value="text">{t("coordinator.intakeSourceText")}</option>
            <option value="chat">{t("coordinator.intakeSourceChat")}</option>
            <option value="webhook">webhook</option>
          </select>
          <ChevronDown className="pointer-events-none absolute right-2 size-3 text-muted-foreground" />
        </span>
      </label>
      <label className="space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">{t("coordinator.intakeSourceRefLabel")}</span>
        <Input value={sourceRef} onChange={(e) => onChangeRef(e.target.value)} disabled={disabled} data-intake-source-ref="true" placeholder="mail-2026-12-16" className="h-7.5 font-mono text-[11.5px]" />
      </label>
      <label className="space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">{t("coordinator.intakeConfLabel")}</span>
        <span className="relative flex items-center">
          <select aria-label={t("coordinator.intakeConfAria")} value={confidentiality} onChange={(e) => onChangeConf(e.target.value)} disabled={disabled} className={selectCls}>
            <option value="private">{t("coordinator.intakeConfPrivate")}</option>
            <option value="public">{t("coordinator.intakeConfPublic")}</option>
          </select>
          <ChevronDown className="pointer-events-none absolute right-2 size-3 text-muted-foreground" />
        </span>
      </label>
    </div>
  );
}

function IntakeEnqueueForm({
  enabled, busyAction, onEnqueue, onCancel,
}: {
  enabled: boolean; busyAction: string | null;
  onEnqueue: (req: CoordinatorIntakeEnqueueRequest) => Promise<unknown> | void;
  onCancel?: () => void;
}) {
  const [sourceKind, setSourceKind] = React.useState("eml");
  const [sourceRef, setSourceRef] = React.useState("");
  const [header, setHeader] = React.useState("");
  const [body, setBody] = React.useState("");
  const [confidentiality, setConfidentiality] = React.useState("private");
  const [sync, setSync] = React.useState(true);
  const isBusy = Boolean(busyAction);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!enabled || isBusy || !body.trim()) return;
    const res = await onEnqueue({
      source_kind: sourceKind, source_ref: sourceRef.trim() || `manual:${Date.now()}`,
      header: header.trim() || undefined, body: body.trim(), confidentiality, sync,
    });
    if (res !== null) { setSourceRef(""); setHeader(""); setBody(""); onCancel?.(); }
  };

  return (
    <Card className="rounded-xl p-3.5 bg-surface coss-panel">
      <form onSubmit={(e) => void handleSubmit(e)} data-intake-enqueue-form="true" className="space-y-2.5">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="text-[12px] font-semibold text-foreground">{t("coordinator.intakeFormTitle")}</span>
            <Badge variant="outline" mono className="text-[10px]">{t("coordinator.intakeContourBadge")}</Badge>
          </div>
          {onCancel && (
            <Button type="button" variant="ghost" size="icon-sm" aria-label={t("coordinator.intakeHideFormAria")} onClick={onCancel} className="size-6">
              <X className="size-3.5" />
            </Button>
          )}
        </div>
        <IntakeFormMetaFields
          sourceKind={sourceKind} sourceRef={sourceRef} confidentiality={confidentiality}
          disabled={!enabled || isBusy} onChangeKind={setSourceKind} onChangeRef={setSourceRef} onChangeConf={setConfidentiality}
        />
        <Input value={header} onChange={(e) => setHeader(e.target.value)} disabled={!enabled || isBusy} placeholder={t("coordinator.intakeHeaderPlaceholder")} className="h-7.5 text-[12px]" />
        <textarea
          value={body} onChange={(e) => setBody(e.target.value)} disabled={!enabled || isBusy} rows={3}
          data-intake-body-input="true" placeholder={t("coordinator.intakeBodyPlaceholder")}
          className="w-full rounded-lg border border-border-subtle bg-canvas/70 px-2.5 py-2 text-[12px] text-foreground placeholder:text-muted-foreground/70 outline-none focus:border-border-strong resize-y"
        />
        <div className="flex flex-wrap items-center justify-between gap-2">
          <label className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground cursor-pointer">
            <input type="checkbox" checked={sync} onChange={(e) => setSync(e.target.checked)} className="rounded border-border" />
            {t("coordinator.intakeWaitSync")}
          </label>
          <Button type="submit" variant="primary" size="xs" data-intake-submit="true" disabled={!enabled || isBusy || !body.trim()}>
            <Send className="size-3" />
            {busyAction === "intake-enqueue" ? t("coordinator.intakeSending") : t("coordinator.intakeSubmitBtn")}
          </Button>
        </div>
      </form>
    </Card>
  );
}

function IntakeJobsList({
  jobs,
  selectedJobId,
  onSelectJob,
}: {
  jobs: CoordinatorIntakeJobView[];
  selectedJobId: number | null;
  onSelectJob: (id: number) => void;
}) {
  if (jobs.length === 0) {
    return (
      <EmptyState
        size="sm"
        icon={<Inbox className="size-5" />}
        description={t("coordinator.intakeEmpty")}
        className="py-8"
      />
    );
  }
  return (
    <div className="space-y-2">
      {jobs.map((job) => {
        const statusMeta = JOB_STATUS_META[(job.status || "").toLowerCase()] ?? {
          label: job.status,
          variant: "neutral" as const,
        };
        const isSelected = job.id === selectedJobId;
        return (
          <Card
            key={job.id}
            data-intake-job={job.id}
            onClick={() => onSelectJob(job.id)}
            className={cn(
              "cursor-pointer p-2.5 text-[12px] space-y-1.5",
              isSelected ? "border-border-strong bg-surface-subtle/55" : "hover:border-border-strong/70",
            )}
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <div className="flex items-center gap-1.5 min-w-0">
                <Status variant={statusMeta.variant}>{statusMeta.label}</Status>
                <Badge variant="outline" mono className="text-[10px]">{job.source_kind}</Badge>
                <span className="font-mono text-[10.5px] text-muted-foreground">#{job.id}</span>
              </div>
              <span className="font-mono text-[10px] text-muted-foreground">{t("coordinator.intakeChunks", { count: job.chunk_count })}</span>
            </div>
            <div className="truncate font-mono text-[11px] text-foreground-secondary">{job.source_ref}</div>
            <IfcBadges integrity={job.integrity} confidentiality={job.confidentiality} />
          </Card>
        );
      })}
    </div>
  );
}

export function buildCoordinatorHandoff(
  body: string,
  sourceRef: string,
): CoordinatorIntakeEnqueueRequest | null {
  const text = body.trim();
  if (!text) return null;
  return {
    source_kind: "derived",
    source_ref: sourceRef,
    body: text,
    confidentiality: "public",
    sync: false,
  };
}

function IntakeHandoff({
  summary,
  busy,
  onEnqueue,
}: {
  summary: string;
  busy: boolean;
  onEnqueue: CoordinatorIntakePanelProps["onEnqueue"];
}) {
  const tr = useT();
  const [draft, setDraft] = React.useState<{ text: string; ref: string } | null>(null);
  const [result, setResult] = React.useState<"pending" | "sent" | "error" | null>(null);
  const sending = React.useRef(false);
  const inputId = React.useId();

  const send = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!draft || busy || sending.current) return;
    const request = buildCoordinatorHandoff(draft.text, draft.ref);
    if (!request) return;
    sending.current = true;
    setResult("pending");
    try {
      const accepted = await onEnqueue(request);
      setResult(accepted ? "sent" : "error");
      if (accepted) setDraft(null);
    } catch {
      setResult("error");
    } finally {
      sending.current = false;
    }
  };

  if (result === "sent") {
    return <p role="status" className="text-[12px] text-muted-foreground">
      {tr("coordinator.roleChief")} · {tr("coordinator.intakeStatusQueued")}
    </p>;
  }
  if (!draft) {
    return <Button
      type="button"
      size="xs"
      variant="secondary"
      disabled={busy}
      onClick={() => setDraft({ text: summary, ref: `chief-summary:${crypto.randomUUID()}` })}
    >
      <Send className="size-3" />
      {tr("coordinator.roleChief")}
    </Button>;
  }

  const pending = busy || result === "pending";
  return <form className="space-y-2" onSubmit={(event) => void send(event)}>
    <label htmlFor={inputId} className="block text-[12px] font-medium">
      {tr("coordinator.roleChief")}
    </label>
    <p id={`${inputId}-access`} className="text-[11.5px] text-muted-foreground">
      {tr("coordinator.intakeConfPublic")}
    </p>
    <textarea
      id={inputId}
      aria-describedby={`${inputId}-access`}
      value={draft.text}
      disabled={pending}
      onChange={(event) => setDraft({ ...draft, text: event.target.value })}
      rows={4}
      className="w-full resize-y rounded-lg border border-border-subtle bg-canvas/70 px-2.5 py-2 text-[12px]"
    />
    {result === "error" && <p role="alert" className="text-[11.5px] text-danger-fg">
      {tr("coordinator.intakeStatusFailed")}
    </p>}
    <div className="flex justify-end gap-2">
      <Button type="button" size="xs" variant="ghost" disabled={pending} onClick={() => {
        setDraft(null);
        setResult(null);
      }}>
        {tr("common.cancel")}
      </Button>
      <Button type="submit" size="xs" variant="primary" disabled={pending || !draft.text.trim()}>
        {pending ? tr("coordinator.intakeSending") : tr("common.send")}
      </Button>
    </div>
  </form>;
}

function IntakeSelectedJobCard({
  selectedJob,
  busy,
  onEnqueue,
  onOpenTask,
}: {
  selectedJob: CoordinatorIntakeJobView | null;
  busy: boolean;
  onEnqueue: CoordinatorIntakePanelProps["onEnqueue"];
  onOpenTask?: (taskKey: string) => void;
}) {
  if (!selectedJob) {
    return (
      <EmptyState size="sm" className="py-10">
        {t("coordinator.intakeSelectPrompt")}
      </EmptyState>
    );
  }
  const summary = selectedJob.status === "completed" && selectedJob.confidentiality === "private"
    ? selectedJob.intake_brief?.summary.trim()
    : undefined;
  return (
    <Card className="p-3.5 space-y-3 bg-surface/92">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="font-mono text-[12px] font-semibold text-foreground">Intake #{selectedJob.id}</span>
          <Badge variant="outline" mono>{selectedJob.source_kind}</Badge>
          <span className="font-mono text-[11px] text-muted-foreground">{selectedJob.source_ref}</span>
        </div>
        <IfcBadges integrity={selectedJob.integrity} confidentiality={selectedJob.confidentiality} />
      </div>
      {selectedJob.validation_error && (
        <div role="alert" className="rounded-lg border border-danger-border/80 bg-danger-bg/50 px-2.5 py-2 text-[11.5px] text-danger-fg">
          {t("coordinator.intakeValidationError", { error: selectedJob.validation_error })}
        </div>
      )}
      {selectedJob.intake_brief ? (
        <IntakeBriefDetails brief={selectedJob.intake_brief} onOpenTask={onOpenTask} />
      ) : (
        <EmptyState size="sm" className="bg-surface-subtle/30 py-6">
          {t("coordinator.intakePendingBrief", { status: selectedJob.status })}
        </EmptyState>
      )}
      {summary && <IntakeHandoff key={selectedJob.id} summary={summary} busy={busy} onEnqueue={onEnqueue} />}
    </Card>
  );
}

export function CoordinatorIntakePanel({
  jobs,
  enabled,
  busyAction,
  initialFormOpen = false,
  onEnqueue,
  onOpenTask,
}: CoordinatorIntakePanelProps) {
  const tr = useT();
  const [selectedJobId, setSelectedJobId] = React.useState<number | null>(() => jobs[0]?.id ?? null);
  const [formOpen, setFormOpen] = React.useState(initialFormOpen);
  React.useEffect(() => {
    if (selectedJobId && jobs.some((j) => j.id === selectedJobId)) return;
    setSelectedJobId(jobs[0]?.id ?? null);
  }, [jobs, selectedJobId]);

  const selectedJob = jobs.find((j) => j.id === selectedJobId) ?? null;

  if (!enabled) {
    return (
      <EmptyState size="lg">
        {tr("coordinator.intakeLiveOnly")}
      </EmptyState>
    );
  }

  return (
    <div data-coordinator-intake-panel="true" className="space-y-3 pb-6">
      <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
        <div className="flex items-center gap-2 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          <span>{tr("coordinator.intakeHeading")}</span>
          <span className="font-mono">{jobs.length}</span>
        </div>
        <Button
          type="button"
          variant={formOpen ? "secondary" : "primary"}
          size="xs"
          data-intake-form-toggle="true"
          aria-expanded={formOpen}
          onClick={() => setFormOpen((v) => !v)}
        >
          <Plus className="size-3" />
          {tr("coordinator.intakeAddBtn")}
        </Button>
      </div>

      <SmoothCollapse open={formOpen}>
        {formOpen && (
          <IntakeEnqueueForm
            enabled={enabled}
            busyAction={busyAction}
            onEnqueue={onEnqueue}
            onCancel={() => setFormOpen(false)}
          />
        )}
      </SmoothCollapse>

      <div className="flex flex-col gap-3 lg:grid lg:grid-cols-[minmax(280px,350px)_1fr]">
        <IntakeJobsList jobs={jobs} selectedJobId={selectedJobId} onSelectJob={setSelectedJobId} />
        <div className="min-w-0">
          <IntakeSelectedJobCard
            selectedJob={selectedJob}
            busy={Boolean(busyAction)}
            onEnqueue={onEnqueue}
            onOpenTask={onOpenTask}
          />
        </div>
      </div>
    </div>
  );
}

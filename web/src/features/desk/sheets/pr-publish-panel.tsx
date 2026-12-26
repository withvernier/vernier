import * as React from "react";
import { QueryClientContext } from "@tanstack/react-query";
import {
  AlertTriangle, Check, ChevronDown, ChevronRight, Copy, ExternalLink,
  Eye, GitBranch, GitMerge, GitPullRequest, MessageSquare, Pencil, RefreshCw, Send, ShieldAlert, X,
} from "lucide-react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { type Locale, t, useLocale, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import {
  applyPublishResult, applyRemoteCreateResult, applySyncResult, buildPRPreviewQuery,
  buildPRPublishPayload, copyPRDescription, createPRRemote, describePRSyncOutcome,
  extractPRNumberFromUrl, fetchPRPreview, fetchPRRemoteStatus, formatCIStatus,
  formatPRError, formatProviderLabel, importPRRemoteComments, isSafeExternalPRUrl,
  openExternalPRUrl, publishPRDelivery, syncPRDelivery,
  type PRDeliveryStatus, type PRDeliveryTask, type PRImportedComment,
  type PRPreviewResponse, type PRPreviewResult, type PRPublishMode, type PRRemoteStatusResponse,
} from "./pr-publish-api";

export * from "./pr-publish-api";

function DeliveryStatusBadge({ status }: { status?: PRDeliveryStatus | null }) {
  const tr = useT();
  if (!status) return null;
  const variant = status === "merged" ? "success" : status === "published" ? "info" : "neutral";
  const label =
    status === "merged"
      ? tr("pr.statusMerged")
      : status === "published"
        ? tr("pr.statusPublished")
        : tr("pr.statusDraft");
  return <Badge variant={variant} mono data-pr-status={status}>{label}</Badge>;
}

function PRIncludedTasksList({ tasks }: { tasks: PRDeliveryTask[] }) {
  const tr = useT();
  if (tasks.length === 0) return null;
  return (
    <div data-pr-tasks="true" className="space-y-1">
      <div className="text-[10.5px] font-medium text-foreground-secondary">{tr("pr.tasksHeading", { count: tasks.length })}</div>
      <div className="flex flex-wrap items-center gap-1.5">
        {tasks.map((taskItem) => (
          <span
            key={taskItem.task_key} data-pr-task-key={taskItem.task_key}
            className="inline-flex max-w-full items-center gap-1.5 rounded-md border border-border-subtle/80 bg-surface px-1.5 py-0.5 text-[10.5px]"
          >
            <span className="shrink-0 font-mono font-semibold text-foreground">{taskItem.task_key}</span>
            {taskItem.title && <span className="truncate text-muted-foreground">{taskItem.title}</span>}
          </span>
        ))}
      </div>
    </div>
  );
}

function PRMetadataSummary({ preview }: { preview: PRPreviewResponse }) {
  const tr = useT();
  const tasks = preview.tasks?.length ? preview.tasks : (preview.delivery?.tasks ?? []);
  const files = preview.files ?? [], checks = preview.checks ?? [], commits = preview.commits ?? [];
  if (tasks.length === 0 && files.length === 0 && checks.length === 0 && commits.length === 0) return null;
  return (
    <div className="space-y-2 rounded-lg border border-border-subtle/70 bg-surface/70 px-2.5 py-2 text-[11px]">
      <PRIncludedTasksList tasks={tasks} />
      {checks.length > 0 && (
        <div data-pr-checks="true" className="flex flex-wrap items-center gap-1">
          {checks.map((chk) => (
            <Badge key={chk.name} variant={chk.passed ? "success" : "danger"} mono>
              {chk.passed ? <Check className="size-2.5" /> : <X className="size-2.5" />}{chk.name}
            </Badge>
          ))}
        </div>
      )}
      {files.length > 0 && (
        <div data-pr-files="true" className="flex flex-wrap items-center gap-1 text-muted-foreground">
          <span className="font-medium text-foreground-secondary">{tr("pr.filesHeading", { count: files.length })}</span>
          {files.slice(0, 6).map((file) => <span key={file} className="rounded bg-surface-subtle px-1.5 py-0.5 font-mono text-[10px]">{file}</span>)}
          {files.length > 6 && <span className="font-mono text-[10px]">+{files.length - 6}</span>}
        </div>
      )}
      {commits.length > 0 && (
        <div data-pr-commits="true" className="font-mono text-[10.5px] text-muted-foreground">
          {tr("pr.commitsHeading", { count: commits.length })} {commits.slice(0, 3).map((c) => `${c.sha.slice(0, 7)} ${c.subject}`).join(" | ")}
        </div>
      )}
    </div>
  );
}

function PRRemoteStatusBar({ remote }: { remote: PRRemoteStatusResponse | null }) {
  const tr = useT();
  if (!remote || !remote.token_configured) return null;
  const ci = formatCIStatus(remote.ci_status);
  const safeWebUrl = isSafeExternalPRUrl(remote.web_url) ? remote.web_url : "";
  const showApprovals = remote.number > 0 || remote.approvals > 0 || Boolean(safeWebUrl) || (remote.state && remote.state !== "unknown");
  if (!ci && !showApprovals && !safeWebUrl) return null;
  return (
    <div data-pr-remote-status="true" className="flex flex-wrap items-center justify-between gap-1.5 rounded-lg border border-border-subtle/70 bg-surface/70 px-2.5 py-1.5 text-[11px]">
      <span className="flex flex-wrap items-center gap-1.5">
        {ci && <Badge variant={ci.variant} mono data-pr-ci-status={ci.code}>{ci.label}</Badge>}
        {showApprovals && <Badge variant="outline" mono data-pr-approvals={remote.approvals}>{tr("pr.approvals", { count: remote.approvals })}</Badge>}
        {remote.number > 0 && <span className="font-mono text-[10.5px] text-muted-foreground">#{remote.number}</span>}
      </span>
      {safeWebUrl && (
        <a href={safeWebUrl} target="_blank" rel="noopener noreferrer" data-pr-remote-url="true" className="inline-flex items-center gap-1 font-medium text-info-fg hover:underline">
          {remote.number > 0 ? `PR #${remote.number}` : tr("pr.openPr")}<ExternalLink className="size-3" />
        </a>
      )}
    </div>
  );
}

const EXTERNAL_INPUT_LABEL: Partial<Record<Locale, string>> = {
  ru: "Внешний источник",
  en: "External input",
};

function PRImportedCommentsList({ comments, copiedCommentId, onCopyRemark }: {
  comments: PRImportedComment[]; copiedCommentId: string | null; onCopyRemark: (id: string, remark: string) => void;
}) {
  const tr = useT();
  const [locale] = useLocale();
  const externalInputLabel = EXTERNAL_INPUT_LABEL[locale] ?? EXTERNAL_INPUT_LABEL.en;
  if (comments.length === 0) return null;
  return (
    <div data-pr-imported-comments="true" className="space-y-1.5 rounded-lg border border-border-subtle/70 bg-surface/70 p-2 text-[11px]">
      <div className="text-[10.5px] font-medium text-foreground-secondary">{tr("pr.commentsHeading", { count: comments.length })}</div>
      {comments.map((c, idx) => {
        const key = c.comment_id || `${c.author}-${idx}`;
        const loc = c.file_path ? (c.line && c.line > 0 ? `${c.file_path}:${c.line}` : c.file_path) : "";
        const isCopied = copiedCommentId === key;
        return (
          <div key={key} data-pr-comment-id={key} data-pr-comment-tainted={c.tainted ? "true" : "false"} className={cn("space-y-1 rounded-md border px-2 py-1.5", c.tainted ? "border-warning-border/80 bg-warning-bg/30" : "border-border-subtle/60 bg-surface")}>
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <span className="flex flex-wrap items-center gap-1.5 font-mono text-[10.5px] text-foreground-secondary">
                <span data-pr-comment-author="true" className="font-medium text-foreground">@{c.author}</span>
                {loc && <span data-pr-comment-location="true" className="rounded bg-surface-subtle px-1 py-0.5 text-[10px] text-muted-foreground">{loc}</span>}
                {c.tainted && (
                  <Badge variant="warning" data-pr-ifc-tainted="true" title="IFC tainted">
                    <ShieldAlert className="size-2.5" />
                    {externalInputLabel}
                  </Badge>
                )}
              </span>
              {c.return_remark && (
                <Button variant="ghost" size="xs" data-pr-copy-remark={key} onClick={() => onCopyRemark(key, c.return_remark)}>
                  {isCopied ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
                  {isCopied ? tr("pr.copied") : tr("pr.copyForReturn")}
                </Button>
              )}
            </div>
            <p data-pr-comment-body="true" className="whitespace-pre-wrap break-words text-[11px] leading-snug text-foreground">{c.body}</p>
          </div>
        );
      })}
    </div>
  );
}

export interface PRPublishPanelProps {
  mode?: PRPublishMode;
  task?: string;
  source: string;
  target: string;
  rev?: number;
  disabled?: boolean;
  hideHeader?: boolean;
  defaultExpanded?: boolean;
  defaultShowPreview?: boolean;
  initialPreview?: PRPreviewResponse | null;
  initialUnavailable?: boolean;
  initialError?: string | null;
  initialRemoteStatus?: PRRemoteStatusResponse | null;
  initialImportedComments?: PRImportedComment[] | null;
  initialSyncCheckedUnmerged?: boolean;
  onPreviewChange?: (preview: PRPreviewResponse | null) => void;
  onSwitchToBaseBranch?: () => void;
  switchingToBaseBranch?: boolean;
  className?: string;
}

function usePRRemoteReview(params: {
  task?: string; source: string; target: string; preview: PRPreviewResponse | null; title: string; description: string;
  initialRemoteStatus?: PRRemoteStatusResponse | null; initialImportedComments?: PRImportedComment[] | null;
  updatePreview: (updater: (prev: PRPreviewResponse | null) => PRPreviewResponse | null) => void;
  setError: React.Dispatch<React.SetStateAction<string | null>>; setSyncNotice: React.Dispatch<React.SetStateAction<string | null>>;
}) {
  const { task, source, target, preview, title, description, initialRemoteStatus, initialImportedComments, updatePreview, setError, setSyncNotice } = params;
  const queryClient = React.useContext(QueryClientContext);
  const [remoteStatus, setRemoteStatus] = React.useState<PRRemoteStatusResponse | null>(initialRemoteStatus ?? null);
  const [creatingRemote, setCreatingRemote] = React.useState(false);
  const [importingComments, setImportingComments] = React.useState(false);
  const [importedComments, setImportedComments] = React.useState<PRImportedComment[] | null>(initialImportedComments ?? null);
  const [copiedCommentId, setCopiedCommentId] = React.useState<string | null>(null);
  const detectedPRNumber = extractPRNumberFromUrl(preview?.delivery?.create_pr_url || preview?.create_pr_url);
  const hasPreview = Boolean(preview);
  const previewRemoteUrl = preview?.remote_url;
  const previewProvider = preview?.delivery?.provider ?? preview?.provider;
  const previewDeliveryStatus = preview?.delivery?.status;

  React.useEffect(() => {
    if (initialRemoteStatus !== undefined || !hasPreview) return;
    let active = true;
    void fetchPRRemoteStatus({
      prNumber: detectedPRNumber, remoteUrl: previewRemoteUrl, provider: previewProvider,
    }).then((res) => { if (active) setRemoteStatus(res.status); });
    return () => { active = false; };
  }, [detectedPRNumber, hasPreview, initialRemoteStatus, previewDeliveryStatus, previewProvider, previewRemoteUrl]);

  const handleRemoteCreate = React.useCallback(async () => {
    setCreatingRemote(true); setError(null); setSyncNotice(null);
    const fallbackTitle = task?.trim() ? `${task.trim()}: ${source}` : `${source} -> ${target}`;
    try {
      const res = await createPRRemote({
        confirm_l4: true, remote_url: preview?.remote_url, provider: preview?.delivery?.provider ?? preview?.provider,
        source_branch: preview?.source || source, target_branch: preview?.target || target,
        title: title.trim() || preview?.title || fallbackTitle, description,
      });
      setRemoteStatus(applyRemoteCreateResult(preview, res, { source, target }).remoteStatus);
      updatePreview((prev) => applyRemoteCreateResult(prev, res, { source, target }).preview);
      if (res.number > 0) {
        void fetchPRRemoteStatus({ prNumber: res.number, remoteUrl: preview?.remote_url, provider: res.provider }).then((st) => {
          if (st.status?.token_configured) setRemoteStatus(st.status);
        });
      }
      void queryClient?.invalidateQueries({ queryKey: getGetStateQueryKey() });
    } catch (err) { setError(formatPRError(err)); } finally { setCreatingRemote(false); }
  }, [description, preview, queryClient, setError, setSyncNotice, source, target, task, title, updatePreview]);

  const resolvedPRNumber = remoteStatus?.number || detectedPRNumber || 0;
  const handleImportComments = React.useCallback(async () => {
    if (resolvedPRNumber <= 0) { setSyncNotice(t("pr.noPrNumber")); return; }
    setImportingComments(true); setError(null); setSyncNotice(null);
    try {
      const res = await importPRRemoteComments({
        remote_url: preview?.remote_url, provider: remoteStatus?.provider ?? preview?.delivery?.provider ?? preview?.provider,
        pr_number: resolvedPRNumber, ...(task?.trim() ? { task_key: task.trim() } : {}),
      });
      setImportedComments(res.comments ?? []);
      if (!res.comments?.length) setSyncNotice(t("pr.noCommentsFound"));
    } catch (err) { setError(formatPRError(err)); } finally { setImportingComments(false); }
  }, [preview?.delivery?.provider, preview?.provider, preview?.remote_url, remoteStatus?.provider, resolvedPRNumber, setError, setSyncNotice, task]);

  const handleCopyRemark = React.useCallback((commentId: string, remark: string) => {
    void copyPRDescription(remark).then((ok) => {
      if (!ok) return;
      setCopiedCommentId(commentId);
      window.setTimeout(() => setCopiedCommentId((curr) => (curr === commentId ? null : curr)), 1800);
    });
  }, []);

  return { remoteStatus, creatingRemote, importingComments, importedComments, copiedCommentId, resolvedPRNumber, handleRemoteCreate, handleImportComments, handleCopyRemark };
}

function usePRPublishController(props: PRPublishPanelProps) {
  const {
    task, source, target, rev, hideHeader = false, defaultExpanded = false, defaultShowPreview = false,
    initialPreview, initialUnavailable = false, initialError = null, initialSyncCheckedUnmerged = false, onPreviewChange,
  } = props;
  const resolvedMode: PRPublishMode = props.mode ?? (task?.trim() ? "task" : "branch");
  const queryClient = React.useContext(QueryClientContext);
  const [expanded, setExpanded] = React.useState(hideHeader || defaultExpanded || Boolean(initialPreview?.delivery));
  const [preview, setPreview] = React.useState<PRPreviewResponse | null>(initialPreview ?? null);
  const [unavailable, setUnavailable] = React.useState(initialUnavailable);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(initialError);
  const [syncNotice, setSyncNotice] = React.useState<string | null>(null);
  const [syncCheckedUnmerged, setSyncCheckedUnmerged] = React.useState(initialSyncCheckedUnmerged);
  const [title, setTitle] = React.useState(initialPreview?.title ?? "");
  const [description, setDescription] = React.useState(initialPreview?.description ?? "");
  const [showMarkdown, setShowMarkdown] = React.useState(defaultShowPreview);
  const [copied, setCopied] = React.useState(false);
  const [publishing, setPublishing] = React.useState(false);
  const [syncing, setSyncing] = React.useState(false);

  const updatePreview = React.useCallback((updater: (prev: PRPreviewResponse | null) => PRPreviewResponse | null) => {
    setPreview((prev) => {
      const next = updater(prev);
      onPreviewChange?.(next);
      return next;
    });
  }, [onPreviewChange]);

  const applyLoaded = React.useCallback((result: PRPreviewResult) => {
    setLoading(false);
    if (result.unavailable) { setUnavailable(true); setPreview(null); onPreviewChange?.(null); return; }
    if (result.error || !result.preview) { setError(result.error ?? t("pr.loadPreviewError")); return; }
    setPreview(result.preview); setTitle(result.preview.title); setDescription(result.preview.description);
    onPreviewChange?.(result.preview);
    if (result.preview.delivery) setExpanded(true);
  }, [onPreviewChange]);

  const queryParams = React.useMemo(() => buildPRPreviewQuery({ mode: resolvedMode, task, source, target }), [resolvedMode, source, target, task]);
  const loadPreview = React.useCallback(async () => {
    setLoading(true); setError(null);
    applyLoaded(await fetchPRPreview(queryParams));
  }, [applyLoaded, queryParams]);

  React.useEffect(() => {
    if (initialPreview !== undefined || initialUnavailable) return;
    let active = true;
    setLoading(true);
    void fetchPRPreview(queryParams).then((r) => { if (active) applyLoaded(r); });
    return () => { active = false; };
  }, [applyLoaded, initialPreview, initialUnavailable, queryParams]);

  const handleCopy = React.useCallback(() => {
    void copyPRDescription(description).then((ok) => {
      if (!ok) return;
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    });
  }, [description]);

  const handlePublish = React.useCallback(async () => {
    setPublishing(true); setError(null); setSyncNotice(null); setSyncCheckedUnmerged(false);
    const snap = queryClient?.getQueryData<StateSnapshot>(getGetStateQueryKey());
    const resolvedRev = typeof rev === "number" && rev > 0 ? rev : (((snap?.data as { rev?: number } | undefined)?.rev) ?? rev ?? 0);
    try {
      const res = await publishPRDelivery(buildPRPublishPayload({
        mode: resolvedMode, task, source, target, rev: resolvedRev, title, previewTitle: preview?.title, description,
      }));
      updatePreview((prev) => applyPublishResult(prev, res, { source, target }));
      openExternalPRUrl(res.create_pr_url || res.delivery?.create_pr_url);
      void queryClient?.invalidateQueries({ queryKey: getGetStateQueryKey() });
    } catch (err) { setError(formatPRError(err)); } finally { setPublishing(false); }
  }, [description, preview?.title, queryClient, resolvedMode, rev, source, target, task, title, updatePreview]);

  const handleSync = React.useCallback(async (confirmSquashMerged = false) => {
    setSyncing(true); setError(null); setSyncNotice(null);
    try {
      const res = await syncPRDelivery({
        ...(task?.trim() ? { task: task.trim() } : {}), source, target,
        ...(confirmSquashMerged ? { confirm_squash_merged: true } : {}),
      });
      updatePreview((prev) => applySyncResult(prev, res, { source, target }));
      const outcome = describePRSyncOutcome(res, target);
      setSyncCheckedUnmerged(outcome.offerSquashConfirm);
      setSyncNotice(outcome.notice);
      void queryClient?.invalidateQueries({ queryKey: getGetStateQueryKey() });
    } catch (err) { setError(formatPRError(err)); } finally { setSyncing(false); }
  }, [queryClient, source, target, task, updatePreview]);

  const remote = usePRRemoteReview({
    task, source, target, preview, title, description,
    initialRemoteStatus: props.initialRemoteStatus, initialImportedComments: props.initialImportedComments,
    updatePreview, setError, setSyncNotice,
  });

  return {
    resolvedMode, expanded, setExpanded, preview, unavailable, loading, error, syncNotice,
    syncCheckedUnmerged, title, setTitle, description, setDescription, showMarkdown, setShowMarkdown,
    copied, publishing, syncing, loadPreview, handleCopy, handlePublish, handleSync, remote,
  };
}

type PRPublishController = ReturnType<typeof usePRPublishController>;

function PRPreviewBody({ ctrl, preview, disabled, createPrUrl, showInlineBadges, onSwitchToBaseBranch, switchingToBaseBranch }: {
  ctrl: PRPublishController; preview: PRPreviewResponse; disabled?: boolean; createPrUrl?: string;
  showInlineBadges?: boolean; onSwitchToBaseBranch?: () => void; switchingToBaseBranch?: boolean;
}) {
  const tr = useT();
  const { remote } = ctrl;
  const busy = Boolean(disabled || ctrl.publishing || ctrl.syncing || remote.creatingRemote || remote.importingComments || switchingToBaseBranch);
  const safeUrl = isSafeExternalPRUrl(createPrUrl) ? createPrUrl : "";
  const status = preview.delivery?.status ?? null;
  const tokenConfigured = Boolean(remote.remoteStatus?.token_configured);
  const hasRemotePR = Boolean(remote.remoteStatus && (remote.remoteStatus.number > 0 || isSafeExternalPRUrl(remote.remoteStatus.web_url)));
  const canImportComments = tokenConfigured && (hasRemotePR || remote.resolvedPRNumber > 0);
  const showSquashFallback = ctrl.syncCheckedUnmerged && status === "published";
  const publishLabel = ctrl.publishing ? tr("pr.publishing") : status === "published" ? tr("pr.updateBranch") : tr("pr.pushAndOpen");

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <span className="inline-flex items-center gap-1.5 font-mono">
          <span>{preview.source} -&gt; {preview.target}</span>
          {showInlineBadges && (
            <>
              <Badge variant="outline" mono data-pr-provider={preview.provider}>{formatProviderLabel(preview.delivery?.provider ?? preview.provider)}</Badge>
              <DeliveryStatusBadge status={status} />
            </>
          )}
        </span>
        <span className="inline-flex items-center gap-1.5 font-mono">
          <Badge variant="outline" mono data-pr-ahead={preview.ahead}>+{preview.ahead}</Badge>
          <Badge variant={preview.behind > 0 ? "warning" : "outline"} mono data-pr-behind={preview.behind}>-{preview.behind}</Badge>
        </span>
      </div>
      <PRRemoteStatusBar remote={remote.remoteStatus} />
      <label className="block space-y-1 text-[10.5px] font-medium text-muted-foreground">
        <span>{tr("pr.titleLabel")}</span>
        <input type="text" data-pr-title="true" value={ctrl.title} disabled={busy} onChange={(e) => ctrl.setTitle(e.target.value)} className="w-full rounded-md border border-border bg-surface px-2.5 py-1.5 text-[12px] text-foreground outline-none focus:border-foreground/40" />
      </label>
      <div className="space-y-1">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[10.5px] font-medium text-muted-foreground">{tr("pr.descriptionLabel")}</span>
          <button type="button" data-pr-mode-toggle="true" onClick={() => ctrl.setShowMarkdown((v) => !v)} className="inline-flex items-center gap-1 text-[10.5px] font-medium text-muted-foreground hover:text-foreground cursor-pointer">
            {ctrl.showMarkdown ? <Pencil className="size-3" /> : <Eye className="size-3" />}
            {ctrl.showMarkdown ? tr("pr.editorMode") : tr("pr.previewMode")}
          </button>
        </div>
        {ctrl.showMarkdown ? (
          <ScrollFade fadeSize={16} data-pr-description-preview="true" className="max-h-48 overflow-auto rounded-md border border-border-subtle bg-surface px-2.5 py-2 text-[12px] leading-relaxed text-foreground">
            <ReactMarkdown remarkPlugins={[remarkGfm]}>{ctrl.description}</ReactMarkdown>
          </ScrollFade>
        ) : (
          <textarea rows={4} data-pr-description-input="true" aria-label={tr("pr.descriptionAria")} value={ctrl.description} disabled={busy} onChange={(e) => ctrl.setDescription(e.target.value)} className="w-full rounded-md border border-border bg-surface px-2.5 py-1.5 font-mono text-[11.5px] text-foreground outline-none focus:border-foreground/40" />
        )}
      </div>
      <PRMetadataSummary preview={preview} />
      {ctrl.syncNotice && <p data-pr-sync-notice="true" className="text-[11px] text-muted-foreground">{ctrl.syncNotice}</p>}
      <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
        <Button variant="primary" size="xs" data-pr-publish="true" disabled={busy} onClick={() => void ctrl.handlePublish()}>
          <Send className="size-3" />{publishLabel}
        </Button>
        {tokenConfigured && !hasRemotePR && (
          <Button variant="outline" size="xs" data-pr-remote-create="true" disabled={busy} onClick={() => void remote.handleRemoteCreate()}>
            <GitPullRequest className="size-3" />{remote.creatingRemote ? tr("pr.creatingRemote") : tr("pr.createViaApi")}
          </Button>
        )}
        <Button variant="outline" size="xs" data-pr-copy="true" disabled={busy} onClick={ctrl.handleCopy}>
          {ctrl.copied ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
          {ctrl.copied ? tr("pr.copied") : tr("pr.copyDescription")}
        </Button>
        <Button variant="outline" size="xs" data-pr-sync="true" disabled={busy} onClick={() => void ctrl.handleSync(false)}>
          <RefreshCw className={cn("size-3", ctrl.syncing && "animate-spin")} />{tr("pr.checkStatus")}
        </Button>
        {showSquashFallback && (
          <Button variant="outline" size="xs" data-pr-confirm-squash="true" disabled={busy} onClick={() => void ctrl.handleSync(true)}>
            <GitMerge className="size-3" />{tr("pr.confirmSquash")}
          </Button>
        )}
        {canImportComments && (
          <Button variant="outline" size="xs" data-pr-import-comments="true" disabled={busy} onClick={() => void remote.handleImportComments()}>
            <MessageSquare className="size-3" />{remote.importingComments ? tr("pr.loadingComments") : tr("pr.importComments")}
          </Button>
        )}
        {status === "merged" && onSwitchToBaseBranch && (
          <Button variant="outline" size="xs" data-pr-switch-base="true" disabled={busy} onClick={onSwitchToBaseBranch}>
            <GitBranch className="size-3" />{switchingToBaseBranch ? tr("pr.switching") : tr("pr.switchToBranch", { target: preview.target })}
          </Button>
        )}
        {safeUrl && (
          <a href={safeUrl} target="_blank" rel="noopener noreferrer" data-pr-create-link="true" className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11.5px] font-medium text-info-fg hover:underline">
            {tr("pr.openPr")}<ExternalLink className="size-3" />
          </a>
        )}
      </div>
      {remote.importedComments && (
        <PRImportedCommentsList comments={remote.importedComments} copiedCommentId={remote.copiedCommentId} onCopyRemark={remote.handleCopyRemark} />
      )}
    </>
  );
}

function PRPublishPanelHeader({ ctrl, source, target, providerLabel, status }: {
  ctrl: PRPublishController; source: string; target: string; providerLabel: string; status: PRDeliveryStatus | null;
}) {
  const tr = useT();
  return (
    <button
      type="button" aria-expanded={ctrl.expanded} data-pr-publish-toggle="true"
      onClick={() => {
        const next = !ctrl.expanded;
        ctrl.setExpanded(next);
        if (next && !ctrl.preview && !ctrl.loading) void ctrl.loadPreview();
      }}
      className="flex w-full items-center justify-between gap-2 px-3 py-1.5 text-left transition-colors hover:bg-surface-subtle/50 cursor-pointer"
    >
      <span className="flex min-w-0 items-center gap-1.5 font-medium text-foreground-secondary">
        {ctrl.expanded ? <ChevronDown className="size-3.5 shrink-0" /> : <ChevronRight className="size-3.5 shrink-0" />}
        <GitPullRequest className="size-3.5 shrink-0 text-l4-fg" />
        <span className="truncate">{tr("pr.publishTitle")}</span>
        {ctrl.preview && <Badge variant="outline" mono data-pr-provider={ctrl.preview.provider}>{providerLabel}</Badge>}
        <DeliveryStatusBadge status={status} />
      </span>
      <span data-pr-branches="true" className="hidden @[360px]:inline-flex shrink-0 items-center gap-1 font-mono text-[10.5px] text-muted-foreground">
        <GitBranch className="size-3" />
        {source} -&gt; {target}
      </span>
    </button>
  );
}

export function PRPublishPanel(props: PRPublishPanelProps) {
  const tr = useT();
  const { task, source, target, disabled, hideHeader = false, onSwitchToBaseBranch, switchingToBaseBranch, className } = props;
  const ctrl = usePRPublishController(props);
  if (ctrl.unavailable) return null;
  const status = ctrl.preview?.delivery?.status ?? null;
  const createPrUrl = ctrl.preview?.delivery?.create_pr_url || ctrl.preview?.create_pr_url;
  const providerLabel = formatProviderLabel(ctrl.preview?.delivery?.provider ?? ctrl.preview?.provider);
  const panelKey = task?.trim() || `${source}->${target}`;

  const body = (
    <div className={cn("space-y-2.5", hideHeader ? "px-5 pb-4 pt-1" : "border-t border-border-subtle/70 bg-surface-subtle/20 px-3 py-2.5")}>
      {ctrl.loading && !ctrl.preview && <p className="font-mono text-[11px] text-muted-foreground">{tr("pr.loadingPreview")}</p>}
      {ctrl.error && (
        <div role="alert" data-pr-error="true" className="flex items-start justify-between gap-2 rounded-lg border border-danger-border/60 bg-danger-bg/40 px-2.5 py-1.5 text-[11.5px] text-danger-fg">
          <span className="flex items-start gap-1.5"><AlertTriangle className="mt-0.5 size-3.5 shrink-0" /><span>{ctrl.error}</span></span>
          {!ctrl.preview && <Button variant="ghost" size="xs" onClick={() => void ctrl.loadPreview()}>{tr("common.retry")}</Button>}
        </div>
      )}
      {ctrl.preview && (
        <PRPreviewBody
          ctrl={ctrl} preview={ctrl.preview} disabled={disabled} createPrUrl={createPrUrl}
          showInlineBadges={hideHeader} onSwitchToBaseBranch={onSwitchToBaseBranch} switchingToBaseBranch={switchingToBaseBranch}
        />
      )}
    </div>
  );

  return (
    <div data-pr-publish-panel={panelKey} data-pr-mode={ctrl.resolvedMode} className={cn("text-[11.5px]", className)}>
      {!hideHeader && <PRPublishPanelHeader ctrl={ctrl} source={source} target={target} providerLabel={providerLabel} status={status} />}
      {hideHeader ? body : <SmoothCollapse open={ctrl.expanded}>{body}</SmoothCollapse>}
    </div>
  );
}

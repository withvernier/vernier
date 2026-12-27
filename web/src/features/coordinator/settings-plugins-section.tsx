import {
  Activity,
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  Plug,
  RefreshCw,
  ShieldCheck,
  SlidersHorizontal,
  XCircle,
} from "lucide-react";
import * as React from "react";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import {
  deletePluginSecret,
  disablePlugin,
  enablePlugin,
  fetchPlugins,
  formatPluginApiError,
  type PluginHealthTestResult,
  type PluginInfo,
  type PluginOrigin,
  type PluginState,
  setPluginSecret,
  testPlugin,
  trustPlugin,
  updatePluginConfig,
} from "@/api/desk/plugins";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { PluginSchemaForm } from "./plugin-schema-form";
import { AuthSectionError, formatAuthCompactDate } from "./settings-auth-shared";

export interface SettingsPluginsSectionProps {
  enabled?: boolean;
  canAdmin?: boolean;
  initialPlugins?: PluginInfo[];
}

const ORIGIN_LABEL_KEYS: Record<PluginOrigin, MessageKey> = {
  official: "plugins.origin.official",
  custom: "plugins.origin.custom",
  local: "plugins.origin.local",
  repo_declared: "plugins.origin.repo_declared",
};

const STATE_META: Record<PluginState, { labelKey: MessageKey; dotClass: string }> = {
  running: { labelKey: "plugins.state.running", dotClass: "bg-success-fg" },
  idle: { labelKey: "plugins.state.idle", dotClass: "bg-muted-foreground/45" },
  disabled: { labelKey: "plugins.state.disabled", dotClass: "border border-muted-foreground/60 bg-transparent" },
  unconfigured: { labelKey: "plugins.state.unconfigured", dotClass: "bg-warning-fg" },
  degraded: { labelKey: "plugins.state.degraded", dotClass: "bg-warning-fg" },
  pending_operator_approval: { labelKey: "plugins.state.pending_operator_approval", dotClass: "bg-warning-fg" },
  error: { labelKey: "plugins.state.error", dotClass: "bg-danger-fg" },
  paused_drift: { labelKey: "plugins.state.paused_drift", dotClass: "bg-danger-fg" },
};

export function partitionPlugins(plugins: PluginInfo[]): {
  activeAndBundled: PluginInfo[];
  availableIntegrations: PluginInfo[];
} {
  const activeAndBundled: PluginInfo[] = [];
  const availableIntegrations: PluginInfo[] = [];
  for (const plugin of plugins) {
    if (!plugin.enabled && (plugin.state === "unconfigured" || plugin.state === "disabled")) {
      availableIntegrations.push(plugin);
    } else {
      activeAndBundled.push(plugin);
    }
  }
  return { activeAndBundled, availableIntegrations };
}

function PluginHealthStrip({
  pluginId, result, error,
}: {
  pluginId: string; result?: PluginHealthTestResult; error?: string;
}) {
  const t = useT();
  if (!result && !error) return null;
  const ok = Boolean(result?.ok && !error);
  return (
    <div
      role={ok ? "status" : "alert"}
      data-plugin-health-result={pluginId}
      data-plugin-health-ok={ok ? "true" : "false"}
      className={cn(
        "flex items-start gap-1.5 rounded-lg border px-2.5 py-1.5 text-[11px]",
        ok ? "border-success-border/80 bg-success-bg/35 text-success-fg" : "border-danger-border/80 bg-danger-bg/40 text-danger-fg",
      )}
    >
      {ok ? <CheckCircle2 className="mt-0.5 size-3.5 shrink-0" /> : <XCircle className="mt-0.5 size-3.5 shrink-0" />}
      <div className="min-w-0 space-y-0.5">
        <div className="flex flex-wrap items-center gap-1.5 font-medium">
          <span>{ok ? t("plugins.health.passed") : t("plugins.health.failed")}</span>
          {result && (
            <span className="font-mono text-[10.5px] opacity-85">
              {result.status} · {t("plugins.health.latencyMs", { ms: result.latency_ms })}
            </span>
          )}
        </div>
        {(error || result?.detail) && <p className="break-words text-[10.5px] opacity-90">{error || result?.detail}</p>}
      </div>
    </div>
  );
}

interface PluginCardProps {
  plugin: PluginInfo;
  busy: boolean;
  testing: boolean;
  healthResult?: PluginHealthTestResult;
  healthError?: string;
  onToggle: (plugin: PluginInfo) => void;
  onTrust: (plugin: PluginInfo) => void;
  onTest: (plugin: PluginInfo) => void;
  onSaveConfig: (plugin: PluginInfo, values: Record<string, unknown>) => Promise<void>;
  onSaveSecret: (plugin: PluginInfo, key: string, value: string) => Promise<void>;
  onDeleteSecret: (plugin: PluginInfo, key: string) => Promise<void>;
}

function PluginCard({
  plugin, busy, testing, healthResult, healthError, onToggle, onTrust, onTest, onSaveConfig, onSaveSecret, onDeleteSecret,
}: PluginCardProps) {
  const t = useT();
  const [configOpen, setConfigOpen] = React.useState(false);
  const stateMeta = STATE_META[plugin.state] ?? STATE_META.disabled;
  const stateLabel = t(stateMeta.labelKey);
  const originLabel = ORIGIN_LABEL_KEYS[plugin.origin] ? t(ORIGIN_LABEL_KEYS[plugin.origin]) : plugin.origin;
  const hasSchema = (plugin.config_schema?.fields?.length ?? 0) > 0;
  const pendingApproval = plugin.state === "pending_operator_approval";
  const pausedDrift = plugin.state === "paused_drift";
  const needsTrust = pendingApproval || pausedDrift;
  const pluginErrorText = plugin.error?.trim() ?? "";
  const healthErrorText =
    healthError?.trim() || (!healthResult?.ok ? healthResult?.detail?.trim() : "") || "";
  const showPluginError = Boolean(pluginErrorText) && pluginErrorText !== healthErrorText;

  return (
    <article data-plugin-card={plugin.id} data-plugin-state={plugin.state} className="space-y-2.5 rounded-xl border border-border bg-surface px-3.5 py-3">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span aria-label={stateLabel} data-plugin-status-dot={plugin.state} className={cn("inline-block size-2 shrink-0 rounded-full", stateMeta.dotClass)} />
            <span className="text-[12.5px] font-semibold text-foreground">{plugin.display_name}</span>
            <span className="font-mono text-[10.5px] text-muted-foreground tabular-nums">v{plugin.version}</span>
            <Badge variant={plugin.origin === "official" ? "neutral" : "outline"}>{originLabel}</Badge>
          </div>
          {plugin.description && <p className="text-[11.5px] leading-snug text-muted-foreground">{plugin.description}</p>}
          {plugin.capabilities.length > 0 && (
            <div className="flex flex-wrap items-center gap-1 pt-0.5">
              {plugin.capabilities.map((cap) => <Badge key={cap} variant="outline" mono>{cap}</Badge>)}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 font-mono text-[10.5px] text-muted-foreground tabular-nums">
            <span>{stateLabel}</span>
            {plugin.latency_ms !== undefined && <span>{t("plugins.health.latencyMs", { ms: plugin.latency_ms })}</span>}
            {plugin.sandbox_mode && <span>{t("plugins.meta.sandbox", { mode: plugin.sandbox_mode })}</span>}
            {plugin.last_used_at && <span>{t("plugins.meta.lastUsed", { date: formatAuthCompactDate(plugin.last_used_at) })}</span>}
          </div>
        </div>
        <button
          type="button" role="switch" aria-checked={plugin.enabled} aria-label={t("plugins.actions.toggleAria", { name: plugin.display_name })}
          disabled={busy || needsTrust} data-plugin-toggle={plugin.id} data-state={plugin.enabled ? "checked" : "unchecked"}
          onClick={() => onToggle(plugin)}
          className={cn(
            "relative mt-0.5 inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors outline-none",
            "focus-visible:ring-2 focus-visible:ring-[var(--ring)] disabled:cursor-not-allowed disabled:opacity-45",
            plugin.enabled ? "border-primary bg-primary" : "border-border-strong bg-surface-subtle",
          )}
        >
          <span aria-hidden="true" className={cn("pointer-events-none block size-3.5 rounded-full bg-surface shadow-xs transition-transform", plugin.enabled ? "translate-x-4" : "translate-x-0.5")} />
        </button>
      </div>

      {showPluginError && (
        <div role="alert" data-plugin-error={plugin.id} className="flex items-start gap-1.5 rounded-lg border border-danger-border/75 bg-danger-bg/40 px-2.5 py-1.5 text-[11px] text-danger-fg">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span className="break-words">{plugin.error}</span>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-1.5">
        {needsTrust && (
          <Button type="button" variant="primary" size="xs" disabled={busy} data-plugin-trust={plugin.id} onClick={() => onTrust(plugin)}>
            <ShieldCheck className="size-3" /><span>{pausedDrift ? t("plugins.actions.retrust") : t("plugins.actions.trust")}</span>
          </Button>
        )}
        <Button type="button" variant="outline" size="xs" disabled={busy || testing || needsTrust} data-plugin-test={plugin.id} onClick={() => onTest(plugin)}>
          <Activity className="size-3" /><span>{testing ? t("plugins.actions.testing") : t("plugins.actions.test")}</span>
        </Button>
        {hasSchema && (
          <Button type="button" variant="ghost" size="xs" aria-expanded={configOpen} data-plugin-configure={plugin.id} onClick={() => setConfigOpen((v) => !v)}>
            <SlidersHorizontal className="size-3" /><span>{t("plugins.actions.configure")}</span>
            <ChevronDown className={cn("size-3 transition-transform", configOpen && "rotate-180")} />
          </Button>
        )}
      </div>

      <PluginHealthStrip pluginId={plugin.id} result={healthResult} error={healthError} />

      {hasSchema && (
        <SmoothCollapse open={configOpen}>
          <div className="border-t border-border-subtle pt-3">
            <PluginSchemaForm
              pluginId={plugin.id} schema={plugin.config_schema} config={plugin.config} secrets={plugin.secrets} disabled={busy}
              onSaveConfig={(values) => onSaveConfig(plugin, values)}
              onSaveSecret={(key, value) => onSaveSecret(plugin, key, value)}
              onDeleteSecret={(key) => onDeleteSecret(plugin, key)}
            />
          </div>
        </SmoothCollapse>
      )}
    </article>
  );
}

function ReadonlyPluginsSummary({ plugins }: { plugins: PluginInfo[] }) {
  const t = useT();
  return (
    <div data-plugins-readonly="true" className="space-y-2.5">
      <p className="text-[11px] text-muted-foreground">{t("plugins.readonlyNotice")}</p>
      {plugins.length === 0 ? (
        <EmptyState size="sm">{t("plugins.readonlyEmpty")}</EmptyState>
      ) : (
        <ul className="divide-y divide-border-subtle rounded-xl border border-border bg-surface">
          {plugins.map((plugin) => {
            const stateMeta = STATE_META[plugin.state] ?? STATE_META.disabled;
            return (
              <li key={plugin.id} data-plugin-readonly-row={plugin.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-[11.5px]">
                <div className="flex min-w-0 items-center gap-2">
                  <span aria-label={t(stateMeta.labelKey)} data-plugin-status-dot={plugin.state} className={cn("size-2 shrink-0 rounded-full", stateMeta.dotClass)} />
                  <span className="font-medium text-foreground">{plugin.display_name}</span>
                  <span className="font-mono text-[10.5px] text-muted-foreground">v{plugin.version}</span>
                </div>
                <div className="flex flex-wrap items-center gap-1">
                  {plugin.capabilities.map((cap) => <Badge key={cap} variant="outline" mono>{cap}</Badge>)}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

type PluginHealthEntry = { result?: PluginHealthTestResult; error?: string };

function omitPluginHealth(
  prev: Record<string, PluginHealthEntry>,
  id: string,
): Record<string, PluginHealthEntry> {
  if (!(id in prev)) return prev;
  const next = { ...prev };
  delete next[id];
  return next;
}

function usePluginsController(enabled: boolean, canAdmin: boolean, initialPlugins?: PluginInfo[]) {
  const t = useT();
  const [plugins, setPlugins] = React.useState<PluginInfo[]>(initialPlugins ?? []);
  const [loading, setLoading] = React.useState(Boolean(enabled && initialPlugins === undefined));
  const [error, setError] = React.useState<string | null>(null);
  const [busyId, setBusyId] = React.useState<string | null>(null);
  const [testingId, setTestingId] = React.useState<string | null>(null);
  const [healthByPlugin, setHealthByPlugin] = React.useState<Record<string, PluginHealthEntry>>({});
  const mountedRef = React.useRef(true);
  React.useEffect(() => () => { mountedRef.current = false; }, []);

  const loadPlugins = React.useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError(null);
    try {
      const list = await fetchPlugins(signal);
      if (!signal?.aborted) setPlugins(list);
    } catch (err) {
      if (!signal?.aborted) setError(formatPluginApiError(err, t("plugins.errors.loadFailed")));
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, [t]);

  const refreshPluginsSilently = React.useCallback(async () => {
    try {
      const list = await fetchPlugins();
      if (mountedRef.current) setPlugins(list);
    } catch {
      // Preserve existing health strip when background refresh fails.
    }
  }, []);

  React.useEffect(() => {
    if (!enabled || initialPlugins !== undefined) return;
    const controller = new AbortController();
    void loadPlugins(controller.signal);
    return () => controller.abort();
  }, [enabled, initialPlugins, loadPlugins]);

  const patchPlugin = (id: string, updated: PluginInfo | null, fallback: Partial<PluginInfo>) => {
    setPlugins((prev) => prev.map((item) => (item.id !== id ? item : updated ?? { ...item, ...fallback })));
  };

  const toggle = async (plugin: PluginInfo) => {
    if (!canAdmin || busyId) return;
    setBusyId(plugin.id);
    setError(null);
    try {
      const updated = plugin.enabled ? await disablePlugin(plugin.id) : await enablePlugin(plugin.id);
      patchPlugin(plugin.id, updated, { enabled: !plugin.enabled, state: plugin.enabled ? "disabled" : "idle" });
    } catch (err) {
      setError(formatPluginApiError(err, t("plugins.errors.toggleFailed")));
    } finally {
      setBusyId(null);
    }
  };

  const trust = async (plugin: PluginInfo) => {
    if (!canAdmin || busyId) return;
    setBusyId(plugin.id);
    setError(null);
    try {
      const updated = await trustPlugin(plugin.id);
      patchPlugin(plugin.id, updated, { state: plugin.enabled ? "idle" : "disabled", error: undefined });
      setHealthByPlugin((prev) => omitPluginHealth(prev, plugin.id));
    } catch (err) {
      setError(formatPluginApiError(err, t("plugins.errors.trustFailed")));
    } finally {
      setBusyId(null);
    }
  };

  const test = async (plugin: PluginInfo) => {
    if (!canAdmin || testingId) return;
    setTestingId(plugin.id);
    setHealthByPlugin((prev) => ({ ...prev, [plugin.id]: {} }));
    let shouldRefresh = false;
    try {
      const result = await testPlugin(plugin.id);
      setHealthByPlugin((prev) => ({ ...prev, [plugin.id]: { result } }));
      shouldRefresh = !result?.ok;
    } catch (err) {
      setHealthByPlugin((prev) => ({ ...prev, [plugin.id]: { error: formatPluginApiError(err, t("plugins.errors.testFailed")) } }));
      shouldRefresh = true;
    } finally {
      if (shouldRefresh) await refreshPluginsSilently();
      if (mountedRef.current) setTestingId(null);
    }
  };

  const saveConfig = async (plugin: PluginInfo, values: Record<string, unknown>) => {
    setBusyId(plugin.id);
    setError(null);
    try {
      const updated = await updatePluginConfig(plugin.id, values);
      patchPlugin(plugin.id, updated, { config: { ...plugin.config, ...values } });
    } finally {
      setBusyId(null);
    }
  };

  const saveSecret = async (plugin: PluginInfo, key: string, value: string) => {
    const status = await setPluginSecret(plugin.id, key, value);
    setPlugins((prev) => prev.map((it) => (it.id === plugin.id ? { ...it, secrets: { ...it.secrets, [key]: status } } : it)));
  };

  const removeSecret = async (plugin: PluginInfo, key: string) => {
    await deletePluginSecret(plugin.id, key);
    setPlugins((prev) => prev.map((it) => (it.id === plugin.id ? { ...it, secrets: { ...it.secrets, [key]: { configured: false } } } : it)));
  };

  return { plugins, loading, error, busyId, testingId, healthByPlugin, loadPlugins, toggle, trust, test, saveConfig, saveSecret, removeSecret };
}

export function SettingsPluginsSection({ enabled = true, canAdmin, initialPlugins }: SettingsPluginsSectionProps) {
  const t = useT();
  const capabilities = useServerCapabilitiesSnapshot();
  const effectiveCanAdmin = canAdmin ?? capabilities.can_admin;
  const ctl = usePluginsController(enabled, effectiveCanAdmin, initialPlugins);
  const [availableOpen, setAvailableOpen] = React.useState(false);
  const { activeAndBundled, availableIntegrations } = React.useMemo(() => partitionPlugins(ctl.plugins), [ctl.plugins]);

  const renderCard = (plugin: PluginInfo) => (
    <PluginCard
      key={plugin.id} plugin={plugin} busy={ctl.busyId === plugin.id} testing={ctl.testingId === plugin.id}
      healthResult={ctl.healthByPlugin[plugin.id]?.result} healthError={ctl.healthByPlugin[plugin.id]?.error}
      onToggle={(p) => void ctl.toggle(p)} onTrust={(p) => void ctl.trust(p)} onTest={(p) => void ctl.test(p)}
      onSaveConfig={ctl.saveConfig} onSaveSecret={ctl.saveSecret} onDeleteSecret={ctl.removeSecret}
    />
  );

  return (
    <section data-settings-plugins-section="true" className="space-y-4 px-5 py-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 space-y-0.5">
          <div className="flex items-center gap-1.5 text-[12px] font-semibold text-foreground">
            <Plug className="size-3.5 text-muted-foreground" /><span>{t("plugins.title")}</span>
          </div>
          <p className="text-[11px] text-muted-foreground">{t("plugins.subtitle")}</p>
        </div>
        {effectiveCanAdmin && enabled && (
          <Button type="button" variant="ghost" size="icon-sm" disabled={ctl.loading} aria-label={t("plugins.refreshAria")} data-plugins-refresh="true" onClick={() => void ctl.loadPlugins()}>
            <RefreshCw className={cn("size-3.5", ctl.loading && "animate-spin")} />
          </Button>
        )}
      </div>

      <AuthSectionError id="plugins" message={ctl.error} />

      {!enabled ? (
        <EmptyState size="sm">{t("plugins.connectRequired")}</EmptyState>
      ) : ctl.loading ? (
        <EmptyState role="status" size="sm">{t("plugins.loading")}</EmptyState>
      ) : !effectiveCanAdmin ? (
        <ReadonlyPluginsSummary plugins={ctl.plugins} />
      ) : ctl.plugins.length === 0 ? (
        <EmptyState size="sm">{t("plugins.empty")}</EmptyState>
      ) : (
        <div className="space-y-4">
          <div data-plugins-group="active" className="space-y-2">
            <div className="flex items-center justify-between px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
              <span>{t("plugins.activeGroup")}</span><span className="font-mono">{activeAndBundled.length}</span>
            </div>
            {activeAndBundled.length === 0 ? <EmptyState size="sm">{t("plugins.activeEmpty")}</EmptyState> : <div className="space-y-2">{activeAndBundled.map(renderCard)}</div>}
          </div>
          {availableIntegrations.length > 0 && (
            <div data-plugins-group="available" className="space-y-2 border-t border-border-subtle pt-3">
              <button
                type="button" aria-expanded={availableOpen} data-plugins-available-toggle="true" onClick={() => setAvailableOpen((v) => !v)}
                className="flex w-full items-center justify-between gap-2 px-0.5 text-left text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground hover:text-foreground"
              >
                <span>{t("plugins.availableGroup", { count: availableIntegrations.length })}</span>
                <ChevronDown className={cn("size-3.5 transition-transform", availableOpen && "rotate-180")} />
              </button>
              <SmoothCollapse open={availableOpen}><div className="space-y-2 pt-1">{availableIntegrations.map(renderCard)}</div></SmoothCollapse>
            </div>
          )}
        </div>
      )}
    </section>
  );
}

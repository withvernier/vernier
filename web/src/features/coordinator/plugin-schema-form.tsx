import { ChevronDown, KeyRound, Plus, Trash2, X } from "lucide-react";
import * as React from "react";
import {
  MAX_PLUGIN_ARRAY_ITEMS,
  MAX_PLUGIN_SCHEMA_FIELDS,
  type PluginConfigField,
  type PluginConfigGroup,
  type PluginConfigSchema,
  type PluginFieldOption,
  type PluginSecretStatus,
} from "@/api/desk/plugins";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { AUTH_SELECT_CLS, formatAuthCompactDate } from "./settings-auth-shared";

type TranslateFn = (key: MessageKey, params?: Record<string, string | number>) => string;

export interface PluginSchemaFormProps {
  pluginId: string;
  schema: PluginConfigSchema;
  config: Record<string, unknown>;
  secrets: Record<string, PluginSecretStatus>;
  disabled?: boolean;
  onSaveConfig: (values: Record<string, unknown>) => Promise<void> | void;
  onSaveSecret: (key: string, value: string) => Promise<void> | void;
  onDeleteSecret: (key: string) => Promise<void> | void;
}

const isSecretField = (f: PluginConfigField) => f.type === "secret" || Boolean(f.secret);
const fieldLabel = (f: PluginConfigField) => f.label?.trim() || f.key;
const fieldHelp = (f: PluginConfigField) => f.help?.trim() || f.description?.trim() || undefined;
const MONO_FORMATS = new Set(["url", "hostname", "path", "duration"]);

function normalizeOptions(field: PluginConfigField): PluginFieldOption[] {
  return (field.options ?? field.enum ?? [])
    .map((o) => (typeof o === "string" ? { value: o, label: o } : { value: o.value, label: o.label?.trim() || o.value }))
    .filter((o) => o.value.length > 0);
}

function buildInitialDraft(fields: PluginConfigField[], config: Record<string, unknown>): Record<string, unknown> {
  const draft: Record<string, unknown> = {};
  for (const f of fields) {
    if (isSecretField(f)) continue;
    const raw = Object.hasOwn(config, f.key) ? config[f.key] : f.default;
    if (f.type === "boolean") draft[f.key] = Boolean(raw);
    else if (f.type === "integer") draft[f.key] = raw == null ? "" : String(raw);
    else if (f.type === "array<string>") draft[f.key] = Array.isArray(raw) ? raw.filter((v): v is string => typeof v === "string") : [];
    else draft[f.key] = typeof raw === "string" ? raw : raw == null ? "" : String(raw);
  }
  return draft;
}

function validateStringField(field: PluginConfigField, text: string, t: TranslateFn): string | undefined {
  if (!text) return undefined;
  if (field.min_length !== undefined && text.length < field.min_length) return t("plugins.form.minLength", { min: field.min_length });
  if (field.max_length !== undefined && text.length > field.max_length) return t("plugins.form.maxLength", { max: field.max_length });
  if (field.format === "url" && !/^https?:\/\/[^\s]+$/i.test(text)) return t("plugins.form.invalidUrl");
  if (field.pattern) {
    try {
      if (!new RegExp(field.pattern).test(text)) return t("plugins.form.invalidPattern");
    } catch {
      // Server validates invalid schema regex authoritatively.
    }
  }
  return undefined;
}

function validateNonSecretField(field: PluginConfigField, raw: unknown, t: TranslateFn): { value: unknown; error?: string } {
  if (field.type === "boolean") return { value: Boolean(raw) };
  if (field.type === "integer") {
    const text = String(raw ?? "").trim();
    if (!text) return field.required ? { value: undefined, error: t("plugins.form.requiredInteger") } : { value: undefined };
    const parsed = Number(text);
    if (!Number.isInteger(parsed)) return { value: undefined, error: t("plugins.form.invalidInteger") };
    if (field.min !== undefined && parsed < field.min) return { value: undefined, error: t("plugins.form.minNumber", { min: field.min }) };
    if (field.max !== undefined && parsed > field.max) return { value: undefined, error: t("plugins.form.maxNumber", { max: field.max }) };
    return { value: parsed };
  }
  if (field.type === "array<string>") {
    const items = Array.isArray(raw) ? raw.filter((v): v is string => typeof v === "string") : [];
    const cap = Math.min(field.max_items ?? MAX_PLUGIN_ARRAY_ITEMS, MAX_PLUGIN_ARRAY_ITEMS);
    if (field.required && items.length === 0) return { value: items, error: t("plugins.form.requiredArray") };
    if (items.length > cap) return { value: items, error: t("plugins.form.maxItems", { max: cap }) };
    return { value: items };
  }
  const text = String(raw ?? "").trim();
  if (field.required && !text) return { value: text, error: t("plugins.form.requiredField") };
  const err = field.type === "string" ? validateStringField(field, text, t) : undefined;
  return err ? { value: text, error: err } : { value: text };
}

function SecretFieldRow({
  pluginId, field, status, disabled, onSaveSecret, onDeleteSecret,
}: {
  pluginId: string;
  field: PluginConfigField;
  status?: PluginSecretStatus;
  disabled: boolean;
  onSaveSecret: (key: string, value: string) => Promise<void> | void;
  onDeleteSecret: (key: string) => Promise<void> | void;
}) {
  const t = useT();
  const configured = Boolean(status?.configured);
  const [editing, setEditing] = React.useState(!configured);
  const [draft, setDraft] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [err, setErr] = React.useState<string | null>(null);
  const inputId = React.useId();

  React.useEffect(() => {
    if (!configured) setEditing(true);
  }, [configured]);

  const handleSave = async () => {
    const trimmed = draft.trim();
    if (!trimmed || busy || disabled) return;
    setBusy(true); setErr(null);
    try { await onSaveSecret(field.key, trimmed); setEditing(false); }
    catch (error) { setErr(error instanceof Error ? error.message : t("plugins.form.secretSaveFailed")); }
    finally { setDraft(""); setBusy(false); }
  };

  const handleDelete = async () => {
    if (busy || disabled) return;
    setBusy(true); setErr(null);
    try { await onDeleteSecret(field.key); setEditing(true); }
    catch (error) { setErr(error instanceof Error ? error.message : t("plugins.form.secretDeleteFailed")); }
    finally { setDraft(""); setBusy(false); }
  };

  const help = fieldHelp(field);
  return (
    <div
      data-plugin-field={field.key}
      data-plugin-secret-row={`${pluginId}:${field.key}`}
      className="space-y-1.5 rounded-lg border border-border-subtle bg-surface-subtle/40 p-2.5"
    >
      <div className="flex items-center justify-between gap-2">
        <label htmlFor={inputId} className="inline-flex items-center gap-1.5 text-[11.5px] font-medium text-foreground">
          <KeyRound className="size-3 text-muted-foreground" />
          <span>{fieldLabel(field)}</span>
          {field.required && <span className="text-danger-fg">*</span>}
        </label>
        <Badge variant={configured ? "success" : "neutral"}>{configured ? t("plugins.form.secretSaved") : t("plugins.form.secretUnset")}</Badge>
      </div>
      {help && <p className="text-[11px] text-muted-foreground">{help}</p>}
      {configured && !editing ? (
        <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
          <div className="flex items-center gap-2 text-[11px]">
            <span data-plugin-secret-masked={field.key} className="font-mono tracking-widest text-foreground">••••••</span>
            {status?.updated_at && (
              <span className="text-[10.5px] text-muted-foreground">{t("plugins.form.secretUpdated", { date: formatAuthCompactDate(status.updated_at) })}</span>
            )}
          </div>
          <div className="flex items-center gap-1">
            <Button
              type="button" variant="outline" size="xs" disabled={disabled || busy}
              data-plugin-secret-replace={field.key}
              onClick={() => { setDraft(""); setErr(null); setEditing(true); }}
            >
              {t("plugins.form.secretReplace")}
            </Button>
            <Button
              type="button" variant="ghost" size="icon-sm" disabled={disabled || busy}
              aria-label={t("plugins.form.secretDeleteAria", { label: fieldLabel(field) })}
              data-plugin-secret-delete={field.key}
              onClick={() => void handleDelete()}
            >
              <Trash2 className="size-3.5" />
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
          <Input
            id={inputId} type="password" autoComplete="new-password"
            value={draft} disabled={disabled || busy}
            placeholder={field.placeholder || t("plugins.form.secretPlaceholder")}
            data-plugin-secret-input={field.key}
            onChange={(e) => setDraft(e.target.value)}
            className="h-7.5 min-w-[160px] flex-1 font-mono text-[11.5px]"
          />
          <Button
            type="button" variant="outline" size="xs" disabled={disabled || busy || !draft.trim()}
            data-plugin-secret-save={field.key} onClick={() => void handleSave()}
          >
            {t("plugins.form.secretSave")}
          </Button>
          {configured && (
            <Button
              type="button" variant="ghost" size="xs" disabled={busy}
              data-plugin-secret-cancel={field.key}
              onClick={() => { setDraft(""); setErr(null); setEditing(false); }}
            >
              {t("plugins.actions.cancel")}
            </Button>
          )}
        </div>
      )}
      {err && <p role="alert" className="text-[11px] text-danger-fg">{err}</p>}
    </div>
  );
}

function ArrayStringField({
  field, items, disabled, error, onChange,
}: {
  field: PluginConfigField; items: string[]; disabled: boolean; error?: string; onChange: (next: string[]) => void;
}) {
  const t = useT();
  const [entry, setEntry] = React.useState("");
  const cap = Math.min(field.max_items ?? MAX_PLUGIN_ARRAY_ITEMS, MAX_PLUGIN_ARRAY_ITEMS);
  const commit = () => {
    const next = entry.trim();
    if (!next || disabled || items.length >= cap) return;
    if (!items.includes(next)) onChange([...items, next]);
    setEntry("");
  };
  return (
    <div className="space-y-1.5">
      {items.length > 0 && (
        <div className="flex flex-wrap gap-1" data-plugin-array-chips={field.key}>
          {items.map((item) => (
            <span key={item} className="inline-flex h-6 items-center gap-1 rounded-md border border-border bg-surface-subtle px-2 font-mono text-[11px] text-foreground">
              <span>{item}</span>
              <button
                type="button" disabled={disabled} aria-label={t("plugins.form.arrayRemoveAria", { item })}
                data-plugin-array-remove={`${field.key}:${item}`}
                onClick={() => onChange(items.filter((v) => v !== item))}
                className="text-muted-foreground hover:text-foreground disabled:opacity-45"
              >
                <X className="size-3" />
              </button>
            </span>
          ))}
        </div>
      )}
      <div className="flex items-center gap-1.5">
        <Input
          value={entry} disabled={disabled || items.length >= cap}
          placeholder={field.placeholder || t("plugins.form.arrayPlaceholder")} aria-invalid={Boolean(error)}
          data-plugin-array-input={field.key} onChange={(e) => setEntry(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); commit(); } }}
          className="h-7.5 flex-1 font-mono text-[11.5px]"
        />
        <Button type="button" variant="outline" size="xs" disabled={disabled || items.length >= cap || !entry.trim()} data-plugin-array-add={field.key} onClick={commit}>
          <Plus className="size-3" /><span>{t("plugins.form.arrayAdd")}</span>
        </Button>
      </div>
    </div>
  );
}

function PluginFieldControl({
  field, value, disabled, error, onChange,
}: {
  field: PluginConfigField; value: unknown; disabled: boolean; error?: string; onChange: (next: unknown) => void;
}) {
  const inputId = React.useId();
  const help = fieldHelp(field);

  if (field.type === "boolean") {
    const checked = Boolean(value);
    return (
      <div data-plugin-field={field.key} className="flex items-start justify-between gap-3 py-0.5">
        <div className="min-w-0 space-y-0.5">
          <label htmlFor={inputId} className="block cursor-pointer text-[11.5px] font-medium text-foreground">{fieldLabel(field)}</label>
          {help && <p className="text-[11px] text-muted-foreground">{help}</p>}
        </div>
        <button
          id={inputId} type="button" role="switch" aria-checked={checked} aria-label={fieldLabel(field)}
          disabled={disabled} data-plugin-bool-input={field.key} data-state={checked ? "checked" : "unchecked"}
          onClick={() => onChange(!checked)}
          className={cn(
            "relative mt-0.5 inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors outline-none",
            "focus-visible:ring-2 focus-visible:ring-[var(--ring)] disabled:cursor-not-allowed disabled:opacity-45",
            checked ? "border-primary bg-primary" : "border-border-strong bg-surface-subtle",
          )}
        >
          <span aria-hidden="true" className={cn("pointer-events-none block size-3.5 rounded-full bg-surface shadow-xs transition-transform", checked ? "translate-x-4" : "translate-x-0.5")} />
        </button>
      </div>
    );
  }

  const options = field.type === "enum" ? normalizeOptions(field) : [];
  const isMono = field.type === "string" && Boolean(field.format && MONO_FORMATS.has(field.format));
  return (
    <div data-plugin-field={field.key} className="space-y-1">
      <label htmlFor={inputId} className="block text-[11.5px] font-medium text-foreground">
        <span>{fieldLabel(field)}</span>
        {field.required && <span className="ml-0.5 text-danger-fg">*</span>}
      </label>
      {field.type === "string" && (
        <Input
          id={inputId} value={String(value ?? "")} disabled={disabled} placeholder={field.placeholder}
          aria-invalid={Boolean(error)} data-plugin-string-input={field.key}
          onChange={(e) => onChange(e.target.value)}
          className={cn("h-7.5 text-[12px]", isMono && "font-mono text-[11.5px]")}
        />
      )}
      {field.type === "integer" && (
        <Input
          id={inputId} type="number" inputMode="numeric" step={1} min={field.min} max={field.max}
          value={String(value ?? "")} disabled={disabled} placeholder={field.placeholder}
          aria-invalid={Boolean(error)} data-plugin-integer-input={field.key}
          onChange={(e) => onChange(e.target.value)}
          className="h-7.5 font-mono text-[12px] tabular-nums"
        />
      )}
      {field.type === "enum" && options.length <= 3 ? (
        <SegmentedTrack role="radiogroup" aria-label={fieldLabel(field)} data-plugin-enum-segmented={field.key}>
          {options.map((opt) => (
            <SegmentedItem key={opt.value} active={String(value ?? "") === opt.value} disabled={disabled} data-plugin-enum-option={`${field.key}:${opt.value}`} onClick={() => onChange(opt.value)}>
              {opt.label}
            </SegmentedItem>
          ))}
        </SegmentedTrack>
      ) : field.type === "enum" ? (
        <select
          id={inputId} value={String(value ?? "")} disabled={disabled} aria-label={fieldLabel(field)}
          data-plugin-enum-select={field.key} onChange={(e) => onChange(e.target.value)}
          className={cn(AUTH_SELECT_CLS, "w-full")}
        >
          {!field.required && <option value="">—</option>}
          {options.map((opt) => <option key={opt.value} value={opt.value}>{opt.label}</option>)}
        </select>
      ) : null}
      {field.type === "array<string>" && (
        <ArrayStringField field={field} items={Array.isArray(value) ? (value as string[]) : []} disabled={disabled} error={error} onChange={onChange} />
      )}
      {help && <p className="text-[11px] text-muted-foreground">{help}</p>}
      {error && <p role="alert" data-plugin-field-error={field.key} className="text-[11px] text-danger-fg">{error}</p>}
    </div>
  );
}

function SchemaGroupSection({ group, children }: { group: PluginConfigGroup; children: React.ReactNode }) {
  const [open, setOpen] = React.useState(!group.collapsed);
  return (
    <div data-plugin-group={group.id} className="space-y-2 border-t border-border-subtle pt-2.5">
      {group.collapsed ? (
        <>
          <button
            type="button" aria-expanded={open} data-plugin-group-toggle={group.id} onClick={() => setOpen((v) => !v)}
            className="flex w-full items-center justify-between gap-2 text-left text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground hover:text-foreground"
          >
            <span>{group.label}</span>
            <ChevronDown className={cn("size-3.5 transition-transform", open && "rotate-180")} />
          </button>
          <SmoothCollapse open={open}><div className="space-y-2.5 pt-1">{children}</div></SmoothCollapse>
        </>
      ) : (
        <>
          <div className="text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">{group.label}</div>
          {group.description && <p className="text-[11px] text-muted-foreground">{group.description}</p>}
          <div className="space-y-2.5">{children}</div>
        </>
      )}
    </div>
  );
}

export function PluginSchemaForm({
  pluginId, schema, config, secrets, disabled = false, onSaveConfig, onSaveSecret, onDeleteSecret,
}: PluginSchemaFormProps) {
  const t = useT();
  const fields = React.useMemo(() => (schema.fields ?? []).slice(0, MAX_PLUGIN_SCHEMA_FIELDS), [schema.fields]);
  const nonSecretFields = React.useMemo(() => fields.filter((f) => !isSecretField(f)), [fields]);
  const [draft, setDraft] = React.useState<Record<string, unknown>>(() => buildInitialDraft(fields, config));
  const [errors, setErrors] = React.useState<Record<string, string>>({});
  const [saving, setSaving] = React.useState(false);
  const [submitError, setSubmitError] = React.useState<string | null>(null);

  React.useEffect(() => {
    setDraft(buildInitialDraft(fields, config));
    setErrors({});
    setSubmitError(null);
  }, [fields, config]);

  const setFieldValue = (key: string, value: unknown) => {
    setDraft((prev) => ({ ...prev, [key]: value }));
    setErrors((prev) => {
      if (!prev[key]) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (disabled || saving || nonSecretFields.length === 0) return;
    const nextErrors: Record<string, string> = {};
    const payload: Record<string, unknown> = {};
    for (const field of nonSecretFields) {
      const checked = validateNonSecretField(field, draft[field.key], t);
      if (checked.error) nextErrors[field.key] = checked.error;
      else if (checked.value !== undefined) payload[field.key] = checked.value;
    }
    if (Object.keys(nextErrors).length > 0) { setErrors(nextErrors); return; }
    setSaving(true);
    setSubmitError(null);
    try {
      await onSaveConfig(payload);
    } catch (error) {
      setSubmitError(error instanceof Error ? error.message : t("plugins.form.saveConfigFailed"));
    } finally {
      setSaving(false);
    }
  };

  const renderField = (field: PluginConfigField) =>
    isSecretField(field) ? (
      <SecretFieldRow key={field.key} pluginId={pluginId} field={field} status={secrets[field.key]} disabled={disabled} onSaveSecret={onSaveSecret} onDeleteSecret={onDeleteSecret} />
    ) : (
      <PluginFieldControl key={field.key} field={field} value={draft[field.key]} disabled={disabled || saving} error={errors[field.key]} onChange={(val) => setFieldValue(field.key, val)} />
    );

  const declaredGroups = schema.groups ?? [];
  const declaredIds = new Set(declaredGroups.map((g) => g.id));
  const ungrouped = fields.filter((f) => !f.group || !declaredIds.has(f.group));

  return (
    <form noValidate onSubmit={(e) => void handleSubmit(e)} data-plugin-schema-form={pluginId} className="space-y-3">
      {ungrouped.length > 0 && <div className="space-y-2.5">{ungrouped.map(renderField)}</div>}
      {declaredGroups.map((group) => {
        const groupFields = fields.filter((f) => f.group === group.id);
        return groupFields.length > 0 ? <SchemaGroupSection key={group.id} group={group}>{groupFields.map(renderField)}</SchemaGroupSection> : null;
      })}
      {submitError && <p role="alert" className="text-[11px] text-danger-fg">{submitError}</p>}
      {nonSecretFields.length > 0 && (
        <div className="flex justify-end pt-1">
          <Button type="submit" variant="primary" size="xs" disabled={disabled || saving} data-plugin-config-save={pluginId}>
            {saving ? t("plugins.form.savingConfig") : t("plugins.form.saveConfig")}
          </Button>
        </div>
      )}
    </form>
  );
}

import * as React from "react";
import {
  isSafePluginImageURL,
  normalizePluginUICard,
  type PluginBadgeTone,
  type PluginUICard,
  type UICardBlock,
} from "@/api/desk/plugin-cards";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface PluginCardRendererProps {
  card: PluginUICard;
  onExecuteAction?: (
    pluginId: string,
    actionId: string,
  ) => void | Promise<void>;
  disabled?: boolean;
  className?: string;
}

const BADGE_TONE_VARIANT: Record<
  PluginBadgeTone,
  NonNullable<BadgeProps["variant"]>
> = {
  neutral: "neutral",
  info: "info",
  success: "success",
  warn: "warning",
  danger: "danger",
};

interface ActionButtonBlockProps {
  pluginId: string;
  block: UICardBlock;
  blockKey: string;
  pendingConfirm: boolean;
  busy: boolean;
  disabled: boolean;
  onRequestConfirm: (blockKey: string) => void;
  onCancelConfirm: () => void;
  onExecute: (pluginId: string, actionId: string) => void;
}

function ActionButtonBlock({
  pluginId,
  block,
  blockKey,
  pendingConfirm,
  busy,
  disabled,
  onRequestConfirm,
  onCancelConfirm,
  onExecute,
}: ActionButtonBlockProps) {
  const t = useT();
  const actionId = block.action_id ?? "";
  const label = block.label ?? "";
  if (!actionId || !label) return null;

  const isDisabled = disabled || busy;

  if (block.confirm_required && pendingConfirm) {
    return (
      <div
        data-plugin-block="action_button"
        data-plugin-action-confirm-row={actionId}
        className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border-subtle bg-surface-subtle/70 px-2.5 py-1.5"
      >
        <span className="min-w-0 truncate text-[11px] font-medium text-foreground">
          {label}
        </span>
        <div className="flex shrink-0 items-center gap-1.5">
          <Button
            type="button"
            variant="primary"
            size="xs"
            disabled={isDisabled}
            data-plugin-action-confirm={actionId}
            onClick={() => {
              onCancelConfirm();
              onExecute(pluginId, actionId);
            }}
          >
            {t("plugins.actions.confirm")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={isDisabled}
            data-plugin-action-cancel={actionId}
            onClick={onCancelConfirm}
          >
            {t("plugins.actions.cancel")}
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div data-plugin-block="action_button" className="flex items-center">
      <Button
        type="button"
        variant="outline"
        size="xs"
        disabled={isDisabled}
        data-plugin-action-button={actionId}
        onClick={() => {
          if (block.confirm_required) {
            onRequestConfirm(blockKey);
            return;
          }
          onExecute(pluginId, actionId);
        }}
      >
        {label}
      </Button>
    </div>
  );
}

function renderStaticBlock(
  block: UICardBlock,
  blockKey: string,
): React.ReactNode {
  switch (block.type) {
    case "key_value":
      return (
        <div
          key={blockKey}
          data-plugin-block="key_value"
          className="flex items-baseline justify-between gap-3 text-[11.5px]"
        >
          <span className="shrink-0 text-muted-foreground">{block.label}</span>
          <span className="min-w-0 truncate font-mono text-[11px] text-foreground tabular-nums">
            {block.value}
          </span>
        </div>
      );

    case "badge": {
      const variant = BADGE_TONE_VARIANT[block.tone ?? "neutral"] ?? "neutral";
      if (block.label && block.value) {
        return (
          <div
            key={blockKey}
            data-plugin-block="badge"
            className="flex items-center justify-between gap-2 text-[11.5px]"
          >
            <span className="text-muted-foreground">{block.label}</span>
            <Badge
              variant={variant}
              data-plugin-badge-tone={block.tone ?? "neutral"}
            >
              {block.value}
            </Badge>
          </div>
        );
      }
      return (
        <div
          key={blockKey}
          data-plugin-block="badge"
          className="flex items-center"
        >
          <Badge
            variant={variant}
            data-plugin-badge-tone={block.tone ?? "neutral"}
          >
            {block.value ?? block.label}
          </Badge>
        </div>
      );
    }

    case "text":
      return (
        <div key={blockKey} data-plugin-block="text" className="space-y-0.5">
          {block.label && (
            <div className="text-[11px] font-medium text-muted-foreground">
              {block.label}
            </div>
          )}
          <p className="whitespace-pre-wrap break-words text-[11.5px] leading-relaxed text-foreground-secondary">
            {block.value}
          </p>
        </div>
      );

    case "image_ref": {
      if (!block.image_url || !isSafePluginImageURL(block.image_url)) {
        return null;
      }
      return (
        <figure
          key={blockKey}
          data-plugin-block="image_ref"
          className="space-y-1"
        >
          <img
            src={block.image_url}
            alt={block.alt_text ?? block.label ?? ""}
            loading="lazy"
            className="max-h-56 w-full rounded-lg border border-border-subtle bg-surface-subtle object-contain"
          />
          {block.label && (
            <figcaption className="text-[10.5px] text-muted-foreground">
              {block.label}
            </figcaption>
          )}
        </figure>
      );
    }

    default:
      return null;
  }
}

export function PluginCardRenderer({
  card,
  onExecuteAction,
  disabled = false,
  className,
}: PluginCardRendererProps) {
  const normalized = React.useMemo(() => normalizePluginUICard(card), [card]);
  const [pendingConfirmKey, setPendingConfirmKey] = React.useState<
    string | null
  >(null);
  const [busyActionId, setBusyActionId] = React.useState<string | null>(null);

  const handleExecute = React.useCallback(
    (pluginId: string, actionId: string) => {
      if (!onExecuteAction || disabled || busyActionId) return;
      const result = onExecuteAction(pluginId, actionId);
      if (result && typeof (result as Promise<void>).finally === "function") {
        setBusyActionId(actionId);
        void (result as Promise<void>).finally(() => {
          setBusyActionId((cur) => (cur === actionId ? null : cur));
        });
      }
    },
    [onExecuteAction, disabled, busyActionId],
  );

  if (!normalized) return null;

  return (
    <article
      data-plugin-ui-card={normalized.plugin_id}
      data-plugin-ui-surface={normalized.surface}
      className={cn(
        "space-y-2 rounded-xl border border-border bg-surface px-3.5 py-2.5",
        className,
      )}
    >
      <header className="space-y-0.5">
        <div className="flex items-baseline justify-between gap-2">
          <h4 className="min-w-0 truncate text-[12.5px] font-semibold text-foreground">
            {normalized.title}
          </h4>
          <span className="shrink-0 font-mono text-[10px] text-muted-foreground">
            {normalized.plugin_id}
          </span>
        </div>
        {normalized.subtitle && (
          <p className="text-[11px] leading-snug text-muted-foreground">
            {normalized.subtitle}
          </p>
        )}
      </header>

      {normalized.blocks.length > 0 && (
        <div className="space-y-2 border-t border-border-subtle pt-2">
          {normalized.blocks.map((block, index) => {
            const blockKey = `${block.type}-${index}`;
            if (block.type === "action_button") {
              return (
                <ActionButtonBlock
                  key={blockKey}
                  pluginId={normalized.plugin_id}
                  block={block}
                  blockKey={blockKey}
                  pendingConfirm={pendingConfirmKey === blockKey}
                  busy={busyActionId !== null}
                  disabled={disabled}
                  onRequestConfirm={setPendingConfirmKey}
                  onCancelConfirm={() => setPendingConfirmKey(null)}
                  onExecute={handleExecute}
                />
              );
            }
            return renderStaticBlock(block, blockKey);
          })}
        </div>
      )}
    </article>
  );
}

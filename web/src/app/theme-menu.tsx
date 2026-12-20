import * as React from "react";
import { Check, Monitor, Palette } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import {
  DARK_THEME_PRESETS,
  LIGHT_THEME_PRESETS,
  type ThemePreference,
  type ThemePreset,
} from "./theme";

export interface ThemeMenuProps {
  preference: ThemePreference;
  activePreset: ThemePreset;
  systemPreset?: ThemePreset;
  onSelect: (preference: ThemePreference) => void;
  className?: string;
}

function ThemeSwatch({
  swatches,
  active,
}: {
  swatches: [string, string, string];
  active: boolean;
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "grid h-4 w-6 shrink-0 grid-cols-3 overflow-hidden rounded-[5px] border transition-colors",
        active
          ? "border-foreground/50 shadow-[0_0_0_1px_var(--ring)]"
          : "border-border-strong/70",
      )}
    >
      <span style={{ backgroundColor: swatches[0] }} />
      <span style={{ backgroundColor: swatches[1] }} />
      <span style={{ backgroundColor: swatches[2] }} />
    </span>
  );
}

function ThemePresetGroup({
  label,
  presets,
  preference,
  onSelect,
}: {
  label: string;
  presets: readonly ThemePreset[];
  preference: ThemePreference;
  onSelect: (preference: ThemePreference) => void;
}) {
  const t = useT();
  return (
    <MenuGroup>
      <MenuGroupLabel>{label}</MenuGroupLabel>
      {presets.map((preset) => {
        const selected = preference === preset.id;
        const presetLabel = t(`theme.preset.${preset.id}.label` as MessageKey);
        const presetDesc = t(`theme.preset.${preset.id}.description` as MessageKey);
        return (
          <MenuItem
            key={preset.id}
            data-theme-option={preset.id}
            data-selected={selected ? "true" : "false"}
            onClick={() => onSelect(preset.id)}
            className={cn(
              "py-1.5",
              selected && "bg-surface-subtle/80 text-foreground dark:bg-surface-hover/50",
            )}
          >
            <ThemeSwatch swatches={preset.swatches} active={selected} />
            <span className="flex min-w-0 flex-1 flex-col">
              <span className="truncate text-[12px] font-medium leading-4 text-foreground">
                {presetLabel}
              </span>
              <span className="truncate text-[10.5px] leading-3.5 text-muted-foreground">
                {presetDesc}
              </span>
            </span>
            <span className="flex size-3.5 shrink-0 items-center justify-center">
              {selected && <Check className="size-3.5 text-foreground" />}
            </span>
          </MenuItem>
        );
      })}
    </MenuGroup>
  );
}

export function ThemeMenuBody({
  preference,
  activePreset,
  systemPreset,
  onSelect,
}: Omit<ThemeMenuProps, "className">) {
  const t = useT();
  const isSystem = preference === "system";
  const resolvedSystemPreset = systemPreset ?? activePreset;
  const resolvedSystemLabel = t(
    `theme.preset.${resolvedSystemPreset.id}.label` as MessageKey,
  );

  return (
    <>
      <MenuItem
        data-theme-option="system"
        data-selected={isSystem ? "true" : "false"}
        onClick={() => onSelect("system")}
        className={cn(
          "py-1.5",
          isSystem && "bg-surface-subtle/80 text-foreground dark:bg-surface-hover/50",
        )}
      >
        <span
          aria-hidden="true"
          className={cn(
            "flex h-4 w-6 shrink-0 items-center justify-center rounded-[5px] border bg-surface-subtle/80",
            isSystem ? "border-foreground/50" : "border-border-strong/70",
          )}
        >
          <Monitor className="size-3 text-muted-foreground" />
        </span>
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="truncate text-[12px] font-medium leading-4 text-foreground">
            {t("theme.system")}
          </span>
          <span className="truncate text-[10.5px] leading-3.5 text-muted-foreground">
            {t("theme.systemHint", { label: resolvedSystemLabel })}
          </span>
        </span>
        <span className="flex size-3.5 shrink-0 items-center justify-center">
          {isSystem && <Check className="size-3.5 text-foreground" />}
        </span>
      </MenuItem>

      <MenuSeparator />

      <ThemePresetGroup
        label={t("theme.lightGroup")}
        presets={LIGHT_THEME_PRESETS}
        preference={preference}
        onSelect={onSelect}
      />

      <MenuSeparator />

      <ThemePresetGroup
        label={t("theme.darkGroup")}
        presets={DARK_THEME_PRESETS}
        preference={preference}
        onSelect={onSelect}
      />
    </>
  );
}

export function ThemeMenu({
  preference,
  activePreset,
  systemPreset,
  onSelect,
  className,
}: ThemeMenuProps) {
  const t = useT();
  const [menuOpen, setMenuOpen] = React.useState(false);
  const [suppressTooltip, setSuppressTooltip] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement | null>(null);
  const activeLabel = t(`theme.preset.${activePreset.id}.label` as MessageKey);
  const handleOpenChange = (next: boolean) => {
    setMenuOpen(next);
    if (!next) {
      setSuppressTooltip(true);
      requestAnimationFrame(() => {
        triggerRef.current?.blur();
      });
    }
  };
  return (
    <Menu open={menuOpen} onOpenChange={handleOpenChange}>
      <Tooltip
        content={t("theme.tooltip", { label: activeLabel })}
        disabled={menuOpen || suppressTooltip}
      >
        <MenuTrigger
          render={
            <Button
              ref={triggerRef}
              variant="ghost"
              size="icon-sm"
              aria-label={t("theme.menuAriaLabel")}
              data-theme-menu-trigger="true"
              data-active-theme={activePreset.id}
              onPointerEnter={() => setSuppressTooltip(false)}
              className={cn(
                "relative hidden sm:inline-flex active:scale-[0.95]",
                className,
              )}
            >
              <Palette className="size-3.5" />
              <span
                aria-hidden="true"
                className="absolute right-1 bottom-1 size-1.5 rounded-full ring-1 ring-surface"
                style={{ backgroundColor: activePreset.swatches[2] }}
              />
            </Button>
          }
        />
      </Tooltip>
      <MenuContent align="end" className="w-[252px]">
        <ScrollFade
          fadeSize={16}
          className="max-h-[min(75vh,480px)] overflow-y-auto overscroll-contain"
        >
          <ThemeMenuBody
            preference={preference}
            activePreset={activePreset}
            systemPreset={systemPreset}
            onSelect={onSelect}
          />
        </ScrollFade>
      </MenuContent>
    </Menu>
  );
}

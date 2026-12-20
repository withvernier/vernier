import * as React from "react";
import { Check, Globe } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuTrigger,
} from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import {
  BUNDLED_LOCALES,
  getLocaleMetadata,
  type Locale,
  useLocale,
  useT,
} from "@/lib/i18n";

export interface LocaleMenuProps {
  className?: string;
  onSelect?: (locale: Locale) => void;
}

export function LocaleMenuBody({
  activeLocale,
  onSelect,
}: {
  activeLocale: Locale;
  onSelect: (locale: Locale) => void;
}) {
  const t = useT();
  return (
    <MenuGroup>
      <MenuGroupLabel>{t("locale.activeGroup")}</MenuGroupLabel>
      {BUNDLED_LOCALES.map((item) => {
        const selected = activeLocale === item.code;
        return (
          <MenuItem
            key={item.code}
            data-locale-option={item.code}
            data-selected={selected ? "true" : "false"}
            onClick={() => onSelect(item.code)}
            className={cn(
              "py-1.5",
              selected &&
                "bg-surface-subtle/80 text-foreground dark:bg-surface-hover/50",
            )}
          >
            <span className="inline-flex h-4 w-6 shrink-0 items-center justify-center rounded-[5px] border border-border-strong/70 bg-surface-subtle/80 font-mono text-[9.5px] font-semibold text-foreground-secondary">
              {item.shortLabel}
            </span>
            <span className="flex min-w-0 flex-1 flex-col">
              <span className="truncate text-[12px] font-medium leading-4 text-foreground">
                {item.nativeName}
              </span>
              {item.englishName !== item.nativeName && (
                <span className="truncate text-[10.5px] leading-3.5 text-muted-foreground">
                  {item.englishName}
                </span>
              )}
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

export function LocaleMenu({ className, onSelect }: LocaleMenuProps) {
  const [locale, setLocale] = useLocale();
  const [menuOpen, setMenuOpen] = React.useState(false);
  const [suppressTooltip, setSuppressTooltip] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement | null>(null);
  const t = useT();
  const meta = getLocaleMetadata(locale);
  const handleSelect = (next: Locale) => {
    setLocale(next);
    onSelect?.(next);
  };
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
        content={t("locale.tooltip", { name: meta.nativeName })}
        disabled={menuOpen || suppressTooltip}
      >
        <MenuTrigger
          render={
            <Button
              ref={triggerRef}
              variant="ghost"
              size="xs"
              aria-label={t("locale.menuAriaLabel")}
              data-locale-menu-trigger="true"
              data-active-locale={locale}
              onPointerEnter={() => setSuppressTooltip(false)}
              className={cn(
                "hidden sm:inline-flex gap-1 px-1.5 active:scale-[0.95]",
                className,
              )}
            >
              <Globe className="size-3.5" />
              <span className="font-mono text-[10px] font-semibold tracking-tight">
                {meta.shortLabel}
              </span>
            </Button>
          }
        />
      </Tooltip>
      <MenuContent align="end" className="w-[196px]">
        <LocaleMenuBody activeLocale={locale} onSelect={handleSelect} />
      </MenuContent>
    </Menu>
  );
}

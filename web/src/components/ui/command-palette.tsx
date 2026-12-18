import * as React from "react";
import { Command } from "cmdk";
import { Search } from "lucide-react";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/cn";
import { useScrollFadeRef } from "@/lib/use-scroll-fade";

export interface CommandAction {
  id: string;
  group: string;
  label: string;
  hint?: string;
  shortcut?: string;
  icon?: React.ReactNode;
  onSelect: () => void;
}

export function CommandPalettePanel({
  actions,
  onClose,
  frameless = false,
  className,
}: {
  actions: CommandAction[];
  onClose: () => void;
  frameless?: boolean;
  className?: string;
}) {
  const listScrollRef = useScrollFadeRef<HTMLDivElement>("y", {
    fadeSize: frameless ? 36 : 20,
  });

  const groups = React.useMemo(() => {
    const map = new Map<string, CommandAction[]>();
    for (const action of actions) {
      const list = map.get(action.group) ?? [];
      list.push(action);
      map.set(action.group, list);
    }
    return Array.from(map.entries());
  }, [actions]);

  return (
    <Command
      data-slot="command-palette"
      className={cn(
        "flex flex-col",
        frameless ? "gap-3" : "overflow-hidden",
        className,
      )}
      loop
    >
      <div
        className={cn(
          "flex items-center gap-2.5 px-4 py-3",
          frameless
            ? "rounded-2xl border border-border-strong/85 bg-surface/95 shadow-[0_14px_38px_-14px_oklch(0_0_0/18%)] dark:shadow-[0_16px_42px_-12px_oklch(0_0_0/65%)]"
            : "border-b border-border-subtle",
        )}
      >
        <Search className="size-4 shrink-0 text-muted-foreground" />
        <Command.Input
          autoFocus
          placeholder="Перейти к задаче, спецификации, C4 или выполнить действие…"
          className="w-full bg-transparent text-[14px] text-foreground placeholder:text-muted-foreground/75 outline-none"
        />
        <Kbd>Esc</Kbd>
      </div>

      <Command.List
        ref={listScrollRef}
        className={cn(
          "overflow-y-auto no-scrollbar",
          frameless
            ? "max-h-[min(62vh,500px)] [&_[cmdk-list-sizer]]:space-y-3 [&_[cmdk-list-sizer]]:py-1 [&_[cmdk-list-sizer]]:pb-5"
            : "max-h-[min(56vh,420px)] p-1.5",
        )}
      >
        <Command.Empty
          className={cn(
            "py-10 text-center text-[13px] text-muted-foreground",
            frameless &&
              "rounded-2xl border border-dashed border-border-strong/70 bg-surface/80",
          )}
        >
          Ничего не найдено
        </Command.Empty>

        {groups.map(([group, items]) => (
          <CommandPaletteGroup
            key={group}
            group={group}
            items={items}
            frameless={frameless}
            onClose={onClose}
          />
        ))}
      </Command.List>

      <div
        className={cn(
          "flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground",
          frameless
            ? "px-2 pt-0.5"
            : "border-t border-border-subtle bg-surface-subtle/50 px-4 py-2",
        )}
      >
        <span className="flex flex-wrap items-center gap-2.5">
          <span className="inline-flex items-center gap-1">
            <Kbd>↑</Kbd>
            <Kbd>↓</Kbd>
            <span>навигация</span>
          </span>
          <span className="text-border-strong" aria-hidden="true">
            ·
          </span>
          <span className="inline-flex items-center gap-1">
            <Kbd>↵</Kbd>
            <span>открыть</span>
          </span>
          <span className="text-border-strong" aria-hidden="true">
            ·
          </span>
          <span className="inline-flex items-center gap-1">
            <Kbd>Esc</Kbd>
            <span>закрыть</span>
          </span>
        </span>
        <span className="font-mono text-[10.5px] text-muted-foreground/80">
          Vernier
        </span>
      </div>
    </Command>
  );
}

function CommandPaletteGroup({
  group,
  items,
  frameless,
  onClose,
}: {
  group: string;
  items: CommandAction[];
  frameless: boolean;
  onClose: () => void;
}) {
  return (
    <Command.Group
      heading={group}
      className={cn(
        frameless
          ? "rounded-2xl border border-border/85 bg-surface/92 p-1.5 shadow-[0_8px_28px_-14px_oklch(0_0_0/12%)] dark:shadow-[0_10px_30px_-12px_oklch(0_0_0/55%)]"
          : "mb-1 last:mb-0",
        "[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:pt-1.5 [&_[cmdk-group-heading]]:pb-1",
        "[&_[cmdk-group-heading]]:text-[10.5px] [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:uppercase [&_[cmdk-group-heading]]:tracking-[0.06em] [&_[cmdk-group-heading]]:text-muted-foreground",
      )}
    >
      {items.map((item) => (
        <Command.Item
          key={item.id}
          value={`${item.label} ${item.hint ?? ""} ${item.group}`}
          onSelect={() => {
            onClose();
            item.onSelect();
          }}
          className={cn(
            "group/cmd flex items-center justify-between gap-3 rounded-xl px-2.5 py-2 text-[13px] text-foreground-secondary",
            "cursor-pointer select-none outline-none transition-colors duration-100",
            "data-[selected=true]:bg-surface-subtle data-[selected=true]:text-foreground",
          )}
        >
          <span className="flex min-w-0 items-center gap-2.5">
            {item.icon && (
              <span className="shrink-0 text-muted-foreground transition-colors group-data-[selected=true]/cmd:text-foreground [&_svg]:size-3.5">
                {item.icon}
              </span>
            )}
            <span className="truncate font-medium">{item.label}</span>
            {item.hint && (
              <span className="truncate font-mono text-[11.5px] text-muted-foreground">
                {item.hint}
              </span>
            )}
          </span>
          {item.shortcut && <Kbd>{item.shortcut}</Kbd>}
        </Command.Item>
      ))}
    </Command.Group>
  );
}

export function CommandPalette({
  open,
  onOpenChange,
  actions,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  actions: CommandAction[];
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        hideClose
        data-slot="command-palette"
        className="top-[40%] w-[min(92vw,580px)] overflow-hidden p-0"
      >
        <CommandPalettePanel
          actions={actions}
          onClose={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  );
}

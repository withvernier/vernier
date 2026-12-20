import * as React from "react";
import { Menu as BaseMenu } from "@base-ui/react/menu";
import { cn } from "@/lib/cn";

export const Menu = BaseMenu.Root;
export const MenuTrigger = BaseMenu.Trigger;
export const MenuGroup = BaseMenu.Group;

export function MenuGroupLabel({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseMenu.GroupLabel>) {
  return (
    <BaseMenu.GroupLabel
      data-slot="menu-group-label"
      className={cn(
        "px-2.5 pt-1 pb-0.5 text-[10px] font-semibold uppercase tracking-[0.06em] text-muted-foreground select-none",
        className,
      )}
      {...props}
    />
  );
}

export function MenuContent({
  className,
  sideOffset = 6,
  align = "start",
  children,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseMenu.Popup> & {
  sideOffset?: number;
  align?: "start" | "center" | "end";
}) {
  return (
    <BaseMenu.Portal>
      <BaseMenu.Positioner
        data-slot="menu-positioner"
        sideOffset={sideOffset}
        align={align}
        collisionPadding={12}
        className="z-50 outline-none"
      >
        <BaseMenu.Popup
          data-slot="menu-content"
          className={cn(
            "min-w-[196px] origin-[var(--transform-origin)] rounded-xl border border-border-strong/70 bg-surface/95 backdrop-blur-md p-1 text-foreground outline-none",
            "shadow-[0_10px_28px_-6px_oklch(0_0_0/18%),0_2px_8px_-2px_oklch(0_0_0/8%)]",
            "dark:border-border-strong dark:bg-surface-subtle/95 dark:shadow-[0_16px_40px_-8px_oklch(0_0_0/58%),inset_0_1px_0_oklch(1_0_0/8%)]",
            "transition-[opacity,scale,transform] duration-150 ease-[cubic-bezier(0.22,1,0.36,1)]",
            "data-[starting-style]:opacity-0 data-[starting-style]:scale-[0.96]",
            "data-[ending-style]:opacity-0 data-[ending-style]:scale-[0.97]",
            className,
          )}
          {...props}
        >
          {children}
        </BaseMenu.Popup>
      </BaseMenu.Positioner>
    </BaseMenu.Portal>
  );
}

export function MenuItem({
  className,
  variant = "default",
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseMenu.Item> & {
  variant?: "default" | "destructive";
}) {
  return (
    <BaseMenu.Item
      data-slot="menu-item"
      data-variant={variant}
      className={cn(
        "flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-[12.5px] font-medium leading-4",
        "cursor-pointer select-none outline-none transition-colors duration-100",
        "data-[disabled]:pointer-events-none data-[disabled]:opacity-45",
        "[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3.5",
        variant === "destructive"
          ? "text-danger-fg data-[highlighted]:bg-danger-bg [&_svg]:text-danger-fg"
          : "text-foreground-secondary data-[highlighted]:bg-surface-hover data-[highlighted]:text-foreground [&_svg]:text-muted-foreground data-[highlighted]:[&_svg]:text-foreground",
        className,
      )}
      {...props}
    />
  );
}

export function MenuSeparator({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseMenu.Separator>) {
  return (
    <BaseMenu.Separator
      data-slot="menu-separator"
      className={cn("my-1 mx-1 h-px bg-border-subtle", className)}
      {...props}
    />
  );
}

import { Popover as BasePopover } from "@base-ui/react/popover";
import type * as React from "react";
import { cn } from "@/lib/cn";

export const Popover = BasePopover.Root;
export const PopoverTrigger = BasePopover.Trigger;
export const PopoverPortal = BasePopover.Portal;

export function PopoverContent({
  className,
  positionerClassName,
  side = "bottom",
  align = "end",
  sideOffset = 6,
  collisionPadding = 12,
  children,
  ...props
}: React.ComponentPropsWithoutRef<typeof BasePopover.Popup> & {
  positionerClassName?: string;
  side?: React.ComponentPropsWithoutRef<typeof BasePopover.Positioner>["side"];
  align?: React.ComponentPropsWithoutRef<typeof BasePopover.Positioner>["align"];
  sideOffset?: number;
  collisionPadding?: number;
}) {
  return (
    <BasePopover.Portal>
      <BasePopover.Positioner
        data-slot="popover-positioner"
        side={side}
        align={align}
        sideOffset={sideOffset}
        collisionPadding={collisionPadding}
        className={cn("z-50 outline-none", positionerClassName)}
      >
        <BasePopover.Popup
          data-slot="popover-content"
          className={cn(
            "origin-[var(--transform-origin)] rounded-xl border border-border bg-surface p-3 text-foreground outline-none",
            "shadow-[0_12px_32px_-8px_oklch(0_0_0/18%),0_2px_10px_-2px_oklch(0_0_0/8%)]",
            "dark:shadow-[0_16px_40px_-8px_oklch(0_0_0/65%),inset_0_1px_0_oklch(1_0_0/6%)]",
            "transition-[opacity,scale,transform] duration-150 ease-[var(--ease-silk)]",
            "data-[starting-style]:opacity-0 data-[starting-style]:scale-[0.96]",
            "data-[ending-style]:opacity-0 data-[ending-style]:scale-[0.97]",
            className,
          )}
          {...props}
        >
          {children}
        </BasePopover.Popup>
      </BasePopover.Positioner>
    </BasePopover.Portal>
  );
}

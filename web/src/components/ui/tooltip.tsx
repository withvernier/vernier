import * as React from "react";
import { Tooltip as BaseTooltip } from "@base-ui/react/tooltip";
import { cn } from "@/lib/cn";

export function TooltipProvider({
  delay = 280,
  closeDelay = 0,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseTooltip.Provider>) {
  return <BaseTooltip.Provider delay={delay} closeDelay={closeDelay} {...props} />;
}

/**
 * Cursor-anchored Quiet Luxury tooltip:
 * - Tracks mouse cursor (`trackCursorAxis="both"`) and places cleanly below the pointer (`side="bottom"`, `sideOffset=14`)
 *   so tooltips on top-bar controls never clip off the top edge and wide elements show tips right at the cursor.
 * - Falls back automatically to the trigger element on keyboard focus and flips cleanly inside viewport (`collisionPadding=12`).
 */
export function Tooltip({
  content,
  children,
  side = "bottom",
  sideOffset = 14,
  trackCursorAxis = "both",
  disabled = false,
  className,
}: {
  content: React.ReactNode;
  children: React.ReactElement;
  side?: "top" | "bottom" | "left" | "right";
  sideOffset?: number;
  trackCursorAxis?: "none" | "x" | "y" | "both";
  disabled?: boolean;
  className?: string;
}) {
  const [open, setOpen] = React.useState(false);

  React.useEffect(() => {
    if (disabled) setOpen(false);
  }, [disabled]);

  return (
    <BaseTooltip.Root
      trackCursorAxis={trackCursorAxis}
      disabled={disabled}
      open={disabled ? false : open}
      onOpenChange={(next) => setOpen(disabled ? false : next)}
    >
      <BaseTooltip.Trigger render={children} />
      <BaseTooltip.Portal>
        <BaseTooltip.Positioner
          side={side}
          sideOffset={sideOffset}
          collisionPadding={12}
          className="z-50 pointer-events-none"
        >
          <BaseTooltip.Popup
            data-slot="tooltip-content"
            className={cn(
              "origin-[var(--transform-origin)] inline-flex max-w-[280px] items-center gap-1.5 rounded-lg",
              "border border-border-strong/75 bg-surface/95 backdrop-blur-md px-2.5 py-1 text-[11.5px] font-medium leading-4 text-foreground",
              "shadow-[0_8px_24px_-6px_oklch(0_0_0/18%),0_2px_6px_-2px_oklch(0_0_0/8%)]",
              "dark:border-white/[0.14] dark:bg-surface-subtle/96 dark:shadow-[0_12px_30px_-6px_oklch(0_0_0/56%),inset_0_1px_0_oklch(1_0_0/8%)]",
              "transition-[opacity,scale] duration-140 ease-[cubic-bezier(0.22,1,0.36,1)]",
              "data-[starting-style]:opacity-0 data-[starting-style]:scale-95",
              "data-[ending-style]:opacity-0 data-[ending-style]:scale-95",
              className,
            )}
          >
            {content}
          </BaseTooltip.Popup>
        </BaseTooltip.Positioner>
      </BaseTooltip.Portal>
    </BaseTooltip.Root>
  );
}

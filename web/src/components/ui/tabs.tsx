import * as React from "react";
import { Tabs as BaseTabs } from "@base-ui/react/tabs";
import { cn } from "@/lib/cn";

type TabsVariant = "pill" | "underline";

const TabsVariantContext = React.createContext<TabsVariant>("pill");

export const Tabs = BaseTabs.Root;

export function TabsList({
  className,
  variant = "pill",
  children,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseTabs.List> & {
  variant?: TabsVariant;
}) {
  return (
    <TabsVariantContext.Provider value={variant}>
      <BaseTabs.List
        data-slot="tabs-list"
        data-variant={variant}
        className={cn(
          "relative isolate inline-flex items-center select-none",
          variant === "pill"
            ? "h-7 gap-0.5 rounded-lg border border-border/70 bg-surface-subtle p-0.5 dark:bg-black/24 dark:border-white/[0.08]"
            : "gap-5 border-b border-border-subtle",
          className,
        )}
        {...props}
      >
        <BaseTabs.Indicator
          data-slot="tabs-indicator"
          className={cn(
            "pointer-events-none absolute left-0 z-0",
            "[transform:translateX(var(--active-tab-left))] w-[var(--active-tab-width)]",
            "transition-[transform,width] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]",
            variant === "pill"
              ? "top-0.5 bottom-0.5 rounded-[6px] bg-surface shadow-xs ring-1 ring-border-subtle/70 dark:bg-white/[0.11] dark:ring-white/[0.08]"
              : "bottom-0 h-[2px] rounded-full bg-foreground",
          )}
        />
        {children}
      </BaseTabs.List>
    </TabsVariantContext.Provider>
  );
}

export function TabsTab({
  className,
  variant: variantProp,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseTabs.Tab> & {
  variant?: TabsVariant;
}) {
  const inheritedVariant = React.useContext(TabsVariantContext);
  const variant = variantProp ?? inheritedVariant;

  return (
    <BaseTabs.Tab
      data-slot="tabs-tab"
      data-variant={variant}
      className={cn(
        "relative z-10 inline-flex items-center justify-center gap-1.5 whitespace-nowrap text-xs font-medium tracking-[-0.005em]",
        "cursor-pointer select-none outline-none transition-colors duration-150",
        "text-muted-foreground hover:text-foreground data-[active]:text-foreground",
        "focus-visible:ring-2 focus-visible:ring-[var(--ring)] focus-visible:ring-offset-1 focus-visible:ring-offset-surface",
        "disabled:pointer-events-none disabled:opacity-45",
        "[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3",
        variant === "pill" ? "h-6 rounded-[6px] px-2.5 py-0" : "rounded-sm pb-2.5 pt-1",
        className,
      )}
      {...props}
    />
  );
}

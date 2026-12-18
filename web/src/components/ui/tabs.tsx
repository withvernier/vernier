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
            ? "gap-0.5 rounded-lg border border-border-subtle bg-surface-subtle p-0.5 shadow-[inset_0_1px_1.5px_oklch(0_0_0/3%)] dark:bg-black/24 dark:border-white/[0.07] dark:shadow-[inset_0_1px_2px_oklch(0_0_0/35%)]"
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
              ? "top-0.5 bottom-0.5 rounded-[6px] bg-surface shadow-[0_1px_2px_oklch(0_0_0/8%),0_0_0_1px_var(--border-subtle)] dark:bg-white/[0.095] dark:shadow-[0_1px_3px_oklch(0_0_0/36%),inset_0_1px_0_oklch(1_0_0/11%)]"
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
        "relative z-10 inline-flex items-center justify-center gap-1.5 whitespace-nowrap text-[12.5px] font-medium tracking-[-0.005em]",
        "cursor-pointer select-none outline-none transition-colors duration-150",
        "text-muted-foreground hover:text-foreground data-[active]:text-foreground",
        "focus-visible:ring-2 focus-visible:ring-[var(--ring)] focus-visible:ring-offset-1 focus-visible:ring-offset-surface",
        "disabled:pointer-events-none disabled:opacity-45",
        "[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3.5",
        variant === "pill" ? "rounded-[6px] px-2.5 py-1" : "rounded-sm pb-2.5 pt-1",
        className,
      )}
      {...props}
    />
  );
}

export function TabsPanel({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseTabs.Panel>) {
  return (
    <BaseTabs.Panel
      data-slot="tabs-panel"
      className={cn("outline-none", className)}
      {...props}
    />
  );
}

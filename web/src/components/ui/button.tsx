import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/cn";

const buttonVariants = cva(
  [
    "relative inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-lg font-medium tracking-[-0.005em]",
    "transition-[background-color,border-color,color,box-shadow,scale,transform,opacity] duration-150 ease-[cubic-bezier(0.22,1,0.36,1)]",
    "select-none cursor-pointer outline-none",
    "focus-visible:ring-2 focus-visible:ring-[var(--ring)] focus-visible:ring-offset-1 focus-visible:ring-offset-surface",
    "active:scale-[0.98] disabled:pointer-events-none disabled:opacity-45",
    "[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3.5",
  ],
  {
    variants: {
      variant: {
        primary: [
          "border border-primary bg-primary font-medium text-primary-foreground shadow-xs",
          "hover:bg-primary-hover hover:border-primary-hover",
        ],
        secondary: [
          "border border-border bg-surface-subtle text-foreground",
          "hover:bg-surface-hover hover:border-border-strong",
        ],
        outline: [
          "border border-border bg-surface text-foreground shadow-[0_1px_1px_oklch(0_0_0/4%)]",
          "hover:bg-surface-subtle hover:border-border-strong",
          "dark:bg-white/[0.03] dark:hover:bg-white/[0.07]",
        ],
        ghost: [
          "border border-transparent bg-transparent text-foreground-secondary",
          "hover:bg-surface-subtle hover:text-foreground",
        ],
        destructive: [
          "border border-danger-border bg-danger-bg font-medium text-danger-fg shadow-xs",
          "hover:brightness-[0.97] dark:hover:brightness-110",
        ],
        "destructive-outline": [
          "border border-danger-border bg-danger-bg/85 text-danger-fg",
          "hover:bg-danger-bg dark:hover:brightness-110",
        ],
        success: [
          "border border-success-border bg-success-bg text-success-fg",
          "hover:brightness-[0.97] dark:hover:brightness-110",
        ],
      },
      size: {
        xs: "h-7 rounded-lg px-2.5 text-xs gap-1.5 [&_svg:not([class*='size-'])]:size-3",
        sm: "h-8 rounded-lg px-3 text-xs gap-1.5",
        md: "h-9 rounded-lg px-3.5 text-[13px]",
        lg: "h-10 rounded-[10px] px-4 text-[13.5px]",
        icon: "size-8 rounded-lg p-0",
        "icon-sm": "size-7 rounded-lg p-0",
      },
    },
    defaultVariants: {
      variant: "outline",
      size: "sm",
    },
  },
);

export interface ButtonProps
  extends React.ButtonHTMLAttributes<HTMLButtonElement>,
    VariantProps<typeof buttonVariants> {}

export const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant, size, type = "button", ...props }, ref) => (
    <button
      ref={ref}
      type={type}
      data-slot="button"
      className={cn(buttonVariants({ variant, size }), className)}
      {...props}
    />
  ),
);
Button.displayName = "Button";

export { buttonVariants };

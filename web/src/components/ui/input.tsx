import * as React from "react";
import { cn } from "@/lib/cn";

const fieldSurfaceClasses = [
  "w-full rounded-lg border border-border bg-surface text-[13px] text-foreground",
  "placeholder:text-muted-foreground/75",
  "shadow-[inset_0_1px_2px_oklch(0_0_0/3.5%)] dark:shadow-[inset_0_1px_2px_oklch(0_0_0/22%)]",
  "transition-[border-color,box-shadow,background-color] duration-150 ease-[cubic-bezier(0.22,1,0.36,1)]",
  "hover:border-border-strong/80",
  "outline-none focus:border-border-strong focus:ring-2 focus:ring-[var(--ring)]",
  "focus-visible:border-border-strong focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
  "aria-[invalid=true]:border-danger-border aria-[invalid=true]:focus:ring-danger-border/40",
  "disabled:cursor-not-allowed disabled:bg-surface-subtle/60 disabled:opacity-55",
];

export const Input = React.forwardRef<
  HTMLInputElement,
  React.InputHTMLAttributes<HTMLInputElement>
>(({ className, type = "text", ...props }, ref) => (
  <input
    ref={ref}
    type={type}
    data-slot="input"
    className={cn(
      fieldSurfaceClasses,
      "flex h-8.5 px-3 file:border-0 file:bg-transparent file:text-[12.5px] file:font-medium file:text-foreground",
      className,
    )}
    {...props}
  />
));
Input.displayName = "Input";

export const Textarea = React.forwardRef<
  HTMLTextAreaElement,
  React.TextareaHTMLAttributes<HTMLTextAreaElement>
>(({ className, ...props }, ref) => (
  <textarea
    ref={ref}
    data-slot="textarea"
    className={cn(
      fieldSurfaceClasses,
      "flex min-h-[84px] resize-y px-3 py-2 leading-relaxed",
      className,
    )}
    {...props}
  />
));
Textarea.displayName = "Textarea";

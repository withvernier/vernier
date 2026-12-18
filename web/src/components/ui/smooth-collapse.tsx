import * as React from "react";
import { cn } from "@/lib/cn";

/**
 * Pure-CSS 60fps disclosure animation using `grid-template-rows: 0fr -> 1fr`.
 * Zero JS height measurement, zero layout thrash on sibling sheets, respects prefers-reduced-motion.
 */
export function SmoothCollapse({
  open,
  children,
  className,
}: {
  open: boolean;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div
      aria-hidden={!open}
      className={cn(
        "grid transition-[grid-template-rows,opacity] duration-[165ms] ease-[cubic-bezier(0.22,1,0.36,1)] motion-reduce:transition-none",
        open ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0 pointer-events-none",
        className,
      )}
    >
      <div className="min-h-0 overflow-hidden">{children}</div>
    </div>
  );
}

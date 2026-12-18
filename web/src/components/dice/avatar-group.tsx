import * as React from "react";
import { cn } from "@/lib/cn";
import { avatarInitial, avatarToneClass } from "@/lib/thread-tree";

const SIZE_CLASSES = {
  xs: "size-4 text-[9px]",
  sm: "size-5 text-[10px]",
  md: "size-6 text-[11px]",
} as const;

const SPACING_CLASSES = {
  xs: "-space-x-1.5",
  sm: "-space-x-1.5",
  md: "-space-x-2",
} as const;

/**
 * Dice UI AvatarGroup primitive: stacked circular participant avatars with
 * surface ring cutouts, subtle hover lift, deterministic soft tones, and "+N" overflow counter.
 */
export function AvatarGroup({
  names,
  max = 3,
  size = "sm",
  className,
  ...props
}: Omit<React.ComponentProps<"span">, "children"> & {
  names: string[];
  max?: number;
  size?: "xs" | "sm" | "md";
}) {
  if (names.length === 0) return null;

  const clampedMax = Math.max(1, Math.floor(max));
  const visible = names.slice(0, clampedMax);
  const hidden = names.slice(clampedMax);
  const overflow = hidden.length;
  const sizeCls = SIZE_CLASSES[size];

  return (
    <span
      role="group"
      aria-label={`Участники: ${names.join(", ")}`}
      data-slot="avatar-group"
      data-size={size}
      className={cn(
        "inline-flex shrink-0 items-center",
        SPACING_CLASSES[size],
        className,
      )}
      {...props}
    >
      {visible.map((name, idx) => (
        <span
          key={`${name}-${idx}`}
          data-slot="avatar-group-item"
          title={name}
          className={cn(
            "relative inline-flex shrink-0 items-center justify-center rounded-full border font-semibold leading-none select-none",
            "ring-2 ring-surface transition-transform duration-150 ease-out hover:-translate-y-0.5 hover:z-10",
            sizeCls,
            avatarToneClass(name),
          )}
        >
          {avatarInitial(name)}
        </span>
      ))}
      {overflow > 0 && (
        <span
          data-slot="avatar-group-overflow"
          title={hidden.join(", ")}
          className={cn(
            "relative inline-flex shrink-0 items-center justify-center rounded-full border border-border bg-surface-subtle font-mono font-medium leading-none tabular-nums text-muted-foreground select-none",
            "ring-2 ring-surface transition-transform duration-150 ease-out hover:-translate-y-0.5 hover:z-10",
            sizeCls,
          )}
        >
          +{overflow}
        </span>
      )}
    </span>
  );
}

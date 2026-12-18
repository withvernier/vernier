import * as React from "react";
import { Check, Copy } from "lucide-react";
import { cn } from "@/lib/cn";

export type CopyChipKind = "task" | "sha" | "branch" | "path" | "cmd";

const KIND_STYLES: Record<CopyChipKind, string> = {
  task: "font-semibold text-foreground",
  sha: "text-foreground-secondary tabular-nums",
  branch: "text-foreground",
  path: "text-foreground",
  cmd: "bg-surface-subtle/65 text-foreground",
};

export function CopyChip({
  value,
  display,
  kind = "path",
  icon,
  wrap = false,
  className,
}: {
  value: string;
  display?: string;
  kind?: CopyChipKind;
  icon?: React.ReactNode;
  wrap?: boolean;
  className?: string;
}) {
  const [copied, setCopied] = React.useState(false);
  const timerRef = React.useRef<number | null>(null);

  React.useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
    };
  }, []);

  const handleCopy = (e: React.MouseEvent<HTMLButtonElement>) => {
    e.stopPropagation();
    e.preventDefault();
    navigator.clipboard?.writeText(value);
    setCopied(true);
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }
    timerRef.current = window.setTimeout(() => {
      setCopied(false);
      timerRef.current = null;
    }, 1400);
  };

  return (
    <button
      type="button"
      onClick={handleCopy}
      title={copied ? "Скопировано" : `Скопировать: ${value}`}
      aria-label={copied ? "Скопировано" : `Скопировать ${value}`}
      data-slot="copy-chip"
      data-copy-chip={kind}
      data-copied={copied ? "true" : undefined}
      className={cn(
        "group/chip inline-flex min-w-0 max-w-full gap-1.5 rounded-md border px-2",
        wrap ? "items-start py-1 text-left" : "items-center py-0.5",
        "font-mono text-[11px] leading-4 tracking-[-0.01em]",
        "cursor-pointer select-none outline-none",
        "transition-[background-color,border-color,color,box-shadow,scale,transform] duration-150 ease-[cubic-bezier(0.22,1,0.36,1)]",
        "active:scale-[0.98] focus-visible:ring-2 focus-visible:ring-[var(--ring)] focus-visible:ring-offset-1 focus-visible:ring-offset-surface",
        copied
          ? "border-success-border bg-success-bg text-success-fg shadow-none"
          : cn(
              "border-border bg-surface coss-keycap-outline hover:border-border-strong hover:bg-surface-subtle",
              KIND_STYLES[kind],
            ),
        className,
      )}
    >
      {icon && (
        <span
          className={cn(
            "shrink-0 transition-colors [&_svg]:size-3",
            wrap && "mt-0.5",
            copied ? "text-success-fg" : "text-muted-foreground group-hover/chip:text-foreground-secondary",
          )}
        >
          {icon}
        </span>
      )}
      <span
        className={cn(
          "min-w-0",
          wrap ? "whitespace-normal break-all [overflow-wrap:anywhere]" : "truncate",
        )}
      >
        {display ?? value}
      </span>
      <span
        className={cn(
          "relative inline-flex size-3 shrink-0 items-center justify-center",
          wrap && "mt-0.5",
        )}
      >
        <Check
          className={cn(
            "absolute size-3 text-success-fg transition-[opacity,scale,transform] duration-150",
            copied ? "scale-100 opacity-100" : "scale-75 opacity-0",
          )}
        />
        <Copy
          className={cn(
            "absolute size-2.5 text-muted-foreground transition-[opacity,scale,transform] duration-150",
            copied
              ? "scale-75 opacity-0"
              : "scale-100 opacity-50 group-hover/chip:opacity-100 group-hover/chip:text-foreground",
          )}
        />
      </span>
    </button>
  );
}

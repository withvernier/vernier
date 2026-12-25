import { Loader2 } from "lucide-react";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface StreamLiveDotProps {
  title?: string;
  className?: string;
}

export function StreamLiveDot({ title, className }: StreamLiveDotProps) {
  const t = useT();
  return (
    <span
      title={title}
      className={cn(
        "relative flex size-3 shrink-0 items-center justify-center overflow-visible",
        className,
      )}
      aria-label={t("stream.activeAgentAria")}
    >
      <span className="absolute inline-flex size-2.5 animate-ping rounded-full bg-info-fg/75 opacity-80" />
      <span className="relative inline-flex size-2 rounded-full bg-info-fg ring-2 ring-info-fg/25" />
    </span>
  );
}

export interface StreamLivePartBadgeProps {
  part?: string | null;
  runCount: number;
  title?: string;
}

export function StreamLivePartBadge({
  part,
  runCount,
  title,
}: StreamLivePartBadgeProps) {
  const t = useT();
  const label = part?.trim() || t("stream.agentFallback");
  return (
    <span
      title={title}
      data-live-part-badge="true"
      className="inline-flex shrink-0 items-center gap-1 rounded-md border border-info-border bg-info-bg/90 px-1.5 py-0 font-mono text-[10px] font-semibold leading-[15px] text-info-fg"
    >
      <Loader2
        className="size-2.5 shrink-0 animate-spin text-info-fg"
        aria-hidden="true"
      />
      <span>{label}</span>
      {runCount > 1 && <span>×{runCount}</span>}
    </span>
  );
}

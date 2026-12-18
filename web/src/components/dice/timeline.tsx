import * as React from "react";
import { Check } from "lucide-react";
import { cn } from "@/lib/cn";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";

export type TimelineStepState = "done" | "current" | "next";
export type TimelineOrientation = "vertical" | "horizontal";

const TimelineContext = React.createContext<TimelineOrientation>("vertical");

/**
 * Dice UI Timeline compound component supporting vertical activity feeds and
 * horizontal lifecycle progress tracks with connected status indicators.
 */
export function Timeline({
  orientation = "vertical",
  className,
  children,
  ...props
}: React.ComponentProps<"ol"> & {
  orientation?: TimelineOrientation;
}) {
  const listRef = useScrollFadeCallback<HTMLOListElement>("x", {
    fadeSize: 20,
    disabled: orientation !== "horizontal",
  });

  return (
    <TimelineContext.Provider value={orientation}>
      <ol
        ref={listRef}
        data-slot="timeline"
        data-orientation={orientation}
        className={cn(
          "relative list-none",
          orientation === "vertical"
            ? "flex flex-col p-0"
            : "flex items-start overflow-x-auto no-scrollbar rounded-xl border border-border-subtle bg-surface-subtle/40 px-3 py-2.5",
          className,
        )}
        {...props}
      >
        {children}
      </ol>
    </TimelineContext.Provider>
  );
}

export function TimelineItem({
  state = "next",
  orientation: orientationProp,
  isLast = false,
  index,
  title,
  time,
  detail,
  className,
  ...props
}: Omit<React.ComponentProps<"li">, "title"> & {
  state?: TimelineStepState;
  orientation?: TimelineOrientation;
  isLast?: boolean;
  index: number;
  title: string;
  time?: string;
  detail?: string;
}) {
  const inheritedOrientation = React.useContext(TimelineContext);
  const orientation = orientationProp ?? inheritedOrientation;

  const itemProps = {
    state,
    isLast,
    index,
    title,
    time,
    detail,
    className,
    elementProps: props,
  };
  return orientation === "horizontal" ? (
    <HorizontalTimelineItem {...itemProps} />
  ) : (
    <VerticalTimelineItem {...itemProps} />
  );
}

type TimelineItemContent = {
  state: TimelineStepState;
  isLast: boolean;
  index: number;
  title: string;
  time?: string;
  detail?: string;
  className?: string;
  elementProps: React.ComponentProps<"li">;
};

function HorizontalTimelineItem({
  state,
  isLast,
  index,
  title,
  time,
  detail,
  className,
  elementProps,
}: TimelineItemContent) {
  return (
    <li
      data-slot="timeline-item"
      data-state={state}
      aria-current={state === "current" ? "step" : undefined}
      className={cn(
        "group/step relative flex min-w-[116px] flex-1 flex-col pr-3 last:flex-none last:pr-0",
        className,
      )}
      {...elementProps}
    >
      {/* Top step node + connecting progress line */}
      <div className="flex items-center">
        <span
          data-slot="timeline-dot"
          className={cn(
            "relative z-10 inline-flex size-5 shrink-0 items-center justify-center rounded-full font-mono text-[10px] font-semibold tabular-nums transition-colors",
            state === "done" &&
              "border border-success-border bg-success-bg text-success-fg shadow-[inset_0_1px_0_oklch(1_0_0/40%)] dark:shadow-[inset_0_1px_0_oklch(1_0_0/8%)]",
            state === "current" &&
              "border border-foreground/30 bg-surface-subtle text-foreground ring-[3px] ring-[var(--ring)] shadow-xs",
            state === "next" &&
              "border border-border bg-surface text-muted-foreground",
          )}
        >
          {state === "done" ? (
            <Check className="size-3 stroke-[2.5]" />
          ) : (
            index + 1
          )}
        </span>

        {!isLast && (
          <span
            aria-hidden="true"
            data-slot="timeline-connector"
            className={cn(
              "mx-2 h-[1.5px] flex-1 rounded-full transition-colors group-last/step:hidden",
              state === "done" && "bg-success-border",
              state === "current" &&
                "bg-gradient-to-r from-primary/45 to-border",
              state === "next" && "bg-border",
            )}
          />
        )}
      </div>

      {/* Step label + tabular timestamp */}
      <div className="mt-1.5 min-w-0 pr-1">
        <div
          data-slot="timeline-title"
          className={cn(
            "truncate text-[11.5px] leading-snug tracking-[-0.005em]",
            state === "current" && "font-semibold text-foreground",
            state === "done" && "font-medium text-foreground-secondary",
            state === "next" && "font-normal text-muted-foreground",
          )}
          title={title}
        >
          {title}
        </div>
        {time && (
          <div
            data-slot="timeline-time"
            className="mt-0.5 font-mono text-[10.5px] leading-tight tabular-nums text-muted-foreground/85"
          >
            {time}
          </div>
        )}
        {detail && (
          <p
            data-slot="timeline-detail"
            className="mt-0.5 line-clamp-1 text-[11px] leading-snug text-muted-foreground"
          >
            {detail}
          </p>
        )}
      </div>
    </li>
  );
}

function VerticalTimelineItem({
  state,
  isLast,
  index,
  title,
  time,
  detail,
  className,
  elementProps,
}: TimelineItemContent) {
  return (
    <li
      data-slot="timeline-item"
      data-state={state}
      aria-current={state === "current" ? "step" : undefined}
      className={cn(
        "group/step relative flex list-none gap-3",
        !isLast && "pb-3.5",
        className,
      )}
      {...elementProps}
    >
      {/* Left continuous connector rail & node */}
      <div className="relative flex w-5 shrink-0 flex-col items-center">
        <span
          data-slot="timeline-dot"
          className={cn(
            "relative z-10 mt-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded-full font-mono text-[10px] font-semibold tabular-nums transition-colors",
            state === "done" &&
              "border border-success-border bg-success-bg text-success-fg shadow-[inset_0_1px_0_oklch(1_0_0/40%)] dark:shadow-[inset_0_1px_0_oklch(1_0_0/8%)]",
            state === "current" &&
              "border border-foreground/30 bg-surface-subtle text-foreground ring-[4px] ring-[var(--ring)] shadow-xs",
            state === "next" &&
              "border border-border bg-surface text-muted-foreground",
          )}
        >
          {state === "done" ? (
            <Check className="size-3 stroke-[2.5]" />
          ) : (
            index + 1
          )}
        </span>

        {!isLast && (
          <span
            aria-hidden="true"
            data-slot="timeline-connector"
            className={cn(
              "mt-1 w-px flex-1 min-h-[14px] rounded-full transition-colors",
              state === "done" ? "bg-success-border" : "bg-border",
            )}
          />
        )}
      </div>

      {/* Right structured content */}
      <div className="min-w-0 flex-1 pt-0.5">
        <div className="flex items-baseline justify-between gap-3">
          <span
            data-slot="timeline-title"
            className={cn(
              "text-[12.5px] leading-snug tracking-[-0.005em]",
              state === "current" && "font-semibold text-foreground",
              state === "done" && "font-medium text-foreground-secondary",
              state === "next" && "font-medium text-muted-foreground",
            )}
          >
            {title}
          </span>
          {time && (
            <span
              data-slot="timeline-time"
              className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground/85"
            >
              {time}
            </span>
          )}
        </div>
        {detail && (
          <p
            data-slot="timeline-detail"
            className="mt-0.5 text-[12px] leading-relaxed text-muted-foreground"
          >
            {detail}
          </p>
        )}
      </div>
    </li>
  );
}

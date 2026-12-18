import { AnimatePresence, motion } from "motion/react";
import { cn } from "@/lib/cn";
import { EASE, SPRING, TRANSITION } from "@/lib/motion";
import type { SlidingDeskState } from "./use-sliding-desk";

export function DeskSpinePreview({ state }: {
  state: SlidingDeskState;
}) {
  const {
    peekSpine,
    overlayOpen,
    peekSheet,
    peekMeta,
  } = state;
  return (
    <AnimatePresence>
      {peekSpine && peekSheet && peekMeta && !overlayOpen && (
        <motion.div
          key="spine-peek-card"
          initial={{ opacity: 0, x: peekSpine.x - 6, y: peekSpine.y, scale: 0.96 }}
          animate={{ opacity: 1, x: peekSpine.x, y: peekSpine.y, scale: 1 }}
          exit={{ opacity: 0, scale: 0.96, transition: TRANSITION.exitMicro }}
          transition={SPRING.snap}
          style={{ left: 0, top: 0 }}
          className="desk-glass-island pointer-events-none fixed z-50 w-[280px] max-w-[calc(100vw-24px)] overflow-hidden rounded-2xl p-3.5"
        >
          <motion.div
            key={peekSpine.sheetId}
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            transition={{ duration: 0.1, ease: EASE.silk }}
            className="min-w-0 space-y-1.5"
          >
            <div className="flex min-w-0 items-center gap-1.5">
              <span className={cn("size-1.5 rounded-full shrink-0", peekMeta.dotClass)} />
              <span className="min-w-0 flex-1 truncate font-mono text-[11px] font-semibold text-foreground">
                {peekMeta.kindLabel}
              </span>
            </div>
            <div className="text-[13px] font-semibold leading-snug text-foreground line-clamp-2 break-words [overflow-wrap:anywhere]">
              {peekMeta.title}
            </div>
            <div className="text-[11.5px] text-muted-foreground line-clamp-2 break-words [overflow-wrap:anywhere]">
              {peekMeta.summary}
            </div>
            <div className="pt-0.5 text-[10px] text-muted-foreground/75">
              Клик — открыть · Потяните — переставить
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}

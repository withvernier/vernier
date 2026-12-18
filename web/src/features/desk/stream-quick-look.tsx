import { createPortal } from "react-dom";
import { AnimatePresence, motion } from "motion/react";
import {
  Columns2,
  Eye,
  FileCode2,
  GitBranch,
  Layers,
  MessageSquare,
  X,
} from "lucide-react";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";

function QuickLookCard({
  entity,
  onClose,
  onOpenEntity,
  onStackEntity,
}: {
  entity: StreamEntity;
  onClose: () => void;
  onOpenEntity: (code: string) => void;
  onStackEntity: (code: string) => void;
}) {
  return (
    <motion.div
      role="dialog"
      aria-modal="true"
      aria-label={`Предпросмотр ${entity.code}`}
      data-slot="dialog-content"
      data-quick-look="true"
      variants={OVERLAY_PANEL_VARIANTS}
      initial="hidden"
      animate="visible"
      exit="exit"
      onClick={(e) => e.stopPropagation()}
      className="desk-glass-island w-full max-w-[520px] rounded-2xl p-5 space-y-4"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="inline-flex items-center gap-1 rounded-md border border-border bg-surface px-2 py-0.5 font-mono text-[11px] font-semibold text-foreground">
            <Eye className="size-3 text-muted-foreground" />
            {entity.code}
          </span>
          <Status variant={entityStateMeta(entity).variant} className="text-[10.5px]">
            {entityStateMeta(entity).label}
          </Status>
          {entity.branch && (
            <span className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/70 px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground">
              <GitBranch className="size-2.5" />
              {entity.branch}
            </span>
          )}
        </div>
        <button
          type="button"
          onClick={onClose}
          className="rounded-lg p-1 text-muted-foreground hover:bg-surface-hover hover:text-foreground cursor-pointer"
          aria-label="Закрыть предпросмотр"
        >
          <X className="size-4" />
        </button>
      </div>

      <div className="space-y-2">
        <h3 className="text-[16px] font-semibold leading-snug text-foreground">
          {entity.title}
        </h3>
        {entity.discrepancy && (
          <div className="rounded-xl border border-danger-border bg-danger-bg/50 px-3 py-2 text-[12px] font-medium text-danger-fg">
            ≠ {entity.discrepancy.summary}
          </div>
        )}
        <p className="text-[13px] leading-relaxed text-foreground-secondary line-clamp-5">
          {entity.letters[entity.letters.length - 1]?.body ||
            entity.summary ||
            "Нет описания."}
        </p>
      </div>

      <div className="flex flex-wrap items-center gap-3 text-[11.5px] font-mono text-muted-foreground">
        <span className="inline-flex items-center gap-1">
          <MessageSquare className="size-3" />
          {entity.letters.length} сообщ.
        </span>
        {entity.openspecFiles.length > 0 && (
          <span className="inline-flex items-center gap-1">
            <FileCode2 className="size-3 text-l1-fg" />
            {entity.openspecFiles.length} файлов
          </span>
        )}
        {entity.parts.length > 0 && (
          <span className="inline-flex items-center gap-1">
            <Layers className="size-3 text-l2-fg" />
            {entity.parts.length} критериев
          </span>
        )}
      </div>

      <div className="flex items-center justify-between gap-2 border-t border-border-subtle pt-3">
        <span className="text-[11px] text-muted-foreground">
          <Kbd>Space</Kbd> или <Kbd>Esc</Kbd> — закрыть
        </span>
        <div className="flex items-center gap-1.5">
          <Button
            variant="outline"
            size="xs"
            onClick={() => {
              onStackEntity(entity.code);
              onClose();
            }}
          >
            <Columns2 className="size-3" />
            Рядом
          </Button>
          <Button
            variant="secondary"
            size="xs"
            onClick={() => {
              onOpenEntity(entity.code);
              onClose();
            }}
          >
            Открыть
            <Kbd className="ml-1">
              ↵
            </Kbd>
          </Button>
        </div>
      </div>
    </motion.div>
  );
}

export function StreamQuickLookModal({
  entity,
  onClose,
  onOpenEntity,
  onStackEntity,
}: {
  entity?: StreamEntity;
  onClose: () => void;
  onOpenEntity: (code: string) => void;
  onStackEntity: (code: string) => void;
}) {
  if (typeof document === "undefined") return null;

  return createPortal(
    <AnimatePresence>
      {entity && (
        <motion.div
          key="stream-quick-look"
          variants={OVERLAY_BACKDROP_VARIANTS}
          initial="hidden"
          animate="visible"
          exit="exit"
          onClick={onClose}
          className="fixed inset-0 z-50 flex items-center justify-center bg-canvas/55 p-6 backdrop-blur-[4px]"
        >
          <QuickLookCard
            entity={entity}
            onClose={onClose}
            onOpenEntity={onOpenEntity}
            onStackEntity={onStackEntity}
          />
        </motion.div>
      )}
    </AnimatePresence>,
    document.body,
  );
}

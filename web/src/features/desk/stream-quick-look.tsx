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
import { Dialog, DialogContent, DialogFooter } from "@/components/ui/dialog";
import { Kbd } from "@/components/ui/kbd";
import { useT } from "@/lib/i18n";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";
import { stripMarkdownInline } from "@/lib/strip-markdown";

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
  const tr = useT();
  const stateMeta = entityStateMeta(entity);
  const rawBody =
    entity.letters[entity.letters.length - 1]?.body || entity.summary || "";
  const cleanPreview = rawBody ? stripMarkdownInline(rawBody) : "";

  return (
    <div className="flex flex-col overflow-hidden">
      <div className="flex items-center justify-between gap-3 border-b border-border-subtle px-5 py-3.5">
        <div className="flex flex-wrap items-center gap-1.5 min-w-0">
          <span className="inline-flex items-center gap-1 rounded-md border border-border bg-surface-subtle/70 px-2 py-0.5 font-mono text-[11px] font-semibold text-foreground">
            <Eye className="size-3 text-muted-foreground" />
            {entity.code}
          </span>
          <Status variant={stateMeta.variant} className="text-[10.5px]">
            {stateMeta.label}
          </Status>
          {entity.branch && (
            <span className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/60 px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground">
              <GitBranch className="size-2.5" />
              {entity.branch}
            </span>
          )}
        </div>
        <button
          type="button"
          onClick={onClose}
          className="inline-flex size-7 shrink-0 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground cursor-pointer"
          aria-label={tr("overlay.quickLookClose")}
        >
          <X className="size-4" />
        </button>
      </div>

      <div className="space-y-3 px-5 py-4">
        <h3 className="text-[15.5px] font-semibold leading-snug tracking-[-0.015em] text-foreground">
          {entity.title}
        </h3>
        {entity.discrepancy && (
          <div className="border-l-2 border-danger-fg pl-3 py-0.5 text-[12px] font-medium text-danger-fg">
            ≠ {entity.discrepancy.summary}
          </div>
        )}
        <p className="text-[13px] leading-relaxed text-foreground-secondary line-clamp-5">
          {cleanPreview || tr("overlay.quickLookNoDesc")}
        </p>

        <div className="flex flex-wrap items-center gap-3 pt-1 text-[11px] font-mono text-muted-foreground">
          <span className="inline-flex items-center gap-1">
            <MessageSquare className="size-3" />
            {tr("overlay.quickLookMessages", { count: entity.letters.length })}
          </span>
          {entity.openspecFiles.length > 0 && (
            <span className="inline-flex items-center gap-1">
              <FileCode2 className="size-3 text-l1-fg" />
              {tr("overlay.quickLookFiles", { count: entity.openspecFiles.length })}
            </span>
          )}
          {entity.parts.length > 0 && (
            <span className="inline-flex items-center gap-1">
              <Layers className="size-3 text-l2-fg" />
              {tr("overlay.quickLookParts", { count: entity.parts.length })}
            </span>
          )}
        </div>
      </div>

      <DialogFooter className="justify-between">
        <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
          <Kbd>Space</Kbd>
          <span>/</span>
          <Kbd>Esc</Kbd>
          <span>— {tr("overlay.quickLookCloseHint")}</span>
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
            {tr("overlay.quickLookOpenBeside")}
          </Button>
          <Button
            variant="primary"
            size="xs"
            onClick={() => {
              onOpenEntity(entity.code);
              onClose();
            }}
          >
            {tr("overlay.quickLookOpen")}
            <Kbd className="ml-1">↵</Kbd>
          </Button>
        </div>
      </DialogFooter>
    </div>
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
  const tr = useT();
  return (
    <Dialog
      open={Boolean(entity)}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      {entity && (
        <DialogContent
          hideClose
          aria-label={tr("overlay.quickLookTitle", { code: entity.code })}
          data-quick-look="true"
          backdropClassName="bg-canvas/70 backdrop-blur-[6px]"
          className="w-[min(92vw,540px)] overflow-hidden rounded-[18px] border-border-strong/75 bg-surface p-0"
        >
          <QuickLookCard
            entity={entity}
            onClose={onClose}
            onOpenEntity={onOpenEntity}
            onStackEntity={onStackEntity}
          />
        </DialogContent>
      )}
    </Dialog>
  );
}

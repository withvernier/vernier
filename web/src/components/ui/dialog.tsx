import * as React from "react";
import { Dialog as BaseDialog } from "@base-ui/react/dialog";
import { X } from "lucide-react";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export const Dialog = BaseDialog.Root;
export const DialogTrigger = BaseDialog.Trigger;

const DIALOG_CONTENT_CLASSES =
  "fixed left-1/2 top-1/2 z-50 w-[min(92vw,560px)] -translate-x-1/2 -translate-y-1/2 rounded-2xl border border-border bg-surface text-foreground outline-none shadow-[0_24px_64px_-12px_oklch(0_0_0/22%),0_4px_16px_-4px_oklch(0_0_0/8%)] dark:shadow-[0_24px_64px_-12px_oklch(0_0_0/65%),inset_0_1px_0_oklch(1_0_0/7%)] transition-[opacity,scale,translate,transform] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)] data-[starting-style]:opacity-0 data-[starting-style]:scale-[0.965] data-[starting-style]:translate-y-[calc(-50%+6px)] data-[ending-style]:opacity-0 data-[ending-style]:scale-[0.975] data-[ending-style]:translate-y-[calc(-50%+4px)]";

export function DialogContent({
  className,
  backdropClassName,
  children,
  hideClose = false,
  ssrFallback = false,
  ...props
}: React.ComponentProps<typeof BaseDialog.Popup> & {
  hideClose?: boolean;
  backdropClassName?: string;
  ssrFallback?: boolean;
}) {
  const tr = useT();
  if (ssrFallback && typeof document === "undefined") {
    const {
      initialFocus: _initialFocus,
      finalFocus: _finalFocus,
      render: _render,
      ref: _ref,
      ...divProps
    } = props;
    return (
      <div
        role="dialog"
        aria-modal="true"
        data-slot="dialog-content"
        className={cn(DIALOG_CONTENT_CLASSES, className)}
        {...(divProps as React.HTMLAttributes<HTMLDivElement>)}
      >
        {children}
      </div>
    );
  }
  return (
    <BaseDialog.Portal>
      <BaseDialog.Backdrop
        data-slot="dialog-backdrop"
        className={cn(
          "fixed inset-0 z-50 bg-black/32 backdrop-blur-[4px] dark:bg-black/58",
          "transition-opacity duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]",
          "data-[starting-style]:opacity-0 data-[ending-style]:opacity-0",
          backdropClassName,
        )}
      />
      <BaseDialog.Popup
        data-slot="dialog-content"
        className={cn(DIALOG_CONTENT_CLASSES, className)}
        {...props}
      >
        {children}
        {!hideClose && (
          <BaseDialog.Close
            data-slot="dialog-close"
            aria-label={tr("common.close")}
            className={cn(
              "absolute right-3.5 top-3.5 inline-flex size-7 items-center justify-center rounded-lg",
              "text-muted-foreground transition-colors duration-150 cursor-pointer outline-none",
              "hover:bg-surface-subtle hover:text-foreground",
              "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
            )}
          >
            <X className="size-4" />
          </BaseDialog.Close>
        )}
      </BaseDialog.Popup>
    </BaseDialog.Portal>
  );
}

export function DialogHeader({
  className,
  ...props
}: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-header"
      className={cn("px-5 pt-5 pb-3 pr-11", className)}
      {...props}
    />
  );
}

export function DialogTitle({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseDialog.Title>) {
  return (
    <BaseDialog.Title
      data-slot="dialog-title"
      className={cn(
        "font-heading text-[15.5px] font-semibold leading-snug tracking-[-0.02em] text-foreground",
        className,
      )}
      {...props}
    />
  );
}

export function DialogDescription({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseDialog.Description>) {
  return (
    <BaseDialog.Description
      data-slot="dialog-description"
      className={cn("mt-1 text-[13px] leading-relaxed text-muted-foreground", className)}
      {...props}
    />
  );
}

export function DialogFooter({
  className,
  ...props
}: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        "flex items-center justify-end gap-2 border-t border-border-subtle bg-surface-subtle/40 px-5 py-3 rounded-b-2xl",
        className,
      )}
      {...props}
    />
  );
}

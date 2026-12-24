import { Check, Copy, ExternalLink } from "lucide-react";
import { useClipboard } from "@/components/ui/use-clipboard";
import { cn } from "@/lib/cn";
import { t } from "@/lib/i18n";
import {
  canonicalVernierUri,
  type ResourceRef,
  VernierUriError,
} from "@/lib/vernier-uri";

export interface VernierURIBadgeProps {
  resource: ResourceRef;
  className?: string;
  /** Handles ordinary link activation within the host UI. */
  onOpen?: (uri: string) => void;
}

function canonicalAddress(resource: ResourceRef): string | undefined {
  try {
    return canonicalVernierUri(resource);
  } catch (error) {
    if (!(error instanceof VernierUriError)) throw error;
    return undefined;
  }
}

export function VernierURIBadge({
  resource,
  className,
  onOpen,
}: VernierURIBadgeProps) {
  const uri = canonicalAddress(resource);
  const { copied, copy } = useClipboard(uri);
  if (!uri) return null;

  const copyLabel = t("rag.copyUri");
  const focusRing =
    "rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]";

  return (
    <span
      data-slot="vernier-uri-badge"
      className={cn(
        "inline-flex min-w-0 max-w-full items-center gap-1 rounded-md border border-border bg-surface px-1.5 py-0.5 text-foreground-secondary",
        className,
      )}
    >
      <a
        href={`vernier://open?uri=${encodeURIComponent(uri)}`}
        title={uri}
        aria-label={`${t("common.open")} ${uri}`}
        className={cn(
          "inline-flex min-w-0 items-center gap-1 hover:text-foreground",
          focusRing,
        )}
        onClick={(event) => {
          event.stopPropagation();
          if (
            !onOpen ||
            event.metaKey ||
            event.ctrlKey ||
            event.shiftKey ||
            event.altKey
          )
            return;
          event.preventDefault();
          onOpen(uri);
        }}
      >
        <code className="min-w-0 truncate font-mono text-[11px]">{uri}</code>
        <ExternalLink aria-hidden="true" className="size-3 shrink-0" />
      </a>
      <button
        type="button"
        title={copyLabel}
        aria-label={copyLabel}
        className={cn("p-0.5 hover:text-foreground", focusRing)}
        onClick={(event) => {
          event.stopPropagation();
          void copy();
        }}
      >
        {copied ? (
          <Check aria-hidden="true" className="size-3 text-success-fg" />
        ) : (
          <Copy aria-hidden="true" className="size-3" />
        )}
      </button>
      <span role="status" className="sr-only">
        {copied ? t("rag.uriCopied") : ""}
      </span>
    </span>
  );
}

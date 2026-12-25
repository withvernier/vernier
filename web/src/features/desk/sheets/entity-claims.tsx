import { Check, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import { claimStateMeta } from "./sheet-labels";
import type { EntitySheetProps, EntitySheetState } from "./use-entity-sheet";

export function EntityClaims({
  onAttestClaim,
  attestingClaimId,
  taskClaims,
  handleClaimAttest,
  restoreHiddenClaims,
  visibleClaims,
  hiddenClaimsCount,
}: Pick<EntitySheetProps, "onAttestClaim"> &
  Pick<
    EntitySheetState,
    | "attestingClaimId"
    | "taskClaims"
    | "handleClaimAttest"
    | "restoreHiddenClaims"
    | "visibleClaims"
    | "hiddenClaimsCount"
  >) {
  const tr = useT();
  return (
    <>
      {taskClaims.length > 0 &&
        (visibleClaims.length > 0 ? (
          <DisclosureSection
            data-epistemic-strip="true"
            variant="hairline"
            icon={<ShieldCheck className="size-3.5 text-l2-fg" />}
            title={tr("sheet.claimsTitle", { count: visibleClaims.length })}
            defaultOpen
            headerActions={
              hiddenClaimsCount > 0 ? (
                <button
                  type="button"
                  onClick={restoreHiddenClaims}
                  className="text-[11px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
                >
                  {tr("sheet.claimsShowHidden", { count: hiddenClaimsCount })}
                </button>
              ) : undefined
            }
          >
            {visibleClaims.map((claim) => (
              <ClaimRow
                key={claim.id}
                claim={claim}
                onAttestClaim={onAttestClaim}
                attestingClaimId={attestingClaimId}
                handleClaimAttest={handleClaimAttest}
              />
            ))}
          </DisclosureSection>
        ) : (
          <div
            data-epistemic-strip-hidden="true"
            className="flex items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface-subtle/30 px-3.5 py-2 text-[11.5px] text-muted-foreground"
          >
            <span className="inline-flex items-center gap-1.5">
              <ShieldCheck className="size-3.5 text-muted-foreground/70" />
              {tr("sheet.claimsHiddenCount", { count: hiddenClaimsCount })}
            </span>
            <button
              type="button"
              onClick={restoreHiddenClaims}
              className="font-medium text-foreground-secondary hover:text-foreground underline underline-offset-2 cursor-pointer"
            >
              {tr("sheet.claimsShow")}
            </button>
          </div>
        ))}
    </>
  );
}

function ClaimRow({
  claim: cl,
  onAttestClaim,
  attestingClaimId,
  handleClaimAttest,
}: { claim: EntitySheetState["visibleClaims"][number] } & Pick<
  EntitySheetProps,
  "onAttestClaim"
> &
  Pick<EntitySheetState, "attestingClaimId" | "handleClaimAttest">) {
  const tr = useT();
  const st = claimStateMeta(cl.claim_state);
  const busy = attestingClaimId === cl.id;
  const hasActiveAttestation = (cl.evidence ?? []).some(
    (ev) =>
      !ev.superseded &&
      Boolean(ev.id) &&
      (ev.relation === "supports" || ev.relation === "contradicts"),
  );
  const cleanStatement = stripMarkdownInline(cl.statement);
  return (
    <div
      key={cl.id}
      data-claim-id={cl.id}
      data-claim-state={cl.claim_state}
      className="flex flex-wrap items-center justify-between gap-2 py-2.5 transition-colors hover:bg-surface-subtle/35"
    >
      <div className="flex items-start gap-2 min-w-0 flex-1">
        <span
          className={cn(
            "mt-0.5 inline-flex h-5 shrink-0 items-center rounded-md border px-1.5 py-0 font-mono text-[11px] font-medium leading-none",
            st.pillClass,
          )}
        >
          {st.label}
        </span>
        <p
          title={cleanStatement}
          className="text-[12.5px] leading-snug text-foreground line-clamp-2"
        >
          {cleanStatement}
        </p>
      </div>
      {onAttestClaim && (
        <div className="flex items-center gap-1 shrink-0">
          <Button
            variant="outline"
            size="xs"
            disabled={busy || cl.claim_state === "verified"}
            title={
              cl.claim_state === "contradicted"
                ? tr("claims.clearTooltip")
                : tr("claims.confirmTooltip")
            }
            onClick={() => handleClaimAttest(cl.id, "supports")}
            className="h-6 px-2 text-[11px]"
          >
            <Check className="size-3 text-success-fg" />
            {cl.claim_state === "contradicted"
              ? tr("claims.clearContradiction")
              : tr("claims.confirm")}
          </Button>
          <Button
            variant="ghost"
            size="xs"
            disabled={busy || cl.claim_state === "contradicted"}
            onClick={() => handleClaimAttest(cl.id, "contradicts")}
            className="h-6 px-2 text-[11px] text-muted-foreground hover:text-danger-fg"
          >
            <ShieldAlert className="size-3" />
            {tr("claims.dispute")}
          </Button>
          {cl.claim_state !== "contradicted" && (
            <Button
              variant="ghost"
              size="xs"
              data-claim-dismiss={cl.id}
              disabled={busy}
              title={
                hasActiveAttestation
                  ? tr("claims.revokeTooltip")
                  : tr("claims.hideTooltip")
              }
              onClick={() => handleClaimAttest(cl.id, "dismiss")}
              className="h-6 px-1.5 text-[11px] text-muted-foreground hover:text-foreground"
            >
              <X className="size-3" />
              {hasActiveAttestation ? tr("claims.revoke") : tr("claims.hide")}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

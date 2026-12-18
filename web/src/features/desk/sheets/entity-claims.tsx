import { Check, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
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
  return (
    <>
      {/* Compact Quiet Luxury Epistemic Claims & Contradictions Strip */}
      {taskClaims.length > 0 &&
        (visibleClaims.length > 0 ? (
          <section
            data-epistemic-strip="true"
            className="rounded-2xl border border-border bg-surface p-3.5 coss-panel space-y-2.5"
          >
            <div className="flex items-center justify-between gap-2 px-0.5">
              <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                <ShieldCheck className="size-3.5 text-l2-fg" />
                Утверждения и расхождения ({visibleClaims.length})
              </span>
              {hiddenClaimsCount > 0 && (
                <button
                  type="button"
                  onClick={restoreHiddenClaims}
                  className="text-[11px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
                >
                  Показать скрытые ({hiddenClaimsCount})
                </button>
              )}
            </div>
            <div className="space-y-1.5">
              {visibleClaims.map((claim) => (
                <ClaimRow
                  key={claim.id}
                  claim={claim}
                  onAttestClaim={onAttestClaim}
                  attestingClaimId={attestingClaimId}
                  handleClaimAttest={handleClaimAttest}
                />
              ))}
            </div>
          </section>
        ) : (
          <div
            data-epistemic-strip-hidden="true"
            className="flex items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface-subtle/35 px-3.5 py-2 text-[11.5px] text-muted-foreground"
          >
            <span className="inline-flex items-center gap-1.5">
              <ShieldCheck className="size-3.5 text-muted-foreground/70" />
              Скрыто утверждений: {hiddenClaimsCount}
            </span>
            <button
              type="button"
              onClick={restoreHiddenClaims}
              className="font-medium text-foreground-secondary hover:text-foreground underline underline-offset-2 cursor-pointer"
            >
              Показать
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
  const st = claimStateMeta(cl.claim_state);
  const busy = attestingClaimId === cl.id;
  const hasActiveAttestation = (cl.evidence ?? []).some(
    (ev) =>
      !ev.superseded &&
      Boolean(ev.id) &&
      (ev.relation === "supports" || ev.relation === "contradicts"),
  );
  return (
    <div
      key={cl.id}
      data-claim-id={cl.id}
      data-claim-state={cl.claim_state}
      className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface-subtle/35 px-3 py-2"
    >
      <div className="flex items-start gap-2 min-w-0 flex-1">
        <span
          className={cn(
            "mt-0.5 inline-flex shrink-0 items-center rounded-full border px-2 py-0.5 font-mono text-[10px] font-medium leading-none",
            st.pillClass,
          )}
        >
          {st.label}
        </span>
        <p
          title={cl.statement}
          className="text-[12.5px] leading-snug text-foreground line-clamp-2"
        >
          {cl.statement}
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
                ? "Снять противоречие и перевести утверждение в подтверждённое"
                : "Подтвердить утверждение"
            }
            onClick={() => handleClaimAttest(cl.id, "supports")}
            className="h-6 px-2 text-[11px]"
          >
            <Check className="size-3 text-success-fg" />
            {cl.claim_state === "contradicted" ? "Снять" : "Подтвердить"}
          </Button>
          <Button
            variant="ghost"
            size="xs"
            disabled={busy || cl.claim_state === "contradicted"}
            onClick={() => handleClaimAttest(cl.id, "contradicts")}
            className="h-6 px-2 text-[11px] text-muted-foreground hover:text-danger-fg"
          >
            <ShieldAlert className="size-3" />
            Оспорить
          </Button>
          {cl.claim_state !== "contradicted" && (
            <Button
              variant="ghost"
              size="xs"
              data-claim-dismiss={cl.id}
              disabled={busy}
              title={
                hasActiveAttestation
                  ? "Отозвать подтверждение (supersede) и скрыть из карточки"
                  : "Скрыть неактуальное утверждение из карточки"
              }
              onClick={() => handleClaimAttest(cl.id, "dismiss")}
              className="h-6 px-1.5 text-[11px] text-muted-foreground hover:text-foreground"
            >
              <X className="size-3" />
              {hasActiveAttestation ? "Отозвать" : "Скрыть"}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

import * as React from "react";
import { toast } from "sonner";
import type { ClaimView } from "@/api/generated/model";
import { deskFetch } from "@/api/mutator";
import { buildClaimAttestPayloads, isConflictError } from "@/api/use-desk-data";
import type { UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskThreadState } from "./use-desk-thread";

type DeskClaimOptions = Pick<SlidingDeskProps, "realityGraph" | "isLive" | "onStackDiffSheet" | "onRefresh"> &
  Pick<DeskThreadState, "addTextRemark" | "handleOpenDiscrepancy" | "invalidateClaimsCache">;

function useQuoteVerificationAndDraft({
  onStackDiffSheet,
  isLive,
  addTextRemark,
  handleOpenDiscrepancy,
  invalidateClaimsCache,
}: Pick<DeskClaimOptions, "onStackDiffSheet" | "isLive" | "addTextRemark" | "handleOpenDiscrepancy" | "invalidateClaimsCache">) {
  const handleVerifyQuote = React.useCallback(
    async (
      entity: StreamEntity,
      quote: string,
      afterSheetId: string,
      originMessageId?: number,
    ) => {
      if (entity.discrepancy) {
        handleOpenDiscrepancy(entity.discrepancy, afterSheetId);
        toast.warning(`≠ ${entity.discrepancy.summary}`, {
          description: entity.discrepancy.codeRef || `Открыт лист проверки для ${entity.code}`,
        });
      } else if (entity.hasDiff) {
        onStackDiffSheet(entity.code, afterSheetId);
        toast.info("Сверка с кодом и проверками", {
          description: `Открыт дифф ${entity.code} для «${quote.slice(0, 48)}»`,
        });
      } else {
        addTextRemark(entity.code, quote, "[Проверить] Сверка с репозиторием и OpenSpec");
      }

      if (!isLive) return;
      const originId = originMessageId ?? entity.letters[0]?.id;
      const cmdBase = `ui-verify-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        await deskFetch<ClaimView>("/api/claims", {
          method: "POST",
          body: JSON.stringify({
            command_id: `${cmdBase}-c`,
            statement: quote,
            origin_message_id: originId && originId > 0 ? originId : undefined,
            topic_key: entity.code.toLowerCase(),
            scope: { task_ids: [entity.code] },
          }),
        });
        await invalidateClaimsCache();
      } catch (err) {
        toast.error("Не удалось зафиксировать утверждение для проверки", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [handleOpenDiscrepancy, onStackDiffSheet, addTextRemark, isLive, invalidateClaimsCache],
  );

  const handleUseInPlan = React.useCallback(
    async (
      entity: StreamEntity,
      quote: string,
      dest: "plan" | "openspec" | "adr",
      originMessageId?: number,
    ) => {
      const prefix =
        dest === "plan"
          ? "[В план]"
          : dest === "openspec"
            ? "[OpenSpec]"
            : "[ADR]";
      addTextRemark(entity.code, quote, `${prefix} Черновик с источником (${entity.code})`);
      if (!isLive) return;
      const originId = originMessageId ?? entity.letters[0]?.id;
      const cmdBase = `ui-draft-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        const claim = await deskFetch<ClaimView>("/api/claims", {
          method: "POST",
          body: JSON.stringify({
            command_id: `${cmdBase}-c`,
            statement: quote,
            origin_message_id: originId && originId > 0 ? originId : undefined,
            topic_key: entity.code.toLowerCase(),
            scope: { task_ids: [entity.code] },
          }),
        });
        if (claim?.id) {
          await deskFetch(`/api/claims/${claim.id}/draft`, {
            method: "POST",
            body: JSON.stringify({
              command_id: `${cmdBase}-d`,
              target: dest,
              task_id: entity.taskItem?.id || undefined,
              note: `Из ${entity.code}`,
            }),
          });
        }
        await invalidateClaimsCache();
      } catch (err) {
        toast.error("Не удалось сохранить черновик утверждения", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [addTextRemark, isLive, invalidateClaimsCache],
  );

  return { handleVerifyQuote, handleUseInPlan };
}

function useClaimDisputeAndAttestation({
  addTextRemark,
  isLive,
  invalidateClaimsCache,
  realityGraph,
  onRefresh,
}: Pick<DeskClaimOptions, "addTextRemark" | "isLive" | "invalidateClaimsCache" | "realityGraph" | "onRefresh">) {
  const handleDisputeQuote = React.useCallback(
    async (
      entity: StreamEntity,
      quote: string,
      reason: string,
      originMessageId?: number,
    ) => {
      addTextRemark(entity.code, quote, `[≠ Оспорено] ${reason}`);
      if (!isLive) return;
      const originId = originMessageId ?? entity.letters[0]?.id;
      const cmdBase = `ui-dispute-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        const claim = await deskFetch<ClaimView>("/api/claims", {
          method: "POST",
          body: JSON.stringify({
            command_id: `${cmdBase}-c`,
            statement: quote,
            origin_message_id: originId && originId > 0 ? originId : undefined,
            topic_key: entity.code.toLowerCase(),
            scope: { task_ids: [entity.code] },
          }),
        });
        if (claim?.id) {
          await deskFetch(`/api/claims/${claim.id}/evidence`, {
            method: "POST",
            body: JSON.stringify({
              command_id: `${cmdBase}-e`,
              kind: "attestation",
              relation: "contradicts",
              source_ref: { note: reason, task: entity.code },
            }),
          });
        }
        await invalidateClaimsCache();
      } catch (err) {
        toast.error("Не удалось сохранить оспаривание", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [addTextRemark, isLive, invalidateClaimsCache],
  );

  const handleAttestClaim = React.useCallback(
    async (claimId: string, relation: "supports" | "contradicts" | "dismiss") => {
      if (!isLive) {
        toast.success(
          relation === "supports"
            ? "Утверждение подтверждено (демо)"
            : relation === "contradicts"
              ? "Утверждение оспорено (демо)"
              : "Утверждение скрыто (демо)",
        );
        return;
      }
      const cmdId = `ui-attest-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      const claim = realityGraph.nodesById.get(`claim:${claimId}`)?.meta?.claim;
      const payloads = buildClaimAttestPayloads(claim, relation, cmdId);
      if (relation === "dismiss" && payloads.length === 0) {
        toast.info("Утверждение скрыто из карточки");
        return;
      }
      try {
        for (const payload of payloads) {
          await deskFetch(`/api/claims/${claimId}/evidence`, {
            method: "POST",
            body: JSON.stringify(payload),
          });
        }
        await invalidateClaimsCache();
        toast.success(
          relation === "supports"
            ? claim?.claim_state === "contradicted"
              ? "Противоречие снято, утверждение подтверждено"
              : "Утверждение подтверждено"
            : relation === "contradicts"
              ? "Зафиксировано противоречие"
              : "Утверждение отозвано и скрыто",
        );
      } catch (err) {
        if (isConflictError(err)) {
          onRefresh();
          toast.warning("Состояние утверждения обновилось", {
            description: "Данные синхронизированы с сервером — повторите действие при необходимости.",
          });
        } else {
          toast.error("Не удалось обновить статус утверждения", {
            description: err instanceof Error ? err.message : String(err),
          });
        }
      }
    },
    [isLive, invalidateClaimsCache, realityGraph, onRefresh],
  );

  return { handleDisputeQuote, handleAttestClaim };
}

function useRemarkPromotion({
  isLive,
  invalidateClaimsCache,
}: Pick<DeskClaimOptions, "isLive" | "invalidateClaimsCache">) {
  const handlePromoteRemarkToSpec = React.useCallback(
    async (entity: StreamEntity, remark: UnifiedRemark) => {
      const statement =
        remark.source === "code"
          ? `${remark.anchor}: ${remark.note}`
          : `${remark.note} («${remark.anchor.slice(0, 140)}»)`;
      if (!isLive) {
        toast.success("Черновик критерия OpenSpec создан (демо)", {
          description: statement.slice(0, 72),
        });
        return;
      }
      const originId = entity.letters[0]?.id;
      const cmdBase = `ui-spec-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        const claim = await deskFetch<ClaimView>("/api/claims", {
          method: "POST",
          body: JSON.stringify({
            command_id: `${cmdBase}-c`,
            statement,
            origin_message_id: originId && originId > 0 ? originId : undefined,
            topic_key: entity.code.toLowerCase(),
            scope: { task_ids: [entity.code] },
          }),
        });
        if (claim?.id) {
          await deskFetch(`/api/claims/${claim.id}/draft`, {
            method: "POST",
            body: JSON.stringify({
              command_id: `${cmdBase}-d`,
              target: "openspec",
              task_id: entity.taskItem?.id || undefined,
              note: remark.note,
            }),
          });
        }
        await invalidateClaimsCache();
        toast.success("Замечание добавлено в критерий OpenSpec", {
          description: statement.slice(0, 72),
        });
      } catch (err) {
        toast.error("Не удалось создать критерий OpenSpec", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [isLive, invalidateClaimsCache],
  );

  return handlePromoteRemarkToSpec;
}

function useScopedClaimActions({
  isLive,
  invalidateClaimsCache,
}: Pick<DeskClaimOptions, "isLive" | "invalidateClaimsCache">) {
  const handleScopedDrift = React.useCallback(
    async ({
      scope,
      topicKey,
      statement,
      reason,
      label,
    }: {
      scope: Record<string, string[]>;
      topicKey: string;
      statement: string;
      reason: string;
      label: string;
    }) => {
      if (!isLive) {
        toast.success(`Дрейф зафиксирован для ${label} (демо)`, {
          description: statement.slice(0, 72),
        });
        return;
      }
      const cmdBase = `ui-drift-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        const claim = await deskFetch<ClaimView>("/api/claims", {
          method: "POST",
          body: JSON.stringify({
            command_id: `${cmdBase}-c`,
            statement,
            topic_key: topicKey,
            scope,
          }),
        });
        if (claim?.id) {
          await deskFetch(`/api/claims/${claim.id}/evidence`, {
            method: "POST",
            body: JSON.stringify({
              command_id: `${cmdBase}-e`,
              kind: "attestation",
              relation: "contradicts",
              source_ref: { note: reason, target: label },
            }),
          });
        }
        await invalidateClaimsCache();
        toast.success(`Дрейф зафиксирован · ${label}`);
      } catch (err) {
        toast.error("Не удалось зафиксировать дрейф", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [isLive, invalidateClaimsCache],
  );

  const handleScopedUseInPlan = React.useCallback(
    async ({
      scope,
      topicKey,
      quote,
      dest,
      label,
    }: {
      scope: Record<string, string[]>;
      topicKey: string;
      quote: string;
      dest: "plan" | "openspec" | "adr";
      label: string;
    }) => {
      if (!isLive) {
        toast.success(`Черновик добавлен из ${label} (демо)`, {
          description: quote.slice(0, 72),
        });
        return;
      }
      const cmdBase = `ui-scoped-draft-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      try {
        const claim = await deskFetch<ClaimView>("/api/claims", {
          method: "POST",
          body: JSON.stringify({
            command_id: `${cmdBase}-c`,
            statement: quote,
            topic_key: topicKey,
            scope,
          }),
        });
        if (claim?.id) {
          await deskFetch(`/api/claims/${claim.id}/draft`, {
            method: "POST",
            body: JSON.stringify({
              command_id: `${cmdBase}-d`,
              target: dest,
              note: `Из ${label}`,
            }),
          });
        }
        await invalidateClaimsCache();
        toast.success(`Черновик сохранён из ${label}`);
      } catch (err) {
        toast.error("Не удалось сохранить черновик", {
          description: err instanceof Error ? err.message : String(err),
        });
      }
    },
    [isLive, invalidateClaimsCache],
  );

  return { handleScopedDrift, handleScopedUseInPlan };
}

export function useDeskClaims(options: DeskClaimOptions) {
  const quote = useQuoteVerificationAndDraft(options);
  const review = useClaimDisputeAndAttestation(options);
  const handlePromoteRemarkToSpec = useRemarkPromotion(options);
  const scoped = useScopedClaimActions(options);
  return { ...quote, ...review, handlePromoteRemarkToSpec, ...scoped };
}

export type DeskClaimsState = ReturnType<typeof useDeskClaims>;

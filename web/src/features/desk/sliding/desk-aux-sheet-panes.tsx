import { Activity, PanelLeftClose, RefreshCw, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { C4NodeSheet } from "@/features/desk/c4-node-sheet";
import { DocSheet } from "@/features/desk/sheet-views";
import { StreamToday } from "@/features/stream/stream-today";
import { normalizeSpecSlug } from "@/lib/nav-graph";
import { normalizeKnowledgeDocQuery, type DeskSheet } from "./desk-sheets";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";
import type { DeskPaneProps } from "./pane-props";

function resolveDocMeta(matchedDoc: DeskPaneProps["matchedDoc"], docQuery: string) {
  const normalized = normalizeKnowledgeDocQuery(docQuery) || docQuery;
  const docScope: Record<string, string[]> =
    matchedDoc?.category === "adr"
      ? { adrs: [matchedDoc.code.toUpperCase()] }
      : matchedDoc?.category === "spec"
        ? { capabilities: [normalizeSpecSlug(matchedDoc.code)] }
        : matchedDoc?.affectsC4?.length
          ? { c4_components: matchedDoc.affectsC4 }
          : {};
  const docTopic = matchedDoc
    ? matchedDoc.category === "spec"
      ? normalizeSpecSlug(matchedDoc.code)
      : matchedDoc.code.toLowerCase()
    : normalized.toLowerCase();
  return { docScope, docTopic, docLabel: matchedDoc?.code ?? normalized };
}

export function DocSheetPane({
  sheet,
  matchedDoc,
  props,
  state,
}: {
  sheet: Extract<DeskSheet, { kind: "doc" }>;
  matchedDoc: DeskPaneProps["matchedDoc"];
  props: SlidingDeskProps;
  state: SlidingDeskState;
}) {
  const { docScope, docTopic, docLabel } = resolveDocMeta(matchedDoc, sheet.docQuery);
  return (
    <DocSheet
      doc={matchedDoc}
      missingDocQuery={sheet.docQuery}
      isLive={props.isLive}
      graph={props.realityGraph}
      onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
      onCloseSheet={() => props.onCloseSheet(sheet.id)}
      onOpenC4Node={(nodeId) => props.onStackC4Sheet(nodeId, sheet.id)}
      onOpenDoc={(q) => props.onStackDocSheet(q, sheet.id)}
      onOpenKnowledge={() => props.onOpenZones(sheet.id)}
      onReportDrift={(statement, reason) =>
        state.handleScopedDrift({
          scope: docScope,
          topicKey: docTopic,
          statement,
          reason,
          label: docLabel,
        })
      }
      onUseInPlan={(quote, dest) =>
        state.handleScopedUseInPlan({
          scope: docScope,
          topicKey: docTopic,
          quote,
          dest,
          label: docLabel,
        })
      }
      onDisputeQuote={(quote, reason) =>
        state.handleScopedDrift({
          scope: docScope,
          topicKey: docTopic,
          statement: quote,
          reason,
          label: docLabel,
        })
      }
    />
  );
}

export function C4SheetPane({
  sheet,
  props,
  state,
}: {
  sheet: Extract<DeskSheet, { kind: "c4" }>;
  props: SlidingDeskProps;
  state: SlidingDeskState;
}) {
  return (
    <C4NodeSheet
      nodeId={sheet.nodeId}
      graph={props.realityGraph}
      onOpenC4Node={(nodeId) => props.onStackC4Sheet(nodeId, sheet.id)}
      onOpenDoc={(q) => props.onStackDocSheet(q, sheet.id)}
      onOpenTask={(code) => props.onStackEntitySheet(code, sheet.id)}
      onOpenDiff={(code) => props.onStackDiffSheet(code, sheet.id)}
      onOpenSpec={(code) => props.onStackSpecSheet(code, sheet.id)}
      onReportDrift={(statement, reason) =>
        state.handleScopedDrift({
          scope: { c4_components: [sheet.nodeId] },
          topicKey: `c4:${sheet.nodeId}`,
          statement,
          reason,
          label: `C4 · ${sheet.nodeId}`,
        })
      }
      onUseInPlan={(quote, dest) =>
        state.handleScopedUseInPlan({
          scope: { c4_components: [sheet.nodeId] },
          topicKey: `c4:${sheet.nodeId}`,
          quote,
          dest,
          label: `C4 · ${sheet.nodeId}`,
        })
      }
      onDisputeQuote={(quote, reason) =>
        state.handleScopedDrift({
          scope: { c4_components: [sheet.nodeId] },
          topicKey: `c4:${sheet.nodeId}`,
          statement: quote,
          reason,
          label: `C4 · ${sheet.nodeId}`,
        })
      }
      onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
      onCloseSheet={() => props.onCloseSheet(sheet.id)}
    />
  );
}

export function TodaySheetPane({
  sheetId,
  canClose,
  daySummary,
  entities,
  isInboxZero,
  isLive,
  onRefresh,
  onStackEntitySheet,
  onSwitchToActive,
  onOpenZones,
  onFold,
  onClose,
}: {
  sheetId: string;
  canClose: boolean;
  daySummary: SlidingDeskProps["daySummary"];
  entities: SlidingDeskProps["entities"];
  isInboxZero: boolean;
  isLive: boolean;
  onRefresh: () => void;
  onStackEntitySheet: (code: string, afterSheetId: string) => void;
  onSwitchToActive: () => void;
  onOpenZones: (afterSheetId: string) => void;
  onFold: () => void;
  onClose: () => void;
}) {
  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <header className="shrink-0 flex h-[48px] items-center justify-between gap-2 border-b border-border-subtle px-4">
        <div className="flex items-center gap-2 min-w-0">
          <Activity className="size-4 text-success-fg shrink-0" />
          <span className="text-[14px] font-semibold text-foreground">Сегодня</span>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Button
            variant="ghost"
            size="icon-sm"
            title="Обновить сводку"
            aria-label="Обновить сводку"
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              onRefresh();
            }}
          >
            <RefreshCw className="size-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            data-fold-trigger="true"
            title="Свернуть в корешок"
            aria-label="Свернуть «Сегодня» в корешок"
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              onFold();
            }}
          >
            <PanelLeftClose className="size-3.5" />
          </Button>
          {canClose && (
            <Button
              variant="ghost"
              size="icon-sm"
              data-sheet-close="true"
              title="Закрыть лист (W)"
              aria-label="Закрыть лист"
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onClose();
              }}
            >
              <X className="size-3.5" />
            </Button>
          )}
        </div>
      </header>
      <div className="min-h-0 flex-1 overflow-hidden">
        <StreamToday
          summary={daySummary}
          entities={entities}
          isInboxZero={isInboxZero}
          isLive={isLive}
          frameless
          onRefresh={onRefresh}
          onSelectEntity={(code) => onStackEntitySheet(code, sheetId)}
          onSwitchToThreads={onSwitchToActive}
          onOpenZones={() => onOpenZones(sheetId)}
        />
      </div>
    </div>
  );
}

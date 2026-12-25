import * as React from "react";
import { toast } from "sonner";
import { THEME_PRESETS, type ThemeId, type ThemePreset } from "@/app/theme";
import { Status } from "@/components/dice/status";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { ChatActionCardMessage } from "@/features/coordinator/chat-action-card-message";
import {
  type CoordinatorDispatchStatus,
  getDispatchStatusMeta,
} from "@/features/coordinator/types";
import { AgentEscalationCard } from "@/features/desk/sheets/agent-escalation-card";
import { EntityClaims } from "@/features/desk/sheets/entity-claims";
import { EntitySheetHeader } from "@/features/desk/sheets/entity-sheet-header";
import { RunPassportStrip } from "@/features/desk/sheets/run-passport-strip";
import { PolicyProfileBadge } from "@/features/desk/sheets/sheet-labels";
import { DeskConnectionCard } from "@/features/desk/sliding/desk-connection-card";
import {
  StreamEntityRow,
  type StreamEntityRowProps,
} from "@/features/desk/stream-entity-row";
import { TaskPartsList } from "@/features/task-timeline/task-timeline-parts";
import { cn } from "@/lib/cn";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { useT } from "@/lib/i18n";
import { entityStateMeta } from "@/lib/stream-items";
import type { StreamCollision } from "@/lib/vernier-insights";
import {
  baseMatrixEntity,
  STREAM_WAITING_ENTRIES,
  STREAM_WORK_AND_OTHER_ENTRIES,
  type StreamMatrixEntry,
} from "./card-status-fixtures";
import {
  ALL_PART_ACTIVE_RUNS,
  ALL_PART_STATES,
  CONNECTION_CARDS,
  COORDINATOR_ACTION_CARDS,
  HEADER_MATRIX_ENTITIES,
  MATRIX_CLAIMS,
  PASSPORT_CLEAN_SHEET,
  PASSPORT_WARNINGS_SHEET,
} from "./card-status-secondary-fixtures";

type MatrixFamily =
  | "all"
  | "stream"
  | "headers"
  | "coordinator"
  | "connections"
  | "checks";

type WidthPreset = "360px" | "520px" | "760px";

const WIDTH_PRESETS: readonly WidthPreset[] = ["360px", "520px", "760px"];

const DISPATCH_STATUSES: readonly CoordinatorDispatchStatus[] = [
  "pending_confirm",
  "queued",
  "running",
  "stalled",
  "completed",
  "failed",
  "stopped",
  "skipped",
];

const noop = () => {};

const EMPTY_BATCH_STATE = {
  selectionActive: false,
  greenByTaskCode: new Map(),
  selectedIds: new Set<number>(),
  toggleGreenRequests: noop,
} as unknown as StreamEntityRowProps["batchState"];

const ESCALATION_DEMO_ENTITY = baseMatrixEntity({
  code: "VRN-405",
  number: 405,
  title: "Исключение test-guard при переносе фикстур",
  level: "L3",
  risk: "high",
  isPending: true,
  state: "results_due",
  part: "R1",
  author: "Агент · desk-ui",
  markdownBody:
    "Для прохождения `vernier-uri.test.ts` нужно обновить фикстуру векторов в том же коммите — это задевает периметр `test-guard`.",
  inboxItem: {
    id: "esc-405",
    task: "VRN-405",
    title: "Исключение test-guard",
    kind: "review",
    level: "L3",
    risk: "high",
    riskReason: "A3 critical",
    unread: true,
    status: "pending",
    author: "Агент · desk-ui",
    time: "2м",
    summary: "",
    body: [],
    messages: [],
    unblocks: [],
    paths: [],
    timeline: [],
  },
  liveRef: {
    taskId: "t-405",
    letterId: 505,
    critical: {
      part: "R1",
      before: "Только UI-файлы без изменения тестовых векторов",
      change: "Обновление test/fixtures/vectors.json",
      verdict: null,
    },
  },
});

function MatrixToolbar({
  family,
  onFamilyChange,
  width,
  onWidthChange,
  activeTheme,
  onSelectTheme,
}: {
  family: MatrixFamily;
  onFamilyChange: (next: MatrixFamily) => void;
  width: WidthPreset;
  onWidthChange: (next: WidthPreset) => void;
  activeTheme: ThemePreset;
  onSelectTheme?: (id: ThemeId) => void;
}) {
  const tr = useT();
  const families: readonly [MatrixFamily, string][] = [
    ["all", tr("designSystem.filterAll")],
    ["stream", tr("designSystem.filterStream")],
    ["headers", tr("designSystem.filterHeaders")],
    ["coordinator", tr("designSystem.filterCoordinator")],
    ["connections", tr("designSystem.filterConnections")],
    ["checks", tr("designSystem.filterChecks")],
  ];

  return (
    <div
      data-card-matrix-toolbar="true"
      className="space-y-2.5 rounded-2xl border border-border bg-surface p-3.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div role="group" aria-label={tr("designSystem.tabCardMatrix")} className="flex flex-wrap items-center gap-1">
          {families.map(([id, label]) => (
            <button
              key={id}
              type="button"
              aria-pressed={family === id}
              onClick={() => onFamilyChange(id)}
              className={cn(
                "inline-flex h-6 items-center rounded-md border px-2 text-[11.5px] font-medium transition-colors cursor-pointer",
                family === id
                  ? "border-border-strong bg-surface-subtle text-foreground"
                  : "border-transparent text-muted-foreground hover:bg-surface-subtle/60 hover:text-foreground",
              )}
            >
              {label}
            </button>
          ))}
        </div>

        <div className="flex items-center gap-1.5">
          <span className="text-[11px] text-muted-foreground">{tr("designSystem.widthLabel")}:</span>
          <div role="group" aria-label={tr("designSystem.widthLabel")} className="flex items-center gap-1">
            {WIDTH_PRESETS.map((preset) => (
              <button
                key={preset}
                type="button"
                aria-pressed={width === preset}
                onClick={() => onWidthChange(preset)}
                className={cn(
                  "inline-flex h-6 items-center rounded-md border px-2 font-mono text-[11px] font-medium transition-colors cursor-pointer",
                  width === preset
                    ? "border-border-strong bg-surface-subtle text-foreground"
                    : "border-transparent text-muted-foreground hover:bg-surface-subtle/60 hover:text-foreground",
                )}
              >
                {preset}
              </button>
            ))}
          </div>
        </div>
      </div>

      {onSelectTheme && (
        <div className="flex flex-wrap items-center gap-1.5 border-t border-border-subtle pt-2.5">
          <span className="mr-1 text-[11px] text-muted-foreground">{tr("designSystem.themeLabel")}:</span>
          {THEME_PRESETS.map((preset) => {
            const active = preset.id === activeTheme.id;
            return (
              <button
                key={preset.id}
                type="button"
                aria-pressed={active}
                onClick={() => onSelectTheme(preset.id)}
                className={cn(
                  "inline-flex h-6 items-center gap-1.5 rounded-full border px-2 text-[11px] font-medium transition-colors cursor-pointer",
                  active
                    ? "border-foreground/50 bg-surface-subtle text-foreground"
                    : "border-border-subtle bg-surface text-muted-foreground hover:border-border hover:text-foreground",
                )}
              >
                <span
                  aria-hidden="true"
                  className="size-2.5 rounded-full border border-border-strong/50"
                  style={{ backgroundColor: preset.canvasHex }}
                />
                <span>{preset.label}</span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

function StreamRowsBlock({
  title,
  entries,
  width,
}: {
  title: string;
  entries: StreamMatrixEntry[];
  width: WidthPreset;
}) {
  const hoveredRef = React.useRef<string | null>(null);
  const allEntities = React.useMemo(() => entries.map((e) => e.entity), [entries]);

  return (
    <DisclosureSection title={title} count={entries.length} defaultOpen divided={false}>
      <div className="p-3">
        <div
          style={{ maxWidth: width }}
          className="overflow-hidden rounded-xl border border-border/80 bg-surface divide-y divide-border-subtle/75 transition-[max-width] duration-200"
        >
          {entries.map((entry) => {
            const colMap = new Map<string, StreamCollision[]>();
            if (entry.collisions?.length) colMap.set(entry.entity.code, entry.collisions);
            return (
              <div key={entry.id} data-matrix-entry={entry.id}>
                <div className="bg-surface-subtle/35 px-3 py-1 font-mono text-[10px] text-muted-foreground">
                  {entry.caption}
                </div>
                <StreamEntityRow
                  item={entry.entity}
                  variant={entry.variant}
                  entities={allEntities}
                  sheets={[]}
                  remarkCounts={
                    entry.remarkCount ? { [entry.entity.code]: entry.remarkCount } : undefined
                  }
                  activeCollisionsByCode={colMap}
                  batchState={EMPTY_BATCH_STATE}
                  query=""
                  hoveredCodeRef={hoveredRef}
                  onOpenEntity={(code) => toast.info(`Открыть ${code}`)}
                  onStackEntity={(code) => toast.info(`Добавить в стек ${code}`)}
                />
              </div>
            );
          })}
        </div>
      </div>
    </DisclosureSection>
  );
}

function HeadersAndPartsBlock({ width }: { width: WidthPreset }) {
  const allHeaderEntities = React.useMemo(
    () => HEADER_MATRIX_ENTITIES.map((h) => h.entity),
    [],
  );

  return (
    <div className="space-y-4">
      <DisclosureSection
        title="AgentEscalationCard — эскалация A3 вплотную с текстом от агента"
        defaultOpen
        divided={false}
      >
        <div className="p-3">
          <div style={{ maxWidth: width }} className="transition-[max-width] duration-200">
            <AgentEscalationCard
              entity={ESCALATION_DEMO_ENTITY}
              onAnswerQuestion={noop}
              onDecideCritical={(_, v) => toast.info(`A3: ${v}`)}
              onOpenReturnDialog={() => toast.info("Возврат")}
            />
          </div>
        </div>
      </DisclosureSection>

      <DisclosureSection
        title="EntitySheetHeader — гейты, каналы, сессии и блокировки"
        count={HEADER_MATRIX_ENTITIES.length}
        defaultOpen
        divided={false}
      >
        <div className="space-y-3 p-3">
          {HEADER_MATRIX_ENTITIES.map(({ caption, entity }) => (
            <div
              key={entity.code}
              style={{ maxWidth: width }}
              className="overflow-hidden rounded-xl border border-border bg-surface transition-[max-width] duration-200"
            >
              <div className="bg-surface-subtle/35 px-3 py-1 font-mono text-[10px] text-muted-foreground">
                {caption}
              </div>
              <EntitySheetHeader
                entity={entity}
                allEntities={allHeaderEntities}
                diffOpen={false}
                specOpen={false}
                canClose
                onOpenDiffSheet={noop}
                onOpenSpecSheet={noop}
                onOpenRelatedTask={noop}
                onCloseSheet={noop}
                onOpenCloseDialog={noop}
                lc={LEVEL_COLOR[entity.level]}
                meta={entityStateMeta(entity)}
                hasSpecOrPlan={false}
              />
            </div>
          ))}
        </div>
      </DisclosureSection>

      <DisclosureSection
        title="TaskPartsList — все 8 состояний part_progress (чеклист-таблица)"
        count={ALL_PART_STATES.length}
        defaultOpen
        divided={false}
      >
        <div className="p-3">
          <div style={{ maxWidth: width }} className="transition-[max-width] duration-200">
            <TaskPartsList
              parts={ALL_PART_STATES}
              runs={ALL_PART_ACTIVE_RUNS}
              showHeader
              clampPartText={false}
              containerClassName="overflow-hidden rounded-xl border border-border bg-surface divide-y divide-border-subtle/75"
              itemTextClassName="text-[12.5px]"
              pendingIconClassName="text-muted-foreground/60"
            />
          </div>
        </div>
      </DisclosureSection>
    </div>
  );
}

function CoordinatorMatrixBlock({ width }: { width: WidthPreset }) {
  return (
    <div className="space-y-4">
      <DisclosureSection
        title="Dispatch Statuses — все 8 статусов воркеров"
        count={DISPATCH_STATUSES.length}
        defaultOpen
        divided={false}
      >
        <div className="flex flex-wrap items-center gap-2 p-3.5">
          {DISPATCH_STATUSES.map((st) => {
            const meta = getDispatchStatusMeta(st);
            return (
              <div key={st} className="inline-flex items-center gap-1.5 rounded-lg border border-border-subtle bg-surface-subtle/40 px-2 py-1">
                <Status variant={meta.variant} ping={meta.ping}>
                  {meta.label}
                </Status>
                <span className="font-mono text-[10px] text-muted-foreground">{st}</span>
              </div>
            );
          })}
        </div>
      </DisclosureSection>

      <DisclosureSection
        title="ChatActionCardMessage — статусы карточек Координатора"
        count={COORDINATOR_ACTION_CARDS.length}
        defaultOpen
        divided={false}
      >
        <div className="space-y-3 p-3">
          {COORDINATOR_ACTION_CARDS.map(({ caption, card, expiredReason, isLatestTurn }) => (
            <div key={card.id} style={{ maxWidth: width }} className="space-y-1 transition-[max-width] duration-200">
              <div className="font-mono text-[10px] text-muted-foreground">{caption}</div>
              <ChatActionCardMessage
                card={card}
                expiredReason={expiredReason}
                isLatestTurn={isLatestTurn}
                enabled
                busyAction={null}
                onDecide={(id, req) => toast.info(`Card #${id}: ${req.decision}`)}
                onOpenTask={(code) => toast.info(`Открыть ${code}`)}
              />
            </div>
          ))}
        </div>
      </DisclosureSection>
    </div>
  );
}

function ConnectionsAndChecksBlock({
  showConnections,
  showChecks,
  width,
}: {
  showConnections: boolean;
  showChecks: boolean;
  width: WidthPreset;
}) {
  return (
    <div className="space-y-4">
      {showConnections && (
        <DisclosureSection
          title="DeskConnectionCard — конфликты, OOB, C4 verified/missing, ADR"
          count={CONNECTION_CARDS.length}
          defaultOpen
          divided={false}
        >
          <div style={{ maxWidth: width }} className="grid gap-2 p-3 sm:grid-cols-2 transition-[max-width] duration-200">
            {CONNECTION_CARDS.map((card) => (
              <DeskConnectionCard key={card.id} card={card} onHoverLinkSheet={noop} />
            ))}
          </div>
        </DisclosureSection>
      )}

      {showChecks && (
        <div style={{ maxWidth: width }} className="space-y-3 transition-[max-width] duration-200">
          <div className="space-y-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <PolicyProfileBadge profile="standard" level="A1" />
              <PolicyProfileBadge profile="strict" level="A3" />
              <PolicyProfileBadge profile="fail-closed" level="A4" matchedRules={["security/auth"]} />
            </div>
            <RunPassportStrip
              factSheet={PASSPORT_CLEAN_SHEET}
              testGuardPassed
              checkOutcomes={[{ source: "eval", check_key: "bun test", passed: true, exit_code: 0, duration_ms: 900 }]}
            />
            <RunPassportStrip
              factSheet={PASSPORT_WARNINGS_SHEET}
              testGuardPassed={false}
              checkOutcomes={[
                { source: "eval", check_key: "bun test", passed: true, exit_code: 0, duration_ms: 900 },
                { source: "eval", check_key: "biome", passed: false, exit_code: 1, duration_ms: 120 },
              ]}
            />
          </div>

          <EntityClaims
            onAttestClaim={noop}
            attestingClaimId={null}
            taskClaims={MATRIX_CLAIMS}
            handleClaimAttest={async (id, rel) => {
              toast.info(`Claim ${id}: ${rel}`);
            }}
            restoreHiddenClaims={noop}
            visibleClaims={MATRIX_CLAIMS}
            hiddenClaimsCount={0}
          />
        </div>
      )}
    </div>
  );
}

export function CardStatusMatrix({
  activeTheme,
  onSelectTheme,
}: {
  activeTheme: ThemePreset;
  onSelectTheme?: (id: ThemeId) => void;
}) {
  const [family, setFamily] = React.useState<MatrixFamily>("all");
  const [width, setWidth] = React.useState<WidthPreset>("520px");

  return (
    <div data-card-status-matrix="true" className="space-y-5">
      <MatrixToolbar
        family={family}
        onFamilyChange={setFamily}
        width={width}
        onWidthChange={setWidth}
        activeTheme={activeTheme}
        onSelectTheme={onSelectTheme}
      />

      {(family === "all" || family === "stream") && (
        <div className="space-y-4">
          <StreamRowsBlock
            title="Поток: Ожидают решения (A1–A4, блок слияния, коллизии, live-воркер)"
            entries={STREAM_WAITING_ENTRIES}
            width={width}
          />
          <StreamRowsBlock
            title="Поток: В работе, внешние, обслуживание и архив"
            entries={STREAM_WORK_AND_OTHER_ENTRIES}
            width={width}
          />
        </div>
      )}

      {(family === "all" || family === "headers") && (
        <HeadersAndPartsBlock width={width} />
      )}

      {(family === "all" || family === "coordinator") && (
        <CoordinatorMatrixBlock width={width} />
      )}

      {(family === "all" || family === "connections" || family === "checks") && (
        <ConnectionsAndChecksBlock
          showConnections={family === "all" || family === "connections"}
          showChecks={family === "all" || family === "checks"}
          width={width}
        />
      )}
    </div>
  );
}

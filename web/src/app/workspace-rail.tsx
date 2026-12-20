import { Check, ChevronDown, FolderGit2, Palette, Radio } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import type { DataMode } from "@/api/use-desk-data";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { setCoordinatorLiveMode } from "@/features/coordinator/coordinator-events";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { OnboardingSkillsDriftChip } from "@/features/onboarding/onboarding-dialog";
import { cn } from "@/lib/cn";
import { useHoveredLinkSheet } from "@/lib/hover-link-store";
import { useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { LiveBinaryStaleIndicator } from "./binary-stale-banner";
import type { useDeskNavigation } from "./use-desk-navigation";
import { useTabDragReorder } from "./use-tab-drag-reorder";
import { WorkspaceBranchControl } from "./workspace-branch-control";
import { WorkspaceSheetTabs } from "./workspace-sheet-tabs";

export interface ProjectItem {
  id: string;
  name: string;
  branch: string;
}

function VernierMark() {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      className="size-3.5"
    >
      <path
        d="M2.5 6h11M4.5 3.5V6M7.5 4.5V6M10.5 3.5V6M12.5 4.5V6"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinecap="round"
      />
      <path
        d="M2.5 10h11M5.5 10v2.5M8.2 10v1.6M10.5 10v2.5"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinecap="round"
        opacity="0.7"
      />
      <path
        d="M10.5 3.5v9"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
      />
    </svg>
  );
}

function ProjectBadgeControl({
  availableProjects,
  project,
  setProject,
  displayProject,
  statusDotClass,
  dataMode,
  setDataMode,
  kitOpen,
  setKitOpen,
  rev,
}: Pick<
  WorkspaceRailProps,
  | "availableProjects"
  | "project"
  | "setProject"
  | "displayProject"
  | "statusDotClass"
  | "dataMode"
  | "setDataMode"
  | "kitOpen"
  | "setKitOpen"
  | "rev"
>) {
  const t = useT();
  if (availableProjects.length <= 1) {
    return (
      <Tooltip content={`${displayProject} · ${t("header.modeLive")} · r${rev}`}>
        <div
          data-project-badge="live"
          className="inline-flex h-7 shrink-0 items-center gap-2 rounded-xl px-2 text-left select-none"
        >
          <span className="relative flex size-5 shrink-0 items-center justify-center rounded-md bg-primary text-[10px] font-bold text-primary-foreground coss-keycap-primary dark:border dark:border-border-strong dark:bg-surface-subtle dark:text-foreground">
            <VernierMark />
            <span
              className={cn(
                "absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-surface",
                statusDotClass,
              )}
            />
          </span>
          <span className="hidden md:inline max-w-[140px] truncate text-[12px] font-semibold text-foreground">
            {displayProject}
          </span>
        </div>
      </Tooltip>
    );
  }
  return (
    <Menu>
      <MenuTrigger
        render={
          <button
            type="button"
            aria-label={t("header.project", { name: displayProject })}
            className="inline-flex h-7 shrink-0 items-center gap-2 rounded-xl px-2 text-left hover:bg-surface-hover/70 active:scale-[0.98] transition-all cursor-pointer"
          >
            <span className="relative flex size-5 shrink-0 items-center justify-center rounded-md bg-primary text-[10px] font-bold text-primary-foreground coss-keycap-primary dark:border dark:border-border-strong dark:bg-surface-subtle dark:text-foreground">
              <VernierMark />
              <span
                className={cn(
                  "absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-surface",
                  statusDotClass,
                )}
              />
            </span>
            <span className="hidden md:inline max-w-[126px] truncate text-[12px] font-semibold text-foreground">
              {displayProject}
            </span>
            <ChevronDown className="size-3 text-muted-foreground shrink-0" />
          </button>
        }
      />
      <MenuContent align="start">
        {availableProjects.map((p) => (
          <MenuItem
            key={p.id}
            onClick={() => {
              setProject(p);
              toast.info(t("header.project", { name: p.name }));
            }}
          >
            <FolderGit2 />
            <span className="flex-1 truncate">{p.name}</span>
            {p.id === project.id && (
              <Check className="size-3.5 text-foreground" />
            )}
          </MenuItem>
        ))}
        <MenuSeparator />
        <MenuItem
          onClick={() => setDataMode((m) => (m === "live" ? "demo" : "live"))}
        >
          <Radio />
          <span className="flex-1">
            {t("header.mode", {
              mode:
                dataMode === "live"
                  ? t("header.modeLive")
                  : t("header.modeDemo"),
            })}
          </span>
          <span className="font-mono text-[10px] text-muted-foreground">
            r{rev}
          </span>
        </MenuItem>
        <MenuItem onClick={() => setKitOpen((v) => !v)}>
          <Palette />
          {kitOpen ? t("nav.backToDesk") : t("nav.designSystem")}
        </MenuItem>
      </MenuContent>
    </Menu>
  );
}

interface WorkspaceRailProps {
  availableProjects: ProjectItem[];
  project: ProjectItem;
  setProject: (project: ProjectItem) => void;
  displayProject: string;
  activeBranch: string;
  baseBranch?: string;
  checkoutBranch?: string;
  checkoutDirty?: boolean;
  onBranchChanged?: () => void;
  statusDotClass: string;
  dataMode: DataMode;
  liveReady?: boolean;
  setDataMode: React.Dispatch<React.SetStateAction<DataMode>>;
  kitOpen: boolean;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
  rev: number;
  pendingCount: number;
  linkedSheetId?: string | null;
  setLinkedSheetId: (
    next: string | null | ((cur: string | null) => string | null),
  ) => void;
  setActiveOverlay: (overlay: DeskOverlayMode) => void;
  navigation: Pick<
    ReturnType<typeof useDeskNavigation>,
    | "sheets"
    | "sheetsRef"
    | "focusedSheetId"
    | "evictedMidSheets"
    | "openStreamSheet"
    | "focusAndUnfold"
    | "closeSheet"
    | "reorderSheet"
    | "restoreEvictedSheet"
    | "keepOnlyFocused"
  >;
}

function useSyncLiveMode(dataMode: DataMode) {
  React.useEffect(() => {
    setCoordinatorLiveMode(dataMode === "live");
  }, [dataMode]);
}

function useTabRailScroll(
  focusedSheetId: string,
  sheetsCount: number,
  tabItemRefs: React.RefObject<Map<string, HTMLDivElement>>,
  tabRailElRef: React.RefObject<HTMLDivElement | null>,
) {
  // Keep the focused sheet tab scrolled cleanly into view inside the top glass rail (after layout & on resize!)
  const scrollActiveTabIntoView = React.useCallback(
    (behavior: ScrollBehavior) => {
      const activeEl = tabItemRefs.current.get(focusedSheetId);
      if (!activeEl) return;
      activeEl.scrollIntoView({ inline: "end", block: "nearest", behavior });
    },
    [focusedSheetId, tabItemRefs],
  );

  React.useEffect(() => {
    const frame = requestAnimationFrame(() =>
      scrollActiveTabIntoView("smooth"),
    );
    return () => cancelAnimationFrame(frame);
  }, [scrollActiveTabIntoView, sheetsCount]);

  React.useEffect(() => {
    const rail = tabRailElRef.current;
    if (!rail || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => scrollActiveTabIntoView("auto"));
    ro.observe(rail);
    return () => ro.disconnect();
  }, [scrollActiveTabIntoView, tabRailElRef]);
}

export function WorkspaceRail({
  availableProjects,
  project,
  setProject,
  displayProject,
  activeBranch,
  baseBranch,
  checkoutBranch,
  checkoutDirty,
  onBranchChanged,
  statusDotClass,
  dataMode,
  liveReady,
  setDataMode,
  kitOpen,
  setKitOpen,
  rev,
  pendingCount,
  linkedSheetId: propLinkedSheetId,
  setLinkedSheetId,
  setActiveOverlay,
  navigation,
}: WorkspaceRailProps) {
  const t = useT();
  const storeLinkedSheetId = useHoveredLinkSheet();
  const linkedSheetId = propLinkedSheetId ?? storeLinkedSheetId;
  useSyncLiveMode(dataMode);
  const {
    sheets,
    sheetsRef,
    focusedSheetId,
    focusAndUnfold,
    reorderSheet,
    keepOnlyFocused,
  } = navigation;
  const tabItemRefs = React.useRef<Map<string, HTMLDivElement>>(new Map());
  const tabButtonRefs = React.useRef<Map<string, HTMLButtonElement>>(new Map());
  const tabRailElRef = React.useRef<HTMLDivElement | null>(null);
  const { draggingTab, pointerFocusedTabRef, handleTabPointerDown } =
    useTabDragReorder({
      sheetsRef,
      tabItemRefs,
      reorderSheet,
      focusAndUnfold,
      setActiveOverlay,
    });
  const tabRailRef = useScrollFadeCallback<HTMLDivElement>(
    "x",
    { fadeSize: 26, disabled: Boolean(draggingTab) },
    tabRailElRef,
  );
  useTabRailScroll(focusedSheetId, sheets.length, tabItemRefs, tabRailElRef);
  const hasStreamOpen = sheets.some((s) => s.kind === "stream");

  return (
    <>
      <div className="desk-glass-island pointer-events-auto flex h-[38px] min-w-0 max-w-[860px] items-center gap-1.5 rounded-2xl px-1.5">
        <ProjectBadgeControl
          availableProjects={availableProjects}
          project={project}
          setProject={setProject}
          displayProject={displayProject}
          statusDotClass={statusDotClass}
          dataMode={dataMode}
          setDataMode={setDataMode}
          kitOpen={kitOpen}
          setKitOpen={setKitOpen}
          rev={rev}
        />

        <WorkspaceBranchControl
          dataMode={dataMode}
          liveReady={liveReady ?? dataMode === "live"}
          activeBranch={activeBranch}
          baseBranch={baseBranch}
          checkoutBranch={checkoutBranch}
          checkoutDirty={checkoutDirty}
          rev={rev}
          onBranchChanged={onBranchChanged}
        />

        <span className="h-4 w-px bg-border-subtle shrink-0" />

        {!kitOpen && (
          <WorkspaceSheetTabs
            navigation={navigation}
            tabRailRef={tabRailRef}
            tabItemRefs={tabItemRefs}
            tabButtonRefs={tabButtonRefs}
            draggingTab={draggingTab}
            pointerFocusedTabRef={pointerFocusedTabRef}
            handleTabPointerDown={handleTabPointerDown}
            linkedSheetId={linkedSheetId}
            setLinkedSheetId={setLinkedSheetId}
            setActiveOverlay={setActiveOverlay}
            hasStreamOpen={hasStreamOpen}
            pendingCount={pendingCount}
          />
        )}
        {!kitOpen && sheets.length >= 3 && (
          <button
            type="button"
            onClick={keepOnlyFocused}
            className="hidden xl:inline-flex shrink-0 rounded-lg px-2 py-1 text-[10.5px] whitespace-nowrap text-muted-foreground hover:bg-surface-hover/70 hover:text-foreground active:scale-[0.97] transition-all cursor-pointer"
          >
            {t("nav.keepOnlyFocused")}
          </button>
        )}
      </div>
      <LiveBinaryStaleIndicator enabled={dataMode === "live"} />
      <OnboardingSkillsDriftChip
        enabled={dataMode === "live" && Boolean(liveReady)}
      />
    </>
  );
}

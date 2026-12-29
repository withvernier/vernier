import { Check, ChevronDown, FolderGit2, Palette, Radio } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { detectProjectBasePath } from "@/api/desk/auth-session";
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
import { OnboardingSkillsDriftChip } from "@/features/onboarding/onboarding-skills-drift-chip";
import { cn } from "@/lib/cn";
import { useHoveredLinkSheet } from "@/lib/hover-link-store";
import { type Locale, t as translate, useLocale, useT } from "@/lib/i18n";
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
  slug?: string;
  port?: number;
  href?: string;
}

const LOCAL_WORKSPACE_FALLBACK_PROTOCOL = "http:";
const LOCAL_WORKSPACE_FALLBACK_HOSTNAME = "127.0.0.1";

function normalizeWorkspaceProtocol(raw: string): string {
  const trimmed = raw.trim().toLowerCase();
  const withColon = trimmed && !trimmed.endsWith(":") ? `${trimmed}:` : trimmed;
  return withColon === "http:" || withColon === "https:"
    ? withColon
    : LOCAL_WORKSPACE_FALLBACK_PROTOCOL;
}

function formatWorkspaceHostname(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed || /[\s/?#@]/.test(trimmed)) {
    return LOCAL_WORKSPACE_FALLBACK_HOSTNAME;
  }
  if (trimmed.startsWith("[") && trimmed.endsWith("]")) {
    return trimmed;
  }
  if (trimmed.includes(":")) {
    return trimmed.indexOf(":") !== trimmed.lastIndexOf(":")
      ? `[${trimmed}]`
      : LOCAL_WORKSPACE_FALLBACK_HOSTNAME;
  }
  return trimmed;
}

function resolveWorkspaceOriginParts(opts: {
  currentProtocol?: string;
  currentHostname?: string;
}): { protocol: string; hostname: string } {
  const winLoc = typeof window !== "undefined" ? window.location : undefined;
  const winProtocol = (winLoc?.protocol ?? "").trim().toLowerCase();
  const hasHttpWindowLocation =
    winProtocol === "http:" || winProtocol === "https:";
  const protocol = normalizeWorkspaceProtocol(
    opts.currentProtocol ?? (hasHttpWindowLocation ? winProtocol : ""),
  );
  const hostname = formatWorkspaceHostname(
    opts.currentHostname ??
      (hasHttpWindowLocation ? (winLoc?.hostname ?? "") : ""),
  );
  return { protocol, hostname };
}

export function buildProjectSwitcherHref(
  entry: { id: string; name: string; port?: number },
  opts: {
    isRemote: boolean;
    currentPathname?: string;
    currentProtocol?: string;
    currentHostname?: string;
  },
): string {
  const slug = encodeURIComponent(entry.id.trim());
  if (opts.isRemote || Boolean(detectProjectBasePath(opts.currentPathname))) {
    return `/p/${slug}/`;
  }
  if (
    typeof entry.port === "number" &&
    Number.isInteger(entry.port) &&
    entry.port > 0 &&
    entry.port <= 65535
  ) {
    const { protocol, hostname } = resolveWorkspaceOriginParts(opts);
    return `${protocol}//${hostname}:${entry.port}/`;
  }
  return `/p/${slug}/`;
}

export function buildLiveProjectItems(params: {
  projects?: ReadonlyArray<{ id: string; name: string; port?: number }>;
  currentProjectId?: string;
  currentProjectName: string;
  liveBranch: string;
  isRemote: boolean;
  currentPathname?: string;
  currentProtocol?: string;
  currentHostname?: string;
}): ProjectItem[] {
  const {
    projects,
    currentProjectId,
    currentProjectName,
    liveBranch,
    isRemote,
    currentPathname,
    currentProtocol,
    currentHostname,
  } = params;
  if (projects && projects.length > 0) {
    return projects.map((entry) => {
      const isCurrent =
        entry.id === currentProjectId || entry.name === currentProjectName;
      return {
        id: entry.id,
        name: entry.name || entry.id,
        branch: isCurrent ? liveBranch : "",
        slug: entry.id,
        port: entry.port,
        href: buildProjectSwitcherHref(entry, {
          isRemote,
          currentPathname,
          currentProtocol,
          currentHostname,
        }),
      };
    });
  }
  const fallbackName = currentProjectName.trim() || "Vernier Desk";
  return [
    {
      id: currentProjectId?.trim() || "live",
      name: fallbackName,
      branch: liveBranch,
    },
  ];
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

function ProjectBadgeMark({ statusDotClass }: { statusDotClass: string }) {
  return (
    <span className="relative flex size-5 shrink-0 items-center justify-center rounded-md bg-primary text-[10px] font-bold text-primary-foreground coss-keycap-primary dark:border dark:border-border-strong dark:bg-surface-subtle dark:text-foreground">
      <VernierMark />
      <span
        className={cn(
          "absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-surface",
          statusDotClass,
        )}
      />
    </span>
  );
}

export function formatProjectConnectionLabel(
  dataMode: DataMode,
  locale: Locale,
): string {
  if (dataMode === "demo") {
    return translate("header.modeDemo", undefined, locale);
  }
  return translate("header.statusConnected", undefined, locale);
}

function ProjectSwitcherMenuContent({
  availableProjects,
  project,
  displayProject,
  dataMode,
  setDataMode,
  kitOpen,
  setKitOpen,
  rev,
  connectionLabel,
  onChooseProject,
}: Pick<
  WorkspaceRailProps,
  "availableProjects" | "project" | "displayProject" | "dataMode" | "setDataMode" | "kitOpen" | "setKitOpen" | "rev"
> & {
  connectionLabel: string;
  onChooseProject: (p: ProjectItem, isCurrent: boolean) => void;
}) {
  const t = useT();
  return (
    <MenuContent align="start">
      {availableProjects.map((p) => {
        const isCurrent = p.id === project.id || p.name === displayProject;
        return (
          <MenuItem
            key={p.id}
            data-project-option={p.id}
            onClick={() => onChooseProject(p, isCurrent)}
          >
            <FolderGit2 />
            <span className="flex-1 truncate">{p.name}</span>
            {p.href?.startsWith("/p/") && (
              <span className="font-mono text-[10px] text-muted-foreground">
                {p.href.replace(/\/$/, "")}
              </span>
            )}
            {isCurrent && <Check className="size-3.5 text-foreground" />}
          </MenuItem>
        );
      })}
      <MenuSeparator />
      <MenuItem onClick={() => setDataMode((m) => (m === "live" ? "demo" : "live"))}>
        <Radio />
        <span className="flex-1">
          {t("header.mode", {
            mode: dataMode === "live" ? t("header.modeLive") : t("header.modeDemo"),
          })}
        </span>
        <span className="text-[10.5px] text-muted-foreground">{connectionLabel}</span>
      </MenuItem>
      <MenuItem onClick={() => setKitOpen((v) => !v)}>
        <Palette />
        {kitOpen ? t("nav.backToDesk") : t("nav.designSystem")}
      </MenuItem>
      {rev > 0 && (
        <>
          <MenuSeparator />
          <div
            data-project-menu-diagnostic="true"
            className="px-2.5 py-0.5 text-[10px] text-muted-foreground/65 select-none"
          >
            {connectionLabel} · sync #{rev}
          </div>
        </>
      )}
    </MenuContent>
  );
}

function ProjectBadgeControl({
  availableProjects,
  project,
  setProject,
  onSelectProject,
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
  | "onSelectProject"
  | "displayProject"
  | "statusDotClass"
  | "dataMode"
  | "setDataMode"
  | "kitOpen"
  | "setKitOpen"
  | "rev"
>) {
  const t = useT();
  const [locale] = useLocale();
  const connectionLabel = formatProjectConnectionLabel(dataMode, locale);
  if (availableProjects.length <= 1) {
    const badgeSummary = `${displayProject} · ${connectionLabel}`;
    return (
      <Tooltip content={badgeSummary}>
        <div
          data-project-badge={dataMode}
          data-connection-status={connectionLabel}
          aria-label={badgeSummary}
          className="inline-flex h-7 shrink-0 items-center gap-2 rounded-xl px-2 text-left select-none"
        >
          <ProjectBadgeMark statusDotClass={statusDotClass} />
          <span className="hidden xl:inline max-w-[126px] truncate text-[12px] font-semibold text-foreground">
            {displayProject}
          </span>
        </div>
      </Tooltip>
    );
  }

  const handleChooseProject = (p: ProjectItem, isCurrent: boolean) => {
    if (onSelectProject) {
      onSelectProject(p);
      return;
    }
    if (dataMode === "live" && p.href && !isCurrent && typeof window !== "undefined") {
      window.location.assign(p.href);
      return;
    }
    setProject(p);
    toast.info(t("header.project", { name: p.name }));
  };

  return (
    <Menu>
      <MenuTrigger
        render={
          <button
            type="button"
            data-project-switcher-trigger="true"
            data-connection-status={connectionLabel}
            aria-label={`${t("header.project", { name: displayProject })} · ${connectionLabel}`}
            className="inline-flex h-7 shrink-0 items-center gap-2 rounded-xl px-2 text-left hover:bg-surface-hover/70 active:scale-[0.98] transition-all cursor-pointer"
          >
            <ProjectBadgeMark statusDotClass={statusDotClass} />
            <span className="hidden xl:inline max-w-[118px] truncate text-[12px] font-semibold text-foreground">
              {displayProject}
            </span>
            <ChevronDown className="size-3 text-muted-foreground shrink-0" />
          </button>
        }
      />
      <ProjectSwitcherMenuContent
        availableProjects={availableProjects}
        project={project}
        displayProject={displayProject}
        dataMode={dataMode}
        setDataMode={setDataMode}
        kitOpen={kitOpen}
        setKitOpen={setKitOpen}
        rev={rev}
        connectionLabel={connectionLabel}
        onChooseProject={handleChooseProject}
      />
    </Menu>
  );
}

interface WorkspaceRailProps {
  availableProjects: ProjectItem[];
  project: ProjectItem;
  setProject: (project: ProjectItem) => void;
  onSelectProject?: (project: ProjectItem) => void;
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
  activeOverlay?: DeskOverlayMode;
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
      activeEl.scrollIntoView({ inline: "nearest", block: "nearest", behavior });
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
  onSelectProject,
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
  activeOverlay = null,
  setActiveOverlay,
  navigation,
}: WorkspaceRailProps) {
  const storeLinkedSheetId = useHoveredLinkSheet();
  const linkedSheetId = propLinkedSheetId ?? storeLinkedSheetId;
  useSyncLiveMode(dataMode);
  const {
    sheets,
    sheetsRef,
    focusedSheetId,
    focusAndUnfold,
    reorderSheet,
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
      <div className="desk-glass-island pointer-events-auto flex h-[38px] min-w-0 max-w-[920px] items-center gap-1.5 rounded-2xl px-1.5">
        <ProjectBadgeControl
          availableProjects={availableProjects}
          project={project}
          setProject={setProject}
          onSelectProject={onSelectProject}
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
            overlayActive={activeOverlay !== null}
            setActiveOverlay={setActiveOverlay}
            hasStreamOpen={hasStreamOpen}
            pendingCount={pendingCount}
          />
        )}
      </div>
      <LiveBinaryStaleIndicator enabled={dataMode === "live"} />
      <OnboardingSkillsDriftChip
        enabled={dataMode === "live" && Boolean(liveReady)}
      />
    </>
  );
}

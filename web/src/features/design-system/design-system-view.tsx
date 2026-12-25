import * as React from "react";
import {
  Check, ChevronDown, Layers, Palette, RefreshCw, Sparkles, Terminal, Zap,
} from "lucide-react";
import { toast } from "sonner";
import { useGetRevision } from "@/api/generated/desk";
import {
  DEFAULT_DARK_THEME,
  DEFAULT_LIGHT_THEME,
  isThemeId,
  THEME_PRESET_BY_ID,
  type ThemeId,
  type ThemePreset,
} from "@/app/theme";
import {
  ActionBar, ActionBarGroup, ActionBarSelection, ActionBarSeparator,
} from "@/components/dice/action-bar";
import { SelectionToolbar } from "@/components/dice/selection-toolbar";
import { Status } from "@/components/dice/status";
import { Timeline, TimelineItem } from "@/components/dice/timeline";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle,
} from "@/components/ui/card";
import {
  Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { Tabs, TabsList, TabsTab } from "@/components/ui/tabs";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { CardStatusMatrix } from "./card-status-matrix";

const SWATCHES = [
  { name: "Canvas", token: "--canvas", cls: "bg-canvas" },
  { name: "Surface", token: "--surface", cls: "bg-surface" },
  { name: "Subtle", token: "--surface-subtle", cls: "bg-surface-subtle" },
  { name: "Primary", token: "--primary", cls: "bg-primary" },
  { name: "Success", token: "--success-bg", cls: "bg-success-bg border-success-border" },
  { name: "Warning", token: "--warning-bg", cls: "bg-warning-bg border-warning-border" },
  { name: "Danger", token: "--danger-bg", cls: "bg-danger-bg border-danger-border" },
  { name: "Info", token: "--info-bg", cls: "bg-info-bg border-info-border" },
];

const ORVAL_HOOKS = [
  { name: "useGetState()", endpoint: "GET /api/state", kind: "Query" },
  { name: "useGetRevision()", endpoint: "GET /api/revision", kind: "Query" },
  { name: "useGetKnowledge()", endpoint: "GET /api/knowledge", kind: "Query" },
  { name: "useGetPlanDiff(id)", endpoint: "GET /api/plan-diff/{id}", kind: "Query" },
  { name: "useGetDaySummary()", endpoint: "GET /api/day", kind: "Query" },
  { name: "usePostAction()", endpoint: "POST /api/action", kind: "Mutation" },
  { name: "usePostGitMerge()", endpoint: "POST /api/git/merge", kind: "Mutation" },
  { name: "usePostSearchUniversal()", endpoint: "POST /api/search/universal", kind: "Mutation" },
];

function readActiveThemePreset(explicit?: ThemePreset): ThemePreset {
  if (explicit) return explicit;
  if (typeof document !== "undefined") {
    const raw = document.documentElement.dataset.theme;
    if (raw && isThemeId(raw)) return THEME_PRESET_BY_ID[raw];
    if (document.documentElement.classList.contains("dark")) {
      return THEME_PRESET_BY_ID[DEFAULT_DARK_THEME];
    }
  }
  return THEME_PRESET_BY_ID[DEFAULT_LIGHT_THEME];
}

function useActiveThemePreset(explicit?: ThemePreset): ThemePreset {
  const [preset, setPreset] = React.useState<ThemePreset>(() => readActiveThemePreset(explicit));
  React.useEffect(() => {
    setPreset(readActiveThemePreset(explicit));
    if (explicit || typeof document === "undefined") return;
    const sync = () => setPreset(readActiveThemePreset());
    const observer = new MutationObserver(sync);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-theme"] });
    return () => observer.disconnect();
  }, [explicit]);
  return preset;
}

function TokensAndLevelsSection({ activeTheme }: { activeTheme: ThemePreset }) {
  return (
    <>
      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-[15px] font-semibold text-foreground">
            Семантический Color-Coding (A1–A4)
          </h2>
          <Status variant="success" ping data-design-system-active-theme={activeTheme.id}>
            OKLCH · {activeTheme.label} ({activeTheme.id})
          </Status>
        </div>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          {(["L1", "L2", "L3", "L4"] as const).map((lvl) => {
            const lc = LEVEL_COLOR[lvl];
            const desc =
              lvl === "L1"
                ? "Вопросы и уточнения с вариантами выбора (план не меняется)"
                : lvl === "L2"
                  ? "Утверждение плана (CP1) и приёмка частей (CP2)"
                  : lvl === "L3"
                    ? "Критический гейт, эскалация отклонений и test-guard waiver"
                    : "Верифицированное слияние в целевую ветку";
            return (
              <div
                key={lvl}
                className="rounded-xl border border-border bg-surface p-3.5 coss-panel space-y-2"
              >
                <span
                  className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium ${lc.pill}`}
                >
                  <span className={`size-1.5 rounded-full ${lc.dot}`} />
                  {lc.label}
                </span>
                <p className="text-[12px] leading-relaxed text-muted-foreground">{desc}</p>
              </div>
            );
          })}
        </div>
      </section>

      <section className="space-y-3">
        <h2 className="text-[15px] font-semibold text-foreground">Поверхности и семантика (OKLCH)</h2>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          {SWATCHES.map((s) => (
            <div
              key={s.name}
              className="rounded-xl border border-border bg-surface p-2.5 space-y-2 coss-panel"
            >
              <div className={`h-11 rounded-lg border border-border ${s.cls}`} />
              <div className="flex items-center justify-between px-0.5">
                <span className="text-[12.5px] font-medium text-foreground">{s.name}</span>
                <span className="font-mono text-[10.5px] text-muted-foreground">{s.token}</span>
              </div>
            </div>
          ))}
        </div>
      </section>
    </>
  );
}

function ControlsShowcaseSection({
  seg,
  onSegChange,
}: {
  seg: string;
  onSegChange: (next: string) => void;
}) {
  return (
    <section className="grid gap-4 md:grid-cols-2">
      <Card>
        <CardHeader>
          <div>
            <CardTitle>Тактильные кнопки (coss keycaps)</CardTitle>
            <CardDescription>Тонкий верхний блик, микронажатие и чёткий фокус.</CardDescription>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="primary" onClick={() => toast.success("Primary keycap action")}>
              <Check className="size-3.5" />
              Утвердить
            </Button>
            <Button variant="outline">На доработку</Button>
            <Button variant="secondary">Вторичная</Button>
            <Button variant="ghost">Ghost</Button>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="success" size="xs">Готово к merge</Button>
            <Button variant="destructive-outline" size="xs">Отклонить A3</Button>
            <Button variant="destructive" size="xs">Закрыть задачу</Button>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <div>
            <CardTitle>Статусы, бейджи и Base UI примитивы</CardTitle>
            <CardDescription>Tabs, Menu и Dialog без Radix-наследия.</CardDescription>
          </div>
        </CardHeader>
        <CardContent className="space-y-3.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge variant="outline" mono>VRN-281</Badge>
            <Badge variant="success" dot>Проверено</Badge>
            <Badge variant="warning" dot>Средний риск</Badge>
            <Badge variant="danger" dot>Блокер</Badge>
            <Badge variant="info" dot pulse>Агент работает</Badge>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Tabs value={seg} onValueChange={(v) => onSegChange(String(v))}>
              <TabsList>
                <TabsTab value="overview">Обзор</TabsTab>
                <TabsTab value="diff">Дифф</TabsTab>
                <TabsTab value="checks">Тесты</TabsTab>
              </TabsList>
            </Tabs>

            <Menu>
              <MenuTrigger
                render={
                  <Button variant="outline" size="xs">
                    Base UI Menu
                    <ChevronDown className="size-3" />
                  </Button>
                }
              />
              <MenuContent>
                <MenuItem onClick={() => toast("Скопирована ссылка на задачу")}>
                  <Sparkles /> Скопировать ссылку
                </MenuItem>
                <MenuItem onClick={() => toast("Открыт лог проверок")}>
                  <Terminal /> Лог проверок
                </MenuItem>
                <MenuSeparator />
                <MenuItem onClick={() => toast.info("Ревизия обновлена")}>
                  <RefreshCw /> Синхронизировать
                </MenuItem>
              </MenuContent>
            </Menu>

            <Dialog>
              <DialogTrigger
                render={<Button variant="outline" size="xs">Base UI Dialog</Button>}
              />
              <DialogContent>
                <DialogHeader>
                  <DialogTitle>Чистая модалка на @base-ui/react</DialogTitle>
                  <DialogDescription>
                    Автоматический focus-trap, закрытие по Esc и плавная анимация без сторонних библиотек.
                  </DialogDescription>
                </DialogHeader>
                <div className="px-5 pb-5 space-y-3">
                  <Input placeholder="Например: переименовать ветку…" />
                  <div className="flex justify-end">
                    <Button variant="primary" size="sm" onClick={() => toast.success("Сохранено")}>
                      Сохранить
                    </Button>
                  </div>
                </div>
              </DialogContent>
            </Dialog>
          </div>
        </CardContent>
      </Card>
    </section>
  );
}

function InteractiveShowcaseSection({
  demoSelectRef,
}: {
  demoSelectRef: React.RefObject<HTMLDivElement | null>;
}) {
  return (
    <section className="grid gap-4 md:grid-cols-2">
      <Card className="flex flex-col justify-between">
        <CardHeader>
          <div>
            <CardTitle className="flex items-center gap-2">
              <Layers className="size-4 text-muted-foreground" />
              Dice UI SelectionToolbar & ActionBar
            </CardTitle>
            <CardDescription>
              Выделите текст ниже, чтобы увидеть всплывающую панель замечаний.
            </CardDescription>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          <div
            ref={demoSelectRef}
            className="rounded-xl border border-border-subtle bg-surface-subtle/50 p-3.5 text-[13px] leading-relaxed text-foreground-secondary"
          >
            Выделите любую фразу в этом абзаце — прямо над выделением появится
            <strong className="text-foreground"> Dice UI SelectionToolbar</strong> с
            действиями «Замечание», «В ответ» и «Копировать».
            <SelectionToolbar
              containerRef={demoSelectRef}
              sourceLabel="UI Kit"
              onAnnotate={(quote, note) =>
                toast.success(`Замечание: ${note}`, { description: `«${quote}»` })
              }
              onQuoteReply={(quote) => toast.info(`Цитата: «${quote}»`)}
            />
          </div>

          <div className="flex justify-center pt-1">
            <ActionBar>
              <ActionBarSelection>2 выбрано</ActionBarSelection>
              <ActionBarSeparator />
              <ActionBarGroup>
                <Button variant="primary" size="xs" onClick={() => toast.success("Массовое подтверждение выполнено")}>
                  Утвердить все
                </Button>
                <Button variant="outline" size="xs" onClick={() => toast("Отменено")}>
                  Сбросить
                </Button>
              </ActionBarGroup>
            </ActionBar>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <div>
            <CardTitle>Dice UI Timeline</CardTitle>
            <CardDescription>
              Вертикальная и компактная горизонтальная шкала жизненного цикла задачи.
            </CardDescription>
          </div>
        </CardHeader>
        <CardContent>
          <Timeline orientation="vertical">
            <TimelineItem index={0} state="done" title="A1 · Постановка и уточнения" time="16:59" detail="Вопросы с вариантами выбора без изменения плана" />
            <TimelineItem index={1} state="done" title="A2 · План и приёмка частей (CP1/CP2)" time="17:04" detail="Утверждение плана, OpenSpec и приёмка результатов частей" />
            <TimelineItem index={2} state="current" title="A3 · Критический гейт" time="сейчас" detail="Эскалация критических отклонений и test-guard waiver" />
            <TimelineItem index={3} state="next" isLast title="A4 · Верифицированное слияние" time="далее" />
          </Timeline>
        </CardContent>
      </Card>
    </section>
  );
}

function OrvalApiShowcaseSection({
  isFetching,
  onProbeApi,
}: {
  isFetching: boolean;
  onProbeApi: () => void;
}) {
  return (
    <section>
      <Card>
        <CardHeader>
          <div>
            <CardTitle className="flex items-center gap-2">
              <Zap className="size-4 text-muted-foreground" />
              Orval + Huma v2 OpenAPI 3.1
            </CardTitle>
            <CardDescription>
              Автогенерация хуков TanStack Query и X-VRN-Desk мутатора из{" "}
              <span className="font-mono text-foreground">web/openapi.json</span>.
            </CardDescription>
          </div>
          <Button variant="outline" size="xs" onClick={onProbeApi}>
            <RefreshCw className={isFetching ? "size-3 animate-spin" : "size-3"} />
            Проверить API
          </Button>
        </CardHeader>
        <CardContent className="space-y-1.5">
          {ORVAL_HOOKS.map((hook) => (
            <div
              key={hook.name}
              className="flex items-center justify-between rounded-lg bg-surface-subtle/55 px-2.5 py-1.5 font-mono text-[11.5px]"
            >
              <span className="text-foreground">{hook.name}</span>
              <span className="text-muted-foreground">{hook.endpoint}</span>
            </div>
          ))}
        </CardContent>
        <CardFooter className="text-[11.5px] text-muted-foreground">
          <span>Команда обновления:</span>
          <span className="font-mono text-foreground">bun run generate:api</span>
        </CardFooter>
      </Card>
    </section>
  );
}

export function DesignSystemView({
  activeThemePreset,
  onSelectTheme,
  initialTab = "matrix",
  onClose,
}: {
  activeThemePreset?: ThemePreset;
  onSelectTheme?: (id: ThemeId) => void;
  initialTab?: "matrix" | "primitives";
  onClose?: () => void;
}) {
  const tr = useT();
  const [viewTab, setViewTab] = React.useState<"matrix" | "primitives">(initialTab);
  const [seg, setSeg] = React.useState("overview");
  const demoSelectRef = React.useRef<HTMLDivElement>(null);
  const activeTheme = useActiveThemePreset(activeThemePreset);
  const revisionQuery = useGetRevision({
    query: { enabled: false, retry: false },
  });

  React.useEffect(() => {
    if (!onClose) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented) {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  const handleProbeApi = async () => {
    const res = await revisionQuery.refetch();
    if (res.isSuccess) {
      toast.success(`Live API подключён — rev ${res.data}`);
    } else {
      toast.info("Локальный vrn-desk не запущен на :8791", {
        description: "Прототип работает на моках; при запуске vrn-desk запросы пойдут через Vite proxy.",
      });
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden bg-canvas/40 px-4 py-3 sm:px-7">
      <div className="mx-auto flex h-full min-h-0 w-full max-w-[1040px] flex-col overflow-hidden">
        <OverlayHeader
          framed={false}
          icon={<Palette className="size-4 text-foreground" />}
          title={tr("designSystem.title")}
          hint={`${activeTheme.label} · OKLCH`}
          onClose={onClose}
          tabs={
            <SegmentedTrack>
              <SegmentedItem
                active={viewTab === "matrix"}
                onClick={() => setViewTab("matrix")}
              >
                {tr("designSystem.tabCardMatrix")}
              </SegmentedItem>
              <SegmentedItem
                active={viewTab === "primitives"}
                onClick={() => setViewTab("primitives")}
              >
                {tr("designSystem.tabPrimitives")}
              </SegmentedItem>
            </SegmentedTrack>
          }
        />

        <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar px-1 py-2 pb-10 space-y-6">
          {viewTab === "matrix" ? (
            <CardStatusMatrix
              activeTheme={activeTheme}
              onSelectTheme={onSelectTheme}
            />
          ) : (
            <>
              <p className="max-w-[700px] text-[13px] leading-relaxed text-muted-foreground">
                Тёплый алебастр в светлой теме, Smoked Graphite в тёмной, тактильные кнопки-кейкапы,
                доступные примитивы <span className="font-mono text-foreground">@base-ui/react</span> и
                типобезопасный клиент Orval поверх Huma v2 OpenAPI 3.1.
              </p>

              <TokensAndLevelsSection activeTheme={activeTheme} />
              <ControlsShowcaseSection seg={seg} onSegChange={setSeg} />
              <InteractiveShowcaseSection demoSelectRef={demoSelectRef} />
              <OrvalApiShowcaseSection
                isFetching={revisionQuery.isFetching}
                onProbeApi={() => void handleProbeApi()}
              />
            </>
          )}
        </ScrollFade>
      </div>
    </div>
  );
}

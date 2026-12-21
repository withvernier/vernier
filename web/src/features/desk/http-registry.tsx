import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { AlertTriangle, ChevronRight, RefreshCw, Search } from "lucide-react";
import {
  getHTTPGraphReport,
  type HTTPGraphReport,
  type HTTPGraphRoute,
  type HTTPGraphSource,
} from "@/api/desk/http-graph";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/cn";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";

type Source = HTTPGraphSource;
const labels = {
  code: "В коде",
  matched: "Совпадает со снимком",
  code_only: "Нет в снимке",
  snapshot_only: "Только в снимке",
  client_only: "Без регистрации",
};
type Route = HTTPGraphRoute;
export type HTTPReport = HTTPGraphReport;

export function isHTTPDriftStatus(status: Route["status"]): boolean {
  return status === "code_only" || status === "snapshot_only" || status === "client_only";
}

function statusBadgeVariant(status: Route["status"]): BadgeProps["variant"] {
  if (status === "code_only" || status === "snapshot_only") return "danger";
  if (status === "client_only") return "warning";
  if (status === "matched") return "success";
  return "neutral";
}

function Evidence({ label, item }: { label: string; item: Source }) {
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 py-1 text-xs [overflow-wrap:anywhere]">
      <span className="w-28 shrink-0 text-muted-foreground">{label}</span>
      <code>
        {item.file}
        {item.line ? ":" + item.line : ""}
      </code>
      {item.symbol && <strong>{item.symbol}</strong>}
      {item.response && <code className="text-info-fg">{item.response}</code>}
      {item.components?.map((id) => (
        <Badge variant="outline" mono key={id} className="border-l2-border bg-l2-bg text-l2-fg">
          {id}
        </Badge>
      ))}
    </li>
  );
}

function RouteDetails({
  route,
  snapshot,
}: {
  route: Route;
  snapshot?: string;
}) {
  const sources: [string, Source][] = [];
  for (const call of route.registrations ?? []) {
    sources.push(["Регистрация", call.source]);
    if (call.handler) sources.push(["Обработчик", call.handler]);
  }
  for (const item of route.clients ?? []) sources.push(["Клиент", item]);
  for (const item of route.tests ?? []) sources.push(["Тест", item]);
  for (const item of route.scenarios ?? []) sources.push(["Сценарий", item]);
  for (const row of route.snapshot ?? []) {
    sources.push([
      row.autoHead ? "Авто-HEAD" : "Снимок",
      {
        file: snapshot + " #" + row.index,
        symbol: row.method + " " + row.path,
      },
    ]);
  }
  return (
    <details className="group/route border-b border-border-subtle">
      <summary className="flex cursor-pointer list-none items-start gap-2 rounded-lg px-2 py-3 hover:bg-surface-subtle [&::-webkit-details-marker]:hidden">
        <ChevronRight className="mt-0.5 size-3 shrink-0 text-muted-foreground transition-transform group-open/route:rotate-90" />
        <span className="inline-flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 align-top">
          <Badge variant="info" mono>
            {route.method}
          </Badge>
          <code className="text-xs font-medium text-foreground [overflow-wrap:anywhere]">
            {route.path}
          </code>
          <Badge variant={statusBadgeVariant(route.status)}>
            {labels[route.status]}
          </Badge>
          <Badge variant="neutral">
            {route.clients?.length
              ? "Вызовов " + route.clients.length
              : "Клиент неизвестен"}
          </Badge>
        </span>
      </summary>
      <ul className="mb-2 rounded-lg bg-surface-subtle px-4 py-2">
        {sources.map(([label, item], i) => (
          <Evidence key={label + item.file + i} label={label} item={item} />
        ))}
      </ul>
    </details>
  );
}

export function HTTPResults({
  report,
  query,
  driftOnly = false,
  onResetFilters,
}: {
  report: HTTPReport;
  query: string;
  driftOnly?: boolean;
  onResetFilters?: () => void;
}) {
  const needle = query.trim().toLowerCase();
  const routes = report.routes.filter((r) => {
    if (driftOnly && !isHTTPDriftStatus(r.status)) return false;
    return (r.method + " " + r.path).toLowerCase().includes(needle);
  });
  const cov = report.coverage;
  const hasActiveFilters = Boolean(needle || driftOnly);
  const emptyDescription =
    driftOnly && !needle
      ? "Расхождений и дрейфа маршрутов не обнаружено."
      : "По текущему запросу или фильтру маршруты не найдены.";

  return (
    <>
      <p className="py-2 text-xs text-muted-foreground">
        Маршрутов {routes.length} из {report.routes.length} · Файлов{" "}
        {cov.indexed_files} · {report.snapshot ?? "Без снимка"}
      </p>
      {(cov.walk_incomplete ||
        cov.partial_parses > 0 ||
        Object.keys(cov.skipped_files).length > 0) && (
        <p className="mb-2 rounded-lg border border-warning-border bg-warning-bg px-3 py-2 text-xs text-warning-fg">
          Часть исходников не удалось разобрать. Связи могут быть неполными.
        </p>
      )}
      {report.warnings?.map((w) => (
        <p
          key={w}
          className="mb-2 rounded-lg border border-warning-border bg-warning-bg px-3 py-2 text-xs text-warning-fg"
        >
          {w}
        </p>
      ))}
      {report.dynamic.length > 0 && (
        <details className="py-2">
          <summary className="cursor-pointer text-muted-foreground">
            Динамические и неопределённые вызовы ({report.dynamic.length})
          </summary>
          <ul>
            {report.dynamic.map((call, i) => (
              <Evidence
                key={call.source.file + i}
                label={call.server ? "Регистрация" : "Вызов"}
                item={call.source}
              />
            ))}
          </ul>
        </details>
      )}
      {routes.map((route) => (
        <RouteDetails
          key={route.method + " " + route.path}
          route={route}
          snapshot={report.snapshot}
        />
      ))}
      {routes.length === 0 && (
        <div className="py-4">
          <EmptyState
            data-http-empty-state="true"
            icon={<Search className="size-5 opacity-65" />}
            title="Маршруты не найдены"
            description={emptyDescription}
            action={
              hasActiveFilters && onResetFilters ? (
                <Button
                  variant="outline"
                  size="xs"
                  data-http-reset-filters="true"
                  onClick={onResetFilters}
                >
                  Сбросить фильтры
                </Button>
              ) : undefined
            }
          />
        </div>
      )}
    </>
  );
}

export function HTTPRegistryPanel() {
  const [query, setQuery] = useState("");
  const [driftOnly, setDriftOnly] = useState(false);
  const scrollRef = useScrollFadeCallback<HTMLElement>("y", { fadeSize: 24 });
  const {
    data: report,
    isError: error,
    refetch,
    isFetching,
  } = useQuery({
    queryKey: ["http-registry"],
    queryFn: ({ signal }) => getHTTPGraphReport(signal),
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
  });

  const driftCount = report
    ? report.routes.filter((r) => isHTTPDriftStatus(r.status)).length
    : 0;

  const handleResetFilters = () => {
    setQuery("");
    setDriftOnly(false);
  };

  return (
    <section
      ref={scrollRef}
      aria-label="Реестр HTTP"
      onClick={(e) => e.stopPropagation()}
      className="min-h-0 flex-1 overflow-y-auto bg-surface px-3 pb-4 text-xs text-foreground sm:px-6"
    >
      <div className="sticky top-0 z-10 flex flex-wrap items-center gap-2 border-b border-border-subtle/70 bg-surface py-3">
        <div className="relative min-w-[180px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
          <Input
            type="search"
            aria-label="Метод или путь"
            placeholder="Метод или путь"
            className="pl-8"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <Button
          variant={driftOnly ? "destructive-outline" : "outline"}
          size="sm"
          data-http-drift-toggle="true"
          aria-pressed={driftOnly}
          onClick={() => setDriftOnly((v) => !v)}
        >
          <AlertTriangle className="size-3.5" />
          <span>Только дрейф</span>
          {driftCount > 0 && (
            <Badge
              variant={driftOnly ? "danger" : "neutral"}
              mono
              className="h-4 px-1 text-[10px]"
            >
              {driftCount}
            </Badge>
          )}
        </Button>
        <Button
          variant="outline"
          size="sm"
          onClick={() => void refetch()}
          disabled={isFetching}
        >
          <RefreshCw className={cn("size-3.5", isFetching && "animate-spin")} />
          Обновить
        </Button>
      </div>
      {error ? (
        <div className="py-4" role="alert">
          <EmptyState
            icon={<AlertTriangle className="size-5 text-danger-fg" />}
            title="Не удалось загрузить реестр"
            description="Проверьте проект и файл .vernier/http-routes.json."
            action={
              <Button variant="outline" size="xs" onClick={() => void refetch()}>
                <RefreshCw className="size-3" />
                Повторить
              </Button>
            }
          />
        </div>
      ) : report ? (
        <HTTPResults
          report={report}
          query={query}
          driftOnly={driftOnly}
          onResetFilters={handleResetFilters}
        />
      ) : (
        <div className="py-4" role="status">
          <EmptyState
            icon={<RefreshCw className="size-4 animate-spin" />}
            description="Ищем маршруты в исходниках…"
          />
        </div>
      )}
    </section>
  );
}

import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { ChevronRight, RefreshCw, Search } from "lucide-react";
import { deskFetch } from "@/api/mutator";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";

type Source = {
  file: string;
  line?: number;
  symbol?: string;
  response?: string;
  components?: string[];
};
type Call = {
  source: Source;
  handler?: Source;
  method: string;
  path: string;
  server: boolean;
};
const labels = {
  code: "В коде",
  matched: "Совпадает со снимком",
  code_only: "Нет в снимке",
  snapshot_only: "Только в снимке",
  client_only: "Без регистрации",
};
type Route = {
  method: string;
  path: string;
  status: keyof typeof labels;
  registrations: Call[];
  clients: Source[];
  tests: Source[];
  scenarios: Source[];
  snapshot: {
    index: number;
    method: string;
    path: string;
    autoHead?: boolean;
  }[];
};
export type HTTPReport = {
  routes: Route[];
  dynamic: Call[];
  snapshot?: string;
  warnings?: string[];
  coverage: {
    indexed_files: number;
    partial_parses: number;
    walk_incomplete: boolean;
    skipped_files: Record<string, number>;
  };
};

function Evidence({ label, item }: { label: string; item: Source }) {
  return (
    <li className="flex flex-wrap gap-x-3 gap-y-1 py-1 text-xs [overflow-wrap:anywhere]">
      <span className="w-28 shrink-0 text-muted-foreground">{label}</span>
      <code>
        {item.file}
        {item.line ? ":" + item.line : ""}
      </code>
      {item.symbol && <strong>{item.symbol}</strong>}
      {item.response && <code className="text-info-fg">{item.response}</code>}
      {item.components?.map((id) => (
        <span className="text-l2-fg" key={id}>
          {id}
        </span>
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
  const drift =
    route.status === "code_only" || route.status === "snapshot_only";
  return (
    <details className="group/route border-b border-border-subtle">
      <summary className="flex cursor-pointer list-none items-start gap-2 rounded-lg px-2 py-3 hover:bg-surface-subtle [&::-webkit-details-marker]:hidden">
        <ChevronRight className="mt-0.5 size-3 shrink-0 text-muted-foreground group-open/route:rotate-90" />
        <span className="inline-flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1 align-top">
          <code className="text-xs font-semibold text-info-fg">
            {route.method}
          </code>
          <code className="text-xs [overflow-wrap:anywhere]">{route.path}</code>
          <span className={drift ? "text-danger-fg" : "text-muted-foreground"}>
            {labels[route.status]}
          </span>
          <span className="text-muted-foreground">
            {route.clients?.length
              ? "Вызовов " + route.clients.length
              : "Клиент неизвестен"}
          </span>
        </span>
      </summary>
      <ul className="rounded-lg bg-surface-subtle px-4 py-2">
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
}: {
  report: HTTPReport;
  query: string;
}) {
  const needle = query.trim().toLowerCase();
  const routes = report.routes.filter((r) =>
    (r.method + " " + r.path).toLowerCase().includes(needle),
  );
  const cov = report.coverage;
  return (
    <>
      <p className="text-xs text-muted-foreground">
        Маршрутов {routes.length} из {report.routes.length} · Файлов{" "}
        {cov.indexed_files} · {report.snapshot ?? "Без снимка"}
      </p>
      {(cov.walk_incomplete ||
        cov.partial_parses > 0 ||
        Object.keys(cov.skipped_files).length > 0) && (
        <p>
          Часть исходников не удалось разобрать. Связи могут быть неполными.
        </p>
      )}
      {report.warnings?.map((w) => (
        <p key={w}>{w}</p>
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
        <p className="py-6 text-center">Маршруты не найдены</p>
      )}
    </>
  );
}

export function HTTPRegistryPanel() {
  const [query, setQuery] = useState("");
  const scrollRef = useScrollFadeCallback<HTMLElement>("y", { fadeSize: 24 });
  const {
    data: report,
    isError: error,
    refetch,
    isFetching,
  } = useQuery({
    queryKey: ["http-registry"],
    queryFn: ({ signal }) =>
      deskFetch<HTTPReport>("/api/graph/http", { signal, cache: "no-store" }),
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
  });
  return (
    <section
      ref={scrollRef}
      aria-label="Реестр HTTP"
      className="min-h-0 flex-1 overflow-y-auto px-3 pb-4 text-xs text-foreground sm:px-6"
    >
      <div className="sticky top-0 z-10 flex items-center gap-2 bg-surface py-3">
        <Search className="size-4 shrink-0 text-muted-foreground" />
        <input
          type="search"
          aria-label="Метод или путь"
          placeholder="Метод или путь"
          className="min-w-0 flex-1 rounded-lg border border-border px-3 py-2 placeholder:text-muted-foreground"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <button
          type="button"
          onClick={() => void refetch()}
          disabled={isFetching}
          className="inline-flex items-center gap-2 rounded-lg border border-border px-3 py-2 hover:bg-surface-subtle"
        >
          <RefreshCw className="size-3" />
          Обновить
        </button>
      </div>
      {error ? (
        <p role="alert">
          Не удалось загрузить реестр. Проверьте проект и файл
          .vernier/http-routes.json.
        </p>
      ) : report ? (
        <HTTPResults report={report} query={query} />
      ) : (
        <p role="status">Ищем маршруты в исходниках…</p>
      )}
    </section>
  );
}

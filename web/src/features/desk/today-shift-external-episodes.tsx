import { useId } from "react";
import type { ExternalFrictionRow } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { INTL_LOCALE_BY_CODE, type Locale, useLocale, useT } from "@/lib/i18n";

const HARNESS_LABELS = new Map([
  ["codex", "Codex"],
  ["agy", "Antigravity"],
  ["claude", "Claude Code"],
  ["cursor", "Cursor"],
  ["opencode", "OpenCode"],
]);

const FRICTION_LABELS: Record<Locale, { testFailures: string; explicitReverts: string }> = {
  en: { testFailures: "Test failures", explicitReverts: "Explicit reverts" },
  ru: { testFailures: "Сбои тестов", explicitReverts: "Явные откаты" },
  de: { testFailures: "Testfehler", explicitReverts: "Explizite Rücknahmen" },
  es: { testFailures: "Fallos de pruebas", explicitReverts: "Reversiones explícitas" },
  fr: { testFailures: "Échecs de tests", explicitReverts: "Annulations explicites" },
  ja: { testFailures: "テスト失敗", explicitReverts: "明示的な変更の取り消し" },
  ko: { testFailures: "테스트 실패", explicitReverts: "명시적 되돌리기" },
  "pt-BR": { testFailures: "Falhas de testes", explicitReverts: "Reversões explícitas" },
  "zh-CN": { testFailures: "测试失败", explicitReverts: "显式回退" },
};

export function TodayShiftExternalEpisodes({
  rows,
}: {
  rows?: ExternalFrictionRow[] | null;
}) {
  const headingId = useId();
  const tr = useT();
  const [locale] = useLocale();
  if (!rows?.length) return null;

  const labels = FRICTION_LABELS[locale];
  const number = new Intl.NumberFormat(INTL_LOCALE_BY_CODE[locale]);

  return (
    <section
      aria-labelledby={headingId}
      className="mt-3 border-t border-border-subtle pt-3"
      data-agent-health-external="true"
    >
      <h4 id={headingId} className="mb-1 text-[12px] font-semibold text-foreground">
        {tr("stream.sectionExternal")}
      </h4>
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-left text-[12px]">
          <thead>
            <tr className="border-b border-border-subtle text-[11px] text-muted-foreground">
              <th scope="col" className="py-1.5 pr-3 font-medium">
                {tr("stream.filterSourceHeading")}
              </th>
              <th scope="col" className="px-2 py-1.5 text-right font-medium">
                {tr("coordinator.chatSessionsTitle")}
              </th>
              <th scope="col" className="py-1.5 pl-3 font-medium">
                {tr("coordinator.journalFactFriction")}
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border-subtle/60">
            {rows.map((row) => (
              <tr key={row.source} data-external-episode-source={row.source}>
                <th scope="row" className="py-2 pr-3 font-medium text-foreground">
                  {HARNESS_LABELS.get(row.source) ?? row.source}
                </th>
                <td className="px-2 py-2 text-right font-mono tabular-nums">
                  {number.format(row.episodes)}
                </td>
                <td className="py-2 pl-3">
                  <div className="flex flex-wrap gap-1">
                    <Badge variant="neutral">
                      {labels.testFailures} · {number.format(row.test_failures)}
                    </Badge>
                    <Badge variant="neutral">
                      {labels.explicitReverts} · {number.format(row.explicit_reverts)}
                    </Badge>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

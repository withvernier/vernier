import { expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { EvidenceList } from "@/features/task-timeline/task-timeline-prose";

function render(suffix: string) {
  const report = `eval=passed evidence_sha256=${"a".repeat(64)}${suffix}`;
  return renderToStaticMarkup(
    <EvidenceList evidence={[{ scenario: "unit", status: "passed", report }]} />,
  );
}

it("separates inherited settings from the check verdict without echoing raw reports", () => {
  const digest = "b".repeat(64);
  const html = render(` facts_v1=go,bun:PGHOST,MOCK_MODE:${digest}`);
  expect(html).toContain("Пройдено");
  expect(html).toContain("go, bun");
  expect(html).toContain("PGHOST, MOCK_MODE");
  expect(html).toContain("Использование сервисов не подтверждено");
  expect(html).not.toContain(digest);
  expect(render("")).toContain("Нет данных об условиях запуска");
  expect(render(` facts_v1=go:SECRET:${digest}`)).not.toContain("SECRET");
});

import { expect, type Page } from "@playwright/test";
import { cloneFixtureState, test } from "./fixture";

interface LocaleLayoutCase {
  locale: string;
  taskTitle: string;
  part1Text: string;
  part2Text: string;
  externalTitle: string;
  externalBody: string;
  sender: string;
  longButtonSample: string;
}

const localeLayoutCases: LocaleLayoutCase[] = [
  {
    locale: "de-DE",
    taskTitle: "Exportkonfiguration für Berichtszusammenfassungen und Prüfnachweise",
    part1Text: "Deterministische CSV-Exportprüfung mit Prüfsummenvalidierung",
    part2Text: "Excel-Tabellenexport mit mehrsprachigen Spaltenüberschriften",
    externalTitle: "Externe Änderungsanforderung zur Quarantäne-Validierung",
    externalBody: "Bitte prüfen Sie die aktualisierte Spezifikation vor der Planfreigabe.",
    sender: "Qualitätssicherung",
    longButtonSample: "Im Quarantäne-Eingang belassen oder ablehnen",
  },
  {
    locale: "fr-FR",
    taskTitle: "Exportation consolidée des rapports avec preuves de vérification",
    part1Text: "Préparer la génération CSV déterministe et la validation SHA-256",
    part2Text: "Préparer le classeur Excel avec en-têtes localisés complets",
    externalTitle: "Demande externe d'exportation en quarantaine d'entrée",
    externalBody: "Merci de vérifier la conformité avant l'approbation du plan.",
    sender: "Équipe Produit",
    longButtonSample: "Conserver en quarantaine ou rejeter la demande",
  },
  {
    locale: "pt-BR",
    taskTitle: "Exportação consolidada de relatórios com evidências independentes",
    part1Text: "Preparar exportação CSV determinística com verificação de integridade",
    part2Text: "Preparar planilha Excel com cabeçalhos traduzidos sem truncamento",
    externalTitle: "Solicitação externa de exportação retida em quarentena",
    externalBody: "Revise os critérios de aceitação antes da aprovação do plano.",
    sender: "Engenharia de Produto",
    longButtonSample: "Manter em quarentena ou rejeitar solicitação",
  },
  {
    locale: "zh-CN",
    taskTitle: "多语言报表导出配置与独立验证证据检查清单",
    part1Text: "生成确定性 CSV 导出结果并校验 SHA-256 完整性",
    part2Text: "生成包含完整本地化表头的 Excel 报表文件",
    externalTitle: "来自外部渠道的隔离导出需求变更通知",
    externalBody: "请在批准 L2 计划前核对允许写入路径与必测场景。",
    sender: "外部协作团队",
    longButtonSample: "保留在隔离区或拒绝此外部请求",
  },
  {
    locale: "ja-JP",
    taskTitle: "多言語レポート出力設定および独立検証証跡の確認",
    part1Text: "決定論的な CSV 出力と SHA-256 チェックサム検証を準備",
    part2Text: "多言語ヘッダー付き Excel レポート出力を準備",
    externalTitle: "隔離インテーク経由の外部エクスポート変更依頼",
    externalBody: "L2 計画を承認する前に許可パスと必須シナリオを確認してください。",
    sender: "プロダクト連携",
    longButtonSample: "隔離状態のまま保持または却下する",
  },
  {
    locale: "ko-KR",
    taskTitle: "다국어 보고서 내보내기 구성 및 독립 검증 증거 점검",
    part1Text: "결정론적 CSV 내보내기 및 SHA-256 무결성 검증 준비",
    part2Text: "현지화된 열 머리글이 포함된 Excel 보고서 준비",
    externalTitle: "격리 수신함으로 전달된 외부 내보내기 변경 요청",
    externalBody: "L2 계획을 승인하기 전에 허용 경로와 필수 시나리오를 확인하세요.",
    sender: "외부 협업 담당자",
    longButtonSample: "격리 상태 유지 또는 외부 요청 거절",
  },
];

async function expectZeroHorizontalOverflow(page: Page, contextLabel: string) {
  await expect
    .poll(
      () => page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth),
      { message: `${contextLabel}: horizontal overflow detected` },
    )
    .toBeLessThanOrEqual(1);
}

async function expectVisibleButtonsUnclipped(page: Page, contextLabel: string) {
  const issues = await page.evaluate(() => {
    const problems: string[] = [];
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const isScrollableX = (node: Element | null): boolean => {
      let cur = node?.parentElement ?? null;
      while (cur && cur !== document.documentElement) {
        const style = getComputedStyle(cur);
        if (style.overflowX === "auto" || style.overflowX === "scroll") {
          return true;
        }
        cur = cur.parentElement;
      }
      return false;
    };

    const buttons = document.querySelectorAll<HTMLElement>('button, [role="button"]');
    for (const el of buttons) {
      const style = getComputedStyle(el);
      if (style.display === "none" || style.visibility === "hidden" || Number(style.opacity) === 0) {
        continue;
      }
      const rect = el.getBoundingClientRect();
      if (rect.width < 1 || rect.height < 1) continue;
      if (rect.bottom <= 0 || rect.top >= vh) continue;

      const label = (el.innerText || el.getAttribute("aria-label") || el.tagName).trim().slice(0, 48);
      if (!isScrollableX(el) && (rect.left < -1 || rect.right > vw + 1)) {
        problems.push(`viewport-clip:${label} (${Math.round(rect.left)}..${Math.round(rect.right)} vs ${vw})`);
      }
      if ((style.overflowY === "hidden" || style.overflowY === "clip") && el.scrollHeight > el.clientHeight + 2) {
        problems.push(`vertical-clip:${label} (scrollH=${el.scrollHeight} clientH=${el.clientHeight})`);
      }
      const allowsEllipsis = style.textOverflow === "ellipsis" && style.overflowX === "hidden";
      if (!allowsEllipsis && (style.overflowX === "hidden" || style.overflowX === "clip") && el.scrollWidth > el.clientWidth + 2) {
        problems.push(`horizontal-clip:${label} (scrollW=${el.scrollWidth} clientW=${el.clientWidth})`);
      }
    }
    return problems;
  });

  expect(issues, `${contextLabel}: clipped visible buttons`).toEqual([]);
}

async function applyLocalizedState(page: Page, sample: LocaleLayoutCase) {
  const localized = cloneFixtureState();
  const primaryTask = localized.data.tasks[0];
  primaryTask.title = sample.taskTitle;
  primaryTask.parts[0].text = sample.part1Text;
  primaryTask.parts[1].text = sample.part2Text;
  localized.data.letters[1].title = sample.externalTitle;
  localized.data.letters[1].body = sample.externalBody;
  localized.data.letters[1].sender = sample.sender;

  await page.addInitScript((lang) => {
    window.addEventListener("DOMContentLoaded", () => {
      document.documentElement.lang = lang;
    });
  }, sample.locale);

  await page.route("https://desk.test/api/state", (route) => route.fulfill({ json: localized }));
}

for (const sample of localeLayoutCases) {
  test(`i18n layout safety (${sample.locale}): zero horizontal overflow and non-clipped buttons`, async ({
    page,
    openDesk,
    viewport,
  }) => {
    await applyLocalizedState(page, sample);

    await openDesk("#task-280");
    await expect(page.getByRole("heading", { name: sample.taskTitle })).toBeVisible();
    await expectZeroHorizontalOverflow(page, `${sample.locale} #task-280`);
    await expectVisibleButtonsUnclipped(page, `${sample.locale} #task-280`);

    await openDesk("#msg-3");
    const mailSheet = page.locator('[data-sheet-id="entity:MAIL-3"]');
    await expect(mailSheet.getByRole("heading", { name: sample.externalTitle })).toBeVisible();
    const quarantine = mailSheet.locator("[data-quarantine-banner]");
    await expect(quarantine).toBeVisible();
    await expectZeroHorizontalOverflow(page, `${sample.locale} #msg-3`);
    await expectVisibleButtonsUnclipped(page, `${sample.locale} #msg-3`);

    // Stress-test a long localized button label inside the quarantine action bar.
    await quarantine.locator("button").last().evaluate((btn, text) => {
      btn.textContent = text;
    }, sample.longButtonSample);
    await expectZeroHorizontalOverflow(page, `${sample.locale} #msg-3 long-button`);
    await expectVisibleButtonsUnclipped(page, `${sample.locale} #msg-3 long-button`);

    await openDesk("#day");
    await expectZeroHorizontalOverflow(page, `${sample.locale} #day`);
    await expectVisibleButtonsUnclipped(page, `${sample.locale} #day`);

    if (viewport?.width === 390) {
      for (const width of [390, 520, 1024, 1440]) {
        await page.setViewportSize({ width, height: viewport.height });
        await expectZeroHorizontalOverflow(page, `${sample.locale} #day@${width}`);
        await expectVisibleButtonsUnclipped(page, `${sample.locale} #day@${width}`);
      }
      await page.setViewportSize(viewport);
    }
  });
}

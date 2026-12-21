"""Build the Vernier v0.6.1 6-slide landscape architecture & workflow deck in Quiet Precision style."""

import math
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from PIL import Image
from reportlab.lib.colors import HexColor
from reportlab.lib.pagesizes import A4, landscape
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfgen.canvas import Canvas

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import palette as P  # noqa: E402

root = Path(__file__).resolve().parents[2]
P.register_reportlab_fonts(pdfmetrics, TTFont)
HEAD_SHA, HEAD_DATE, _ = P.git_head_meta(root)
VERSION_LABEL = "v0.6.1"

out = root / "output" / "pdf" / "vernier-work-context.pdf"
out.parent.mkdir(parents=True, exist_ok=True)
os.environ.setdefault("SOURCE_DATE_EPOCH", "1797292800")

W, H = landscape(A4)
TOTAL = 6

doc = Canvas(str(out), pagesize=(W, H), invariant=True)
doc.setTitle("Vernier v0.6.1. Пять опор, A0-as-Oracle, волны и RealityGraph")
doc.setAuthor("Vernier")
doc.setCreator("Vernier")


def rect(x, y, w, h, color, r=6, stroke_color=None, stroke_w=0.8):
    doc.setFillColor(HexColor(color))
    if stroke_color:
        doc.setStrokeColor(HexColor(stroke_color))
        doc.setLineWidth(stroke_w)
        doc.roundRect(x, H - y - h, w, h, r, fill=1, stroke=1)
    else:
        doc.roundRect(x, H - y - h, w, h, r, fill=1, stroke=0)


def line(x, y, u, v, color=P.RULE, width=1):
    doc.setStrokeColor(HexColor(color))
    doc.setLineWidth(width)
    doc.line(x, H - y, u, H - v)


def arrow(x, y, u, v, color=P.MUTED, both=False):
    line(x, y, u, v, color, 1.35)
    for a, b, d in [(u, v, 1), (x, y, -1)][: 2 if both else 1]:
        dist = math.hypot(u - x, v - y)
        if dist == 0:
            continue
        k = d / dist
        dx, dy = k * (u - x), k * (v - y)
        for t in (3.8, -3.8):
            line(a, b, a - 6 * dx + t * dy, b - 6 * dy - t * dx, color, 1.35)


def text(x, y, caption, size=12, color=P.INK, face="normal", limit=782, align="left"):
    w = pdfmetrics.stringWidth(caption, face, size)
    x -= {"left": 0, "center": w / 2, "right": w}[align]
    assert w <= limit and x >= 28 and x + w <= 814, (caption, w, limit, x)
    doc.setFont(face, size)
    doc.setFillColor(HexColor(color))
    doc.drawString(x, H - y - size, caption)


def center(x, y, caption, size, color, width, face="bold"):
    text(x, y, caption, size, color, face, width, "center")


def rows(x, y, captions, limit, size=11.4, color=P.BODY, leading=15.0):
    out_lines = []
    for raw in captions.split("|"):
        if pdfmetrics.stringWidth(raw, "normal", size) <= limit:
            out_lines.append(raw)
            continue
        cur = ""
        for word in raw.split(" "):
            cand = f"{cur} {word}".strip() if cur else word
            if cur and pdfmetrics.stringWidth(cand, "normal", size) > limit:
                out_lines.append(cur)
                cur = word
            else:
                cur = cand
        if cur:
            out_lines.append(cur)
    for i, caption in enumerate(out_lines):
        text(x, y + leading * i, caption, size, color, limit=limit)


def page(n, topic, title, lead, sources, accent=P.INK):
    doc.setFillColor(HexColor(P.CANVAS))
    doc.rect(0, 0, W, H, fill=1, stroke=0)
    doc.bookmarkPage(str(n))
    doc.addOutlineEntry(title, str(n))
    doc.setFillColor(HexColor(P.OBSIDIAN))
    doc.roundRect(30, H - 18 - 9, 9, 9, 2, fill=1, stroke=0)
    text(44, 17, "Vernier", 12, P.INK, "bold")
    text(108, 18, f"{VERSION_LABEL} · {HEAD_SHA}", 10.0, P.MUTED, "normal")
    text(812, 17, topic, 10.5, P.MUTED, "bold", align="right")
    line(30, 39, 812, 39, P.RULE_STRONG, 1.1)
    text(30, 49, title, 23.5, P.INK, "bold")
    text(30, 81, lead, 12.5, P.MUTED, "serif")
    line(30, 555, 812, 555, P.RULE, 0.9)
    text(30, 565, sources, 9.6, P.MUTED, limit=710)
    text(812, 563, f"{n:02d} / {TOTAL:02d}", 11, accent, "bold", align="right")


def node(x, y, w, title, detail, bg=P.PAPER, fg=P.INK, border=P.RULE_STRONG, h=76):
    rect(x, y, w, h, bg, r=8, stroke_color=border, stroke_w=0.9)
    text(x + 11, y + 9, title, 12.6, fg, "bold", w - 20)
    rows(x + 11, y + 30, detail, w - 20, 10.5, P.BODY, 14.2)


def page1_platform():
    page(
        1,
        f"ПЛАТФОРМА И 5 ОПОР   /   VERNIER {VERSION_LABEL}",
        "Локальная платформа и пять опор Vernier v0.6.1",
        "4 контейнера, 24 C4 (24/24 ADR), 45 ADR, 8 OpenSpec (173 треб., 330 сцен., 16 INV-*), 119 трасс, 0 облаков.",
        "Основание   openspec/architecture.yaml   /   ADR-0001..ADR-0045   /   .vernier/policy.yaml",
    )
    rect(210, 114, 404, 316, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=1.0)
    line(210, 114, 614, 114, P.OBSIDIAN, 2.0)
    for x, label, color in [
        (30, "ОПЕРАТОР И 3–6 АГЕНТОВ", P.MUTED),
        (225, "VERNIER   /   ЛОКАЛЬНЫЙ КОНТУР", P.INK),
        (645, "ОРАКУЛ И ХРАНИЛИЩА", P.MUTED),
    ]:
        text(x, 123, label, 10.0, color, "bold")

    node(30, 146, 148, "Оператор", "Принимает решения A1–A4,|видит DiffSheet и TodayShift.", P.PAPER, P.INK, P.RULE_STRONG, h=76)
    node(30, 240, 148, "3–6 AI-агентов", "Работают в волнах DAG|в изолированных worktree.", P.PAPER, P.INK, P.RULE_STRONG, h=76)
    node(30, 334, 148, "ACP + vrn hook", "Write-time Gatekeeper,|LoopDetector, 2D IFC, gitleaks.", P.L3_BG, P.L3, P.L3_BORDER, h=76)
    arrow(104, 317, 104, 332, P.L3)

    node(225, 146, 142, "Sliding Desk", "web/ · 12 тем OKLCH,|9 локалей, macOS Shell.", P.SUBTLE, P.INK, P.RULE_STRONG, h=76)
    node(225, 240, 142, "vrn / vrn agent", "Операторский CLI и|агентский JSON-контур.", P.SUBTLE, P.INK, P.RULE_STRONG, h=76)
    node(225, 334, 142, "PostgreSQL 17", "Планы, Claims, аудит|Hedwig, RAG + BM25.", P.SUBTLE, P.INK, P.RULE_STRONG, h=76)

    rect(404, 146, 195, 264, P.OBSIDIAN, r=10)
    text(419, 158, "Vernier Desk", 17.5, P.PAPER, "bold")
    text(419, 179, "Huma v2 · Orval · SSE · MCP", 10.0, P.OBSIDIAN_MUTED, "normal", 165)
    line(419, 198, 583, 198, "#3A3732", 0.8)
    rows(419, 209, "1. A0-as-Oracle (Eval,|   мутации, 16 INV-*).|2. Двухконтурность и|   Working-Set граф.", 165, 11.2, P.PAPER, 15.2)
    line(419, 276, 583, 276, "#3A3732", 0.8)
    rows(419, 287, "3. Wave Orchestrator,|   ACP Gatekeeper, BLRD.|4. Hedwig A0–A4 +|   Anti-Rubber-Stamp.", 165, 11.2, P.PAPER, 15.2)
    line(419, 354, 583, 354, "#3A3732", 0.8)
    rows(419, 365, "5. Quiet Precision UI +|   macOS .hudWindow.", 165, 11.2, P.PAPER, 15.2)

    node(645, 146, 167, "A0 Evaluator", "Read-only tree_sha,|мутации и holdout.", P.DANGER_BG, P.DANGER, P.DANGER_BORDER, h=76)
    node(645, 240, 167, "Git Worktrees", "merge-tree, mergiraf,|BisectBatch, git_proof.", P.PAPER, P.INK, P.RULE_STRONG, h=76)
    node(645, 334, 167, "Карантин .eml/Jira", "message_provenance,|Claims и маркер ≠.", P.PAPER, P.INK, P.RULE_STRONG, h=76)

    for y in (184, 278, 372):
        if y != 372:
            arrow(180, y, 223, y, P.MUTED, True)
        arrow(369, y, 402, y, P.INK, True)
        arrow(601, y, 643, y, P.MUTED, y != 372)

    rect(30, 446, 782, 92, P.SUBTLE, r=8, stroke_color=P.RULE_STRONG, stroke_w=0.8)
    text(44, 456, "Ключевой тезис Vernier v0.6.1", 12.2, P.INK, "bold", 754)
    rows(
        44,
        476,
        "Генерация кода стала дешёвой. Самый дефицитный ресурс разработки — внимание, когнитивная ясность и обоснованное|доверие оператора. Vernier объединяет детерминированный A0-оракул, скользящий рабочий стол и оркестратор волн,|чтобы 3–6 параллельных агентов работали безопасно без слепого «штампования» (rubber-stamping) и без внешних облаков.",
        754,
        11.2,
        P.BODY,
        15.2,
    )
    doc.showPage()


def page2_oracle_lifecycle():
    page(
        2,
        "ОПОРЫ 1 И 4   /   A0–A4 И A0-AS-ORACLE",
        "Цикл A0–A4, A0-as-Oracle и защита от подгонки",
        "Агент не имеет права объявлять свою работу «правильной»: каждый патч проходит изолированный оракул, античит и мутации.",
        "Основание   ADR-0029 · ADR-0033 · ADR-0036 · ADR-0043 · ADR-0044   /   internal/eval   /   internal/desk/coord",
    )
    text(30, 116, "ЦИКЛ ПОЛНОМОЧИЙ A0–A4", 10.2, P.MUTED, "bold")
    text(496, 116, "A0-AS-ORACLE И ANTI-CHEATING", 10.2, P.MUTED, "bold")
    line(478, 116, 478, 540, P.RULE, 0.9)

    steps = [
        ("A1", "Уточнение или spec_test_conflict", "Короткий выбор (2–8 опций) или blameless эскалация|конфликта между спецификацией и тестом (ADR-0033).", P.L1, P.L1_BG),
        ("A2", "CP1. План OpenSpec, C4 и пути", "Критерии, разрешённые пути и инварианты INV-*|замораживаются по SHA-256 снимка (CheckPinnedFiles).", P.L2, P.L2_BG),
        ("A0", "Исполнение + Read-Only Evaluator", "Worktree под ACP Gatekeeper и vrn hook; изолированный|Evaluator по tree_sha с dirty_after_eval == false.", P.C4, P.C4_BG),
        ("A0", "Античит, мутационный гейт и holdout", "test-guard + prod_diff, diff-scoped мутации (-mutate)|и замороженные holdout/canary проверки (ProtectedPaths).", P.DANGER, P.DANGER_BG),
        ("A2/A3", "CP2. DiffSheet и приёмка частей", "Независимые решения по R1/R2 в Flow Order; риск и A3|защищены Anti-Rubber-Stamp Guard (Hedwig).", P.L3, P.L3_BG),
        ("A4", "Бесконтактное слияние и git_proof", "git merge-tree / mergiraf / BLRD / BisectBatch и|подтверждение SHA в целевой ветке.", P.L4, P.L4_BG),
    ]
    for i, (level, label, body, color, bg) in enumerate(steps):
        y = 138 + i * 67
        if i < 5:
            arrow(51, y + 25, 51, y + 65, P.RULE_STRONG)
        rect(30, y, 42, 24, bg, r=6, stroke_color=color, stroke_w=0.8)
        center(51, y + 5, level, 10.2, color, 40)
        text(82, y, label, 13.0, P.INK, "bold", 384)
        rows(82, y + 19, body, 384, 10.8, P.BODY, 14.4)

    rect(496, 138, 316, 86, P.PAPER, r=8, stroke_color=P.C4, stroke_w=0.9)
    text(508, 147, "1. Evaluator + EvidenceSHA256", 12.2, P.C4, "bold", 292)
    rows(508, 166, "Временный detached worktree по точному tree_sha.|Новый файл после прогона ломает проверку даже при|exit 0. Все результаты запакованы в EvidenceSHA256.", 292, 10.7, P.BODY, 14.5)

    rect(496, 234, 316, 94, P.DANGER_BG, r=8, stroke_color=P.DANGER, stroke_w=0.8)
    text(508, 243, "2. test-guard, prod_diff и мутации (ADR-0036)", 12.2, P.DANGER, "bold", 292)
    rows(508, 262, "gotreesitter блокирует t.Skip и удаление ассертов.|Fail-closed мутационный гейт (l4_mutation_failed)|мутирует изменённые строки Go-диффа и подсвечивает|выживших мутантов прямо на строках DiffSheet.", 292, 10.6, P.BODY, 14.2)

    rect(496, 338, 316, 90, P.L2_BG, r=8, stroke_color=P.L2, stroke_w=0.8)
    text(508, 347, "3. 16 INV-001..INV-016 и Holdout (ADR-0044)", 12.2, P.L2, "bold", 292)
    rows(508, 366, "Инварианты в openspec/specs связаны с тестами и|видны в KnowledgeOverlay/C4NodeSheet. Holdout/canary|проверки и ProtectedPaths защищены fail-closed.", 292, 10.6, P.BODY, 14.4)

    rect(496, 438, 316, 102, P.L3_BG, r=8, stroke_color=P.L3, stroke_w=0.8)
    text(508, 447, "4. Hedwig + Anti-Rubber-Stamp (ADR-0043)", 12.2, P.L3, "bold", 292)
    rows(508, 466, "Пошаговая калибровка A0–A4 (+/-1) с аудитом в|autonomy_audit_log и отменой в 1 клик. A3 и high-risk|защищены от автоделегирования при штамповке.|Выборочный пересмотр ADR-0002 сохраняет R1.", 292, 10.5, P.BODY, 14.0)
    doc.showPage()


def page3_waves_and_merge():
    page(
        3,
        "ОПОРА 3   /   ПАРАЛЛЕЛЬНЫЕ ВОЛНЫ, ACP И СЛИЯНИЕ",
        "Параллельные волны, живой ACP Gatekeeper и слияние",
        "От визуального Wave Plan Preview и Shared Convention Block до бесконтактного 3-way, mergiraf, BLRD и BisectBatch.",
        "Основание   ADR-0007 · ADR-0035 · ADR-0038 · ADR-0041 · ADR-0042   /   internal/coordinator/acp   /   internal/desk/merge",
    )
    text(30, 116, "КОНВЕЙЕР ПАРАЛЛЕЛЬНОЙ ВОЛНЫ (3–6 АГЕНТОВ)", 10.2, P.MUTED, "bold")
    stages = [
        ("1. Wave Plan Preview", "POST /api/waves/plan строит|DAG-слои (Слой 1 → Слой 2)|и ловит exact / nested / glob.", P.L1, P.L1_BG, P.L1_BORDER),
        ("2. Shared Convention", "Неизменяемый блок правил|в work_run.convention_block|и стабильном KV-префиксе.", P.L2, P.L2_BG, P.L2_BORDER),
        ("3. ACP + Gatekeeper", "ParserACP, AllowedPaths,|LoopDetector, read-only MCP|и check-write в worktree.", P.DANGER, P.DANGER_BG, P.DANGER_BORDER),
        ("4. 3-way + mergiraf", "Бесконтактный merge-tree|и opt-in структурный merge|VRN_STRUCTURAL_MERGE=1.", P.C4, P.C4_BG, P.C4_BORDER),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(stages):
        x = 30 + i * 200
        if i:
            arrow(x - 16, 178, x - 2, 178, P.MUTED)
        node(x, 138, 182, head, detail, bg, col, bdr, h=84)

    line(30, 238, 812, 238, P.RULE, 0.9)
    text(30, 250, "АТОМАРНОЕ СЛИЯНИЕ, BLRD И ДОКАЗАТЕЛЬНАЯ БИСЕКЦИЯ (ADR-0038 · ADR-0041)", 10.2, P.MUTED, "bold")

    rect(30, 274, 248, 264, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(44, 286, "ACP Wave 2 Gatekeeper", 13.0, P.DANGER, "bold", 220)
    rows(
        44,
        310,
        "• Листовой stdlib-клиент без|  внешних зависимостей.|• Write-time контроль путей|  AllowedPaths + запрет правок|  в .git и openspec/specs.|• LoopDetector со скользящим|  окном останавливает холостой|  цикл повторов инструмента.|• Валидация MCP: только|  loopback и read-only.|• Fail-closed отказ при отсутствии|  явного обработчика прав.",
        220,
        10.8,
        P.BODY,
        15.0,
    )

    rect(297, 274, 248, 264, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(311, 286, "BLRD и BatchMergeDialog", 13.0, P.C4, "bold", 220)
    rows(
        311,
        310,
        "• EvaluateBatchRisk оценивает|  риск совместного слияния|  кандидатов волны заранее.|• PartitionSafeBatches делит|  большой батч на безопасные|  подпачки с сохранением порядка.|• BatchMergeDialog показывает|  оператору BLRD-превью до A4.|• Опциональный mergiraf|  (VRN_STRUCTURAL_MERGE=1)|  проверяет отсутствие маркеров|  конфликта и откатывается.|• harness_merge_log + git_proof.",
        220,
        10.8,
        P.BODY,
        15.0,
    )

    rect(564, 274, 248, 264, P.L4_BG, r=10, stroke_color=P.L4_BORDER, stroke_w=0.9)
    text(578, 286, "BisectBatch · O(log N)", 13.0, P.L4, "bold", 220)
    rows(
        578,
        310,
        "• При падении интеграции батча|  запускается бинарная бисекция|  с лимитом проб MaxProbes.|• Гарантия probe(Passed) == true:|  объединённый набор Passed|  повторно проверяется до выхода.|• Если две по отдельности|  зелёные части конфликтуют|  вместе, ставится флаг|  InteractionConflict = true и|  части идут в Sequential.|• Виновники (Culprits) выводятся|  в диагностике ошибки слияния.",
        220,
        10.8,
        P.BODY,
        15.0,
    )
    doc.showPage()


def page4_context_and_cursor():
    page(
        4,
        f"КОНТЕКСТ И КУРСОР   /   ADR-0004 · ADR-0039 · ADR-0040 · {HEAD_SHA}",
        "Контекст, восстановление по курсору и KV-префикс",
        "Сессия восстанавливается по курсору без потерь, а канонический порядок секций и BlobOutlineCache сохраняют KV-кэш.",
        "Основание   internal/agentcli/contextpack   /   internal/langast/blob_cache.go   /   internal/agentcli/delivery",
    )
    rect(30, 114, 782, 86, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(44, 123, "Кэш-дружелюбная сборка контекста (ADR-0039 · ADR-0040)", 12.2, P.INK, "bold")
    for x, w, cmd, lines in [
        (44, 232, "CanonicalSectionOrder", "Стабильные артефакты (OpenSpec,|ADR, Shared Convention Block) строго|перед динамическим хвостом."),
        (296, 238, "PromptPrefixCacheMeta", "Вычисляет stable_prefix_sha:|изменение хвоста не сбрасывает|KV-префикс промпта агента."),
        (556, 240, "BlobOutlineCache (LRU)", "Content-addressed кэш по GitBlobOID|с глубоким клонированием для|OutlineFile и codemap (-race safe)."),
    ]:
        text(x, 145, cmd, 11.4, P.C4, "bold", w)
        rows(x, 163, lines, w, 10.6, P.BODY, 13.8)
    for x in (284, 544):
        line(x, 144, x, 192, P.RULE, 0.9)

    text(30, 214, "ВОССТАНОВЛЕНИЕ СЕССИИ ПО НЕЗАВИСИМОМУ КУРСОРУ (INBOX / WATCH / ACK)", 10.2, P.MUTED, "bold")
    lanes = [
        (104, "Harness / ACP", P.MUTED),
        (308, "Агент", P.BODY),
        (528, "vrn agent", P.C4),
        (740, "Desk и SSE", P.OBSIDIAN),
    ]
    for x, label, col in lanes:
        rect(x - 70, 236, 140, 26, col, r=6)
        center(x, 242, label, 11.6, P.PAPER, 132)
        line(x, 262, x, 444, P.RULE_STRONG, 1.0)

    def send(a, b, y, caption, color=P.BODY):
        x, u = lanes[a][0], lanes[b][0]
        center((x + u) / 2, y - 15, caption, 10.8, color, abs(x - u) - 8)
        arrow(x, y, u, y, color)

    send(0, 1, 290, "Запуск / перезапуск волны", P.MUTED)
    send(1, 2, 315, "context --since / inbox / watch", P.BODY)
    send(2, 3, 340, "GET /api/events или /inbox", P.C4)
    send(3, 2, 365, "Ответ по плану v2 / части R2", P.C4)
    send(2, 1, 390, "JSON-пакет + cursor + prefix_sha", P.BODY)
    center(418, 400, "Агент применил решение", 10.6, P.MUTED, 196, "normal")
    send(1, 2, 434, "ack -cursor TOKEN", P.INK)

    rect(34, 322, 248, 86, P.SUBTLE, r=8, stroke_color=P.RULE_STRONG, stroke_w=0.7)
    rows(44, 332, "inbox выдаёт мгновенный снимок.|watch подписывается на SSE /api/events|и завершается после пакета.|Таймаут wait не открывает запись.", 228, 10.6, P.BODY, 14.8)

    rect(546, 378, 266, 64, P.L3_BG, r=8, stroke_color=P.L3_BORDER, stroke_w=0.8)
    rows(556, 387, "У каждого consumer своя позиция.|ack двигает только курсор чтения.|Передача запуска — через handoff.", 246, 10.6, P.BODY, 14.6)

    rect(30, 460, 382, 78, P.DANGER_BG, r=8, stroke_color=P.DANGER_BORDER, stroke_w=0.8)
    text(43, 469, "Сбой до ack и 5-событийные хуки (ADR-0006)", 11.8, P.DANGER, "bold")
    rows(43, 488, "До ack события остаются в очереди consumer — ни один|ответ не теряется. vrn hook (PreToolUse/Stop-gate) и|gitleaks/v8 действуют при каждом вызове инструмента.", 356, 10.7, P.BODY, 14.5)

    rect(430, 460, 382, 78, P.PAPER, r=8, stroke_color=P.RULE_STRONG, stroke_w=0.8)
    text(443, 469, "Разделение CLI и консультация без записи", 11.8, P.INK, "bold")
    rows(443, 488, "Операторский vrn (setup, doctor, hook, worktree audit)|изолирован от vrn agent. Для read-only анализа чужой|задачи агент использует consult без захвата write-права.", 356, 10.7, P.BODY, 14.5)
    doc.showPage()


def page5_desk_diff_oversight():
    page(
        5,
        "ОПОРЫ 4 И 5   /   SLIDING DESK · DIFFSHEET · TODAYSHIFT · CLAIMS",
        "Sliding Desk, DiffSheet, TodayShift и карантин сигналов",
        "Тихая точность Quiet Precision: 12 тем OKLCH (WCAG AA+), 9 локалей, нативный macOS Shell и антиштамповочный надзор.",
        "Основание   ADR-0013 · ADR-0025 · ADR-0028 · ADR-0034   /   web/src/features/desk/   /   macos/",
    )
    text(30, 116, "ПРОЕКЦИИ ДЛЯ ВНИМАНИЯ ОПЕРАТОРА", 10.2, P.MUTED, "bold")
    cards = [
        ("DiffSheet (ADR-0034 · ADR-0036)", "Architectural Flow Order, баннер|Intent vs. Diff Drift, фильтры|Все / Вне плана / Высокий риск /|Только код / Выжившие мутанты.|Навигация клавишами [ и ].", P.DANGER, P.DANGER_BG, P.DANGER_BORDER),
        ("TodayShiftOverlay (Oversight)", "TodayShiftOversight: телеметрия|Review Fatigue без блокирующих|модалок. График параллелизма и|темпа смены. TodayShiftFriction:|топ трений → задача в 1 клик.", P.L3, P.L3_BG, P.L3_BORDER),
        ("Карантин и Claims (ADR-0013)", "Внешние .eml/Jira/чаты идут в|карантин с provenance. Выделение|в SelectionToolbar: Проверить,|В план, Оспорить. Конфликт с|кодом поджигает маркер ≠.", P.C4, P.C4_BG, P.C4_BORDER),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(cards):
        x = 30 + i * 271
        node(x, 138, 240, head, detail, bg, col, bdr, h=116)

    line(30, 272, 812, 272, P.RULE, 0.9)
    rect(30, 288, 382, 250, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(44, 300, "Quiet Precision UI и граница macOS Shell (ADR-0028)", 12.6, P.INK, "bold", 354)
    rows(
        44,
        324,
        "• 12 адаптивных тем с OKLCH-гармонией (color-mix, WCAG AA+)|  и 9 локалей интерфейса без лишнего визуального хрома.|• Нативный macOS Spotlight (.hudWindow с адаптивным тинтом,|  Ctrl+Option+Space / Option+Cmd+K) и плавающий рекордер —|  веб-интерфейс не дублирует системный поиск.|• Скользящие листы без боковой панели: корешки 1..N с|  drag-and-reorder, закреплённый Якорь sheets[0] и хоткеи|  по e.code (H Поток, O Exposé, G Граф, [ / ] навигация).|• Встроенный гибридный поиск PG17 (tsvector + pg_trgm + RRF|  + Okapi BM25 fallback) не индексирует личные письма.",
        354,
        10.8,
        P.BODY,
        17.6,
    )

    rect(430, 288, 382, 250, P.SUBTLE, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(444, 300, "Три контура «Потока» и правило маркера ≠", 12.6, P.INK, "bold", 354)
    rows(
        444,
        324,
        "• Ждут решения (A1–A4): только реальные точки, где нужен|  ответ оператора; архивный шум не засоряет очередь.|• Внешние сигналы (Карантин): сырые .eml, Jira и ответы|  чужих ИИ очищены от невидимых инъекций и секретов до|  записи в blob и не попадают агенту без вашего шага.|• Недавно в main: изменения, подтверждённые git_proof.|• Единственный тревожный маркер ≠ зарезервирован строго|  для конфликтов с реальностью: опровергнутых Claims,|  расхождений Reflexion C4, выживших мутантов и A3.|• Публикация комментария в Jira всегда opt-in при CP2.",
        354,
        10.8,
        P.BODY,
        17.6,
    )
    doc.showPage()


def page6_dual_contour_graph():
    page(
        6,
        "ОПОРА 2   /   REALITYGRAPH · WORKING-SET · БЮДЖЕТ ЭРОЗИИ",
        "Двухконтурный RealityGraph, Working-Set и бюджет эрозии",
        "Код остаётся цельным для агентов (max CC 58 <= 60), а человек исследует систему через проекции Working-Set и INV-*.",
        "Основание   ADR-0014 · ADR-0037 · ADR-0044 · ADR-0045   /   web/src/lib/reality-graph/   /   .vernier/policy.yaml",
    )
    text(30, 116, "5 СЛОЁВ REALITYGRAPH И 4 ЭПИСТЕМИЧЕСКИХ УРОВНЯ (GRAPH FIREWALL)", 10.2, P.MUTED, "bold")
    layers = [
        ("Boundary (C4)", "24 компонента,|контракты и код", P.C4, P.C4_BG, P.C4_BORDER),
        ("Intent", "45 ADR, 8 OpenSpec,|16 INV-001..016", P.L2, P.L2_BG, P.L2_BORDER),
        ("Work", "Активные задачи|и волны DAG", P.L1, P.L1_BG, P.L1_BORDER),
        ("Proof", "DiffSheet, Eval,|мутации, git_proof", P.L4, P.L4_BG, P.L4_BORDER),
        ("Signal", "Карантин .eml|и Claims (≠)", P.L3, P.L3_BG, P.L3_BORDER),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(layers):
        x = 30 + i * 160
        if i:
            arrow(x - 16, 170, x - 2, 170, P.MUTED)
        node(x, 138, 142, head, detail, bg, col, bdr, h=64)

    tiers = [
        ("≠ Conflict (1.0)", "Опровергнутые Claims и|AST-расхождения Reflexion", P.DANGER, P.DANGER_BG, P.DANGER_BORDER),
        ("+ Verified (0.9)", "Reflexion AST, git_proof,|Scenario Evidence, INV-*", P.L4, P.L4_BG, P.L4_BORDER),
        ("• Declared (0.65)", "architecture.yaml,|frontmatter ADR/OpenSpec", P.L2, P.L2_BG, P.L2_BORDER),
        ("? Inferred (0.25)", "Упоминания в тексте;|0% 2-hop мостов (Firewall)", P.MUTED, P.SUBTLE, P.RULE_STRONG),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(tiers):
        x = 30 + i * 200
        node(x, 214, 182, head, detail, bg, col, bdr, h=62)

    line(30, 290, 812, 290, P.RULE, 0.9)
    rect(30, 304, 248, 234, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(44, 316, "Working-Set Graph (ADR-0045)", 12.6, P.C4, "bold", 220)
    rows(
        44,
        339,
        "• Виртуальная проекция поверх|  неизменяемого RealityGraph.|• BFS-фокусировка с 2-м шагом|  ADR и OpenSpec; фоновые узлы|  сворачиваются без шума.|• Одиночный клик открывает|  правый 340 px GraphNodeInspector|  с закреплением фрагмента кода|  PinnedCodeExcerpt.|• GraphFloatingHud (зум, панорама,|  стрелки рёбер) и 9 локалей.|• Tab: Горизонт ↔ Карта слоёв.",
        220,
        10.7,
        P.BODY,
        15.2,
    )

    rect(297, 304, 248, 234, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(311, 316, "KnowledgeOverlay и INV-*", 12.6, P.L2, "bold", 220)
    rows(
        311,
        339,
        "• C4NodeSheet и KnowledgeOverlay|  показывают живые карточки|  16 инвариантов INV-001..016.|• Переход в один клик от карточки|  инварианта к проверяющему тесту|  и 119 трассам код → тест.|• Правый рельс «Связи» (cap = 7)|  с автолинзой defaultLensForNode|  и честным пустым состоянием.|• Deep-links ?open=c4:desk,|  ?open=adr:ADR-0045.|• Закрепление Якоря sheets[0].",
        220,
        10.7,
        P.BODY,
        15.2,
    )

    rect(564, 304, 248, 234, P.SUBTLE, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(578, 316, "Бюджет эрозии (ADR-0037)", 12.6, P.INK, "bold", 220)
    rows(
        578,
        339,
        "• Код не дробится искусственно|  ради визуального комфорта.|• .vernier/policy.yaml ratchet:|  - max_file_lines <= 600|  - max_func_lines <= 120|  - max_nesting <= 7|  - max_cognitive_complexity <= 60|    (текущий факт: 58).|• DualContourSummary оценивает|  AgentRisk и HumanRisk.|• Reflexion диагностирует|  hub_autonomy_risk и|  over_fragmentation.",
        220,
        10.7,
        P.BODY,
        15.2,
    )
    doc.showPage()


def preview():
    tmp = root / "tmp" / "pdfs"
    tmp.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory(dir=tmp) as folder:
        subprocess.run(
            ["pdftoppm", "-png", "-scale-to", "1450", str(out), f"{folder}/page"],
            check=True,
        )
        pages = [
            Image.open(path).convert("RGB")
            for path in sorted(Path(folder).glob("page-*.png"))
        ]
        assert len(pages) == TOTAL, len(pages)
        w, h = pages[0].size
        sheet = Image.new("RGB", (w, len(pages) * (h + 20) - 20), P.RULE)
        for i, image in enumerate(pages):
            sheet.paste(image, (0, i * (h + 20)))
        sheet.save(out.with_suffix(".png"))


if __name__ == "__main__":
    page1_platform()
    page2_oracle_lifecycle()
    page3_waves_and_merge()
    page4_context_and_cursor()
    page5_desk_diff_oversight()
    page6_dual_contour_graph()
    doc.save()
    preview()
    print(f"Built {out.name}: {TOTAL} landscape slides ({HEAD_SHA})")

"""Print the Vernier v0.6.1 practical guide in Quiet Precision style. Run with Python 3 and reportlab."""
import os
import re
import sys
from pathlib import Path
from reportlab.lib.colors import HexColor
from reportlab.lib.pagesizes import A4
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
TOTAL_PAGES = 18

out = root / "output" / "pdf" / "vernier-atlas.pdf"
out.parent.mkdir(parents=True, exist_ok=True)
os.environ.setdefault("SOURCE_DATE_EPOCH", "1797292800")
doc = Canvas(str(out), pagesize=A4, invariant=True)
doc.setTitle("Vernier v0.6.1. Практическое руководство")
doc.setSubject("A0-as-Oracle, Sliding Desk, Wave Orchestrator, Hedwig A0-A4 и RealityGraph")
doc.setAuthor("Vernier")
doc.setCreator("Vernier")
W, H = A4
L = 43
R = W - L
D = R - L
ink, muted, primary = P.INK, P.MUTED, P.INK
pale, rule, accent = P.SUBTLE, P.RULE, P.DANGER
blue, sky = P.L2, P.L2_BG
link_hue = P.LINK
paper = P.PAPER
number = 0


def draw_brand_header(canvas, page_h, x, y):
    canvas.setFillColor(HexColor(P.OBSIDIAN))
    canvas.roundRect(x, page_h - y - 10, 9, 9, 2, fill=1, stroke=0)


def block(x, y, w, h, color, r=6):
    doc.setFillColor(HexColor(color))
    doc.roundRect(x, H - y - h, w, h, r, stroke=0, fill=1)


def line(x1, y1, x2, y2, color=rule, width=1):
    doc.setStrokeColor(HexColor(color))
    doc.setLineWidth(width)
    doc.line(x1, H - y1, x2, H - y2)


def text(x, y, s, size=14, font="normal", color=ink, align="left"):
    doc.setFont(font, size)
    doc.setFillColor(HexColor(color))
    width = pdfmetrics.stringWidth(s, font, size)
    if align == "right":
        x -= width
    if align == "center":
        x -= width / 2
    assert x >= L - 2 and x + width <= R + 2, (number, s, x, width)
    doc.drawString(x, H - y - size, s)


def wrap(s, w, size, font):
    rows = []
    for para in s.split("\n"):
        current = ""
        for word in para.split():
            test = (current + " " + word).strip()
            if pdfmetrics.stringWidth(test, font, size) > w:
                assert current, (number, word, w)
                rows.append(current)
                current = word
            else:
                current = test
        rows.append(current)
    return rows


def paragraph(y, s, x=L, w=D, size=13.5, lead=19, font="normal", color=ink):
    for row in wrap(s, w, size, font):
        text(x, y, row, size, font, color)
        for url in re.finditer(r"http://127[.]0[.]0[.]1:879[12]/(?:[?]editor)?", row):
            left = x + pdfmetrics.stringWidth(row[: url.start()], font, size)
            right = left + pdfmetrics.stringWidth(url.group(), font, size)
            line(left, y + size + 2, right, y + size + 2, link_hue, 0.6)
            doc.linkURL(url.group(), (left, H - y - lead, right, H - y), relative=0, thickness=0)
        y += lead
    return y


def link(n, x, y, w, h):
    doc.linkRect("", str(n), (x, H - y - h, x + w, H - y), thickness=0)


def chapter(label, title, lead, kind=0):
    global number
    number += 1
    doc.setFillColor(HexColor(P.CANVAS))
    doc.rect(0, 0, W, H, stroke=0, fill=1)
    doc.setFillColor(HexColor(P.PAPER))
    doc.setStrokeColor(HexColor(P.RULE))
    doc.setLineWidth(0.75)
    doc.roundRect(22, 18, W - 44, H - 36, 12, stroke=1, fill=1)
    doc.bookmarkPage(str(number))
    doc.addOutlineEntry(title.replace("\n", " "), str(number), level=0)
    color = [primary, blue, accent][kind]
    draw_brand_header(doc, H, L, 31)
    text(L + 15, 31, "Vernier", 12, "bold", ink)
    text(L + 74, 32, f"{VERSION_LABEL} · {HEAD_SHA}", 9.5, "normal", muted)
    text(R, 31, label, 10.5, "bold", color, "right")
    line(L, 54, R, 54, P.RULE_STRONG, 1.0)
    if number > 1:
        line(L, 786, R, 786, P.RULE, 0.85)
        text(L, 797, "К содержанию", 11, "bold", link_hue)
        link(1, L, 786, 110, 30)
        text(R, 797, f"{number:02d} / {TOTAL_PAGES:02d}", 11.5, "bold", ink, "right")
    y = paragraph(72, title, size=25.5, lead=30.5, font="bold")
    return paragraph(y + 10, lead, size=14.5, lead=20, font="serif", color=muted) + 18


def strip(y, blocks, color=primary, bg=pale):
    sep = 22
    w = (D - (len(blocks) - 1) * sep) / len(blocks)
    h = 16 + 17 * max(len(wrap(t, w - 12, 12.8, "bold")) for t in blocks)
    for i, t in enumerate(blocks):
        x = L + (sep + w) * i
        block(x, y, w, h, bg)
        rows = wrap(t, w - 12, 12.8, "bold")
        for j, row in enumerate(rows):
            text(x + w / 2, y + h / 2 - len(rows) * 8.5 + j * 17, row, 12.8, "bold", color, "center")
        if i:
            mid = y + h / 2
            line(x - 17, mid, x - 5, mid, color, 1.4)
            line(x - 10, mid - 4.5, x - 5, mid, color, 1.4)
            line(x - 10, mid + 4.5, x - 5, mid, color, 1.4)
    return y + h + 20


def wave_dag(y):
    block(L, y, D, 28, P.OBSIDIAN)
    text(W / 2, y + 6, "Wave Plan Preview (POST /api/waves/plan)", 13.0, "bold", paper, "center")
    y += 34
    w_box = (D - 20) / 2
    for idx, (lbl, desc, col, bg) in enumerate([
        ("Слой 1 · Параллельно", "R1 (ядро) и R3 (док.) — пути не пересекаются", P.C4, P.C4_BG),
        ("Слой 2 · После Слой 1", "R2 (UI-проекция) — зависит от контракта R1", P.L2, P.L2_BG),
    ]):
        x = L + idx * (w_box + 20)
        block(x, y, w_box, 48, bg)
        text(x + 11, y + 7, lbl, 12.2, "bold", col)
        paragraph(y + 24, desc, x=x + 11, w=w_box - 22, size=11.0, lead=13.5, color=P.BODY)
    return y + 60


def revised_parts(y):
    for i, (name, old, new, col, bg) in enumerate([
        ("R1", "Ядро расчёта (v1)", "Приёмка сохраняется (ADR-0002)", P.L4, P.L4_BG),
        ("R2", "UI-проекция (v2)", "Пересмотр + eval + мутационный гейт", P.L2, P.L2_BG),
    ]):
        yp = y + 40 * i
        block(L, yp, D, 34, bg)
        text(L + 12, yp + 9, name, 13, "bold", col)
        text(L + 50, yp + 9, old, 13, "normal", ink)
        mx = L + 195
        line(mx, yp + 17, mx + 22, yp + 17, col, 1.5)
        line(mx + 16, yp + 12, mx + 22, yp + 17, col, 1.5)
        line(mx + 16, yp + 22, mx + 22, yp + 17, col, 1.5)
        text(mx + 34, yp + 9, new, 13, "bold", col)
    return y + 92


def steps(y, entries, color=primary, branch=False):
    for i, (tag, head, body) in enumerate(entries):
        x = L + 60
        row_y = y
        text(L + 22, y, tag, 13.5, "bold", color, "center")
        text(x, y, head, 14.8, "bold")
        y = paragraph(y + 21, body, x=x, w=D - 60, size=13.2, lead=18.2) + 15
        if branch and i < len(entries) - 1:
            line(L + 22, row_y + 21, L + 22, y - 4, rule, 1.6)
        elif i < len(entries) - 1:
            line(L, y - 9, R, y - 9)
    return y


def note(y, head, body, color=primary, bg=pale):
    h = 46 + len(wrap(body, D - 34, 13.0, "normal")) * 18.2
    y = max(y, 756 - h)
    block(L, y, D, h, bg)
    block(L, y, 3, h, color)
    text(L + 16, y + 10, head, 13.5, "bold", color)
    return paragraph(y + 32, body, x=L + 16, w=D - 34, size=13.0, lead=18.2) + 14


def close(y):
    print(number, round(y))
    assert y <= 771, (number, y)
    doc.showPage()


def sheet(section, title, lead, entries, footer, flow=None, kind=0, branch=False):
    y = chapter(section, title, lead, kind)
    color, bg = [(primary, pale), (blue, sky), (accent, P.DANGER_BG)][kind]
    if flow:
        y = flow(y) if callable(flow) else strip(y, flow, color, bg)
    y = steps(y, entries, color, branch)
    close(note(y, *footer, color, bg))


# Page 1: Cover & Table of Contents
number = 1
doc.setFillColor(HexColor(P.CANVAS))
doc.rect(0, 0, W, H, stroke=0, fill=1)
doc.setFillColor(HexColor(P.PAPER))
doc.setStrokeColor(HexColor(P.RULE))
doc.setLineWidth(0.75)
doc.roundRect(22, 18, W - 44, H - 36, 12, stroke=1, fill=1)
doc.bookmarkPage("1")
doc.addOutlineEntry("Содержание", "1")
draw_brand_header(doc, H, L, 40)
text(L + 16, 36, "Vernier", 18, "bold", ink)
text(R, 42, f"{VERSION_LABEL} · {HEAD_SHA}    /    {HEAD_DATE}", 11, "bold", muted, "right")
line(L, 70, R, 70, P.RULE_STRONG, 1.2)
text(L, 96, "Практическое руководство", 34, "bold")
y = paragraph(
    144,
    "Генерация кода стала дешёвой. Самый дефицитный ресурс разработки — внимание, когнитивная ясность и обоснованное доверие оператора.",
    size=17,
    lead=23.5,
    font="serif",
    color=ink,
)
y = paragraph(
    y + 10,
    "Локальный детерминированный верификационный и координационный контур (A0-as-Oracle + Sliding Desk + Wave Orchestrator) для безопасного управления 3–6 параллельными AI-агентами без слепого «штампования».",
    size=13.5,
    lead=19,
    color=P.BODY,
)
y = strip(y + 14, ["A0-as-Oracle", "Sliding Desk", "Wave Orchestrator"])
text(L, y - 4, "Содержание (18 страниц)", 15.5, "bold")
y += 24
for n, title, detail in [
    (2, "Миссия, метрики v0.6.1 и пять несущих опор", "4 контейнера, 24 C4, 45 ADR, 8 OpenSpec, 16 INV-*, max CC 58 <= 60"),
    (3, "Быстрый старт, Quiet Precision UI и macOS Shell", "12 тем OKLCH, 9 локалей, .hudWindow Spotlight, vrn doctor / setup / desk"),
    (4, "Цикл полномочий A0–A4 и чекпоинты CP1 / CP2", "Разделение шкал A0–A4 / L0–L2 / C1–C4 и выборочный пересмотр R1/R2"),
    (5, "A0-as-Oracle, античит, мутации и 16 инвариантов", "Evaluator, test-guard, DiffSheet, spec_test_conflict, holdout (с. 5–8)"),
    (9, "Параллельные волны, ACP Gatekeeper и слияние", "Wave Plan Preview, Shared Convention Block, mergiraf, BLRD, BisectBatch (с. 9–12)"),
    (13, "Калиброванная автономия Hedwig и TodayShiftOverlay", "Anti-Rubber-Stamp Guard, Review Fatigue и TodayShiftFriction (с. 13–14)"),
    (15, "Двухконтурность, RealityGraph, Claims и платформа", "Бюджет эрозии, Working-Set, Node Inspector, карантин и PG17 RAG (с. 15–18)"),
]:
    line(L, y, R, y)
    text(L, y + 8, f"{n:02d}", 14.5, "bold", primary)
    text(L + 38, y + 7, title, 13.5, "bold")
    text(L + 38, y + 25, detail, 11.8, "normal", muted)
    link(n, L, y, D, 44)
    y += 44
close(y)

# Page 2: Mission & 5 Pillars
sheet(
    f"Миссия и архитектура   /   {VERSION_LABEL}",
    "Пять несущих опор Vernier v0.6.1",
    "В одном локальном репозитории без внешних облаков работают 4 контейнера, 24 C4-компонента (24/24 ADR), 45 ADR, 8 OpenSpec (173 требования, 330 сценариев, 16 INV-*) и 119 трасс код → тест.",
    [
        ("1", "A0-as-Oracle, LLM-as-Advisor (ADR-0033, 0036, 0044)", "Агент не имеет права объявлять свою работу правильной. Изолированный Evaluator по tree_sha, test-guard + prod_diff, diff-scoped мутационный гейт, 16 INV-* и frozen holdout/ProtectedPaths устанавливают факты."),
        ("2", "Двухконтурность: код и проекции (ADR-0034, 0037, 0045)", "Код не дробится ради визуального комфорта (DualContourSummary, max CC 58 <= 60). Когнитивную нагрузку снимают DiffSheet, GraphOverlay (Working-Set + Node Inspector) и карточки INV-*."),
        ("3", "Параллельные волны и ACP (ADR-0035, 0038..0042)", "Worktrees + check-write, Wave Plan Preview (DAG), Shared Convention Block в стабильном KV-префиксе, BlobOutlineCache, живой ACP Gatekeeper + LoopDetector, mergiraf, BLRD и BisectBatch O(log N)."),
        ("4", "Автономия Hedwig и Quiet Precision UI (ADR-0028, 0029, 0043)", "Hedwig + Anti-Rubber-Stamp Guard защищают A3 и high-risk. TodayShiftOverlay отслеживает Review Fatigue и трения. 12 тем OKLCH (WCAG AA+), 9 локалей и нативный macOS Spotlight (.hudWindow)."),
    ],
    ("Без иллюзий (ADR-0025)", "Каждая гарантия опирается на проверяемый детерминированный механизм — от SHA-256 снимка плана и мутаций до криптографического EvidenceSHA256 и git_proof."),
)

# Page 3: Quick Start & Quiet Precision UI + macOS Shell
sheet(
    "Опора 5   /   Quiet Precision и macOS Shell",
    "Старт, Sliding Desk и граница Web / macOS",
    "Откройте http://127.0.0.1:8791/ после сборки. Интерфейс работает без боковой панели, а системные инструменты вынесены в macOS Shell.",
    [
        ("1", "Запуск за две минуты", "Соберите UI и бинарники (make web-build && make build), выполните ./bin/vrn doctor и ./bin/vrn setup, затем ./bin/vrn desk. Для пробы без правки проекта есть vrn demo."),
        ("2", "12 адаптивных тем OKLCH и 9 локалей (ADR-0028)", "Гармония OKLCH + color-mix (WCAG AA+), 9 локалей со стабильными ключами API и полные RU/EN хоткеи по e.code (H Поток, O Exposé, G Граф, [ / ] навигация)."),
        ("3", "Граница Web и Native macOS Shell", "В Vernier.app нативный macOS Spotlight (.hudWindow с адаптивным тинтом, Ctrl+Option+Space / Option+Cmd+K) и плавающий рекордер убирают дублирующий веб-поиск и лишний хром."),
        ("4", "Скользящие листы и Якорь sheets[0]", "Каждый клик открывает лист справа от источника. Корешки 1..N поддерживают drag-and-reorder, а Якорь sheets[0] закреплён и не вытесняется."),
    ],
    ("Единственный тревожный маркер ≠", "Спокойная палитра Quiet Precision не утомляет зрение. Терракотовый маркер ≠ горит только при реальном конфликте: опровергнутый Claim, расхождение Reflexion, выживший мутант или A3."),
    ["vrn doctor / setup", "Sliding Desk (web/)", "macOS .hudWindow"],
)

# Page 4: A0-A4 Cycle & Checkpoints
sheet(
    "Ядро процесса   /   Полномочия A0–A4",
    "Цикл A0–A4 и выборочный пересмотр частей",
    "Шкалы в Vernier строго разделены (ADR-0029): A0–A4 задают полномочия, L0–L2 (--tier) — глубину контекста, C1–C4 — масштаб архитектуры.",
    [
        ("A0", "Машинные проверки и оракул (всегда fail-closed)", "Поиск тредов, запуск разрешённых тестов, check-write, хуки, Evaluator, мутации и holdout выполняются детерминированно без возможности обхода."),
        ("A1", "Короткое уточнение (2–8 вариантов)", "Закрывает конкретный вопрос по трактовке или открывает blameless клапан spec_test_conflict. Само по себе не открывает запись в репозиторий."),
        ("A2", "Решения по точным версиям (CP1 и CP2)", "Утверждение плана OpenSpec (CP1, SHA-256 снимка) и независимая приёмка частей R1/R2 на CP2 с привязкой к ревизии rev и коммиту SHA."),
        ("A3 / A4", "Критический риск (A3) и слияние в Git (A4)", "Смена контракта или защищённого пути требует A3; слияние выполняется на A4 через бесконтактный 3-way merge-tree с последующим git_proof."),
    ],
    ("Выборочный пересмотр (ADR-0002)", "Если в плане v2 меняется только критерий R2 (UI-проекция), ранее принятая независимая часть R1 (ядро расчёта) сохраняет свою приёмку без повторного ревью."),
    revised_parts,
    kind=1,
    branch=True,
)

# Page 5: A0-as-Oracle & Evaluator
sheet(
    "Опора 1   /   ADR-0033 · ADR-0008",
    "A0-as-Oracle и изолированный Evaluator",
    "Принцип A0-as-Oracle, LLM-as-Advisor запрещает агенту самостоятельно аттестовать свой патч как «готовый» — вердикт выносит read-only оракул.",
    [
        ("1", "Временный detached worktree по tree_sha", "internal/eval разворачивает чистое изолированное дерево по точному tree_sha предъявленного коммита. Исходная рабочая копия агента и оператора не затрагиваются."),
        ("2", "Инвариант dirty_after_eval == false", "Если проверяемая команда оставила временный неотслеживаемый файл или модифицировала рабочее дерево, Evaluator отклоняет прогон даже при коде возврата 0."),
        ("3", "Криптографический EvidenceSHA256", "Все входы, команды, результаты тестов и итог мутационного гейта сворачиваются в EvidenceSHA256, который привязывается к подаче результата и виден при приёмке."),
        ("4", "Запрет обхода по таймауту и устаревшей ревизии", "Истечение ожидания wait не даёт права писать. При смене плана или коммита прежнее свидетельство автоматически теряет применимость."),
    ],
    ("Проверка из CLI", "go run ./cmd/vrn agent eval --tree <tree_sha>\nПеред сдачей R1/R2 агент запускает Evaluator и прикладывает подтверждённый EvidenceSHA256 к submit."),
    ["tree_sha коммита", "Detached Evaluator", "EvidenceSHA256"],
    kind=2,
)

# Page 6: Anti-cheating test-guard, prod_diff & spec_test_conflict
sheet(
    "Опора 1   /   Античит и клапан эскалации",
    "test-guard, prod_diff и spec_test_conflict",
    "Чтобы исключить reward hacking и «фейковый зелёный», Vernier анализирует AST тестовых и продуктовых изменений и даёт честный клапан при конфликте требований.",
    [
        ("1", "Античит test-guard и анализ prod_diff", "gotreesitter AST-guard сравнивает правки тестов с продуктовым диффом (prod_diff) и блокирует вставку t.Skip, удаление проверок и ослабление ассертов без явного A3 waiver."),
        ("2", "Пятисобытийные хуки безопасности (ADR-0006, 0011)", "vrn hook работает в точках session_start, before_turn, pre_tool, post_tool и stop. В контур встроены shell-токенизатор, gitleaks/v8, 2D IFC (Integrity x Confidentiality) и co-edit tracker."),
        ("3", "Blameless Escape Hatch: spec_test_conflict (ADR-0033)", "Когда спецификация OpenSpec противоречит существующему тесту, агент не подгоняет тест втихую: он вызывает vrn agent ask -reason spec_test_conflict и фиксирует friction-отчёт."),
        ("4", "Прозрачная фиксация в Desk", "Эскалация помечается тегом [spec_test_conflict], записывается в agent_friction_report и сразу попадает в очередь решений человека без обвинения исполнителя."),
    ],
    ("Разделение CLI (ADR-0006)", "Операторский vrn (setup, doctor, hook, worktree audit) строго отделён от непривилегированного vrn agent. Агент не может отключить собственные хуки."),
    ["AST test-guard", "prod_diff + 2D IFC", "spec_test_conflict"],
    kind=2,
)

# Page 7: Mutation Gate & DiffSheet
sheet(
    "Опоры 1 и 2   /   ADR-0034 · ADR-0036",
    "Мутационный гейт и ревью в DiffSheet",
    "Зелёные тесты ещё не доказывают, что новые проверки реально ловят ошибки. Diff-scoped мутации и Architectural Flow Order превращают ревью в точную диагностику.",
    [
        ("1", "Fail-closed diff-scoped мутационный гейт (ADR-0036)", "В режиме -mutate изолированный Evaluator вносит AST-мутации только в изменённые строки Go-диффа, восстанавливает байты после каждой пробы и сверяет порог -mutate-min-score."),
        ("2", "Диагностика l4_mutation_failed и подсветка в DiffSheet", "Если базовые тесты зелёные, но мутант выжил, Evaluator завершается с кодом l4_mutation_failed, формирует артефакт и подсвечивает выживших мутантов прямо на строках DiffSheet."),
        ("3", "Architectural Flow Order и Intent vs. Diff Drift (ADR-0034)", "DiffSheet раскладывает файлы не по алфавиту, а по архитектурным слоям сверху вниз и показывает баннер Intent vs. Diff Drift при правках вне согласованного плана."),
        ("4", "Пять фильтров и быстрая навигация [ / ]", "Переключайте срезы «Все / Вне плана / Высокий риск / Только код / Выжившие мутанты» и перемещайтесь по замечаниям и мутантам клавишами [ и ]."),
    ],
    ("Фокус внимания оператора", "Вместо сплошного чтения 40 файлов оператор сразу видит файлы вне плана, зоны высокого риска и конкретные строки с выжившими мутантами."),
    ["Diff-scoped AST", "l4_mutation_failed", "DiffSheet + [ / ]"],
    kind=1,
)

# Page 8: OpenSpec Invariants & Holdout/Canary
sheet(
    "Опора 1   /   ADR-0009 · ADR-0044",
    "16 инвариантов INV-* и frozen Holdout",
    "В 8 спецификациях OpenSpec закреплены 173 требования, 330 сценариев, 16 проверяемых инвариантов INV-001..INV-016 и 119 трасс код → тест.",
    [
        ("1", "Декларативные инварианты INV-001..INV-016", "Каждый инвариант в openspec/specs/*/spec.md имеет уникальный идентификатор и явную привязку (- Test: / - Property:). Bundle.Validate проверяет целостность и уникальность на каждой валидации."),
        ("2", "Живые карточки в KnowledgeOverlay и C4NodeSheet", "Инварианты не лежат мёртвым текстом в Markdown: в KnowledgeOverlay и на листе компонента C4NodeSheet отображаются живые карточки INV-* с прямым переходом к проверяющим тестам."),
        ("3", "Замороженные holdout/canary проверки (ADR-0044)", "SelectChecksWithHoldouts безусловно добавляет замороженные holdout и canary проверки к обязательным прогонам, защищая систему от переобучения тестов под локальный патч."),
        ("4", "Fail-closed защита ProtectedPaths", "ValidateHoldoutIntegrity блокирует несанкционированные правки защищённых путей holdout/canary и спецификаций до приёмки и слияния."),
    ],
    ("Проверка контрактов спецификаций", "Запускайте ./bin/vrn agent spec validate и ./bin/vrn agent arch check -reflexion -strict — они проверяют 16 INV-*, 119 трасс и соответствие 24 C4-компонентов коду."),
    ["8 OpenSpec · 16 INV-*", "Holdout / ProtectedPaths", "Карточки в UI"],
    kind=1,
)

# Page 9: Parallel Waves, Wave Plan Preview & KV Prefix
sheet(
    "Опора 3   /   ADR-0035 · ADR-0039 · ADR-0040",
    "Координация параллельных волн и KV-кэш",
    "Vernier планирует DAG-слои до запуска 3–6 агентов и фиксирует стабильный префикс промпта для экономии KV-кэша.",
    [
        ("1", "Визуальный Wave Plan Preview (POST /api/waves/plan)", "Строит DAG-слои (Слой 1 → Слой 2) и диагностирует перекрытия exact, nested и glob до старта. Конфликтующие части разводятся по слоям автоматически."),
        ("2", "Изоляция worktree и check-write (ADR-0003)", "Каждая часть получает отдельный git worktree и атомарное право записи на разрешённые пути; check-write и flock предотвращают гонки."),
        ("3", "Shared Convention Block и стабильный KV-префикс", "Неизменяемый Shared Convention Block и CanonicalSectionOrder (ADR-0039) размещают OpenSpec и ADR перед динамическим хвостом, сохраняя stable_prefix_sha."),
        ("4", "BlobOutlineCache для быстрого AST-обзора (ADR-0040)", "Content-addressed LRU-кэш по GitBlobOID с глубоким клонированием мгновенно отдаёт OutlineFile и codemap без повторного парсинга."),
    ],
    ("Эффект для параллельной волны", "Все 3–6 агентов волны разделяют стабильный префикс и общие конвенции, не сталкиваются в файлах и быстрее проходят прогрев контекста."),
    wave_dag,
)

# Page 10: Live ACP Runner, Gatekeeper & Read-Only MCP
sheet(
    "Опора 3   /   ADR-0032 · ADR-0042",
    "Живой ACP Runner, Gatekeeper и MCP",
    "Вторая волна ACP превращает координатор из наблюдателя в активного стража write-time политик, циклов и доступа к инструментам.",
    [
        ("1", "Листовой stdlib-клиент ACP (ParserACP)", "Пакет internal/coordinator/acp изолирован от бизнес-логики Координатора и внешних зависимостей: он управляет подпроцессом, чистит секреты и завершает группу процессов по -pgid без утечек."),
        ("2", "Write-time Gatekeeper и защита критичных путей", "На каждом запросе разрешения Gatekeeper сверяет путь с AllowedPaths запуска и безусловно блокирует запись в .git и openspec/specs, а также опасные shell-команды (fail-closed без обработчика)."),
        ("3", "LoopDetector со скользящим окном", "Детектор отслеживает повторяющиеся бесполезные вызовы инструментов в скользящем окне и останавливает зациклившегося агента до выжигания контекста и времени смены."),
        ("4", "Валидация loopback read-only MCP", "ValidateReadOnlyMCPServers допускает только локальные loopback MCP-серверы в режиме чтения, исключая неконтролируемые внешние побочные эффекты."),
    ],
    ("Единая граница безопасности", "ACP Gatekeeper дополняет 5-событийные хуки vrn hook: даже при сбое одного слоя второй удерживает агента строго внутри утверждённого плана."),
    ["ParserACP", "Write-time Gatekeeper", "LoopDetector + MCP"],
    kind=2,
)

# Page 11: Session Recovery & vrn agent Commands
sheet(
    f"Опора 3   /   ADR-0004 · {HEAD_SHA}",
    "Восстановление сессии и команды vrn agent",
    "Состояние задач, волн и ответов хранится в PostgreSQL 17. Закрытая или перезапущенная сессия агента восстанавливается детерминированно без потерь.",
    [
        ("1", "brief и context --since: быстрый вход в задачу", "vrn agent brief показывает активные задачи, совместимые для параллельного запуска части (schedule.compatible) и ревизию rev. context VRN-N --since T возвращает дельту требований и git.changed_files."),
        ("2", "inbox, watch (SSE) и независимый курсор ack", "inbox выдаёт мгновенный снимок пропущенных событий, watch подписывается на SSE /api/events. Только явный ack -cursor TOKEN продвигает позицию consumer — при сбое до ack ничего не теряется."),
        ("3", "plan, submit, ask и wait", "plan фиксирует критерии и входы (-input / -check); submit прикладывает R1/R2, SHA и EvidenceSHA256; wait --reply-to / -letter / -request ждёт ответа человека без обхода по таймауту."),
        ("4", "consult и атомарный handoff", "Для чтения чужой задачи без захвата прав записи служит consult. Передача активного запуска между агентами идёт через handoff offer / accept с отзывом прежних прав."),
    ],
    ("Два независимых контура чтения", "Чтение context не подтверждает доставку событий. Позиция потребителя хранится отдельно по проекту и consumer, а ack отклоняет чужой токен."),
    ["context --since", "inbox / watch (SSE)", "ack -cursor"],
)

# Page 12: Contactless Merge, mergiraf, BLRD & BisectBatch
sheet(
    "Опора 3   /   ADR-0007 · ADR-0038 · ADR-0041",
    "Атомарное слияние, BLRD и BisectBatch",
    "Приёмка кода (CP2) и включение в ветку (A4) разделены. Слияние волны проходит бесконтактно, с предварительным анализом рисков и доказательной бисекцией.",
    [
        ("1", "Бесконтактное 3-way слияние (git merge-tree)", "Vernier собирает дерево слияния в памяти Git без переключения ветки оператора. При конфликте из Desk отправляется merge-sync; после слияния фиксируются harness_merge_log и git_proof."),
        ("2", "Опциональный структурный merge mergiraf (ADR-0041)", "При включении VRN_STRUCTURAL_MERGE=1 адаптер вызывает AST-слияние mergiraf с таймаутом и проверкой отсутствия маркеров конфликта. При любой ошибке выполняется fail-safe откат на git merge-tree."),
        ("3", "BLRD-превью безопасных подпачек (BatchMergeDialog)", "EvaluateBatchRisk и PartitionSafeBatches заранее оценивают взаимный риск кандидатов волны и делят большой батч на безопасные подпачки с сохранением порядка прямо в BatchMergeDialog."),
        ("4", "Доказательная бисекция BisectBatch O(log N) (ADR-0038)", "Если совместный прогон падает, BisectBatch находит виновников (Culprits) и конфликты взаимодействия (InteractionConflict) с жёстким инвариантом probe(Passed) == true перед возвратом результата."),
    ],
    ("Граница проверки Git (ADR-0001)", "git_proof проверяет вхождение точного принятого SHA в историю целевой ветки. После squash или rebase SHA меняется — система честно запрашивает повторную сверку."),
    ["merge-tree + mergiraf", "BLRD-подпачки", "BisectBatch O(log N)"],
    kind=1,
    branch=True,
)

# Page 13: Calibrated Autonomy Hedwig & Anti-Rubber-Stamp Guard
sheet(
    "Опора 4   /   ADR-0029 · ADR-0043",
    "Калиброванная автономия Hedwig A0–A4",
    "Автономия не включается «рубильником вслепую»: Hedwig плавно калибрует уровень контроля по фактическому качеству, а Anti-Rubber-Stamp Guard защищает критичные решения.",
    [
        ("1", "Пошаговая калибровка Control Level (+/-1)", "Hedwig анализирует свежую историю возвратов, прохождений eval и темп ревью, предлагая повышение или понижение уровня на один шаг в границах A0..A4."),
        ("2", "Fail-closed Anti-Rubber-Stamp Guard", "EvaluateAutonomyGateWithHedwig жёстко запрещает автоделегирование на гейте A3, high-risk диффах, критичных путях и при повышенном риске штамповки — такие карточки всегда доходят до человека."),
        ("3", "Журнал autonomy_audit_log и окно вето", "Каждое делегированное действие и смена настроек фиксируются в autonomy_audit_log со снимком гейта (gate_snapshot). Для автослияния действует настраиваемое окно вето."),
        ("4", "Мгновенная отмена и возврат контроля в 1 клик", "Оператор может в любой момент перехватить решение, откатить автослияние или снизить Control Level без потери истории проверок."),
    ],
    ("Правило для A3 и высокого риска", "Никакая «зелёная серия» не снимает Anti-Rubber-Stamp Guard с критического риска и A3. Машинные проверки A0 остаются обязательными на всех уровнях."),
    ["Сигналы смен", "Hedwig (+/-1)", "Anti-Rubber-Stamp Guard"],
    kind=2,
)

# Page 14: TodayShiftOverlay Oversight & Friction Analytics
sheet(
    "Опора 4   /   ADR-0034 · ADR-0023",
    "Надзор смены: TodayShiftOverlay и трения",
    "Чтобы предотвратить усталость ревьюера без раздражающих блокировок, TodayShiftOverlay собирает честную телеметрию смены и топ трений агентов.",
    [
        ("1", "Review Fatigue без блокировок (TodayShiftOversight)", "Информационная карточка отслеживает темп ревью, долю быстрых одобрений, индикатор rubber_stamp_risk и рекомендацию перерыва cooldown_recommended — прозрачно и без принудительных таймеров."),
        ("2", "График параллелизма и темпа смены", "Показывает на одной шкале времени, сколько из 3–6 агентов работали одновременно, где копилось ожидание человека и с какой скоростью закрывались части волн."),
        ("3", "Аналитика топа трений смены (TodayShiftFriction)", "Группирует отчёты agent_friction_report (skill_unclear, cli_ergonomics, hook_false_positive, path_conflict, spec_test_conflict и др.) с проверкой подтверждения событиями harness."),
        ("4", "Создание задачи улучшения в 1 клик", "Из любой повторяющейся причины трения в TodayShiftFriction оператор в один клик создаёт задачу на правку навыка, спецификации или инструмента."),
    ],
    ("Честный friction без Goodhart-гейминга (ADR-0023)", "Система сопоставляет отчёт агента с реальным журналом harness_event (corroboration_status: corroborated / uncorroborated / contradicted)."),
    ["TodayShiftOversight", "График параллелизма", "TodayShiftFriction → VRN"],
)

# Page 15: Dual-Contour & Erosion Budget
sheet(
    "Опора 2   /   ADR-0037",
    "Двухконтурность и эрозионный бюджет",
    "Искусственное дробление файлов ради «красивого чтения» вредит навигации AI-агентов. Vernier держит код цельным в рамках жёсткого ratchet-бюджета.",
    [
        ("1", "Принцип двух контуров", "Первый контур — стабильный, семантически цельный код, удобный для агентов и AST-анализа. Второй контур — живые проекции в Sliding Desk, снимающие когнитивную нагрузку с человека."),
        ("2", "Эрозионный бюджет в .vernier/policy.yaml", "Автоматическая проверка arch check -erosion удерживает кодовую базу в границах: <= 600 строк на файл, <= 120 строк на функцию, max_nesting <= 7 и max_cognitive_complexity <= 60 (текущий факт: 58)."),
        ("3", "Неблокирующая сводка DualContourSummary", "Отчёт эрозии дополнительно рассчитывает AgentRisk и HumanRisk, позволяя заранее видеть накопление сложности без ложных блокировок сборки."),
        ("4", "Структурные диагностики Reflexion", "arch check -reflexion -strict выявляет расхождения C4-границ с реальными импортами, а также предупреждает о hub_autonomy_risk и микрофрагментации (over_fragmentation)."),
    ],
    ("Команда проверки бюджета", "go run ./cmd/vrn agent arch check -erosion\nПолитика .vernier/policy.yaml хранит пороги эрозии, правила plan_coupling и derived_paths."),
    ["<= 600L/file", "<= 120L/func · nest<=7", "max CC 58 <= 60"],
    kind=1,
)

# Page 16: Bidirectional RealityGraph & Working-Set
sheet(
    "Опора 2   /   ADR-0014 · ADR-0015 · ADR-0045",
    "RealityGraph, Working-Set и Node Inspector",
    "Единый детерминированный граф соединяет 5 слоёв (Boundary C4, Intent, Work, Proof, Signal) с 4 эпистемическими уровнями рёбер и защитным Graph Firewall.",
    [
        ("1", "Working-Set Dual Projection в GraphOverlay (ADR-0045)", "Вместо хаотичной паутины всех узлов проекция Working-Set фокусирует граф через BFS вокруг активных задач с 2-м шагом ADR и OpenSpec, сворачивая фоновый шум."),
        ("2", "Правый 340 px GraphNodeInspector и PinnedCodeExcerpt", "Одиночный клик по любому узлу открывает правый инспектор с его окружением, закреплением в Working Set и встроенным фрагментом кода PinnedCodeExcerpt. Масштаб и легенда — в GraphFloatingHud."),
        ("3", "Эпистемические уровни и Graph Firewall", "Рёбра ранжируются: ≠ Conflict (1.0), + Verified (0.9), • Declared (0.65), ? Inferred (0.25). Graph Firewall запрещает 2-hop мосты через untrusted и inferred — внешний шум не отравляет граф."),
        ("4", "Вход с любой точки и рельс «Связи» (cap = 7)", "Deep-links ?open=c4:desk, ?open=adr:ADR-0045 и ?open=spec:work-review открывают лист с правым рельсом «Связи», автолинзой defaultLensForNode и честным пустым состоянием."),
    ],
    ("Две линзы по клавише Tab", "В GraphOverlay (G) клавиша Tab переключает «Горизонт стола» (1-hop ≡ Связи + 2-hop фон) и «Карту слоёв» (C4 → ADR → OpenSpec → Задачи) на всех 9 локалях."),
    ["5 слоёв RealityGraph", "Working-Set BFS", "340px Inspector + Pin"],
    kind=1,
)

# Page 17: Quarantine, Claims & PG17 Hybrid Search
sheet(
    "Граница доверия   /   ADR-0013 · ADR-0026",
    "Карантин внешних сигналов, Claims и PG17 RAG",
    "Внешние письма (.eml), тикеты Jira и ответы других ИИ изолированы в карантине: агент получает только проверенные человеком утверждения.",
    [
        ("1", "Карантин и очистка на входе (ADR-0013)", "POST /api/ingest и импорт .eml (по In-Reply-To / References) сохраняют message_provenance (trust_level: untrusted), очищают невидимый Unicode и редуцируют секреты до записи в desk_blobs."),
        ("2", "Три действия в SelectionToolbar", "Выделите цитату в письме: «Проверить» сверяет с кодом и OpenSpec, «В план» создаёт Claim и черновик критерия (/api/claims + /draft), «Оспорить» фиксирует опровержение со ссылкой на код."),
        ("3", "Встроенный гибридный поиск PostgreSQL 17 (ADR-0026)", "tsvector (RU/EN) + pg_trgm + RRF + локальный Okapi BM25 fallback работают прямо в PG17 без внешних демонов. Доступны через macOS Spotlight, POST /api/search/universal и vrn agent search."),
        ("4", "Приватность и opt-in публикация в Jira", "Личные письма (private) не попадают в общий индекс. Комментарий в Jira при приёмке CP2 всегда opt-in: статус unknown при потере ответа защищает от дублей."),
    ],
    ("Три правила, три действия, ноль ручной разметки", "Если тезис противоречит файлу или тесту, в Потоке, треде и RealityGraph загорается терракотовый маркер ≠. История Claim и Evidence защищена триггерами PG17."),
    ["Карантин .eml / Jira", "SelectionToolbar", "Claim / ≠ / PG17 RAG"],
    kind=2,
)

# Page 18: Local Platform, C4 & Documentation Map
sheet(
    f"Платформа и материалы   /   {VERSION_LABEL}",
    "Локальный стек Go + PG17 и комплект материалов",
    "Весь контур работает автономно на машине разработчика из набора Go-бинарников со встроенным React 19 UI и PostgreSQL 17.",
    [
        ("1", "4 контейнера и 24 C4-компонента (24/24 ADR)", "mailbox (web/, macos), cli (vrn, agent, spec-catalog, security, eval), server (desk, coordinator, gitcheck, rag, research, jira) и postgres (model). Контракт API — Huma v2 OpenAPI 3.1 + Orval + SSE."),
        ("2", "Научный фундамент и 45 ADR (1994–2026)", "Решения ADR-0001..ADR-0045 опираются на досье docs/research/: Reflexion (Murphy), Requirements Traceability (Gotel), Cognitive Forcing / Oversight (Buçinca, Shankar), 2D IFC (CaMeL/FIDES) и in-toto."),
        ("3", "Временная целостность (ADR-0016)", "Событийный дрейф @sha, Path Aliases при переименовании каталогов, охлаждение конфликтов, ADR Compaction и Collision Radar worktree защищают граф от старения."),
        ("4", "Единый комплект документации v0.6.1", "Портал VitePress (make pages), карта C4 (docs/c4.html), 19 схем docs/diagrams/atlas.html, презентация (12 сл.), 6 схем work-context, этот гид (18 с.) и модель данных (14 с.)."),
    ],
    ("Сборка и проверка PDF-комплекта", "Из корня репозитория выполните make pdfs && make test-pdfs — проверка сверяет SSOT SHA atlas.html, все ссылки и границы каждого слова во всех 4 PDF."),
    ["4 конт. · 24 C4", "45 ADR · 16 INV-*", "make pdfs && test-pdfs"],
)

assert number == TOTAL_PAGES, (number, TOTAL_PAGES)
doc.save()
print(f"Built vernier-atlas.pdf: {number} pages ({HEAD_SHA})")

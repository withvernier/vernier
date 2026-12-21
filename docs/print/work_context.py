"""Build the Vernier 6-slide landscape architecture & workflow deck in Quiet Luxury style."""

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

out = root / "output" / "pdf" / "vernier-work-context.pdf"
out.parent.mkdir(parents=True, exist_ok=True)
os.environ.setdefault("SOURCE_DATE_EPOCH", "1797292800")

W, H = landscape(A4)
TOTAL = 6

doc = Canvas(str(out), pagesize=(W, H), invariant=True)
doc.setTitle("Vernier. Контекст, цикл A0–A4 и RealityGraph")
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


def rows(x, y, captions, limit, size=11.6, color=P.BODY, leading=15.5):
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
    # Warm Alabaster full-bleed canvas
    doc.setFillColor(HexColor(P.CANVAS))
    doc.rect(0, 0, W, H, fill=1, stroke=0)
    doc.bookmarkPage(str(n))
    doc.addOutlineEntry(title, str(n))
    doc.setFillColor(HexColor(P.OBSIDIAN))
    doc.roundRect(30, H - 18 - 9, 9, 9, 2, fill=1, stroke=0)
    text(44, 17, "Vernier", 12, P.INK, "bold")
    text(108, 18, f"v0.7.0 · {HEAD_SHA}", 10.0, P.MUTED, "normal")
    text(812, 17, topic, 10.5, P.MUTED, "bold", align="right")
    line(30, 39, 812, 39, P.RULE_STRONG, 1.1)
    text(30, 49, title, 24.5, P.INK, "bold")
    text(30, 82, lead, 13, P.MUTED, "serif")
    line(30, 555, 812, 555, P.RULE, 0.9)
    text(30, 565, sources, 9.8, P.MUTED, limit=710)
    text(812, 563, f"{n:02d} / {TOTAL:02d}", 11, accent, "bold", align="right")


def node(x, y, w, title, detail, bg=P.PAPER, fg=P.INK, border=P.RULE_STRONG, h=78):
    rect(x, y, w, h, bg, r=8, stroke_color=border, stroke_w=0.9)
    text(x + 11, y + 9, title, 13.0, fg, "bold", w - 20)
    rows(x + 11, y + 31, detail, w - 20, 10.8, P.BODY, 14.8)


def context():
    page(
        1,
        "C4   /   КОНТЕКСТ И КОНТЕЙНЕРЫ",
        "Кто принимает решения и где они хранятся",
        "Разработчик работает в Sliding Desk (web/). Агент обращается к Vernier через vrn agent и хуки.",
        "Основание   openspec/architecture.yaml   /   cmd/vrn   /   internal/desk   /   internal/eval   /   internal/security",
        accent=P.INK,
    )
    rect(210, 116, 404, 326, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=1.0)
    line(210, 116, 614, 116, P.OBSIDIAN, 2.0)
    for x, label, color in [
        (30, "УЧАСТНИКИ И HARNESS", P.MUTED),
        (225, "VERNIER   /   ЛОКАЛЬНЫЙ ПРОЕКТ", P.INK),
        (645, "ВНЕШНИЕ СИСТЕМЫ", P.MUTED),
    ]:
        text(x, 125, label, 10.2, color, "bold")
    node(30, 150, 148, "Разработчик", "Утверждает план A2,|принимает код и A4.", P.PAPER, P.INK, P.RULE_STRONG)
    node(30, 248, 148, "Агент (agy/codex)", "Готовит план, код,|тесты и eval.", P.PAPER, P.INK, P.RULE_STRONG)
    node(30, 346, 148, "PreToolUse / Hook", "gitleaks/v8, 2D IFC,|AST-guard, check-write.", P.L3_BG, P.L3, P.L3_BORDER)
    arrow(104, 327, 104, 344, P.L3)

    node(225, 150, 142, "Sliding Desk", "web/ · React 19, OKLCH|Поток и RealityGraph.", P.SUBTLE, P.INK, P.RULE_STRONG)
    node(225, 248, 142, "vrn / vrn agent", "Операторский CLI и|JSON-вход агента.", P.SUBTLE, P.INK, P.RULE_STRONG)
    node(225, 346, 142, "PostgreSQL 17", "Письма, Claims, зоны,|гибридный поиск RRF.", P.SUBTLE, P.INK, P.RULE_STRONG)

    rect(404, 150, 195, 274, P.OBSIDIAN, r=10)
    text(419, 162, "Vernier Desk", 18, P.PAPER, "bold")
    text(419, 184, "Huma v2 · OpenAPI 3.1 · SSE", 10.2, P.OBSIDIAN_MUTED, "normal", 165)
    line(419, 204, 583, 204, "#3A3732", 0.8)
    rows(419, 216, "Связывает Поток, треды|и карантин сигналов|с деревом задач.", 165, 11.8, P.PAPER, 16)
    line(419, 276, 583, 276, "#3A3732", 0.8)
    rows(419, 288, "Проверяет план, eval,|A3 и права записи.|Фиксирует решения.", 165, 11.8, P.PAPER, 16)
    line(419, 348, 583, 348, "#3A3732", 0.8)
    rows(419, 360, "Сверяет принятый SHA|через 3-way merge-tree|и git_proof.", 165, 11.8, P.PAPER, 16)

    node(645, 150, 167, "Git и Worktrees", "Коммиты, tree_sha|для eval, слияние.", P.PAPER, P.INK, P.RULE_STRONG)
    node(645, 248, 167, "PG17 RAG и BM25", "Встроенный поиск|в PostgreSQL 17.", P.PAPER, P.INK, P.RULE_STRONG)
    node(645, 346, 167, "Jira и .eml", "Карантин сигналов|и 1 комментарий.", P.PAPER, P.INK, P.RULE_STRONG)

    for y in (189, 287, 385):
        if y != 385:
            arrow(180, y, 223, y, P.MUTED, True)
        arrow(369, y, 402, y, P.INK, True)
        arrow(601, y, 643, y, P.MUTED, y != 385)

    rect(30, 456, 382, 84, P.DANGER_BG, r=8, stroke_color=P.DANGER_BORDER, stroke_w=0.8)
    text(43, 466, "Монотонный периметр   /   ADR-0006 и ADR-0011", 12, P.DANGER, "bold", 356)
    rows(
        43,
        487,
        "Внешний harness вызывает vrn hook на 5 точках цикла.|2D IFC taint (Integrity × Confidentiality) и gitleaks/v8|блокируют утечки и обход check-write до выполнения.",
        356,
        11.2,
        P.BODY,
        15,
    )
    rect(430, 456, 382, 84, P.SUBTLE, r=8, stroke_color=P.RULE_STRONG, stroke_w=0.7)
    text(443, 466, "Автономная работа без внешних сервисов", 12, P.INK, "bold", 356)
    rows(
        443,
        487,
        "Встроенный гибридный RAG в PostgreSQL 17 (tsvector +|pg_trgm + RRF + Okapi BM25) работает без внешних демонов.|Jira подключается отдельно и не блокирует приёмку.",
        356,
        11.2,
        P.BODY,
        15,
    )
    doc.showPage()


def lifecycle():
    page(
        2,
        "ЖИЗНЕННЫЙ ЦИКЛ   /   A0–A4 И EVAL",
        "От предложения до проверяемого слияния",
        "Каждое решение привязано к точной версии плана, части результата и коммиту SHA. Группа закрывается по детям.",
        "Основание   docs/agent.md   /   internal/eval   /   internal/desk/{decisions,critical,merge}.go",
        accent=P.INK,
    )
    text(30, 118, "ХОД РАБОТЫ", 10.5, P.MUTED, "bold")
    text(502, 118, "ПРИМЕР   /   KAFKA / XML-АДАПТЕР", 10.5, P.MUTED, "bold")
    line(484, 118, 484, 536, P.RULE, 0.9)

    steps = [
        ("A2", "Предложение или внешний сигнал", "Агент или .eml/Jira создают предложение в Потоке.|Разработчик создаёт задачу, группу или оставляет в карантине.", P.L1, P.L1_BG),
        ("A2", "CP1. План OpenSpec и C4", "Утверждаются критерии, пути, ADR и C4-границы.|Снимок замораживается по SHA-256 (CheckPinnedFiles).", P.L2, P.L2_BG),
        ("A0", "Работа в worktree + изолированный eval", "Агент пишет код под PreToolUse/AST-guard и запускает|read-only eval по tree_sha (dirty_after_eval == false).", P.C4, P.C4_BG),
        ("A2", "CP2. Приёмка по частям и Evidence", "Смешанные решения по частям R1/R2, Scenario Evidence|и инлайн-аннотации; критический риск требует отдельного A3.", P.L3, P.L3_BG),
        ("A4", "Бесконтактное слияние (fast-forward / 3-way)", "Разработчик подтверждает A4 в Desk (git merge-tree)|или сливает сам в Git; при конфликте — merge-sync.", P.L4, P.L4_BG),
        ("A0", "git_proof и обновление знаний", "observeGit фиксирует вхождение SHA в целевую ветку|и предлагает обновить базовые OpenSpec и ADR.", P.INK, P.SUBTLE),
    ]
    for i, (level, label, body, color, bg) in enumerate(steps):
        y = 140 + i * 67
        if i < 5:
            arrow(48, y + 25, 48, y + 65, P.RULE_STRONG)
        rect(30, y, 36, 24, bg, r=6, stroke_color=color, stroke_w=0.8)
        center(48, y + 5, level, 11, color, 34)
        text(78, y, label, 13.8, P.INK, "bold", 392)
        rows(78, y + 20, body, 392, 11.3, P.BODY, 15)

    rect(502, 142, 310, 34, P.OBSIDIAN, r=8)
    center(657, 150, "Задача «Kafka / XML-адаптер»", 13.5, P.PAPER, 296)
    line(657, 176, 657, 189, P.RULE_STRONG, 1.3)
    line(575, 189, 739, 189, P.RULE_STRONG, 1.3)
    for x, label, state, bg, fg in [
        (575, "R1. Сборка чанков", "Принят по v1 [OK]", P.L4_BG, P.L4),
        (739, "R2. XML-контракт", "Ждёт A3 · риск", P.L3_BG, P.L3),
    ]:
        arrow(x, 189, x, 202, fg)
        rect(x - 73, 204, 146, 50, bg, r=8, stroke_color=fg, stroke_w=0.8)
        center(x, 210, label, 13.0, fg, 138)
        center(x, 230, state, 11.4, fg, 138, "normal")

    rows(502, 266, "Один план, два критерия. В v2 меняется XML-схема.|Независимый сборщик чанков (common) принят по v1.", 310, 11.5)
    rect(502, 308, 310, 68, P.L1_BG, r=8, stroke_color=P.L1, stroke_w=0.7)
    text(514, 317, "A1. Уточнение", 12.5, P.L1, "bold", 286)
    rows(514, 336, "«Обрабатывать дубль чанка идемпотентно?» Выбор|варианта закрывает вопрос и не открывает запись.", 286, 11.2, P.BODY, 15)

    rect(502, 388, 310, 90, P.DANGER_BG, r=8, stroke_color=P.DANGER, stroke_w=0.7)
    text(514, 397, "A3. Критическое изменение", 12.5, P.DANGER, "bold", 286)
    rows(514, 415, "Новый корень ORDER_RESPONSE меняет публичный API.|После CP1 v2 только R2 ждёт A3-одобрения.|Ответ в треде не снимает ограничение A3.", 286, 11.0, P.BODY, 14.5)

    rect(502, 488, 310, 48, P.SUBTLE, r=8, stroke_color=P.RULE_STRONG, stroke_w=0.7)
    rows(514, 497, "Публикация в Jira при CP2 всегда opt-in:|разработчик отдельно подтверждает ключ и текст.", 286, 11.2, P.MUTED, 15)
    doc.showPage()


def recovery():
    page(
        3,
        "ОТВЕТЫ   /   ВОССТАНОВЛЕНИЕ СЕССИИ",
        "Как агент находит ответ после перезапуска",
        "Состояние и решения хранятся в PostgreSQL 17. Закрытая сессия агента восстанавливается детерминированно по курсору.",
        "Основание   cmd/vrn   /   internal/agentcli/{inbox,watch,context}.go   /   openspec/specs/agent-inbox/spec.md",
        accent=P.INK,
    )
    rect(30, 116, 782, 92, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(44, 125, "Как уточнить детали через vrn agent", 12.5, P.INK, "bold")
    for x, w, cmd, lines in [
        (44, 212, "brief  /  next VRN-102", "Найти активную задачу, шаг|и совместимые части (schedule)."),
        (280, 250, "wait -letter 17  /  -request 9", "Ждать по номеру письма или запроса.|Таймаут не даёт разрешения писать."),
        (558, 240, "show VRN-102  /  thread 17", "Сверить версию, часть и ответ.|Перед записью обновить -rev."),
    ]:
        text(x, 150, cmd, 11.8, P.INK, "bold", w)
        rows(x, 169, lines, w, 11.3, P.BODY, 15)
    for x in (266, 542):
        line(x, 148, x, 198, P.RULE, 0.9)

    text(30, 224, "НЕЗАВИСИМЫЙ КУРСОР ПОТРЕБИТЕЛЯ (CONSUMER)", 10.5, P.MUTED, "bold")
    lanes = [
        (104, "Среда запуска", P.MUTED),
        (308, "Агент", P.BODY),
        (528, "vrn agent", P.C4),
        (740, "Desk и SSE", P.OBSIDIAN),
    ]
    for x, label, col in lanes:
        rect(x - 70, 248, 140, 27, col, r=6)
        center(x, 254, label, 12, P.PAPER, 132)
        line(x, 275, x, 458, P.RULE_STRONG, 1.0)

    def send(a, b, y, caption, color=P.BODY):
        x, u = lanes[a][0], lanes[b][0]
        center((x + u) / 2, y - 16, caption, 11.2, color, abs(x - u) - 8)
        arrow(x, y, u, y, color)

    send(0, 1, 304, "Запуск или перезапуск", P.MUTED)
    send(1, 2, 329, "inbox или watch (SSE)", P.BODY)
    send(2, 3, 354, "GET /api/events или /inbox", P.C4)
    send(3, 2, 379, "Ответ по ORDER_RESPONSE, R2", P.C4)
    send(2, 1, 404, "Пакет JSON с полем cursor", P.BODY)
    center(418, 413, "Агент применил решение", 11, P.MUTED, 196, "normal")
    send(1, 2, 449, "ack -cursor TOKEN", P.INK)

    rect(34, 336, 250, 88, P.SUBTLE, r=8, stroke_color=P.RULE_STRONG, stroke_w=0.7)
    rows(44, 346, "inbox выдаёт мгновенный снимок.|watch подписывается на SSE /api/events|и завершается после одного пакета.|Внешняя среда может повторить вызов.", 230, 11.1, P.BODY, 15.5)

    rect(546, 392, 266, 66, P.L3_BG, r=8, stroke_color=P.L3_BORDER, stroke_w=0.8)
    rows(556, 401, "У каждого consumer своя позиция.|Команда ack двигает только курсор чтения.|Решение по задаче остаётся за человеком.", 246, 11.1, P.BODY, 15.2)

    rect(30, 474, 382, 66, P.DANGER_BG, r=8, stroke_color=P.DANGER_BORDER, stroke_w=0.8)
    text(43, 483, "Сбой до подтверждения ack", 12, P.DANGER, "bold")
    rows(43, 502, "При повторном запуске тот же consumer снова увидит|неподтверждённые события — ничего не теряется.", 356, 11.2, P.BODY, 15)

    rect(430, 474, 382, 66, P.PAPER, r=8, stroke_color=P.RULE_STRONG, stroke_w=0.8)
    text(443, 483, "Новый ответ во время обработки", 12, P.INK, "bold")
    rows(443, 502, "ack фиксирует только обработанный пакет.|Более позднее решение придёт следующим пакетом.", 356, 11.2, P.BODY, 15)
    doc.showPage()


def session():
    page(
        4,
        f"РАБОЧАЯ ВЕРСИЯ   /   {HEAD_SHA}",
        "Что читать и проверять перед действием",
        "Два контура чтения (context + inbox), 5-событийные хуки безопасности и изолированная проверка eval по tree_sha.",
        f"Основание   cmd/vrn   /   internal/hook   /   internal/eval   /   main · {HEAD_SHA}",
        accent=P.INK,
    )
    for y, title, entries in [
        (
            120,
            "ОДНА ЗАДАЧА   /   КОНТЕКСТ И ОЦЕНКА",
            [
                ("vrn agent context VRN-N", "План, ограничения, C4/ADR,|текущий шаг и расхождение Git."),
                ("vrn agent eval --tree SHA", "Read-only detached worktree:|прогон проверок + evidence_sha256."),
                ("vrn agent context --since T", "Дельта требований, входов|и файлы в git.changed_files."),
            ],
        ),
        (
            258,
            "ВЕСЬ ПРОЕКТ   /   ДОСТАВКА И ОПЕРАТОР",
            [
                ("vrn agent inbox -consumer X", "Изменения с последнего ack|и токен курсора пакета."),
                ("vrn setup  /  vrn doctor", "Установка хуков и навыков,|проверка Git, PG17 и worktree."),
                ("vrn agent ack -cursor T", "Подтвердить доставку только|после обработки всех событий."),
            ],
        ),
    ]:
        text(30, y, title, 10.5, P.MUTED, "bold")
        for i, (head, detail) in enumerate(entries):
            x = 30 + 271 * i
            if i:
                arrow(x - 28, y + 60, x - 3, y + 60, P.MUTED)
            node(x, y + 22, 240, head, detail, P.PAPER, P.INK, P.RULE_STRONG, h=76)

    line(30, 384, 812, 384, P.RULE, 0.9)
    text(30, 400, "Точки ожидания и 5-событийные хуки безопасности (ADR-0006, ADR-0011)", 13.8, P.INK, "bold")
    cards = [
        ("wait --reply-to 17", "Прямая реплика под письмом 17.|Ответ в соседней ветке игнорируется.", P.INK, P.PAPER, P.RULE_STRONG),
        ("PreToolUse + 2D IFC", "Shell-токенизатор, check-write,|gitleaks/v8 и контроль taint-меток.", P.L3, P.L3_BG, P.L3_BORDER),
        ("Stop-gate + AST-guard", "gotreesitter блокирует t.Skip и|ослабление ассертов без A3 waiver.", P.DANGER, P.DANGER_BG, P.DANGER_BORDER),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(cards):
        x = 30 + i * 271
        node(x, 428, 240, head, detail, bg, col, bdr, h=72)

    rect(30, 514, 782, 30, P.SUBTLE, r=6, stroke_color=P.RULE_STRONG, stroke_w=0.7)
    text(44, 523, "Таймаут wait не даёт разрешения писать. Операторский CLI (vrn) и агентский (vrn agent) строго разделены.", 11.2, P.DANGER, "bold", 756)
    doc.showPage()


def sliding_desk_and_claims():
    page(
        5,
        "SLIDING DESK И КАРАНТИН   /   ADR-0012 · ADR-0013",
        "Поток реальности, внешние сигналы и Claims",
        "Интерфейс web/ без боковой панели раскладывает контекст слева направо и отделяет сырой внешний шум от фактов.",
        "Основание   web/src/features/desk/   /   docs/adr/ADR-0012..0013   /   docs/guide/external-signals.md",
        accent=P.INK,
    )
    text(30, 118, "ТРИ ЧЕСТНЫХ КОНТУРА ЛИСТА «ПОТОК»", 10.5, P.MUTED, "bold")
    contours = [
        ("1. Ждут решения (A1–A4)", "Только реальные запросы, где|нужен ответ человека: уточнения,|планы, части ревью и A4 merge.", P.INK, P.PAPER, P.RULE_STRONG),
        ("2. Внешние сигналы (Карантин)", "Сообщения .eml, Jira, чаты и|ответы внешних ИИ с provenance.|Не попадают агенту без вашего шага.", P.L3, P.L3_BG, P.L3_BORDER),
        ("3. Недавно в main (git_proof)", "Изменения, чьи коммиты уже|подтверждены в целевой ветке.|Архивный шум скрыт из очереди.", P.INK, P.PAPER, P.RULE_STRONG),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(contours):
        x = 30 + i * 271
        node(x, 140, 240, head, detail, bg, col, bdr, h=88)

    line(30, 246, 812, 246, P.RULE, 0.9)
    text(30, 260, "ТРИ ДЕЙСТВИЯ НАД ВЫДЕЛЕННОЙ ЦИТАТОЙ (SELECTIONTOOLBAR)", 10.5, P.MUTED, "bold")
    actions = [
        ("Проверить (Verify)", "Сверяет утверждение с кодом,|OpenSpec и ADR. При расхождении|ставит терракотовый маркер ≠.", P.C4, P.PAPER, P.RULE_STRONG),
        ("В план (To Plan)", "POST /api/claims + /draft:|превращает проверенный тезис|в структурированное требование.", P.L2, P.PAPER, P.RULE_STRONG),
        ("Оспорить (Dispute)", "POST /api/claims/{id}/evidence:|фиксирует опровержение с ссылкой|на реальный файл или тест.", P.DANGER, P.DANGER_BG, P.DANGER_BORDER),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(actions):
        x = 30 + i * 271
        if i:
            arrow(x - 28, 326, x - 3, 326, P.MUTED)
        node(x, 282, 240, head, detail, bg, col, bdr, h=88)

    rect(30, 392, 382, 146, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(44, 404, "Эргономика скользящего стола (Sliding Panes)", 12.8, P.INK, "bold", 354)
    rows(
        44,
        427,
        "• Новые листы открываются сразу справа от источника клика.|• Нумерованные корешки (1..N) с drag-and-reorder и hover-peek.|• Шёлковые SVG-кривые DeskFlowLines связывают активный путь.|• Закрепление Якоря sheets[0] + кнопка возврата ⋯ +N.|• Полная поддержка русской и английской раскладки (e.code).",
        354,
        11.2,
        P.BODY,
        18.5,
    )

    rect(430, 392, 382, 146, P.DANGER_BG, r=10, stroke_color=P.DANGER, stroke_w=0.8)
    text(444, 404, "Правило ≠ (Единственный тревожный акцент)", 12.8, P.DANGER, "bold", 354)
    rows(
        444,
        427,
        "• Вся палитра Quiet Luxury спокойна: тёплый алебастр и тонкие|  границы снимают визуальную усталость на длинном ревью.|• Яркий терракотовый маркер ≠ зарезервирован строго для|  конфликтов с реальностью: опровергнутых Claims, расхождений|  Reflexion C4 и блокировок критического риска A3.",
        354,
        11.2,
        P.BODY,
        18.5,
    )
    doc.showPage()


def reality_graph_and_dual_lens():
    page(
        6,
        "REALITYGRAPH И DUAL-LENS   /   ADR-0014 · ADR-0015 · ADR-0016",
        "Единый двунаправленный граф реальности",
        "С какой бы стороны ни вошёл человек (C4, ADR, OpenSpec, Задача, Дифф) — движение вправо раскрывает всю картину.",
        "Основание   web/src/lib/reality-graph.ts   /   c4-node-sheet.tsx   /   graph-overlay.tsx   /   ADR-0014..0016",
        accent=P.INK,
    )
    text(30, 118, "5 СЛОЁВ КОНТЕКСТА И 4 ЭПИСТЕМИЧЕСКИХ УРОВНЯ", 10.5, P.MUTED, "bold")
    layers = [
        ("Boundary (C4)", "Компоненты C4,|контракты и код", P.C4, P.C4_BG, P.C4_BORDER),
        ("Intent", "45 ADR и|8 OpenSpec", P.L2, P.L2_BG, P.L2_BORDER),
        ("Work", "Задачи VRN-N|и планы CP1", P.L1, P.L1_BG, P.L1_BORDER),
        ("Proof", "Диффы, eval,|git_proof", P.L4, P.L4_BG, P.L4_BORDER),
        ("Signal", "Карантин .eml|и Claims", P.L3, P.L3_BG, P.L3_BORDER),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(layers):
        x = 30 + i * 160
        if i:
            arrow(x - 16, 174, x - 2, 174, P.MUTED)
        node(x, 140, 142, head, detail, bg, col, bdr, h=68)

    tiers = [
        ("≠ Conflict (1.0)", "Опровержение Claim|или AST-расхождение", P.DANGER, P.DANGER_BG, P.DANGER_BORDER),
        ("+ Verified (0.9)", "Reflexion AST, git_proof,|Scenario Evidence", P.L4, P.L4_BG, P.L4_BORDER),
        ("• Declared (0.65)", "architecture.yaml,|ADR/proposal frontmatter", P.L2, P.L2_BG, P.L2_BORDER),
        ("? Inferred (0.25)", "Упоминание в тексте|без 2-hop пробоя", P.MUTED, P.SUBTLE, P.RULE_STRONG),
    ]
    for i, (head, detail, col, bg, bdr) in enumerate(tiers):
        x = 30 + i * 200
        node(x, 224, 182, head, detail, bg, col, bdr, h=64)

    line(30, 304, 812, 304, P.RULE, 0.9)
    rect(30, 318, 250, 220, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(44, 330, "Рельс «Связи» (cap = 7)", 13, P.INK, "bold", 222)
    rows(
        44,
        353,
        "• Привязан к активному листу|  (selectForwardHorizon).|• Автолинза (defaultLensForNode),|  Kind Lens и Working Set.|• 2-hop мосты через trusted C4|  (Дифф → C4 → ADR).|• Graph Firewall: 0% мостов|  через untrusted / inferred.|• Анти-хаб демпфирование и|  свёрнутый Архив (N задач).|• Честное пустое состояние|  без фейковых подстановок.",
        222,
        11,
        P.BODY,
        15.2,
    )

    rect(296, 318, 250, 220, P.PAPER, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(310, 330, "Двухлинзовый Граф (G)", 13, P.INK, "bold", 222)
    rows(
        310,
        353,
        "• Клавиша Tab мгновенно|  переключает две линзы:|  1. «Горизонт стола» (1-hop ≡|     Связи + 2-hop фон ≤20).|  2. «Карта слоёв» (C4 → ADR|     → OpenSpec → Задачи).|• Lit Desk Spine подсвечивает|  открытый путь 1..N.|• Hover по ребру показывает|  двунаправленную связь.|• Shift+Click добавляет в тропу.",
        222,
        11,
        P.BODY,
        15.2,
    )

    rect(562, 318, 250, 220, P.SUBTLE, r=10, stroke_color=P.RULE_STRONG, stroke_w=0.9)
    text(576, 330, "Вход и время (ADR-0015/16)", 13, P.INK, "bold", 222)
    rows(
        576,
        353,
        "• Deep-links ?open=c4:desk,|  ?open=adr:ADR-0014,|  ?open=spec:work-review.|• Лист компонента C4NodeSheet|  и 3-эшелонная SVG-карта C4.|• Якорь sheets[0] закреплён|  и никогда не вытесняется.|• Temporal Reality (ADR-0016):|  событийный дрейф @sha,|  охлаждение конфликтов и|  Collision Radar worktree.",
        222,
        11,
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
    context()
    lifecycle()
    recovery()
    session()
    sliding_desk_and_claims()
    reality_graph_and_dual_lens()
    doc.save()
    preview()
    print(f"Built {out.name}: {TOTAL} landscape slides ({HEAD_SHA})")

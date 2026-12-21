"""Build the A4 data model guide for Vernier v0.6.1 in Quiet Precision style with ReportLab."""
from pathlib import Path
import os
import re
import sys
from reportlab.lib.colors import HexColor
from reportlab.lib.pagesizes import A4
from reportlab.pdfbase import pdfmetrics as fm
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfgen.canvas import Canvas

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import palette as P  # noqa: E402

root = Path(__file__).resolve().parents[2]
source = (root / "docs/data-model.md").read_text(encoding="utf-8")
links = re.findall(r"\]\((https://[^)]+)\)", source)
assert len(links) == 21, "Review the source links before printing"
P.register_reportlab_fonts(fm, TTFont)
HEAD_SHA, _, HEAD_HUMAN = P.git_head_meta(root)
VERSION_LABEL = "v0.6.1"

width, height = A4
m, w = 46, width - 92
ink, body, soft = P.INK, P.BODY, P.MUTED
teal, mint, cloud, hair = P.INK, P.SUBTLE, P.CANVAS, P.RULE
link_hue = P.LINK
rust, sand = P.DANGER, P.DANGER_BG
os.environ.setdefault("SOURCE_DATE_EPOCH", "1797292800")
pdf = Canvas(str(root / "output/pdf/vernier-data-model.pdf"), pagesize=A4, invariant=True)
pdf.setTitle("Vernier v0.6.1. Модель данных PostgreSQL 17 и RealityGraph")
pdf.setAuthor("Vernier")
pdf.setCreator("Vernier")
pdf.setSubject("PostgreSQL 17, волны, review_artifacts, agent_friction_report, Claims, Hedwig и RealityGraph")
pdf.showOutline()
last = 14
page = 0


def line(x1, y1, x2, y2, hue=hair, thick=1):
    pdf.setStrokeColor(HexColor(hue))
    pdf.setLineWidth(thick)
    pdf.line(x1, height - y1, x2, height - y2)


def box(x, y, b, h, color=mint, r=8):
    pdf.setFillColor(HexColor(color))
    pdf.setStrokeColor(HexColor(hair))
    pdf.setLineWidth(0.6)
    pdf.roundRect(x, height - y - h, b, h, r, stroke=1, fill=1)


def text(x, y, s, size=14, font="R", hue=ink, align="left"):
    pdf.setFont(font, size)
    pdf.setFillColor(HexColor(hue))
    measure = fm.stringWidth(s, font, size)
    if align == "center":
        x -= measure / 2
    if align == "right":
        x -= measure
    assert x + measure <= width - m + 1 and x >= m - 1, (page, x, s)
    pdf.drawString(x, height - y - size * 0.83, s)
    return measure


def wrap(s, b=w, size=13.5, face="R"):
    rows = []
    for line_text in s.splitlines():
        current = ""
        for word in line_text.split():
            test = (current + " " + word).strip()
            if fm.stringWidth(test, face, size) > b:
                rows.append(current)
                current = word
            else:
                current = test
        rows.append(current)
    return rows


def paragraph(y, s, x=m, b=w, size=13.5, leading=19.2, face="R", hue=body):
    for row in wrap(s, b, size, face):
        text(x, y, row, size, face, hue)
        y += leading
    return y


def page_start(section, title, lead):
    global page
    page += 1
    pdf.setFillColor(HexColor(P.CANVAS))
    pdf.rect(0, 0, width, height, stroke=0, fill=1)
    pdf.setFillColor(HexColor(P.PAPER))
    pdf.setStrokeColor(HexColor(P.RULE))
    pdf.setLineWidth(0.75)
    pdf.roundRect(22, 18, width - 44, height - 36, 12, stroke=1, fill=1)
    pdf.bookmarkPage(f"p{page}")
    pdf.addOutlineEntry(title, f"p{page}", 0)
    pdf.setFillColor(HexColor(P.OBSIDIAN))
    pdf.roundRect(m, height - 34 - 9, 9, 9, 2, stroke=0, fill=1)
    text(m + 14, 33, "Vernier", 11.5, "B", ink)
    text(m + 72, 34, f"{VERSION_LABEL} · {HEAD_SHA}", 9.5, "R", soft)
    text(m + w, 34, section.upper(), 10, "B", soft, "right")
    line(m, 54, m + w, 54, P.RULE_STRONG, 1.0)
    y = paragraph(72, title, size=24.5, leading=29.5, face="B", hue=ink)
    return paragraph(y + 9, lead, size=14.0, leading=19.5) + 15


def end(y):
    print(page, "end", round(y))
    assert y <= 773, (page, y)
    line(m, 784, m + w, 784)
    footer = f"{HEAD_HUMAN} · {HEAD_SHA}" if page == 1 else "К началу"
    label = text(m, 797, footer, 11, "B" if page > 1 else "R", link_hue if page > 1 else soft)
    if page > 1:
        pdf.linkRect("", "p1", (m, height - 815, m + label, height - 793), relative=0, thickness=0)
    text(m + w, 797, f"{page}  /  {last}", 11, "B", soft, "right")
    pdf.showPage()


def h(y, title):
    text(m, y, title, 16, "B", ink)
    return y + 25


def note(y, title, detail, caution=False):
    band, key = (sand, rust) if caution else (mint, teal)
    num = len(wrap(detail, w - 34, 13.0))
    box(m, y, w, num * 18.2 + 48, band)
    text(m + 16, y + 12, title, 13.5, "B", key)
    return paragraph(y + 34, detail, x=m + 16, b=w - 34, size=13.0, leading=18.2) + 14


def item(y, tag, title, detail, shade=teal):
    box(m, y, 40, 26, mint if shade == teal else sand, 5)
    text(m + 20, y + 7, tag, 12, "B", shade, "center")
    text(m + 52, y + 3, title, 14, "B", ink)
    return paragraph(y + 25, detail, m + 52, w - 52, 13.0, 18.2) + 15


def pair(y, key, value, margin=162, size=13.0):
    line(m, y, m + w, y)
    a = paragraph(y + 9, key, b=margin - 8, size=size, leading=17.5, face="B", hue=teal)
    b = paragraph(y + 9, value, m + margin, w - margin, size, 17.5)
    return max(a, b) + 9


def arrow(x, y, length):
    line(x, y, x + length, y, teal, 1.5)
    line(x + length - 5, y - 4, x + length, y, teal, 1.5)
    line(x + length - 5, y + 4, x + length, y, teal, 1.5)


def chain(y, nodes):
    gap = 28
    b = (w - (len(nodes) - 1) * gap) / len(nodes)
    for i, (name, detail) in enumerate(nodes):
        x = m + i * (b + gap)
        if i:
            arrow(x - gap + 4, y + 32, gap - 8)
        box(x, y, b, 64, mint if i == len(nodes) - 1 else cloud)
        text(x + b / 2, y + 13, name, 13.0, "B", teal, "center")
        text(x + b / 2, y + 35, detail, 12.2, "R", body, "center")
    return y + 64


def toc(y, num, name):
    line(m, y, m + w, y)
    text(m, y + 8, name, 12.8, "B", teal)
    text(m + w, y + 8, str(num), 12.8, "B", teal, "right")
    pdf.linkRect("", f"p{num}", (m, height - y - 28, m + w, height - y), relative=0, thickness=0)
    return y + 28


# Page 1: Cover & Contents
y = page_start(
    f"Модель данных   /   {VERSION_LABEL}",
    "PostgreSQL 17, миграции и RealityGraph",
    "Все решения, планы, запуски волн, артефакты A0-оракула, трения, Claims и аудит Hedwig хранятся локально в PostgreSQL 17.",
)
y = h(y, "Быстрый запуск локальной среды и проверка схемы")
box(m, y, w, 58, cloud)
text(m + 14, y + 12, "./bin/vrn desk   # Sliding Desk (http://127.0.0.1:8791/)", 12.8, "B", teal)
text(m + 14, y + 34, "go test ./internal/desk/...   # временная БД PG17 + миграции", 12.5, "R", body)
y += 74
y = paragraph(
    y,
    "Схема собирается из базового ядра internal/desk/sql/schema/ (schema.sql, tables.sql, extensions.sql) и 40 последовательных миграций (001..015 + extra/016..040), компилируемых через sqlc.",
    size=13.2,
    leading=18.5,
)
y = h(y + 14, "Содержание (14 страниц)")
for number, title in [
    (2, "Версионная изоляция частей R1/R2 и дерево задач (ADR-0002)"),
    (3, "История решений, оптимистичные ревизии rev и validate_answer"),
    (4, "Базовое ядро schema.sql — 16 таблиц PostgreSQL 17"),
    (5, "Восемь представлений SQL и базовые таблицы Desk"),
    (6, "Волны исполнения: work_run, convention_block, handoff и телеметрия"),
    (7, "A0-as-Oracle: review_artifacts, test_guard_outcome и l4_mutation_failed"),
    (8, "Трения агентов, spec_test_conflict и 16 инвариантов OpenSpec INV-*"),
    (9, "Карантин внешних сигналов, Claims, поиск PG17 и opt-in Jira"),
    (10, "Координатор, Hedwig и autonomy_audit_log (ADR-0029, ADR-0043)"),
    (11, "Слияние и Git: harness_merge_log, git_proof, git_oob_commit и BLRD"),
    (12, "Проекция RealityGraph, Working-Set и воспроизведение проверок"),
    (13, "Научные источники: статьи 1994–2026 (кликабельные ссылки)"),
    (14, "Инженерные стандарты и спецификации (кликабельные ссылки)"),
]:
    y = toc(y, number, title)
end(y)

# Page 2: Version isolation of parts & task tree
y = page_start(
    "Ядро решений   /   ADR-0002",
    "Версионная изоляция частей в параллельной волне",
    "Задача может состоять из независимых частей R1 и R2 или вложенных групп. Изменение критерия R2 в плане v2 сохраняет приёмку независимой части R1.",
)
y = chain(y, [("План v1", "R1 + R2"), ("R1 принят", "SHA + Evidence"), ("План v2 (R2)", "R1 сохранён")])
y = h(y + 22, "Как связаны таблицы планирования")
for key, value in [
    ("task / item", "Постоянный UUID задачи, ключ VRN-N, родительская группа, ревизии task_rev и updated_rev (миграция 016)."),
    ("plan / plan_part", "Иммутабельные редакции плана v1..vN и состав частей R1/R2. Непустая группа закрывается по завершении всех дочерних задач."),
    ("criterion / part_criterion", "Конкретные версии критериев и их привязка к частям; смена текста или источника (source_version) меняет основание части."),
    ("task_part_revisions", "Явный учёт ревизий каждой части (миграция 036) для точного сравнения оснований при пересмотре плана."),
]:
    y = pair(y, key, value, 152)
y = h(y + 14, "Результат при смене R2 в плане v2")
for ref, rule, state, a, b in [
    ("R1", "Ядро расчёта (входы не менялись)", "Приёмка сохранена", teal, mint),
    ("R2", "UI-проекция (обновлён критерий)", "Нужен eval + новая приёмка", rust, sand),
]:
    box(m, y, w, 46, b)
    text(m + 14, y + 15, ref, 13.5, "B", a)
    text(m + 54, y + 15, rule, 13.2, "R")
    text(m + w - 14, y + 15, state, 13.0, "B", a, "right")
    y += 54
end(y)

# Page 3: Decisions & optimistic concurrency
y = page_start(
    "Ядро решений   /   Ревизии и триггеры",
    "История решений и защита от устаревших ответов",
    "Каждая подача плана или части создаёт отдельный review_request. Ответ из устаревшей вкладки или по старому плану отклоняется базой данных.",
)
y = chain(y, [("Запрос #12", "R2, подача 1"), ("Возврат", "Замечание в DiffSheet"), ("Запрос #13", "R2, подача 2")])
y = h(y + 22, "Механизмы целостности решений")
for key, value in [
    ("review_request", "Хранит задачу, номер плана, опциональную часть part и адресата. Пустое part означает CP1 (план), заполненное — CP2 (результат)."),
    ("decision", "Максимум один ответ на запрос. Предыдущие решения и причины возврата навсегда остаются в истории задачи."),
    ("validate_answer()", "Триггер PostgreSQL (обновлён в миграции 027) блокирует строку task FOR UPDATE и проверяет актуальность запроса в представлении inbox."),
    ("desk_meta.rev", "Монотонный счётчик ревизии базы; команды записи CLI и HTTP API проверяют совпадение -rev перед мутацией."),
]:
    y = pair(y, key, value, 145)
y = note(
    y + 18,
    "Непереносимость решений и контроль версий",
    "Решение по запросу #12 нельзя перенести на запрос #13 даже при совпадении текста. При изменении плана или коммита предыдущий запрос автоматически уходит из inbox.",
    caution=True,
)
end(y)

# Page 4: Core schema.sql (16 tables)
y = page_start(
    "PostgreSQL 17   /   schema.sql",
    "Базовое ядро schema.sql (16 таблиц)",
    "Начните с task: к ней ведут письма, планы, запросы ревью, запуски проверок и git_proof. Ниже 16 базовых таблиц сгруппированы по смыслу.",
)
for key, names, desc in [
    (
        "1. Что обещано в задаче?",
        "task, plan, plan_part, criterion, part_criterion",
        "UUID задачи, редакции плана, разбиение на части R1/R2 и привязка точных версий критериев к каждой части.",
    ),
    (
        "2. Откуда взялось требование?",
        "source_version, architecture_link",
        "Фиксируют источник, редакцию и контрольную сумму документа (OpenSpec, ADR), а также связи архитектурных узлов C4.",
    ),
    (
        "3. Кто принял план или часть?",
        "review_request, decision",
        "Очередь запросов к рецензенту и зафиксированные решения (одобрение, возврат) с привязкой к конкретной ревизии.",
    ),
    (
        "4. Что проверено и куда попал код?",
        "check_attempt, check_outcome, git_proof",
        "Попытки и исходы проверок (максимум один исход на попытку) плюс подтверждение вхождения принятого SHA в целевую ветку Git.",
    ),
    (
        "5. Кто видит переписку?",
        "message, message_task, message_reader, task_reader",
        "Разделяют сообщение и его связь с задачей; два списка читателей позволяют фильтровать видимость через security_barrier view.",
    ),
]:
    line(m, y, m + w, y)
    text(m, y + 10, key, 14.5, "B", ink)
    text(m, y + 31, names, 13.0, "B", teal)
    y = paragraph(y + 52, desc, size=13.0, leading=18.0) + 12
end(y)

# Page 5: 8 SQL Views & Desk Base Tables
y = page_start(
    "PostgreSQL 17   /   Представления и tables.sql",
    "Восемь представлений SQL и таблицы Desk",
    "Представления в schema.sql детерминированно вычисляют действующий план, очередь inbox, прогресс частей и видимость связей.",
)
for left, right in [
    ("current_plan", "Последняя редакция плана, предъявленная человеку (может ждать CP1)."),
    ("approved_plan", "Последний утверждённый план — база для проверки принятых частей."),
    ("part_basis", "Версии критериев, целевые ветки и обязательные проверки каждой части."),
    ("current_part", "Последняя подача части и применимость решения при смене оснований."),
    ("inbox", "Открытые запросы по текущему плану; устаревшие ответы отклоняются."),
    ("visible_links", "security_barrier view: связи писем и задач с проверкой прав доступа."),
    ("part_progress", "Каких проверок и подтверждений git_proof ещё не хватает по части."),
    ("work_progress", "Общий итог задачи по цепочке план → приёмка → проверки → Git."),
]:
    y = pair(y, left, right, 138, 12.6)
y = note(
    y + 14,
    "Операционные таблицы Desk (tables.sql и extensions.sql)",
    "desk_meta (версия схемы и rev), item, letter, note, submission, reply, desk_project (ветки и репозитории), desk_openspec, desk_spec, desk_pdf, question, critical_request и critical_decision.",
)
end(y)

# Page 6: Waves & Runs
y = page_start(
    "Параллельные волны   /   ADR-0035 · ADR-0039",
    "Запуски work_run, конвенции волн и телеметрия",
    "Каждая часть волны получает запись work_run с путями, неизменяемым Shared Convention Block и телеметрией.",
)
for key, value in [
    ("work_run + convention_block", "Активный запуск, ветка, worktree, режим волны (009) и неизменяемый Shared Convention Block (040) для стабильного KV-префикса."),
    ("run_handoff", "Атомарная передача прав записи между агентами (offer / accept / decline / cancel) с отзывом прав прежней сессии."),
    ("plan_input / input_check", "Объявленные входы (-input VRN-M:R1), обязательные проверки пары версий (input_check_outcome) и pair_result_range (038)."),
    ("context_zones", "Изоляция зон контекста и каталогов между параллельными задачами и репозиториями (миграция 004)."),
    ("run_telemetry / harness_event", "Метрики длительности, skill_sha, события хуков и оптимизации (004, 021) — источник правды для corroboration трений."),
    ("desk_commands / desk_blobs", "Лог выполненных команд с tree_sha (002) и content-addressed хранилище артефактов по SHA-256 (003)."),
]:
    y = pair(y, key, value, 168, 12.4)
y = note(
    y + 10,
    "Стабильный KV-префикс и BlobOutlineCache",
    "Shared Convention Block и CanonicalSectionOrder (ADR-0039) удерживают одинаковый stable_prefix_sha для всех 3–6 агентов волны; BlobOutlineCache (ADR-0040) кэширует AST по GitBlobOID.",
)
end(y)

# Page 7: A0-as-Oracle, Review Artifacts & Mutation Gate
y = page_start(
    "A0-as-Oracle   /   ADR-0033 · ADR-0036",
    "Артефакты ревью, античит и мутационный гейт",
    "Доказательства качества хранятся отдельно от пересказа агента, привязаны к tree_sha и content-addressed блобам.",
)
y = chain(y, [("Evaluator", "tree_sha + -mutate"), ("review_artifacts", "blob_sha256"), ("DiffSheet", "Мутанты + Drift")])
y = h(y + 18, "Таблицы верификации и диагностики")
for key, value in [
    ("review_artifacts", "Скриншоты, command_log, http_trace и terminal_capture (миграция 028) с полями tree_sha, provenance (harness_captured / agent_uploaded) и ссылкой на desk_blobs(sha256)."),
    ("l4_mutation_failed", "Диагностический код пакета internal/desk/mergediag (ADR-0036): при зелёных тестах и выживших мутантах пишет структурированный артефакт и подсвечивает строки в DiffSheet."),
    ("test_guard_outcome", "Фиксирует результат gotreesitter AST-guard и анализа prod_diff по каждой подаче (блокировка t.Skip и ослабления ассертов без A3 waiver)."),
    ("run_check_outcome", "Сохраняет итоги обязательных проверок и замороженных holdout/canary прогонов (ADR-0044) по каждому запуску."),
    ("review_scenario_evidence", "Привязывает конкретные сценарии OpenSpec (330 сценариев) к подтверждающим тестам и доказательствам."),
    ("review_diff_comment / risk", "Инлайн-комментарии на строках диффа (миграция 017) и классификация риска результата desk_result_risk (миграция 007)."),
]:
    y = pair(y, key, value, 162, 12.4)
end(y)

# Page 8: Agent Friction, spec_test_conflict & OpenSpec Invariants
y = page_start(
    "Трения и инварианты   /   ADR-0023 · ADR-0033 · ADR-0044",
    "agent_friction_report и 16 инвариантов INV-*",
    "Vernier хранит операционные трения в PostgreSQL с проверкой по журналу harness, а 16 архитектурных инвариантов — как проверяемый SSOT в OpenSpec.",
)
y = h(y, "Таблица agent_friction_report (миграции 023 и 039)")
for key, value in [
    ("category", "skill_unclear, cli_ergonomics, hook_false_positive, path_conflict, missing_context, slow_tests, env_tooling, spec_ambiguity и blameless-клапан spec_test_conflict."),
    ("corroboration_status", "Автоматическая сверка отчёта агента с журналом harness_event: corroborated, uncorroborated или contradicted (защита от Goodhart-гейминга)."),
    ("status / resolved_card_id", "Жизненный цикл трения (open → triaged → resolved / wontfix) и связь с карточкой улучшения, созданной из TodayShiftFriction в 1 клик."),
]:
    y = pair(y, key, value, 155, 12.6)
y = h(y + 16, "Каталог инвариантов OpenSpec (ADR-0044 · файловый SSOT)")
y = item(
    y,
    "INV",
    "16 проверяемых инвариантов INV-001..INV-016",
    "Описаны в 8 спецификациях openspec/specs/*/spec.md (173 требования, 330 сценариев, 119 трасс код → тест). Bundle.Validate проверяет уникальность и ссылки - Test: / - Property:.",
)
y = item(
    y - 2,
    "HLD",
    "Замороженные holdout/canary и ProtectedPaths",
    "internal/desk/mergepolicy/holdout.go безусловно добавляет holdout-проверки к прогону и fail-closed блокирует несанкционированные изменения защищённых путей.",
    shade=rust,
)
y = note(
    y - 2,
    "Живая проекция в Sliding Desk",
    "KnowledgeOverlay и C4NodeSheet читают каталог OpenSpec напрямую и показывают карточки INV-001..INV-016 с мгновенным переходом к тестам.",
)
end(y)

# Page 9: External Signals, Claims & PG17 Hybrid Search
y = page_start(
    "Карантин и поиск   /   ADR-0013 · ADR-0026",
    "Claims, provenance и гибридный поиск PG17",
    "Внешние сообщения никогда не попадают агенту сырьём; поиск работает автономно внутри PostgreSQL 17 без внешних демонов.",
)
for key, value in [
    ("message_provenance", "Канал (local, system, eml, jira, messenger, mcp, git), происхождение и уровень доверия (untrusted) с очисткой инъекций и секретов до записи (миграции 006, 010)."),
    ("claim / claim_evidence", "Утверждения, выделенные оператором через SelectionToolbar, и иммутабельные доказательства/опровержения (≠) со ссылками на файлы и тесты."),
    ("search_chunks + pg_trgm", "Встроенный гибридный поиск PG17 (миграции 008, 011, 012): tsvector (RU/EN) + pg_trgm + RRF + Okapi BM25 fallback без индексирования private-писем."),
    ("rag_sources / documents / chunks", "Локальное хранилище структурированных знаний проекта и документов OpenSpec/ADR (миграция 030), обслуживающее macOS Spotlight и /api/search/universal."),
    ("research_paper / query_cache", "Кэш карантинного исследовательского контура (миграция 022) без утечек наружу."),
    ("jira_comment (opt-in)", "Черновик комментария со статусами draft → unknown → sent; при потере ответа автоповтор запрещён во избежание дубликатов."),
]:
    y = pair(y, key, value, 168, 12.5)
y = note(
    y + 10,
    "Graph Firewall поверх provenance",
    "RealityGraph запрещает 2-hop мосты через untrusted-сигналы и inferred-упоминания: сырой спам не может отравить выдачу связей.",
)
end(y)

# Page 10: Coordinator, Hedwig & Autonomy Audit
y = page_start(
    "Калиброванная автономия   /   ADR-0029 · ADR-0043",
    "Координатор, Hedwig и autonomy_audit_log",
    "Все делегированные решения Координатора и калибровка Control Level (A0–A4) протоколируются с окном вето и защитой от штамповки.",
)
for key, value in [
    ("coordinator_settings", "Текущий Control Level (a0..a4), режим автономии, audit_sample_pct, окно вето merge_veto_seconds и лимиты волн (миграции 018, 026, 027, 034, 037)."),
    ("coordinator_session / turn", "История сессий и ходов Координатора с привязкой к инструкциям и состоянию смены (миграции 019, 031)."),
    ("coordinator_dispatch / journal", "Устойчивая crash-only диспетчеризация волн с возобновлением (resume) и журналом событий (миграции 018, 020, 024, 025)."),
    ("coordinator_action_card", "Типизированные карточки действий (dispatch_batch, plan_proposal, triage_intake, unblock_conflict, escalation_l3, harness_improvement)."),
    ("autonomy_audit_log", "Полный аудит auto_accept, escalated, audit_sample, veto_queued, auto_merged, vetoed, reverted и config_change с gate_snapshot и veto_until (миграции 027, 034)."),
]:
    y = pair(y, key, value, 162, 12.5)
y = note(
    y + 12,
    "Fail-closed Anti-Rubber-Stamp Guard (Hedwig)",
    "Hedwig двигает уровень не более чем на +/-1. При риске штамповки, высоком риске диффа, критичных путях или гейте A3 автоделегирование блокируется безусловно.",
    caution=True,
)
end(y)

# Page 11: Git Merge, OOB Observer & BLRD
y = page_start(
    "Слияние и Git   /   ADR-0007 · ADR-0038 · ADR-0041",
    "harness_merge_log, git_proof и внеполосный Git",
    "Слияние волн и внеполосные коммиты в целевой ветке отслеживаются отдельно от приёмки CP2.",
)
y = chain(y, [("BLRD / Bisect", "Безопасные подпачки"), ("3-way / mergiraf", "harness_merge_log"), ("observeGit", "git_proof")])
y = h(y + 18, "Таблицы доставки и наблюдения Git")
for key, value in [
    ("harness_merge_log", "Журнал бесконтактных слияний (ff, three_way, pair) с repo, branch, source_sha, applied_sha, task_id и request_id (миграция 010)."),
    ("git_proof", "Доказательство вхождения принятого коммита в историю целевой ветки (merge-base --is-ancestor) с фиксацией вершины ветки."),
    ("git_main_cursor / git_oob_commit", "Внеполосный наблюдатель main (ADR-0017): фиксирует ручные коммиты, затронутые C4/ADR/OpenSpec и пересечения с активными задачами."),
    ("pr_deliveries / pr_delivery_tasks", "Учёт поставок через PR и их связи с задачами Vernier (миграции 029, 033)."),
]:
    y = pair(y, key, value, 165, 12.6)
y = note(
    y + 14,
    "Опциональный mergiraf и инвариант BisectBatch",
    "При VRN_STRUCTURAL_MERGE=1 mergiraf проверяет отсутствие маркеров конфликта с fail-safe откатом на git merge-tree. BisectBatch гарантирует probe(Passed) == true перед выпуском подпачки.",
)
end(y)

# Page 12: RealityGraph Projection & Test Verification
y = page_start(
    "Проекция и тесты   /   ADR-0014 · ADR-0045",
    "RealityGraph, Working-Set и проверка схемы",
    "Поверх таблиц PostgreSQL 17, Git и OpenSpec клиент строит детерминированный двунаправленный граф и проекцию Working-Set.",
)
y = chain(y, [("Boundary C4", "24 компонента"), ("Intent / Work", "45 ADR · 16 INV-*"), ("Proof / Signal", "Diff · Eval · Claims")])
y = h(y + 16, "Четыре эпистемических уровня рёбер")
for key, value in [
    ("≠ Conflict (1.0)", "Опровергнутые Claims и AST-расхождения Reflexion — всегда наверху со ссылкой на файл/строку."),
    ("+ Verified (0.9)", "Подтверждённые кодом связи Reflexion, git_proof, Scenario Evidence и трассы INV-*."),
    ("• Declared (0.65)", "Контракты из architecture.yaml, frontmatter ADR и спецификаций OpenSpec."),
    ("? Inferred (0.25)", "Текстовые упоминания; Graph Firewall запрещает 2-hop мосты через untrusted и inferred."),
]:
    y = pair(y, key, value, 132, 12.4)
y = h(y + 12, "Воспроизведение проверок схемы и миграций")
box(m, y, w, 40, cloud)
text(m + 14, y + 14, "go test ./internal/desk/...   &&   go run ./cmd/vrn agent arch check -erosion", 12.2, "B", teal)
y += 54
y = paragraph(
    y,
    "Тесты поднимают изолированную временную БД PostgreSQL 17, прогоняют все 40 миграций (001..040), проверяют инварианты решений, прав видимости, волн, Hedwig и git_proof, после чего удаляют БД.",
    size=13.0,
    leading=18.2,
)
y = note(
    y + 10,
    "Working-Set Dual Projection (ADR-0045)",
    "Правый рельс «Связи» (cap = 7) и GraphOverlay (Working-Set BFS + 340 px GraphNodeInspector + PinnedCodeExcerpt) читают единое ядро selectForwardHorizon на всех 9 локалях.",
)
end(y)


def ref(y, titles, meaning):
    line(m, y, m + w, y)
    x = m
    for i, (index, label) in enumerate(titles):
        if i:
            x += text(x, y + 11, "   /   ", 13, "R", soft)
        length = text(x, y + 11, label, 13.5, "B", link_hue)
        line(x, y + 25, x + length, y + 25, link_hue, 0.5)
        pdf.linkURL(links[index], (x, height - y - 29, x + length, height - y - 8), relative=0, thickness=0)
        x += length
    return paragraph(y + 34, meaning, size=13.2, leading=18.8) + 12


# Page 13: Research Papers
y = page_start(
    "Источники   /   Статьи",
    "На какие исследования опирались",
    "Названия ведут к публикациям. Под каждой ссылкой указано, как идея из статьи повлияла на модель данных и архитектуру Vernier.",
)
for index, title, detail in [
    (
        1,
        "Gotel, Finkelstein, 1994. Requirements traceability",
        "Разделение пути от сигнала к требованию и от требования к реализации и тесту (119 трасс и 16 INV-*).",
    ),
    (
        2,
        "Buneman, Khanna, Tan, 2001. Why and Where",
        "Хранение отдельно места в документе и основания, по которому утверждение включено в план (provenance и Claims).",
    ),
    (
        3,
        "Van der Aalst и соавторы, 2003. Workflow Patterns",
        "Явное разделение независимых ветвей и точек синхронизации в DAG-слоях параллельных волн.",
    ),
    (
        4,
        "Mokhov, Mitchell, Peyton Jones, 2018. Build Systems à la Carte",
        "Раздельное вычисление порядка работ и необходимости перепроверки части при изменении входов.",
    ),
    (
        5,
        "Pang и соавторы, 2019. Zanzibar",
        "После отзыва прав скрывать личные сообщения также из поиска PG17, счётчиков и предпросмотра.",
    ),
    (
        6,
        "Torres-Arias и соавторы, 2019. in-toto",
        "Связь проверки с точным tree_sha и криптографическим EvidenceSHA256 изолированного Evaluator.",
    ),
]:
    y = ref(y, [(index, title)], detail)
end(y)

# Page 14: Specifications & Standards
y = page_start(
    "Источники   /   Спецификации",
    "Какие соглашения пригодятся",
    "Каждая ссылка открывает исходный документ. Перечислены инженерные ориентиры проектирования Vernier v0.6.1.",
)
for titles, meaning in [
    (
        [(7, "OSLC. Версии"), (8, "Состав версий"), (9, "Требования")],
        "Отличать объект от его редакции, закреплять состав плана OpenSpec и задавать способы проверки требований.",
    ),
    (
        [(10, "W3C PROV-DM"), (11, "Web Annotation"), (12, "C4 model")],
        "Указывать происхождение результата и внешнего сигнала, точный фрагмент документа и масштаб C1–C4.",
    ),
    (
        [(13, "RFC 5322"), (14, "JMAP Mail"), (15, "A2A"), (16, "W3C ODRL")],
        "Различать письмо, тред, поручение агенту и политику распространения приватных сведений.",
    ),
    (
        [(17, "RFC 9110. If-Match"), (18, "CloudEvents")],
        "Проверять ревизию rev перед изменением и распознавать повторные события по источнику и идентификатору.",
    ),
    (
        [(19, "in-toto Statement"), (20, "SLSA Provenance")],
        "Связывать свидетельство Evaluator с точным tree_sha артефакта и фиксировать входы сборки.",
    ),
    (
        [(0, "Git. merge-base --is-ancestor")],
        "Проверять вхождение принятого коммита в историю целевой ветки для git_proof; при переписывании истории требовать повторной сверки.",
    ),
]:
    y = ref(y, titles, meaning)
end(y)

assert last == page, (last, page)
pdf.save()
print(f"Built vernier-data-model.pdf: {page} pages ({HEAD_SHA})")

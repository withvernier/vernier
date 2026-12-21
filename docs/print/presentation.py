"""Build the 12-slide 16:9 Quiet Precision flagship presentation PDF via Headless Chrome."""

from __future__ import annotations

import base64
from html import escape
from pathlib import Path
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory

from PIL import Image

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import palette as P  # noqa: E402
from build_atlas import find_chrome  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
ASSETS = ROOT / "docs" / "print" / "assets"
OUT_PDF = ROOT / "output" / "pdf" / "vernier-presentation.pdf"
OUT_PNG = ROOT / "output" / "pdf" / "vernier-presentation.png"
TOTAL_SLIDES = 12
VERSION_LABEL = "v0.6.1"

HEAD_SHA, HEAD_DATE, HEAD_HUMAN = P.git_head_meta(ROOT)


def img_data_uri(filename: str) -> str:
    path = ASSETS / filename
    raw = path.read_bytes()
    return "data:image/png;base64," + base64.b64encode(raw).decode("ascii")


def slide_shell(num: int, eyebrow: str, title: str, subtitle: str, body: str, *, dark: bool = False) -> str:
    cls = "slide slide-dark" if dark else "slide"
    return f"""
<section class="{cls}">
  <header class="slide-head">
    <div class="brand">
      <span class="brand-dot"></span>
      <span class="brand-name">Vernier</span>
      <span class="brand-meta">{VERSION_LABEL} · {escape(HEAD_SHA)}</span>
    </div>
    <div class="eyebrow">{escape(eyebrow)}</div>
  </header>
  <div class="slide-title-wrap">
    <h1>{title}</h1>
    <p class="lead">{subtitle}</p>
  </div>
  <div class="slide-body">{body}</div>
  <footer class="slide-foot">
    <span>vernier · Quiet Precision · A0-as-Oracle + Sliding Desk + Wave Orchestrator</span>
    <span class="slide-num">{num:02d} / {TOTAL_SLIDES:02d}</span>
  </footer>
</section>
"""


def build_html() -> str:
    img_stream = img_data_uri("desk_stream_light.png")
    img_c4_deep = img_data_uri("desk_c4_deep_light.png")
    img_graph_horizon = img_data_uri("desk_graph_horizon_light.png")
    img_c4_map = img_data_uri("desk_c4_map_light.png")

    slides: list[str] = []

    # Slide 1: Hero Title
    slides.append(f"""
<section class="slide slide-hero">
  <header class="slide-head">
    <div class="brand">
      <span class="brand-dot"></span>
      <span class="brand-name">Vernier</span>
      <span class="brand-meta">{VERSION_LABEL} · {escape(HEAD_SHA)} · {escape(HEAD_DATE)}</span>
    </div>
    <div class="eyebrow">ПРОДУКТОВАЯ И АРХИТЕКТУРНАЯ ПРЕЗЕНТАЦИЯ</div>
  </header>
  <div class="hero-grid">
    <div class="hero-left">
      <div class="pill-row">
        <span class="pill pill-c4">A0-as-Oracle</span>
        <span class="pill pill-l2">Sliding Desk · web/</span>
        <span class="pill pill-l4">Wave Orchestrator</span>
      </div>
      <h1 class="hero-h1">Генерация кода дешёвая.<br/>Дефицит — внимание,<br/>ясность и доверие</h1>
      <p class="hero-lead">
        Локальный детерминированный верификационный и координационный контур для безопасного
        управления 3–6 параллельными AI-агентами без слепого «штампования» (rubber-stamping).
      </p>
      <div class="kpi-strip">
        <div class="kpi"><div class="kpi-val">4 · 24</div><div class="kpi-lbl">C4 (24/24 ADR)</div></div>
        <div class="kpi"><div class="kpi-val">45</div><div class="kpi-lbl">ADR-0001..0045</div></div>
        <div class="kpi"><div class="kpi-val">8 · 16</div><div class="kpi-lbl">OpenSpec · INV-*</div></div>
        <div class="kpi"><div class="kpi-val">58 ≤ 60</div><div class="kpi-lbl">max CC (факт/лимит)</div></div>
      </div>
    </div>
    <div class="hero-shot-card">
      <div class="shot-chrome">
        <span class="dot"></span><span class="dot"></span><span class="dot"></span>
        <span class="shot-url">http://127.0.0.1:8791/ · Sliding Desk · 0 облаков</span>
      </div>
      <img src="{img_stream}" alt="Sliding Desk" />
    </div>
  </div>
  <footer class="slide-foot">
    <span>{escape(HEAD_HUMAN)} · {escape(HEAD_SHA)} · 12 тем OKLCH · 9 локалей · 119 трасс код → тест</span>
    <span class="slide-num">01 / {TOTAL_SLIDES:02d}</span>
  </footer>
</section>
""")

    # Slide 2: The Problem
    slides.append(slide_shell(
        2,
        "ПРОБЛЕМА   /   ПОЧЕМУ ПАРАЛЛЕЛЬНЫЕ AI-АГЕНТЫ ЛОМАЮТ КАЧЕСТВО",
        "Четыре реальных разрыва параллельной AI-разработки",
        "Когда 3–6 агентов одновременно пишут патчи, узким местом становится не скорость генерации, а когнитивная ясность и проверяемость.",
        """
<div class="grid-2x2">
  <div class="card card-accent-danger">
    <div class="card-tag tag-danger">01 · RUBBER-STAMPING &amp; REVIEW FATIGUE</div>
    <h3>Слепое «штампование» и усталость ревью</h3>
    <p>Гладкие пересказы агентов и плоские диффы провоцируют автоматическое «ОК» на длинных сменах: оператор теряет критичность и пропускает скрытый дрейф от плана.</p>
  </div>
  <div class="card card-accent-l3">
    <div class="card-tag tag-l3">02 · TEST GAMING &amp; FAKE GREEN</div>
    <h3>Имитация зелёных тестов самим агентом</h3>
    <p>Без независимого оракула агент может ослабить ассерты, вставить <code>t.Skip</code> или подменить проверки под свой патч, объявив работу «готовой».</p>
  </div>
  <div class="card card-accent-l1">
    <div class="card-tag tag-l1">03 · PARALLEL WAVE COLLISIONS</div>
    <h3>Коллизии параллельных волн и батчей</h3>
    <p>Несколько worktree пересекаются по файлам и контрактам, а падение интеграции в батче слияния непонятно на кого списать без доказательной бисекции.</p>
  </div>
  <div class="card card-accent-l2">
    <div class="card-tag tag-l2">04 · CONTEXT FRAGMENTATION</div>
    <h3>Потеря целостной картины между слоями</h3>
    <p>Код, 45 ADR, OpenSpec, 16 инвариантов <code>INV-*</code> и внешние сигналы живут порознь; дробление кода «ради чтения» лишь ухудшает навигацию агентов.</p>
  </div>
</div>
""",
    ))

    # Slide 3: 5 Pillars & A0-A4 Cycle
    slides.append(slide_shell(
        3,
        "ЯДРО ПРОЦЕССА   /   ПЯТЬ ОПОР И ЦИКЛ A0–A4",
        "Пять несущих опор и прозрачный цикл A0–A4",
        "Человек принимает решения по точным версиям, A0-оракул проверяет факты, а координатор ведёт параллельные волны без коллизий.",
        """
<div class="layers-bar" style="margin-bottom: 14px;">
  <div class="layer-box lb-danger"><strong>1. A0-as-Oracle</strong><span>Eval, мутации, INV-*, holdout</span></div>
  <div class="layer-box lb-c4"><strong>2. Два контура</strong><span>Стабильный код + проекции UI</span></div>
  <div class="layer-box lb-l1"><strong>3. Волны + ACP</strong><span>DAG, Gatekeeper, BisectBatch</span></div>
  <div class="layer-box lb-l2"><strong>4. Hedwig A0–A4</strong><span>Антиштамп + TodayShift</span></div>
  <div class="layer-box lb-l4"><strong>5. Quiet Precision</strong><span>12 тем OKLCH + macOS Shell</span></div>
</div>
<div class="flow-row">
  <div class="flow-step">
    <span class="badge badge-l1">A1</span>
    <h4>Уточнение</h4>
    <p>Короткий выбор (2–8 опций) или blameless клапан <code>spec_test_conflict</code>.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-l2">A2 · CP1</span>
    <h4>План + DAG</h4>
    <p>OpenSpec, пути, <code>Wave Plan Preview</code> и SHA-256 снимка.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-c4">A0 · Oracle</span>
    <h4>Worktree + Eval</h4>
    <p>ACP <code>Gatekeeper</code>, <code>Evaluator</code> по <code>tree_sha</code> и мутации.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-l3">A2 / A3 · CP2</span>
    <h4>DiffSheet + A3</h4>
    <p>Flow Order, Intent Drift, мутанты; риск и <code>A3</code> — человеку.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-l4">A4 · Merge</span>
    <h4>3-way + Proof</h4>
    <p><code>merge-tree</code> / <code>mergiraf</code>, BLRD, <code>BisectBatch</code> и <code>git_proof</code>.</p>
  </div>
</div>
<div class="bottom-callout-grid">
  <div class="callout callout-c4">
    <strong>Выборочный пересмотр в волне (ADR-0002):</strong> в задаче из двух частей <code>R1</code> (ядро расчёта) и <code>R2</code> (UI-проекция) изменение критерия <code>R2</code> в плане v2 сохраняет приёмку независимой части <code>R1</code>.
  </div>
  <div class="callout callout-l4">
    <strong>Fail-closed по ревизии и таймауту:</strong> истечение <code>wait</code> никогда не открывает запись; каждое решение привязано к ревизии <code>rev</code>, версии плана и точному <code>SHA</code>.
  </div>
</div>
""",
    ))

    # Slide 4: A0-as-Oracle & Anti-Cheating
    slides.append(slide_shell(
        4,
        "ОПОРА 1   /   ADR-0033 · ADR-0036 · ADR-0044",
        "A0-as-Oracle, LLM-as-Advisor и контур античита",
        "Агент не имеет права объявлять свою работу «правильной»: истину устанавливает изолированный read-only оракул A0.",
        """
<div class="grid-3">
  <div class="card card-accent-c4">
    <div class="card-tag tag-c4">ИЗОЛИРОВАННЫЙ EVALUATOR</div>
    <h3>Read-Only Eval по tree_sha</h3>
    <p><code>internal/eval</code> разворачивает чистый detached worktree по точному <code>tree_sha</code>, прогоняет проверки, требует <code>dirty_after_eval == false</code> и вычисляет <code>EvidenceSHA256</code>.</p>
  </div>
  <div class="card card-accent-danger">
    <div class="card-tag tag-danger">TEST-GUARD + МУТАЦИИ (ADR-0036)</div>
    <h3>Античит и мутационный гейт</h3>
    <p><code>test-guard</code> + анализ <code>prod_diff</code> ловят <code>t.Skip</code> и ослабление ассертов. Fail-closed diff-scoped мутационный гейт (<code>-mutate</code>, <code>l4_mutation_failed</code>) подсвечивает выживших мутантов прямо на строках <code>DiffSheet</code>.</p>
  </div>
  <div class="card card-accent-l2">
    <div class="card-tag tag-l2">ИНВАРИАНТЫ И HOLDOUT (ADR-0044)</div>
    <h3>16 INV-* и ProtectedPaths</h3>
    <p>В OpenSpec закреплены 16 проверяемых инвариантов <code>INV-001..INV-016</code> с привязкой к тестам и замороженные holdout/canary проверки под защитой <code>ProtectedPaths</code>.</p>
  </div>
</div>
<div class="bottom-callout-grid">
  <div class="callout callout-c4">
    <strong>Blameless Escape Hatch (<code>spec_test_conflict</code>, ADR-0033):</strong> если спецификация и существующий тест противоречат друг другу, агент обязан открыть честный клапан эскалации, а не подгонять проверки.
  </div>
  <div class="callout callout-l4">
    <strong>Монотонный периметр (ADR-0006, ADR-0011):</strong> 5 хуков <code>vrn hook</code>, <code>gitleaks/v8</code> и 2D IFC контролируют каждый вызов инструмента до выполнения; <code>vrn</code> и <code>vrn agent</code> разделены.
  </div>
</div>
""",
    ))

    # Slide 5: Sliding Desk & Quiet Precision
    slides.append(slide_shell(
        5,
        "ОПОРА 5 И КОГНИТИВНЫЙ НАДЗОР   /   ADR-0025 · ADR-0028 · ADR-0034",
        "Sliding Desk, Quiet Precision и граница macOS Shell",
        "Интерфейс снимает усталость на длинных сменах: никакой декоративной суеты, только точная навигация по смыслу и рискам.",
        f"""
<div class="split-visual">
  <div class="shot-frame">
    <img src="{img_stream}" alt="Sliding Desk Поток реальности" />
  </div>
  <div class="feature-stack">
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l2"></span>12 адаптивных тем OKLCH и 9 локалей</div>
      <p>Гармония через <code>color-mix</code> (WCAG AA+), 9 локалей (<code>ADR-0028</code>) и единый тревожный маркер <code>≠</code> только для конфликтов.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-c4"></span>Граница Web / Native macOS Shell</div>
      <p>Нативный macOS Spotlight (<code>.hudWindow</code> с адаптивным тинтом, <code>⌃⌥Пробел</code> / <code>⌥⌘K</code>) и плавающий рекордер без дублирующего веб-поиска.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-danger"></span>DiffSheet: Flow Order, Intent Drift и мутанты</div>
      <p>Сортировка по архитектурным слоям, баннер <code>Intent vs. Diff Drift</code>, фильтры <code>Все / Вне плана / Высокий риск / Только код / Выжившие мутанты</code> и клавиши <code>[</code> / <code>]</code>.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l1"></span>Скользящие корешки и Якорь sheets[0]</div>
      <p>Нумерованные корешки <code>1..N</code> с drag-and-reorder, закреплённый Якорь, полные RU/EN хоткеи по <code>e.code</code>.</p>
    </div>
  </div>
</div>
""",
    ))

    # Slide 6: Dual-Contour & RealityGraph
    slides.append(slide_shell(
        6,
        "ОПОРА 2   /   ADR-0014 · ADR-0037 · ADR-0045",
        "Двухконтурность: стабильный код и живые проекции",
        "Код не дробится ради визуального комфорта — когнитивную нагрузку снимают проекции RealityGraph, Working-Set и карточки INV-*.",
        f"""
<div class="dual-shots">
  <div class="shot-col">
    <div class="shot-frame">
      <img src="{img_graph_horizon}" alt="GraphOverlay Working-Set Dual Projection" />
    </div>
    <div class="shot-caption"><strong>GraphOverlay (ADR-0045):</strong> Working-Set Dual Projection с BFS-фокусировкой (2-й шаг ADR/OpenSpec), правый 340 px <code>GraphNodeInspector</code>, закрепление фрагмента кода <code>PinnedCodeExcerpt</code> и плавающий HUD.</div>
  </div>
  <div class="shot-col">
    <div class="shot-frame">
      <img src="{img_c4_deep}" alt="C4NodeSheet и живые инварианты" />
    </div>
    <div class="shot-caption"><strong>KnowledgeOverlay, C4NodeSheet и бюджет эрозии (ADR-0037):</strong> живые карточки <code>INV-001..INV-016</code> с переходом к тестам, Graph Firewall и <code>DualContourSummary</code> при ratchet-лимитах <code>≤600L/file</code>, <code>≤120L/func</code>, <code>nesting ≤ 7</code>, <code>max CC 58 ≤ 60</code>.</div>
  </div>
</div>
""",
    ))

    # Slide 7: Parallel Waves & Live ACP Gatekeeper
    slides.append(slide_shell(
        7,
        "ОПОРА 3   /   ADR-0035 · ADR-0039 · ADR-0040 · ADR-0042",
        "Координация параллельных волн и живой ACP Gatekeeper",
        "Детерминированное планирование слоёв, кэш-дружелюбный префикс промпта и контроль каждого действия агента на лету.",
        """
<div class="grid-2x2">
  <div class="card card-accent-l1">
    <div class="card-tag tag-l1">WAVE PLAN PREVIEW · POST /API/WAVES/PLAN</div>
    <h3>DAG-слои и диагностика коллизий</h3>
    <p>До запуска волны планировщик строит слои (<code>Слой 1 → Слой 2</code>), ловит пересечения <code>exact</code> / <code>nested</code> / <code>glob</code> и атомарно закрепляет worktree + <code>check-write</code>.</p>
  </div>
  <div class="card card-accent-l2">
    <div class="card-tag tag-l2">КЭШ ПРОМПТА И AST · ADR-0035 · ADR-0039 · ADR-0040</div>
    <h3>Shared Convention Block и BlobOutlineCache</h3>
    <p>Неизменяемый <code>Shared Convention Block</code> и канонический порядок секций фиксируют стабильный KV-префикс (<code>stable_prefix_sha</code>), а content-addressed <code>BlobOutlineCache</code> ускоряет AST-обзор.</p>
  </div>
  <div class="card card-accent-danger">
    <div class="card-tag tag-danger">ACP WAVE 2 · ADR-0032 · ADR-0042</div>
    <h3>ACP Runner, write-time Gatekeeper и LoopDetector</h3>
    <p><code>ParserACP</code> и write-time <code>Gatekeeper</code> проверяют <code>AllowedPaths</code>, защищают <code>.git</code>/<code>openspec/specs</code>, ловят зацикливание через <code>LoopDetector</code> и разрешают только loopback read-only MCP.</p>
  </div>
  <div class="card card-accent-c4">
    <div class="card-tag tag-c4">ВОССТАНОВЛЕНИЕ И ПЕРЕДАЧА · ADR-0004</div>
    <h3>Курсор inbox/watch и атомарный handoff</h3>
    <p>Сессия агента детерминированно восстанавливается через <code>context</code>, <code>inbox</code>/<code>watch</code> (SSE) и <code>ack</code>; передача прав записи между агентами идёт через <code>handoff</code>.</p>
  </div>
</div>
""",
    ))

    # Slide 8: Atomic Merge & Self-Healing
    slides.append(slide_shell(
        8,
        "ОПОРА 3 (СЛИЯНИЕ)   /   ADR-0007 · ADR-0038 · ADR-0041",
        "Атомарное слияние, BLRD и доказательная бисекция",
        "Слияние волны не портит рабочую копию оператора, дробит рискованные пачки заранее и за O(log N) локализует виновника.",
        """
<div class="grid-3">
  <div class="card card-accent-c4">
    <div class="card-tag tag-c4">БЕСКОНТАКТНЫЙ 3-WAY · ADR-0007</div>
    <h3>git merge-tree и merge-sync</h3>
    <p>Слияние выполняется в памяти Git без переключения рабочей ветки. При расхождении веток Desk запускает <code>merge-sync</code>, а после слияния фиксирует <code>git_proof</code> и запись в <code>harness_merge_log</code>.</p>
  </div>
  <div class="card card-accent-l2">
    <div class="card-tag tag-l2">СТРУКТУРНЫЙ MERGE · ADR-0041</div>
    <h3>Опциональный mergiraf</h3>
    <p>При <code>VRN_STRUCTURAL_MERGE=1</code> адаптер запускает AST-слияние <code>mergiraf</code> с таймаутом и проверкой отсутствия маркеров конфликта, с прозрачным fail-safe откатом на <code>git merge-tree</code>.</p>
  </div>
  <div class="card card-accent-l4">
    <div class="card-tag tag-l4">BLRD И BISECTBATCH · ADR-0038</div>
    <h3>Безопасные подпачки и O(log N)</h3>
    <p><code>BatchMergeDialog</code> показывает BLRD-превью безопасных подпачек (<code>PartitionSafeBatches</code>). При падении батча <code>BisectBatch</code> находит виновников и <code>InteractionConflict</code> с инвариантом <code>probe(Passed) == true</code>.</p>
  </div>
</div>
<div class="callout callout-subtle" style="margin-top: 18px;">
  <strong>Операционная гарантия:</strong> если две по отдельности зелёные ветки конфликтуют при совместном прогоне, <code>BisectBatch</code> переводит их в последовательное слияние и никогда не выпускает «сломанный» объединённый батч.
</div>
""",
    ))

    # Slide 9: Calibrated Autonomy & Oversight
    slides.append(slide_shell(
        9,
        "ОПОРА 4   /   ADR-0029 · ADR-0034 · ADR-0043",
        "Калиброванная автономия A0–A4 и надзор смены",
        "Доверие растёт и снижается пошагово по измеримым сигналам, но критический риск и гейт A3 защищены от слепого автоделегирования.",
        """
<div class="grid-2">
  <div class="card card-accent-danger">
    <div class="card-tag tag-danger">HEDWIG + ANTI-RUBBER-STAMP GUARD · ADR-0043</div>
    <h3>Динамическая калибровка без иллюзий</h3>
    <ul class="clean-list">
      <li><strong>Пошаговый регулятор <code>+/-1</code>:</strong> <code>Hedwig</code> оценивает статистику возвратов и качество смен в границах <code>A0..A4</code> (<code>ADR-0029</code>).</li>
      <li><strong>Fail-closed Anti-Rubber-Stamp Guard:</strong> строгий запрет автоделегирования <code>A3</code>, high-risk диффов и критичных путей при риске штамповки.</li>
      <li><strong>Полная обратимость:</strong> каждое решение пишется в <code>autonomy_audit_log</code> с окном вето и отменой в 1 клик.</li>
    </ul>
  </div>
  <div class="card card-accent-l3">
    <div class="card-tag tag-l3">TODAYSHIFTOVERLAY · ADR-0034 · ADR-0023</div>
    <h3>Надзор усталости и аналитика трений смены</h3>
    <ul class="clean-list">
      <li><strong>Review Fatigue (<code>TodayShiftOversight</code>):</strong> неблокирующая телеметрия темпа ревью, <code>rubber_stamp_risk</code> и <code>cooldown_recommended</code>.</li>
      <li><strong>График параллелизма и темпа:</strong> живая картина загрузки 3–6 агентов, времени ожидания и завершённых частей за смену.</li>
      <li><strong>Топ трений (<code>TodayShiftFriction</code>):</strong> агрегирует <code>agent_friction_report</code> (включая <code>spec_test_conflict</code>) с созданием задачи в 1 клик.</li>
    </ul>
  </div>
</div>
""",
    ))

    # Slide 10: External Signals & Claims
    slides.append(slide_shell(
        10,
        "ГРАНИЦА ДОВЕРИЯ   /   ADR-0013 (EXTERNAL INGRESS & CLAIMS)",
        "Карантин внешних сигналов и утверждения Claims",
        "Письма (.eml), тикеты Jira, чаты и ответы других ИИ никогда не попадают рабочему агенту сырьём — человек проверяет их в три клика.",
        """
<div class="three-col">
  <div class="pillar pillar-l3">
    <div class="pillar-num">ШАГ 1</div>
    <h3>Карантин на входе</h3>
    <p><code>POST /api/ingest</code> и импорт <code>.eml</code> сохраняют <code>message_provenance</code> (<code>trust_level: untrusted</code>), чистят невидимый Unicode-инжект и вырезают секреты до записи в <code>desk_blobs</code>.</p>
    <div class="code-chip">message_provenance · fail-closed auth</div>
  </div>
  <div class="pillar pillar-c4">
    <div class="pillar-num">ШАГ 2</div>
    <h3>Выделение и SelectionToolbar</h3>
    <p>При выделении цитаты в письме появляются три действия без ручной разметки:</p>
    <ul>
      <li><strong>Проверить</strong> — сверка с кодом, OpenSpec и <code>INV-*</code></li>
      <li><strong>В план</strong> — <code>POST /api/claims</code> + <code>/draft</code></li>
      <li><strong>Оспорить</strong> — <code>POST /api/claims/{id}/evidence</code></li>
    </ul>
  </div>
  <div class="pillar pillar-danger">
    <div class="pillar-num">ШАГ 3</div>
    <h3>Маркер ≠ и иммутабельность</h3>
    <p>Если тезис противоречит файлу или тесту, в Потоке, треде и графе загорается маркер <code>≠</code> со ссылкой на код. Graph Firewall блокирует 2-hop мосты через <code>untrusted</code>.</p>
    <div class="code-chip">claim · claim_evidence · ≠ conflict</div>
  </div>
</div>
<div class="callout callout-subtle" style="margin-top: 16px;">
  <strong>Принцип «Три правила, три действия, ноль ручной разметки»:</strong> агент получает только утверждённые человеком черновики критериев с криптографическим <code>input_digest</code>.
</div>
""",
    ))

    # Slide 11: Local Platform & Research Foundation
    slides.append(slide_shell(
        11,
        "ПЛАТФОРМА И ФУНДАМЕНТ   /   GO + PG17 · 0 ОБЛАКОВ",
        "Локальная платформа Go + PG17 и научный фундамент",
        "Весь стек запускается локально с встроенным React 19 UI, гибридным поиском PostgreSQL 17 и опорой на исследования 1994–2026.",
        f"""
<div class="split-visual">
  <div class="shot-frame">
    <img src="{img_c4_map}" alt="Интерактивная 3-эшелонная SVG-карта C4" />
  </div>
  <div class="feature-stack">
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-c4"></span>4 контейнера · 24 C4-компонента (24/24 ADR)</div>
      <p><strong>mailbox</strong> (<code>web/</code>, <code>macos</code>), <strong>cli</strong> (<code>vrn</code>, <code>agent</code>, <code>spec-catalog</code>, <code>security</code>, <code>eval</code>), <strong>server</strong> (<code>desk</code>, <code>coordinator</code>, <code>gitcheck</code>, <code>rag</code>), <strong>postgres</strong> (<code>model</code>).</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l1"></span>Huma v2 OpenAPI 3.1 + Orval + SSE</div>
      <p>Строгий JSON-контракт без неизвестных полей, автогенерация клиентских хуков и мгновенные обновления <code>/api/events</code>.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l4"></span>Встроенный PG17 RAG · 0 облаков</div>
      <p><code>tsvector</code> (RU/EN) + <code>pg_trgm</code> + RRF + Okapi BM25 прямо в PostgreSQL 17 без внешних демонов и утечек <code>private</code>-писем.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l2"></span>45 ADR и исследовательские досье 1994–2026</div>
      <p><code>ADR-0001..ADR-0045</code>, 8 OpenSpec (173 треб., 330 сцен., 16 <code>INV-*</code>, 119 трасс) и досье <code>docs/research/</code> (Murphy, Buçinca, Shankar, CaMeL/FIDES, in-toto).</p>
    </div>
  </div>
</div>
""",
    ))

    # Slide 12: Quick Start & Resources
    slides.append(slide_shell(
        12,
        f"СТАРТ И МАТЕРИАЛЫ   /   VERNIER {VERSION_LABEL}",
        f"Быстрый старт и комплект материалов {VERSION_LABEL}",
        "Бинарники Go, встроенный Sliding Desk, нативное приложение macOS, портал VitePress и печатные руководства живут в одном репозитории.",
        f"""
<div class="grid-2">
  <div class="card card-dark">
    <div class="card-tag tag-c4-dark">БЫСТРЫЙ ЗАПУСК ИЗ КОРНЯ РЕПОЗИТОРИЯ</div>
    <pre class="cmd-block"><code># 1. Собрать встроенный UI и бинарники Go
make web-build &amp;&amp; make build

# 2. Проверить окружение и установить хуки/навыки
./bin/vrn doctor
./bin/vrn setup

# 3. Запустить Sliding Desk (http://127.0.0.1:8791/)
./bin/vrn desk

# 4. Проверить OpenSpec, 16 INV-*, C4 и эрозию
./bin/vrn agent spec validate
./bin/vrn agent arch check -reflexion -strict
./bin/vrn agent arch check -erosion</code></pre>
  </div>
  <div class="card">
    <div class="card-tag tag-l2">КОМПЛЕКТ ДОКУМЕНТАЦИИ И PDF ({VERSION_LABEL})</div>
    <table class="mini-table">
      <tr><td><strong>Портал VitePress</strong></td><td>24 C4 · 45 ADR · 8 OpenSpec · 16 <code>INV-*</code> · 119 трасс (<code>make pages</code>)</td></tr>
      <tr><td><strong>vernier-presentation.pdf</strong></td><td>Эта 16:9 презентация {VERSION_LABEL} (12 слайдов)</td></tr>
      <tr><td><strong>vernier-work-context.pdf</strong></td><td>6 ландшафтных схем: 5 опор, A0-Oracle, волны, RealityGraph</td></tr>
      <tr><td><strong>vernier-atlas.pdf</strong></td><td>18 страниц практического руководства по {VERSION_LABEL}</td></tr>
      <tr><td><strong>vernier-data-model.pdf</strong></td><td>14 страниц: PostgreSQL 17, волны, мутации, Hedwig и граф</td></tr>
      <tr><td><strong>docs/diagrams/atlas.html</strong></td><td>19 интерактивных схем рабочего цикла (SSOT)</td></tr>
    </table>
  </div>
</div>
""",
    ))

    return f"""<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8" />
<title>Vernier {VERSION_LABEL} — Презентация</title>
<style>
  @page {{
    size: 13.333333in 7.5in;
    margin: 0;
  }}
  * {{ box-sizing: border-box; margin: 0; padding: 0; }}
  html, body {{
    width: 1280px;
    background: {P.CANVAS};
    color: {P.INK};
    font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI", "Helvetica Neue", Arial, sans-serif;
    -webkit-font-smoothing: antialiased;
    print-color-adjust: exact;
    -webkit-print-color-adjust: exact;
  }}
  .slide {{
    width: 1280px;
    height: 720px;
    padding: 30px 44px 24px 44px;
    background-color: {P.CANVAS};
    background-image: radial-gradient({P.RULE_STRONG} 0.75px, transparent 0.75px);
    background-size: 20px 20px;
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    page-break-after: always;
    break-after: page;
    overflow: hidden;
    position: relative;
  }}
  .slide:last-child {{ page-break-after: auto; break-after: auto; }}
  .slide-head {{
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding-bottom: 11px;
    border-bottom: 1px solid {P.RULE_STRONG};
  }}
  .brand {{ display: flex; align-items: center; gap: 10px; }}
  .brand-dot {{
    width: 10px; height: 10px; border-radius: 3px;
    background: {P.OBSIDIAN};
  }}
  .brand-name {{ font-size: 14px; font-weight: 700; letter-spacing: -0.02em; color: {P.INK}; }}
  .brand-meta {{
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11px; color: {P.MUTED};
    background: {P.PAPER}; border: 1px solid {P.RULE};
    padding: 2px 8px; border-radius: 999px;
  }}
  .eyebrow {{
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11px; font-weight: 600; letter-spacing: 0.08em;
    color: {P.MUTED}; text-transform: uppercase;
  }}
  .slide-title-wrap {{ margin-top: 12px; margin-bottom: 12px; }}
  .slide-title-wrap h1 {{
    font-size: 31px; font-weight: 750; line-height: 1.15; letter-spacing: -0.028em; color: {P.INK};
  }}
  .lead {{
    margin-top: 5px; font-size: 15px; line-height: 1.38; color: {P.MUTED}; max-width: 1080px;
  }}
  .slide-body {{
    flex: 1; display: flex; flex-direction: column; justify-content: center; min-height: 0;
  }}
  .slide-foot {{
    display: flex; align-items: center; justify-content: space-between;
    padding-top: 9px; border-top: 1px solid {P.RULE};
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 10.5px; color: {P.MUTED};
  }}
  .slide-num {{ font-weight: 700; color: {P.INK}; }}

  /* Hero */
  .hero-grid {{
    flex: 1; display: grid; grid-template-columns: 1.04fr 1.06fr; gap: 28px; align-items: center;
  }}
  .pill-row {{ display: flex; gap: 8px; margin-bottom: 14px; flex-wrap: wrap; }}
  .pill {{
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11px; font-weight: 600; padding: 4px 10px; border-radius: 999px; border: 1px solid;
  }}
  .pill-c4 {{ background: {P.C4_BG}; color: {P.C4}; border-color: {P.C4_BORDER}; }}
  .pill-l2 {{ background: {P.L2_BG}; color: {P.L2}; border-color: {P.L2_BORDER}; }}
  .pill-l4 {{ background: {P.SUBTLE}; color: {P.INK}; border-color: {P.RULE_STRONG}; }}
  .hero-h1 {{
    font-size: 38px; font-weight: 800; line-height: 1.1; letter-spacing: -0.032em; color: {P.INK};
  }}
  .hero-lead {{
    margin-top: 14px; font-size: 15.2px; line-height: 1.48; color: {P.MUTED};
  }}
  .kpi-strip {{
    margin-top: 22px; display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px;
  }}
  .kpi {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 14px;
    padding: 11px 11px;
  }}
  .kpi-val {{ font-family: ui-monospace, "SF Mono", Menlo, monospace; font-size: 19px; font-weight: 750; color: {P.INK}; }}
  .kpi-lbl {{ font-size: 10.5px; color: {P.MUTED}; margin-top: 3px; }}
  .hero-shot-card {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 18px;
    overflow: hidden; box-shadow: 0 18px 42px rgba(23, 22, 20, 0.08);
  }}
  .shot-chrome {{
    display: flex; align-items: center; gap: 6px; padding: 8px 12px;
    background: {P.SUBTLE}; border-bottom: 1px solid {P.RULE};
  }}
  .shot-chrome .dot {{ width: 8px; height: 8px; border-radius: 50%; background: {P.RULE_STRONG}; }}
  .shot-url {{
    margin-left: 8px; font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 10.5px; color: {P.MUTED};
  }}
  .hero-shot-card img {{ display: block; width: 100%; height: auto; }}

  /* Grids & Cards */
  .grid-2x2 {{ display: grid; grid-template-columns: 1fr 1fr; gap: 15px; }}
  .grid-2 {{ display: grid; grid-template-columns: 1fr 1fr; gap: 18px; }}
  .grid-3 {{ display: grid; grid-template-columns: repeat(3, 1fr); gap: 15px; }}
  .card {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 16px;
    padding: 18px 20px; position: relative; overflow: hidden;
  }}
  .card-dark {{
    background: {P.OBSIDIAN}; border-color: #2E2C28; color: {P.PAPER};
  }}
  .card-accent-danger {{ border-left: 4px solid {P.DANGER}; }}
  .card-accent-l3 {{ border-left: 4px solid {P.L3}; }}
  .card-accent-l1 {{ border-left: 4px solid {P.L1}; }}
  .card-accent-l2 {{ border-left: 4px solid {P.L2}; }}
  .card-accent-l4 {{ border-left: 4px solid {P.L4}; }}
  .card-accent-c4 {{ border-left: 4px solid {P.C4}; }}
  .card-tag {{
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 10.2px; font-weight: 700; letter-spacing: 0.06em; margin-bottom: 7px;
  }}
  .tag-danger {{ color: {P.DANGER}; }}
  .tag-l3 {{ color: {P.L3}; }}
  .tag-l1 {{ color: {P.L1}; }}
  .tag-l2 {{ color: {P.L2}; }}
  .tag-l4 {{ color: {P.L4}; }}
  .tag-c4 {{ color: {P.C4}; }}
  .tag-c4-dark {{ color: {P.OBSIDIAN_MUTED}; }}
  .card h3 {{ font-size: 18px; font-weight: 700; margin-bottom: 7px; color: {P.INK}; letter-spacing: -0.015em; }}
  .card-dark h3 {{ color: {P.PAPER}; }}
  .card p {{ font-size: 13.6px; line-height: 1.48; color: {P.BODY}; }}
  .card code, .callout code, .shot-caption code, .mini-card code, .pillar code, .clean-list code, .mini-table code {{
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11.6px; background: {P.SUBTLE}; border: 1px solid {P.RULE};
    padding: 1px 4px; border-radius: 5px; color: {P.INK};
  }}

  /* Flow row (Slide 3) */
  .flow-row {{
    display: flex; align-items: stretch; gap: 9px;
  }}
  .flow-step {{
    flex: 1; background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 14px;
    padding: 14px 14px; display: flex; flex-direction: column; gap: 6px;
  }}
  .flow-step h4 {{ font-size: 15px; font-weight: 700; color: {P.INK}; }}
  .flow-step p {{ font-size: 12.4px; line-height: 1.4; color: {P.BODY}; }}
  .flow-arrow {{
    display: flex; align-items: center; font-size: 18px; font-weight: 700; color: {P.MUTED};
  }}
  .badge {{
    display: inline-block; width: fit-content;
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 10.8px; font-weight: 700; padding: 3px 8px; border-radius: 7px; border: 1px solid;
  }}
  .badge-l1 {{ background: {P.L1_BG}; color: {P.L1}; border-color: {P.L1_BORDER}; }}
  .badge-l2 {{ background: {P.L2_BG}; color: {P.L2}; border-color: {P.L2_BORDER}; }}
  .badge-l3 {{ background: {P.L3_BG}; color: {P.L3}; border-color: {P.L3_BORDER}; }}
  .badge-l4 {{ background: {P.L4_BG}; color: {P.L4}; border-color: {P.L4_BORDER}; }}
  .badge-c4 {{ background: {P.C4_BG}; color: {P.C4}; border-color: {P.C4_BORDER}; }}
  .badge-danger {{ background: {P.DANGER_BG}; color: {P.DANGER}; border-color: {P.DANGER_BORDER}; }}
  .badge-muted {{ background: {P.SUBTLE}; color: {P.MUTED}; border-color: {P.RULE_STRONG}; }}

  .bottom-callout-grid {{ display: grid; grid-template-columns: 1fr 1fr; gap: 14px; margin-top: 14px; }}
  .callout {{
    padding: 12px 16px; border-radius: 13px; font-size: 13px; line-height: 1.42; border: 1px solid;
  }}
  .callout-c4 {{ background: {P.SUBTLE}; border-color: {P.RULE_STRONG}; color: {P.INK}; }}
  .callout-l4 {{ background: {P.SUBTLE}; border-color: {P.RULE_STRONG}; color: {P.INK}; }}
  .callout-subtle {{ background: {P.PAPER}; border-color: {P.RULE_STRONG}; color: {P.BODY}; }}

  /* Split visual + screenshots */
  .split-visual {{
    display: grid; grid-template-columns: 1.4fr 0.9fr; gap: 20px; align-items: center;
  }}
  .shot-frame {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 16px;
    overflow: hidden; box-shadow: 0 14px 36px rgba(23, 22, 20, 0.08);
  }}
  .shot-frame img {{ display: block; width: 100%; height: auto; }}
  .feature-stack {{ display: flex; flex-direction: column; gap: 9px; }}
  .mini-card {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 13px;
    padding: 11px 13px;
  }}
  .mini-title {{
    display: flex; align-items: center; gap: 8px;
    font-size: 13.2px; font-weight: 700; color: {P.INK}; margin-bottom: 3px;
  }}
  .mini-card p {{ font-size: 12.1px; line-height: 1.38; color: {P.BODY}; }}
  .dot-sm {{ width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; }}
  .bg-l1 {{ background: {P.L1}; }}
  .bg-l2 {{ background: {P.L2}; }}
  .bg-l4 {{ background: {P.L4}; }}
  .bg-c4 {{ background: {P.C4}; }}
  .bg-danger {{ background: {P.DANGER}; }}

  /* Dual shots */
  .dual-shots {{ display: grid; grid-template-columns: 1fr 1fr; gap: 18px; align-items: start; }}
  .shot-col {{ display: flex; flex-direction: column; gap: 9px; }}
  .shot-caption {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 12px;
    padding: 10px 13px; font-size: 12.2px; line-height: 1.4; color: {P.BODY};
  }}

  /* Pillars (Slide 10) */
  .three-col {{ display: grid; grid-template-columns: repeat(3, 1fr); gap: 15px; }}
  .pillar {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 16px;
    padding: 18px 18px; display: flex; flex-direction: column; gap: 9px;
    border-top: 4px solid {P.RULE_STRONG};
  }}
  .pillar-l3 {{ border-top-color: {P.L3}; }}
  .pillar-c4 {{ border-top-color: {P.C4}; }}
  .pillar-danger {{ border-top-color: {P.DANGER}; }}
  .pillar-num {{ font-family: ui-monospace, "SF Mono", Menlo, monospace; font-size: 11px; font-weight: 700; color: {P.MUTED}; }}
  .pillar h3 {{ font-size: 17.5px; font-weight: 700; color: {P.INK}; }}
  .pillar p {{ font-size: 13.2px; line-height: 1.46; color: {P.BODY}; }}
  .pillar ul {{ padding-left: 18px; font-size: 12.8px; line-height: 1.5; color: {P.BODY}; }}
  .code-chip {{
    margin-top: auto; font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11px; color: {P.MUTED}; background: {P.SUBTLE};
    border: 1px solid {P.RULE}; border-radius: 8px; padding: 6px 10px;
  }}

  /* Layers bar */
  .layers-bar {{ display: grid; grid-template-columns: repeat(5, 1fr); gap: 10px; }}
  .layer-box {{
    border-radius: 12px; padding: 10px 12px; border: 1px solid;
    display: flex; flex-direction: column; gap: 3px;
  }}
  .layer-box strong {{ font-size: 13px; }}
  .layer-box span {{ font-size: 11px; color: {P.BODY}; }}
  .lb-c4 {{ background: {P.C4_BG}; border-color: {P.C4_BORDER}; color: {P.C4}; }}
  .lb-l2 {{ background: {P.L2_BG}; border-color: {P.L2_BORDER}; color: {P.L2}; }}
  .lb-l1 {{ background: {P.L1_BG}; border-color: {P.L1_BORDER}; color: {P.L1}; }}
  .lb-l4 {{ background: {P.L4_BG}; border-color: {P.L4_BORDER}; color: {P.L4}; }}
  .lb-l3 {{ background: {P.L3_BG}; border-color: {P.L3_BORDER}; color: {P.L3}; }}
  .lb-danger {{ background: {P.DANGER_BG}; border-color: {P.DANGER_BORDER}; color: {P.DANGER}; }}

  /* Tables & lists */
  .mini-table {{ width: 100%; border-collapse: collapse; margin-top: 6px; font-size: 12.6px; }}
  .mini-table td {{ padding: 7px 6px; border-bottom: 1px solid {P.RULE}; vertical-align: middle; color: {P.BODY}; }}
  .mini-table tr:last-child td {{ border-bottom: none; }}
  .clean-list {{ list-style: none; display: flex; flex-direction: column; gap: 9px; margin-top: 6px; font-size: 13.2px; line-height: 1.44; color: {P.BODY}; }}
  .clean-list li {{ padding-left: 14px; position: relative; }}
  .clean-list li::before {{ content: "•"; position: absolute; left: 0; color: {P.MUTED}; font-weight: 700; }}

  /* Command block */
  .cmd-block {{
    margin-top: 10px; font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 12.4px; line-height: 1.54; color: #F5F5F4; white-space: pre-wrap;
  }}
  .cmd-block code {{ background: transparent; border: none; color: inherit; padding: 0; font-size: inherit; }}
</style>
</head>
<body>
{"".join(slides)}
</body>
</html>
"""


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def render_pdf_via_chrome(html_path: Path, pdf_path: Path) -> None:
    chrome_bin = find_chrome()
    cmd = [
        chrome_bin,
        "--headless=new",
        "--disable-gpu",
        "--no-sandbox",
        "--allow-file-access-from-files",
        "--no-pdf-header-footer",
        f"--print-to-pdf={pdf_path}",
        html_path.resolve().as_uri(),
    ]
    subprocess.run(cmd, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    assert pdf_path.exists() and pdf_path.stat().st_size > 10_000, "PDF was not generated"


def render_contact_sheet(pdf_path: Path, png_path: Path) -> None:
    tmp = ROOT / "tmp" / "pdfs"
    tmp.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory(dir=tmp) as folder:
        subprocess.run(
            ["pdftoppm", "-png", "-scale-to", "960", str(pdf_path), f"{folder}/slide"],
            check=True,
        )
        pages = [
            Image.open(p).convert("RGB")
            for p in sorted(Path(folder).glob("slide-*.png"))
        ]
        assert len(pages) == TOTAL_SLIDES, f"Expected {TOTAL_SLIDES} slides, got {len(pages)}"
        cols = 3
        rows = (len(pages) + cols - 1) // cols
        w, h = pages[0].size
        gap = 18
        sheet = Image.new("RGB", (cols * w + (cols + 1) * gap, rows * h + (rows + 1) * gap), P.RULE)
        for idx, img in enumerate(pages):
            r, c = divmod(idx, cols)
            sheet.paste(img, (gap + c * (w + gap), gap + r * (h + gap)))
        sheet.save(png_path)


def main() -> None:
    OUT_PDF.parent.mkdir(parents=True, exist_ok=True)
    tmp = ROOT / "tmp" / "pdfs"
    tmp.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory(dir=tmp) as folder:
        html_path = Path(folder) / "presentation.html"
        html_path.write_text(build_html(), encoding="utf-8")
        render_pdf_via_chrome(html_path, OUT_PDF)
    render_contact_sheet(OUT_PDF, OUT_PNG)
    print(f"Built {OUT_PDF.name}: {TOTAL_SLIDES} widescreen 16:9 slides ({HEAD_SHA})")


if __name__ == "__main__":
    main()

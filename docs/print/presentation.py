"""Build the 12-slide 16:9 Quiet Luxury flagship presentation PDF via Headless Chrome CDP."""

from __future__ import annotations

import base64
from html import escape
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
import time
import urllib.request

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
      <span class="brand-meta">v0.5.2 · {escape(HEAD_SHA)}</span>
    </div>
    <div class="eyebrow">{escape(eyebrow)}</div>
  </header>
  <div class="slide-title-wrap">
    <h1>{title}</h1>
    <p class="lead">{subtitle}</p>
  </div>
  <div class="slide-body">{body}</div>
  <footer class="slide-foot">
    <span>vernier · Quiet Luxury Sliding Desk &amp; RealityGraph</span>
    <span class="slide-num">{num:02d} / {TOTAL_SLIDES:02d}</span>
  </footer>
</section>
"""


def build_html() -> str:
    img_stream = img_data_uri("desk_stream_light.png")
    img_c4_deep = img_data_uri("desk_c4_deep_light.png")
    img_horizon_dark = img_data_uri("desk_horizon_dark.png")
    img_graph_horizon = img_data_uri("desk_graph_horizon_light.png")
    img_graph_layers = img_data_uri("desk_graph_layers_dark.png")
    img_c4_map = img_data_uri("desk_c4_map_light.png")

    slides: list[str] = []

    # Slide 1: Hero Title
    slides.append(f"""
<section class="slide slide-hero">
  <header class="slide-head">
    <div class="brand">
      <span class="brand-dot"></span>
      <span class="brand-name">Vernier</span>
      <span class="brand-meta">v0.5.2 · {escape(HEAD_SHA)} · {escape(HEAD_DATE)}</span>
    </div>
    <div class="eyebrow">ПРОДУКТОВАЯ И АРХИТЕКТУРНАЯ ПРЕЗЕНТАЦИЯ</div>
  </header>
  <div class="hero-grid">
    <div class="hero-left">
      <div class="pill-row">
        <span class="pill pill-c4">Sliding Desk · web/</span>
        <span class="pill pill-l2">OpenSpec + ADR</span>
        <span class="pill pill-l4">PostgreSQL 17 + Git</span>
      </div>
      <h1 class="hero-h1">От письма и сигнала<br/>до проверяемого слияния<br/>и графа реальности</h1>
      <p class="hero-lead">
        Локальная среда совместной работы человека и ИИ-агентов: явные гейты A0–A4,
        карантин внешних сообщений, двунаправленный RealityGraph и криптографически
        привязанная приёмка по версиям кода.
      </p>
      <div class="kpi-strip">
        <div class="kpi"><div class="kpi-val">4 · 24</div><div class="kpi-lbl">C4-конт. · комп.</div></div>
        <div class="kpi"><div class="kpi-val">6 · 300</div><div class="kpi-lbl">OpenSpec · сценариев</div></div>
        <div class="kpi"><div class="kpi-val">32</div><div class="kpi-lbl">ADR (2024–2026)</div></div>
        <div class="kpi"><div class="kpi-val">0</div><div class="kpi-lbl">внешних облаков</div></div>
      </div>
    </div>
    <div class="hero-shot-card">
      <div class="shot-chrome">
        <span class="dot"></span><span class="dot"></span><span class="dot"></span>
        <span class="shot-url">http://127.0.0.1:8791/ · Sliding Desk</span>
      </div>
      <img src="{img_stream}" alt="Sliding Desk" />
    </div>
  </div>
  <footer class="slide-foot">
    <span>{escape(HEAD_HUMAN)} · {escape(HEAD_SHA)}</span>
    <span class="slide-num">01 / {TOTAL_SLIDES:02d}</span>
  </footer>
</section>
""")

    # Slide 2: The Problem
    slides.append(slide_shell(
        2,
        "ПРОБЛЕМА   /   ПОЧЕМУ ОБЫЧНЫЕ ЧАТЫ С ИИ ЛОМАЮТСЯ",
        "Четыре разрыва в разработке с ИИ-агентами",
        "Исследования HCI/SE 2024–2026 (Buçinca, Shankar, Murphy) показывают: без структурных чекпоинтов скорость генерации оборачивается скрытым дрейфом.",
        """
<div class="grid-2x2">
  <div class="card card-accent-danger">
    <div class="card-tag tag-danger">01 · RUBBER-STAMPING</div>
    <h3>Слепое согласие с уверенным текстом</h3>
    <p>Гладкие пересказы агентов и плоские диффы провоцируют автоматическое «ОК» даже на ошибочных патчах и ослабленных тестах.</p>
  </div>
  <div class="card card-accent-l3">
    <div class="card-tag tag-l3">02 · CRITERIA DRIFT</div>
    <h3>Тихий дрейф критериев приёмки</h3>
    <p>Реальные требования уточняются во время ревью и в переписке коллег, но старые планы и коммиты не привязаны к версии критерия.</p>
  </div>
  <div class="card card-accent-l1">
    <div class="card-tag tag-l1">03 · UNTRUSTED INGRESS</div>
    <h3>Внешний шум и ненадёжные сигналы</h3>
    <p>Письма .eml, тикеты Jira и ответы других ИИ содержат смешение фактов, домыслов и скрытых prompt-инъекций.</p>
  </div>
  <div class="card card-accent-l2">
    <div class="card-tag tag-l2">04 · CONTEXT FRAGMENTATION</div>
    <h3>Потеря картины между сеансами</h3>
    <p>Код, ADR, OpenSpec, C4-границы и задачи живут в разных окнах: при входе через компонент или дифф невозможно увидеть весь контур.</p>
  </div>
</div>
""",
    ))

    # Slide 3: A0-A4 Cycle
    slides.append(slide_shell(
        3,
        "ЯДРО ПРОЦЕССА   /   ПОЛНОМОЧИЯ A0–A4",
        "Один прозрачный цикл: от предложения до git_proof",
        "Разработчик принимает только содержательные решения по точным версиям, а рутину и изоляцию берут на себя хуки, eval и Git.",
        """
<div class="flow-row">
  <div class="flow-step">
    <span class="badge badge-l1">A1</span>
    <h4>Уточнение</h4>
    <p>Короткий выбор варианта в Почте (2–8 опций). Закрывает вопрос, не открывая запись.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-l2">A2 · CP1</span>
    <h4>План OpenSpec</h4>
    <p>Критерии, разрешённые пути, C4 и ADR замораживаются по SHA-256 снимка.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-c4">A0 · Eval</span>
    <h4>Worktree + Eval</h4>
    <p>Исполнение под PreToolUse/AST-guard и read-only eval по tree_sha.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-l3">A2 / A3 · CP2</span>
    <h4>Приёмка частей</h4>
    <p>Независимые решения по R1/R2 и Scenario Evidence; риск контракта — A3.</p>
  </div>
  <div class="flow-arrow">→</div>
  <div class="flow-step">
    <span class="badge badge-l4">A4 · Git</span>
    <h4>Слияние + Proof</h4>
    <p>Бесконтактный 3-way git merge-tree, git_proof и обновление знаний.</p>
  </div>
</div>
<div class="bottom-callout-grid">
  <div class="callout callout-c4">
    <strong>Выборочный пересмотр (ADR-0002):</strong> при смене контракта R2 (<code>ORDER_RESPONSE</code> XML) в плане v2 ранее принятый независимый R1 (сборщик чанков Kafka в <code>common</code>) сохраняет свою приёмку.
  </div>
  <div class="callout callout-l4">
    <strong>Никакого обхода по таймауту:</strong> истечение <code>wait</code> не даёт разрешения писать; каждое решение привязано к ревизии <code>rev</code> и точному <code>SHA</code>.
  </div>
</div>
""",
    ))

    # Slide 4: Sliding Desk UI (Live Screenshot)
    slides.append(slide_shell(
        4,
        "ИНТЕРФЕЙС   /   SLIDING DESK (WEB/ · OKLCH QUIET LUXURY)",
        "Рабочий стол скользящих листов без боковой панели",
        "Вместо россыпи вкладок путь чтения раскладывается слева направо с нумерованными корешками и живыми кривыми DeskFlowLines.",
        f"""
<div class="split-visual">
  <div class="shot-frame">
    <img src="{img_stream}" alt="Sliding Desk Поток реальности" />
  </div>
  <div class="feature-stack">
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l1"></span>Три честных контура «Потока»</div>
      <p><strong>Ждут решения (A1–A4)</strong>, <strong>Внешние сигналы</strong> (карантин) и <strong>Недавно в main</strong> — архивный шум скрыт.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-c4"></span>Скользящие корешки и drag-and-reorder</div>
      <p>Каждый клик открывает лист справа от источника. Корешки <code>1..N</code> двигаются мышкой и показывают hover-peek.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l2"></span>Полные RU/EN хоткеи по e.code</div>
      <p><code>H</code> Поток, <code>O</code> Exposé, <code>G</code> Граф, <code>1..6</code> листы, <code>[ / ]</code> навигация, <code>T</code> тема; поиск — нативный macOS Spotlight (<code>⌃⌥Пробел</code> / <code>⌥⌘K</code>).</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-danger"></span>Единственный тревожный маркер ≠</div>
      <p>Спокойный Warm Alabaster / Obsidian Matte не утомляет глаза: терракотовый <code>≠</code> горит только при конфликте фактов.</p>
    </div>
  </div>
</div>
""",
    ))

    # Slide 5: External Signals & Claims (ADR-0013)
    slides.append(slide_shell(
        5,
        "ГРАНИЦА ДОВЕРИЯ   /   ADR-0013 (EXTERNAL INGRESS & CLAIMS)",
        "Карантин внешних сигналов и утверждения Claims",
        "Сообщения коллег (.eml, Jira, чаты) и чужих ИИ никогда не попадают рабочему агенту сырьём — человек проверяет их в три клика.",
        """
<div class="three-col">
  <div class="pillar pillar-l3">
    <div class="pillar-num">ШАГ 1</div>
    <h3>Карантин на входе</h3>
    <p><code>POST /api/ingest</code> и импорт <code>.eml</code> сохраняют provenance (<code>source</code>, <code>origin</code>, <code>trust_level: untrusted</code>), чистят невидимый Unicode и редуцируют секреты до записи в blob.</p>
    <div class="code-chip">message_provenance · fail-closed auth</div>
  </div>
  <div class="pillar pillar-c4">
    <div class="pillar-num">ШАГ 2</div>
    <h3>Выделение и SelectionToolbar</h3>
    <p>При выделении цитаты в письме появляются три действия без ручной разметки:</p>
    <ul>
      <li><strong>Проверить</strong> — сверка с кодом и OpenSpec</li>
      <li><strong>В план</strong> — <code>POST /api/claims</code> + <code>/draft</code></li>
      <li><strong>Оспорить</strong> — <code>POST /api/claims/{id}/evidence</code></li>
    </ul>
  </div>
  <div class="pillar pillar-danger">
    <div class="pillar-num">ШАГ 3</div>
    <h3>Опровержение ≠ и иммутабельность</h3>
    <p>Если утверждение противоречит реальному файлу или тесту, в Потоке, треде и графе загорается маркер <code>≠</code> со ссылкой на код. Триггеры PostgreSQL запрещают подмену истории.</p>
    <div class="code-chip">claim · claim_evidence · ≠ conflict</div>
  </div>
</div>
<div class="callout callout-subtle" style="margin-top: 16px;">
  <strong>Принцип «Три правила, три действия, ноль ручной разметки»:</strong> агент получает только утверждённые человеком черновики критериев с криптографическим <code>input_digest</code>.
</div>
""",
    ))

    # Slide 6: RealityGraph (ADR-0014)
    slides.append(slide_shell(
        6,
        "ГРАФОВОЕ ЯДРО   /   ADR-0014 (BIDIRECTIONAL REALITYGRAPH)",
        "Двунаправленный RealityGraph и Graph Firewall",
        "Чистый детерминированный граф в web/src/lib/reality-graph.ts объединяет C4, ADR, OpenSpec, задачи, диффы и Claims.",
        """
<div class="layers-bar">
  <div class="layer-box lb-c4"><strong>1. Boundary</strong><span>24 C4-компонента и контракты</span></div>
  <div class="layer-box lb-l2"><strong>2. Intent</strong><span>32 ADR · 6 OpenSpec (159 треб.)</span></div>
  <div class="layer-box lb-l1"><strong>3. Work</strong><span>Активные задачи VRN-N и планы</span></div>
  <div class="layer-box lb-l4"><strong>4. Proof</strong><span>Диффы, eval и git_proof</span></div>
  <div class="layer-box lb-l3"><strong>5. Signal</strong><span>Внешние сигналы и Claims</span></div>
</div>
<div class="grid-2" style="margin-top: 16px;">
  <div class="card">
    <div class="card-tag tag-c4">ЭПИСТЕМИЧЕСКИЕ УРОВНИ РЁБЕР</div>
    <table class="mini-table">
      <tr><td><span class="badge badge-danger">≠ Conflict</span></td><td><strong>1.0</strong></td><td>Опровергнутые Claims и расхождения Reflexion AST</td></tr>
      <tr><td><span class="badge badge-l4">✓ Verified</span></td><td><strong>0.9</strong></td><td>Подтверждённый AST, Scenario Evidence, git_proof</td></tr>
      <tr><td><span class="badge badge-l2">◇ Declared</span></td><td><strong>0.65</strong></td><td>architecture.yaml, frontmatter ADR и proposals</td></tr>
      <tr><td><span class="badge badge-muted">? Inferred</span></td><td><strong>0.25</strong></td><td>Текстовые упоминания (без 2-hop мостов)</td></tr>
    </table>
  </div>
  <div class="card">
    <div class="card-tag tag-danger">ЗАЩИТА ОТ ШУМА И УТЕЧЕК</div>
    <ul class="clean-list">
      <li><strong>Graph Firewall (2D IFC):</strong> строгий запрет 2-hop мостов через <code>untrusted</code> и <code>inferred</code> — внешний спам не может «отравить» выдачу.</li>
      <li><strong>Разрешённые 2-hop мосты:</strong> <code>Дифф → C4 → ADR</code>, <code>Дифф → C4 → OpenSpec</code>, <code>ADR → C4 ← Активная задача</code>.</li>
      <li><strong>Анти-хаб прунинг:</strong> обслуживающие задачи-агрегаторы демпфируются (×0.15), а 200+ закрытых задач сворачиваются в бакет <code>Архив</code>.</li>
      <li><strong>Честность без фейков:</strong> при 0 связях — честное пустое состояние, никогда не подставляется случайный <code>docs[0]</code>.</li>
    </ul>
  </div>
</div>
""",
    ))

    # Slide 7: Entry-Agnostic C4 & Anchor Pin (Live Screenshots)
    slides.append(slide_shell(
        7,
        "НАВИГАЦИЯ С ЛЮБОЙ ТОЧКИ   /   ADR-0015 (ENTRY-AGNOSTIC DESK)",
        "Вход архитектора (?open=c4:desk) и Закрепление Якоря",
        "Вне зависимости от точки входа (C4, ADR, OpenSpec или задача) правый рельс «Связи» (cap = 7) раскрывает недостающие слои.",
        f"""
<div class="dual-shots">
  <div class="shot-col">
    <div class="shot-frame">
      <img src="{img_c4_deep}" alt="C4NodeSheet и правый рельс Связи" />
    </div>
    <div class="shot-caption"><strong>?open=c4:desk (Light):</strong> лист компонента <code>C4NodeSheet</code>, честные контракты <code>✓ HTTP+SSE</code> / <code>✓ embed</code> / <code>✓ код</code> (0 расхождений) и 2-hop хвосты <code>→ model · gitcheck</code>.</div>
  </div>
  <div class="shot-col">
    <div class="shot-frame">
      <img src="{img_horizon_dark}" alt="Anchor Pin и Obsidian Dark" />
    </div>
    <div class="shot-caption"><strong>Obsidian Dark + Anchor Pin:</strong> при 7+ открытых листах Якорь <code>sheets[0]</code> никогда не вытесняется — промежуточные шаги сворачиваются в <code>⋯ +N</code>, а открытые листы помечены <code>← в пути (#1)</code>.</div>
  </div>
</div>
""",
    ))

    # Slide 8: Dual-Lens Graph (Live Screenshots)
    slides.append(slide_shell(
        8,
        "ОПТИЧЕСКИЙ ОТЪЕЗД   /   ДВУХЛИНЗОВЫЙ ГРАФ (G · TAB)",
        "«Горизонт стола» ↔ «Карта слоёв» по клавише Tab",
        "Граф показывает тот же самый RealityGraph без хаотичной силовой паутины: два детерминированных ракурса с Lit Desk Spine 1..N.",
        f"""
<div class="dual-shots">
  <div class="shot-col">
    <div class="shot-frame">
      <img src="{img_graph_horizon}" alt="Линза 1 Горизонт стола" />
    </div>
    <div class="shot-caption"><strong>Линза 1 · «Горизонт стола» (Light):</strong> слева ваш открытый путь <code>1..N</code>, в центре фокус, справа <code>1-hop ≡ Связи</code> и спокойный <code>2-hop</code> фон (≤20 узлов).</div>
  </div>
  <div class="shot-col">
    <div class="shot-frame">
      <img src="{img_graph_layers}" alt="Линза 2 Карта слоёв" />
    </div>
    <div class="shot-caption"><strong>Линза 2 · «Карта слоёв» (Dark):</strong> <code>C4 Компоненты → ADR → OpenSpec → Активные задачи</code>. Клик открывает лист, <code>Shift+Клик</code> добавляет в тропу без закрытия.</div>
  </div>
</div>
""",
    ))

    # Slide 9: Security, Hooks & Isolated Eval
    slides.append(slide_shell(
        9,
        "БЕЗОПАСНОСТЬ И КАЧЕСТВО   /   ADR-0006 · ADR-0008 · ADR-0011",
        "Монотонные хуки, AST-guard и изолированный eval",
        "Добровольной дисциплины агента недостаточно: каждая запись, shell-команда и сдача проходят детерминированный локальный контур.",
        """
<div class="grid-3">
  <div class="card card-accent-l3">
    <div class="card-tag tag-l3">5-СОБЫТИЙНЫЕ ХУКИ (VRN HOOK)</div>
    <h3>PreToolUse и Stop-gate</h3>
    <p><code>session_start</code>, <code>before_turn</code>, <code>pre_tool</code>, <code>post_tool</code>, <code>stop</code>. Shell-токенизатор проверяет команды до запуска; <code>co-edit tracker</code> фиксирует ручные правки по SHA-256.</p>
  </div>
  <div class="card card-accent-danger">
    <div class="card-tag tag-danger">ЗАЩИТА ДАННЫХ И ТЕСТОВ</div>
    <h3>gitleaks/v8, 2D IFC и AST-guard</h3>
    <p>Детектор секретов не допускает утечки сырых ключей; 2D IFC контролирует <code>Integrity × Confidentiality</code>; <code>gotreesitter</code> блокирует <code>t.Skip</code> и удаление ассертов без A3 waiver.</p>
  </div>
  <div class="card card-accent-l4">
    <div class="card-tag tag-l4">ИЗОЛИРОВАННЫЙ EVALUATOR</div>
    <h3>Read-Only Eval по tree_sha</h3>
    <p><code>internal/eval</code> создаёт временный detached worktree по точному <code>tree_sha</code>, прогоняет проверки, требует <code>dirty_after_eval == false</code> и выдаёт <code>evidence_sha256</code>.</p>
  </div>
</div>
<div class="callout callout-c4" style="margin-top: 16px;">
  <strong>Разделение CLI (ADR-0006):</strong> операторские команды (<code>vrn setup</code>, <code>init</code>, <code>doctor</code>, <code>hook</code>, <code>worktree audit</code>) изолированы от непривилегированного агентского входа <code>vrn agent</code>.
</div>
""",
    ))

    # Slide 10: Interactive C4 & Platform Architecture
    slides.append(slide_shell(
        10,
        "АРХИТЕКТУРА C4 И СТЕК   /   ЛОКАЛЬНЫЙ СТЕК · 0 ОБЛАКОВ",
        "Интерактивная карта C4 и локальная платформа Go + PG17",
        "Весь стек работает локально из одного набора Go-бинарников с встроенным React 19 UI и автономным гибридным поиском.",
        f"""
<div class="split-visual">
  <div class="shot-frame">
    <img src="{img_c4_map}" alt="Интерактивная 3-эшелонная SVG-карта C4" />
  </div>
  <div class="feature-stack">
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-c4"></span>4 контейнера · 24 C4-компонента</div>
      <p><strong>mailbox</strong> (<code>web/</code>, <code>macos</code>), <strong>cli</strong> (<code>vrn</code>, <code>agent</code>, <code>spec-catalog</code>, <code>security</code>, <code>eval</code>), <strong>server</strong> (<code>desk</code>, <code>coordinator</code>, <code>gitcheck</code>, <code>rag</code>, <code>research</code>, <code>jira</code>), <strong>postgres</strong> (<code>model</code>).</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l1"></span>Huma v2 OpenAPI 3.1 + Orval + SSE</div>
      <p>Строгий JSON-контракт с запретом неизвестных полей, автогенерация клиентских хуков и мгновенные обновления через <code>/api/events</code>.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l4"></span>Встроенный гибридный поиск PG17</div>
      <p><code>tsvector</code> (RU/EN) + <code>pg_trgm</code> + RRF + Okapi BM25 прямо в PostgreSQL 17 без внешних демонов и без утечки <code>private</code>-писем.</p>
    </div>
    <div class="mini-card">
      <div class="mini-title"><span class="dot-sm bg-l2"></span>Встраиваемый UI (//go:embed ui)</div>
      <p>Детерминированный хеш <code>X-VRN-UI-Version</code> уведомляет браузер о новой сборке без потери открытых листов.</p>
    </div>
  </div>
</div>
""",
    ))

    # Slide 11: Temporal Reality & Research Library
    slides.append(slide_shell(
        11,
        "ВРЕМЯ И НАУЧНЫЙ ФУНДАМЕНТ   /   ADR-0016 И DOCS/RESEARCH/",
        "Временная реальность и 8 исследовательских досье",
        "Архитектурные решения ADR-0008..0032 опираются на рецензируемые публикации 1994–2026 годов и честный разбор рисков во времени.",
        """
<div class="grid-2">
  <div class="card card-accent-l2">
    <div class="card-tag tag-l2">TEMPORAL REALITY (ADR-0016 · ROADMAP)</div>
    <h3>Семь механизмов защиты от старения</h3>
    <ul class="clean-list">
      <li><strong>Событийный дрейф (Event-Driven):</strong> реактивная перепроверка при коммите, а не слепой cron.</li>
      <li><strong>Path Aliases:</strong> стабильность ссылок при переименовании каталогов (<code>web-next/ → web/</code>).</li>
      <li><strong>Битемпоральные снимки <code>@sha</code>:</strong> воспроизведение состояния графа на момент принятия решения.</li>
      <li><strong>Collision Radar:</strong> раннее обнаружение пересечений между параллельными worktree.</li>
      <li><strong>Охлаждение конфликтов и ADR Compaction:</strong> защита от «усталости от тревог» на дистанции месяцев.</li>
    </ul>
  </div>
  <div class="card card-accent-c4">
    <div class="card-tag tag-c4">БИБЛИОТЕКА DOCS/RESEARCH/ (1994–2026)</div>
    <h3>Восемь исследовательских досье</h3>
    <ul class="clean-list">
      <li><strong>RealityGraph &amp; Provenance:</strong> Murphy (Reflexion), Gotel, Buneman, W3C PROV-DM, in-toto.</li>
      <li><strong>Ego-Centric &amp; Stratified Viz:</strong> Sugiyama, Shneiderman, van Ham (Degree-of-Interest).</li>
      <li><strong>Spatial Hypertext &amp; Sensemaking:</strong> Vannevar Bush (Memex), Marshall, Pirolli &amp; Card, Matuschak.</li>
      <li><strong>Human+AI Verification:</strong> Buçinca (CSCW '21 / CHI '25), Shankar (EvalGen UIST '24), Bansal.</li>
      <li><strong>Harness, Eval, IFC &amp; Coordinator:</strong> SWE-bench, Zep/Graphiti, CaMeL / FIDES 2D IFC, Progent, Magentic-UI.</li>
      <li><strong>Modularity &amp; Benchmark:</strong> Context Rot (ADR-0031), неглубокие домены и парный пилот.</li>
    </ul>
  </div>
</div>
""",
    ))

    # Slide 12: Quick Start & Resources
    slides.append(slide_shell(
        12,
        "СТАРТ И МАТЕРИАЛЫ   /   VERNIER",
        "Как запустить за 2 минуты и где читать подробнее",
        "Все бинарники, встроенный Sliding Desk, документация VitePress и печатные руководства живут в одном репозитории.",
        """
<div class="grid-2">
  <div class="card card-dark">
    <div class="card-tag tag-c4-dark">БЫСТРЫЙ ЗАПУСК ИЗ КОРНЯ РЕПОЗИТОРИЯ</div>
    <pre class="cmd-block"><code># 1. Собрать встроенный UI и бинарники Go
make web-build && make build

# 2. Проверить окружение и установить хуки/навыки
./bin/vrn doctor
./bin/vrn setup

# 3. Запустить локальный Sliding Desk (http://127.0.0.1:8791/)
./bin/vrn desk

# 4. Валидация OpenSpec и архитектуры C4
./bin/vrn agent spec validate
./bin/vrn agent arch check</code></pre>
  </div>
  <div class="card">
    <div class="card-tag tag-l2">КОМПЛЕКТ ДОКУМЕНТАЦИИ И PDF</div>
    <table class="mini-table">
      <tr><td><strong>Портал VitePress</strong></td><td>113 страниц · 24 C4 · 32 ADR · 6 OpenSpec (<code>make pages</code>)</td></tr>
      <tr><td><strong>vernier-presentation.pdf</strong></td><td>Эта 16:9 презентация v0.5.2 (12 слайдов)</td></tr>
      <tr><td><strong>vernier-work-context.pdf</strong></td><td>6 ландшафтных схем: C4, A0–A4, Claims, RealityGraph</td></tr>
      <tr><td><strong>vernier-atlas.pdf</strong></td><td>31 страница подробного практического руководства</td></tr>
      <tr><td><strong>vernier-data-model.pdf</strong></td><td>17 страниц: PostgreSQL 17, ядро <code>schema.sql</code> (16 таблиц, 8 views) и граф</td></tr>
      <tr><td><strong>docs/diagrams/atlas.html</strong></td><td>19 интерактивных схем рабочего цикла</td></tr>
    </table>
  </div>
</div>
""",
    ))

    return f"""<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8" />
<title>Vernier v0.5.2 — Презентация</title>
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
    padding: 32px 44px 26px 44px;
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
    padding-bottom: 12px;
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
  .slide-title-wrap {{ margin-top: 14px; margin-bottom: 14px; }}
  .slide-title-wrap h1 {{
    font-size: 32px; font-weight: 750; line-height: 1.15; letter-spacing: -0.028em; color: {P.INK};
  }}
  .lead {{
    margin-top: 6px; font-size: 15.5px; line-height: 1.4; color: {P.MUTED}; max-width: 1060px;
  }}
  .slide-body {{
    flex: 1; display: flex; flex-direction: column; justify-content: center; min-height: 0;
  }}
  .slide-foot {{
    display: flex; align-items: center; justify-content: space-between;
    padding-top: 10px; border-top: 1px solid {P.RULE};
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 10.5px; color: {P.MUTED};
  }}
  .slide-num {{ font-weight: 700; color: {P.INK}; }}

  /* Hero */
  .hero-grid {{
    flex: 1; display: grid; grid-template-columns: 1.02fr 1.08fr; gap: 30px; align-items: center;
  }}
  .pill-row {{ display: flex; gap: 8px; margin-bottom: 16px; flex-wrap: wrap; }}
  .pill {{
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11px; font-weight: 600; padding: 4px 10px; border-radius: 999px; border: 1px solid;
  }}
  .pill-c4 {{ background: {P.C4_BG}; color: {P.C4}; border-color: {P.C4_BORDER}; }}
  .pill-l2 {{ background: {P.L2_BG}; color: {P.L2}; border-color: {P.L2_BORDER}; }}
  .pill-l4 {{ background: {P.SUBTLE}; color: {P.INK}; border-color: {P.RULE_STRONG}; }}
  .hero-h1 {{
    font-size: 40px; font-weight: 800; line-height: 1.1; letter-spacing: -0.032em; color: {P.INK};
  }}
  .hero-lead {{
    margin-top: 16px; font-size: 15.5px; line-height: 1.5; color: {P.MUTED};
  }}
  .kpi-strip {{
    margin-top: 24px; display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px;
  }}
  .kpi {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 14px;
    padding: 12px 12px;
  }}
  .kpi-val {{ font-family: ui-monospace, "SF Mono", Menlo, monospace; font-size: 20px; font-weight: 750; color: {P.INK}; }}
  .kpi-lbl {{ font-size: 11px; color: {P.MUTED}; margin-top: 3px; }}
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
  .grid-2x2 {{ display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }}
  .grid-2 {{ display: grid; grid-template-columns: 1fr 1fr; gap: 18px; }}
  .grid-3 {{ display: grid; grid-template-columns: repeat(3, 1fr); gap: 16px; }}
  .card {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 16px;
    padding: 20px 22px; position: relative; overflow: hidden;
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
    font-size: 10.5px; font-weight: 700; letter-spacing: 0.06em; margin-bottom: 8px;
  }}
  .tag-danger {{ color: {P.DANGER}; }}
  .tag-l3 {{ color: {P.L3}; }}
  .tag-l1 {{ color: {P.L1}; }}
  .tag-l2 {{ color: {P.L2}; }}
  .tag-l4 {{ color: {P.L4}; }}
  .tag-c4 {{ color: {P.C4}; }}
  .tag-c4-dark {{ color: {P.OBSIDIAN_MUTED}; }}
  .card h3 {{ font-size: 19px; font-weight: 700; margin-bottom: 8px; color: {P.INK}; letter-spacing: -0.015em; }}
  .card-dark h3 {{ color: {P.PAPER}; }}
  .card p {{ font-size: 14px; line-height: 1.5; color: {P.BODY}; }}
  .card code, .callout code, .shot-caption code, .mini-card code, .pillar code, .clean-list code {{
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 12px; background: {P.SUBTLE}; border: 1px solid {P.RULE};
    padding: 1px 5px; border-radius: 5px; color: {P.INK};
  }}

  /* Flow row (Slide 3) */
  .flow-row {{
    display: flex; align-items: stretch; gap: 10px;
  }}
  .flow-step {{
    flex: 1; background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 16px;
    padding: 18px 16px; display: flex; flex-direction: column; gap: 8px;
  }}
  .flow-step h4 {{ font-size: 16px; font-weight: 700; color: {P.INK}; }}
  .flow-step p {{ font-size: 13px; line-height: 1.45; color: {P.BODY}; }}
  .flow-arrow {{
    display: flex; align-items: center; font-size: 20px; font-weight: 700; color: {P.MUTED};
  }}
  .badge {{
    display: inline-block; width: fit-content;
    font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11px; font-weight: 700; padding: 3px 8px; border-radius: 7px; border: 1px solid;
  }}
  .badge-l1 {{ background: {P.L1_BG}; color: {P.L1}; border-color: {P.L1_BORDER}; }}
  .badge-l2 {{ background: {P.L2_BG}; color: {P.L2}; border-color: {P.L2_BORDER}; }}
  .badge-l3 {{ background: {P.L3_BG}; color: {P.L3}; border-color: {P.L3_BORDER}; }}
  .badge-l4 {{ background: {P.L4_BG}; color: {P.L4}; border-color: {P.L4_BORDER}; }}
  .badge-c4 {{ background: {P.C4_BG}; color: {P.C4}; border-color: {P.C4_BORDER}; }}
  .badge-danger {{ background: {P.DANGER_BG}; color: {P.DANGER}; border-color: {P.DANGER_BORDER}; }}
  .badge-muted {{ background: {P.SUBTLE}; color: {P.MUTED}; border-color: {P.RULE_STRONG}; }}

  .bottom-callout-grid {{ display: grid; grid-template-columns: 1fr 1fr; gap: 16px; margin-top: 20px; }}
  .callout {{
    padding: 14px 18px; border-radius: 14px; font-size: 13.5px; line-height: 1.45; border: 1px solid;
  }}
  .callout-c4 {{ background: {P.SUBTLE}; border-color: {P.RULE_STRONG}; color: {P.INK}; }}
  .callout-l4 {{ background: {P.SUBTLE}; border-color: {P.RULE_STRONG}; color: {P.INK}; }}
  .callout-subtle {{ background: {P.PAPER}; border-color: {P.RULE_STRONG}; color: {P.BODY}; }}

  /* Split visual + screenshots */
  .split-visual {{
    display: grid; grid-template-columns: 1.42fr 0.88fr; gap: 22px; align-items: center;
  }}
  .shot-frame {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 16px;
    overflow: hidden; box-shadow: 0 14px 36px rgba(23, 22, 20, 0.08);
  }}
  .shot-frame img {{ display: block; width: 100%; height: auto; }}
  .feature-stack {{ display: flex; flex-direction: column; gap: 10px; }}
  .mini-card {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 13px;
    padding: 12px 14px;
  }}
  .mini-title {{
    display: flex; align-items: center; gap: 8px;
    font-size: 13.5px; font-weight: 700; color: {P.INK}; margin-bottom: 4px;
  }}
  .mini-card p {{ font-size: 12.5px; line-height: 1.42; color: {P.BODY}; }}
  .dot-sm {{ width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; }}
  .bg-l1 {{ background: {P.L1}; }}
  .bg-l2 {{ background: {P.L2}; }}
  .bg-l4 {{ background: {P.L4}; }}
  .bg-c4 {{ background: {P.C4}; }}
  .bg-danger {{ background: {P.DANGER}; }}

  /* Dual shots */
  .dual-shots {{ display: grid; grid-template-columns: 1fr 1fr; gap: 20px; align-items: start; }}
  .shot-col {{ display: flex; flex-direction: column; gap: 10px; }}
  .shot-caption {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 12px;
    padding: 10px 14px; font-size: 12.5px; line-height: 1.42; color: {P.BODY};
  }}

  /* Pillars (Slide 5) */
  .three-col {{ display: grid; grid-template-columns: repeat(3, 1fr); gap: 16px; }}
  .pillar {{
    background: {P.PAPER}; border: 1px solid {P.RULE_STRONG}; border-radius: 16px;
    padding: 20px 20px; display: flex; flex-direction: column; gap: 10px;
    border-top: 4px solid {P.RULE_STRONG};
  }}
  .pillar-l3 {{ border-top-color: {P.L3}; }}
  .pillar-c4 {{ border-top-color: {P.C4}; }}
  .pillar-danger {{ border-top-color: {P.DANGER}; }}
  .pillar-num {{ font-family: ui-monospace, "SF Mono", Menlo, monospace; font-size: 11px; font-weight: 700; color: {P.MUTED}; }}
  .pillar h3 {{ font-size: 18px; font-weight: 700; color: {P.INK}; }}
  .pillar p {{ font-size: 13.5px; line-height: 1.48; color: {P.BODY}; }}
  .pillar ul {{ padding-left: 18px; font-size: 13px; line-height: 1.55; color: {P.BODY}; }}
  .code-chip {{
    margin-top: auto; font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 11px; color: {P.MUTED}; background: {P.SUBTLE};
    border: 1px solid {P.RULE}; border-radius: 8px; padding: 6px 10px;
  }}

  /* Layers bar (Slide 6) */
  .layers-bar {{ display: grid; grid-template-columns: repeat(5, 1fr); gap: 10px; }}
  .layer-box {{
    border-radius: 13px; padding: 12px 14px; border: 1px solid;
    display: flex; flex-direction: column; gap: 3px;
  }}
  .layer-box strong {{ font-size: 13.5px; }}
  .layer-box span {{ font-size: 11.5px; color: {P.BODY}; }}
  .lb-c4 {{ background: {P.C4_BG}; border-color: {P.C4_BORDER}; color: {P.C4}; }}
  .lb-l2 {{ background: {P.L2_BG}; border-color: {P.L2_BORDER}; color: {P.L2}; }}
  .lb-l1 {{ background: {P.L1_BG}; border-color: {P.L1_BORDER}; color: {P.L1}; }}
  .lb-l4 {{ background: {P.L4_BG}; border-color: {P.L4_BORDER}; color: {P.L4}; }}
  .lb-l3 {{ background: {P.L3_BG}; border-color: {P.L3_BORDER}; color: {P.L3}; }}

  /* Tables & lists */
  .mini-table {{ width: 100%; border-collapse: collapse; margin-top: 6px; font-size: 13px; }}
  .mini-table td {{ padding: 8px 6px; border-bottom: 1px solid {P.RULE}; vertical-align: middle; color: {P.BODY}; }}
  .mini-table tr:last-child td {{ border-bottom: none; }}
  .clean-list {{ list-style: none; display: flex; flex-direction: column; gap: 9px; margin-top: 6px; font-size: 13.2px; line-height: 1.44; color: {P.BODY}; }}
  .clean-list li {{ padding-left: 14px; position: relative; }}
  .clean-list li::before {{ content: "•"; position: absolute; left: 0; color: {P.MUTED}; font-weight: 700; }}

  /* Command block */
  .cmd-block {{
    margin-top: 10px; font-family: ui-monospace, "SF Mono", Menlo, monospace;
    font-size: 13px; line-height: 1.6; color: #F5F5F4; white-space: pre-wrap;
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
    # Use Chrome headless --print-to-pdf (native, deterministic, zero WS dependency!)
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

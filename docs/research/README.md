# Исследовательская библиотека Vernier

Архитектурные решения Vernier ([ADR-0008](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)–[ADR-0032](../adr/ADR-0032-acp-transport-and-coordinator-client.md)) опираются не только на внутренние замеры репозитория, но и на проверяемую базу работ по программной инженерии, визуализации графов, пространственному гипертексту, HCI-верификации, контролю информационных потоков (IFC) и безопасности проактивных агентных координаторов.

Эта библиотека систематизирует первоисточники, отделяя устоявшиеся рецензируемые результаты от свежих препринтов и отраслевых отчётов, и фиксирует границы применимости каждой идеи в контексте локального SDD-харнесса.

## Карта досье

| Досье | Охват ADR | Инженерный вопрос |
|---|---|---|
| [Граф реальности, Reflexion и provenance](reality-graph-reflexion-and-provenance.md) | [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) | Как свести C4, AST-расхождения, би-темпоральные утверждения и 2D-IFC в единый двунаправленный граф без ложной полноты и шума хабов |
| [Эго-центрическая и слоистая визуализация графов](ego-centric-and-stratified-graph-viz.md) | [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015](../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md) | Почему force-directed «клубок» ломает навигацию на сотнях задач и как «Горизонт стола» + «Карта слоёв» удерживают когнитивный бюджет |
| [Пространственный гипертекст, маршруты и sensemaking](spatial-hypertext-trails-and-sensemaking.md) | [ADR-0015](../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md) | Как поддержать вход с любой вершины графа, постепенную формализацию и пространственную память без амнезии точки входа |
| [Верификация «человек + ИИ» и дрейф критериев](human-ai-verification-and-criteria-drift.md) | [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) | Почему прозаические объяснения LLM провоцируют слепое одобрение и как переводить замечания ревью в детерминированные проверки |
| [Фундамент харнесса: оценка, память и IFC](harness-eval-memory-and-ifc-foundations.md) | [ADR-0008](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)–[ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) | Как защитить SDD-контур от reward hacking, деградации длинного контекста и непрямых prompt injection |
| [Безопасность координатора и проактивные агенты](coordinator-security-and-proactive-agents.md) | [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md) | Как построить проактивного Chief of Staff и Quarantined Intake Spoke (`0 тулов`, Map-Reduce) на базе CaMeL, FIDES, Design Patterns, Progent/IsolateGPT, Magentic-UI и Proactive Agent |
| [Модульность, Context Rot и архитектура для агентов](modularity-context-rot-and-agent-codebases.md) | [ADR-0025](../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0031](../adr/ADR-0031-desk-package-boundaries.md) | Где декомпозиция объективно снижает ошибки AI-агентов, где фрагментация вредит (multi-hop penalty), и как сочетать неглубокие домены с визуальными проекциями |

## Связь с внутренними эмпирическими отчётами

- [Парный пилот процесса разработки с Vernier](workflow-benchmark.md) — задания, правила измерения и воспроизводимый демонстрационный отчёт.

Корневой каталог `research/` содержит первичные замеры по истории прежнего CTX (`sdd-harness`) и рабочим протоколам команды:

- [Зачем связывать OpenSpec, ADR и C4](../../research/openspec-adr-c4.md) — проверка трассировки, слияния спецификаций и цены освоения C4/ADR.
- [Сводка анализа прежнего CTX](../../research/findings.md) — эмпирические наблюдения по архиву изменений.
- [Рабочий процесс](../../research/workflow.md) и [анализ тредов](../../research/threads.md) — источники требований к почтовому протоколу и эскалациям L1–L4.

## Шкала доказательности источников

Внутри каждого досье источники явно маркируются по уровню зрелости, чтобы не смешивать проверенные модели с ранними гипотезами:

- **Рецензируемая классика и стандарты** — статьи в ведущих журналах/конференциях (IEEE TSE, IEEE TVCG, ACM CHI/CSCW/UIST/ICFP/SIGIR/SOSP/CCS/TOIS, TACL, NeurIPS, NDSS, ICML, ACL) и спецификации W3C.
- **Свежие препринты и отраслевые отчёты (2025–2026)** — arXiv-препринты и инженерные бенчмарки, помеченные явно как *препринт* или *отраслевой отчёт*. Они задают ориентиры для угроз нового поколения (agentic prompt injection, reward hacking, context rot), но требуют повторной локальной валидации на тестах Vernier.

```mermaid
flowchart LR
    R1["Рецензируемые основы и W3C"] --> D["Досье docs/research/"]
    R2["Свежие препринты 2025-2026"] --> D
    R3["Локальные замеры research/"] --> D
    D --> A["ADR-0008 .. ADR-0032"]
    A --> C["OpenSpec, тесты и инварианты Vernier"]
```

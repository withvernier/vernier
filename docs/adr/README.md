# Архитектурные решения Vernier

Номера действуют в пределах репозитория. Совпадение номера с другой системой не означает преемственности решения. Статус proposed отмечает предложенное обоснование. Приёмка реализации задачи сама по себе не переводит запись в accepted. Всего в реестре 29 ADR: 13 `accepted` (`ADR-0001..ADR-0007`, `ADR-0015`, `ADR-0017`, `ADR-0018`, `ADR-0020`, `ADR-0028`, `ADR-0029`) и 16 `proposed` (`ADR-0008..ADR-0014`, `ADR-0016`, `ADR-0019`, `ADR-0021..ADR-0027`).

| Решение | Статус | Какой вопрос закрывает |
|---|---|---|
| [ADR-0001](ADR-0001-git-and-decisions.md) | `accepted` | Почему приёмка и включение в Git проверяются раздельно |
| [ADR-0002](ADR-0002-part-review.md) | `accepted` | Как сохранить принятую часть при пересмотре соседней |
| [ADR-0003](ADR-0003-worktree-boundary.md) | `accepted` | Кто останавливает запись и что гарантирует сервер |
| [ADR-0004](ADR-0004-inbox-recovery.md) | `accepted` | Как возобновить работу без потери полученных ответов |
| [ADR-0005](ADR-0005-versioned-contracts.md) | `accepted` | Как доказать совпадение требований в письме и коммите |
| [ADR-0006](ADR-0006-hooks-and-cli-split.md) | `accepted` | Контур хуков безопасности, AST-guard и разделение `ctx` / `ctx agent` |
| [ADR-0007](ADR-0007-contactless-merge-and-sync.md) | `accepted` | Бесконтактное 3-way слияние, `updateCheckout` и `merge-sync` |
| [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md) | `proposed` | Изолированный Evaluator по `tree_sha`, Spec-Driven PBT и RETRACE против reward hacking |
| [ADR-0009](ADR-0009-spec-traceability-ambiguity-and-decay.md) | `proposed` | Иерархическая трассировка `REQ-*`/`SCN-*`, L1-линтер неоднозначностей и анти-decay |
| [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md) | `proposed` | Effective Context Budget, Context-Folding, Provenance-память и би-темпоральный граф |
| [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) | `proposed` | Двумерный IFC (`integrity × confidentiality`), монотонное `PreToolUse` и карантинные spokes |
| [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md) | `proposed` | Risk-Proportional Decision Cockpit: калибровка доверия L0–L4 и захват criteria drift |
| [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md) | `proposed` | Как принимать внешние письма и сообщения AI, не отравляя контекст и не теряя противоречия |
| [ADR-0014](ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) | `proposed` | Единый двунаправленный граф реальности (`RealityGraph`), эпистемические уровни рёбер и анти-хаб прунинг |
| [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md) | `accepted` | Вход с любой вершины графа, прогрессивная полнота в Sliding Desk, интерактивный C4 и двухлинзовый граф (`G`) |
| [ADR-0016](ADR-0016-temporal-reality-drift-and-collision-radar.md) | `proposed` | Временная модель графа: событийный дрейф, эволюция имён, охлаждение `≠`, compaction и радар коллизий |
| [ADR-0017](ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md) | `accepted` | Настоящий догфудинг (`agy` protojson и Git-хуки), операторский `ctx pair` и внеполосный наблюдатель `main` |
| [ADR-0018](ADR-0018-vernier-rebrand.md) | `accepted` | Полный жёсткий ребрендинг системы в Vernier (`vrn`, `vrn-desk`, `VRN-N`, `X-VRN-*`, `~/.vernier`) без legacy-алиасов |
| [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md) | `proposed` | Zero-config запуск `vrn demo` / `vrn-desk` с 4-уровневым резолвером и верифицированным кэшем PostgreSQL 17 |
| [ADR-0020](ADR-0020-macos-desktop-app-and-dmg.md) | `accepted` | Единое нативное приложение macOS (`Vernier.app`), упаковка в `.dmg` с переносимым PG17 и быстрый контур `macos-sync` |
| [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md) | `proposed` | Трёхконтурная архитектура Агента-Координатора (Chief of Staff), Quarantined Intake Spoke (0 тулов), Event Coalescer и Action Cards |
| [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md) | `proposed` | Полиглотный AST-движок на `gotreesitter` (Java 21 / Spring, Swift, TS/JS, Kotlin, Python, Rust) и 5-компонентная C4-декомпозиция UI |
| [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md) | `proposed` | Crash-Only устойчивость, телеметрия `skill_sha`, честный friction без Goodhart-гейминга, карантинный `research` и полиглотный `vrn agent code` |
| [ADR-0024](ADR-0024-agent-dx-and-risk-proportional-autonomy.md) | `proposed` | Agent DX без иллюзий, устранение Harness Tax (W1–W3), ускорение PG17 и регулятор автономии Autonomy Dial (LOA 5–7) |
| [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md) | `proposed` | Философия ремесла Vernier: «Без иллюзий», честность формы, тишина интерфейса (Quiet Precision) и нулевой театр безопасности |
| [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md) | `proposed` | Встроенный гибридный RAG в PostgreSQL 17 заменяет внешний OpenViking SDK и CTX Hub (двухэтапное удаление) |
| [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md) | `proposed` | Открытый мир верификации: честная наблюдаемость (`observed/not_observed/unknown`), применимость доказательств и разделение Discovery и Delivery |
| [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md) | `accepted` | Двухуровневая матрица локализации (EN/RU + Tier 2), стабильность машинных полей API и мультиязычный портал VitePress |
| [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) | `accepted` | Разделение шкал L0-L2 и A0-A4, единый Control Level (A0/A1/A2/A4), инвариант A3 и делегирование решений Chief Coordinator с override и калибровкой доверия |

## Когда создавать запись

Нужна новая ADR, если решение затрагивает несколько компонентов или меняет границу полномочий, источник истины, модель хранения либо совместимость. Уточнение формулировки в одном письме само по себе этого не требует.

Добавьте обычный файл ADR-NNNN-slug.md по образцу [ADR-0005](ADR-0005-versioned-contracts.md). Укажите статус, компоненты из [манифеста](../../openspec/architecture.yaml) и возможности из [OpenSpec](../../openspec/README.md). Опишите контекст, варианты, выбранный подход, последствия и способ проверки.

Чтобы изменить принятое решение, свяжите новую запись со старой ссылками в тексте. Зафиксируйте решение владельца и обновите статусы в отдельном согласованном изменении. Не удаляйте старый документ. Для чтения доступны `vrn agent adr list`, `vrn agent adr show ADR-0003` и `vrn agent arch trace ADR-0003`.

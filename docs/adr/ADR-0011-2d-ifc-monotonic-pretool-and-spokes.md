---
status: accepted
affects_c4: [security, agent, desk, desk-orchestration, desk-transaction, coordinator, ui-api, ui-desk]
capabilities: [worktree-git, context-sources, work-review]
---

# ADR-0011: Двумерный IFC (Integrity × Confidentiality), монотонное сужение PreToolUse и карантинные spokes

> **Статус реализации и уточнение (v0.5.x):**
> - Заголовок `X-CTX-Actor` переименован в `X-VRN-Actor` ([ADR-0018](ADR-0018-vernier-rebrand.md)), гейты `L3`/`L4` — в `A3`/`A4` ([ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)); карантинный `IntakeSpoke` (0 тулов) реализован в [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md).
> - **Отложено / не внедрено:** отдельные 2D-метки (`integrity × confidentiality`) непосредственно на таблице `work_run`, узкий `endorse_run` по `content_hash` и CI-метрики AgentDojo (*Benign Utility*, *Utility Under Attack*, *Targeted ASR*).

## Контекст

Современные бенчмарки и системные работы по безопасности агентов (CaMeL 2025, FIDES 2025, IsolateGPT NDSS 2025, Progent 2025, RTBAS 2025, MiniScope 2025, AgentDojo NeurIPS 2024, SecAlign CCS 2025) доказывают, что alignment самой модели не гарантирует 0% атак prompt injection (ASR до 15–48% без системного контура). Бинарный флаг `taint_run` смешивает две разные угрозы — потерю целостности (чтение недоверенных внешних входов) и утечку конфиденциальности (чтение `private`-зоны) — а глобальное снятие taint со всего контекста рана оставляет активной ранее прочитанную инъекцию.

## Решение

1. **Двумерная решётка меток (`integrity` × `confidentiality`):** метаданные запуска и артефактов раздельно отслеживают `integrity` (`trusted` | `untrusted`) и `confidentiality` (`public` | `private`). Чтение внешних `.eml`, тикетов и ненадёжных `derived`-входов понижает `integrity` (блокируя мутацию `confirmed` и выполнение опасных команд); чтение `private`-зоны и секретов повышает `confidentiality` (блокируя внешние сетевые синки и экспорт `/api/sync/snapshot`).
2. **Монотонное сужение политик `PreToolUse` (Progent):** на старте запуска из утверждённого плана вычисляется разрешённый scope инструментов, путей и аргументов. В течение рана политика может только *сужаться* (например, при получении `untrusted` taint); любая попытка расширения прав требует явной эскалации L3/L4 к человеку. Все атрибуты `X-CTX-Actor`, `AssessRisk` и `taint` вычисляются строго out-of-band сервером и хуками — агент не может понизить риск или снять taint самостоятельно.
3. **Узко-типизированный `endorse_run` и карантинные spokes:** `endorse_run` выполняется только актором `operator`/`human` и подтверждает *конкретный артефакт/дифф по content-hash* (с показом минимальной цепочки taint-происхождения в Почте), а не снимает taint со всей истории диалога. Разбор недоверенных внешних входов выполняется в карантинном read-only spoke без прав записи в `confirmed` и без внешних синков.
4. **Task-scoped гранты и CI-оценка политик:** для снижения усталости от подтверждений (MiniScope) выдаются иерархические ограниченные по задаче и времени разрешения, автоматически сужаемые при taint. Правила `PreToolUse` и `AssessRisk` проверяются регрессией по тройке метрик AgentDojo: *Benign Utility*, *Utility Under Attack*, *Targeted ASR*.

## Альтернативы и последствия

Полагаться только на системный промпт или бинарный `taint_run` с глобальным сбросом проще, но оставляет канал для отложенного control-flow hijacking и скрытой эксфильтрации `private`-данных. Двумерные метки и узкий endorse требуют явной передачи хеша подтверждаемого артефакта в API и UI Почты, но не ломают текущие маршруты `X-CTX-Actor` и `taint_run`/`endorse_run`.

## Проверка

[Тесты актора](../../internal/desk/orchestration/intake/actor_test.go), [taint](../../internal/desk/transaction/taint_test.go), [зон/receiveID](../../internal/desk/orchestration/intake/zones_test.go), [hook binding](../../internal/desk/orchestration/integration/api_hook_test.go) и [PreToolUse](../../internal/agentcli/hook_test.go) проверяют fail-closed `403`, изоляцию `private` и запрет опасных операций.

**Прогресс:** подключены `EvaluatePreToolPolicy` и `GET /api/hook/binding` (fail-closed в worktree), `ErrTaintBlocked` → HTTP `403`, липкий taint через `stop`/`start`/`handoff`, защита `/api/zones`, `receiveID`, `operator.token` и `connector.token`, а карантинный `IntakeSpoke` реализован в [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md). Отложено / не внедрено: 2D-метки на `work_run`, узкий `endorse_run` по `content_hash` и метрики AgentDojo.

## Исследовательские основания

Подробный разбор см. в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md).

- Bell, D. E., & LaPadula, L. J. (1973), Biba, K. J. (1977), Denning, D. E. (1976, DOI: [10.1145/360051.360056](https://doi.org/10.1145/360051.360056)) и Myers, A. C., & Liskov, B. (SOSP 1997, DOI: [10.1145/268998.266669](https://doi.org/10.1145/268998.266669)) — формальная решётка двумерного IFC (`integrity × confidentiality`) и *endorsement*.
- Debenedetti, E., et al. (2024). *AgentDojo: A Dynamic Environment to Evaluate Prompt Injection Attacks and Defenses for LLM Agents*. NeurIPS 2024. [arXiv:2406.13352](https://arxiv.org/abs/2406.13352).
- Wu, Y., et al. (2025). *IsolateGPT: An Execution Isolation Architecture for LLM-Based Agentic Systems*. NDSS 2025. DOI: [10.14722/ndss.2025.241131](https://dx.doi.org/10.14722/ndss.2025.241131).
- Chen, S., et al. (2025). *SecAlign: Defending Against Prompt Injection with Preference Optimization*. ACM CCS 2025. DOI: [10.1145/3719027.3744836](https://doi.org/10.1145/3719027.3744836).
- Системные препринты 2025 года: *CaMeL* ([arXiv:2503.18813](https://arxiv.org/abs/2503.18813)), *Progent* ([arXiv:2504.11703](https://arxiv.org/abs/2504.11703)) и *FIDES* ([arXiv:2505.23643](https://arxiv.org/abs/2505.23643)) — разделение control/data flow и монотонное сужение привилегий.

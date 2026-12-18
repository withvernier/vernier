# Безопасность Агента-Координатора, изоляция потоков и проактивные интерфейсы

**Практический инженерный вопрос.** Как построить проактивного LLM-координатора, который разбирает внешние письма и поток событий проекта, планирует параллельную работу воркеров и предлагает развилки разработчику — и при этом **архитектурно не поддаётся непрямому prompt injection**, не страдает от деградации длинных сессий и не провоцирует усталость от подтверждений (*alert fatigue*)?

**Главный вывод.** Трёхконтурная архитектура Агента-Координатора Vernier ([ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)) синтезирует шесть взаимодополняющих направлений исследований 2023–2025 гг.: (1) **разделение data plane и control plane** — паттерн *Dual LLM* (Willison, 2023), *CaMeL* (Debenedetti et al., 2025) и системный каталог *Design Patterns for Securing LLM Agents* (Beurer-Kellner et al., 2025) доказывают, что защита от prompt injection требует не «более строгого системного промпта», а структурного разделения карантинного обработчика без инструментов (`0 тулов`, Map-Reduce) и привилегированного планировщика; (2) **формальный контроль потоков и привилегий** — *FIDES* (Costa et al., 2025), *Progent* (Shi et al., 2025) и *IsolateGPT* (Wu et al., NDSS 2025) задают распространение меток `integrity × confidentiality`, монотонное ограничение набора инструментов и изоляцию исполнения между агентами; (3) **ко-планирование и проактивная тишина** — *Magentic-UI* (Mozannar et al., 2025) и *Proactive Agent* (Lu et al., 2024/2025) показывают, что проактивный агент приносит пользу только тогда, когда умеет молчать в рамках бюджета вмешательств и общается с человеком через редактируемые Action Cards с проверкой актуальности состояния, а не через поток навязчивых чатов.

## Сводка исследований и проекция на Vernier

| Исследование / Стандарт | Ключевой результат | Проекция на Vernier |
|---|---|---|
| Willison (2023) *(инженерный паттерн — Dual LLM)*; Debenedetti et al. (2025) *(препринт — CaMeL)* | Полное отделение **Quarantined LLM** (обрабатывает недоверенные данные без доступа к инструментам) от **Privileged LLM** (управляет control flow через структурированные переменные с провенансом) устраняет класс атак перехвата потока управления из внешних текстов. | [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md): **Контур 1 (`Quarantined Intake Spoke`)** запускается строго с `0 тулов`, выдаёт только схемно-валидированный `IntakeBrief`, а **Контур 2 (`Chief Coordinator`)** физически не видит сырых `.eml` и недоверенных тел писем. |
| Beurer-Kellner et al. (2025) *(препринт — Design Patterns for Securing LLM Agents)* | Систематизация шести архитектурных паттернов защиты LLM-агентов (*Action-Selector*, *Plan-Then-Execute*, *LLM Map-Reduce*, *Dual LLM*, *Code-Then-Execute*, *Context-Minimization*) с анализом компромисса между универсальностью и доказуемой стойкостью. | [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md): прямое применение **LLM Map-Reduce** (`<= 8 KiB` на чанк -> `IntakeBrief <= 4 KiB`), **Dual LLM** (Контур 1 vs Контур 2), **Context-Minimization** (`CoordinatorTurnPacket <= 16 KiB` + `Per-Turn CLI Resume`) и **Action-Selector** (6 закрытых типов Action Cards). |
| Costa et al. (2025) *(препринт — FIDES)* | Распространение двумерных меток **Information-Flow Control (`integrity × confidentiality`)** через переменные и вызовы агента с детерминированными политиками поверх доверенной среды исполнения предотвращает как утечку секретов, так и несанкционированное повышение доверия. | [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md): сервер фиксирует `integrity = untrusted` на выходе Контура 1 и наследует `confidentiality = private` (исключая приватные записи из агентских проекций и `CoordinatorTurnPacket`). |
| Wu et al., NDSS 2025 *(рецензируемая работа — IsolateGPT)*; Shi et al. (2025) *(препринт — Progent)* | *IsolateGPT* вводит hub-and-spoke изоляцию исполнения разнородных приложений/агентов; *Progent* формулирует программируемый контроль привилегий на уровне инструментов и аргументов с монотонным сужением области действия. | [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md): Chief работает под `X-VRN-Actor: agent` только с read-only `vrn agent` (без токенов и записи в Git), а воркеры Контура 3 изолированы в отдельных `worktree` и process groups (`-pgid`) с монотонным сужением путей `PreToolUse` и волн `wave`. |
| Mozannar et al. (2025) *(препринт — Magentic-UI)* | Архитектура человеко-ориентированного агентного интерфейса строится вокруг **co-planning** (редактируемые планы), **action guards** (подтверждение необратимых шагов) и прозрачной наблюдаемости исполнения, а не «чёрного ящика» автономии. | [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md): **Action Cards** с действиями `accept` / `edit` / `reject`, обязательным полем `foil` для высоких рисков, проверкой `expected_state_digest` (`409 Conflict`) и запретом обхода гейтов L1–L4. |
| Lu et al. (2024/2025) *(препринт — Proactive Agent)* | Проактивная помощь эффективна только при явной модели **когда молчать** (*silence / non-intrusion*): без калибровки порога вмешательств частота ложных срабатываний быстро разрушает доверие пользователя к ассистенту. | [ADR-0021](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md): **Event Coalescer** (`P0..P3`, адаптивный дебаунс `3000 ms`), дедупликация по `dedupe_key`, подавление холостых ходов при неизменном `state_digest` и целевой **Intervention Budget (`10–18%`)**. |

## Как 6 направлений складываются в три контура Vernier

Ни одна из методик по отдельности не закрывает всю поверхность рисков координатора: *CaMeL* и *FIDES* защищают поток данных, *Progent* и *IsolateGPT* ограничивают исполнение, а *Magentic-UI* и *Proactive Agent* удерживают качество человеческого контроля. В Vernier они разнесены по трём последовательным контурам:

```mermaid
flowchart TB
    subgraph S1["1. CaMeL + FIDES + Map-Reduce"]
        C1["Контур 1: Intake Spoke (0 тулов)"]
    end

    subgraph S2["2. Proactive Agent + Magentic-UI + Progent"]
        COAL["Event Coalescer (Budget 10-18%)"] --> C2["Chief (Per-Turn Resume)"]
        C2 --> AC["Action Cards (accept / edit + foil)"]
    end

    subgraph S3["3. IsolateGPT + Progent + MWIS"]
        C3["Контур 3: MWIS + Supervisor (-pgid)"]
    end

    C1 -->|"IntakeBrief (public)"| COAL
    AC -->|"expected_state_digest"| C3
```

## Разбор ключевых оснований

### 1. Разделение Control Plane / Data Plane: Dual LLM, CaMeL и Design Patterns

Идея **Dual LLM** (Simon Willison, 2023) и её системная формализация в **CaMeL** (Debenedetti et al., 2025, [arXiv:2503.18813](https://arxiv.org/abs/2503.18813)) исходят из того, что языковая модель не умеет надёжно отличать системную инструкцию от данных в одном потоке токенов — особенно при адаптивных непрямых атаках, показанных в *AgentDojo* (NeurIPS 2024, [arXiv:2406.13352](https://arxiv.org/abs/2406.13352)).

Работа **Design Patterns for Securing LLM Agents** (Beurer-Kellner et al., 2025, [arXiv:2506.08837](https://arxiv.org/abs/2506.08837)) систематизировала архитектурные шаблоны, позволяющие строить стойких агентов без ожидания «неуязвимой LLM». Vernier 2.0 комбинирует сразу четыре из них:
- **LLM Map-Reduce:** длинный внешний документ (`.eml`, переписка Jira) режется на чанки `<= 8 KiB`, каждый из которых разбирается изолированным вызовом без инструментов в строго типизированный `ChunkExtract`, после чего сервер детерминированно сворачивает их в `IntakeBrief <= 4 KiB`.
- **Dual LLM:** Контур 1 не имеет инструментов (`0 тулов`), а Контур 2 (Chief Coordinator) получает только прошедшие JSON Schema и `security.AuditText` сводки.
- **Context-Minimization:** перед каждым ходом сервер синтезирует компактный `CoordinatorTurnPacket <= 16 KiB` вместо накопления бесконечной истории чата; между ходами сохраняется `cli_session_id` с принудительной свёрткой (*session compaction*) на лимите ходов.
- **Action-Selector:** Chief не генерирует произвольный shell-код и не дёргает мутирующие API — он выбирает только из шести закрытых типов `Action Cards`.

### 2. Детерминированный IFC и изоляция исполнения: FIDES, Progent и IsolateGPT

**FIDES** (Costa et al., 2025, [arXiv:2505.23643](https://arxiv.org/abs/2505.23643)) переносит классическую решётку контроля информационных потоков (Bell–LaPadula + Biba + DLM) в планировщик LLM-агента: каждая единица данных несёт метки конфиденциальности и целостности, которые распространяются и проверяются **вне модели**. В Vernier это гарантирует, что `IntakeBrief` из внешнего письма никогда не станет `trusted` сам по себе, а приватное письмо (`confidentiality = private`) физически не попадёт в пакет агентского запуска.

**IsolateGPT** (Wu et al., NDSS 2025, [DOI: 10.14722/ndss.2025.241131](https://dx.doi.org/10.14722/ndss.2025.241131)) и **Progent** (Shi et al., 2025, [arXiv:2504.11703](https://arxiv.org/abs/2504.11703)) решают вторую половину задачи — ограничение радиуса поражения уже на стороне привилегированного контура и воркеров:
- Chief Coordinator запущен с `X-VRN-Actor: agent` и очищенным окружением `BuildAgentEnv` (без `operator.token` / `connector.token`), имея доступ только к read-only командам `vrn agent`.
- Детерминированный Контур 3 (`MWIS` + `DeskCoordinatorSupervisor`) изолирует каждого CLI-воркера в собственном `git worktree` и собственной process group (`Setpgid = true`), а хук `PreToolUse` и волны `vrn agent wave` применяют строго монотонное сужение `allowed_paths`.

### 3. Co-Planning и проактивная тишина: Magentic-UI и Proactive Agent

Даже идеально защищённый координатор бесполезен, если засыпает разработчика потоком уведомлений или превращает ревью в пассивное нажатие «OK».

- **Proactive Agent** (Lu et al., 2024/2025, [arXiv:2410.12361](https://arxiv.org/abs/2410.12361)) показал, что ключевая метрика проактивного ассистента — не только точность предложений, но и **дисциплина молчания** (*false-alarm rate* и навязчивость). В Vernier эту роль выполняет детерминированный **Event Coalescer** (`internal/coordinator/coalescer.go`): приоритеты `P0..P3`, адаптивное окно схлопывания (`3000 ms`), дедупликация по `dedupe_key`, подавление холостых запусков при неизменном `state_digest` и целевой **Intervention Budget (`10–18%`)**.
- **Magentic-UI** (Mozannar et al., 2025, [arXiv:2507.22358](https://arxiv.org/abs/2507.22358)) продемонстрировал преимущество **co-planning** и **action guards**: человек сохраняет контроль, когда может не только принять или отклонить действие, но и отредактировать параметры плана до запуска. В Vernier это воплощено в протоколе **Action Cards** (`accept` / `edit` / `reject`), обязательном поле `foil` (контрастивная альтернатива и цена отката) для `risk_level = high` / `escalation_l3` и оптимистической проверке `expected_state_digest` (`409 Conflict` при устаревании снимка).

## Границы обобщения и компромиссы

- **Статус препринтов 2025 года.** Работы *CaMeL*, *FIDES*, *Design Patterns for Securing LLM Agents*, *Progent*, *Magentic-UI* и *Proactive Agent* являются свежими препринтами (в отличие от рецензируемых *IsolateGPT* NDSS 2025 и *AgentDojo* NeurIPS 2024). В Vernier они используются как архитектурные ориентиры и модели угроз, а не как «доказательство без тестов»: каждое ограничение проверяется собственными Go-тестами `internal/coordinator/`, `internal/desk/` (`403 Forbidden` для `agent`/`connector`, `TestNoInlineSQLInDeskGoFiles`) и `internal/security/`.
- **Скрытая семантическая атака внутри допустимой схемы.** Даже при `0 тулов` и закрытой JSON Schema злоумышленник может попытаться протащить правдоподобную, но ложную формулировку в текстовое поле `IntakeBrief.claims[].statement` (так называемая *data-only semantic injection*). Поэтому Vernier **никогда не доверяет** `IntakeBrief` автоматически: карточка `triage_intake` сохраняет `integrity = untrusted`, показывает первоисточник и требует решения человека до изменения плана или критериев.
- **Задержка конвейера против защиты от шума.** Двухфазный Map-Reduce в Контуре 1 и окно дебаунса Coalescer (`~3s`) добавляют несколько секунд задержки для фоновых событий. Это сознательный компромисс в пользу защиты от шторма SSE и экономии токенов; для критичных событий `P0` (`operator_message`, `taint`, `breaker_tripped`) окно принудительно равно `0 ms`.
- **Фрагментация флагов `--resume` между CLI-раннерами.** Разные CLI-агенты используют несовместимые флаги возобновления сессии (`claude --resume`, `codex exec resume`, `agy --resume`). Чтобы сбой внешнего раннера не парализовал Координатор, сервер всегда держит детерминированный fallback: сброс в новую чистую сессию с `compaction_summary`.

## Первоисточники

1. Willison, S. (2023). *The Dual LLM Pattern for Building AI Assistants That Can Resist Prompt Injection* *(инженерная заметка)*. URL: [simonwillison.net/2023/Apr/25/dual-llm-pattern](https://simonwillison.net/2023/Apr/25/dual-llm-pattern/).
2. Debenedetti, E., Zhang, J., Balunovic, M., Beurer-Kellner, L., Fischer, M., & Tramèr, F. (2024). *AgentDojo: A Dynamic Environment to Evaluate Prompt Injection Attacks and Defenses for LLM Agents* *(рецензируемая работа, NeurIPS 2024)*. [arXiv:2406.13352](https://arxiv.org/abs/2406.13352).
3. Wu, Y., Roesner, F., Kohno, T., Zhang, N., & Iqbal, U. (2025). *IsolateGPT: An Execution Isolation Architecture for LLM-Based Agentic Systems* *(рецензируемая работа, NDSS 2025)*. DOI: [10.14722/ndss.2025.241131](https://dx.doi.org/10.14722/ndss.2025.241131).
4. Debenedetti, E., Shumailov, I., Fan, T., Hayes, J., Carlini, N., Fabian, D., Kern, C., Shi, C., Terzis, A., & Tramèr, F. (2025). *Defeating Prompt Injections by Design (CaMeL)* *(препринт)*. [arXiv:2503.18813](https://arxiv.org/abs/2503.18813).
5. Shi, T., He, J., Wang, Z., Wu, L., Li, H., Guo, W., & Song, D. (2025). *Progent: Programmable Privilege Control for LLM Agents* *(препринт)*. [arXiv:2504.11703](https://arxiv.org/abs/2504.11703).
6. Costa, M., Köpf, B., Rühle, A., Russinovich, M., et al. (2025). *Securing AI Agents with Information-Flow Control (FIDES)* *(препринт)*. [arXiv:2505.23643](https://arxiv.org/abs/2505.23643).
7. Beurer-Kellner, L., Debenedetti, E., Fischer, M., et al. (2025). *Design Patterns for Securing LLM Agents against Prompt Injections* *(препринт)*. [arXiv:2506.08837](https://arxiv.org/abs/2506.08837).
8. Mozannar, H., Bansal, G., Fourney, A., Horvitz, E., et al. (2025). *Magentic-UI: Towards Human-in-the-Loop Agentic Systems* *(препринт)*. [arXiv:2507.22358](https://arxiv.org/abs/2507.22358).
9. Lu, Y., Yang, S., Qian, C., Chen, G., Luo, Q., Wu, Y., Wang, H., Cong, X., Zhang, Z., Lin, Y., Liu, W., Wang, Y., Liu, Z., Liu, F., & Sun, M. (2024/2025). *Proactive Agent: Shifting LLM Agents from Reactive Responses to Active Assistance* *(препринт)*. [arXiv:2410.12361](https://arxiv.org/abs/2410.12361).

## Связанные документы

- [ADR-0021: Трёхконтурная архитектура Агента-Координатора (Chief of Staff), Quarantined Intake Spoke и Action Cards](../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)
- [ADR-0011: Двумерный IFC (Integrity × Confidentiality), монотонное сужение PreToolUse и карантинные spokes](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)
- [ADR-0012: Risk-Proportional Decision Cockpit](../adr/ADR-0012-risk-proportional-decision-cockpit.md)
- [ADR-0013: Карантин внешних сигналов, происхождение и утверждения](../adr/ADR-0013-external-ingress-provenance-and-claims.md)
- [Концепции: Трёхконтурный Агент-Координатор (Chief of Staff)](../concepts/coordinator-agent.md)
- [Досье: Фундамент харнесса — оценка, память и IFC](harness-eval-memory-and-ifc-foundations.md)
- [Досье: Верификация «человек + ИИ» и дрейф критериев](human-ai-verification-and-criteria-drift.md)

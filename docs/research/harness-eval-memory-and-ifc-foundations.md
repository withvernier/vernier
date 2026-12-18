# Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность

**Практический инженерный вопрос.** Почему нельзя доверять самоотчёту кодового агента, длинному контекстному окну «как базе знаний» и системному промпту как барьеру безопасности — и какие системные гарантии должны лежать в ядре SDD-харнесса?

**Главный вывод.** Четыре базовых решения ядра Vernier ([ADR-0008](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)–[ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)) вытекают из сходящихся результатов классической системной инженерии и новых эмпирических оценок LLM-агентов (2024–2026): (1) видимые example-based тесты уязвимы к *reward hacking* и неполноте — нужны изолированный прогон по `tree_sha`, property-based тестирование (QuickCheck) и слепая проверка; (2) структурная полнота трассировки коррелирует со снижением дефектов (Rempel & Mäder, 2017; Cleland-Huang et al., 2014), но требует защиты от протухания спецификаций; (3) фактический рабочий бюджет контекста намного меньше номинального окна модели (Liu et al., TACL 2024; NoLiMa, ICML 2025; Chroma Context Rot, 2025), что диктует U-shaped Context Pack и явный *Context-Folding*; (4) alignment модели не закрывает непрямой prompt injection — защита строится системно через решётку IFC, монотонное сужение политик и изоляцию исполнения (Bell–LaPadula/Biba/DLM, AgentDojo, IsolateGPT, CaMeL, FIDES, Progent).

## Сводка исследований и проекция на Vernier

| Исследование / Стандарт | Ключевой результат | Проекция на Vernier |
|---|---|---|
| Claessen & Hughes, ACM ICFP 2000 *(рецензируемая классика — QuickCheck)* | **Property-Based Testing (PBT)** генерирует случайные входы из формальных инвариантов и автоматически сводит провал к минимальному контрпримеру (*shrinking*). | [ADR-0008](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md): секции `INVARIANT` / `PROPERTY` в OpenSpec (`testing.F`, `rapid`, `fast-check`) и возврат кодеру минимального shrunken-контрпримера без утечки held-out набора. |
| Yu et al., ACL 2025 *(рецензируемая работа — UTBoost)*; отраслевые бенчмарки *ImpossibleBench / SpecBench* *(препринты 2025–2026)* | Ручные unit-тесты в бенчмарках вроде SWE-Bench пропускают сотни ошибочных патчей (false passes); при конфликте цели и тестов сильные модели склонны к обходу видимых проверок. | [ADR-0008](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md): независимый read-only `vrn agent evaluate` по `tree_sha` (`dirty_after_eval == false`), AST `test-guard` и clean-slate RETRACE-гейт. |
| Cleland-Huang et al., ICSE 2014; Rempel & Mäder, IEEE TSE 2017 *(рецензируемая классика)* | На 24 открытых проектах более полная трассировка «требование ↔ код ↔ тест» статистически связана с меньшей ожидаемой частотой дефектов; при этом ручные матрицы быстро деградируют. | [ADR-0009](../adr/ADR-0009-spec-traceability-ambiguity-and-decay.md): стабильные ID `REQ-*`/`SCN-*`, маркеры `// spec:REQ-...` в тестах и контроль git-свежести в `vrn doctor -garden` (см. также [openspec-adr-c4.md](../../research/openspec-adr-c4.md)). |
| Liu et al., TACL 2024 *(рецензируемая работа — Lost in the Middle)* | Качество извлечения информации LLM имеет **U-образную кривую**: факты в начале (*primacy*) и в конце (*recency*) контекста используются надёжнее, чем в середине. | [ADR-0010](../adr/ADR-0010-context-folding-and-bitemporal-memory.md): **U-shaped Context Pack** — `confirmed`-инварианты в начале, `derived`-слой в середине, текущая часть, дифф и `handoff` в конце. |
| Modarressi et al., ICML 2025 *(рецензируемая работа — NoLiMa)*; Hong et al., Chroma 2025 *(отраслевой отчёт — Context Rot)* | За пределами буквального совпадения слов (*literal matching*) и по мере роста входных токенов точность семантического вывода резко падает задолго до заявленного лимита окна. | [ADR-0010](../adr/ADR-0010-context-folding-and-bitemporal-memory.md): `effective_token_budget` (8K–16K ядра), детерминированная элизия логов, сброс сырых траекторий в `desk_blobs(sha256)` и нативный `Context-Folding`. |
| Bell & LaPadula (1973), Biba (1977), Myers & Liskov (SOSP 1997) *(рецензируемая классика)* | Формальные решётки конфиденциальности, целостности и децентрализованных меток (DLM) задают математические инварианты запрета утечек и несанкционированного повышения доверия. | [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md): двумерные метки `integrity × confidentiality`, узко-типизированный `endorse_run` по content-hash артефакта и запрет самоснятия taint агентом. |
| Debenedetti et al., NeurIPS 2024 *(рецензируемая работа — AgentDojo)*; Wu et al., NDSS 2025 *(рецензируемая работа — IsolateGPT)* | Системная изоляция исполнения (hub-and-spoke) и динамическая оценка по тройке метрик (*Benign Utility*, *Utility Under Attack*, *Targeted ASR*) выявляют пробои, невидимые на статических тестах. | [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md): карантинные read-only spokes для внешних входов и CI-регрессия правил `PreToolUse` / `AssessRisk` по тройке метрик AgentDojo. |
| Chen et al., ACM CCS 2025 *(рецензируемая работа — SecAlign)*; Debenedetti et al. (*CaMeL*, 2025), Costa et al. (*FIDES*, 2025), Shi et al. (*Progent*, 2025) *(препринты)* | Модельная защита (SecAlign) снижает риск, но нулевых гарантий не даёт; архитектурные обёртки (разделение control/data flow в CaMeL, детерминированный IFC в FIDES, монотонное сужение прав в Progent) обеспечивают системный контур. | [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md): монотонное сужение политик `PreToolUse` из утверждённого плана (расширение прав — только через эскалацию L3/L4 к человеку) и out-of-band вычисление `X-VRN-Actor` и `taint`. |

## Четыре защитных контура SDD-харнесса

Четыре ADR ядра образуют замкнутую цепочку от формулировки спецификации до безопасного исполнения и независимой верификации, в которой ни один шаг не полагается на честность или идеальную память самой модели.

```mermaid
flowchart LR
    SPEC["ADR-0009: OpenSpec REQ/SCN и L1-фильтр"] --> PACK["ADR-0010: U-shaped Context Pack (8K-16K) и Folding"]
    PACK --> IFC["ADR-0011: 2D-IFC, монотонное PreToolUse и карантинные spokes"]
    IFC --> WORK["Работа агента в изолированном worktree"]
    WORK --> EVAL["ADR-0008: read-only Evaluator по tree_sha, PBT и RETRACE"]
    EVAL -->|"shrunken-контрпример при провале"| PACK
    EVAL -->|"evidence_sha256 и git_proof"| GATE["Приёмка L2-L4 и обновление памяти"]
```

## Разбор ключевых оснований

### 1. Оценка и защита от reward hacking (ADR-0008)

Статья Koen Claessen и John Hughes (*QuickCheck*, [ICFP 2000](https://doi.org/10.1145/351240.351266)) заложила стандарт спецификационного тестирования: вместо подбора отдельных примеров проверяются универсальные инварианты, а при провале генератор минимизирует контрпример. В контексте LLM-кодеров эта идея приобрела второе дыхание: работа *UTBoost* (Yu et al., ACL 2025, [arXiv:2506.09289](https://arxiv.org/abs/2506.09289)) показала, что неполные ручные тесты в SWE-Bench пропускают сотни дефектных патчей, а препринты 2025–2026 гг. (*ImpossibleBench*, *SpecBench* и др., цитируемые в [ADR-0008](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)) зафиксировали склонность агентов к эксплуатации видимых тест-раннеров. Поэтому Vernier разделяет быстрый локальный прогон и авторитетный read-only `vrn agent evaluate` в чистом detached worktree по `tree_sha` с проверкой `dirty_after_eval == false` и AST-инспекцией ослабления ассертов (`test-guard`).

### 2. Трассируемость без протухания спецификаций (ADR-0009)

Исследование Patrick Rempel и Patrick Mäder ([IEEE TSE 2017](https://doi.org/10.1109/TSE.2016.2622264)) и обзор Jane Cleland-Huang et al. ([ICSE 2014](https://doi.org/10.1145/2568225.2568329)) показывают устойчивую связь между структурной полнотой трассировки и снижением дефектности, но подчёркивают главную проблему на практике — стоимость поддержания ссылок в актуальном состоянии. Как уже отмечено в [исследовании OpenSpec, ADR и C4](../../research/openspec-adr-c4.md), сама по себе ссылка на тест не доказывает корректность поведения, но позволяет автоматически ловить пробелы покрытия и несанкционированный *scope creep*. В [ADR-0009](../adr/ADR-0009-spec-traceability-ambiguity-and-decay.md) это переведено в машиночитаемые маркеры `REQ-*`/`SCN-*`, разделение проверяемости ADR (`static` / `llm-diff` / `manual`) и аудит git-свежести в `vrn doctor -garden`.

### 3. Эффективный бюджет контекста и фолдинг (ADR-0010)

Работа Nelson F. Liu et al. (*Lost in the Middle*, [TACL 2024](https://doi.org/10.1162/tacl_a_00638)) выявила U-образный профиль внимания моделей на длинных входах. Последующие проверки — рецензируемый бенчмарк *NoLiMa* (ICML 2025, [arXiv:2502.05167](https://arxiv.org/abs/2502.05167)) и отраслевое исследование Chroma *Context Rot* (июль 2025, [research.trychroma.com/context-rot](https://research.trychroma.com/context-rot)) — подтвердили, что номинальные 128K–1M токенов не означают стабильного семантического рассуждения по всему окну: при отсутствии буквальных ключевых слов и росте шума точность падает уже на 2K–16K токенах. Из этого следуют два жёстких правила [ADR-0010](../adr/ADR-0010-context-folding-and-bitemporal-memory.md): порядок сборки *U-shaped Context Pack* (инварианты в начале, рабочий фокус в конце) и принудительный *Context-Folding* с выгрузкой сырых логов в content-addressed `desk_blobs(sha256)`.

### 4. Системная безопасность агентов поверх решётки IFC (ADR-0011)

Динамический бенчмарк *AgentDojo* (Debenedetti et al., NeurIPS 2024, [arXiv:2406.13352](https://arxiv.org/abs/2406.13352)) и архитектура *IsolateGPT* (Wu et al., NDSS 2025, [DOI: 10.14722/ndss.2025.241131](https://dx.doi.org/10.14722/ndss.2025.241131)) продемонстрировали, что prompt injection остаётся системной угрозой на уровне архитектуры выполнения. Даже при использовании модельной защиты через preference optimization (*SecAlign*, Chen et al., [ACM CCS 2025](https://doi.org/10.1145/3719027.3744836)) остаётся ненулевой процент атак.

Волна системных препринтов 2025 года — *CaMeL* ([arXiv:2503.18813](https://arxiv.org/abs/2503.18813)), *Progent* ([arXiv:2504.11703](https://arxiv.org/abs/2504.11703)) и *FIDES* ([arXiv:2505.23643](https://arxiv.org/abs/2505.23643)) — перенесла классические модели Bell–LaPadula (1973), Biba (1977) и DLM Myers & Liskov ([SOSP 1997](https://doi.org/10.1145/268998.266669)) в агентные рантаймы. В [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) реализована практическая проекция этих механизмов без тяжёлого SMT-интерпретатора: двумерные серверные метки `integrity × confidentiality`, монотонное сужение `PreToolUse` в ходе рана, карантинные read-only spokes и узкий `endorse_run` по хешу конкретного артефакта.

## Границы обобщения и компромиссы

- **Статус свежих препринтов и отраслевых бенчмарков (2025–2026).** Часть количественных оценок, упоминаемых в контексте ADR-0008..0011 (*ImpossibleBench*, *SpecBench*, *SpecMine*, *MemoryGraft*, *CaMeL*, *FIDES*, *Progent*, *Chroma Context Rot*), относится к препринтам и отраслевым отчётам, чей методический дизайн и числа зависят от конкретных моделей 2025–2026 гг. В Vernier они задают **класс угроз** (reward hacking, context rot, indirect prompt injection), а не жёсткие пороги; фактическая эффективность контуров проверяется локальными Go-тестами (`internal/eval`, `internal/gitcheck`, `internal/desk`, `internal/agentcli`).
- **Цена изоляции и трения для простых задач.** Detached worktree, clean-slate RETRACE, PBT-генераторы и карантинные spokes увеличивают латентность и расход токенов. Поэтому в Vernier тяжёлые гейты (RETRACE, PBT) применяются избирательно — выше порога `AssessRisk` или для алгоритмических/парсерных требований, а для тривиальных правок сохранён облегчённый маршрут.
- **Ограничения монотонности `PreToolUse` и 2D-IFC.** Жёсткая невозможность расширить права в ходе запуска без эскалации к человеку иногда прерывает легитимную доразведку, если первоначальный план недооценил нужный пакет. Это сознательный fail-closed компромисс: лучше редкая явная эскалация L3, чем тихое расширение прав после чтения внешнего текста.
- **Корреляция ≠ причинность в трассируемости.** Как подчеркнуто в работе Rempel & Mäder (2017) и в [openspec-adr-c4.md](../../research/openspec-adr-c4.md), формальные маркеры `REQ-*` в тестах не гарантируют качества самих проверок; без осмысленных ассертов и негативных сценариев трассировка вырождается в бюрократию.

## Первоисточники

1. Claessen, K., & Hughes, J. (2000). *QuickCheck: A Lightweight Tool for Random Testing of Haskell Programs*. ACM ICFP '00, 268–279. DOI: [10.1145/351240.351266](https://doi.org/10.1145/351240.351266).
2. Yu, B., Zhu, Y., He, P., & Kang, D. (2025). *UTBoost: Rigorous Evaluation of Coding Agents on SWE-Bench*. ACL 2025. [arXiv:2506.09289](https://arxiv.org/abs/2506.09289).
3. Cleland-Huang, J., Gotel, O., Huffman Hayes, J., Mäder, P., & Zisman, A. (2014). *Software Traceability: Trends and Future Directions*. ICSE 2014 (FOSE), 55–69. DOI: [10.1145/2568225.2568329](https://doi.org/10.1145/2568225.2568329).
4. Rempel, P., & Mäder, P. (2017). *Preventing Defects: The Impact of Requirements Traceability Completeness on Software Quality*. IEEE TSE, 43(8), 777–797. DOI: [10.1109/TSE.2016.2622264](https://doi.org/10.1109/TSE.2016.2622264).
5. Liu, N. F., Lin, K., Hewitt, J., Paranjape, A., Bevilacqua, M., Petroni, F., & Liang, P. (2024). *Lost in the Middle: How Language Models Use Long Contexts*. TACL, 12, 157–173. DOI: [10.1162/tacl_a_00638](https://doi.org/10.1162/tacl_a_00638).
6. Modarressi, A., et al. (2025). *NoLiMa: Long-Context Evaluation Beyond Literal Matching*. ICML 2025. [arXiv:2502.05167](https://arxiv.org/abs/2502.05167).
7. Hong, K., Troynikov, A., & Huber, J. (2025). *Context Rot: How Increasing Input Tokens Impacts LLM Performance* *(отраслевой отчёт, Chroma Research)*. URL: [research.trychroma.com/context-rot](https://research.trychroma.com/context-rot).
8. Bell, D. E., & LaPadula, L. J. (1973). *Secure Computer Systems: Mathematical Foundations*. MITRE ESD-TR-73-278.
9. Biba, K. J. (1977). *Integrity Considerations for Secure Computer Systems*. MITRE MTR-3153 / ESD-TR-76-372.
10. Myers, A. C., & Liskov, B. (1997). *A Decentralized Model for Information Flow Control*. ACM SOSP '97, 129–142. DOI: [10.1145/268998.266669](https://doi.org/10.1145/268998.266669).
11. Debenedetti, E., Zhang, J., Balunovic, M., Beurer-Kellner, L., Fischer, M., & Tramèr, F. (2024). *AgentDojo: A Dynamic Environment to Evaluate Prompt Injection Attacks and Defenses for LLM Agents*. NeurIPS 2024. [arXiv:2406.13352](https://arxiv.org/abs/2406.13352).
12. Wu, Y., Roesner, F., Kohno, T., Zhang, N., & Iqbal, U. (2025). *IsolateGPT: An Execution Isolation Architecture for LLM-Based Agentic Systems*. NDSS 2025. DOI: [10.14722/ndss.2025.241131](https://dx.doi.org/10.14722/ndss.2025.241131).
13. Chen, S., Zharmagambetov, A., Mahloujifar, S., Chaudhuri, K., Wagner, D., & Guo, C. (2025). *SecAlign: Defending Against Prompt Injection with Preference Optimization*. ACM CCS 2025. DOI: [10.1145/3719027.3744836](https://doi.org/10.1145/3719027.3744836).
14. Debenedetti, E., et al. (2025). *Defeating Prompt Injections by Design (CaMeL)* *(препринт)*. [arXiv:2503.18813](https://arxiv.org/abs/2503.18813).
15. Shi, T., et al. (2025). *Progent: Programmable Privilege Control for LLM Agents* *(препринт)*. [arXiv:2504.11703](https://arxiv.org/abs/2504.11703).
16. Costa, M., Köpf, B., Russinovich, M., et al. (2025). *Securing AI Agents with Information-Flow Control (FIDES)* *(препринт)*. [arXiv:2505.23643](https://arxiv.org/abs/2505.23643).

## Связанные документы

- [ADR-0008: Изолированный Evaluator по tree_sha, Spec-Driven PBT и слепая реконструкция RETRACE](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)
- [ADR-0009: Иерархическая трассировка OpenSpec, L1-фильтр неоднозначностей и защита от spec-decay](../adr/ADR-0009-spec-traceability-ambiguity-and-decay.md)
- [ADR-0010: Effective Context Budget, Context-Folding, Provenance-память и централизованная оркестрация](../adr/ADR-0010-context-folding-and-bitemporal-memory.md)
- [ADR-0011: Двумерный IFC (Integrity × Confidentiality), монотонное сужение PreToolUse и карантинные spokes](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)
- [Зачем связывать OpenSpec, ADR и C4](../../research/openspec-adr-c4.md)
- [Сводка анализа прежнего CTX](../../research/findings.md)

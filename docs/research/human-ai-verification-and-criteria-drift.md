# Верификация «человек + ИИ», калибровка доверия и дрейф критериев (Criteria Drift)

**Практический инженерный вопрос.** Почему разработчик, получая от агента убедительное текстовое объяснение и зелёную кнопку «Принять», начинает пропускать ошибки (*rubber-stamping*), как сохранить человеческий контроль без усталости от уведомлений и как не терять критерии приёмки, которые рождаются прямо во время ревью?

**Главный вывод.** Эксперименты по взаимодействию человека и ИИ (CSCW 2021–2023, CHI 2021–2025, UIST 2024) опровергают интуицию о том, что «подробные объяснения ИИ повышают качество решений»: гладкие прозаические объяснения и некалиброванные проценты уверенности **увеличивают** слепое согласие даже на ошибочных ответах. Работают четыре других механизма: (1) **когнитивные принудительные функции** (cognitive forcing) пропорционально риску, (2) **снижение цены самостоятельной проверки** через кликабельные первоисточники и явные расхождения (`inconsistencies`), (3) **контрастивные альтернативы (foils)** вместо самооправдания модели и (4) **захват дрейфа критериев** (`Criteria Drift`) из inline-аннотаций ревьюера обратно в спецификацию. В Vernier это оформлено в [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md) и [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md).

## Сводка исследований и проекция на Vernier

| Исследование / Стандарт | Ключевой результат | Проекция на Vernier |
|---|---|---|
| Bansal et al., ACM CHI 2021 *(рецензируемая классика)* | Объяснения ИИ повышают согласие с рекомендацией **как на верных, так и на ошибочных** прогнозах, препятствуя достижению *complementary team performance*. | Запрет на прозаические самооправдания и сырые «LLM confidence %» в критичных карточках L2–L4 ([ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md)). |
| Buçinca, Malaya & Gajos, ACM CSCW 2021 *(рецензируемая классика)* | **Cognitive Forcing Functions** (отложенный показ рекомендации, явное действие проверки) статистически значимо снижают *overreliance* по сравнению с обычным XAI, но вызывают субъективное раздражение при избыточном применении. | **Risk-Proportional Disclosure**: конструктивное трение и Spotlight-карточка включаются только на `high`-риске, L3–L4 и tainted-запусках; `low`-риск с зелёным `evidence` получает быстрое принятие. |
| Vasconcelos et al., ACM CSCW 2023 *(рецензируемая работа)* | Решение человека опираться на ИИ подчиняется **cost-benefit модели**: объяснения снижают *overreliance* только когда они делают самостоятельную верификацию **дешевле** по усилиям, чем слепое доверие. | Кликабельные первоисточники (`file:line`), runtime-логи тестов и явный дифф **Intent vs Drift** вместо пересказа патча текстом. |
| Shankar et al., ACM UIST 2024 *(рецензируемая работа — EvalGen)* | Обнаружен феномен **Criteria Drift**: люди не способны исчерпывающе задать критерии оценки заранее — требования уточняются *в момент просмотра реальных выводов* системы. | Механизм **Promote Annotation → Spec / Check** ([ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md)) и действие **Использовать** для внешних утверждений ([ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)). |
| Kim et al., ACM CHI 2025 *(рецензируемая работа)* | Показ проверяемых первоисточников и **явных расхождений (inconsistencies)** лучше калибрует *appropriate reliance* на LLM, чем односторонние объяснения. | Несдвигаемый верхний блок `≠ Расхождения` (AST Reflexion, проваленные сценарии, противоречащие `claim_evidence`) в Почте и рельсе «Связи». |
| Buçinca et al., ACM CHI 2025 *(рецензируемая работа)* | **Контрастивные объяснения**, предвосхищающие типовые ошибки/заблуждения человека, улучшают навыки принятия решений и предотвращают *deskilling*. | Секция **контрастивной альтернативы и цены отката (foil)** в high-risk карточке Decision Cockpit ([ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md)). |
| Mozannar et al., Magentic-UI 2025 *(препринт / Microsoft Research)* | Human-in-the-loop агентные системы требуют **co-planning** и **action guards** на необратимых шагах, чтобы удерживать баланс между автономией и безопасностью без перегрузки оператора. | Уровни эскалации L1–L4, **Intervention Budget** (целевой ориентир 10–18% эскалаций) и вынос повторяющихся рутинных проверок в `PreToolUse`. |

## Контур риск-пропорциональной верификации и захвата Criteria Drift

Вместо одинакового шаблона письма для каждого действия агента интерфейс Vernier разводит траектории по серверному профилю `AssessRisk` и замыкает замечания ревьюера обратно в исполняемые артефакты OpenSpec и `PreToolUse`.

```mermaid
flowchart TD
    OUT["Результат работы агента и серверный AssessRisk"] --> GATE{"Уровень риска и taint"}
    GATE -->|"low + 100% зелёный evidence"| FAST["Компактная TL;DR-полоса и быстрое принятие"]
    GATE -->|"high / L3-L4 / tainted"| COCKPIT["Decision Cockpit: конструктивное трение"]

    COCKPIT --> E1["Intent vs Drift и первоисточники (Vasconcelos, 2023)"]
    COCKPIT --> E2["Явные расхождения и конфликты (Kim et al., CHI 2025)"]
    COCKPIT --> E3["Контрастивный foil и цена отката (Bucinca et al., CHI 2025)"]

    E1 --> REVIEW["Решение оператора и inline-аннотации"]
    E2 --> REVIEW
    E3 --> REVIEW

    REVIEW -->|"Criteria Drift (Shankar et al., UIST 2024)"| PROMOTE["Promote Annotation -> OpenSpec / PreToolUse"]
    PROMOTE --> NEXT["Автоматический гейт для следующих запусков"]
```

## Разбор ключевых оснований

### 1. Парадокс объяснений и модель «цена проверки vs цена доверия»

Работа Gagan Bansal et al. ([CHI 2021](https://doi.org/10.1145/3411764.3445717)) показала неприятный факт для ранних систем XAI: добавление текстовых объяснений часто не улучшает точность связки «человек + ИИ», потому что человек воспринимает связный текст как эвристику компетентности и соглашается с ошибочным выводом ИИ ещё чаще. Helena Vasconcelos et al. ([CSCW 2023](https://doi.org/10.1145/3579605)) объяснили этот эффект через когнитивную экономику: если проверка объяснения требует меньше усилий, чем самостоятельное решение задачи, и при этом позволяет *реально поймать ошибку*, то *overreliance* падает; если же проверка тяжелее или требует верить пересказу на слово, человек экономит внимание и жмёт «Принять».

Исследования 2025 года на CHI уточнили дизайн таких карточек: Sunnie S. Y. Kim et al. ([CHI 2025](https://doi.org/10.1145/3706598.3714020)) продемонстрировали роль прямых ссылок на источники и явного выделения противоречий (*inconsistencies*), а Zana Buçinca et al. ([CHI 2025](https://doi.org/10.1145/3706598.3713229)) показали пользу контрастивных объяснений (*почему выбран этот вариант, а не альтернатива, и в чём риск*). Именно эти три элемента (первоисточники, `≠`-расхождения, контрастивный `foil`) заменили в [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md) абстрактные проценты уверенности LLM.

### 2. Когнитивное трение и бюджет вмешательств (Intervention Budget)

Ещё в работе Buçinca, Malaya и Gajos ([CSCW 2021](https://doi.org/10.1145/3449287)) проявился ключевой компромисс: когнитивные принудительные функции (cognitive forcing) эффективно ломают автопилот, но пользователи оценивают их субъективно ниже из-за дополнительного трения. Если требовать глубокого осмысления на каждом тривиальном шаге, развивается *alert fatigue* и люди начинают обходить гейты.

В агентных системах вроде *Magentic-UI* (Mozannar et al., 2025, *препринт*, [arXiv:2507.22358](https://arxiv.org/abs/2507.22358)) это решается разделением *co-planning* и точечных *action guards* для необратимых действий. В Vernier этот принцип формализован через серверный `AssessRisk` и **Intervention Budget** (ориентир 10–18% эскалаций): рутинные инварианты уходят в детерминированные хуки (`test-guard`, `arch check`, `PreToolUse`), освобождая внимание человека для редких, но критичных решений L2–L4.

### 3. Criteria Drift: ревью как источник спецификации

Shreya Shankar et al. (*EvalGen*, [ACM UIST 2024](https://doi.org/10.1145/3654777.3676450)) показали, что даже опытные инженеры не могут сформулировать полный набор критериев качества до столкновения с реальными выходами модели: критерии закономерно *дрейфуют* в процессе просмотра примеров и диффов. В классическом цикле PR замечания ревьюера остаются похороненными в комментариях к одному коммиту, и следующий запуск агента повторяет ту же ошибку.

В Vernier ответ на *Criteria Drift* двусторонний:
- в [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md) inline-аннотации ревьюера конвертируются в требование OpenSpec или правило `PreToolUse` (`Promote Annotation → Spec / Check`);
- в [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) внешние бизнес-договорённости из писем и трекеров не перезаписывают действующий план напрямую, а переводятся кнопкой **Использовать** в черновик критерия с сохранением ссылки на первоисточник.

## Границы обобщения и компромиссы

- **Порог Intervention Budget (10–18%) зависит от зрелости проекта.** Целевой коридор эскалаций из отраслевых отчётов и [ADR-0012](../adr/ADR-0012-risk-proportional-decision-cockpit.md) не является жёстким законом природы: на ранней стадии нового домена доля эскалаций закономерно выше, пока критерии ещё формируются, а в стабильных подсистемах — ниже.
- **Конструктивное трение имеет цену пропускной способности.** Задержка и обязательный просмотр Spotlight-блока на `high`-риске замедляют единичный мерж; если калибровка `AssessRisk` завышает число `high`-карточек, трение теряет защитный эффект и провоцирует обход процедур.
- **Лабораторные задачи HCI ≠ многодневная кодовая база.** Значительная часть экспериментов Bansal, Buçinca и Vasconcelos проводилась на краткосрочных задачах (медицинская диагностика, прогнозирование, QA по тексту), а не на многомодульных репозиториях Go/TypeScript. Поэтому конкретные элементы Decision Cockpit (`RiskPill`, Spotlight-сортировка, `Promote Annotation`) подлежат собственной телеметрической проверке в `run_telemetry`.
- **Риск раздувания спецификаций при автоматическом Promote.** Неконтролируемое превращение каждого разового замечания в постоянный `SHALL` или правило `PreToolUse` приводит к перегруженному набору правил; поэтому `Promote` создаёт именно *черновик*, проходящий обычную приёмку L2.

## Первоисточники

1. Buçinca, Z., Malaya, M. B., & Gajos, K. Z. (2021). *To Trust or to Think: Cognitive Forcing Functions Can Reduce Overreliance on AI in AI-Assisted Decision-Making*. Proc. ACM Hum.-Comput. Interact. (CSCW '21), 5(CSCW1), Article 188. DOI: [10.1145/3449287](https://doi.org/10.1145/3449287).
2. Bansal, G., Wu, T., Zhou, J., Fok, R., Nushi, B., Kamar, E., Ribeiro, M. T., & Weld, D. S. (2021). *Does the Whole Exceed its Parts? The Effect of AI Explanations on Complementary Team Performance*. ACM CHI '21, Article 81. DOI: [10.1145/3411764.3445717](https://doi.org/10.1145/3411764.3445717).
3. Vasconcelos, H., Jörke, M., Grunde-McLaughlin, M., Gerstenberg, T., Bernstein, M. S., & Krishna, R. (2023). *Explanations Can Reduce Overreliance on AI Systems During Decision-Making*. Proc. ACM Hum.-Comput. Interact. (CSCW '23), 7(CSCW1), Article 129. DOI: [10.1145/3579605](https://doi.org/10.1145/3579605).
4. Shankar, S., Zamfirescu-Pereira, J. D., Hartmann, B., Parameswaran, A., & Arawjo, I. (2024). *Who Validates the Validators? Aligning LLM-Assisted Evaluation of LLM Outputs with Human Preferences*. ACM UIST '24, Article 131. DOI: [10.1145/3654777.3676450](https://doi.org/10.1145/3654777.3676450).
5. Kim, S. S. Y., Liao, Q. V., Vorvoreanu, M., Ballard, S., & Wortman Vaughan, J. (2025). *Fostering Appropriate Reliance on Large Language Models: The Role of Explanations, Sources, and Inconsistencies*. ACM CHI '25. DOI: [10.1145/3706598.3714020](https://doi.org/10.1145/3706598.3714020).
6. Buçinca, Z., Swaroop, S., Paluch, A. E., Murphy, S. A., & Gajos, K. Z. (2025). *Contrastive Explanations That Anticipate Human Misconceptions Can Improve Human Decision-Making Skills*. ACM CHI '25. DOI: [10.1145/3706598.3713229](https://doi.org/10.1145/3706598.3713229).
7. Mozannar, H., et al. (2025). *Magentic-UI: Towards Human-in-the-loop Agentic Systems* *(препринт / Microsoft Research)*. [arXiv:2507.22358](https://arxiv.org/abs/2507.22358).

## Связанные документы

- [ADR-0012: Risk-Proportional Decision Cockpit — калибровка доверия на L0–L4 и захват Criteria Drift](../adr/ADR-0012-risk-proportional-decision-cockpit.md)
- [ADR-0013: Граница доверия внешних входящих, происхождение сообщений и жизненный цикл утверждений](../adr/ADR-0013-external-ingress-provenance-and-claims.md)
- [Зачем связывать OpenSpec, ADR и C4](../../research/openspec-adr-c4.md)
- [Анализ тредов и эскалаций](../../research/threads.md)

# Граф реальности, Reflexion-модели и происхождение данных (Provenance)

**Практический инженерный вопрос.** Как объединить архитектурные границы C4, решения ADR, спецификации OpenSpec, реальные зависимости Go/TypeScript-кода, рабочие задачи и внешние сообщения (Jira, почта, внешние AI-агенты) в единый граф, где расхождение кода с архитектурой и противоречие внешних сигналов видны сразу, а недоверенный текст и мега-хабы не отравляют навигацию?

**Главный вывод.** Надёжный инженерный граф строится не из эвристического поиска подстрок или вероятностных эмбеддингов, а из четырёх проверяемых механизмов: (1) автоматической сверки «модель ↔ код» по принципу Software Reflexion Models, (2) строгого графа происхождения и оснований по образцу W3C PROV-DM с би-темпоральной историей, (3) решётки информационной безопасности (2D-IFC) как «стены графа» против транзитивного заражения и (4) логарифмического демпфирования хабов (Adamic–Adar). В Vernier эти механизмы закреплены в [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) и [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) в развитие [анализа связки OpenSpec, ADR и C4](../../research/openspec-adr-c4.md).

## Сводка исследований и проекция на Vernier

| Исследование / Стандарт | Ключевой результат | Проекция на Vernier |
|---|---|---|
| Murphy, Notkin & Sullivan, FSE 1995 / IEEE TSE 2001 *(рецензируемая классика)* | Формализованы **Software Reflexion Models**: сопоставление высокоуровневой модели и графа из исходного кода выделяет совпадения (*convergences*), расхождения (*divergences*) и отсутствия (*absences*). | `internal/openspec/reflexion.go` и [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md): `divergences`/`absences` получают высший эпистемический уровень `conflict` (`≠`), `convergences` — `verified` (`✓`). |
| Buckley et al., IST 2015 *(рецензируемое мульти-кейс исследование)* | Инкрементальный **Real-Time Reflexion Modelling** помогает итеративно разбирать архитектурный дрейф, но требует явной инженерной интерпретации и не заменяет поведенческую проверку. | Расхождение в `RealityGraph` не блокирует работу вслепую, а выводится вверху рельса «Связи» со ссылкой на `file:line`; поведенческая проверка остаётся за тестами сценариев. |
| W3C PROV-DM (Moreau & Missier, W3C Recommendation 2013) *(стандарт)* | Каноническая триада `Entity`–`Activity`–`Agent` и отношения `wasDerivedFrom`, `wasAttributedTo`, `wasGeneratedBy` позволяют однозначно восстанавливать происхождение артефакта. | [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md): неизменяемые таблицы `message_provenance`, `claim` и `claim_evidence` отделяют «кто сказал» от «чем подтверждено». |
| Cheney, Chiticariu & Tan, FnTDB 2009 *(рецензируемый обзор)* | Разведены три вида происхождения в БД — *why* (какие входы породили результат), *how* (как они скомбинированы) и *where* (откуда скопирован фрагмент). | Канонический `input_digest` наблюдений и массив оснований `reasons[]` на дедуплицированных рёбрах `RealityGraph`: смена входа переводит факт в `stale_input`, а не стирает историю. |
| Snodgrass, 1999 *(монография)* и Rasmussen / Zep Graphiti, 2025 *(препринт)* | Би-темпоральные модели разделяют *valid time* (когда факт верен в предметной области) и *transaction/recorded time* (когда система узнала о нём); в темпоральных графах памяти устаревшие рёбра закрываются, а не перезаписываются. | Раздельные поля `valid_from`/`valid_until` и `recorded_at` в `claim_evidence` ([ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)) и `valid_until_commit` в памяти ([ADR-0010](../adr/ADR-0010-context-folding-and-bitemporal-memory.md)); противоречащие свидетельства сосуществуют (`≠`). |
| Adamic & Adar, Social Networks 2003 *(рецензируемая классика)* | Вес общих соседей в графе должен убывать как `1 / log(deg(m))`, иначе высокосвязные хабы доминируют над специфичными мостами. | Анти-хаб демпфирование `1 / log2(2 + activeDeg(m))` для доверенных 2-hop мостов в [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) и штраф `×0.15` для задач-агрегаторов. |
| Bell & LaPadula (1973), Biba (1977), Denning (1976), Myers & Liskov (SOSP 1997) *(рецензируемая классика и тех. отчёты)* | Контроль информационных потоков образует решётку: конфиденциальность запрещает запись «вниз» (*no write down*), целостность запрещает чтение/доверие «снизу» (*no read down* / *endorsement*), DLM связывает метки с владельцами-принципалами. | **Graph Firewall** ([ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)): раздельные метки `integrity × confidentiality`, запрет 2-hop мостов через `untrusted`/`inferred` и субъектная фильтрация `claim_state` на сервере. |

## Архитектурная модель графа реальности и стены доверия

В Vernier данные из кода, декларативных артефактов и внешних сообщений не смешиваются в плоскую таблицу «фактов». Граф проходит через фильтр происхождения и решётку IFC до того, как рёбра станут доступны в рельсе «Связи», в карте `Граф (G)` или в контексте агента.

```mermaid
flowchart LR
    subgraph Sources["Источники данных"]
        AST["AST-код и Reflexion"]
        ARCH["architecture.yaml, ADR, OpenSpec"]
        EXT["Внешние письма и AI-боты"]
        PRIV["Приватные заметки и опровержения"]
    end

    subgraph Gate["Provenance и Graph Firewall"]
        PROV["Паспорт message_provenance и claim_evidence"]
        IFC["Решётка 2D-IFC: integrity x confidentiality"]
        AA["2-hop мосты с демпфированием Adamic-Adar"]
    end

    subgraph Tiers["Эпистемические уровни RealityGraph"]
        T1["conflict: расхождение или противоречие"]
        T2["verified: git_proof, тесты, convergence"]
        T3["declared: YAML, frontmatter, связи БД"]
        T4["inferred: карантин и упоминания"]
    end

    AST --> PROV
    ARCH --> PROV
    EXT --> IFC
    PRIV --> IFC
    PROV --> IFC
    IFC -->|"только trusted"| AA
    IFC -->|"untrusted блокирует 2-hop"| T4
    AA --> T1
    AA --> T2
    AA --> T3
```

## Разбор ключевых оснований

### 1. Reflexion Models: архитектура как проверяемая гипотеза

В классических работах Gail Murphy, David Notkin и Kevin Sullivan ([FSE 1995](https://doi.org/10.1145/222165.222167); [IEEE TSE 2001](https://doi.org/10.1109/32.917525)) показано, что архитектурная документация неизбежно расходится с кодом, если связь между ними поддерживается вручную. Вместо генерации тяжёлых UML-схем авторы предложили лёгкий отображающий слой: инженер задаёт высокоуровневые компоненты и разрешённые зависимости, а статический анализатор строит граф вызовов/импортов и вычисляет три множества: *convergences* (совпадения), *divergences* (незапланированные связи в коде) и *absences* (объявленные, но не найденные связи).

Мульти-кейс исследование Buckley et al. ([IST 2015](https://doi.org/10.1016/j.infsof.2015.01.011)) подтвердило ценность инкрементальной сверки в реальном времени, но выявило важное ограничение: статический анализ не видит динамических контрактов (HTTP-маршруты, SQL-соглашения, семантику бизнес-правил), поэтому каждое расхождение требует контекста для инженерного решения. В [ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) это учтено напрямую: AST-отчёт `reflexion` поднимается на уровень `conflict (≠)` / `verified (✓)`, но остаётся рядом со сценариями OpenSpec и `git_proof`, не подменяя собой поведенческую верификацию.

### 2. Provenance и би-темпоральность: почему «последний прав» ломает доверие

Стандарт [W3C PROV-DM (2013)](https://www.w3.org/TR/2013/REC-prov-dm-20130430/) и обзор Cheney, Chiticariu и Tan ([FnTDB 2009](https://doi.org/10.1561/1900000006)) показывают, что простого флага «подтверждено» недостаточно для воспроизводимого знания: без разделения сущности (`Entity`), действия (`Activity`) и актора (`Agent`) невозможно ответить, *почему* утверждение считается верным и какие выводы протухли после изменения входа.

Временная модель Richard Snodgrass (*Developing Time-Oriented Database Applications in SQL*, Morgan Kaufmann, 1999) добавляет вторую ось: различие между временем истинности в мире (*valid time*) и временем фиксации в системе (*transaction time*). В современных агентных системах эту схему переоткрыли в темпоральных графах знаний вроде Zep/Graphiti (*препринт*, Rasmussen 2025, [arXiv:2501.13956](https://arxiv.org/abs/2501.13956)), где противоречащие и устаревшие факты закрываются интервалом валидности, а не перезаписываются `ON CONFLICT DO UPDATE`. В [ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md) эта модель совмещена с `input_digest`: изменение исходного файла не объявляет прошлое наблюдение ложным, а переводит его в `stale_input`.

### 3. Решётка 2D-IFC и демпфирование мега-хабов

Классическая теория информационного потока объединяет две ортогональные модели: конфиденциальность Bell–LaPadula (MITRE ESD-TR-73-278, 1973), целостность Biba (MITRE MTR-3153, 1977), их формализацию как решётки у Dorothy Denning ([CACM 1976](https://doi.org/10.1145/360051.360056)) и децентрализованные метки владельцев в DLM у Myers & Liskov ([SOSP 1997](https://doi.org/10.1145/268998.266669)). Проецирование этих двух осей на `RealityGraph` даёт **Graph Firewall**:

- **Целостность (`integrity`):** недоверенный внешний текст не может строить транзитивные 2-hop мосты между компонентами и задачами; повышение статуса возможно только через явное `endorsement` (проверку по коду или действие оператора).
- **Конфиденциальность (`confidentiality`):** сервер вычисляет состояние утверждения `claim_state` *после* фильтрации оснований по субъекту, исключая утечку по косвенному каналу (когда агент видит статус `contradicted`, созданный приватной заметкой).

Наконец, для борьбы с «гравитацией хабов» (в живой БД Vernier компонент `desk` и `ADR-0004` связаны с десятками закрытых задач) используется весовая схема Adamic & Adar ([Social Networks 2003](https://doi.org/10.1016/S0378-8733(03)00009-1)): мост через промежуточный узел `m` ослабляется множителем `1 / log2(2 + activeDeg(m))`, сохраняя видимость редких, но критичных связей.

## Границы обобщения и компромиссы

- **Статический Reflexion неполн по природе.** Сопоставление `paths[] ∩ component.code[]` и Go/TS-импортов надёжно фиксирует структурные границы, но не ловит неявные зависимости через общие таблицы БД, переменные окружения или динамические HTTP-вызовы.
- **Карантин и запрет `inferred`-мостов снижают recall ради precision.** Если внешний тикет действительно описывает скрытую связь между двумя модулями, она не попадёт в 2-hop подсказки автоматически, пока оператор или read-only проверка не создаст `claim_evidence`. Это осознанный компромисс против отравления контекста.
- **Цена би-темпорального хранения и проекций на субъекта.** Хранение неизменяемых `claim_evidence` и раздельный расчёт `claim_state` усложняют SQL-запросы и миграции по сравнению с плоской вики-таблицей. При масштабе локального репозитория (`<1000` активных узлов) накладные расходы пренебрежимо малы (`<5 мс` в браузере), но при росте до мультирепозиторного масштаба потребуется серверная пагинация и материализация срезов.
- **Препринты темпоральных графов памяти (2025).** Результаты Zep/Graphiti показаны преимущественно на диалоговых бенчмарках (DMR, LongMemEval) и не проверялись на формальных SDD-артефактах, поэтому в Vernier би-темпоральность опирается на строгий SQL-контракт (`valid_from`/`valid_until`, `input_digest`), а не на автоматическую LLM-экстракцию сущностей.

## Первоисточники

1. Murphy, G. C., Notkin, D., & Sullivan, K. J. (1995). *Software Reflexion Models: Bridging the Gap between Source and High-Level Models*. ACM SIGSOFT FSE '95, 18–28. DOI: [10.1145/222165.222167](https://doi.org/10.1145/222165.222167).
2. Murphy, G. C., Notkin, D., & Sullivan, K. J. (2001). *Software Reflexion Models: Bridging the Gap between Design and Implementation*. IEEE TSE, 27(4), 364–380. DOI: [10.1109/32.917525](https://doi.org/10.1109/32.917525).
3. Buckley, J., Ali, N., English, M., Rosik, J., & Herold, S. (2015). *Real-Time Reflexion Modelling in architecture reconciliation: A multi case study*. Information and Software Technology, 61, 107–123. DOI: [10.1016/j.infsof.2015.01.011](https://doi.org/10.1016/j.infsof.2015.01.011).
4. Moreau, L., & Missier, P. (Eds.). (2013). *PROV-DM: The PROV Data Model*. W3C Recommendation. URL: [w3.org/TR/2013/REC-prov-dm-20130430](https://www.w3.org/TR/2013/REC-prov-dm-20130430/).
5. Cheney, J., Chiticariu, L., & Tan, W.-C. (2009). *Provenance in Databases: Why, How, and Where*. Foundations and Trends in Databases, 1(4), 379–474. DOI: [10.1561/1900000006](https://doi.org/10.1561/1900000006).
6. Snodgrass, R. T. (1999). *Developing Time-Oriented Database Applications in SQL*. Morgan Kaufmann.
7. Rasmussen, P. (2025). *Zep: A Temporal Knowledge Graph Architecture for Agent Memory* *(препринт)*. [arXiv:2501.13956](https://arxiv.org/abs/2501.13956).
8. Adamic, L. A., & Adar, E. (2003). *Friends and neighbors on the Web*. Social Networks, 25(3), 211–230. DOI: [10.1016/S0378-8733(03)00009-1](https://doi.org/10.1016/S0378-8733(03)00009-1).
9. Denning, D. E. (1976). *A Lattice Model of Secure Information Flow*. Communications of the ACM, 19(5), 236–243. DOI: [10.1145/360051.360056](https://doi.org/10.1145/360051.360056).
10. Bell, D. E., & LaPadula, L. J. (1973). *Secure Computer Systems: Mathematical Foundations*. MITRE Technical Report ESD-TR-73-278.
11. Biba, K. J. (1977). *Integrity Considerations for Secure Computer Systems*. MITRE Technical Report MTR-3153 / ESD-TR-76-372.
12. Myers, A. C., & Liskov, B. (1997). *A Decentralized Model for Information Flow Control*. ACM SOSP '97, 129–142. DOI: [10.1145/268998.266669](https://doi.org/10.1145/268998.266669).

## Связанные документы

- [ADR-0013: Граница доверия внешних входящих, происхождение сообщений и жизненный цикл утверждений](../adr/ADR-0013-external-ingress-provenance-and-claims.md)
- [ADR-0014: Единый двунаправленный граф реальности, эпистемические уровни рёбер и защита от шума хабов](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)
- [Зачем связывать OpenSpec, ADR и C4](../../research/openspec-adr-c4.md)

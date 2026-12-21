---
status: accepted
affects_c4: [ui-kit, ui-api, ui-desk, desk, desk-orchestration, desk-transaction, spec-catalog]
capabilities: [mail, work-review, spec-governance]
---

# ADR-0012: Risk-Proportional Decision Cockpit — калибровка доверия на L0–L4 и захват Criteria Drift

> **Уточнение (дополнено ADR-0029 / ADR-0025):** шкала гейтов согласования `L0–L4` заменена на единый `Control Level A0–A4` в [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) (`L0–L2` зарезервированы за `--tier` раскрытия контекста); принципы интерфейса без театра безопасности закреплены в [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md).

## Контекст

Исследования HCI и AI-ревью 2024–2026 гг. (Kim et al. CHI 2025, Buçinca et al. CHI 2025, ARCTIC Meta 2026, Live Programming CHI 2024, EvalGen UIST 2024, Magentic-UI 2025, Cocoa CHI 2025) фиксируют три фундаментальных эффекта: (1) гладкие текстовые объяснения и некалиброванные проценты уверенности LLM усиливают слепое согласие (rubber-stamping) даже на ошибочных патчах; (2) избыточные рутинные подтверждения (>25% шагов) разрушают бдительность, тогда как редкие семантические чекпоинты (10–18% эскалаций) дают +71% к качеству; (3) критерии приёмки уточняются *в процессе ревью* реальных выводов (criteria drift). Одновременно плоская модель папок с архивными счётчиками перегружает внимание разработчика.

## Решение

1. **Навигация Почты.** Входящие, Предложения, Задачи, Переписка и Знания доступны напрямую. Входящие содержат решения. Запуски, слияния и телеметрия доступны через активность в Задачах. Адрес `#day` открывает эту же сводку. Основание - CTX-240, план 320.
2. **Risk-Proportional Disclosure по `AssessRisk`:**
   - В UI запрещён вывод сырых «LLM confidence %» и длинных неверифицированных прозаических оправданий на критичных гейтах.
   - Для `low`-риска с 100% зелёным `evidence` показывается компактная TL;DR-полоса и быстрое принятие с автопереходом.
   - Для `high`-риска, L3–L4 и tainted-запусков карточка обязательно выводит структурированный блок: **Intent vs Drift**, **кликабельные первоисточники и runtime-логи тестов**, **контрастивную альтернативу / цену отката (foil)**, **явные расхождения (inconsistencies)** и **Spotlight-сортировку** рискованных ханков наверх с конструктивным трением вместо слепого one-click approve.
3. **Захват Criteria Drift (`Promote Annotation → Spec / Check`):** inline-аннотации разработчика в ходе ревью могут в один клик переводиться в требование OpenSpec или детерминированную проверку `PreToolUse` для следующих запусков.
4. **Бюджет человеческих вмешательств (Intervention Budget):** система отслеживает долю эскалаций (целевой ориентир 10–18%): рутинные повторяющиеся проверки переносятся в автоматические гейты, оставляя человеку пограничные и необратимые решения.

## Альтернативы и последствия

Единый шаблон письма для всех уровней риска и сохранение 6 папок со всеми историческими счётчиками проще вёрсткой, но провоцирует rubber-stamping на опасных диффах и визуальную усталость. Дифференциация интерфейса по `AssessRisk` требует дисциплины декомпозиции фронтенда (выход из монолита `inbox.tsx` и единых семантических токенов вместо жёстких hex-цветов), но напрямую опирается на уже вычисляемые сервером `risks`, `unblocks` и `evidence`.

## Проверка

[Поток и риск](../../web/test/stream-contracts.test.ts), [проекция Desk](../../web/test/use-desk-data.test.ts), [эргономика/тема](../../web/test/ergonomics-and-theme.test.ts), [ветки](../../web/test/thread.test.ts), [result_risk](../../internal/desk/transaction/result_risk_test.go) и [test-guard](../../internal/desk/orchestration/integration/testguard_test.go) проверяют статусы, риск L1–L4 и черновики.

**Прогресс:** внедрены `result_risk` + чип `Risk & Evidence` в шапке решения, конструктивное трение подтверждения при `high`-риске и провале `test-guard`, промоушен замечания в черновик критерия OpenSpec (`draft_link`), Spotlight-сортировка рискованных ханков и Intervention Budget (исторические `inbox.tsx` и `StreamToday` удалены и заменены компонентами Sliding Desk).

## Исследовательские основания

Подробный разбор см. в досье [Верификация «человек + ИИ», калибровка доверия и дрейф критериев](../research/human-ai-verification-and-criteria-drift.md).

- Buçinca, Z., Malaya, M. B., & Gajos, K. Z. (2021). *To Trust or to Think: Cognitive Forcing Functions Can Reduce Overreliance on AI*. ACM CSCW '21. DOI: [10.1145/3449287](https://doi.org/10.1145/3449287).
- Bansal, G., et al. (2021). *Does the Whole Exceed its Parts? The Effect of AI Explanations on Complementary Team Performance*. ACM CHI '21. DOI: [10.1145/3411764.3445717](https://doi.org/10.1145/3411764.3445717).
- Vasconcelos, H., et al. (2023). *Explanations Can Reduce Overreliance on AI Systems During Decision-Making*. ACM CSCW '23. DOI: [10.1145/3579605](https://doi.org/10.1145/3579605).
- Shankar, S., et al. (2024). *Who Validates the Validators? (EvalGen & Criteria Drift)*. ACM UIST '24. DOI: [10.1145/3654777.3676450](https://doi.org/10.1145/3654777.3676450).
- Kim, S. S. Y., et al. (CHI 2025, DOI: [10.1145/3706598.3714020](https://doi.org/10.1145/3706598.3714020)), Buçinca, Z., et al. (CHI 2025, DOI: [10.1145/3706598.3713229](https://doi.org/10.1145/3706598.3713229)) и Mozannar, H., et al. (*Magentic-UI*, препринт 2025, [arXiv:2507.22358](https://arxiv.org/abs/2507.22358)).

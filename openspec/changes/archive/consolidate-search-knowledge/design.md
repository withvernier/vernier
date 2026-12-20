# Перенести принятые требования поиска и Docker-упаковки в основной каталог

C4 spec-catalog, desk, viking, mail-ui. Проверить все четыре включённых в `main` изменения (`verify-search-origins`, `evaluate-project-retrieval`, `explicit-semantic-search`, `local-hybrid-search`), перенести их требования и ссылки на реальные тесты в `openspec/specs/context-sources/spec.md`, зафиксировать регрессионный тест сверки `TestSearchAndHybridKnowledge` в `internal/openspec/refresh_test.go` и сохранить видимость пропусков при расхождении. Статусы ADR не менять.

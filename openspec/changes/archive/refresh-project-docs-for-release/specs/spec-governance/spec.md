## ADDED Requirements

### Requirement: Соответствие публичной документации текущему релизу v0.1.0
Документация `README.md`, `CHANGELOG.md`, `docs/agent.md` и `docs/c4.md` SHALL отражать актуальные команды `vrn` / `vrn agent`, 11 компонентов C4 и 12 ADR без ссылок на несуществующие бинарники.

#### Scenario: Публичная документация согласована с архитектурой и CLI
- **WHEN** разработчик читает `README.md`, `CHANGELOG.md`, `docs/agent.md` и `docs/c4.md`
- **THEN** описаны актуальные команды (`evaluate`, `doctor -garden`, `vrn close`, `vrn setup`, `vrn init`), 11 C4-компонентов, 12 ADR и установка через GitHub Releases / Pages

# Integrierter Koordinator und HQ

**HQ** (der integrierte Koordinator in `vrn-desk`) ist Verniers Steuerungsebene für parallele KI-Coding-Agenten. Statt Terminal-Tabs manuell zu jonglieren oder überlappende `git worktree`-Pfade im Kopf zu behalten, steuerst du konfliktfreie Ausführungswellen, CLI-Runner-Profile und Wellenbudgets zentral — bei voller Durchsetzung aller **L0–L4**-Gates, `PreToolUse`-Hooks und `test-guard`-Invarianten.

Alle architektonischen Details stehen in [ADR-0021](/adr/ADR-0021) und [Konzepte-Übersicht (EN)](/concepts/overview).

## Deterministischer MWIS-Wellenscheduler

Im Kern arbeitet ein deterministischer **MWIS**-Scheduler (*Maximum Weight Independent Set*, `internal/schedule`), der nach jeder relevanten Revisionsänderung die optimale parallele Welle berechnet:

1. **Kompatible Teile (`schedule.compatible`):** Teile mit freigegebenem **L2**-Plan, deren `allowed_paths` paarweise disjunkt zueinander und zu allen laufenden Runs sind.
2. **Wartende Teile (`schedule.waiting`):** Teile, die noch blockiert sind — inklusive exaktem Grund (Pfadüberschneidung, offene `R1 -> R2`-Abhängigkeit, laufende **L3**-Eskalation oder unbestätigter Plan).
3. **Datenbank-Eindeutigkeit:** Ein partieller Unique-Index (`coordinator_dispatch_active_uniq`) in PostgreSQL 17 verhindert technisch jede doppelte parallele Ausführung desselben `(task_key, part_key)`.

## Drei Betriebsmodi

Wechsle den Modus direkt über die obere Leiste oder im **HQ**:

| Modus | Verhalten | Einsatzbereich |
| :--- | :--- | :--- |
| **`suggest`** (Standard) | Berechnet die optimale MWIS-Welle und zeigt Vorschläge an. Kein Worker startet ohne expliziten Klick auf **Launch**. | Regulärer Alltag mit voller manueller Kontrolle über jede Welle. |
| **`armed`** | Startet risikoarme kompatible Teile automatisch innerhalb von `max_parallel` und `wave_budget`. Pausiert automatisch bei erschöpftem Budget oder ausgelöstem `FailFastBreaker`. **L1–L4** und risikoreiche Action Cards werden niemals automatisch ausgeführt. | Abarbeitung vorbereiteter, unabhängiger Arbeitspakete. |
| **`paused`** | Stoppt alle neuen Dispatches. Bei Auslösung durch den Circuit Breaker zeigt HQ den Grund und eine Reset-Schaltfläche an. | Manuelle Pause, **Stop All**-Notstopp oder Fehleranalyse. |

## Drei-Schleifen-Chief-Koordinator und Intake-Quarantäne

Nach [ADR-0021](/adr/ADR-0021) trennt Vernier unvertrauenswürdige Eingaben strikt von privilegierter Orchestrierung:

1. **Loop 1 — Quarantined Intake Spoke (0 Tools):** Verarbeitet rohe `.eml`-, Jira-, MCP- und externe Notizen komplett ohne Tool-Zugriff zu strukturierten `IntakeBrief`-Zusammenfassungen, sodass Indirect Prompt Injection nicht in die Entscheidungslogik gelangt.
2. **Loop 2 — Event Coalescer und Chief-Koordinator:** Bündelt SSE-Ereignisse nach Prioritäten `P0..P3` innerhalb eines kalibrierten Eingriffsbudgets von `10–18%` und erstellt editierbare **Action Cards** (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_l3`) samt Kontrast-Alternative für risikoreiche Aktionen.
3. **Loop 3 — Deterministische Ausführungsebene:** Prüft bei Freigabe einer Action Card `expected_state_digest` (`409 Conflict` bei veraltetem Zustand) und führt den Worker isoliert in `.worktrees/` und eigener `-pgid`-Prozessgruppe aus.

## CLI-Runner und Sicherheitsgrenzen

- **Integrierte Presets:** Unterstützt `codex`, `claude` und `agy` direkt ab Werk — inklusive Auto-Erkennung, Dry-Run-Prüfung und Live-Log-Stream in HQ.
- **Nur für Operatoren:** Alle `/api/coordinator/*`- und `/api/runners/*`-Endpunkte liefern für `agent` und `connector` strikt `403 Forbidden`.
- **Bereinigte Umgebung und Schutzmechanismen:** Kindprozesse erhalten ausschließlich eine Allowlist von Umgebungsvariablen; `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` und Hook-Bypass-Variablen werden entfernt. Watchdog und `FailFastBreaker` stoppen hängende oder kaskadierende Fehler frühzeitig.

## Weiterführende Links

- [Erste Schritte](/de/guide/getting-started)
- [Sliding Desk und die vier Bereiche](/de/guide/sliding-desk)
- [Externe Signale & Quarantäne (EN)](/guide/external-signals) · [Downloads (EN)](/guide/downloads)
- [C4-Architektur](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [GitHub](https://github.com/withvernier/vernier)

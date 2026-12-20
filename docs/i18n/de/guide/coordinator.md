# Koordinator-Chat und Agentensteuerung

Der **Koordinator-Chat (`M` / `S`)** ist Verniers zentrale Steuerungsebene für parallele KI-Coding-Agenten ([ADR-0025](/adr/ADR-0025)). Statt Terminal-Tabs manuell zu jonglieren oder überlappende `git worktree`-Pfade im Kopf zu behalten, kommunizierst du direkt mit dem Chief-Koordinator, überwachst alle laufenden Worker im **Live-Agenten-Dock** über dem Eingabefeld und steuerst Regeln zentral in den globalen **Einstellungen** — bei voller Durchsetzung aller **A0–A4**-Gates, `PreToolUse`-Hooks und `test-guard`-Invarianten.

Alle architektonischen Details stehen in [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029) und [Konzepte-Übersicht (EN)](/concepts/overview).

## Aufbau des Koordinator-Chats (`M` / `S`)

Mit `M` oder `S` öffnest du den **Koordinator-Chat** an jeder Stelle in Sliding Desk:

- **Live-Stream mit sofortigem Stop:** Antworten des Chief-Koordinators streamen in Echtzeit und überstehen Verbindungsunterbrechungen oder ein Neuladen. Ein Klick auf **Stop** beendet den laufenden Prozess sofort und behält den bis dahin erzeugten Antwortteil im Chatverlauf.
- **Unteres Live-Agenten-Dock:** Direkt über dem Eingabefeld bündelt ein einklappbares Dock alle aktiven Läufe — sowohl vom Koordinator gestartete Worker als auch manuelle Terminal-Läufe (`vrn agent start`) — inklusive Inline-Live-Logs, Einzelstopp und 1-Klick-Wellenstart. Im Leerlauf bleibt das Dock ausgeblendet.
- **Sitzungsleiste mit Tagesgruppierung und Suche:** Links organisiert die Sitzungsleiste alle Gespräche chronologisch nach Tagen und ermöglicht eine schnelle Volltextsuche über frühere Verläufe.
- **Globale Einstellungen (Schaltfläche in der oberen Leiste):** Das zentrale Einstellungsfenster fasst alle Steuerungen in drei Tabs zusammen: **Kontrolle** (Kontrollstufe `A0..A4`, Dispatch-Modus, Parallelitätslimit, Wellenbudget, Veto-Fenster, **Stop All**), **Runner** (Auto-Erkennung von `codex`, `claude`, `agy`, Dry-Run, Hook-Status) und **Journal** (Verlauf der Züge, delegierten Entscheidungen und Schutzpausen).

## Deterministischer MWIS-Wellenscheduler

Im Kern arbeitet ein deterministischer **MWIS**-Scheduler (*Maximum Weight Independent Set*, `internal/schedule`), der nach jeder relevanten Revisionsänderung die optimale parallele Welle berechnet:

1. **Kompatible Teile (`schedule.compatible`):** Teile mit freigegebenem **A2**-Plan, deren `allowed_paths` paarweise disjunkt zueinander und zu allen laufenden Runs sind.
2. **Wartende Teile (`schedule.waiting`):** Teile, die noch blockiert sind — inklusive exaktem Grund (Pfadüberschneidung, offene `R1 -> R2`-Abhängigkeit, laufende **A3**-Eskalation oder unbestätigter Plan).
3. **Datenbank-Eindeutigkeit:** Ein partieller Unique-Index (`coordinator_dispatch_active_uniq`) in PostgreSQL 17 verhindert technisch jede doppelte parallele Ausführung desselben `(task_key, part_key)`.

## Dispatch-Modi und kumulative Kontrollstufe (`Control Level A0..A4`)

Der **Dispatch-Modus** legt fest, wer Worker startet, während die kumulative **Kontrollstufe (`A0..A4`)** nach [ADR-0029](/adr/ADR-0029) festlegt, welche Freigabe-Gates servergeprüft delegiert werden dürfen:

| Modus | Verhalten | Einsatzbereich |
| :--- | :--- | :--- |
| **`suggest`** *(Standard)* | Berechnet die optimale MWIS-Welle und bietet im Live-Agenten-Dock einen 1-Klick-Start an. Kein Worker startet ohne deine Bestätigung. | Regulärer Alltag mit voller manueller Kontrolle über jede Welle. |
| **`armed`** | Startet vorbereitete, konfliktfreie Teile automatisch innerhalb von `max_parallel` und `wave_budget`. Pausiert sauber bei erschöpftem Budget oder ausgelöstem `FailFastBreaker`. Welche Gates darüber hinaus delegiert werden, richtet sich strikt nach der gewählten **Kontrollstufe (`A0..A4`)**. | Abarbeitung vorbereiteter, unabhängiger Arbeitspakete. |
| **`paused`** | Stoppt alle neuen Dispatches. Bei Auslösung durch den Circuit Breaker zeigen die globalen Einstellungen den genauen Grund und eine Reset-Schaltfläche an. | Manuelle Pause, **Stop All**-Notstopp oder Fehleranalyse. |

Für die kumulative Skala **`Control Level A0..A4`** gilt:

- **`A0` (Standard):** Nur deterministische Maschinenprüfungen laufen automatisch; alle Gates **A1–A4** verbleiben beim Operator.
- **`A1..A4` (kumulativ per Operator-Auswahl):** Jede höhere Stufe erweitert die servergeprüfte Delegation um die nächste Stufe (`A1` Rückfragen/risikoarme Eingänge, `A2` Pläne und grüne Abnahmen, `A3` kritische/Hochrisiko-/Perimeter-/Taint-/Quarantäne-Gates bei expliziter Wahl von `A3`/`A4`, `A4` lokaler Git-Merge mit Veto-Fenster).
- **Unverhandelbare Schutzgrenze:** Deterministische **A0**-Maschinenprüfungen (`Evaluator`, `test-guard`, `reflexion`, `erosion`) sowie 1-Klick-**Override / Veto / Undo** bleiben auf jeder Stufe aktiv.

## Drei-Schleifen-Chief-Koordinator und Intake-Quarantäne

Nach [ADR-0021](/adr/ADR-0021) trennt Vernier unvertrauenswürdige Eingaben strikt von privilegierter Orchestrierung:

1. **Loop 1 — Quarantined Intake Spoke (0 Tools):** Verarbeitet rohe `.eml`-, Jira-, MCP- und externe Notizen komplett ohne Tool-Zugriff zu strukturierten `IntakeBrief`-Zusammenfassungen, sodass Indirect Prompt Injection nicht in die Entscheidungslogik gelangt.
2. **Loop 2 — Event Coalescer und Chief-Koordinator:** Bündelt SSE-Ereignisse nach Prioritäten `P0..P3` innerhalb eines kalibrierten Eingriffsbudgets von `10–18%` und erstellt editierbare **Action Cards** (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_a3`, `gate_decision`) samt nachvollziehbarer Begründung und Kontrast-Alternative.
3. **Loop 3 — Deterministische Ausführungsebene:** Prüft bei Freigabe einer Action Card `expected_state_digest` (`409 Conflict` bei veraltetem Zustand), wertet alle Gate-Invarianten serverseitig über `EvaluateControlGate` aus und führt Worker isoliert in `.worktrees/` und eigener `-pgid`-Prozessgruppe aus.

## CLI-Runner und Sicherheitsgrenzen

- **Integrierte Presets:** Unterstützt `codex`, `claude` und `agy` direkt ab Werk — inklusive Auto-Erkennung, Dry-Run-Prüfung im Tab **Runner** der globalen Einstellungen und Live-Log-Stream im Live-Agenten-Dock des Koordinator-Chats.
- **Nur für Operatoren:** Alle `/api/coordinator/*`- und `/api/runners/*`-Endpunkte liefern für `agent` und `connector` strikt `403 Forbidden`. Kein Agent kann die Kontrollstufe erhöhen oder selbstständig in `armed` wechseln.
- **Bereinigte Umgebung und Schutzmechanismen:** Kindprozesse erhalten ausschließlich eine Allowlist von Umgebungsvariablen; `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` und Hook-Bypass-Variablen werden entfernt. Watchdog und `FailFastBreaker` stoppen hängende oder kaskadierende Fehler frühzeitig.

## Weiterführende Links

- [Erste Schritte](/de/guide/getting-started)
- [Sliding Desk und die vier Bereiche](/de/guide/sliding-desk)
- [Externe Signale & Quarantäne (EN)](/guide/external-signals) · [Downloads (EN)](/guide/downloads)
- [C4-Architektur](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [ADR-0029](/adr/ADR-0029) · [GitHub](https://github.com/withvernier/vernier)

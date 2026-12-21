# Koordinator-Chat und Agentensteuerung

Der **Koordinator-Chat (`M`, `AgentChatOverlay`)** ist Verniers zentrale Steuerungsebene für parallele KI-Coding-Agenten ([ADR-0025](/adr/ADR-0025)), während Schichtanalysen, `Review Fatigue` und die `Hedwig`-Kalibrierung im separaten Overlay **Heute — Schicht (`S`, `TodayShiftOverlay`)** leben. Statt Terminal-Tabs manuell zu jonglieren oder überlappende `git worktree`-Pfade im Kopf zu behalten, kommunizierst du direkt mit dem Chief-Koordinator, prüfst Wellen im **Live-Agenten-Dock (`ChatLiveAgentsDock`)** samt `Wave Plan Preview` und steuerst Regeln zentral in den globalen **Einstellungen** — bei voller Durchsetzung aller **A0–A4**-Gates, `PreToolUse`-Hooks, `test-guard`-Invarianten und `ACP · Gatekeeper`.

Alle architektonischen Details stehen in [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029), [ADR-0035](/adr/ADR-0035), [ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0042](/adr/ADR-0042), [ADR-0043](/adr/ADR-0043) und [Konzepte-Übersicht (EN)](/concepts/overview).

## Aufbau des Koordinator-Chats (`M`) und der Schichtansicht (`S`)

Mit **`M`** öffnest du den **Koordinator-Chat (`AgentChatOverlay`)** an jeder Stelle in Sliding Desk; **`S`** öffnet das separate **`TodayShiftOverlay`** ([Details](/de/guide/sliding-desk)):

- **Live-Stream mit sofortigem Stop:** Antworten streamen in Echtzeit und überstehen ein Neuladen; **Stop** beendet den Prozess sofort und behält den bereits erzeugten Antwortteil im Verlauf.
- **Unteres Live-Agenten-Dock (`ChatLiveAgentsDock`) und `Wave Plan Preview` ([ADR-0035](/adr/ADR-0035)):** Zeigt Koordinator-Worker und manuelle Terminal-Läufe (`vrn agent start`) mit Live-Logs, Einzelstopp und 1-Klick-Start. Die interaktive **`Wave Plan Preview`**-Ansicht über `POST /api/waves/plan` zeigt vor dem Start deterministische **DAG-Schichten** (`Layer 1 -> Layer 2`), Pfadkollisionen (`exact` / `nested` / `glob`), eine Empfehlung für sequentielle Ausführung bei hoher Kopplung sowie eine einklappbare Vorschau des **`Shared Convention Block`**.
- **Sitzungsleiste und globale Einstellungen:** Links sind Gespräche nach Tagen gruppiert und durchsuchbar; die globalen **Einstellungen** in der oberen Leiste bündeln **Kontrolle**, **Runner** (inkl. `acp` / **`ACP · Gatekeeper`**) und **Journal**.

## Deterministischer MWIS-Scheduler, `BatchMergeDialog`, `BisectBatch` und `mergiraf`

- **MWIS-Wellenscheduler & DAG-Schichten ([ADR-0035](/adr/ADR-0035)):** Berechnet konfliktfreie kompatible Teile (`schedule.compatible`), genaue Wartegründe (`schedule.waiting`) und zerlegt Pfadüberschneidungen in deterministische DAG-Schichten; ein partieller Unique-Index (`coordinator_dispatch_active_uniq`) verhindert doppelte Starts desselben `(task_key, part_key)`.
- **`BatchMergeDialog` mit BLRD-Vorschau, `BisectBatch` und `mergiraf` ([ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0043](/adr/ADR-0043)):**
  - **BLRD-Planung (`POST /api/git/merge-batch/plan`):** Bewertet das Risiko eines Merge-Pakets und teilt große oder riskante Pakete automatisch in sichere Teilpakete auf (Anfangsfokus auf Bestätigen: `Enter` bestätigt, `Esc` bricht ab).
  - **`O(log N)`-Bisektion (`BisectBatch`):** Schlägt ein Paket-Check fehl, isoliert `BisectBatch` den Verursacher in `O(log N)` Schritten unter der strengen Invariante **`probe(Passed) == true`**, sodass nur verifiziert grüne Branches landen.
  - **Struktureller 3-Way-Merge (`mergiraf`, opt-in):** Mit `VRN_STRUCTURAL_MERGE=1` werden syntaktisch unabhängige Konflikte AST-basiert aufgelöst und anschließend erneut durch `A0` geprüft.

## Dispatch-Modi, Kontrollstufe `A0..A4` und `Hedwig`-Kalibrierung

| Modus | Verhalten | Einsatzbereich |
| :--- | :--- | :--- |
| **`suggest`** *(Standard)* | Berechnet die optimale Welle samt `Wave Plan Preview` und startet erst nach deinem 1-Klick im Dock. | Regulärer Alltag mit voller manueller Kontrolle. |
| **`armed`** | Startet vorbereitete, konfliktfreie Teile automatisch innerhalb von `max_parallel` und `wave_budget`; pausiert sauber bei erschöpftem Budget oder `FailFastBreaker`. | Abarbeitung vorbereiteter, unabhängiger Arbeitspakete. |
| **`paused`** | Stoppt alle neuen Dispatches und zeigt bei Circuit-Breaker-Auslösung den exakten Grund samt Reset in den Einstellungen. | Manuelle Pause, **Stop All** oder Fehleranalyse. |

Für die kumulative Skala **`Control Level A0..A4`** ([ADR-0029](/adr/ADR-0029)) und **`Hedwig`** ([ADR-0043](/adr/ADR-0043)) gilt:

- **`A0` bis `A4`:** Deterministische **A0**-Maschinenprüfungen (`Evaluator`, `test-guard`, `reflexion`, `erosion`) und 1-Klick-**Override / Veto / Undo** bleiben auf jeder Stufe zwingend aktiv.
- **Dynamische 12-Stunden-Kalibrierung `Hedwig` & Anti-Rubber-Stamp Guard:** Lebt im `TodayShiftOverlay` (`S`), kalibriert das Vertrauen für `A0–A4` über ein 12-Stunden-Fenster und **verbietet strikt automatische Delegation für `A3`, Hochrisiko-Änderungen oder bei erkannter `Review Fatigue`**.

## Drei-Schleifen-Architektur, Live-ACP-Runner und `Gatekeeper`

- **Drei Schleifen ([ADR-0021](/adr/ADR-0021)):** **Loop 1** (Quarantined Intake Spoke, 0 Tools) trennt rohe externe Signale; **Loop 2** (Event Coalescer & Chief-Koordinator) erstellt editierbare **Action Cards**; **Loop 3** prüft `expected_state_digest` und `EvaluateControlGate` serverseitig vor jeder Ausführung in `.worktrees/`.
- **Live-ACP-Runner & `Gatekeeper` ([ADR-0042](/adr/ADR-0042)):** Neben `codex`, `claude` und `agy` unterstützt **Einstellungen -> Runner** das Transportprofil **`acp`** (markiert mit dem Badge **`ACP · Gatekeeper`**). Zur Laufzeit erzwingt `Gatekeeper` **Write-Time-Prüfung von `AllowedPaths`**, **Read-only-MCP** sowie den **`LoopDetector`** gegen feststeckende Tool-Schleifen.
- **Strenge Sicherheitsgrenzen:** Alle `/api/coordinator/*`- und `/api/runners/*`-Endpunkte liefern für Agenten `403 Forbidden`; Worker erhalten eine bereinigte Umgebung ohne Operator-Tokens oder Hook-Bypass-Flags.

## Weiterführende Links

- [Erste Schritte](/de/guide/getting-started)
- [Sliding Desk und die Arbeitsbereiche](/de/guide/sliding-desk)
- [Externe Signale & Quarantäne (EN)](/guide/external-signals) · [Downloads (EN)](/guide/downloads)
- [C4-Architektur](/architecture/) · [OpenSpec](/specs/) · [ADR-0035](/adr/ADR-0035) · [ADR-0042](/adr/ADR-0042) · [ADR-0043](/adr/ADR-0043) · [GitHub](https://github.com/withvernier/vernier)

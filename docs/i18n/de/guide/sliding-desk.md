# Sliding Desk und die Arbeitsbereiche

**Sliding Desk** (`http://127.0.0.1:8791/`) ist das lokale Entscheidungscockpit von Vernier ohne dauerhafte Seitenleisten oder unübersichtliche Browser-Tabs. Aufgaben, Diffs, Pläne, ADRs und C4-Komponenten öffnen sich horizontal von links nach rechts als gleitende Blätter, während nummerierte Buchrücken deinen Arbeitskontext bewahren. Die Oberfläche bietet **12 adaptive OKLCH-Themes** (5 helle + 7 dunkle, WCAG AA+) und **9 Sprachen**.

Den architektonischen Hintergrund findest du in [Konzepte-Übersicht (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025), [ADR-0029](/adr/ADR-0029) und [ADR-0045](/adr/ADR-0045).

## Arbeitsbereiche, „Heute — Schicht“ und native Suche

Du wechselst jederzeit zwischen den Arbeitsbereichen, dem Schicht-Overlay **Heute (`S`)**, dem nativen macOS Spotlight und dem Stream-Filter, ohne deine geöffnete Blattkette zu verlieren:

| Bereich / Overlay | Zweck | Aufruf |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Horizontale Kette gleitender Blätter (Stream, Aufgabe, Diff, Plan, ADR, C4) mit fixiertem Anker und rechter **Links**-Leiste | Standardansicht (`H` fokussiert Stream, `O` öffnet Exposé) |
| **Koordinator-Chat** *(`AgentChatOverlay`)* | Live-Dialog mit dem Chief-Koordinator, Live-Agenten-Dock (`ChatLiveAgentsDock`) mit `Wave Plan Preview`, Sitzungsleiste und globalen Einstellungen ([Leitfaden](/de/guide/coordinator)) | `M` |
| **Heute — Schicht** *(`TodayShiftOverlay`)* | Parallelitäts- und Commit-Verlauf, `Review Fatigue` (`TodayShiftOversight`), `Hedwig`-Kalibrierung und **Top-Reibungsquellen der Schicht** (`TodayShiftFriction`) mit 1-Klick-Aufgabenerstellung | `S` |
| **Knowledge** *(`KnowledgeOverlay`)* | OpenSpec-Katalog, Live-Karten für **16 Systeminvarianten `INV-001..INV-016`** ([ADR-0044](/adr/ADR-0044)), ADR-Register, interaktive C4-Karte und Kontextzonen | `B` |
| **Graph** *(`GraphOverlay` / RealityGraph)* | Lebendiger Graph mit `Working-Set Dual Projection` ([ADR-0045](/adr/ADR-0045)), rechtem `Node Inspector` (`340 px`) inkl. `Code Pin`, Floating HUD und `Kind Lens` | `G` |
| **Suche (Spotlight / Stream / CLI)** | Natives macOS Spotlight über jedem Fenster (Aufgaben, Dokumente, Code, Befehle) plus Stream-Filter `/` und `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (Stream-Filter) |

## Natives macOS Spotlight, Themes und globale Einstellungen

- **Natives macOS Spotlight, Stream-Filter & CLI:** Unter macOS öffnet `⌃⌥Space` / `⌥⌘K` das native Spotlight-Fenster in `Vernier.app` auf Basis von PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) mit Präfixen `#` (Aufgaben), `@` (Dokumente), `/` (Code) und `>` (Befehle); im Browser filtert `/` den Stream und `vrn agent search` durchsucht denselben Index per CLI.
- **Globale Einstellungen, Themes und Dialogfokus:** In der oberen Leiste stehen der Kontrollstufen-Umschalter (`A0 | A1 | A2 | A3 | A4`), die globalen **Einstellungen** (**Kontrolle**, **Runner**, **Journal**) sowie **12 adaptive OKLCH-Themes** (5 helle + 7 dunkle, WCAG AA+). In `DeskApproveDialog` und `BatchMergeDialog` liegt der Anfangsfokus direkt auf der Bestätigen-Schaltfläche (`Enter` bestätigt, `Esc` bricht ab).

## Aufgabenkarte, `DiffSheet` und saubere Flussverbindungen

- **Aufgabenkarte mit klarer Gliederung:** Unter der Aufgabenstellung strukturieren fünf einklappbare neutrale Karten den Arbeitsstand: **Plan**, **Ergebnis**, **Prüfungen und Logs**, **Geänderte Dateien** und **Verlauf**.
- **Strukturiertes `DiffSheet` ([ADR-0034](/adr/ADR-0034), [ADR-0036](/adr/ADR-0036)):**
  - **Architectural Flow Order:** Sortiert Dateien in logischer Lesereihenfolge (`contracts -> domain -> adapters -> tests -> other`) und blendet generiertes Rauschen automatisch aus.
  - **`Intent vs. Diff Drift`-Banner und Schnellfilter:** Vergleicht geplante Pfade direkt mit dem Diff und bietet 1-Klick-Filterchips (**`Alle`**, **`Außerhalb Plan`**, **`Hohes Risiko`**, **`Nur Code`**, **`Überlebende Mutanten`**).
  - **Tastaturnavigation und Mutanten-Hinweise:** Mit **`[`** und **`]`** springst du zwischen sichtbaren Dateien; bei `l4_mutation_failed` zeigt `DiffSheet` eine Zusammenfassung und hebt überlebende Mutanten direkt zeilenweise im Diff hervor.
- **Lebendige Flussverbindungen ohne kreuzende Bögen:** Zwischen geöffneten Blättern verbinden ruhige Linien die aktiven Beziehungen, auch beim Umsortieren über Buchrücken (`1`-`6`) oder Drag-and-Drop.

## Heute — Schicht (`S`, `TodayShiftOverlay`)

Mit **`S`** öffnest du getrennt vom Koordinator-Chat (`M`) die Schichtübersicht **`TodayShiftOverlay`**:

- **Parallelitäts- und Commit-Diagramm:** Zeigt parallele Worker-Aktivität und gelandete Commits im Tagesverlauf.
- **`Review Fatigue` (`TodayShiftOversight`) und `Hedwig`-Kalibrierung ([ADR-0043](/adr/ADR-0043)):** Überwacht die Review-Ermüdung und zeigt die dynamische 12-Stunden-Kalibrierung für `A0–A4` direkt in `TodayShiftOverlay` statt in der oberen Leiste.
- **Top-Reibungsquellen (`TodayShiftFriction`):** Gruppiert wiederkehrende Blocker, `A0`-Fehler und Konflikte nach Kategorie und C4-Komponente — jede Reibungsquelle lässt sich mit einem Klick als neue Aufgabe anlegen.

## Stream, `KnowledgeOverlay` (`B`), `C4NodeSheet` und `GraphOverlay` (`G`)

- **Stream, fixierter Anker und Collision Radar:** **Stream** trennt **Awaiting Decision**, **External Signals** (inkl. `Git · main`) und **Recently in main**; Blatt `#1` bleibt fixiert, und die rechte **Links**-Leiste zeigt `!= Divergences` ([ADR-0016](/adr/ADR-0016)) mit automatischer Linsenwahl (`defaultLensForNode`) ganz oben.
- **Lebende Invarianten (`INV-001..INV-016`, [ADR-0044](/adr/ADR-0044)):** In `KnowledgeOverlay` (`B`) und `C4NodeSheet` zeigen Live-Karten alle **16 Systeminvarianten** mit Status sowie klickbarem Sprung direkt zur prüfenden Testdatei und OpenSpec-Spezifikation.
- **`GraphOverlay` (`G`, [ADR-0045](/adr/ADR-0045)):**
  - **`Working-Set Dual Projection`:** Fokussiert standardmäßig auf aktive Arbeit, zeigt einen Zähler ausgeblendeter Knoten und einen ehrlichen Leerzustand mit 1-Klick-Wechsel zum Vollgraphen.
  - **Rechter `Node Inspector` (`340 px`) und Floating HUD:** Ein Klick öffnet den Inspector inkl. eingebettetem **`Code Pin` (`PinnedCodeExcerpt`)**; die Szene unterstützt `drag-to-pan`, `Cmd/Ctrl+wheel`-Zoom, Floating HUD (`Zoom/Fit/Legend`), automatische Linsenwahl (`defaultLensForNode`) plus **`Kind Lens`** sowie `V` für **Desk Horizon** / **Layer Map**.

## Einheitliche Kontrollstufe (`Control Level A0..A4`)

Die Kontrollstufe im oberen Balken und in den Einstellungen folgt einer einheitlichen kumulativen Skala **A0..A4** ([ADR-0029](/adr/ADR-0029)). Deterministische **A0**-Maschinenprüfungen (`Evaluator`, `tree_sha`, `PreToolUse`, Secret-Scan, `test-guard`, `reflexion`, `erosion`) bleiben auf **jeder** Stufe zwingend Pflicht.

| Stufe | Zuständigkeit und kumulative Delegation |
| :--- | :--- |
| **A0** *(Standard)* | Nur automatische deterministische Maschinenprüfungen laufen selbstständig; alle Entscheidungen in **A1–A4** bleiben beim Operator. |
| **A1** | Delegiert Routine-Rückfragen (`vrn agent ask`) und risikoarme interne Eingänge servergeprüft an den Chief-Koordinator mit 1-Klick-Override. **A2–A4** bleiben beim Operator. |
| **A2** | Erweitert **A1** um die automatische Planfreigabe und Abnahme risikoarmer Teile (`<= 350 LOC`, 100% grüne **A0**-Prüfungen). **A3** und **A4** bleiben strikt beim Operator. |
| **A3** | Bei ausdrücklicher Wahl durch den Operator werden zusätzlich **A3**-Gates (kritische Entscheidungen, Hochrisiko-Diffs, geschützter Sicherheitsperimeter, `> 350 LOC`, Taint, Quarantäne) unter verbindlichen **A0**-Prüfungen und 1-Klick-Override delegiert. **A4**-Merges bleiben beim Operator. |
| **A4** | Erweitert **A3** um den lokalen Git-Merge nach `main` — geschützt durch Pflicht-**A0**-Checks, sauberen Zielbranch, Veto-Fenster und 1-Klick-Undo. |

Wichtige Tastenkürzel: `⌃⌥Space` / `⌥⌘K` (Spotlight), `/` (Stream-Filter), `M` (Koordinator-Chat), `S` (Heute — Schicht), `B` (Knowledge), `G` (Graph), `[` / `]` (Blatt- oder Dateinavigation im `DiffSheet`), `P` (Plan), `D` (Diff), `A` (Freigeben), `R` (Zurückweisen), `T` (Theme), `Esc` (Schließen).

## Weiterführende Links

- [Erste Schritte](/de/guide/getting-started)
- [Koordinator-Chat und Agentensteuerung](/de/guide/coordinator)
- [Downloads (EN)](/guide/downloads) · [C4-Architektur](/architecture/) · [OpenSpec](/specs/) · [ADR-Register](/adr/) · [GitHub](https://github.com/withvernier/vernier)

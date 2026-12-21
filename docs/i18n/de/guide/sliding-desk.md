# Sliding Desk und die vier Bereiche

**Sliding Desk** (`http://127.0.0.1:8791/`) ist das lokale Entscheidungscockpit von Vernier ohne dauerhafte Seitenleisten oder unübersichtliche Browser-Tabs. Aufgaben, Diffs, Pläne, ADRs und C4-Komponenten öffnen sich horizontal von links nach rechts als gleitende Blätter, während nummerierte Buchrücken deinen Arbeitskontext bewahren.

Den architektonischen Hintergrund findest du in [Konzepte-Übersicht (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025) und [ADR-0029](/adr/ADR-0029).

## Die vier Bereiche und die native Suche

Du wechselst jederzeit zwischen vier Arbeitsbereichen, dem nativen macOS Spotlight und dem Stream-Filter, ohne deine geöffnete Blattkette zu verlieren:

| Bereich | Zweck | Aufruf |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Horizontale Kette gleitender Blätter (Stream, Aufgabe, Diff, Plan, ADR, C4) mit fixiertem Anker und rechter **Links**-Leiste | Standardansicht (`H` fokussiert Stream, `O` öffnet Exposé) |
| **Koordinator-Chat** | Live-Dialog mit dem Chief-Koordinator, Live-Agenten-Dock über dem Eingabefeld, Sitzungsleiste und globale Einstellungen ([Leitfaden](/de/guide/coordinator)) | `M` oder `S` |
| **Knowledge (Wissen)** | Versionierter OpenSpec-Katalog, ADR-Register, interaktive C4-Karte und Kontextzonen | `B` |
| **Graph (RealityGraph)** | Bidirektionaler Graph über alle 5 Kontextschichten mit zwei deterministischen Linsen (`V` zum Umschalten) | `G` |
| **Suche (Spotlight / Stream / CLI)** | Natives macOS Spotlight über jedem Fenster (Aufgaben, Dokumente, Code, Befehle) plus Stream-Filter `/` und `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (Stream-Filter) |

## Natives macOS Spotlight, Stream-Filter und globale Einstellungen

- **Natives macOS Spotlight, Stream-Filter & CLI:** Das frühere Browser-Overlay `Cmd+K` wurde als Duplikat entfernt. Unter macOS öffnet `⌃⌥Space` / `⌥⌘K` das native Spotlight-Fenster in `Vernier.app` mit sofortiger, auf PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) basierender Suche und Präfixen `#` (Aufgaben), `@` (Dokumente: ADR, OpenSpec, C4), `/` (Code) und `>` (Befehle); im Browser filtert `/` den Stream und `vrn agent search` durchsucht denselben Index per CLI.
- **Globale Einstellungen in der oberen Leiste:** Neben dem Umschalter für die Kontrollstufe (`A0 | A1 | A2 | A3 | A4`) öffnet die globale **Einstellungen**-Schaltfläche in der oberen Leiste das Einstellungsfenster mit den Tabs **Kontrolle**, **Runner** und **Journal**.

## Aufgabenkarte, Diff-Blatt und saubere Flussverbindungen

- **Aufgabenkarte mit klarer Gliederung:** Unter der Aufgabenstellung strukturieren fünf einklappbare neutrale Karten den gesamten Arbeitsstand ohne visuelle Überladung: **Plan**, **Ergebnis**, **Prüfungen und Logs**, **Geänderte Dateien** und **Verlauf**.
- **Aufgeräumtes Diff-Blatt:** Das Diff-Blatt stellt Dateiänderungen und deterministische **A0**-Szenario-Nachweise klar gegenüber, ohne verschachtelte Rahmen.
- **Lebendige Flussverbindungen ohne kreuzende Bögen:** Zwischen geöffneten Blättern verbinden ruhige, nicht kreuzende Linien die aktiven Beziehungen, während du Blätter per Buchrücken (`1`-`6`) oder Drag-and-Drop neu anordnest.

## Stream, fixierter Anker und Collision Radar

- **Drei klare Spuren:** Das linke **Stream**-Blatt trennt **Awaiting Decision** (ausschließlich A1–A4-Entscheidungen), **External Signals** (quarantänierte `.eml`-, Jira- und externe KI-Nachrichten sowie direkte `Git · main`-Commits) und **Recently in main** (per `git_proof` verifizierte Commits).
- **Fixierter Anker:** Blatt `#1` wird selbst bei mehr als 6 offenen Blättern nicht verdrängt; ältere Zwischenblätter falten sich kompakt ein. Über `1`–`6` oder Klick auf die Buchrücken fokussierst du jedes Blatt direkt.
- **Links-Leiste und Collision Radar:** Rechts neben dem aktiven Blatt erscheinen priorisierte Verknüpfungen mit `!= Divergences` (einschließlich `concurrent_touch` bei parallelen Dateiänderungen, [ADR-0016](/adr/ADR-0016)) stets ganz oben.

## Zweilinsiger RealityGraph (`G`)

Mit `G` öffnest du das **RealityGraph**-Overlay; mit `V` schaltest du zwischen beiden deterministischen Ansichten um (ohne die normale `Tab`-Fokusnavigation zu blockieren):

1. **Desk Horizon (Standard):** Zeigt deinen offenen Blattpfad mit hervorgehobenem Hauptstrang, 1-Hop-Nachbarn und abgedunkeltem 2-Hop-Horizont (`<= 20` Knoten, `<= 35` Kanten).
2. **Layer Map (`V`):** Ordnet Knoten deterministisch in fünf Spalten an: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / !=`.

Ein Klick öffnet das Blatt rechts im Desk und kehrt zur Arbeitsfläche zurück; `Shift + Klick` hängt es an deine Spur an, ohne den Graphen zu verlassen.

## Einheitliche Kontrollstufe (`Control Level A0..A4`)

Die Kontrollstufe im oberen Balken und in den Einstellungen folgt einer einheitlichen kumulativen Skala **A0..A4** ([ADR-0029](/adr/ADR-0029)). Deterministische **A0**-Maschinenprüfungen (`Evaluator`, `tree_sha`, `PreToolUse`, Secret-Scan, `test-guard`, `reflexion`, `erosion`) bleiben auf **jeder** Stufe zwingend Pflicht.

| Stufe | Zuständigkeit und kumulative Delegation |
| :--- | :--- |
| **A0** *(Standard)* | Nur automatische deterministische Maschinenprüfungen laufen selbstständig; alle Entscheidungen in **A1–A4** bleiben beim Operator. |
| **A1** | Delegiert Routine-Rückfragen (`vrn agent ask`) und risikoarme interne Eingänge servergeprüft an den Chief-Koordinator mit 1-Klick-Override. **A2–A4** bleiben beim Operator. |
| **A2** | Erweitert **A1** um die automatische Planfreigabe und Abnahme risikoarmer Teile (`<= 350 LOC`, 100% grüne **A0**-Prüfungen). **A3** und **A4** bleiben strikt beim Operator. |
| **A3** | Bei ausdrücklicher Wahl durch den Operator werden zusätzlich **A3**-Gates (kritische Entscheidungen, Hochrisiko-Diffs, geschützter Sicherheitsperimeter, `> 350 LOC`, Taint, Quarantäne) unter verbindlichen **A0**-Prüfungen und 1-Klick-Override delegiert. **A4**-Merges bleiben beim Operator. |
| **A4** | Erweitert **A3** um den lokalen Git-Merge nach `main` (Fast-Forward oder kontaktloses `git merge-tree`) — geschützt durch Pflicht-**A0**-Checks, sauberen Zielbranch, konfigurierbares Veto-Fenster und 1-Klick-Rückgängigmachen (Undo). |

Wichtige Tastenkürzel: `⌃⌥Space` / `⌥⌘K` (natives macOS Spotlight), `/` (Stream-Filter), `M` / `S` (Koordinator-Chat / Heute), `P` (Plan), `D` (Diff), `A` (Freigeben), `R` (Zurückweisen), `T` (Hell/Dunkel), `Esc` (Overlay schließen).

## Weiterführende Links

- [Erste Schritte](/de/guide/getting-started)
- [Koordinator-Chat und Agentensteuerung](/de/guide/coordinator)
- [Downloads (EN)](/guide/downloads) · [C4-Architektur](/architecture/) · [OpenSpec](/specs/) · [ADR-Register](/adr/) · [GitHub](https://github.com/withvernier/vernier)

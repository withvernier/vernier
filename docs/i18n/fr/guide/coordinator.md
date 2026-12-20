# Chat Coordinateur et gestion des agents

Le **Chat Coordinateur (`M` / `S`)** est le plan d'orchestration de Vernier pour exécuter plusieurs agents IA en parallèle ([ADR-0025](/adr/ADR-0025)). Au lieu de gérer manuellement vos onglets de terminal et les chevauchements de `git worktree`, vous dialoguez avec le Chief Coordinator, surveillez chaque worker actif dans le **dock inférieur des agents actifs** au-dessus du champ de saisie et ajustez vos règles dans la fenêtre globale **Paramètres**, tout en préservant l'ensemble des jalons **A0–A4**, hooks `PreToolUse` et invariants `test-guard`.

L'architecture complète est décrite dans [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029) et [Vue d'ensemble des concepts (EN)](/concepts/overview).

## Interface du Chat Coordinateur (`M` / `S`)

Appuyez sur `M` ou `S` depuis n'importe où dans Sliding Desk pour ouvrir le **Chat Coordinateur** :

- **Flux en direct avec bouton Stop :** Les réponses du Chief Coordinator s'affichent en streaming temps réel et résistent aux rechargements ou coupures brèves. Le bouton **Stop** interrompt immédiatement le processus en cours tout en conservant la réponse partielle déjà générée dans l'historique.
- **Dock inférieur repliable des agents actifs :** Placé juste au-dessus du champ de saisie, il rassemble les workers lancés par le Coordinateur et vos lancements manuels depuis le terminal (`vrn agent start`), avec journaux en direct intégrés, arrêt individuel et lancement de vague en 1 clic. Il reste masqué lorsqu'aucun agent ni aucune vague n'est en cours.
- **Rail de sessions groupé par jour avec recherche :** À gauche, toutes les conversations sont regroupées chronologiquement par journée avec une barre de recherche pour retrouver instantanément une discussion antérieure.
- **Fenêtre globale Paramètres (bouton dans la barre supérieure) :** Regroupe les réglages en trois onglets : **Contrôle** (niveau de contrôle `A0..A4`, mode de dispatch, limite de parallélisme, budget de vague, fenêtre de veto, arrêt d'urgence **Stop All**), **Runners** (détection automatique de `codex`, `claude`, `agy`, test **Dry-Run** et état des hooks) et **Journal** (historique des tours, décisions déléguées et pauses de sécurité).

## Ordonnanceur déterministe MWIS

Au cœur du Coordinateur, un ordonnanceur **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) recalcule les travaux éligibles après chaque révision significative :

1. **Parties compatibles (`schedule.compatible`) :** Parties dotées d'un plan **A2** approuvé dont les `allowed_paths` sont deux à deux disjoints et sans recouvrement avec les exécutions actives.
2. **Parties en attente (`schedule.waiting`) :** Parties bloquées avec leur motif exact (chevauchement de chemins, dépendance `R1 -> R2` inachevée, escalade **A3** ouverte ou plan non validé).
3. **Unicité garantie par la base :** Un index unique partiel (`coordinator_dispatch_active_uniq`) dans PostgreSQL 17 empêche deux exécutions actives simultanées pour le même couple `(task_key, part_key)`.

## Modes de dispatch et niveau de contrôle cumulatif (`Control Level A0..A4`)

Le **mode de dispatch** régit le lancement des workers, tandis que le **niveau de contrôle (`A0..A4`)** ([ADR-0029](/adr/ADR-0029)) détermine de manière cumulative quels jalons d'approbation peuvent être délégués sous vérification serveur :

| Mode | Comportement | Usage recommandé |
| :--- | :--- | :--- |
| **`suggest`** *(par défaut)* | Calcule la vague MWIS optimale et propose un lancement en 1 clic dans le dock des agents actifs. Aucun worker ne démarre sans votre clic. | Travail quotidien avec validation manuelle de chaque vague. |
| **`armed`** | Démarre automatiquement les parties compatibles préparées dans les limites `max_parallel` et `wave_budget`. Se met en pause proprement si le budget est atteint ou si `FailFastBreaker` se déclenche. Les délégations d'approbation suivent strictement le **niveau de contrôle (`A0..A4`)** choisi par l'opérateur. | Exécution par lots de tâches indépendantes déjà préparées. |
| **`paused`** | Suspend tout nouveau lancement. En cas d'arrêt par disjoncteur, les paramètres globaux affichent la cause exacte et le bouton de réinitialisation. | Pause manuelle, arrêt d'urgence **Stop All** ou diagnostic d'incident. |

Principes de l'échelle cumulative **`Control Level A0..A4`** :

- **`A0` (par défaut) :** Seules les vérifications machine déterministes tournent automatiquement ; l'opérateur valide tous les jalons **A1–A4**.
- **`A1..A4` (cumulatif sur choix explicite de l'opérateur) :** Chaque niveau étend la délégation vérifiée côté serveur au palier suivant (`A1` clarifications et entrées internes à faible risque, `A2` plans et livrables verts, `A3` jalons critiques/haut risque/périmètre/taint/quarantaine uniquement si `A3`/`A4` est sélectionné, `A4` fusion Git locale avec fenêtre de veto).
- **Invariants permanents :** Les vérifications machine **A0** (`Evaluator`, `test-guard`, `reflexion`, `erosion`) ainsi que **Override / Veto / Undo** en 1 clic restent toujours actifs quel que soit le niveau.

## Coordinateur Chief à trois boucles et quarantaine d'entrée

Selon [ADR-0021](/adr/ADR-0021), Vernier isole strictement les entrées externes non fiables de l'orchestration privilégiée :

1. **Boucle 1 — Quarantined Intake Spoke (0 outil) :** Traite les `.eml`, Jira, MCP et notes externes sans aucun accès aux outils afin de produire des résumés structurés `IntakeBrief`, empêchant toute injection indirecte de prompt.
2. **Boucle 2 — Event Coalescer et Chief Coordinator :** Regroupe les événements SSE selon les priorités `P0..P3` dans un budget d'intervention humaine de `10–18%` et prépare des **Action Cards** éditables (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_a3`, `gate_decision`) avec justification vérifiable et alternative contrastée.
3. **Boucle 3 — Plan d'exécution déterministe :** Lors de l'approbation d'une Action Card, vérifie `expected_state_digest` (`409 Conflict` sur état obsolète), évalue les invariants serveur via `EvaluateControlGate` puis exécute chaque worker dans son `.worktrees/` et son groupe de processus `-pgid`.

## Runners CLI et frontières de sécurité

- **Profils intégrés :** Prise en charge native de `codex`, `claude` et `agy`, avec détection automatique des binaires, vérification **Dry-Run** dans l'onglet **Runners** des paramètres globaux et suivi des journaux en direct dans le dock des agents du Chat Coordinateur.
- **Strictement réservé à l'opérateur :** Tous les endpoints `/api/coordinator/*` et `/api/runners/*` renvoient `403 Forbidden` aux identités `agent` et `connector`. Aucun agent ne peut relever le niveau de contrôle ni activer `armed`.
- **Environnement assaini et garde-fous :** Les workers reçoivent uniquement une liste blanche de variables d'environnement (`VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` et les variables de contournement de hooks sont retirés) ; le watchdog et `FailFastBreaker` stoppent les défaillances en cascade.

## Pour aller plus loin

- [Démarrage rapide](/fr/guide/getting-started)
- [Sliding Desk et les quatre espaces](/fr/guide/sliding-desk)
- [Signaux externes et quarantaine (EN)](/guide/external-signals) · [Téléchargements (EN)](/guide/downloads)
- [Architecture C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [ADR-0029](/adr/ADR-0029) · [GitHub](https://github.com/withvernier/vernier)

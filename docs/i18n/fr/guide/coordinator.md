# Coordinateur intégré et HQ

**HQ** (le Coordinateur intégré dans `vrn-desk`) est le plan d'orchestration de Vernier pour exécuter plusieurs agents IA en parallèle. Au lieu de gérer manuellement vos onglets de terminal et les chevauchements de `git worktree`, vous pilotez des vagues sans conflit, des profils CLI et des budgets de vague depuis un seul poste, tout en préservant l'ensemble des jalons **L0–L4**, hooks `PreToolUse` et invariants `test-guard`.

L'architecture complète est décrite dans [ADR-0021](/adr/ADR-0021) et [Vue d'ensemble des concepts (EN)](/concepts/overview).

## Ordonnanceur déterministe MWIS

Au cœur du Coordinateur, un ordonnanceur **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) recalcule les travaux éligibles après chaque révision significative :

1. **Parties compatibles (`schedule.compatible`) :** Parties dotées d'un plan **L2** approuvé dont les `allowed_paths` sont deux à deux disjoints et sans recouvrement avec les exécutions actives.
2. **Parties en attente (`schedule.waiting`) :** Parties bloquées avec leur motif exact (chevauchement de chemins, dépendance `R1 -> R2` inachevée, escalade **L3** ouverte ou plan non validé).
3. **Unicité garantie par la base :** Un index unique partiel (`coordinator_dispatch_active_uniq`) dans PostgreSQL 17 empêche deux exécutions actives simultanées pour le même couple `(task_key, part_key)`.

## Trois modes du Coordinateur

Changez de mode depuis la barre supérieure ou dans **HQ** :

| Mode | Comportement | Usage recommandé |
| :--- | :--- | :--- |
| **`suggest`** (par défaut) | Calcule la vague MWIS optimale et affiche les propositions. Aucun worker ne démarre tant que vous ne cliquez pas sur **Launch**. | Travail quotidien avec validation manuelle de chaque vague. |
| **`armed`** | Démarre automatiquement les parties compatibles à faible risque dans les limites `max_parallel` et `wave_budget`. Se met en pause si le budget est atteint ou si `FailFastBreaker` se déclenche. Les décisions **L1–L4** et Action Cards à haut risque ne s'exécutent jamais automatiquement. | Exécution par lots de tâches indépendantes déjà approuvées. |
| **`paused`** | Suspend tout nouveau lancement. En cas d'arrêt par disjoncteur, HQ affiche la cause exacte et le bouton de réinitialisation. | Pause manuelle, arrêt d'urgence **Stop All** ou diagnostic d'incident. |

## Coordinateur Chief à trois boucles et quarantaine d'entrée

Selon [ADR-0021](/adr/ADR-0021), Vernier isole strictement les entrées externes non fiables de l'orchestration privilégiée :

1. **Boucle 1 — Quarantined Intake Spoke (0 outil) :** Traite les `.eml`, Jira, MCP et notes externes sans aucun accès aux outils afin de produire des résumés structurés `IntakeBrief`, empêchant toute injection indirecte de prompt.
2. **Boucle 2 — Event Coalescer et Chief Coordinator :** Regroupe les événements SSE selon les priorités `P0..P3` dans un budget d'intervention humaine de `10–18%` et prépare des **Action Cards** éditables (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_l3`) assorties d'une alternative contrastée pour les actions sensibles.
3. **Boucle 3 — Plan d'exécution déterministe :** Lors de l'approbation d'une Action Card, vérifie `expected_state_digest` (`409 Conflict` sur état obsolète) puis exécute chaque worker dans son `.worktrees/` et son groupe de processus `-pgid`.

## Runners CLI et frontières de sécurité

- **Profils intégrés :** Prise en charge native de `codex`, `claude` et `agy`, avec détection automatique des binaires, vérification **Dry-Run** et suivi des journaux en direct.
- **Strictement réservé à l'opérateur :** Tous les endpoints `/api/coordinator/*` et `/api/runners/*` renvoient `403 Forbidden` aux identités `agent` et `connector`.
- **Environnement assaini et garde-fous :** Les workers reçoivent uniquement une liste blanche de variables d'environnement (`VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` et les variables de contournement de hooks sont retirés) ; le watchdog et `FailFastBreaker` stoppent les défaillances en cascade.

## Pour aller plus loin

- [Démarrage rapide](/fr/guide/getting-started)
- [Sliding Desk et les quatre espaces](/fr/guide/sliding-desk)
- [Signaux externes et quarantaine (EN)](/guide/external-signals) · [Téléchargements (EN)](/guide/downloads)
- [Architecture C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [GitHub](https://github.com/withvernier/vernier)

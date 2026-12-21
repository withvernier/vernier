# Chat Coordinateur et gestion des agents

Le **Chat Coordinateur (`M`, `AgentChatOverlay`)** est le plan d'orchestration de Vernier pour exécuter plusieurs agents IA en parallèle ([ADR-0025](/adr/ADR-0025)), tandis que l'analyse de session, `Review Fatigue` et la calibration `Hedwig` résident dans **Aujourd'hui — session (`S`, `TodayShiftOverlay`)**. Au lieu de gérer manuellement vos onglets de terminal et les chevauchements de `git worktree`, vous dialoguez avec le Chief Coordinator, vérifiez les vagues dans le **dock inférieur (`ChatLiveAgentsDock`)** doté de `Wave Plan Preview` et ajustez vos règles dans **Paramètres**, en conservant tous les jalons **A0–A4**, `PreToolUse`, `test-guard` et `ACP · Gatekeeper`.

L'architecture complète est décrite dans [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029), [ADR-0035](/adr/ADR-0035), [ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0042](/adr/ADR-0042), [ADR-0043](/adr/ADR-0043) et [Vue d'ensemble des concepts (EN)](/concepts/overview).

## Interface du Chat Coordinateur (`M`) et vue session (`S`)

Appuyez sur **`M`** depuis n'importe où dans Sliding Desk pour ouvrir le **Chat Coordinateur (`AgentChatOverlay`)** ; appuyez sur **`S`** pour ouvrir **`TodayShiftOverlay`** ([détails](/fr/guide/sliding-desk)) :

- **Flux en direct avec bouton Stop :** Les réponses s'affichent en streaming temps réel et résistent aux rechargements ; **Stop** interrompt immédiatement le processus tout en conservant la réponse partielle générée.
- **Dock inférieur (`ChatLiveAgentsDock`) et `Wave Plan Preview` ([ADR-0035](/adr/ADR-0035)) :** Rassemble les workers du Coordinateur et les lancements manuels (`vrn agent start`) avec journaux en direct et démarrage en 1 clic. Le panneau interactif **`Wave Plan Preview`** via `POST /api/waves/plan` prévisualise les **couches DAG** déterministes (`Layer 1 -> Layer 2`), les collisions de chemins (`exact` / `nested` / `glob`), la recommandation d'exécution séquentielle en cas de fort couplage et un aperçu repliable du **`Shared Convention Block`**.
- **Rail de sessions et Paramètres globaux :** Regroupe les conversations par jour avec recherche ; la fenêtre globale **Paramètres** réunit **Contrôle**, **Runners** (dont `acp` / **`ACP · Gatekeeper`**) et **Journal**.

## Ordonnanceur MWIS, `BatchMergeDialog`, `BisectBatch` et `mergiraf`

- **Ordonnanceur MWIS et couches DAG ([ADR-0035](/adr/ADR-0035)) :** Calcule les parties compatibles (`schedule.compatible`), les motifs exacts d'attente (`schedule.waiting`) et découpe les conflits en couches DAG ; un index unique partiel (`coordinator_dispatch_active_uniq`) empêche deux exécutions actives sur un même `(task_key, part_key)`.
- **`BatchMergeDialog` avec aperçu BLRD, `BisectBatch` et `mergiraf` ([ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0043](/adr/ADR-0043)) :**
  - **Planification BLRD (`POST /api/git/merge-batch/plan`) :** Évalue le risque du lot et le découpe en sous-lots sûrs avant fusion (focus initial sur confirmer : `Enter` confirme, `Esc` annule).
  - **Bissection `BisectBatch` en `O(log N)` :** En cas d'échec du lot, `BisectBatch` isole la branche fautive en `O(log N)` étapes sous l'invariant strict **`probe(Passed) == true`**, garantissant que chaque branche intégrée passe les vérifications.
  - **Fusion structurelle 3-way (`mergiraf`, opt-in) :** Avec `VRN_STRUCTURAL_MERGE=1`, résout les conflits syntaxiquement indépendants au niveau AST avant une nouvelle validation `A0`.

## Modes de dispatch, niveau de contrôle `A0..A4` et calibration `Hedwig`

| Mode | Comportement | Usage recommandé |
| :--- | :--- | :--- |
| **`suggest`** *(par défaut)* | Calcule la vague optimale avec `Wave Plan Preview` et attend votre clic dans le dock avant tout démarrage. | Travail quotidien avec validation manuelle de chaque vague. |
| **`armed`** | Démarre automatiquement les parties compatibles dans les limites `max_parallel` et `wave_budget` ; se met en pause proprement si le budget est atteint ou si `FailFastBreaker` se déclenche. | Exécution par lots de tâches indépendantes déjà préparées. |
| **`paused`** | Suspend tout nouveau lancement et affiche la cause exacte ainsi que la réinitialisation en cas de disjoncteur. | Pause manuelle, **Stop All** ou diagnostic d'incident. |

Principes de **`Control Level A0..A4`** ([ADR-0029](/adr/ADR-0029)) et **`Hedwig`** ([ADR-0043](/adr/ADR-0043)) :

- **`A0` à `A4` :** Les vérifications machine **A0** (`Evaluator`, `test-guard`, `reflexion`, `erosion`) ainsi que **Override / Veto / Undo** en 1 clic restent obligatoires à chaque niveau.
- **Calibration dynamique `Hedwig` (12 h) et Anti-Rubber-Stamp Guard :** Située dans `TodayShiftOverlay` (`S`), elle calibre la confiance `A0–A4` sur 12 heures et **interdit strictement l'auto-délégation pour `A3`, les changements à haut risque ou en présence de `Review Fatigue`**.

## Coordinateur à trois boucles, runner ACP en direct et `Gatekeeper`

- **Trois boucles ([ADR-0021](/adr/ADR-0021)) :** **Boucle 1** (Quarantined Intake Spoke, 0 outil) isole les signaux externes ; **Boucle 2** (Event Coalescer et Chief Coordinator) prépare des **Action Cards** éditables ; **Boucle 3** valide `expected_state_digest` et `EvaluateControlGate` côté serveur avant l'exécution dans `.worktrees/`.
- **Runner ACP en direct et `Gatekeeper` ([ADR-0042](/adr/ADR-0042)) :** Outre `codex`, `claude` et `agy`, **Paramètres -> Runners** prend en charge le profil **`acp`** (badge **`ACP · Gatekeeper`**), assurant le contrôle à l'écriture de **`AllowedPaths`**, **MCP en lecture seule** et **`LoopDetector`** contre les boucles bloquées.
- **Frontières strictes :** `/api/coordinator/*` et `/api/runners/*` renvoient `403 Forbidden` aux agents ; les workers reçoivent un environnement assaini sans jetons opérateur ni contournement de hooks.

## Pour aller plus loin

- [Démarrage rapide](/fr/guide/getting-started)
- [Sliding Desk et les espaces de travail](/fr/guide/sliding-desk)
- [Signaux externes et quarantaine (EN)](/guide/external-signals) · [Téléchargements (EN)](/guide/downloads)
- [Architecture C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0035](/adr/ADR-0035) · [ADR-0042](/adr/ADR-0042) · [ADR-0043](/adr/ADR-0043) · [GitHub](https://github.com/withvernier/vernier)

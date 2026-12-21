# Chat do Coordenador e gestão de agentes

O **Chat do Coordenador (`M`, `AgentChatOverlay`)** é o plano de orquestração do Vernier para executar agentes de programação IA em paralelo ([ADR-0025](/adr/ADR-0025)), enquanto a análise do turno, `Review Fatigue` e a calibração `Hedwig` ficam em **Hoje — turno (`S`, `TodayShiftOverlay`)**. Você conversa com o Chief Coordinator, valida ondas no **dock inferior (`ChatLiveAgentsDock`)** com `Wave Plan Preview` e ajusta regras nas **Configurações**, mantendo todos os portões **A0–A4**, `PreToolUse`, `test-guard` e `ACP · Gatekeeper`.

Veja os detalhes em [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029), [ADR-0035](/adr/ADR-0035), [ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0042](/adr/ADR-0042), [ADR-0043](/adr/ADR-0043) e [Visão geral de conceitos (EN)](/concepts/overview).

## Interface do Chat do Coordenador (`M`) e turno (`S`)

Pressione **`M`** em qualquer ponto do Sliding Desk para abrir o **Chat do Coordenador (`AgentChatOverlay`)**; pressione **`S`** para abrir **`TodayShiftOverlay`** ([detalhes](/pt/guide/sliding-desk)):

- **Streaming ao vivo com botão Stop:** As respostas são transmitidas em tempo real e sobrevivem a recarregamentos; **Stop** interrompe imediatamente o processo e mantém a resposta parcial gerada no histórico.
- **Dock inferior (`ChatLiveAgentsDock`) e `Wave Plan Preview` ([ADR-0035](/adr/ADR-0035)):** Reúne workers do Coordenador e execuções manuais (`vrn agent start`) com logs ao vivo e disparo em 1 clique. O painel interativo **`Wave Plan Preview`** sobre `POST /api/waves/plan` antecipa **camadas DAG** determinísticas (`Layer 1 -> Layer 2`), colisões de caminhos (`exact` / `nested` / `glob`), recomendação de execução sequencial quando o acoplamento é alto e prévia recolhível do **`Shared Convention Block`**.
- **Trilho de sessões e Configurações globais:** Agrupa conversas por dia com busca; a janela global de **Configurações** concentra **Controle**, **Runners** (incluindo `acp` / **`ACP · Gatekeeper`**) e **Diário**.

## Agendador MWIS, `BatchMergeDialog`, `BisectBatch` e `mergiraf`

- **Agendador MWIS e camadas DAG ([ADR-0035](/adr/ADR-0035)):** Calcula partes compatíveis (`schedule.compatible`), motivos de espera (`schedule.waiting`) e camadas DAG sem conflito; um índice único parcial (`coordinator_dispatch_active_uniq`) impede envios duplicados do mesmo `(task_key, part_key)`.
- **`BatchMergeDialog` com prévia BLRD, `BisectBatch` e `mergiraf` ([ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0043](/adr/ADR-0043)):**
  - **Prévia BLRD (`POST /api/git/merge-batch/plan`):** Avalia o risco do lote e divide conjuntos arriscados em sublotes seguros antes do merge (foco inicial no botão confirmar: `Enter` confirma, `Esc` cancela).
  - **Bisseção `BisectBatch` em `O(log N)`:** Se a verificação conjunta falhar, `BisectBatch` isola o culpado em `O(log N)` passos garantindo o invariante estrito **`probe(Passed) == true`** para cada branch aceita.
  - **Merge estrutural 3-way (`mergiraf`, opt-in):** Com `VRN_STRUCTURAL_MERGE=1`, resolve conflitos sintaticamente independentes em nível de AST antes de validar novamente os controles `A0`.

## Modos de despacho, nível de controle `A0..A4` e calibração `Hedwig`

| Modo | Comportamento | Quando usar |
| :--- | :--- | :--- |
| **`suggest`** *(padrão)* | Calcula a onda ideal com `Wave Plan Preview` e aguarda seu clique no dock para iniciar. | Fluxo diário com controle manual total sobre cada onda. |
| **`armed`** | Inicia automaticamente partes compatíveis dentro de `max_parallel` e `wave_budget`; pausa com motivo claro ao atingir o orçamento ou quando `FailFastBreaker` dispara. | Execução em lote de tarefas independentes já preparadas. |
| **`paused`** | Suspende novos envios e exibe o motivo exato e o botão de reset quando pausado pelo circuit breaker. | Pausa manual, **Stop All** ou investigação de falhas. |

Regras de **`Control Level A0..A4`** ([ADR-0029](/adr/ADR-0029)) e **`Hedwig`** ([ADR-0043](/adr/ADR-0043)):

- **`A0` a `A4`:** As verificações determinísticas **A0** (`Evaluator`, `test-guard`, `reflexion`, `erosion`) e **Override / Veto / Undo** em 1 clique são obrigatórias em todos os níveis.
- **Calibração dinâmica `Hedwig` (12 h) e Anti-Rubber-Stamp Guard:** Vive no `TodayShiftOverlay` (`S`), calibra a confiança `A0–A4` em janela de 12 horas e **proíbe estritamente autodelegar `A3`, alterações de alto risco ou sob `Review Fatigue`**.

## Coordenador de três ciclos, runner ACP ao vivo e `Gatekeeper`

- **Três ciclos ([ADR-0021](/adr/ADR-0021)):** **Ciclo 1** (Quarantined Intake Spoke, 0 ferramentas) isola sinais externos; **Ciclo 2** (Event Coalescer e Chief Coordinator) gera **Action Cards** editáveis; **Ciclo 3** valida `expected_state_digest` e `EvaluateControlGate` no servidor antes de executar em `.worktrees/`.
- **Runner ACP ao vivo e `Gatekeeper` ([ADR-0042](/adr/ADR-0042)):** Além de `codex`, `claude` e `agy`, **Configurações -> Runners** suporta o perfil **`acp`** (selo **`ACP · Gatekeeper`**), aplicando controle em tempo de escrita de **`AllowedPaths`**, **MCP somente leitura** e **`LoopDetector`** contra loops travados.
- **Fronteiras estritas:** `/api/coordinator/*` e `/api/runners/*` retornam `403 Forbidden` a agentes; workers recebem ambiente higienizado sem tokens de operador ou variáveis de contorno de hooks.

## Leituras relacionadas

- [Primeiros passos](/pt/guide/getting-started)
- [Sliding Desk e os espaços de trabalho](/pt/guide/sliding-desk)
- [Sinais externos e quarentena (EN)](/guide/external-signals) · [Downloads (EN)](/guide/downloads)
- [Arquitetura C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0035](/adr/ADR-0035) · [ADR-0042](/adr/ADR-0042) · [ADR-0043](/adr/ADR-0043) · [GitHub](https://github.com/withvernier/vernier)

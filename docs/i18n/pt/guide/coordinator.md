# Chat do Coordenador e gestão de agentes

O **Chat do Coordenador (`M` / `S`)** é o plano de orquestração do Vernier para executar agentes de programação IA em paralelo ([ADR-0025](/adr/ADR-0025)). Em vez de alternar manualmente entre abas de terminal e acompanhar conflitos de `git worktree`, você conversa diretamente com o Chief Coordinator, acompanha cada execução no **dock inferior de agentes ativos** acima do campo de mensagem e ajusta regras na janela global de **Configurações**, preservando todos os portões **A0–A4**, hooks `PreToolUse` e invariantes `test-guard`.

Veja a especificação completa em [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029) e [Visão geral de conceitos (EN)](/concepts/overview).

## Interface do Chat do Coordenador (`M` / `S`)

Pressione `M` ou `S` em qualquer ponto do Sliding Desk para abrir o **Chat do Coordenador**:

- **Streaming ao vivo com botão Stop:** As respostas são transmitidas em tempo real e sobrevivem a recarregamentos ou reconexões curtas. O botão **Stop** interrompe imediatamente o processo em execução e mantém no histórico a resposta parcial já gerada.
- **Dock inferior recolhível de agentes ativos:** Logo acima do campo de entrada, reúne tanto workers iniciados pelo Coordenador quanto execuções manuais via terminal (`vrn agent start`), com logs ao vivo integrados, parada individual e disparo de onda em 1 clique. Fica oculto quando não há execuções ativas nem ondas pendentes.
- **Trilho de sessões agrupado por dia com busca:** Na lateral esquerda, organiza todas as conversas por data e oferece busca rápida para retomar sessões anteriores.
- **Janela global de Configurações (botão na barra superior):** Reúne os controles em três abas: **Controle** (nível de controle `A0..A4`, modo de despacho, limite paralelo, orçamento de onda, janela de veto e parada de emergência **Stop All**), **Runners** (detecção automática de `codex`, `claude`, `agy`, teste **Dry-Run** e status de hooks) e **Diário** (histórico de turnos, decisões delegadas e pausas de segurança).

## Agendador determinístico MWIS

O núcleo do Coordenador usa um agendador determinístico **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) que recalcula o trabalho elegível a cada mudança relevante de revisão:

1. **Partes compatíveis (`schedule.compatible`):** Partes com plano **A2** aprovado cujos `allowed_paths` são disjuntos entre si e sem conflito com execuções ativas.
2. **Partes em espera (`schedule.waiting`):** Partes bloqueadas acompanhadas do motivo exato (sobreposição de caminhos, dependência `R1 -> R2` pendente, escalonamento **A3** aberto ou plano não aprovado).
3. **Unicidade garantida no banco:** Um índice único parcial (`coordinator_dispatch_active_uniq`) no PostgreSQL 17 impede dois envios ativos simultâneos para o mesmo par `(task_key, part_key)`.

## Modos de despacho e nível de controle cumulativo (`Control Level A0..A4`)

O **modo de despacho** controla quem inicia os workers, enquanto o **nível de controle (`A0..A4`)** ([ADR-0029](/adr/ADR-0029)) define de forma cumulativa quais portões de aprovação podem ser delegados sob verificação no servidor:

| Modo | Comportamento | Quando usar |
| :--- | :--- | :--- |
| **`suggest`** *(padrão)* | Calcula a onda MWIS ideal e oferece lançamento em 1 clique no dock de agentes ativos. Nenhum worker inicia sem seu clique. | Fluxo diário com controle manual total sobre cada onda. |
| **`armed`** | Inicia automaticamente partes compatíveis preparadas dentro de `max_parallel` e `wave_budget`. Pausa com motivo claro ao atingir o orçamento ou quando o `FailFastBreaker` dispara. A delegação de portões segue estritamente o **nível de controle (`A0..A4`)** escolhido pelo operador. | Execução em lote de tarefas independentes já preparadas. |
| **`paused`** | Suspende novos envios. Se pausado pelo circuit breaker, as configurações globais mostram o motivo exato e o botão de reset. | Pausa manual, parada emergencial **Stop All** ou investigação de falhas. |

Regras da escala cumulativa **`Control Level A0..A4`**:

- **`A0` (padrão):** Apenas verificações determinísticas de máquina rodam automaticamente; o operador decide todos os portões **A1–A4**.
- **`A1..A4` (cumulativo por escolha explícita do operador):** Cada nível expande a delegação verificada pelo servidor para o degrau seguinte (`A1` esclarecimentos e entradas internas de baixo risco, `A2` planos e entregas verdes, `A3` decisões críticas/alto risco/perímetro/taint/quarentena somente ao selecionar `A3`/`A4`, `A4` merge Git local com janela de veto).
- **Garantias permanentes:** As verificações determinísticas **A0** (`Evaluator`, `test-guard`, `reflexion`, `erosion`) e os controles de **Override / Veto / Undo** em 1 clique permanecem ativos em todos os níveis.

## Coordenador Chief de três ciclos e quarentena de entrada

Conforme o [ADR-0021](/adr/ADR-0021), o Vernier separa rigorosamente entradas externas não confiáveis da orquestração privilegiada em três ciclos:

1. **Ciclo 1 — Quarantined Intake Spoke (0 ferramentas):** Processa `.eml`, Jira, MCP e notas externas sem nenhum acesso a ferramentas, gerando resumos estruturados `IntakeBrief` para impedir injeção indireta de prompts.
2. **Ciclo 2 — Event Coalescer e Chief Coordinator:** Agrupa rajadas de eventos SSE por prioridade `P0..P3` dentro de um orçamento de intervenção humana de `10–18%` e cria **Action Cards** editáveis (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_a3`, `gate_decision`) com justificativa verificável e alternativa contrastiva.
3. **Ciclo 3 — Plano de execução determinístico:** Ao aprovar um Action Card, valida `expected_state_digest` (`409 Conflict` em estado desatualizado), checa os invariantes no servidor via `EvaluateControlGate` e executa cada worker em seu `.worktrees/` e grupo de processos `-pgid`.

## Runners CLI e fronteiras de segurança

- **Perfis nativos:** Suporte pronto para `codex`, `claude` e `agy`, com detecção automática de binários, verificação **Dry-Run** na aba **Runners** das configurações globais e logs ao vivo no dock de agentes do Chat do Coordenador.
- **Exclusivo do operador:** Todos os endpoints `/api/coordinator/*` e `/api/runners/*` retornam `403 Forbidden` para credenciais `agent` e `connector`. Nenhum agente pode elevar o nível de controle ou ativar `armed`.
- **Ambiente higienizado e proteção contra falhas:** Workers filhos recebem apenas variáveis de ambiente permitidas (removendo `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` e variáveis de contorno de hooks); o watchdog e o `FailFastBreaker` contêm falhas em cascata.

## Leituras relacionadas

- [Primeiros passos](/pt/guide/getting-started)
- [Sliding Desk e os quatro espaços](/pt/guide/sliding-desk)
- [Sinais externos e quarentena (EN)](/guide/external-signals) · [Downloads (EN)](/guide/downloads)
- [Arquitetura C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [ADR-0029](/adr/ADR-0029) · [GitHub](https://github.com/withvernier/vernier)

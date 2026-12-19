# Coordenador integrado e HQ

**HQ** (o Coordenador integrado ao `vrn-desk`) é o plano de orquestração do Vernier para executar agentes de programação IA em paralelo. Em vez de alternar manualmente entre abas de terminal e acompanhar conflitos de `git worktree`, você gerencia ondas sem sobreposição de caminhos, perfis de runners CLI e orçamentos de onda em um único cockpit, preservando todos os portões **A0–A4**, hooks `PreToolUse` e invariantes `test-guard`.

Veja a especificação completa em [ADR-0021](/adr/ADR-0021) e [Visão geral de conceitos (EN)](/concepts/overview).

## Agendador determinístico MWIS

O núcleo do Coordenador usa um agendador determinístico **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) que recalcula o trabalho elegível a cada mudança relevante de revisão:

1. **Partes compatíveis (`schedule.compatible`):** Partes com plano **A2** aprovado cujos `allowed_paths` são disjuntos entre si e sem conflito com execuções ativas.
2. **Partes em espera (`schedule.waiting`):** Partes bloqueadas acompanhadas do motivo exato (sobreposição de caminhos, dependência `R1 -> R2` pendente, escalonamento **A3** aberto ou plano não aprovado).
3. **Unicidade garantida no banco:** Um índice único parcial (`coordinator_dispatch_active_uniq`) no PostgreSQL 17 impede dois envios ativos simultâneos para o mesmo par `(task_key, part_key)`.

## Três modos do Coordenador

Alterne o modo na barra superior ou dentro do **HQ**:

| Modo | Comportamento | Quando usar |
| :--- | :--- | :--- |
| **`suggest`** (padrão) | Calcula a onda MWIS ideal e exibe sugestões. Nenhum worker inicia até você clicar em **Launch**. | Fluxo diário com controle manual total sobre cada onda. |
| **`armed`** | Inicia automaticamente partes compatíveis de baixo risco dentro de `max_parallel` e `wave_budget`. Pausa automaticamente ao atingir o limite ou quando o `FailFastBreaker` dispara. Decisões **A1–A4** e Action Cards de alto risco nunca rodam automaticamente. | Execução em lote de tarefas independentes já aprovadas. |
| **`paused`** | Suspende novos envios. Se pausado pelo circuit breaker, o HQ mostra o motivo exato e o botão de reset. | Pausa manual, parada emergencial **Stop All** ou investigação de falhas. |

## Coordenador Chief de três ciclos e quarentena de entrada

Conforme o [ADR-0021](/adr/ADR-0021), o Vernier separa rigorosamente entradas externas não confiáveis da orquestração privilegiada em três ciclos:

1. **Ciclo 1 — Quarantined Intake Spoke (0 ferramentas):** Processa `.eml`, Jira, MCP e notas externas sem nenhum acesso a ferramentas, gerando resumos estruturados `IntakeBrief` para impedir injeção indireta de prompts.
2. **Ciclo 2 — Event Coalescer e Chief Coordinator:** Agrupa rajadas de eventos SSE por prioridade `P0..P3` dentro de um orçamento de intervenção humana de `10–18%` e cria **Action Cards** editáveis (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_l3`) com alternativa contrastiva para ações de maior risco.
3. **Ciclo 3 — Plano de execução determinístico:** Ao aprovar um Action Card, valida `expected_state_digest` (`409 Conflict` em estado desatualizado) e executa cada worker em seu `.worktrees/` e grupo de processos `-pgid`.

## Runners CLI e fronteiras de segurança

- **Perfis nativos:** Suporte pronto para `codex`, `claude` e `agy`, com detecção automática de binários, verificação **Dry-Run** e visualização de logs em tempo real.
- **Exclusivo do operador:** Todos os endpoints `/api/coordinator/*` e `/api/runners/*` retornam `403 Forbidden` para credenciais `agent` e `connector`.
- **Ambiente higienizado e proteção contra falhas:** Workers filhos recebem apenas variáveis de ambiente permitidas (removendo `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` e variáveis de contorno de hooks); o watchdog e o `FailFastBreaker` contêm falhas em cascata.

## Leituras relacionadas

- [Primeiros passos](/pt/guide/getting-started)
- [Sliding Desk e os quatro espaços](/pt/guide/sliding-desk)
- [Sinais externos e quarentena (EN)](/guide/external-signals) · [Downloads (EN)](/guide/downloads)
- [Arquitetura C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [GitHub](https://github.com/withvernier/vernier)

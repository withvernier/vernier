# Sliding Desk e os espaços de trabalho

**Sliding Desk** (`http://127.0.0.1:8791/`) é o cockpit local de decisões do Vernier, projetado sem barras laterais permanentes nem excesso de abas no navegador. Tarefas, diffs, planos, ADRs e componentes C4 abrem horizontalmente da esquerda para a direita como folhas deslizantes, preservando sua trilha em lombadas verticais numeradas. Inclui **12 temas OKLCH adaptativos** (5 claros + 7 escuros, WCAG AA+) e **9 idiomas**.

Para o contexto arquitetural, veja [Visão geral de conceitos (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025), [ADR-0029](/adr/ADR-0029) e [ADR-0045](/adr/ADR-0045).

## Espaços, «Hoje — turno» e busca nativa

Alterne entre os espaços de trabalho, o painel de turno **Hoje (`S`)**, o Spotlight nativo do macOS e o filtro do Stream sem perder a sequência de folhas abertas:

| Espaço / painel | Função | Como abrir |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Cadeia horizontal de folhas deslizantes (Stream, Tarefa, Diff, Plano, ADR, C4) com Âncora fixa e trilho direito **Links** | Tela padrão (`H` foca Stream, `O` abre Exposé) |
| **Chat do Coordenador** *(`AgentChatOverlay`)* | Conversa ao vivo com o Chief Coordinator, dock inferior (`ChatLiveAgentsDock`) com `Wave Plan Preview`, trilho de sessões e configurações globais ([guia](/pt/guide/coordinator)) | `M` |
| **Hoje — turno** *(`TodayShiftOverlay`)* | Gráfico de paralelismo e commits, cartão `Review Fatigue` (`TodayShiftOversight`), calibração `Hedwig` e **Principais fontes de atrito do turno** (`TodayShiftFriction`) com criação de tarefa em 1 clique | `S` |
| **Knowledge** *(`KnowledgeOverlay`)* | Catálogo OpenSpec, cartões vivos dos **16 invariantes do sistema `INV-001..INV-016`** ([ADR-0044](/adr/ADR-0044)), registro ADR, mapa C4 interativo e zonas de contexto | `B` |
| **Graph** *(`GraphOverlay` / RealityGraph)* | Grafo ao vivo com `Working-Set Dual Projection` ([ADR-0045](/adr/ADR-0045)), `Node Inspector` direito (`340 px`) com `Code Pin`, HUD flutuante e `Kind Lens` | `G` |
| **Busca (Spotlight / Stream / CLI)** | Spotlight nativo do macOS sobre qualquer janela (tarefas, documentos, código, comandos), filtro do Stream `/` e `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (filtro Stream) |

## Spotlight nativo, temas OKLCH e configurações globais

- **Spotlight nativo do macOS, filtro do Stream e CLI:** No macOS, `⌃⌥Space` / `⌥⌘K` abre o painel nativo Spotlight do `Vernier.app` sobre PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) com prefixos `#` (Tarefas), `@` (Documentos), `/` (Código) e `>` (Comandos); no navegador `/` filtra o Stream e `vrn agent search` consulta o mesmo índice pela CLI.
- **Configurações globais, 12 temas e foco em diálogos:** A barra superior reúne o seletor de nível de controle (`A0 | A1 | A2 | A3 | A4`), **Configurações** (**Controle**, **Runners**, **Diário**) e **12 temas OKLCH adaptativos** (5 claros + 7 escuros, WCAG AA+). Em `DeskApproveDialog` e `BatchMergeDialog`, o foco inicial vai direto para o botão de confirmação (`Enter` confirma, `Esc` cancela).

## Cartão de tarefa, `DiffSheet` e conexões de fluxo limpas

- **Cartão de tarefa organizado:** Abaixo do enunciado, cinco cartões neutros recolhíveis estruturam todo o contexto: **Plano**, **Resultado**, **Verificações e logs**, **Arquivos alterados** e **Histórico**.
- **`DiffSheet` estruturado ([ADR-0034](/adr/ADR-0034), [ADR-0036](/adr/ADR-0036)):**
  - **Architectural Flow Order:** Ordena os arquivos por fluxo arquitetural (`contracts -> domain -> adapters -> tests -> other`) e oculta automaticamente ruído gerado.
  - **Banner `Intent vs. Diff Drift` e filtros instantâneos:** Compara caminhos planejados com o diff real e oferece chips de filtro rápido (**`Todos`**, **`Fora do plano`**, **`Alto risco`**, **`Somente código`**, **`Mutantes vivos`**).
  - **Navegação por teclado e mutantes vivos:** Pressione **`[`** e **`]`** para navegar entre os arquivos visíveis; quando `l4_mutation_failed` ocorre, `DiffSheet` mostra o resumo e destaca linha a linha os mutantes sobreviventes no diff.
- **Conexões de fluxo sem arcos cruzados:** Entre folhas abertas, ligações limpas acompanham a reordenação por lombadas (`1`-`6`) ou arrastando.

## Hoje — turno (`S`, `TodayShiftOverlay`)

Pressione **`S`** para abrir **`TodayShiftOverlay`**, separado do Chat do Coordenador (`M`):

- **Gráfico de paralelismo e commits:** Exibe a concorrência de workers e os commits integrados em `main` ao longo do turno.
- **`Review Fatigue` (`TodayShiftOversight`) e calibração `Hedwig` ([ADR-0043](/adr/ADR-0043)):** Monitora a fadiga de revisão e exibe a calibração dinâmica de 12 horas `A0–A4` no `TodayShiftOverlay` (sem sobrecarregar a barra superior).
- **Principais fontes de atrito (`TodayShiftFriction`):** Agrupa devoluções, falhas `A0` e colisões por categoria e componente C4, com botão **Criar tarefa** em 1 clique.

## Stream, `KnowledgeOverlay` (`B`), `C4NodeSheet` e `GraphOverlay` (`G`)

- **Stream, Âncora fixa e Collision Radar:** **Stream** separa **Awaiting Decision**, **External Signals** (incluindo `Git · main`) e **Recently in main**; a folha `#1` permanece fixa e o trilho **Links** prioriza `!= Divergences` ([ADR-0016](/adr/ADR-0016)) com seleção automática de lente (`defaultLensForNode`).
- **Cartões vivos de 16 invariantes (`INV-001..INV-016`, [ADR-0044](/adr/ADR-0044)):** `KnowledgeOverlay` (`B`) e `C4NodeSheet` mostram cartões vivos com status e link clicável para o arquivo de teste verificador e a especificação OpenSpec.
- **`GraphOverlay` (`G`, [ADR-0045](/adr/ADR-0045)):**
  - **`Working-Set Dual Projection`:** Foca no trabalho ativo por padrão, exibe contador de nós ocultos e um estado vazio honesto com salto em 1 clique para o grafo completo.
  - **`Node Inspector` direito (`340 px`) e HUD flutuante:** Um clique abre o inspetor com **`Code Pin` (`PinnedCodeExcerpt`)** integrado; oferece `drag-to-pan`, zoom `Cmd/Ctrl+wheel`, HUD flutuante (`Zoom/Fit/Legend`), `defaultLensForNode` + **`Kind Lens`** e `V` para alternar **Desk Horizon** e **Layer Map**.

## Escala cumulativa de nível de controle (`Control Level A0..A4`)

O seletor segue uma escala cumulativa unificada **A0..A4** ([ADR-0029](/adr/ADR-0029)), na qual as verificações determinísticas de máquina **A0** (`Evaluator`, `tree_sha`, `PreToolUse`, detecção de segredos, `test-guard`, `reflexion`, `erosion`) permanecem **sempre obrigatórias**.

| Nível | Responsabilidade e delegação cumulativa |
| :--- | :--- |
| **A0** *(padrão)* | Apenas verificações determinísticas de máquina rodam automaticamente; todas as decisões **A1–A4** permanecem com o operador. |
| **A1** | Delega esclarecimentos (`vrn agent ask`) e entradas internas de baixo risco ao Chief Coordinator com validação do servidor e Override em 1 clique. **A2–A4** continuam com o operador. |
| **A2** | Soma a **A1** a aprovação de planos e aceitação de entregas limpas (`<= 350 LOC`, 100% de **A0** verde). **A3** e **A4** seguem estritamente com o operador. |
| **A3** | Quando escolhido explicitamente pelo operador, delega também os portões **A3** (bloqueios críticos, alto risco, perímetro protegido, `> 350 LOC`, taint IFC e quarentena), mantendo **A0** obrigatório e Override em 1 clique. O merge **A4** segue com o operador. |
| **A4** | Soma a **A3** o merge Git local em `main`, sempre protegido por **A0** obrigatório, branch destino limpa, janela de veto e Undo em 1 clique. |

Atalhos principais: `⌃⌥Space` / `⌥⌘K` (Spotlight), `/` (filtro Stream), `M` (Chat do Coordenador), `S` (Hoje — turno), `B` (Knowledge), `G` (Graph), `[` / `]` (folhas ou arquivos no `DiffSheet`), `P` (Plano), `D` (Diff), `A` (Aprovar), `R` (Devolver), `T` (Tema), `Esc` (fechar).

## Leituras relacionadas

- [Primeiros passos](/pt/guide/getting-started)
- [Chat do Coordenador e gestão de agentes](/pt/guide/coordinator)
- [Downloads (EN)](/guide/downloads) · [Arquitetura C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)

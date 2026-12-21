# Sliding Desk e os quatro espaços

**Sliding Desk** (`http://127.0.0.1:8791/`) é o cockpit local de decisões do Vernier, projetado sem barras laterais permanentes nem excesso de abas no navegador. Tarefas, diffs, planos, ADRs e componentes C4 abrem horizontalmente da esquerda para a direita como folhas deslizantes, preservando sua trilha em lombadas verticais numeradas.

Para o contexto arquitetural, veja [Visão geral de conceitos (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025) e [ADR-0029](/adr/ADR-0029).

## Os quatro espaços e a busca nativa

Alterne entre os quatro espaços de trabalho, o Spotlight nativo do macOS e o filtro do Stream sem perder a sequência de folhas abertas:

| Espaço | Função | Como abrir |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Cadeia horizontal de folhas deslizantes (Stream, Tarefa, Diff, Plano, ADR, C4) com Âncora fixa e trilho direito **Links** | Tela padrão (`H` foca Stream, `O` abre Exposé) |
| **Chat do Coordenador** | Conversa ao vivo com o Chief Coordinator, dock inferior de agentes ativos, trilho de sessões e configurações globais ([guia](/pt/guide/coordinator)) | `M` ou `S` |
| **Knowledge (Conhecimento)** | Catálogo versionado de OpenSpec, registro de ADRs, mapa C4 interativo e zonas de contexto | `B` |
| **Graph (RealityGraph)** | Grafo bidirecional ao vivo com duas lentes (`V` alterna visão) sobre as 5 camadas de contexto | `G` |
| **Busca (Spotlight / Stream / CLI)** | Spotlight nativo do macOS sobre qualquer janela (tarefas, documentos, código, comandos), filtro do Stream `/` e `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (filtro Stream) |

## Spotlight nativo do macOS, filtro do Stream e configurações globais

- **Spotlight nativo do macOS, filtro do Stream e CLI:** A antiga camada web `Cmd+K` foi removida como duplicata. No macOS, `⌃⌥Space` / `⌥⌘K` abre o painel nativo Spotlight do `Vernier.app` sobre a busca local embutida em PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) com prefixos `#` (Tarefas), `@` (Documentos: ADR, OpenSpec, C4), `/` (Código) e `>` (Comandos); no navegador `/` filtra o Stream e `vrn agent search` consulta o mesmo índice pela CLI.
- **Botão global de Configurações na barra superior:** Ao lado do seletor de nível de controle (`A0 | A1 | A2 | A3 | A4`), o botão global de **Configurações** na barra superior abre a janela central com as abas **Controle**, **Runners** e **Diário**.

## Cartão de tarefa, folha Diff e conexões de fluxo limpas

- **Cartão de tarefa organizado:** Abaixo do enunciado da tarefa, cinco cartões neutros recolhíveis estruturam todo o contexto sem poluição visual: **Plano**, **Resultado**, **Verificações e logs**, **Arquivos alterados** e **Histórico**.
- **Folha Diff limpa:** A folha **Diff** apresenta arquivos modificados e evidências determinísticas **A0** com clareza, sem caixas aninhadas desnecessárias.
- **Conexões de fluxo vivas sem arcos cruzados:** Entre as folhas abertas, ligações limpas sem cruzamentos mostram as relações ativas e se ajustam suavemente ao reordenar folhas pelas lombadas (`1`-`6`) ou arrastando.

## Stream, Âncora fixa e Collision Radar

- **Três raias claras:** A folha esquerda **Stream** separa **Awaiting Decision** (apenas itens A1–A4 que aguardam sua decisão), **External Signals** (e-mails `.eml`, Jira, notas externas em quarentena e commits diretos `Git · main`) e **Recently in main** (commits verificados com `git_proof`).
- **Âncora fixa:** A folha `#1` nunca é removida quando a trilha ultrapassa 6 folhas; folhas intermediárias mais antigas recolhem-se em um indicador compacto. Use `1`–`6` ou clique na lombada para focar.
- **Trilho Links e Collision Radar:** À direita da folha ativa aparecem conexões priorizadas, fixando no topo `!= Divergences` (incluindo conflitos `concurrent_touch` quando duas tarefas ou `Git · main` alteram os mesmos arquivos, [ADR-0016](/adr/ADR-0016)).

## RealityGraph de duas lentes (`G`)

Pressione `G` para abrir o **RealityGraph** e `V` para alternar entre as duas lentes determinísticas (sem capturar a tecla `Tab`):

1. **Desk Horizon (padrão):** Destaca o caminho das folhas abertas com vizinhos a 1 salto e horizonte atenuado a 2 saltos (`<= 20` nós, `<= 35` arestas).
2. **Layer Map (`V`):** Organiza os nós em 5 colunas determinísticas: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / !=`.

Clique em um nó para anexar sua folha à direita do Desk e voltar ao canvas; use `Shift + clique` para adicionar à trilha sem sair do grafo.

## Escala cumulativa de nível de controle (`Control Level A0..A4`)

O seletor na barra superior e nas configurações segue uma escala cumulativa unificada **A0..A4** ([ADR-0029](/adr/ADR-0029)). As verificações determinísticas de máquina **A0** (`Evaluator`, `tree_sha`, `PreToolUse`, detecção de segredos, `test-guard`, `reflexion`, `erosion`) permanecem **sempre obrigatórias** em qualquer nível.

| Nível | Responsabilidade e delegação cumulativa |
| :--- | :--- |
| **A0** *(padrão)* | Apenas verificações determinísticas de máquina rodam automaticamente; todas as decisões **A1–A4** permanecem com o operador. |
| **A1** | Delega perguntas de esclarecimento (`vrn agent ask`) e entradas internas de baixo risco ao Chief Coordinator sob validação do servidor, com Override em 1 clique. **A2–A4** continuam com o operador. |
| **A2** | Soma a **A1** a aprovação de planos e aceitação de entregas limpas (`<= 350 LOC`, 100% das verificações **A0** verdes). **A3** e **A4** permanecem estritamente sob controle do operador. |
| **A3** | Quando selecionado explicitamente pelo operador, delega também os portões **A3** (bloqueios críticos, diffs de alto risco, perímetro de segurança protegido, `> 350 LOC`, taint IFC e quarentena), mantendo **A0** obrigatório e Override em 1 clique. O merge **A4** segue com o operador. |
| **A4** | Soma a **A3** o merge Git local em `main` (fast-forward ou `git merge-tree` sem contato), sempre protegido por verificações **A0** obrigatórias, branch destino limpa, janela de veto configurável e Undo em 1 clique. |

Atalhos principais: `⌃⌥Space` / `⌥⌘K` (Spotlight nativo do macOS), `/` (filtro Stream), `M` / `S` (Chat do Coordenador / Hoje), `P` (Plano), `D` (Diff), `A` (Aprovar), `R` (Devolver), `T` (Tema claro/escuro), `Esc` (fechar camada ativa).

## Leituras relacionadas

- [Primeiros passos](/pt/guide/getting-started)
- [Chat do Coordenador e gestão de agentes](/pt/guide/coordinator)
- [Downloads (EN)](/guide/downloads) · [Arquitetura C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)

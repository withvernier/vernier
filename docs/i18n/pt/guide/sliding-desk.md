# Sliding Desk e os quatro espaços

**Sliding Desk** (`http://127.0.0.1:8791/`) é o cockpit local de decisões do Vernier, projetado sem barras laterais permanentes nem excesso de abas no navegador. Tarefas, diffs, planos, ADRs e componentes C4 abrem horizontalmente da esquerda para a direita como folhas deslizantes, preservando sua trilha em lombadas verticais numeradas.

Para o contexto arquitetural, veja [Visão geral de conceitos (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014) e [ADR-0015](/adr/ADR-0015).

## Os quatro espaços do Vernier

Alterne entre os quatro espaços de trabalho sem perder a sequência de folhas abertas:

| Espaço | Função | Como abrir |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Cadeia horizontal de folhas deslizantes (Stream, Tarefa, Diff, Plano, ADR, C4) com Âncora fixa e trilho direito **Links** | Tela padrão (`H` foca Stream, `O` abre Exposé, `S` abre Today) |
| **HQ (Coordenador)** | Orquestração de ondas paralelas MWIS, modos `suggest` / `armed` / `paused`, logs ao vivo e Action Cards | Indicador do Coordenador na barra superior ([guia](/pt/guide/coordinator)) |
| **Knowledge (Conhecimento)** | Catálogo versionado de OpenSpec, registro de ADRs, mapa C4 interativo e busca híbrida | `B` |
| **Graph (RealityGraph)** | Grafo bidirecional ao vivo com duas lentes (`V` alterna visão) sobre as 5 camadas de contexto | `G` |

## Stream, Âncora fixa e Collision Radar

- **Três raias claras:** A folha esquerda **Stream** separa **Awaiting Decision** (apenas itens A1–A4 que aguardam sua decisão), **External Signals** (e-mails `.eml`, Jira, notas externas em quarentena e commits diretos `Git · main`) e **Recently in main** (commits verificados com `git_proof`).
- **Âncora fixa:** A folha `#1` nunca é removida quando a trilha ultrapassa 6 folhas; folhas intermediárias mais antigas recolhem-se em um indicador compacto. Use `1`–`6` ou clique na lombada para focar.
- **Trilho Links e Collision Radar:** À direita da folha ativa aparecem até 7 conexões priorizadas, fixando no topo `≠ Divergences` (incluindo conflitos `concurrent_touch` quando duas tarefas ou `Git · main` alteram os mesmos arquivos).

## RealityGraph de duas lentes (`G`)

Pressione `G` para abrir o **RealityGraph** e `V` para alternar entre as duas lentes determinísticas (sem capturar a tecla `Tab`):

1. **Desk Horizon (padrão):** Destaca o caminho das folhas abertas com vizinhos a 1 salto e horizonte atenuado a 2 saltos (`<= 20` nós, `<= 35` arestas).
2. **Layer Map (`V`):** Organiza os nós em 5 colunas determinísticas: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠`.

Clique em um nó para anexar sua folha à direita do Desk e voltar ao canvas; use `Shift + clique` para adicionar à trilha sem sair do grafo.

## Aceitação gradual A0–A4 e merge local

| Nível | Responsabilidade |
| :--- | :--- |
| **A0** | Verificações determinísticas automáticas: `tree_sha`, escopo de escrita `PreToolUse`, detecção de segredos, `test-guard` e `evaluate` isolado. |
| **A1** | Perguntas de esclarecimento do agente quando faltam requisitos ou caminhos permitidos (`vrn agent ask`). |
| **A2** | Aprovação humana do plano OpenSpec (caminhos permitidos e cenários obrigatórios) e aceitação independente por parte revisando diff e evidências. |
| **A3** | Escalonamento de mudança crítica de arquitetura ou contrato que pausa trabalhos dependentes até sua decisão. |
| **A4** | Merge local explícito: aprovar uma parte nunca faz merge automático em `main`; com todas as partes prontas, o operador executa fast-forward ou `git merge-tree` sem contato. |

Atalhos principais: `P` (Plano), `D` (Diff), `A` (Aprovar), `R` (Devolver), `T` (Tema claro/escuro), `Esc` (fechar camada ativa).

## Leituras relacionadas

- [Primeiros passos](/pt/guide/getting-started)
- [Coordenador integrado e HQ](/pt/guide/coordinator)
- [Downloads (EN)](/guide/downloads) · [Arquitetura C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)

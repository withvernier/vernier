# Sliding Desk と 4 つの空間

**Sliding Desk**（`http://127.0.0.1:8791/`）は、固定サイドバーや大量のブラウザタブを排したローカル意思決定コックピットです。タスク・差分・計画・ADR・C4 コンポーネントが左から右へスライドシートとして展開され、番号付きの縦スパインで探索経路を保ったまま判断できます。

設計の背景は [コンセプト概要（EN）](/concepts/overview)、[ADR-0014](/adr/ADR-0014)、[ADR-0015](/adr/ADR-0015) を参照してください。

## Vernier の 4 つの空間

開いているシートの軌跡を失うことなく、4 つの空間を即座に切り替えられます：

| 空間 | 役割 | 開き方 |
| :--- | :--- | :--- |
| **Desk（Sliding Desk）** | Stream・Task・Diff・Plan・ADR・C4 を横に並べる主画面。固定アンカーと右端 **Links** レールを装備 | 標準キャンバス（`H` で Stream、`O` で Exposé、`S` で Today） |
| **HQ（コーディネーター）** | MWIS 並列ウェーブ管理、`suggest` / `armed` / `paused` 切替、リアルタイムログ、Action Cards | 上部バーのコーディネーターピル（[詳細](/ja/guide/coordinator)） |
| **Knowledge（ナレッジ）** | OpenSpec 仕様カタログ、ADR レジストリ、対話型 C4 マップ、ハイブリッド検索 | `B` |
| **Graph（RealityGraph）** | 5 層のコンテキストを結ぶ 2 レンズ構成の双方向グラフ（`V` でレンズ切替） | `G` |

## Stream、固定アンカー、Collision Radar

- **3 つの明確なレーン：** 左端の **Stream** は、**Awaiting Decision**（人間の判断が必要な L1–L4 案件のみ）、**External Signals**（隔離状態の `.eml`・Jira・外部 AI メモおよび `Git · main` 直接コミット）、**Recently in main**（`git_proof` 検証済みコミット）を分離します。
- **固定アンカー（Anchor）：** 1 枚目のシートはシート数が 6 枚を超えても追い出されず、途中の古いシートが折りたたまれます。`1`–`6` キーまたはスパインのクリックで素早く移動できます。
- **Links レールと Collision Radar：** フォーカス中シートの右側には最大 7 件の重要リンクが表示され、並列タスクや `Git · main` とのファイル衝突（`concurrent_touch`）を含む `≠ Divergences` が最上段に固定されます。

## 2 レンズ RealityGraph（`G`）

`G` キーで **RealityGraph** を開き、`V` キーで 2 つの決定論的レンズを切り替えます（標準の `Tab` フォーカス移動は妨げません）：

1. **Desk Horizon（既定）：** 開いているシート経路をハイライトしつつ、1 ホップおよび 2 ホップの近傍を簡潔に表示します（`<= 20` ノード、`<= 35` エッジ）。
2. **Layer Map（`V`）：** `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠` の 5 列に整列表示し、無秩序なグラフのもつれを防ぎます。

ノードをクリックすると右端にシートを追加してキャンバスへ戻り、`Shift + クリック` でグラフを開いたままトレイルに追加できます。

## L0–L4 段階的チェックポイントとローカルマージ

| レベル | 内容と責任境界 |
| :--- | :--- |
| **L0** | 自動決定論的検証：`tree_sha` 一致、`PreToolUse` 書き込み境界、シークレット検出、`test-guard`、隔離 `evaluate`。 |
| **L1** | 要件不足や許可パス追加が必要な場合のエージェントからの確認（`vrn agent ask`）。 |
| **L2** | OpenSpec 計画（許可パス・必須検証シナリオ）の承認、および差分と検証証跡に基づくパート単位の受入。 |
| **L3** | 重要な設計・契約変更のエスカレーション。依存作業を停止し、開発者の明示的判断を待ちます。 |
| **L4** | ローカルマージの明示実行。パート承認だけでは自動マージされず、全パート完了後に fast-forward または非接触 `git merge-tree` で `main` に統合します。 |

主なショートカット：`P`（計画）、`D`（差分）、`A`（承認）、`R`（差戻し）、`T`（テーマ切替）、`Esc`（オーバーレイを閉じる）。

## 関連ドキュメント

- [クイックスタート](/ja/guide/getting-started)
- [内蔵コーディネーターと HQ](/ja/guide/coordinator)
- [ダウンロード（EN）](/guide/downloads) · [C4 アーキテクチャ](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)

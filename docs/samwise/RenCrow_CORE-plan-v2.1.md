# Semantic Refactoring 実施計画 v2.1（確定版）— RenCrow_CORE

- 作成日: 2026-12-10 JST（samwise）。v2（`RenCrow_CORE-plan-v2.md`）はそのまま残してある
- 対象: `Nyukimin/RenCrow_CORE` / branch `samwise` / commit `01b7eff533d241198a038a622abcc9c5a9cdcf95`
- ローカルの読み取り用クローン: `/workspace/rencrow-audit/RenCrow_CORE`（git status clean）
- 元になった資料: 監査レポート `/workspace/rencrow-audit/RenCrow_CORE-audit.md`、v2、ルミナの修正依頼（2026-12-10 10:06 JST）
- モード: **plan**。この文書の作成では、コード・テスト・設定・GitHub のいずれも変更していない。Go の toolchain もインストールしていない（§10）
- 方針の出典: Semantic Refactoring Skill（3段階＝①関数、②意味、③階層）。Rule No. は `REFACTORING_100.md` の該当番号だけを引用する

## v2 からの変更点

| # | 依頼 | v2.1 での反映 | 節 |
|---|---|---|---|
| 1 | Go の版の方針 | 必須の基準を **Go 1.26.12**、参考検証を **Go 1.27.5** に変更。1.25 系は基準にしない。`go.mod` の `go 1.25.0` は今回変えない。CI・Dockerfile の版の更新は、純粋なリファクタリングとは別の変更単位（O-1、O-2）にした。v2 の 1.25.0 / 1.25.14 / 1.26.0 前提の記述は置き換えた | §2.2、§7.1 |
| 2 | 承認ゲート | 範囲を明示した**一括承認**（パッケージ P1〜P2）を追加。範囲の中では自律的に作業・検証・記録し、仕様判断・権限追加・予期しない影響のときだけ止まる。push・PR・本番反映は別承認のまま | §1.3 |
| 3 | ベースライン | パッケージ単位に加えて**テスト単位**で比較。未分類（`unknown`）の失敗は自動で許容しない。Go の版・依存関係・環境・コマンド・終了コード・ログを1つの実行記録に対応付ける。**必須検証と参考検証を分け**、参考検証の未完了で他を止めない | §0.3、§2 |
| 4 | 依存関係の整合 | 全体図・一覧・個別ユニットの前提を突き合わせて一致させた。**R-4a（特性テスト）は B-5 だけ**を前提にし、A-1 を待たない。**R-4b（Repository への移動）は R-4a と A-1** を前提にする。ほかに R-5.0、R-6.0/R-6.n、C-3・C-5 の前提も揃えた（§1.4 の照合表） | §1.2、§1.4、§6 |
| 5 | 仕様変更後のベースライン | 承認された C を実施したら、新しい期待値でベースラインを作り直し（B-N）、旧ベースラインも保存する。後続の R は最新のベースラインを参照する | §2.10、§7 |
| 6 | 実行方針 | 計画をこれ以上細かくしない。S・H・B を独立に進め、承認されたユニットから順に実行する。目的は行数や例外件数を減らすことではなく、外部契約を保ったまま、意味の重複・責務の混在・不要な依存を減らすこと。各ユニットに「変更前後の証拠・検証結果・残存課題」の記録を残す | §0.2、§0.4 |

## 0. この計画の読み方

### 0.1 確度の表記

| 表記 | 意味 |
|---|---|
| 【事実】 | 今回または監査で、コード・ログ・コマンド出力から直接確認したこと |
| 【推定】 | 事実から考えたことだが、確認していないこと |
| 【未確認】 | 確認できていない、または誰かに答えてもらわないとわからないこと |
| 【試行値】 | 方法が動くか確かめるために読み取りだけで出した数字。結論としては使わない |

### 0.2 作業の大原則（すべてのトラックに適用）

1. **この文書は計画だけ。** コード変更は、れんさんの承認（ユニットごと、または §1.3 の一括承認）を得てから始める。
2. **作業は `samwise` ブランチ上だけ。** main には書かない。commit はローカルのクローンで行い、`push`・PR・ブランチ操作はそのたびに別の承認を取る。
3. **純粋なリファクタリング（R）と仕様変更（C）を混ぜない。** 別の節、別のユニット、別の commit にする。commit メッセージの先頭で区別する（`refactor(R-1a): …` / `test(R-2a): …` / `spec(C-1): …`）。R の commit にはテストの期待値の変更を含めない。
4. **仕様疑義（S）は、回答が出るまで仕様変更として扱わない。** 回答によって、そのユニットが R に入るか C に入るかが決まる（§4）。回答待ちの間は、回答に依存しないユニットを止めない。
5. **1ユニット＝1つの変更理由＝1 commit**（Rule 077）。特性テストの追加は、リファクタリングの commit より前の別 commit にする（Rule 076）。特性テストは、変更前のコードで必ず通ることを確認して記録する。
6. 成功と言えるのは、実行した検証と差分から確認できた範囲だけ。仕様矛盾、非互換、テスト不合格、権限不明、DB・外部副作用不明のときは、そのユニットを止めて報告する。
7. **目的は数字を減らすことではない。** 関数の行数や Architecture Test の例外件数は手がかりにすぎない。外部契約を保ったまま、意味の重複、責務の混在、不要な依存を減らし、保守性と拡張性を高めることを目的にする。数字が減っても、意味の集約や依存の向きが良くならない変更は採用しない。
8. **計画はこれ以上細かくしない。** S・H・B は独立に進め、承認されたユニットから順に実行する。細部は各ユニットの実施記録（§0.4）で決める。

### 0.3 共通の受入条件（CA）とロールバック条件（CR）

各ユニットの「受入条件」「ロールバック条件」には、この共通条件に加えて、そのユニット固有の条件を書く。

| 記号 | 共通の受入条件 |
|---|---|
| CA-1 | `go build ./...` が exit 0（必須の基準 **Go 1.26.12** で。§2 の手順で実行し、終了コードを記録する） |
| CA-2 | `go vet ./...` が exit 0（同上） |
| CA-3 | 全体テスト `go test -count=1 -json ./...` の結果を、**最新の**ベースライン（§2.8、仕様変更後は §2.10）と**パッケージ単位とテスト単位の両方**で比べ、新しい FAIL・消えたテスト（PASS→無し）がない。分類済みの既知の不安定テストが落ちた場合は、単独の再実行結果を含めて記録し、元の失敗を消さない。**分類が `unknown` の失敗、またはベースラインにない失敗は、自動で許容せず停止する** |
| CA-4 | Architecture Test（A-1 導入後）が通り、例外一覧が**増えていない**（減る場合は、減ったことがテストで確認できる） |
| CA-5 | `git diff --stat` が、そのユニットの対象ファイルだけを含む。無関係な整形や改名を含まない（Rule 077、084） |
| CA-6 | 外部から見える契約（HTTP のステータスと JSON、SQLite のスキーマ、イベントの順序、ID の形式など）に差がない。確認方法はユニットごとに書く |
| CA-7 | 変更したファイルに `gofmt -l` の出力がない |

| 記号 | 共通のロールバック条件（どれか1つでも該当したら止めて戻す） |
|---|---|
| CR-1 | CA のどれかが満たせず、そのユニットの範囲内で原因を特定して直せない |
| CR-2 | 仕様の矛盾、非互換な変更、権限不明、DB・外部への副作用が不明であることがわかった |
| CR-3 | ベースラインにない新しい失敗や不安定なテスト、または未分類の失敗が出た |
| CR-4 | 承認者（れんさん）が中止を指示した |

### 0.4 各ユニットの実施記録（依頼 6）

各ユニットについて、`/workspace/rencrow-audit/units/<ユニットID>.md` に次の3点を残す（細かい書式は決めない）。
- **変更前後の証拠**: 変更前の commit、変更後の commit、`git diff --stat`、対象の観測（path:line）、特性テスト・golden master の比較結果
- **検証結果**: 実行した検証の run_id（§2.4）と終了コード、ベースラインとの比較（パッケージ単位・テスト単位）
- **残存課題**: 直さなかったこと、新たに見つかったこと、S に回した疑義。「関数の責務」「意味の集約」「階層依存」で、改善した点と改善しなかった点を分けて書く

**戻し方**: 未 push なら、そのユニットの commit を `git revert`（履歴を書き換えない）する。作業ツリーの未 commit の変更を捨てるときは、自分が作った変更だけを対象にして、事前にれんさんへ知らせる。push 済みなら、revert の commit を作り、push は別に承認を取る。`reset --hard` や force push は使わない。

## 1. 全体像

### 1.1 トラック構成

| トラック | 名前 | 中身 | コードを変えるか |
|---|---|---|---|
| **B** | ベースライン | 必須の基準 Go 1.26.12 で、ビルド・vet・テストを、ログと終了コード付きで取り直す（参考検証は Go 1.27.5）。初回の失敗を残す | 変えない（`Tmp/` は gitignore 済み） |
| **S** | 仕様疑義（独立トラック） | 認可・データ境界・ログ方針などの質問を出して回答を集める。回答に依存しない作業を止めない | 変えない |
| **H** | Git 履歴分析 | 変更頻度・同時変更率・変更理由・修正規模を出し、活発な機能開発と、設計上の結合による保守負担を区別する | 変えない（git log を読むだけ） |
| **A** | Architecture Test | `internal/` の階層ルールをテストにし、既存の違反を具体的な依存関係単位の例外にして固定する | テストを1つ追加（本番コードは変えない） |
| **R** | 純粋なリファクタリング | 外から見える動作を変えない整理。特性テスト → 抽出・移動の順 | 変える（承認後） |
| **C** | 仕様変更の候補 | S の回答で「仕様を変える」と決まったものだけ。R とは別の節・別の commit | 変える（回答と承認後） |

### 1.2 順序と並行関係

```mermaid
flowchart TD
  G0["G0 この計画の承認（れんさん）"]

  subgraph GB["トラックB ベースライン"]
    B1["B-1 Go 1.26.12 の取得"] --> B3
    B2["B-2 旧ログの凍結 R000"] --> B3["B-3 Go 1.26.12 で build / vet / test（必須・初回結果を保存）"]
    B3 --> B4["B-4 失敗の切り分けと分類"]
    B4 --> B5["B-5 必須ベースライン表（パッケージ・テスト単位）"]
    B3 -.参考.-> B6["B-6 参考検証 Go 1.27.5（誰も待たない）"]
  end

  subgraph GS["トラックS 仕様疑義（独立）"]
    S0["S-0 質問票の準備（送付は承認後）"] --> S1["S-1..S-8 回答待ち"]
    S1 --> SR["回答 → R / C / 保留"]
  end

  subgraph GH["トラックH Git 履歴分析（読み取りのみ）"]
    H1["H-1 データ抽出"] --> H2["H-2 指標と分類"] --> H3["H-3 判定と報告"]
  end

  G0 --> B1
  G0 --> B2
  G0 --> S0
  G0 --> H1

  B5 --> A1["A-1 Architecture Test"]
  B5 --> R1a["R-1a 残骸の削除"] --> R1b["R-1b 件数関数の置き換え"]
  B5 --> R3["R-3 session 解決の整理"]
  B5 --> R4a["R-4a hobby の特性テスト"]
  R4a --> R4b["R-4b Repository への移動"]
  A1 --> R4b
  A1 --> R50["R-5.0 依存の分類表"] --> R5["R-5a..e 依存の改善"]

  B5 --> R2a["R-2a ProcessMessage 特性テスト"]
  H3 --> R2a
  R2a --> R2b["R-2b 意図判定の段の抽出"]
  SR -. S-4 の回答 .-> R2b
  SR -. 不具合と決まった差 .-> C4["C-4 差の是正"]
  R2a --> C4
  C4 --> R2b

  B5 --> R60["R-6.0 起動・停止の特性テスト"]
  H3 --> R60
  R60 --> R6["R-6.n builder の抽出"]
  R2b --> R6
  R5 --> R6

  SR -. S-1 .-> C1["C-1 署名検証"]
  C1 --> C2["C-2 scope と policy"]
  SR -. S-2 .-> C2
  SR -. S-3 .-> C3["C-3 ログ本文"]
  R3 --> C3
  SR -. S-5 .-> C5["C-5 upsert の統一"]
  R4b --> C5
  SR -. S-6 .-> C6["C-6 domain の外部 contract"]
  SR -. S-7 .-> C7["C-7 signal_id"]
  SR -. S-8 規則の範囲（確定は後でもよい） .-> A1

  B5 --> O1["O-1 Dockerfile の Go 版更新"]
  B5 --> O2["O-2 CI の Go 版指定"]

  C1 & C2 & C3 & C4 & C5 & C6 & C7 --> BN["B-N 仕様変更後のベースライン"]
```

読み方:
- **最初に同時に始められる**: B-1、B-2、S-0（準備のみ）、H-1。
- **B-5（必須ベースライン）が済んだら同時に始められる**: A-1、R-1a、R-3、R-4a、O-1、O-2。B-6（参考検証）は誰も待たない。
- **R-4b は R-4a と A-1 の両方を待つ。** 理由: 新しい Repository（port と実装）を置く位置が層の規則に合っていることを、テストで確かめてから移したいため。R-4a はテストの追加だけなので A-1 を待たない。
- **R-2a は B-5 と H-3 を待つ**（履歴分析を契約整理より前に、という合意）。**R-2b は R-2a と S-4 の回答**を待ち、不具合と決まった差があれば先に C-4。
- **R-6.n は最後**（R-6.0、R-2b、R-5 の着手分の完了の後）。
- C を実施したら B-N でベースラインを作り直し、以降の R は新しいベースラインを参照する。
- 実行は1つの `samwise` ブランチに順番に積む。「並行」は待ち合わせが要らないという意味。

### 1.3 承認ゲートと一括承認

| ゲート | 内容 | 承認者 |
|---|---|---|
| G0 | この計画全体の承認 | れんさん |
| G-S | 質問票（§4.4）の送付（外部に見えるメッセージ） | れんさん |
| G-B | **一括承認**（下のパッケージ単位）。範囲の中のユニットは、個別の承認なしで順に実施してよい | れんさん |
| G-U | 一括承認に入らないユニットに着手する前（ユニットごと） | れんさん |
| G-P | `push`・PR・ブランチ操作・本番環境への反映（**一括承認の対象外**。毎回別に承認） | れんさん |

**一括承認の候補（承認するかどうかは、れんさんが決める）**

| パッケージ | 対象範囲（これ以外はしない） | 触ってよい場所 | リスク |
|---|---|---|---|
| **P1 読み取りと記録** | B-1〜B-6（toolchain 1.26.12 と 1.27.5 を GOMODCACHE に取得、build / vet / test の実行と記録）、B-N の手順準備、H-1〜H-3、S-0（質問票の**準備**のみ。送付は G-S）、R-5.0（分類表の文書） | `/workspace/rencrow-audit/` の下（`baseline/`、`history/`、`units/` など）、GOMODCACHE、GOCACHE、クローン内の `Tmp/test-runtime`（gitignore 済み）。**クローンの追跡対象のファイルは変えない** | 低（コードを変えない） |
| **P2 テストの追加と低リスクの削除** | A-1（テストの新規追加のみ）、R-4a・R-2a・R-6.0（特性テストの追加のみ、本番コードは変えない）、R-1a（参照のない3関数の削除）、R-1b（同一 SQL の件数関数の置き換え） | 各ユニットの対象ファイルと新規のテストファイルだけ。`samwise` のローカル commit まで | 低 |
| 個別承認（G-U） | R-2b、R-3、R-4b、R-5a〜e、R-6.n、全 C、O-1、O-2 | — | 中〜高、または仕様・運用に関わる |

**一括承認の範囲内での動き方**: 範囲の中では、作業・検証・記録（§0.4）を自律的に進め、終わったら結果をまとめて報告する。次のどれかが起きたら、その場で止めて報告し、指示を待つ。
- 仕様の判断が要る（S に当たる疑義、期待値を変えたくなった、差が意図的か判断できない）
- 権限の追加が要る（新しい認証情報、外部サービスへの書き込み、範囲外のファイル）
- 予期しない影響（CR-1〜CR-3 のどれか、未分類の失敗、`git diff` に範囲外のファイル、ベースラインとの想定外の差）

### 1.4 依存関係の照合表（図・一覧・個別ユニットで同じ）

| ユニット | 前提（これだけ） | 一括承認 |
|---|---|---|
| B-1、B-2 | G0 | P1 |
| B-3 | B-1、B-2 | P1 |
| B-4 → B-5 | B-3 → B-4 | P1 |
| B-6（参考） | B-3（**ほかのユニットはこれを待たない**） | P1 |
| H-1 → H-2 → H-3 | G0 | P1 |
| S-0 | G0（送付は G-S） | P1 |
| A-1 | B-5（S-8 は暫定の規則で進め、確定は後でもよい） | P2 |
| R-1a → R-1b | B-5 → R-1a | P2 |
| R-2a | B-5、H-3 | P2 |
| R-2b | R-2a、S-4 の回答、（不具合の差があれば）C-4 | 個別 |
| R-3 | B-5 | 個別 |
| R-4a | B-5 | P2 |
| R-4b | R-4a、A-1 | 個別 |
| R-5.0 | A-1 | P1 |
| R-5a〜e | A-1、R-5.0（R-5d は S-8、domain への移動は S-6 も） | 個別 |
| R-6.0 | B-5、H-3 | P2 |
| R-6.n | R-6.0、R-2b、着手した R-5 の完了 | 個別 |
| C-1〜C-7 | §7 の表の「依存」列 | 個別 |
| O-1、O-2 | B-5 | 個別 |
| B-N | 各 C の完了 | P1 |

## 2. トラック B：ベースライン

### 2.1 目的と、前回の問題点

【事実】前回のベースライン（監査レポート追記、2026-12-10 08:45 JST）には次の問題があった。
- `build4.log` と `vet.log` が空（0バイト）で、終了コードがログに残っていない。`go build`・`go vet` は成功すると何も出力しないので、空であること自体は異常ではない。問題は、**終了コードと、使った Go の版・コマンドとの対応が記録されていない**こと。
- 全体テスト2回のうち、1回目に `boardcommunication`（fixture フォルダ `Tmp/test-runtime` が未作成）、2回目に `taskmanager` の `TestCompleteWithReportRollsBackWhenBatchIsCanceledAfterReportAppend` が落ちた。フォルダを作ったあとや単独の再実行では通った。
- box の Go は 1.27.3、`go.mod` は `go 1.25.0`。`-tags=http2legacy` を付けて通した。この記録は前回の監査のもので、v2.1 の基準（1.26.12）とは別。

v2.1 では、比較の単位を**パッケージ単位とテスト単位**の両方にし、必須と参考を分ける。

### 2.2 Go の版の方針（依頼 1）

**確認したこと**

| 項目 | 結果 |
|---|---|
| 1.26.12 の配布 | 【事実】`proxy.golang.org/golang.org/toolchain/@v/list` に `v0.0.1-go1.26.12.linux-amd64` がある。`go.dev/dl/?mode=json&include=all` にも `go1.26.12` があり、`stable: true` |
| 1.27.5 の配布 | 【事実】同じく toolchain の一覧に `v0.0.1-go1.27.5.linux-amd64` がある。`go.dev/dl` にも `go1.27.5` があり、`stable: true` |
| 公開日 | 【事実】`go.dev/doc/devel/release`: go1.26.12 は 2026-12-08 公開、go1.27.5 は 2026-12-08 公開（どちらも security fixes を含む） |
| サポート方針 | 【事実】同じページの Release Policy: "Each major Go release is supported until there are two newer major releases." |
| 系列の並び | 【事実】go1.25.0（2025-08-12）、go1.26.0（2026-02-10）、go1.27.0（2026-08-19） |
| 1.25 系の終了 | 【推定】1.27 が出た（2026-08-19）ので、1.25 は「2つ新しい主要リリース（1.26、1.27）が出た」状態になり、サポート対象外。ただし、リリース履歴のページに 1.25 の EOL を明記した行は見当たらなかったので、**公式の明記としての確認はできていない**【未確認】 |
| 実際の取得 | 【未確認】toolchain はダウンロードもインストールもしていない |

**方針**

| 区分 | Go の版 | 使い方 | タグ |
|---|---|---|---|
| **必須の基準** | **`go1.26.12`** | 開発・ビルド・リファクタリングの検証の標準。B-3〜B-5、各ユニットの CA-1〜CA-3 | なし【推定】（§2.2 の末尾） |
| **参考検証** | **`go1.27.5`** | 次期移行（1.27 系）に向けた参考。**未完了でも、独立した作業は止めない** | `-tags=http2legacy`【推定】必要 |
| 対象外 | 1.25 系 | ルミナの依頼文は「公式サポート終了」とする。上のとおり、方針から導かれるのは【推定】にとどまる | 通常の運用基準には採用しない |
| 変更しない | `go.mod` の `go 1.25.0` | 最低要求バージョンは、今回のリファクタリングでは変えない | — |

- 最初に確かめるのは、**Go 1.26.12 で既存コードの build・test が成立すること**（B-3）。
- 互換用タグ: 【事実】`golang.org/x/net@v0.54.0` の `http2/client_conn_pool.go:5` のビルド制約は `!(go1.27 && !http2legacy)`。したがって 1.26 系ではタグは不要、1.27 系では必要と【推定】。実際のビルドで確かめる。
- 取得方法（案）: `GOTOOLCHAIN=go1.26.12 go version`（初回に自動で取得され、GOMODCACHE の下に入る。`/usr/local/go` は変わらない）。代わりの方法: `golang.org/dl/go1.26.12`、または tarball を `/workspace/rencrow-audit/toolchains/` に展開。取れなかったら、基準を勝手に別の版に変えず、れんさんに報告する。

### 2.3 ユニット一覧

| ID | 内容 | 必須／参考 | 前提 |
|---|---|---|---|
| B-1 | Go 1.26.12 の取得と `go version` の確認（取得だけ。クローンには触れない） | 必須 | G0 |
| B-2 | 旧ログの凍結（R000）。既存のログを**コピー**して sha256 を記録する | 必須 | G0 |
| B-3 | 1.26.12 で build → vet → test を実行し、**初回の結果をそのまま保存** | 必須 | B-1、B-2 |
| B-4 | 失敗の切り分け（単独の再実行）と分類。追記のみ | 必須 | B-3 |
| B-5 | **必須ベースライン表**の作成（パッケージ単位・テスト単位） | 必須 | B-4 |
| B-6 | 参考検証: 1.27.5 で build → vet → test を実行し、1.26.12 と差があれば記録する | **参考** | B-3（ほかのユニットはこれを待たない） |
| B-N | 承認された C を実施した後のベースライン（§2.10） | 必須 | 各 C の完了 |

### 2.4 記録の置き場所と名前

置き場所: `/workspace/rencrow-audit/baseline/`（リポジトリの外）。ベースラインの版ごとにフォルダを分ける: `B001/`（最初の必須ベースライン）、`B002/`（仕様変更後）…。

```
baseline/
  README.md
  runs.tsv                       # 全実行の一覧。追記のみ
  SHA256SUMS                     # 追記のみ
  R000-legacy/                   # B-2 の凍結コピー（旧ログ）
  B001/
    baseline_packages.tsv        # パッケージ単位
    baseline_tests.tsv           # テスト単位
    first_failures.tsv           # 初回の失敗（追記のみ）
  runs/
    R001__20261210T1030+0900__go1.26.12__build.{log,meta}
    R003__20261210T1033+0900__go1.26.12__test-all.{json,log,meta}
```

- ファイル名は `R<連番3桁>__<開始日時 JST>__<go の版>__<ステップ>`。連番は欠番を作らず、再利用しない。
- 実行が終わったら `chmod a-w` にし、sha256 を `SHA256SUMS` に追記する。**上書き禁止。** 失敗した実行を、再実行の成功に差し替えない。
- `go test` は `-json` の生出力と、人が読むためのログの両方を保存する。

### 2.5 実行ごとの記録項目（`.meta`）：版・依存・環境・コマンド・終了コード・ログを1つに対応付ける

1つの `.meta` に、その実行のすべてをまとめる。`runs.tsv` はこの `.meta` への索引。

| 区分 | 項目 |
|---|---|
| 識別 | `run_id`、`baseline_id`（`B001` など）、`kind`（`required` / `reference`）、`started_jst` / `ended_jst` |
| Go の版 | `go version` の出力（実行と同じ環境変数のもとで）、`GOTOOLCHAIN` |
| 依存関係 | `modfile` のパスと `modfile_sha256`（`-modfile=/workspace/rencrow-audit/go.local.mod`。リポジトリ内の `go.mod`・`go.sum` は変えない）、`go.sum` の sha256、`go.mod` の sha256、私的依存 `RenCrow_Tools/research_engine` のローカルのパスとコミット（【事実】前回 9a2255dd） |
| 実行環境 | `GOOS`、`GOARCH`、`CGO_ENABLED`、`GOFLAGS`、`GOPROXY`、`TMPDIR`、`GOTMPDIR`、`RENCROW_TEST_SOCKET_ROOT`、fixture `Tmp/test-runtime` の有無・種別・権限、box の OS |
| コマンド | `cmd`（実行したコマンド全体、引数・タグを含む） |
| 結果 | **`exit_code`（必須。取れなければ `INVALID`）**、`log_bytes`（0 でも `exit_code=0` があれば成功とみなす） |
| ログ | ログ・json のファイル名と sha256（`SHA256SUMS`） |
| コード | `git_head`、`git_status_porcelain` が空か |
| 再実行 | `retry_of`（元の `run_id`） |
| メモ | `note`（事実と仮説を分けて書く） |

環境変数は許可リスト方式（上の名前だけ）。トークン類は記録しない。

### 2.6 手順（B-3）

1. fixture の用意（setup として記録）: `Tmp/test-runtime` を実際のディレクトリとして作る。【事実】既存の `Tmp/test-runtime` は権限 0700、`Tmp/` は `.gitignore:75` で無視される。
2. `go build ./...` → R001。3. `go vet ./...` → R002。4. `go test -count=1 -json ./...` → R003。**これが「初回の結果」。** 5. 念のため全体テストをさらに2回。

### 2.7 失敗と再実行、分類の扱い

- 失敗したパッケージとテスト名を、初回の結果から機械的に抜き出して `first_failures.tsv` に書く。追記のみ。
- 再実行は新しい `run_id` と `retry_of` で記録する（単独10回、パッケージ全体5回）。結果は `retries_pass/retries_total` と `classification` を追加する列に書く。**元の失敗の行は消さない。**
- 分類の語彙: `env-fixture`（環境を整えると必ず通り、原因が環境で説明できる）、`timing`（タイミング依存と読める根拠がある）、`real`（再現し、環境でも説明できない）、`unknown`（判断できない）。
- **未分類（`unknown`）の失敗は、自動的に許容しない。** そのユニット（B または R・C）で止めて、れんさんに報告する。`classification` が空のものは `unknown` と同じ扱い。
- 初回に失敗して再実行で通ったものは「flaky 疑い」で、**成功とは書かない**。「初回 FAIL、再実行 10/10 pass、分類 timing」のように両方並べる。
- 【事実】既知の候補は `internal/application/taskmanager` の `TestCompleteWithReportRollsBackWhenBatchIsCanceledAfterReportAppend`。

### 2.8 ベースライン表（B-5 の成果物）

- `baseline_packages.tsv`: `package, first_result, final_status, retries, classification`
- `baseline_tests.tsv`: `package, test, first_result, final_status, retries, classification`。`-json` の出力からテスト単位で作る。ベースラインで実行されなかったテスト（skip など）も `skip` として載せる。
- 後のユニットとの比較は、両方の表で行う。比べ方:
  - パッケージの `ok` が FAIL になったら NG。
  - テストで、`pass` が `fail` になったら NG。ベースラインにあったテストが**消えた**ら、報告（意図した削除か確認）。
  - 新しいテストの追加（特性テストなど）は許容し、数を記録する。
  - 分類が `timing` のテストが落ちたときは、単独で再実行した結果を追記する。**`unknown` の失敗、ベースラインにない失敗は停止**。

### 2.9 Bユニットの受入条件・ロールバック条件

| ユニット | 受入条件 | ロールバック（やり直し）の条件 |
|---|---|---|
| B-1 | `GOTOOLCHAIN=go1.26.12 go version` が `go1.26.12` を表示。取得先を記録 | 取得できなければ、代わりの方法を試し、それでも無理なら**基準を変えずに**れんさんに報告する |
| B-2 | コピーの sha256 が元と一致 | 一致しなければ作り直す（元は触らない） |
| B-3 | R001〜R003 に `exit_code`・Go の版・依存の sha256・コマンドが全部ある。`INVALID` がない。`git status --porcelain` が空 | `exit_code` がない実行は成功と数えず、新しい `run_id` で実行し直す（元の記録は残す） |
| B-4 | 初回の失敗が全部表にあり、分類がついている（`unknown` を含む） | 初回の失敗を書き換えたら、その記録を無効にして `SHA256SUMS` と照合 |
| B-5 | 2つの表がある。`real`・`unknown` の失敗の扱いが書かれている | — |
| B-6 | 1.27.5 の結果が、必須の結果とは別の表に記録されている | 参考なので、失敗しても他の作業は止めない |

**B の完了条件（必須）**: B-3 で 1.26.12 の build と vet が exit 0、テストの結果が2つの表になっていて、`real` と `unknown` が0件（あれば報告して止める）。**B-6（参考）は完了条件に含めない。**

### 2.10 仕様変更後のベースライン（B-N）

- 承認された C を実施し、受入が済んだら、その変更を含む commit で、B-3〜B-5 と同じ手順で新しいベースライン `B00n` を作る。
- 新しいベースラインには、C で変えた**新しい期待値**を反映する。C で期待値が変わったテストは、新しい表に「仕様変更で期待値を変更: C-x」と印を付ける。
- **旧ベースライン（`B001` など）は消さない。** フォルダごと保存し、`runs.tsv` に対応を残す。
- 以降の純粋なリファクタリング（R）は、**最新のベースライン**と比べる。R の受入条件では、期待値の変更を許さないので、最新のベースラインと差があれば問題。
- ベースラインの切り替えは記録に残す（どの C の後に、どのベースラインにしたか）。

## 3. トラック H：Git 履歴分析（読み取りのみ）

### 3.1 目的

複雑なだけの箇所と、実際に変更の手間が増えている箇所を区別し、R の優先度（特に R-2、R-6、保留中の Config の整理）を決める材料にする。ルミナの依頼: 変更頻度に加えて、**同時変更率、変更理由、修正規模**を評価し、**活発な機能開発**と、**設計上の結合による保守負担**を区別する。

### 3.2 データの状態

| 項目 | 結果 |
|---|---|
| shallow clone か | 【事実】shallow ではない（`git rev-parse --is-shallow-repository` が `false`、`.git/shallow` なし） |
| コミット数 | 【事実】全体 1135、うちマージ 27、マージを除くと 1108 |
| 期間 | 【事実】最古のコミットは 2026-07-01T23:32:17Z（＝2026-07-02 08:32 JST）、HEAD は 2026-12-07T16:58:19+09:00。約5か月 |
| 著者 | 【事実】名義が5種類（`Nyukimin` 646、`nyukimi` 276、`ゆきみ` 194、`ren` 9、`yukimi kawaguchi` 7）。【推定】同一人物の別名だが【未確認】。著者別の分析はしない |
| コミットメッセージ | 【事実】英語と日本語が混在し、`docs:`（110）、`fix:`（93）、`feat:`（39）、`test:`（18）、`fix(memory):`（16）などの接頭辞があるものと、`Add …`・`Keep …` のように接頭辞がないものがある（先頭の語の集計）。接頭辞だけでは分類しきれない |
| コミット1件あたりの変更ファイル数 | 【試行値】平均 16.5。【試行値】30ファイル以下のコミットは 1008/1108 |

【事実】期間が約5か月と短いので、「最近の傾向」としては使えても、長期の傾向としては使えない。報告にもそう書く。

### 3.3 ユニット

| ID | 内容 |
|---|---|
| H-1 | データ抽出: `git log --no-merges -M --numstat --format=@@%H|%cI|%s` を保存（`/workspace/rencrow-audit/history/commits.numstat` に生ファイル）。改名の追跡（`-M`、必要なら `--follow`）の扱いを決める |
| H-2 | 指標を計算し、変更理由を分類する（§3.4〜3.6） |
| H-3 | 判定（§3.7）と、`RenCrow_CORE-history-report.md` の作成。R の優先度への提案を書く |

### 3.4 指標の定義と計算方法

対象の単位は、ファイル、パッケージ（ディレクトリ）、および R の各ユニットの対象ファイル。集計の範囲は「マージを除く全コミット」（マージは、中身のコミットと二重に数えるため除く）。

| 指標 | 定義 | 計算 |
|---|---|---|
| M1 変更頻度 | ファイル f を変更したコミット数 `N_f`。30日あたりの回数も出す | `git log --name-only` の集計 |
| M1' 変更量（churn） | f の追加行数＋削除行数の合計と、コミット1件あたりの中央値 | `--numstat`。バイナリ（`-`）は0 |
| M2 修正規模 | コミット単位: 変更行数、変更ファイル数。ファイル単位: f に対する変更行数の中央値と p90 | `--numstat` |
| M3 同時変更率 | ファイル a, b について、`co(a,b)`＝両方を変更したコミット数。`P(b｜a)=co/N_a`、`P(a｜b)=co/N_b`、Jaccard＝`co/(N_a+N_b−co)` | コミットごとのファイル集合から計算 |
| M4 変更理由 | コミットの分類（§3.5）。ファイル f について、理由別の割合 | メッセージの規則分類＋手作業の確認 |
| M5 修正の連鎖 | 機能追加（feat 系）のコミットの後、**7日以内**に同じファイルを触る修正（fix 系）のコミットの割合 | 時系列で集計。7日は暫定値 |
| M6 二重修正 | 双子の実装（例: Message 版と Distributed 版）を同じコミットで変更し、かつ変更行数が近い（比が 0.5〜2）コミットの割合 | M3 の対象ペアについて、ファイル別の numstat を比べる |

**ノイズの除去（必須）**:
- 大きいコミット（既定: 変更ファイル数 > 30）は、M3 から除く（同時変更が機械的に増えるため）。しきい値 20 / 30 / 50 で結果が変わるかを見る（感度分析）。【試行値】>30 のコミットは 100 件（1108−1008）。
- 機械的な変更（整形、改名、一括置換）は、メッセージとファイルの内容から見つけて別に扱う。見つけ方が不確かなら、そう書く。
- 最小の件数: ペアの `co` が 5 未満のものは、同時変更率を結論に使わない。
- 改名・分割されたファイルは、`-M` のみだと追いきれないものがある。追いきれないファイルは、その旨を表に書き、割合を出さない。

### 3.5 変更理由の分類（M4）

| 分類 | 意味 | 主な手がかり（暫定） |
|---|---|---|
| feature | 新しい能力の追加 | `feat:`、`Add`、`実装`、`追加` |
| defect | 既存の動作の不具合の修正 | `fix`、`Fix`、`Repair`、`修正`、`不具合` |
| behavior-change | 既存機能の振る舞いの意図的な変更（不具合ではない） | `Keep`、`Preserve`、`Allow`、`Route`、`Use` などで、メッセージだけでは判別しにくい。**読んで決める** |
| structure | 構造の整理（動作は変えない） | `refactor`、`整理`、`分離`、`抽出` |
| test-only | テストだけの変更 | 変更ファイルがすべて `_test.go` |
| docs-only | 文書だけの変更 | `docs:`、変更ファイルが `docs/` のみ |
| ops-config | 設定・CI・ビルド | `chore`、`ci`、変更ファイルが設定類 |
| unknown | 判断できない | 無理に分類しない |

- 手順: ① 接頭辞とキーワードの規則で自動分類（規則は H-2 のコードとして保存）。② 対象ファイル（上位の hotspot）を触ったコミットを**手作業で読んで確認**する。件数が多いときは、ファイルごとに、乱数の種を固定した100件の標本（標本の作り方も保存）。③ 自動分類と手作業の一致率を報告する。一致率が低い（目安 80% 未満）分類は、結論に使わない。
- 【事実】メッセージだけでは、defect と behavior-change の区別が難しいものが多い（例: `Keep rejected candidate values out of unresolved research answers`）。無理に決めない。

### 3.6 出力

- hotspot 表: 上位のファイル・パッケージについて、M1、M1'、M2、M4 の内訳、M5。
- 結合表: 同時変更率の高いペアと、その**層をまたぐか（同じパッケージ内か、別層か）**。
- 注目の対象（監査のユニットに対応）: `message_orchestrator.go` と `distributed_orchestrator_process.go`（R-2）、`handler_send.go` と `handler_send_v2.go`（R-3）、`hobby_graph_handler.go` と `hobby_domain_graph_sync.go`（R-4）、`cmd/rencrow/runtime_dependencies.go`（R-6）、`config_validation.go` と `config_defaults.go`（保留中）。

### 3.7 判定基準：活発な機能開発か、設計上の結合による保守負担か

ファイル（または対象のペア）ごとに、次の4つの兆候を見る。しきい値は**暫定**で、H-2 で分布を見てから決め直し、決めた値と理由を報告に書く。

| 兆候 | 見るもの | 「結合による負担」寄りの目安（暫定） |
|---|---|---|
| F1 同時変更の偏り | M3。**相手が別パッケージまたは双子の実装**で、`P(b｜a)` が高い（例: 0.5 以上）、`co` ≥ 5 | 高いほど結合寄り |
| F2 同じ変更の二重実施 | M6 | 高いほど結合寄り |
| F3 修正の連鎖 | M5。機能追加の後に同じファイルの修正が続く割合 | 高いほど結合寄り |
| F4 変更の質 | M4 と M1'。追加行が大半で、新しい関数・分岐を足す形か（機能開発寄り）、既存の分岐や条件への小さな修正が多いか（結合寄り） | 小さな修正が多いほど結合寄り |

| 判定 | 条件 | R への反映 |
|---|---|---|
| **活発な機能開発** | M1 が高いが、F1〜F3 が低く、F4 が「追加中心」。同時に変更されるのは、同じパッケージのテストや文書など、期待されるものだけ | そのファイルが大きくても、優先度を上げない（Rule 081）。分けるなら、費用に見合うかを再確認 |
| **設計上の結合による保守負担** | F1 が高く、かつ F2 または F3 が高い。同時変更の相手が別層・別パッケージ・双子の実装 | R の優先度を上げる。特に Rule 002、009、010、025 に当たるもの |
| **判定保留** | データが足りない（`co` が小さい、改名で追えない、分類の一致率が低い） | 結論にしない。R の順序は変えない |

- 【事実】監査の見立て（「Message 版と Distributed 版は、同じ知識が2か所にある」など）は、コードを読んだ結果であって、履歴では確かめていない。H はそれを**別の証拠で確かめる（または否定する）**ためのもの。履歴が見立てを支持しなくても、コードで確認された差（S-4）は消えない。
- **H で決めること／決めないこと**: 優先度の提案まで。仕様の正しさは決めない。

### 3.8 方法が動くことの確認（読み取りのみの試行。結論ではない）

`/workspace/rencrow-audit/plan-work/githist/trial.py`（git log を読むだけ）で、方法が最後まで動くことを確かめた。改名の行（`=>` を含む）は**除いた**ので、数字は下限に近い。

| 対象（【試行値】） | 変更したコミット数（全体） | 30ファイル以下のコミット |
|---|---|---|
| `orchestrator/message_orchestrator.go` | 41 | 21 |
| `orchestrator/distributed_orchestrator_process.go` | 32 | 19 |
| `viewer/handler_send.go` / `handler_send_v2.go` | 22 / 5 | 6 / 1 |
| `viewer/hobby_graph_handler.go` / `hobby_domain_graph_sync.go` | 7 / 4 | 4 / 0 |
| `viewer/movie_catalog_handler.go` | 10 | 6 |
| `cmd/rencrow/runtime_dependencies.go` | 121 | 62 |
| `adapter/config/config_validation.go` / `config_defaults.go` | 61 / 50 | 30 / 20 |

| ペア（【試行値】） | 両方を変更 | Jaccard（全体 / 30ファイル以下） |
|---|---|---|
| `message_orchestrator.go` × `distributed_orchestrator_process.go` | 28（全体）/ 15（30以下） | 0.62 / 0.60 |
| `handler_send.go` × `handler_send_v2.go` | 5 / 1 | 0.23 / 0.17 |
| `hobby_graph_handler.go` × `hobby_domain_graph_sync.go` | 3 / 0 | 0.38 / 0.00 |

【推定】Message 版と Distributed 版が一緒に変更されることが多い（Jaccard 0.6 台）。これは、監査の「同じ知識が2か所にある」と整合するが、**機能開発で両方に同じ機能を足しただけの可能性もある**ので、F2〜F4 と手作業の確認が要る。`runtime_dependencies.go` の変更回数が、ほかの注目ファイルより多い（121）ことは、R-6 の優先度を上げる材料になりうるが、これが機能追加ごとの追記なのか（機能開発寄り）、結合なのかは、H-2 で見る。【未確認】

## 4. トラック S：仕様疑義（独立トラック）

### 4.1 位置づけ

- 監査が「リファクタリングでは直さず、報告だけにする」とした疑義と、そのほかの「意図の確認が要る点」を、**独立のトラック**として扱う。質問を出す、回答を待つ、回答を計画に反映する、までを S が担う。
- **回答が出るまで、これらを仕様変更（C）として扱わない。** 「直す」という前提を置かない。回答によって、次のどれかに入る。

| 回答 | 行き先 |
|---|---|
| 「現行が仕様（意図的）」 | R の中の特性テストで**現行の動作を固定**する（動作は変えない）。必要なら文書（`docs/`）の明記を、別の文書ユニットとして提案する。A-1 の例外一覧には、理由つきで残す |
| 「不具合・変更したい」 | C のユニットを起こす。R とは別の commit で、先にテスト（期待する新しい動作）を書く |
| 「わからない・保留」 | S に残す。**そのままにする**（コードは変えない） |

- 回答に依存しない作業（B、H、A-1 の大半、R-1、R-3、R-4 の移動部分、R-5）は、S を待たずに進める。

### 4.2 疑義の一覧

| ID | 疑義 | 根拠（監査にある path:line） | 回答の選択肢と行き先 | 影響するユニット | 止めないユニット |
|---|---|---|---|---|---|
| S-1 | Slack / Telegram / Discord は、secret や公開鍵が空だと署名を検証しない。設定の検証で secret の有無を確かめているのは LINE だけ | `channels/slack/adapter.go:144`、`channels/telegram/adapter.go:138`、`channels/discord/adapter.go:146`、`config_validation.go:441` | 開発用に意図的 → R（現行を特性テストで固定）。必須にしたい → C-1 | C-1、「Webhook 入口の重複整理」（R に入れるのは回答後） | R-1 ほか Webhook 以外 |
| S-2 | Slack / Telegram / Discord は ToolExecutionScope も channelPolicy も付けていない（LINE は付ける） | `line/handler.go:224,272,290`、`slack/adapter.go:127-190`、`telegram/adapter.go:128-182`、`discord/adapter.go:131-236` | 意図的 → R（固定）。付けたい → C-2 | C-2 | 同上 |
| S-3 | Viewer の legacy 送信は、ユーザーの発言本文を `%q` でログに出す。v2 は出していない | `handler_send.go:632`、`handler_send_v2.go:856`、`rules/common/rules_logging.md` 7.1（本文の扱いは例にない） | 本文を出してよい → R（現行）。揃える → C-3 | C-3 | R-3（session 解決の整理。ログ文言は触らない） |
| S-4 | Message 版と Distributed 版の `ProcessMessage` の4つの差、および distributed mode を本番で使っているか | `message_orchestrator.go:530-549,698,712,833-845,847-862`、`distributed_orchestrator_process.go:28,217-225` | 差ごとに回答: 意図的 → 抽出しない（そのまま）。不具合 → C-4。使っていない → 優先度を下げる | R-2b、C-4 | R-2a（特性テスト。現行の動作をそのまま記録するだけで、どちらが正しいかを決めない） |
| S-5 | hobby の2つの upsert の更新する列の違い（Interaction 保存は `external_ids_json`・`metadata_json` を更新せず、Domain Graph 同期は更新する） | `hobby_graph_handler.go:412`、`hobby_domain_graph_sync.go:349` | 意図的（目的が違う）→ R-4 で**2つの意味を残したまま** Repository に集約。統一したい → C-5 | C-5 | R-4（移動。統一はしない） |
| S-6 | domain が外部リポジトリの contract に依存している。あわせて、domain が `internal/turntiming` に依存している（今回の追加の観測） | `domain/agent/web_research.go:10`。【事実】`internal/domain/agent/{conversation_memory,mio,mio_chat_prompt,mio_route_reply}.go` が `internal/turntiming` を import（今回のスキャン） | 意図的 → A-1 の例外に理由つきで残す（永続）。分けたい → C-6（外部リポジトリの契約の持ち主との調整が要る） | C-6、A-1 の例外の扱い | A-1（暫定の例外として登録） |
| S-7 | 既存の DB に、`pref_` で始まる `signal_id` の行が残っているか（Viewer の残骸は `pref_`＋sha1(type\x1ftarget)[:10]、アプリは `sig_`＋sha1(type:target)[:8]） | `movie_catalog_handler.go:1002`、`catalog_service.go:591-654` | あれば C-7 の検討対象。なければ記録のみ | C-7 | **R-1 は止めない**（参照されていない関数の削除で、既存の行には影響しない） |
| S-8 | **階層ルール自体の範囲**。A-1 で何を禁止するか。【事実】`docs/04_アーキテクチャ概要.md:2492-2495` は「domain と public contract は UI・DB・外部 provider に依存しない」「adapter と infrastructure は contract を実装し、composition root が接続する」と書くが、application → infrastructure や infrastructure → application の可否までは書いていない（今回の確認の範囲） | `docs/04_アーキテクチャ概要.md:2492-2495` | 案（§5.2）の確認。特に infrastructure → application（56ファイル）と application → `RenCrow_Tools`（16ファイル）を例外にするか、規則で許すか | A-1 | R-1、R-3、R-4 |

### 4.3 回答を待つ間のルール

- 回答が来るまで、S-1〜S-7 に対応するコードは**変更しない**。特性テスト（現行の動作を記録するだけ）は R として追加してよいが、期待値を「正しい動作」と呼ばない。テスト名・コメントに「現行の動作を固定（仕様は S-x で確認中）」と書く。
- 疑義を理由に、関係のないユニットを止めない（ルミナの方針）。

### 4.4 質問票の下書き（送付は G-S の承認後。ここでは送らない）

1. **署名検証（S-1）**: Slack・Telegram・Discord で、secret や公開鍵が空のときに署名を検証しないのは、開発用の意図ですか。本番では必須にすべきですか。LINE は設定の検証で secret の有無を確認しています。
2. **scope と policy（S-2）**: LINE は ToolExecutionScope と channelPolicy を付けていますが、Slack・Telegram・Discord は付けていません。意図的ですか。
3. **ログの本文（S-3）**: Viewer の legacy 送信は発言本文をそのままログに出し、v2 は出していません。どちらに揃えますか。
4. **ProcessMessage の差（S-4）**: ① session 解決（owner の有無）、② chat command と persona の観測、③ explicit DCI の route と会話の記録、④ durable store の条件。この4つの差は、それぞれ意図的ですか。distributed mode は本番で使っていますか。
5. **hobby の upsert（S-5）**: Interaction 保存は `external_ids_json` と `metadata_json` を更新せず、Domain Graph 同期は更新します。この違いは意図的ですか。
6. **外部 contract への依存（S-6）**: `domain/agent/web_research.go` が `RenCrow_Tools` の contract に依存しているのは、意図した設計ですか。`internal/domain/agent` が `internal/turntiming` に依存しているのはどうですか。
7. **既存 DB（S-7）**: `movie_preference_signals` に、`pref_` で始まる `signal_id` の行はありますか（本番または手元の DB で確認できる方がいれば）。
8. **階層ルール（S-8）**: §5.2 の案でよいですか。

## 5. トラック A：Architecture Test

### 5.1 目的

新しい階層の違反を防ぎ、既存の違反を**具体的な依存関係単位の例外**として固定し、リファクタリングで例外を段階的に減らす（ルミナの方針）。Rule 025、078（回帰テスト）。

### 5.2 規則の案（【推定】。S-8 で確定する）

【事実】現状のスキャン結果（非テストの `.go`、`go/parser` で import のみを読んだ。`internal/` と `cmd/` が対象。スキャナは `/workspace/rencrow-audit/plan-work/archscan2/`）:

| 規則 ID | 禁止する依存（from → to） | 現在の違反（ファイル数＝例外の行数） |
|---|---|---|
| L1 | domain → application / adapter / infrastructure / cmd | 0 |
| L2 | domain → 外部リポジトリ（`github.com/Nyukimin/RenCrow_*`） | 1（`domain/agent/web_research.go` → `RenCrow_Tools/.../research_engine/contract`） |
| L3 | domain → `internal/` の層外のパッケージ（`internal/turntiming` など） | 4（`domain/agent` の4ファイル → `internal/turntiming`） |
| L4 | application → adapter / cmd | 4（`application/service/worker_execution_*.go` の4ファイル → `adapter/config`） |
| L5 | application → infrastructure | 29（26ファイル。詳細は付録 A） |
| L6 | infrastructure → adapter / cmd | 3（`capability/detector.go`、`routing/classifierlab/legacy_baseline.go`、`transport/factory.go` → `adapter/config`） |
| L7 | adapter → cmd | 0 |
| **合計** | | **41 行**（4＋29＋1＋4＋3。L1・L7 は0） |

**規則にまだ入れないもの（S-8 で決める。【事実】現状の数）**:
- infrastructure → application: 56ファイル（import 65）。【事実】多くは `application/persistencequeue`（22）。port を実装する側として application の型を使っているので、禁止にするかは別の判断。
- application → 外部リポジトリ（`RenCrow_Tools/research_engine`）: 16ファイル。【事実】`application/research`・`toolloop` が使っている。
- adapter → infrastructure: 27ファイル。許可される向きと【推定】。ただし Viewer が SQL を持つ問題（9つの非テストファイルが `database/sql` を import）は、層の規則とは別の規則（「Viewer に `database/sql` の import を増やさない」）で扱う案（付録 B の V1）。
- テストファイル（`_test.go`）: 今回のスキャンは含めていない。【未確認】

### 5.3 既存の仕組みの確認（参考にした方式）

| 既存 | 方式 | 参考にする点／しない点 |
|---|---|---|
| `modules/dependency_rules_test.go`（1020行） | モジュールごとの許可リスト `allowedModuleImports`。違反を見つけると `t.Fatalf`。全モジュールがリストにあるかを確かめるテスト `TestModuleDependencyRulesCoverCurrentModuleDirectories` がある | 「新しいディレクトリが追加されたら、リストへの追加を強制する」点は参考にする。ただし許可リストはモジュール単位で、**例外が不要になったことは検出しない** |
| `internal/application/actionmanager/unbounded_list_architecture_test.go` | 例外の map（キーは `path:function:…`、値は理由）。冒頭のコメントに「stale entry fails the test」とある | **採用する**: 理由つきの具体的な単位、使われなくなった例外を失敗にする |
| `internal/adapter/nativeharnessclient/architecture_test.go` | `go/parser` の `ImportsOnly` でリポジトリ全体の import を調べ、特定モジュールを import してよいファイルを固定 | 走査の方法（`goFiles` の除外ディレクトリ: `.git`、`Tmp`、`tmp`、`node_modules`、`data`、`workspace`、`bin`）を参考にする |

### 5.4 例外の記録形式（具体的な依存関係単位）

1つの例外＝**1つのファイルが、1つのパッケージ（必要なら特定の識別子）に依存している**という単位。

```go
// internal/architecture/layering_exceptions.go （案。置き場所は A-1 で確定）
var layeringExceptions = []layeringException{
    {
        Rule:      "L5",
        From:      "internal/application/knowledge/core_importer.go",
        To:        "internal/infrastructure/persistence/conversation/l1sqlite",
        Symbols:   []string{"L1StagingItem", "L1StagingKindExternalFetch", "L1StagingStatusPending"},
        Reason:    "port の型が l1sqlite の具体型で書かれている（監査 §3）",
        RemovedBy: "R-5d",   // この例外を無くすユニット
    },
    // …
}
```

- キー: `Rule | From | To`。**`Symbols`（その import から実際に参照している識別子）**まで固定する。【事実】例: `application/service/worker_execution_coder_snapshot.go` が `adapter/config` から使っているのは `DefaultWorkerCommandTimeoutSeconds` だけ（定数）。`worker_execution_service.go` は `WorkerConfig`（型）。この差が R-5a の判断材料になる。
- `Reason` と `RemovedBy`（例外を消すユニット、または `permanent:<理由>`）は必須。空なら失敗。
- 識別子は、`ast.SelectorExpr` の `X` が import の別名と一致するものを数える構文上の検出（型チェックはしない）。【推定】ローカル変数が import 名を隠すと誤検出するが、`ast.Ident.Obj == nil` で除ける。【未確認】Go 1.25 の `go/parser` での挙動を A-1 で確かめる。

### 5.5 検出のしくみ

1. 走査: `go/parser`（識別子の参照も見るため、`ImportsOnly` ではなくファイル全体を解析）で、`internal/` と `cmd/` の非テストの `.go` を読む。**パーサだけを使う**ので、非公開依存（`RenCrow_Tools`）が解決できなくても動く（監査の「候補8」と同じ前提）。
2. 違反の集合 `V` を作る: 各ファイルの import を、規則（L1〜L7）で判定し、`(Rule, From, To, Symbols)` を得る。
3. 例外の集合 `E`（上の一覧）と比べる:
   - `V − E` ≠ ∅ → **新規違反**。失敗。メッセージに、追加すべきではない旨と、違反の行をそのまま出す。例外の Symbols に無い識別子が増えた場合も新規違反。
   - `E − V` ≠ ∅ → **不要になった例外**（ファイルが消えた、import が消えた、識別子が減った）。失敗。メッセージに「この行を `layeringExceptions` から消す」と出す。**これがリファクタリングで例外を減らすための仕組み。**
   - `Reason`・`RemovedBy` が空、`From` のファイルが存在しない、同じキーが2つ、を失敗にする。
4. 層の分類が漏れないことの確認: `internal/` 直下と `cmd/` 直下のディレクトリが、すべていずれかの層（または明示した「層外」）に分類されていること（`modules/dependency_rules_test.go` の `TestModuleDependencyRulesCoverCurrentModuleDirectories` と同じ考え方）。【事実】`internal/` 直下に `adapter`、`application`、`domain`、`infrastructure` のほか、`buildinfo`、`features`、`glossary`、`migrationpackage`、`speecheval`、`testsupport`、`turntiming` がある。
5. **テスト自身のテスト**: 小さな一時ディレクトリ（`t.TempDir()`）に、違反ありの擬似ソースを作り、(a) 新規違反が検出される、(b) 不要になった例外が検出される、(c) 例外に載っていれば通る、を確かめる。
6. 一覧を自動で書き換える機能は作らない（承認なしに例外が増えるのを防ぐため）。差分を出すだけ。例外を**増やす**変更は、レビューで理由の承認を必須にする。

### 5.6 初期の例外一覧（読み取りだけで作った案）

- 【事実】`/workspace/rencrow-audit/plan-work/arch_exceptions_candidates.tsv`（41行。列: 規則, ファイル, 依存先パッケージ, 参照している識別子）。付録 A に要約。
- 【事実】L2（1行）、L3（4行）、L4（4行）、L5（29行）、L6（3行）。L1・L7 は違反なし。
- 【事実】L5 の依存先の内訳: `l1sqlite` 18、`transport` 4（`MessageRouter`）、`persistence/task` 2、`persistence/action`・`persistence/transport`・`webgather`・`security`・`llmfit` が各1。
- 【事実】`taskmanager/taskmanagertest/closure.go`・`saturated.go`（4行）は、名前から【推定】テスト支援のパッケージ。例外にするか、パスで除外するかは A-1 で決める（最初は安全側の例外として登録）。
- 【事実】監査には書かれていなかった発見: `application/sourcefetcher/registry_sweeper.go` → `infrastructure/webgather`、`application/service/worker_execution_observation.go` → `infrastructure/security`、`domain/agent` → `internal/turntiming`（4ファイル）。
- 【事実・要注意】監査の「domain/agent/web_research.go:10（agent 4ファイル、action、conversation）」のうち、**`RenCrow_Tools` の contract を直接 import しているのは `domain/agent/web_research.go` の1ファイルだけ**。`go list -deps` でも、この contract に（推移的にも）依存する domain パッケージは `domain/agent` だけだった。「4ファイル」は、同じ `domain/agent` の `turntiming` 依存の4ファイルと取り違えた可能性があり、監査の記述を訂正する必要がある（【推定】）。

### 5.7 ユニット

| ID | A-1 Architecture Test の導入 |
|---|---|
| 目的 | 新規の層の違反を検出し、既存の41件を具体的な依存関係単位の例外として固定する。例外が不要になったことも検出する |
| 対象 path:line | 新規ファイル（案: `internal/architecture/layering_test.go`、`layering_exceptions_test.go` またはデータ用ファイル）。既存コードは変更しない。根拠は監査の候補8（`modules/dependency_rules_test.go` は modules だけが対象）。監査の他の依存の観測: `knowledge/core_importer.go:14-20`、`distributed_orchestrator.go:14,33`、`worker_execution_service.go:10,34,40`、`transport/factory.go:7`、`domain/agent/web_research.go:10` |
| 段階 | 階層（③） |
| Rule No. | 025（不適切な関係の検出）、078（回帰テスト）。適用しない: 096（段階移行は例外の削減で行う） |
| 前提条件 | B-5。S-8 の確認（なければ、L1〜L7 の暫定版で進める。暫定であることを例外一覧の冒頭に書く）。一括承認 P2 |
| 手順 | ① 置き場所を決める（層外の新しいテスト専用パッケージ。置き場所の案は承認時に確認）② スキャナを実装 ③ 規則 L1〜L7 ④ 初期の例外41行を登録 ⑤ 検出の自己テスト（§5.5-5）⑥ 層の分類漏れのテスト ⑦ ベースラインの手順で実行 |
| 受入条件 | CA-1〜CA-3、CA-7。さらに: (a) 現在のコードで、新しいテストが通る（例外が V と一致）。(b) 違反を1行足した擬似ソースで失敗する。(c) 例外を1行消すと「新規違反」で失敗し、例外が不要な行を足すと「不要」で失敗する。(d) 非公開依存が解決できない環境でも、このテストだけは実行できる（`go test` を `-modfile` なしで、このパッケージだけに対して実行して確認） |
| ロールバック条件 | CR-1〜CR-4。加えて: (a) 既存コードに変更が必要になった（このユニットは本番コードを変えない）。(b) スキャンが遅く（目安: 全体テストの時間を目立って増やす）、除外で解決できない。(c) 偽陽性が多く、例外が41行から大きく増えそう |
| 検証方法 | `go test ./internal/architecture/...`（実際のパスは決定後）。擬似ソースによる自己テスト。ベースラインとの比較 |
| 依存する単位 | B-5。S-8（確定は後でもよい） |

**例外の削減（ratchet）の運用**: A-1 のあと、R-1・R-4・R-5 などのユニットは、例外を消す変更を**同じ commit に含める**（消さないと、テストが「不要」で失敗するため）。例外の追加は禁止（例外を増やすのは、承認つきの別ユニット）。

## 6. トラック R：純粋なリファクタリング

> **ここには仕様変更を入れない。** 各ユニットの「維持する契約」は、変更の前後で同じであることを受入条件にする。S の回答待ちのもの（R-2b の抽出など）は、回答後に着手する。

### 6.0 R の一覧

| ID | 内容 | 段階 | 順位（ルミナ） | 前提 | S への依存 |
|---|---|---|---|---|---|
| R-1 | 映画好みの残骸整理（R-1a 削除、R-1b 置き換え） | ① | 3 | B-5（R-1b は R-1a） | なし |
| R-2 | ProcessMessage（R-2a 特性テスト、R-2b 意図判定の段の抽出） | ①② | 4 | R-2a: B-5、H-3 / R-2b: R-2a、（C-4） | R-2b は S-4 |
| R-3 | Viewer の canonical session 解決の整理 | ① | 5 | B-5 | なし（ログ文言は触らない） |
| R-4 | Hobby Graph の Repository 分離（R-4a 特性テスト、R-4b 移動） | ③ | 6 | R-4a: B-5 / R-4b: R-4a、A-1 | なし（統一はしない） |
| R-5 | Application 層の依存関係（R-5.0、R-5a〜e） | ③ | 7 | R-5.0: A-1 / R-5a〜e: A-1、R-5.0 | R-5d は S-8、domain 側は S-6 |
| R-6 | Composition Root の分割（R-6.0、R-6.n） | ③ | 8 | R-6.0: B-5、H-3 / R-6.n: R-6.0、R-2b、着手した R-5 | なし |
| 保留 | `Config.Validate`（964行）、`setDefaults`（822行） | ① | — | H-3 | 長さだけでは欠陥としない |

### 6.1 R-1 映画好みの残骸整理

**R-1a 参照されていない3関数の削除**

| 項目 | 内容 |
|---|---|
| 目的 | アプリ層の `catalog_service.go:591-654` とほぼ同じコードの残骸を無くし、`signal_id` の作り方が2通りある状態をなくす |
| 対象 path:line | `internal/adapter/viewer/movie_catalog_handler.go:949-1005`（`movieCatalogSetPersonFavorite`、`initMovieCatalogPreferenceSchema`、`movieCatalogPreferenceSignalID`）。【事実】`rg` で、定義と、この3関数どうしの呼び出し（`:950`、`:974`）以外に参照がない（テストにもない）。同じハンドラは `:473` で `moviecatalog.SetPersonFavorite` を使う |
| 段階 | 関数（①） |
| Rule No. | 008（デッドコード）。参照: 002（重複）。非適用: 080（この3関数は削除するので共通化は不要） |
| 前提条件 | B-5。一括承認 P2 |
| 手順 | ① 削除前に、動的な参照（reflection、設定、テンプレート文字列、`go:linkname`）がないことを `rg` と `go vet` で確認 ② 3関数を削除 ③ 使われなくなった import（`crypto/sha1` など）を整理 ④ ビルド・vet・テスト |
| 受入条件 | CA-1〜CA-3、CA-5、CA-7。削除した3つの識別子が `rg` で0件。`internal/adapter/viewer` と `internal/application/moviecatalog` のテスト結果がベースラインと同じ。`movie_preference_signals` のスキーマ文字列（`catalog_service.go` 側）が変わっていない |
| ロールバック条件 | CR-1〜CR-4。加えて: 動的な参照が見つかった／削除でビルドかテストの状態が変わった |
| 検証方法 | `go build ./...`、`go vet ./...`、`go test -count=1 ./internal/adapter/viewer/... ./internal/application/moviecatalog/...`、全体テストを比較 |
| 依存する単位 | B-5（viewer のテストが基準で通っていること）。A-1 は不要 |

**R-1b Viewer 版の件数関数をアプリ版に置き換える**

| 項目 | 内容 |
|---|---|
| 目的 | 同じ SQL が2か所にある状態をなくす（片方だけ直るおそれを消す） |
| 対象 path:line | `movie_catalog_handler.go:902-914`（`movieCatalogPersonPreferenceCount`）、呼び出し `:837`。置き換え先: `catalog_service.go:628`（`PersonPreferenceCount`）。【事実】2つの SQL 文（`SELECT COUNT(DISTINCT signal_id) … target_id = ? AND signal_type IN ('actor_affinity', 'person_affinity', 'director_affinity') AND weight > 0`）は、今回の確認で同一。テーブルの有無を確かめる補助関数（`movieCatalogTableExists` と `tableExists`）の中身が同じかは【未確認】 |
| 段階 | 関数（①） |
| Rule No. | 002、080。非適用: なし |
| 前提条件 | R-1a（同じファイルを触るので順番に） |
| 手順 | ① 2つの補助関数の中身を読んで等価か確認（違えば中止して報告）② `:837` の呼び出しを `moviecatalog.PersonPreferenceCount` に変える ③ `movieCatalogPersonPreferenceCount` を削除（ほかに参照がないことを確認）④ 検証 |
| 受入条件 | CA-1〜CA-3、CA-5〜CA-7。人物詳細の応答（`:837` を通る経路）の JSON が、変更前後で同じ（既存テストが覆っていなければ、変更前に特性テストを追加する commit を先に作る）。テーブルがない場合に 0 を返す動作が同じ |
| ロールバック条件 | CR-1〜CR-4。加えて: 2つの補助関数が等価でない／テーブルがないときの動作が変わる |
| 検証方法 | 上と同じ＋人物詳細の応答の比較（インメモリ SQLite で、好みの行がある場合・ない場合・テーブルがない場合） |
| 依存する単位 | R-1a |

### 6.2 R-2 ProcessMessage

**R-2a 特性テスト（2つの実装の現行の動作を固定）**

| 項目 | 内容 |
|---|---|
| 目的 | 2つの実装の現行の動作（差を含む）を、変更前に固定する。どちらが正しいかは決めない |
| 対象 path:line | `message_orchestrator.go:522-1318`（`ProcessMessage`、797行）、`distributed_orchestrator_process.go:23-398`（376行）。差の観測箇所: `message_orchestrator.go:530-549,698,712,833-845,847-862`、`distributed_orchestrator_process.go:28,217-225` |
| 段階 | 関数・意味（①②） |
| Rule No. | 076（仕様化テスト）、099（ゴールデンマスター）。参照: 002、080（重複と差の把握） |
| 前提条件 | B-5、H-3。一括承認 P2 |
| 手順 | ① 段ごとの比較表（session 解決 → … → 保存。どの段が同じで、どの段が違うか）を、コードを読んで作る（文書）② 段ごとの入力→出力（route、`task_id`・`trace_id`・`session_id`、イベントの順序、durability barrier）を、両方の実装に同じ入力で与えて記録する ③ 監査の4つの差を、**現行の動作として**テストにする（テスト名に「現行の動作」と書く）④ 変更前のコードで全部通ることを実行して記録 |
| 受入条件 | CA-1〜CA-3、CA-7。追加したテストが変更前のコードで通る（実行ログがある）。本番コードは変更しない。ゴールデンの出力に揺らぎ（時刻・乱数）がある場合は、固定する方法を記録 |
| ロールバック条件 | CR-1〜CR-4。加えて: テストを書くために本番コードの変更が必要になった（その場合は、変更せず、そのユニットを止めて報告する） |
| 検証方法 | `go test -count=1 ./internal/application/orchestrator/...`（【事実】前回のベースラインで ok）。2回以上実行して揺らぎがないこと |
| 依存する単位 | B-5、H-3 |

**R-2b 意図判定の段の抽出（段ごとに別 commit）**

| 項目 | 内容 |
|---|---|
| 目的 | 同じ知識が2か所にある段を、1か所にまとめる。**差が意図的と確認された段は抽出しない**。実行の段（通常実行と分散実行）は分けたままにする |
| 対象 path:line | 上と同じ |
| 段階 | 関数・意味（①②） |
| Rule No. | 002、080、009、026、037、076、099。非適用: 096（段階的な移行は段ごとの commit で代える）、060（分岐を表にするのは目的でない） |
| 前提条件 | R-2a 完了、**S-4 の回答**。「不具合」と回答された差は、先に C-4 で是正してから抽出する（R に仕様変更を混ぜない） |
| 手順 | 段ごと（1段＝1 commit）: ① その段が2つの実装で**同一であること**を、R-2a のテストと比較表で確認 ② 共通の関数として抽出（副作用・順序・戻り値・エラー文言を保つ）③ 両方の実装から呼ぶ ④ 検証。**差のある段には触らない** |
| 受入条件 | CA-1〜CA-7。R-2a のテストが**1行も修正されずに**通る。抽出した段の実装が1か所だけである（`rg` で確認）。イベントの順序と `ProcessMessageRequest` / 戻り値の型が変わらない。【未確認】`-race` を使えるか（C コンパイラの有無）。使えるなら `go test -race ./internal/application/orchestrator/...` も |
| ロールバック条件 | CR-1〜CR-4。加えて: R-2a のテストの修正が必要になった／イベントの順序が変わった／差のある段に触る必要が出た |
| 検証方法 | R-2a のテスト、orchestrator と、呼び出し元（channels、line、modulebridge、`cmd/rencrow`）のテスト。全体テストの比較 |
| 依存する単位 | R-2a、S-4（回答）、C-4（不具合と回答された差があれば） |

### 6.3 R-3 Viewer の canonical session 解決

| 項目 | 内容 |
|---|---|
| 目的 | 「`ResolveSessionBinding` があればそれを使い、なければ `ResolveSessionID` → Validate」という同じ判断が2か所にある状態をなくす（変更理由が同じ） |
| 対象 path:line | `handler_send.go:525-575`、`handler_send_v2.go:773-794`。呼び出し元の関数 `handleSendLegacyWithForegroundPin`（`handler_send.go:415-703`、289行、引数9個）は今回は分割しない |
| 段階 | 関数（①） |
| Rule No. | 002、026、037。非適用: 007（引数の整理は別の変更理由なので今回は扱わない）。非適用: 001（長さだけを理由に分割しない） |
| 前提条件 | B-5。個別承認。監査の維持事項: エラー文言とステータスコード（400/409/503）はそのまま。RAM 予約 → session の順序。timing の記録とログ文言は呼び出し側に残す |
| 手順 | ① 変更前に特性テストを追加（binding あり／なし／検証エラーの各ケースで、legacy と v2 の応答のステータスと本文）② 共通関数 `resolveCanonicalSendSession`（名前は仮）を抽出 ③ 両方から呼ぶ ④ 検証 |
| 受入条件 | CA-1〜CA-3、CA-5〜CA-7。追加した特性テストが、変更の前後とも修正なしで通る。エラーの文言とステータスコードが同一。`handler_send.go:632` のログ（S-3）は変更していない。【未確認】E2E（Playwright）は未実行なので、「E2E は確認していない」と明記する |
| ロールバック条件 | CR-1〜CR-4。加えて: ステータス・文言・RAM 予約と session 解決の順序のどれかが変わる |
| 検証方法 | `go test -count=1 ./internal/adapter/viewer/...`。全体テストの比較 |
| 依存する単位 | B-5 |

### 6.4 R-4 Hobby Graph の Repository 分離

v2 では R-4 を1つのユニットとして「B、A-1」を前提にしていたが、図（B5→R4）や本文（A-1 と同時に進められる）と食い違っていた。v2.1 では **R-4a（特性テスト）と R-4b（移動）を別のユニット**にし、それぞれ独立して進められるようにした。

共通の情報:
- 目的: Viewer（UI のアダプタ）が持っている SQL とスキーマの所有を、永続化の層に移す。**2つの upsert の意味（更新する列）は、それぞれ維持する**（ルミナの補足）。
- 対象 path:line: `hobby_graph_handler.go:412`（`INSERT INTO hobby_items`、Interaction 保存。【事実】`external_ids_json` と `metadata_json` を更新しない）、`hobby_graph_handler.go:574-720`（【事実】同じファイルに `CREATE TABLE` が11個）、`hobby_domain_graph_sync.go:173-370`、`:349`（【事実】`external_ids_json`・`metadata_json` を更新する）。監査: DB を直接呼ぶ箇所は Viewer の8ファイルで72か所。
- 段階: 階層（③）。

| 項目 | R-4a 特性テスト（テストの追加のみ） | R-4b Repository への移動 |
|---|---|---|
| Rule No. | 076、099 | 083、025、036、096。非適用: 002（2つの upsert の統一は、S-5 の回答がない限りしない） |
| 前提条件 | **B-5 だけ**（A-1 は待たない。本番コードを変えないので、層の依存は増えない） | **R-4a と A-1**。R-4a のテストで動作を固定し、A-1 で新しい置き場所が層の規則に合うことを確かめてから移す。S-8 は暫定の規則でよい |
| 手順 | ① スキーマの golden master（初期化後の `sqlite_master` の `hobby_*` 全テーブル・インデックス）② 2つの upsert の特性テスト（Interaction 保存は既存の `external_ids_json`・`metadata_json` を維持／Domain Graph 同期は新しい値で更新）③ 変更前のコードで通ることを記録 | ① port を application、実装を `infrastructure/persistence` に置く案（A-1 の規則で確認）② **操作の単位で1つずつ**移す（item の upsert は、意味ごとに別の操作として2つ）③ CREATE TABLE 群を移す ④ Viewer は port を呼ぶだけにする。1操作＝1 commit |
| 受入条件 | CA-1〜CA-3、CA-5、CA-7。追加したテストが変更前のコードで通る。本番コードの差分なし | CA-1〜CA-7。R-4a のテストが修正なしで通る。golden master が一致。A-1 の例外が増えない。**2つの upsert が別々の操作として残っている** |
| ロールバック条件 | CR-1〜CR-4。テストのために本番コードの変更が必要になった | CR-1〜CR-4。golden master の不一致／更新される列が変わった／既存 DB を開いたときの動作が変わった |
| 検証方法 | `go test -count=1 ./internal/adapter/viewer/...`、2回以上実行して揺らぎがないこと | 上記＋移動先パッケージのテスト、A-1、全体テストの比較 |
| 一括承認 | P2 | 個別（G-U） |

### 6.5 R-5 Application 層の依存関係

【事実】現状の例外（付録 A）をクラスターに分けると次のとおり。**すべての型を domain に移すのではなく、業務上の型か、application 固有の入出力型かで置き場所を分ける**（ルミナの補足）。移す費用に見合うかは、port ごとに判断する（監査の【未確認】）。

| ID | 対象（例外の行） | 内容 |
|---|---|---|
| R-5.0 | 分類表（文書のみ） | L5・L4・L6 の各例外について、参照している識別子（付録 A の Symbols）を、(a) 業務上の型、(b) application 固有の入出力型、(c) 保存形式に固有の型、(d) 定数、に分類する。コードは変えない |
| R-5a | `application/service/worker_execution_*.go`（4行）→ `adapter/config` | 【事実】3ファイルは定数（`DefaultWorkerCommandTimeoutSeconds`、`DefaultTestImpactTimeoutSeconds`）、1ファイルは `WorkerConfig`（型）だけを使う。application 側に値オブジェクトと定数を定義し、composition で変換する |
| R-5b | `application/orchestrator/distributed_orchestrator*.go`（4行）→ `infrastructure/transport.MessageRouter` | 【事実】同じ構造体の `sshTransports` は domain の port を使っている（監査の記述: `distributed_orchestrator.go:35`）。MessageRouter が必要とする操作だけを port にする |
| R-5c | `application/llmops/capability_service.go`（1行）→ `infrastructure/llmfit` | 【事実】application が concrete LLM provider に依存していない中の唯一の例外（監査）。`CapabilityProvider`、`ModelFitQuery` の型の置き場所を決める |
| R-5d | `application/{knowledge,knowledgerelation,newsbrief,research,sourcefetcher,webgather}`（l1sqlite、18行）| port の型が `l1sqlite` の具体型で書かれている。**R-5.0 の分類で、業務上の型にできるものだけ**、小さい port（`knowledgerelation`・`newsbrief`）から1つずつ。保存形式に固有の型は、置き換えの必要が出るまで例外のまま（理由つき） |
| R-5e | `infrastructure/{capability,routing/classifierlab,transport}`（3行）→ `adapter/config` | R-5a と同じ方法 |
| 例外のまま | `taskmanager/taskmanagertest`（4行）、`sourcefetcher/registry_sweeper.go` → `webgather`、`service/worker_execution_observation.go` → `security` | A-1 の運用で、理由つきで残す／別の判断 |

各ユニットの共通項目:

| 項目 | 内容 |
|---|---|
| 目的 | 依存の向きを揃え、下位の詳細（保存形式、設定の形）が上位に漏れないようにする。**A-1 の例外を減らす** |
| 段階 | 階層（③） |
| Rule No. | 025、093、096（旧経路を残して段階的に新経路へ）。R-5a・R-5e は 033（パラメータオブジェクトに近い値オブジェクト）を検討。非適用: 092、081 を理由に「移さない」ものは例外のまま |
| 前提条件 | A-1、R-5.0。R-5d は S-8。domain への移動を伴うものは S-6 |
| 手順 | 1ユニット＝1パッケージまたは1 port。① port または値オブジェクトを定義 ② 既存の実装をそれに合わせる（旧経路を残したまま）③ 呼び出しを切り替え ④ 旧経路を削除 ⑤ **対応する例外の行を消す**（同じ commit） |
| 受入条件 | CA-1〜CA-7。A-1 のテストが通り、**例外が指定した行数ぶん減った**。パッケージ単体テストが変更前後で同じ（【事実】`knowledge` は前回 ok）。保存の挙動が変わらない（特性テストがなければ、先に追加） |
| ロールバック条件 | CR-1〜CR-4。加えて: 型を移した結果、循環 import や、composition 側の大きな変更が必要になった／例外が減らない |
| 検証方法 | 対象パッケージの `go test -count=1`、A-1 のテスト、全体テストの比較 |
| 依存する単位 | A-1、R-5.0、（R-5d は）S-8、（domain への移動は）S-6 |

### 6.6 R-6 Composition Root の分割

| 項目 | 内容 |
|---|---|
| 目的 | サブシステムを足すたびに1つの巨大な関数を編集する状態を減らす（変更の影響範囲を局所化） |
| 対象 path:line | `cmd/rencrow/runtime_dependencies.go:892-2297`（`buildDependenciesWithClassifierTestConfig`、1406行）、`:456-712`（`Shutdown`、257行）、`Dependencies` 構造体（約330行のフィールド）、`runtime_viewer_bridges.go:108-629,351-392,686` |
| 段階 | 階層（③） |
| Rule No. | 006、001、030、046、096。参照: 010（変更の偏り。H-3 の結果で裏づける）。非適用: 060（表にするのは目的でない） |
| 前提条件 | R-6.0: B-5、H-3（P2）。R-6.n: R-6.0、R-2b、着手した R-5 の完了（個別承認） |
| 手順 | **R-6.0**: `Shutdown` の順序と、起動時の route 登録の特性テスト／golden master（【未確認】停止順序の暗黙の契約）。**R-6.n**: サブシステムごとの builder を1つずつ抽出（1 builder＝1 commit。旧経路を残して切り替える） |
| 受入条件 | CA-1〜CA-7。`Shutdown` の順序と route 登録の golden master が一致。起動の E2E（【未確認】実行環境があるか）。【事実】`cmd/rencrow` のテストは前回の全体テストで ok |
| ロールバック条件 | CR-1〜CR-4。加えて: 停止の順序や route の登録順が変わる／初期化の順序の暗黙の依存が見つかった |
| 検証方法 | `go test -count=1 ./cmd/rencrow/...`、golden master、全体テストの比較 |
| 依存する単位 | R-6.0: B-5、H-3 / R-6.n: R-6.0、R-2b、R-5（着手分） |

### 6.7 保留：`Config.Validate`（964行）、`setDefaults`（822行）

- 【事実】監査: 項目ごとの独立した単純な分岐の可能性が高く、長いだけでは欠陥としない。
- 分けた結果、全体を理解するのにファイルを何度も行き来する形になるなら、保守性はむしろ悪化する（Rule 081）。
- H-3 で、この2ファイルの変更が「機能追加の追記」なのか「結合による負担」なのかを見る（【試行値】`config_validation.go` は61、`config_defaults.go` は50のコミットで変更されている）。結合が示されない限り、ユニットにしない。作る場合の候補は Rule 060（表にする）・088・089（複雑度の測定）で、測定してから判断する。

## 7. トラック C：仕様変更の候補と、運用の変更（R とは別）

> **この節のユニットは、S の回答が出て、れんさんが承認するまで始めない。** 回答が「現行が仕様」なら、このユニットは作られない（R の特性テストで固定する）。
> 共通: テストを先に書く（新しい期待値が、変更前のコードで**失敗する**ことを記録）→ 実装 → 通ることを確認。仕様の文書（`docs/` と `rules/`）を同じユニットで更新するか、別の文書ユニットにするかは、回答の時点で決める。R の commit と混ぜない。

| ID | 条件（S の回答） | 変更の内容（案） | 受入条件 | ロールバック条件 | 検証方法 | 依存 |
|---|---|---|---|---|---|---|
| C-1 | S-1: 署名検証を必須にする | secret・公開鍵が空のとき、リクエストを受け付けない（または起動時にエラーにする）。対象: `slack/adapter.go:144`、`telegram/adapter.go:138`、`discord/adapter.go:146` | 新しい期待値のテスト（secret 空 → 拒否）。署名が正しいリクエストは従来どおり。`{"ok":true}` の応答は変わらない。移行の方法（既存の設定が空の環境への影響）が決まっている | 既存の設定で起動できなくなる／正しい署名のリクエストが拒否される | adapter のテスト、`test/webhook` のテスト | S-1、R-1 の後でなくてもよい。Webhook の整理（別の R）より**前**に実施 |
| C-2 | S-2: scope と policy を付ける | Slack・Telegram・Discord にも、LINE と同じ ToolExecutionScope と channelPolicy を付ける。対象は `line/handler.go:224,272,290` を参照 | 付けた入口で、scope の外のデータが見えない。LINE の動作が変わらない | データの見える範囲が意図せず広がる／狭まる | adapter のテスト、認可のテスト | S-2、C-1 |
| C-3 | S-3: ログの本文出力を揃える | `handler_send.go:632` の発言本文のログを v2（`handler_send_v2.go:856`）に揃える（または逆） | ログに本文が出ない（または出る）ことのテスト。応答は変わらない | ログの調査に必要な情報が足りなくなる | viewer のテスト | S-3。R-3 の**後**（同じファイルを触るため、順番を固定） |
| C-4 | S-4: 差のうち「不具合」と回答されたもの（差ごとに C-4a〜d） | 例: owner 付き session 解決を Distributed にも入れる、など。差ごとに別ユニット | 回答で決まった動作のテスト。Message 版の動作が変わらない（または、回答どおり） | R-2a の特性テスト以外の動作が変わる／イベントの順序が変わる | orchestrator のテスト | S-4、R-2a。**R-2b より前** |
| C-5 | S-5: upsert を統一する | 2つの upsert の更新する列を、回答で決まった1つの意味に揃える | 回答の意味のテスト。既存データの更新の挙動の差が説明できる | 既存の `external_ids_json`・`metadata_json` が意図せず上書きされる／消える | viewer、persistence のテスト、スキーマの golden master | S-5、R-4b の**後** |
| C-6 | S-6: domain の外部 contract への依存を分ける | CORE 側の型とアダプタに分ける。【未確認】`RenCrow_Tools` 側の contract の持ち主との調整が要る。**純粋な型の移動に収まるなら R に移す** | domain が単体でビルドできる。A-1 の L2 の例外が消える | 外部の契約との不整合 | A-1、build | S-6 |
| C-7 | S-7: `signal_id` の形式を扱う | 既存 DB に `pref_` の行があるときの扱い（読み替え、移行、そのまま）を決める | 既存の行が読める。件数が変わらない | 既存の行が見えなくなる | DB のコピーでの検証 | S-7 |


**C を実施したあと**: 各 C の完了時に B-N（§2.10）で新しいベースラインを作る。C-1〜C-7 の「依存」に加えて、**以降の R はすべて最新のベースラインを参照する**。

### 7.1 運用の変更（O）：Go の版の更新（純粋なリファクタリングではない）

【事実】現在の指定: CI は `go-version-file: go.mod`（`.github/workflows/go-test.yml:39`・`:112`、`build.yml:26`、`release.yml:85`、`build-identity.yml:64`）。`go.mod` は `go 1.25.0`、`toolchain` 行なし。`Dockerfile:4` は `golang:1.26.0-alpine`。つまり CI は `go.mod` の 1.25 系を、Docker のビルドは 1.26.0 を使う構成で、【推定】CI はサポート対象外の 1.25 系で動いている（setup-go の版の決め方は【未確認】）。

| ID | 内容 | 前提 | 受入条件 | ロールバック条件 | 承認 |
|---|---|---|---|---|---|
| O-1 | `Dockerfile:4` の builder を `golang:1.26.12-alpine` にする（このタグが配布されているかは【未確認】） | B-5（1.26.12 で build・test が通ること） | イメージのビルドが通る。【未確認】box でイメージをビルドできるか（できなければ CI で確認、push が要るので G-P） | ビルド失敗、実行時の差 | 個別（G-U、反映は G-P） |
| O-2 | CI の Go を 1.26.12 にする。**`go.mod` の `go 1.25.0` は変えない**。方法は、workflow で `go-version: '1.26.12'` を指定する案と、`go.mod` に `toolchain go1.26.12` 行を足す案があり、後者は `go.mod` の変更になるので、選ぶときに確認する | B-5 | CI の全ジョブが通る（push が要るので G-P） | CI の失敗 | 個別（G-U、反映は G-P） |
| O-3（将来） | Go 1.27 系への移行の判断。【事実】Go 1.27 では `x/net@v0.54.0` の `http2` がビルド制約 `!(go1.27 && !http2legacy)` で外れ、grpc v1.78.0 のビルドに `-tags=http2legacy` が要った。依存ライブラリ（x/net、grpc）の対応版が確認できてから判断する | B-6 の結果、依存の互換性の確認 | — | — | 今回の範囲外 |

**今後の方針（ルミナの依頼）**: 同じ系列のパッチ更新（例: 1.26.12 → 1.26.13）には積極的に追従し、B の必須検証を回して採用する。系列をまたぐ更新（1.26 → 1.27）は、参考検証と依存の互換性の確認を経てから採用する。

## 8. 全体の順序（まとめ）

| 順 | 並行して進められるもの | ゲート |
|---|---|---|
| 0 | B-1、B-2、H-1、S-0（準備のみ） | G0、P1 |
| 1 | B-3 → B-4 → B-5（必須）。B-6（参考、誰も待たない）。H-2 → H-3。S の回答待ち | P1 |
| 2 | A-1、R-1a → R-1b、R-4a、R-3、O-1、O-2 | B-5。P2（A-1、R-1、R-4a）、個別（R-3、O） |
| 3 | R-4b（R-4a と A-1 の後）、R-5.0 → R-5a〜e（A-1 の後）、R-2a・R-6.0（H-3 の後） | 個別／P1・P2 |
| 4 | S-4 の回答後に R-2b（不具合の差があれば先に C-4 → B-N） | 個別 |
| 5 | R-6.n。C は回答の都度（終わるたびに B-N） | 個別 |

**ルミナの当初の順序との差分**: ① S（旧1）を独立トラックにして、回答待ちで他を止めない。② 映画カタログ（旧3）は、層をまたぐ依存を増やさないので、A-1（旧2）より先でもよい（B-5 の後なら、A-1 と同時に始められる）。③ H（履歴分析）を R-2（旧4）の前に置く。④ A-1 で、既存の例外を具体的な依存関係単位で固定し、R-4・R-5 で減らす。

## 9. 未確認事項（まとめ）

1. 【未確認】Go 1.26.12 の toolchain が実際に取得でき、`-modfile` のビルドとテストが通るか（配布されていることは一覧で確かめただけ）。
2. 【未確認】Go 1.26.12 で `-tags=http2legacy` なしでビルドが通るか（x/net のビルド制約からは通ると【推定】）。Go 1.27.5 でタグが要るか（制約からは要ると【推定】）。
3. 【未確認】`go build ./...` と `go vet ./...` の終了コード（前回は exit 0 と報告されているが、ログが空で、終了コードの記録がない）。
4. 【未確認】CI（`go-version-file: go.mod`、`go 1.25.0`）が実際に使う Go の版（setup-go の解決方法）。O-1 のイメージを box でビルドできるか。CI のラッパー（`scripts/test-local.ps1`、PowerShell）と、box のシェルでの実行の差（環境変数、一時ディレクトリ）。box に `pwsh` はない（`which pwsh` が空）。
5. 【未確認】`-race` を使えるか（C コンパイラの有無）。
6. 【未確認】E2E（Playwright）の実行環境。Viewer と composition root の検証は、E2E なしでは完全ではない。
7. 【未確認】S-1〜S-8 のすべて（回答待ち）。distributed mode を本番で使っているか。
8. 【未確認】既存の本番 DB の `signal_id` の分布。
9. 【未確認】履歴の分析結果（H-2 以降）。§3.8 の数字は方法の確認のための試行値。
10. 【未確認】A-1 の検出で、識別子の参照（`ast.Ident.Obj`）の扱いが Go 1.26 の `go/parser` で想定どおりか。
11. 【未確認】監査の「Viewer が `database/sql` を使う箇所は8ファイル」と、今回の確認の「`database/sql` を import する Viewer の非テストファイルは9」の差（数え方の違いの可能性）。
12. 【未確認】監査の「domain の外部 contract 依存（agent 4ファイル、action、conversation）」の訂正（§5.6）。確定は A-1 の実装時。
13. 【未確認】テストファイル（`_test.go`）の層の依存。
14. 【未確認】`go.mod` の最低要求（1.25.0）でのビルドの確認を続けるか（今回は必須にも参考にも入れていない。必要なら参考検証に追加）。

## 10. この計画の作成中に実行したこと（変更がないことの確認）

- v2.1 の作成で新たに実行したのは、`proxy.golang.org` の toolchain 一覧と `go.dev/dl/?mode=json&include=all` の読み取り、`go.dev/doc/devel/release` の読み取り、CI と Dockerfile の Go 指定の `grep`。toolchain はダウンロードもインストールもしていない。
- v2 の作成時に実行したこと（読み取り、`go list -mod=readonly`、リポジトリ外のスキャナ）は v2 §10 のとおり。
- 【事実】`/workspace/rencrow-audit/RenCrow_CORE` の `git status --short` は空（clean）、ブランチは `samwise`、HEAD は `01b7eff5`。commit・push・ブランチ操作・PR はしていない。コード、テスト、設定は変更していない。
- 作ったもの（リポジトリの外）: この文書、`plan-work/sec2_v21.md`（この文書の §2 の元原稿）、`plan-work/make_v21.py`（v2 から v2.1 を組み立てたスクリプト）。

---

## 付録 A：初期の例外一覧（案、41行）

出典: `/workspace/rencrow-audit/plan-work/arch_exceptions_candidates.tsv`（スキャン方法は §5.2）。パスの先頭の `internal/` は省略。識別子は、その import から実際に参照しているもの（構文上の検出）。

**L2（1行）** domain → 外部リポジトリ
| From | To | 識別子 |
|---|---|---|
| `domain/agent/web_research.go` | `RenCrow_Tools/tools/research/research_engine/contract` | `ResultSchema` |

**L3（4行）** domain → 層外
| From | To | 識別子（要約） |
|---|---|---|
| `domain/agent/conversation_memory.go` | `internal/turntiming` | `Mark`、`PointConversationCommitEnded`、`PointConversationCommitStarted` |
| `domain/agent/mio.go` | `internal/turntiming` | `Mark`、`Point…`（複数）、`WithBodyGenerationContext` |
| `domain/agent/mio_chat_prompt.go` | `internal/turntiming` | `Mark`、`Point…`（複数） |
| `domain/agent/mio_route_reply.go` | `internal/turntiming` | `Mark`、`Point…`（複数）、`WithBodyGenerationContext` |

**L4（4行）** application → adapter
| From | To | 識別子 |
|---|---|---|
| `application/service/worker_execution_coder_snapshot.go` | `adapter/config` | `DefaultWorkerCommandTimeoutSeconds` |
| `application/service/worker_execution_observation.go` | `adapter/config` | `DefaultWorkerCommandTimeoutSeconds` |
| `application/service/worker_execution_service.go` | `adapter/config` | `WorkerConfig` |
| `application/service/worker_execution_test_impact.go` | `adapter/config` | `DefaultTestImpactTimeoutSeconds` |

**L5（29行）** application → infrastructure
| From（`application/` 以下） | To（`infrastructure/` 以下） | 識別子（要約） |
|---|---|---|
| `knowledge/core_importer.go` | `persistence/conversation/l1sqlite` | `L1StagingItem`、`L1StagingKindExternalFetch`、`L1StagingStatusPending` |
| `knowledge/external_link_summary.go` | 同上 | `L1StagingItem` |
| `knowledge/wiki_indexer.go` | 同上 | `WikiPageIndexItem` |
| `knowledgerelation/service.go` | 同上 | `L1KnowledgeEntity`、`L1KnowledgeItem`、`L1KnowledgeItemEntity` |
| `llmops/capability_service.go` | `llmfit` | `CapabilityProvider`、`ModelFitQuery` |
| `newsbrief/default_sources.go` | `persistence/conversation/l1sqlite` | `L1SourceKindAtom`、`L1SourceKindRSS`、`L1SourceRegistryEntry` |
| `newsbrief/l1_reader.go` | 同上 | `L1NewsItem` |
| `orchestrator/distributed_orchestrator.go` | `transport` | `MessageRouter` |
| `orchestrator/distributed_orchestrator_coder_selection.go` | `transport` | `MessageRouter` |
| `orchestrator/distributed_orchestrator_constructor.go` | `transport` | `MessageRouter` |
| `orchestrator/distributed_orchestrator_transport.go` | `transport` | `MessageRouter` |
| `research/adapters.go` | `persistence/conversation/l1sqlite` | 複数（`L1StagingItem`、`L1PublicAcquisitionLease`、`BuildL1Namespace` ほか） |
| `research/local_document_retrieval.go` | 同上 | `L1ResearchRecallMaxLimit` |
| `research/local_recall.go` | 同上 | 複数（`L1ResearchStagingSearchResult`、`L1StagingItem` ほか） |
| `research/refresh.go` | 同上 | 複数（`L1ResearchWatch`、`L1SourceRegistryEntry` ほか） |
| `research/semantic_documents.go` | 同上 | 複数（`L1ResearchVector…`） |
| `research/watch.go` | 同上 | `L1ResearchWatch`、`L1SourceRegistryEntry` |
| `research/watch_management.go` | 同上 | `L1ResearchWatch` |
| `service/worker_execution_observation.go` | `security` | `NewSandboxGuard` |
| `sourcefetcher/api_plan.go` | `persistence/conversation/l1sqlite` | `L1SourceKind…`、`L1SourceRegistryEntry` |
| `sourcefetcher/registry_sweeper.go` | 同上 | 複数（`L1NewsItem`、`L1KnowledgeItem`、`L1SourceFetch…` ほか） |
| `sourcefetcher/registry_sweeper.go` | `webgather` | `NewBasicExtractor`、`NewHTTPFetcher` |
| `taskmanager/taskmanagertest/closure.go` | `persistence/action` | `NewJSONLStore` |
| `taskmanager/taskmanagertest/closure.go` | `persistence/task` | `NewJSONLStore` |
| `taskmanager/taskmanagertest/closure.go` | `persistence/transport` | `NewJSONLStore` |
| `taskmanager/taskmanagertest/saturated.go` | `persistence/task` | `NewJSONLStore` |
| `webgather/fetch_cache.go` | `persistence/conversation/l1sqlite` | `L1WebGatherFetchCacheEntry`、`L1WebGatherRateState` |
| `webgather/search_cache.go` | 同上 | `L1SearchCacheEntry` |
| `webgather/staging_writer.go` | 同上 | `L1StagingItem`、`L1StagingKindExternalFetch`、`L1StagingStatusPending` |

**L6（3行）** infrastructure → adapter
| From（`infrastructure/` 以下） | To | 識別子 |
|---|---|---|
| `capability/detector.go` | `adapter/config` | `Config` |
| `routing/classifierlab/legacy_baseline.go` | `adapter/config` | `Config`、`LoadConfig` |
| `transport/factory.go` | `adapter/config` | `DistributedConfig` |

## 付録 B：層の規則とは別の規則の案（S-8 で確認）

| ID | 規則 | 初期の例外 | 備考 |
|---|---|---|---|
| V1 | `internal/adapter/viewer` の非テストファイルに、`database/sql` の import を**増やさない** | 【事実】今回の確認で 9 ファイル（`database_viewers_handler.go`、`hobby_domain_graph_sync.go`、`hobby_graph_handler.go`、`hobby_music_db_handler.go`、`hobby_music_import_handler.go`、`hobby_topic_candidates_handler.go`、`movie_catalog_domain_graph_sync.go`、`movie_catalog_handler.go`、`movie_topic_candidates_handler.go`） | R-4 で減らす。ファイル単位の例外で、減ったことをテストで検出 |

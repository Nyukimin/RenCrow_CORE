# R-2a: ProcessMessage の特性テスト

本番コードは変えていない。テストは現行の動作を固定し、どちらが正しい契約かは決めていない（S-4）。空の ID は実行時に埋まるため、`task_id`・`trace_id`・`session_id` の文字列は比較していない。比較しているのは route、応答、呼び出し回数、エラー文言、保存された turn の route、recall の件数である。

## 段の比較

| 段 | Message | Distributed |
|---|---|---|
| session 解決 | owner 付き context では `ResolveForRequestWithOwner` が成功し、CHAT へ進む | 同じ context では `ResolveForRequest` が `owner-scoped session resolution requires an owner-binding caller` で止まり、経路判断は呼ばれない |
| persona 観測 | recorder があると interface session と observation を 1 件ずつ書く | recorder を受ける入口がなく、同じ `hello` は CHAT の応答になる |
| chat command | `/status` は `HandleChatCommand` の応答を返し、`DecideAction` は呼ばれない | `/status` も経路判断に入り、CHAT の応答になる |
| explicit DCI | 経路判断を飛ばし、route は RESEARCH。recall を 1 件保存し、session の turn も RESEARCH。turn logger の user と assistant も RESEARCH | 経路判断を飛ばし、route は RESEARCH。recall と session turn も RESEARCH。turn logger の入口はない |
| durable store | `CanHandle` が false の workflow は `Handle` を呼ばず、CHAT の経路判断へ進む | slash 以外では `CanHandle` を見ずに `Handle` を呼ぶ。handled なら `durable_store_change` になり、経路判断は呼ばれない |

## 検証結果

変更前のコードで 2 回実行した。

```
GOTOOLCHAIN=go1.26.12 go test -modfile=/tmp/rencrow-mod/go.mod -count=1 ./internal/application/orchestrator/ -run 'TestCurrentBehavior_ProcessMessage'
```

どちらも終了コード 0（0.006s）。経路実行に必要な Task owner は、既存のテスト補助 `attachCanonicalTestTaskOwner` を使っている。この commit の後の全体検証（`/tmp/RenCrow_CORE`、Go 1.26.12、`-modfile=/tmp/rencrow-mod/go.mod`）は build 0、vet 0、test 1。run 21292、pass 21253、skip 38、fail 1。失敗は資料由来の `TestActiveRepositoryHasNoApprovalContract` のみ。R-2a のテスト 5 件だけ pass が増えている。

## 残存課題

- 抽出（R-2b）と、差を是正する C-4 はしていない。
- イベント列の全文と durability barrier の時刻は、このテストでは固定していない。固定したのは上の表の観測である。

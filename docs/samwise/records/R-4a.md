# R-4a: Hobby Graph の特性テスト

## 変更

本番コードは変えていない。`hobby_graph_characterization_test.go` が、初期化後の `sqlite_master` と、2つの item upsert の現行の意味を固定する。

- スキーマは `hobby_*` と `idx_hobby_*` の 11 テーブル、6 インデックス。SQL 内の空白は比較前に畳んでいる。
- Interaction 保存は、既存行の `external_ids_json` と `metadata_json` を残し、`title` を更新する。
- Domain Graph の upsert は、同じ 2 列を新しい値で置き換える。

S-5 の回答どおり、2つの意味は統一していない。記録した値は現行の動作であり、新しい契約ではない。`updated_at` は比較していない。

## 検証結果

変更前のコードで 2 回実行した。

```
GOTOOLCHAIN=go1.26.12 go test -modfile=/tmp/rencrow-mod/go.mod -count=1 ./internal/adapter/viewer/ -run TestCurrentBehavior_HobbyGraphSchemaAndDistinctUpserts
```

どちらも終了コード 0（0.029s、0.032s）。この commit の後の全体検証（`/tmp/RenCrow_CORE`、Go 1.26.12、`-modfile=/tmp/rencrow-mod/go.mod`）は build 0、vet 0、test 1。run 21287、pass 21248、skip 38、fail 1。失敗は資料由来の `TestActiveRepositoryHasNoApprovalContract` のみ。R-4a のテスト 1 件だけ pass が増えている。

## 残存課題

- Repository への移動（R-4b）はしていない。
- 時刻を含む列は golden に入れていない。

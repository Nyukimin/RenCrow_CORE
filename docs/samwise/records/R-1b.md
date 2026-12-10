# R-1b: Viewer の件数関数をアプリ版へ置き換える

## 補助関数の確認

`movieCatalogTableExists` は名前の前後の空白を除き、空なら問い合わせせず false を返す。`tableExists` は空白を除かない。SQL はどちらも `sqlite_master` の `type='table'` かつ `name=?` で、問い合わせエラーのときは false である。

件数関数が渡す名前は、どちらもリテラル `movie_preference_signals` だけである。この引数では空白除去は結果を変えない。件数 SQL も同一で、テーブルが無いときは 0、行の問い合わせエラーはエラーのまま返す。この経路の観測結果は等価とみて置き換える。空白付きの名前を渡したときの差は、件数関数の呼び出しでは起きない。

## 置き換え前の特性テスト

`movie_catalog_preference_count_characterization_test.go` は、人物詳細の現行 JSON を固定する。

- テーブルが無い: `favorite=false`、`preference_count=0`
- テーブルが空: 同じ
- `weight>0` の行が 1 件: `favorite=true`、`preference_count=1`
- `weight=0` だけ: `favorite=false`、`preference_count=0`

置き換え前の実行:

```
GOTOOLCHAIN=go1.26.12 go test -modfile=/tmp/rencrow-mod/go.mod -count=1 ./internal/adapter/viewer/ -run TestCurrentBehavior_PersonDetailPreferenceCount
```

終了コード 0。置き換え前の全体テスト（`/tmp/RenCrow_CORE`）は build 0、vet 0、test 1。run 21286、pass 21247、skip 38、fail 1。失敗は資料由来の `TestActiveRepositoryHasNoApprovalContract` のみ。特性テスト 5 件（親 1、子 4）が増えた分だけ pass が増えている。

## 置き換え

`movieCatalogPersonDetail` の呼び出しを `moviecatalog.PersonPreferenceCount` に変えた。`movieCatalogPersonPreferenceCount` は削除した。`*.go` からの参照は 0 件。`movieCatalogTableExists`、`catalog_service.go` のスキーマ、`signal_id` は変えていない。

置き換え後のパッケージテスト:

```
go test -modfile=/tmp/rencrow-mod/go.mod -count=1 ./internal/adapter/viewer/ -run 'TestCurrentBehavior_PersonDetailPreferenceCount|TestHandleMovieCatalog'
go test -modfile=/tmp/rencrow-mod/go.mod -count=1 ./internal/application/moviecatalog/
```

どちらも終了コード 0。置き換え後の全体テスト（`/tmp/RenCrow_CORE`）は build 0、vet 0、test 1。run 21286、pass 21247、skip 38、fail 1。失敗は同じ承認契約検査だけで、置き換え前の全体テストと同じ件数である。

## 残存課題

- `movieCatalogTableExists` は視聴イベントなど、ほかの経路がまだ使う。
- 補助関数の空白除去の差は、件数のリテラル引数では結果に出ない。空白付きの名前を渡す経路は作っていない。

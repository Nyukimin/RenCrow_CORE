# R-1a: 参照されていない映画好み関数の削除

## 判断

削除前に、次の3関数の参照を確認した。

- `movieCatalogSetPersonFavorite`
- `initMovieCatalogPreferenceSchema`
- `movieCatalogPreferenceSignalID`

`rg` の結果は、定義と、この3関数どうしの呼び出しだけだった。テスト、文字列リテラル、`go:linkname` からの参照はない。同じハンドラの現行経路は `moviecatalog.SetPersonFavorite` を使う。`signal_id` の形式と `catalog_service.go` のスキーマ文字列は変えていない。

## 変更

`internal/adapter/viewer/movie_catalog_handler.go` から3関数を削除し、使われなくなった `crypto/sha1` を外した。

## 検証結果

削除後、リポジトリ外の `-modfile` と Go 1.26.12 で次を実行した。

```
go test -modfile=/tmp/rencrow-mod/go.mod -count=1 ./internal/adapter/viewer/ ./internal/application/moviecatalog/
```

終了コード 0。`viewer` 25.632s、`moviecatalog` 0.084s。

削除後の `rg` は、`*.go` では 0 件。計画と監査の文書には、削除対象としての名前が残っている。

全体の build、vet、テストは、この commit の後に `/tmp/RenCrow_CORE` で実行し、結果を下に追記する。

## 残存課題

- Viewer 側の件数関数 `movieCatalogPersonPreferenceCount` は R-1b の対象で、この commit では残している。
- アプリ層の `preferenceSignalID`（`sig_`）は変えていない。

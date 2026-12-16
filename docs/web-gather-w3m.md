# WebGather: w3m による公開HTMLの補助表示

w3m は検索エンジンではない。SearXNG、YaCy、Googleの既存経路は変えず、既知URLまたは検索結果の公開HTMLを読むときだけ `extractor: w3m` を指定できる。Playwright / Browser Actor、標準HTML抽出、PDFの設定はそのまま。

- Tools: `web_gather.fetch` に `{"url":"https://example.org/","extractor":"w3m","store_staging":false}`。検索結果を読む場合は `web_gather.search_and_fetch` に `{"query":"調べたい語","extractor":"w3m","max_fetches":2,"store_staging":false}`。
- CLI: `web-gather url URL --extractor w3m` または `web-gather search-and-fetch QUERY --extractor w3m`。
- 管理者が配布元の更新済み w3m を実行環境に設置し、COREプロセスに `RENCROW_WEB_GATHER_W3M=/usr/bin/w3m` のように絶対パスを設定する。未設定なら使用不可、変数を外すと停止。標準抽出は設定不要。起動環境の設定変更は別途。
- 既存のHTTP側で取得先・転送・アクセス制限を処理。w3mにはリンク先や外部リソース参照を除いた受動HTMLだけを標準入力で渡す。w3mへURL・Cookie・認証情報・ローカル資料は渡さない。429、ログイン、チャレンジを回避しない。
- 入力2 MiB、出力128 KiB、1回3秒、同時2件まで。ツール結果の抜粋は既存の4,000文字上限。本文候補に使うもので、スクリプトの実行、検索結果の発見、電子書籍本文の収集はしない。

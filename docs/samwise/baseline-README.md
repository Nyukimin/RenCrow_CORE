# RenCrow_CORE ベースライン B001（トラック B、計画 v2.1 §2）

対象: Nyukimin/RenCrow_CORE / branch samwise / commit 01b7eff533d241198a038a622abcc9c5a9cdcf95（実行ごとに `.meta` の git_head と、実行前後の `git status --porcelain` が空かを記録）
依存の解決: `-modfile=/workspace/rencrow-audit/go.local.mod`（リポジトリの go.mod と `replace` の1行を除いて同一。go.local.sum は go.sum と同一。RenCrow_Tools は `../RenCrow_Tools/tools/research/research_engine` を参照）

## 構成
- `runs.tsv` 全実行の索引（追記のみ） / `SHA256SUMS`（全ログ・json・meta・表・旧ログの sha256）
- `runs/` 実行ごとの `.log` `.json` `.meta`（読み取り専用）
- `R000-legacy/` 旧ログ（2026-12-10 08:23〜08:44 の前回ベースライン）の凍結コピー。元ファイルと cmp で一致を確認
- `B001/` baseline_packages.tsv / baseline_tests.tsv / first_failures.tsv / skip_reasons.tsv / reference_go1.27.5_vs_required.tsv
- `toolchain_acquisition.md` Go の取得元とチェックサム
- `tools/` 実行・解析スクリプト（run.py, parse.py, tables.py）

## 注意（R001）
R001 は、toolchain 確認のために実行者が誤ったコマンド（`go version -m /usr/bin/env`）を渡したため exit 1 になった実行で、**ベースラインの結果ではない（無効）**。上書きせずに残し、正しい確認は R004。ほかの失敗実行はない。R012（1.27.5、タグなし）の exit 1 は想定どおりの結果で、R013 が `retry_of=R012`（-tags=http2legacy）。

## ID と意味
R001 無効 / R002 fixture 確認 / R003 build / R004 go version / R005 vet / **R006 全体テスト（初回の結果）** / R007・R008 追加の全体テスト（再試行ではない）/ R009〜R011 flaky 候補の事前確認（失敗なしのため retry_of なし）/ R012〜R015 参考検証（Go 1.27.5）

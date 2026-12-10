# Semantic Refactoring 監査レポート — RenCrow_CORE

- 対象リポジトリ/branch/commit: `Nyukimin/RenCrow_CORE` / `samwise` / `01b7eff533d241198a038a622abcc9c5a9cdcf95`（`git ls-remote` で `main` と `samwise` が同じSHAであることを確認）
- 対象範囲: Go のソース全体の配置を確認したうえで、`internal/`（非テストで約44万行）と `cmd/rencrow`（約8.3万行）を重点的に調べた
- モード: **audit**（コード・テスト・設定は一切変更していない）
- 仕様の参照元: `AGENTS.md`、`rules/task-rules.md`（contract／implementation節）、`rules/common/rules_logging.md`（7節）、`docs/04_アーキテクチャ概要.md`（該当行のみ）、EcoSystem の `AGENTS.md`、Semantic Refactoring Skill v1（SKILL.md／01-audit／audit-report／REFACTORING_100／design-contract）
- 現状の `git status`: clean（ローカルの読み取り用クローン `/workspace/rencrow-audit/RenCrow_CORE`。push はしていない）
- 既存テストの状態:
  - `go build ./...` → **exit 1**。非公開の依存 `github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine` を認証なしで取得できなかった（box に GitHub の認証情報がない）
  - `go test ./internal/application/moviecatalog/ ./internal/application/knowledge/ ./modules/` → **ok**
  - `go test` の orchestrator / adapter/viewer / adapter/channels/... / adapter/line → **setup failed**（上と同じ非公開依存のため）。これらの振る舞いは未検証
- 調べ方: 関数の長さは go/ast で全関数を計測（200行以上は61関数）。import の依存は `go list` で全285パッケージを集計。その後、該当する箇所を目で読んで確認した

## 外部へ公開された契約

| 契約 | コード / 仕様上の根拠 | 維持すべき動作 | 未確認 |
|---|---|---|---|
| `ProcessMessage(ctx, ProcessMessageRequest)` | `internal/application/orchestrator/message_orchestrator.go:522`、`distributed_orchestrator_process.go:23`。呼び出し元は channels/*、line、modulebridge、`cmd/rencrow/autonomous_entry.go:140`、`runtime_background_jobs.go:752`、`runtime_viewer_bridges.go:399` | route・task_id・trace_id・session_id の採番、イベント発行の順序、durability barrier（`docs/04…:1637`） | distributed mode を本番で使っているか |
| Viewer の送信 HTTP（legacy / v2） | `internal/adapter/viewer/handler_send.go:415`、`handler_send_v2.go:667` | ステータスコード（400/409/503/202）、応答JSONのフィールド、RAM予約で受け付けられないときはLLMより前に503（`docs/04…:1634`） | E2E（Playwright）は実行していない |
| Webhook（LINE/Slack/Telegram/Discord） | `internal/adapter/line/handler.go:219-300`、`channels/slack/adapter.go:127-190`、`telegram/adapter.go:128-182`、`discord/adapter.go:131-236` | 署名検証、`{"ok":true}` の応答、返信の送り方 | 各サービスの実際の再送仕様 |
| SQLite のスキーマ（`hobby_*`、`movie_preference_signals`） | `internal/adapter/viewer/hobby_graph_handler.go:574-720`、`movie_catalog_handler.go:985`、`internal/application/moviecatalog/catalog_service.go:632` | テーブル・インデックス・`signal_id` の値の形式 | 既存DBに残っている `signal_id` の分布 |
| ToolExecutionScope / owner scope | `line/handler.go:224,272`、`viewer/handler_send.go:175,423,523`、`handler_send_v2.go:685` | 入口ごとの認可主体とデータの見える範囲 | Slack/Telegram/Discord で scope を付けていないのが意図的かどうか |

## 1. 関数と責務

| 対象(path:line) | 観測事実 | 問題かどうかの判断根拠 | 候補変更 |
|---|---|---|---|
| `internal/application/orchestrator/message_orchestrator.go:522-1318` `MessageOrchestrator.ProcessMessage` | 797行、`return` が94か所。session解決→identity→event→persona観測→chat command→slash command→vision→daily brief→explicit DCI→durable store→routing→TTS→実行→検証→保存が1関数に入っている | 変更理由が少なくとも5種類ある（入力の前処理、意図の先取り判定、routing、TTS、永続化）。後述の Distributed 版と同じ知識を持っている | 振る舞いを固定したあと、「route前の意図判定」の段を関数として抽出する（026/037） |
| `internal/application/orchestrator/distributed_orchestrator_process.go:23-398` | 376行。上と同じ並び（identity→session→event→slash→vision→daily brief→DCI→durable→routing→保存）を別に実装している | 同じ知識が2か所にある。しかも**差が出てきている**（意味の表を参照） | 上と同じ |
| `internal/adapter/viewer/movie_catalog_handler.go:949-1005` | `movieCatalogSetPersonFavorite`、`initMovieCatalogPreferenceSchema`、`movieCatalogPreferenceSignalID` を参照しているのは、この3つの関数どうしだけ（rgで確認）。同じハンドラは `:473` で `moviecatalog.SetPersonFavorite` を使っている | アプリ層の `catalog_service.go:591-654` とほぼ同じコードの残骸（008）。**signal_id の作り方だけが違う**（`pref_`+sha1(type\x1ftarget)[:10] と `sig_`+sha1(type:target)[:8]） | 参照されていない3関数を削除する（008）。動的に参照されていないことを確認してから |
| `internal/adapter/viewer/movie_catalog_handler.go:902-914` | `movieCatalogPersonPreferenceCount` は `moviecatalog.personPreferenceCount`（`catalog_service.go:415-427`）と同じSQL。同じファイルの `:477` はアプリ版、`:837` はViewer版を使っている | 同じ知識が2か所にある（002/080）。片方だけ直るおそれがある | `:837` をアプリ版の公開関数 `PersonPreferenceCount`（`catalog_service.go:628`）に置き換える |
| `internal/adapter/viewer/handler_send.go:415-703` `handleSendLegacyWithForegroundPin` | 289行、引数9個。HTTP解析、検証、RAM予約、session解決、ID採番、speech cancel の登録、非同期実行、応答JSONの生成が混ざっている | フェーズが混ざっている（037）、引数が長い（007）。session解決は v2 と重複している（下の行） | session解決を共通の関数に抽出する（026）。エラーの文言とステータスはそのまま保つ |
| `handler_send.go:525-575` と `handler_send_v2.go:773-794` | どちらも「`ResolveSessionBinding` があればそれを使い、なければ `ResolveSessionID` → Validate」の同じ判断を持っている | 同じ変更理由（canonical session の決め方）が2か所にある（002） | 共通の関数 `resolveCanonicalSendSession` を作る。timing の記録とログ文言は呼び出し側に残す |
| `cmd/rencrow/runtime_dependencies.go:892-2297` `buildDependenciesWithClassifierTestConfig` | 1406行。`Dependencies` 構造体は約330行のフィールド（`:330-345` など）。`Shutdown` は `:456-712` の257行 | 巨大な型と関数（006/001）。サブシステムを足すたびにここを編集する（010） | サブシステムごとの builder を1つずつ抽出する（030/046/096） |
| `internal/adapter/config/config_validation.go:22-985`、`config_defaults.go:22-843` | 964行と822行の関数が1つずつ | 長いが、項目ごとに独立した単純な分岐の可能性が高い | 優先度は低い。テーブル化（060）は効果を測ってから判断する |

## 2. 入力操作と意味の対応

| 入り口 | 入力/権限 | 達成したい意味 | 実行先 | 統合時の注意 |
|---|---|---|---|---|
| LINE `line/handler.go:219-268` | 署名＋`channelPolicy`（`:290`）＋ToolExecutionScope（`:224,272-288`）。非同期で5分のtimeout | 会話の1ターンを依頼する | `ProcessMessage` | scope と policy はこの入口に固有。共通化しても入口に残す |
| Slack `slack/adapter.go:127-190` | 署名検証は secret が空なら行わない（`:144`）。scope なし、policy なし。HTTPリクエストの中で同期実行 | 同上 | `ProcessMessage` | 仕様に疑義あり（後述） |
| Telegram `telegram/adapter.go:128-182` | secret が空なら検証しない（`:138`）。scope なし、同期実行 | 同上 | `ProcessMessage` | 同上 |
| Discord `discord/adapter.go:131-236` | 公開鍵が空なら検証しない（`:146`）。scope なし | 同上 | `ProcessMessage` | 同上 |
| Viewer legacy / v2 `viewer/handler_send*.go` → `cmd/rencrow/runtime_viewer_bridges.go:370-405` | owner scope、provenance、RAM予約、foreground pin | 同上（受け付け済みと完了を区別する） | `ProcessMessage` | 認証の絞り込み（`isAuthenticatedMioViewerProvenance` `:351-392,686`）が composition root 側にある |
| superagent run queue `cmd/rencrow/runtime_background_jobs.go:750-770` | 内部のqueue item | 再開を含めて仕事を依頼する | `ProcessMessage` | Resume系のフィールドを保つ |
| autonomous `cmd/rencrow/autonomous_entry.go:135-147` | entryadapter.Request | 同上 | `ProcessMessage` | — |

**観測（よい点）**: 「仕事を依頼する」という意味は、すでに `ProcessMessageRequest` という1つの意味APIにまとまっている。各入口は入力をこの形に変えるだけになっていて、Skill の第2段階の形にかなり近い。

**観測（問題）**: その意味APIの**実装が2つ**あり（Message版とDistributed版）、同じ意図判定の段が食い違っている。

| 判定の段 | MessageOrchestrator | DistributedOrchestrator |
|---|---|---|
| session解決 | owner付きで解決し、private audience の binding も確認（`message_orchestrator.go:530-549`） | ownerなしで解決（`distributed_orchestrator_process.go:28`） |
| chat command / persona観測 | あり（`:698`、`:712`） | なし |
| explicit DCI | `input.WithRoute(RESEARCH)` を渡し、処理後に `writeAssistantSessionTurn`（`:833-845`） | `input` をそのまま渡し、会話の記録はしない（`:217-224`） |
| durable store | `/` で始まる入力は除外し、`CanHandle` を確認、`synchronousPersistenceBeforeEffect` を待つ（`:847-862`） | 無条件に `evaluateDurableStore` を呼ぶ（`:225`） |

この差が仕様なのか不具合なのかは、コードからは判断できない（**未確認**）。

## 3. 階層と依存

`go list` で import を集計した結果（非テストの285パッケージ）。

| 呼出元/依存元 | 相手先 | 現在の依存 | 問題性 | 望ましい境界 |
|---|---|---|---|---|
| `internal/adapter/viewer/hobby_graph_handler.go:574-720`、`hobby_domain_graph_sync.go:173-370`、`movie_catalog_handler.go` ほか | SQLite（`*sql.DB`） | HTTP の UI アダプタが `CREATE TABLE` を11個持ち、INSERT も自分で書いている。DBを直接呼ぶ箇所はViewerの8ファイルで72か所 | UIが保存形式の正本を持っている。`INSERT INTO hobby_items` が `hobby_graph_handler.go:412` と `hobby_domain_graph_sync.go:349` で重複し、更新する列も違う（前者は external_ids_json と metadata_json を更新しない） | hobby graph の保存はアプリ層かinfra層のrepositoryに移し、Viewerはportを呼ぶだけにする |
| `internal/application/{research,sourcefetcher,knowledge,newsbrief,knowledgerelation,webgather}` | `infrastructure/persistence/conversation/l1sqlite` | アプリ層のportがSQLiteアダプタの具体型で書かれている（例: `knowledge/core_importer.go:14-20`）。参照数は research 59、sourcefetcher 48、knowledge 22、newsbrief 19、knowledgerelation 14、webgather 11 | 下位の詳細が上位に漏れている（025）。ただし、置き換える実装がほかにないなら、移す費用に見合わない可能性もある | 2つ目の実装やテスト用の偽物が必要になったportから、型をdomain側に移す（093/096） |
| `internal/adapter/viewer`（12ファイル） | `l1sqlite` | Viewer が永続化の型を直接使っている | UIが保存形式に依存している | 上と同じで、段階的に移す |
| `internal/application/orchestrator/distributed_orchestrator.go:14,33`、`_constructor.go:7,14` | `infrastructure/transport.*MessageRouter` | アプリ層がinfraの具体型を持っている。同じ構造体の `sshTransports` はdomainのport（`:35`）を使っている | 依存の向きが逆（025/093） | MessageRouter が必要とする操作だけをportにする |
| `internal/application/service/worker_execution_service.go:10,34,40`（ほか3ファイル） | `adapter/config.WorkerConfig` | アプリ層がアダプタの設定構造体を使っている | 設定の形が変わるとアプリ層も直す必要がある | アプリ側に値オブジェクトを定義し、composition でそれに変換する |
| `internal/infrastructure/transport/factory.go:7`、`capability/detector.go:10`、`routing/classifierlab` | `adapter/config` | infra層がadapter層に依存している | 依存の向きが入り組んでいる | 同上 |
| `internal/domain/agent/web_research.go:10`（agent 4ファイル、action、conversation） | 外部リポジトリ `RenCrow_Tools/.../contract` | 一番内側のdomainが、非公開の別リポジトリのcontractに依存している。このためdomainは単体でビルドできない（今回のbuild失敗の原因の一部） | **仮説**: cross-moduleの契約として意図した設計の可能性がある | 意図を確かめたうえで、CORE側の型とアダプタに分けるかを判断する |
| 全体 | — | 依存規則のテストは `modules/dependency_rules_test.go` だけで、`internal/` の階層ルールを守らせるテストはない | 上の違反が増えても誰も気づかない | 既存の違反を許可リストにして、`internal/` の階層ルールをarchitecture testにする（再発を防ぐルール化） |

**観測（よい点）**: `internal/application` と `internal/domain` は、具体的なLLM provider（`internal/infrastructure/llm/...`）を直接 import していない。例外は `application/llmops → infrastructure/llmfit` だけ。

## 優先改善候補

| 順位 | 段階 | 対象 | 根拠 | 期待効果 | 関連Rule No. | 変更リスク | 検証 |
|---|---|---|---|---|---|---|---|
| 1 | 関数 | Viewer の映画好みまわりの重複コード | `movie_catalog_handler.go:902-914,949-1005` と `catalog_service.go:415-427,591-654` | 参照されていない残骸と、ID規則の食い違いをなくせる | 008, 002, 080 | 低 | `go test ./internal/adapter/viewer ./internal/application/moviecatalog`（非公開依存を解決する必要あり） |
| 2 | 関数＋意味 | Message版とDistributed版の `ProcessMessage` | 上の表の4つの差 | 意図判定の変更が1か所で済むようになる | 002, 080, 009, 026, 037, 076, 099 | 高 | 両方の版で特性テストを作る→差を仕様として確定する→判定の段を抽出する |
| 3 | 階層 | ViewerのSQL所有（hobby graph） | `hobby_graph_handler.go:412,574-720`、`hobby_domain_graph_sync.go:349` | UIと保存の分離。upsertの重複も解消できる | 083, 025, 036, 002 | 中 | 既存のviewerテスト＋スキーマのgolden master（099） |
| 4 | 関数 | Viewer送信のsession解決の重複 | `handler_send.go:525-575`、`handler_send_v2.go:773-794` | canonical session の決め方が1か所にまとまる | 002, 026, 037 | 低〜中 | ステータスと文言のテスト、E2E |
| 5 | 意味 | Webhook入口の「受信→処理→返信」の重複と方針の差 | `slack:172-188`、`telegram:163-180`、`discord:228`、`line:219-268` | 入口に固有の部分（署名、scope、policy）と共通部分の境界がはっきりする | 002, 080, 062 | 中（認可の差は仕様の確認が先） | adapterごとのテスト |
| 6 | 階層 | アプリ層の port が l1sqlite の型に依存 | `knowledge/core_importer.go:14-20` など | 永続化を置き換えられるようになる | 025, 093, 096 | 中 | パッケージ単体テスト |
| 7 | 階層 | composition root の肥大化 | `runtime_dependencies.go:892-2297`、`runtime_viewer_bridges.go:108-629` | サブシステムの追加が局所的になる | 006, 001, 030, 046, 096 | 中 | 起動のE2E、`Shutdown` の順序のテスト |
| 8 | 階層 | 依存の向きを守らせるテストがない | `modules/dependency_rules_test.go` は modules だけが対象 | 新しく違反が入るのを止められる | 025, 078 | 低（テストを追加するだけ） | そのテスト自身（パーサだけを使うので、非公開依存がなくても実行できる） |

## 提案一覧（Skill の出力フォーマット）

| 優先度 | 具体的根拠(path:line) | 段階 | 維持する契約 | 提案 | 適用Rule No. | 検証 | 未確認 |
|---|---|---|---|---|---|---|---|
| P1 | `internal/adapter/viewer/movie_catalog_handler.go:949-1005`（参照されていない）、`:902-914` と `:837`／`internal/application/moviecatalog/catalog_service.go:415-427,591-654` | 関数 | 好みAPIの応答、`movie_preference_signals` のスキーマ、件数の数え方 | 参照されていない3関数を削除し、`:837` をアプリ版の `PersonPreferenceCount` に寄せる | 008, 002, 080 | viewer と moviecatalog のテスト（moviecatalog は ok、viewer は setup failed） | 既存DBに `pref_` で始まる signal_id の行が残っているか |
| P1 | `message_orchestrator.go:522-1318`（530, 698, 712, 833-845, 847-862）／`distributed_orchestrator_process.go:23-398`（28, 217-225） | 関数＋意味 | ProcessMessage の応答、IDの採番、イベントの順序、durability barrier | まず両方の版の特性テストを作り、差を仕様として確定してから、route前の意図判定の段を共通の関数に抽出する（実行の段は分けたまま） | 002, 080, 009, 026, 037, 076, 099 | orchestrator のテスト（setup failed で未実行） | 差が意図的か。distributed mode を本番で使っているか |
| P2 | `viewer/hobby_graph_handler.go:412,574-720`、`viewer/hobby_domain_graph_sync.go:173-370` | 階層 | `hobby_*` のスキーマ、upsert の意味（どの列を更新するか） | hobby graph の保存を repository に移し、Viewer は port を呼ぶだけにする。最初の一歩は item upsert の一本化 | 083, 025, 036, 002 | viewer のテスト＋スキーマの golden master | 2つの upsert で更新する列が違うのが意図的か |
| P2 | `viewer/handler_send.go:415-703`（525-575）／`handler_send_v2.go:773-794` | 関数 | 400/409/503 の応答と文言、RAM予約→session の順序 | canonical session の解決を共通の関数に抽出する | 002, 026, 037, 007 | viewer のテスト、Playwright の E2E | E2E は未実行 |
| P2 | `channels/slack/adapter.go:144,172-188`、`telegram/adapter.go:138,163-180`、`discord/adapter.go:146,228`、`line/handler.go:219-300` | 意味 | 署名検証、`{"ok":true}` の応答、返信の送り方、LINE の scope と policy | 「受信→処理→返信」の共通部分を整理する。認可の差は仕様疑義として先に確認する | 002, 080, 062 | adapter のテスト（setup failed） | scope と policy がないのが意図的か |
| P2 | `application/knowledge/core_importer.go:14-20` ほか（research 59、sourcefetcher 48 など） | 階層 | 既存の保存の挙動 | port の型を domain 側に段階的に移す。必要になった port から | 025, 093, 096 | パッケージ単体テスト（knowledge は ok） | 移す費用に見合う効果があるか |
| P3 | `cmd/rencrow/runtime_dependencies.go:456-712,892-2297`、`runtime_viewer_bridges.go:108-629,351-392,686` | 階層 | 起動と停止の順序、route の配線 | サブシステムごとの builder を1つずつ抽出する | 006, 001, 030, 046, 096 | 起動の E2E | 停止順序の暗黙の契約 |
| P3 | `orchestrator/distributed_orchestrator.go:14,33`、`service/worker_execution_service.go:10,34,40`、`infrastructure/transport/factory.go:7`、`domain/agent/web_research.go:10`／`modules/dependency_rules_test.go` | 階層 | 既存の公開型 | port 化と値オブジェクト化。`internal/` の階層ルールを architecture test にする（既存の違反は許可リストで固定） | 025, 093, 078 | 追加するテスト自身 | domain が外部contractに依存しているのが意図的か |

## 仕様疑義（リファクタリングでは直さず、報告だけにするもの）

- Slack・Telegram・Discord は、secret や公開鍵が空だと署名の検証をしない（`slack/adapter.go:144`、`telegram/adapter.go:138`、`discord/adapter.go:146`）。設定の検証で secret の有無を確認しているのは LINE だけ（`config_validation.go:441`）。この3つは ToolExecutionScope も channelPolicy も付けていない。
- `handler_send.go:632` は、ユーザーの発言本文をそのまま `%q` でログに出している。v2（`handler_send_v2.go:856`）は本文を出していない。`rules_logging.md` 7.1 の機密情報の例には含まれていないが、v2 との方針の差として確認が必要。
- Message版とDistributed版の4つの差（意味の表）。

## 結論と未確認事項

- この監査で確認できたこと: 上の path:line の観測事実すべて、関数の長さと依存の集計、3パッケージのテストが ok であること、`go build ./...` が非公開依存のため exit 1 になること。
- 現状では判断できないこと: 2つの orchestrator の差が意図的かどうか、distributed mode を本番で使っているか、既存DBに `pref_` で始まる signal_id が残っているか、Slack などの入口に scope がないのが意図的かどうか。
- 追加で見るべきコード/仕様/テスト: `docs/02_機能仕様.md` の会話とルーティング、distributed mode の仕様、orchestrator と viewer のテストの実行結果（RenCrow_Tools を読める認証が必要）、`modules/`、`pkg/`、ほかの `cmd/*`、Viewer のフロントエンド（JS/CSS）、BOARD（`internal/adapter/boardresearch` など）とスケジューラ経路の詳細。
- 最初の安全な変更単位: **候補1**。Viewer の `movie_catalog_handler.go:949-1005` の参照されていない3関数を削除し、`:837` をアプリ版の `PersonPreferenceCount` に置き換える。外部の契約は変わらない。ただし実行前に、非公開依存を解決して viewer のテストが通る状態にする必要がある。

---

## 関数の責務

- **改善した点**: なし（audit モードなので変更していない）。
- **改善候補**: 2つの `ProcessMessage`（797行と376行）、Viewer の送信 legacy ハンドラ（289行・引数9個）、composition root（1406行）、映画好みまわりの重複と残骸。
- **改善しない（保留）**: `Config.Validate` と `setDefaults` の長さ。分岐が単純な可能性が高く、分ける費用に見合う効果がまだ示せない（081）。

## 意味の集約

- **すでにできている点**: `ProcessMessageRequest` が、LINE・Slack・Telegram・Discord・Viewer・superagent・autonomous で共通の意味APIになっている。
- **改善候補**: その意味APIの2つの実装で、意図判定の段（DCI、durable store、chat command、owner付きsession）が食い違っている。Webhook入口の「受信→処理→返信」も4か所で重複している。
- **改善しない（保留）**: 入口ごとの認可（署名、scope、policy）の統一。仕様の確認が先で、リファクタリングでは扱わない。

## 階層依存

- **よい点**: アプリ層とdomain層は、具体的なLLM providerに直接依存していない。modules には依存規則のテストがある。
- **改善候補**: ViewerがSQLスキーマとINSERTを持っていること、アプリ層のportがl1sqliteの型で書かれていること、アプリ層がinfra層の `transport.MessageRouter` を持っていること、アプリ層とinfra層が `adapter/config` に依存していること、domainが外部リポジトリのcontractに依存していること（意図の確認が必要）。
- **再発防止**: `internal/` の階層ルールを architecture test にすることを提案する（既存の違反は許可リストで固定する）。

---

## 追記: ベースラインのビルド・テスト（2026-12-10 08:45 JST）

- 非公開の依存 `github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine`（commit 9a2255dd）の52ファイルを GitHub connector で取得し、`/workspace/rencrow-audit/RenCrow_Tools/tools/research/research_engine` に置いた。52ファイルすべてが Git の blob SHA と一致した。research_engine 自身の依存は `golang.org/x/sys` だけで、それ以外の非公開依存はない。
- ローカルだけで `go.mod` のコピー `/workspace/rencrow-audit/go.local.mod` を作り、`-modfile` で使った。このコピーに `replace ... => ../RenCrow_Tools/tools/research/research_engine` を入れている。リポジトリ内の `go.mod` と `go.sum` は変えていない。`go.work` を試したが、なぜかこの環境では効かなかったので消した。
- box の Go は 1.27.3 で、`x/net v0.54.0` の `http2` が Go 1.27 ではビルドから外れる。そのため grpc v1.78.0 が `undefined: http2.TrailerPrefix` で失敗した。`-tags=http2legacy` を付けると通った。これは環境（ツールチェーンの版）による問題で、コードの問題ではない。
- `go build ./...` は exit 0、`go vet ./...` も exit 0。
- `go test -count=1 ./...` を2回実行した。どちらも ok が286パッケージ、テストファイルなしが29パッケージで、FAIL は1パッケージだけだった。
  - 1回目: `internal/adapter/boardcommunication` の2テストが失敗した。原因は fixture 用の `Tmp/test-runtime` がまだなかったこと（テストはディレクトリがない場合も「symlink」というメッセージを出す）。ディレクトリができたあとは3回とも ok だった。**環境による失敗**。
  - 2回目: `internal/application/taskmanager` の `TestCompleteWithReportRollsBackWhenBatchIsCanceledAfterReportAppend` が失敗した。このテストはファイルサイズを 100µs ごとに見張ってキャンセルする作りで、タイミングに左右される。単独で10回、パッケージ全体で5回やり直したが、すべて ok だった。**flaky** の可能性が高い。
- 前回の監査で setup failed になっていた orchestrator、adapter/viewer、channels、line は、今回すべて ok だった。前回の指摘を変える結果は出ていない。
- `modules/`、`pkg/`、ほかの `cmd/*` も ok だった。外部の Nyukimin モジュールは RenCrow_Tools/research_engine と RenCrow_Harness の2つだけで、Harness は匿名の `git ls-remote` で読めた。まだ読めない非公開依存はない。

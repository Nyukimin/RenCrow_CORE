# RenCrow_CORE 現行正本

この README、`01` から `10` の仕様書、Atlas / Backlog / Implementation Lifecycle仕様、およびIdentity Canonical仕様は、`main` における RenCrow_CORE の唯一の現行正本です。利用者、連携モジュール開発者、contributor が同じ現在仕様を参照できるよう、採用済みの製品契約だけを置きます。

## 読む順番

1. [システム概要](01_システム概要.md)
2. [機能仕様](02_機能仕様.md)
3. [キャラクター・エージェント仕様](03_キャラクター・エージェント仕様.md)
4. [アーキテクチャ概要](04_アーキテクチャ概要.md)
5. [設定リファレンス](05_設定リファレンス.md)
6. [Public API 仕様](06_Public_API仕様.md)
7. [安全・自動実行・データ方針](07_安全・自動実行・データ方針.md)
8. [実装状況・ロードマップ](08_実装状況・ロードマップ.md)
9. [運用ログ・panic保存仕様](09_運用ログ・panic保存仕様.md)
10. [ログ仕様](10_ログ仕様.md)
11. [Atlas / Backlog / Implementation Lifecycle仕様](RenCrow_Atlas_Backlog_Implementation_Lifecycle_仕様.md)
12. [Identity Canonical仕様](architecture/identity/IDENTITY_CANONICAL.md)

Development Methodology v1は別正本を持たず、上記Atlas仕様の第16章に統合します。

### Task・Agent・Run・Action（2027-01-01 採用、実装移行前）

[機能仕様と優先順位](02_機能仕様.md#agentとtaskの共通仕様) ／ [8人の業務分担](03_キャラクター・エージェント仕様.md#8人の業務分担) ／ [実装仕様・学習・仕様テスト](04_アーキテクチャ概要.md#agentとtaskの実装仕様)


## Owner integration notes

- [Live agent/LLM runtime control](operations/live-agent-llm-control.md) records the isolated owner control candidate, persistence and rollout/acceptance boundaries.

- [Build identity wiring](build-identity.md) records the CORE endpoint, CLI, and catalog artifact connections. The shared schema remains in the [RenCrow_EcoSystem build identity specification](https://github.com/Nyukimin/RenCrow_EcoSystem/blob/main/docs/build-identity.md).

## 文書の位置づけ

- `main` のこのREADMEと上記12仕様書だけを、Public向けか内部向けかを問わない現行の製品仕様正本とします。
- `AGENTS.md`、`CLAUDE.md`、`rules/` は作業者向けの実行制約です。製品仕様を再定義せず、この正本を参照します。
- COREと兄弟モジュールの連携境界、入出力の意味、責務分担はこの正本で定義します。兄弟モジュールのdocsは各モジュール内部の実装詳細を補足できますが、この正本を上書きしません。差異がある場合はこの正本を基準に兄弟モジュール側を更新します。
- 全moduleは[システム概要のNo-Human-Gate](01_システム概要.md#no-human-gateとreject再考)と
  [安全方針のReject-Driven Revision](07_安全・自動実行・データ方針.md#reject-driven-revision)に従います。
  人の判断待ちを製品workflowへ追加せず、reject時は前提・設計・思想を再考した新revisionを検証します。
- 標準Go配布、Ubuntu／Windows／macOS共通契約、外部system、optional sidecar、
  Python／Node.js依存、CUDA用WSLの扱いは
  [アーキテクチャ概要の「標準Go配布境界」](04_アーキテクチャ概要.md#標準go配布境界)を正本とします。
- Character SystemPrompt、Stable RuntimeContext、RecallPack、Variable RuntimeContext、
  User Messageの責務、順序、AI使用境界、KVキャッシュ、Viewer表示、必須検証は
  [アーキテクチャ概要の「Prompt Context Assembly」](04_アーキテクチャ概要.md#prompt-context-assembly)を
  唯一の現行正本とし、実装、ログ、test、兄弟moduleのdocsで別構造を再定義しません。
- IdleChatの夜間制作、完成成果物だけの画面限定再生、前景優先と自動再開禁止は
  [機能仕様の採用済み契約](02_機能仕様.md#夜間制作画面限定再生の採用済み契約)を正本とします。
  presence・quick stop・終了保存の責務は
  [アーキテクチャ概要](04_アーキテクチャ概要.md#core-foreground-presenceとidlechat排他ライフサイクル)、
  transportとV2 requestは[Public API仕様](06_Public_API仕様.md#core-foreground-presence-api-v2)を参照します。
- Durable Data Storeの媒体role、mount、module別subtree、CORE DB path、追加判断主体、impact class、
  Storage Proposal、Manifest、lifecycle、backup／restore契約は
  [設定リファレンスの「DB物理配置とbackup」](05_設定リファレンス.md#db物理配置とbackup)を
  唯一の現行正本とします。兄弟moduleのREADMEは所有subtreeと設定入口だけを補足します。
- Conversation、UserMemory、Knowledge Memoryの入力原本を束ねる`Common Raw Data`は、21番目の
  catalog DB、新module、外部systemではなく、COREが所有する論理source-of-truth層です。source adapter、
  immutable intake、domain projection、Recall、backup／restoreの一方向契約は[機能仕様のCommon Raw Data](02_機能仕様.md#common-raw-data-intakeとdomain-projection)、
  [アーキテクチャ概要の記憶ストレージ](04_アーキテクチャ概要.md#記憶ストレージ)、[安全・データ方針のKnowledgeとMemory](07_安全・自動実行・データ方針.md#knowledge-と-memory)を参照し、設定入口と実装状態は05／08で確認します。
- LLM Ops / Hardware Capability（llmfit統合）はStatus: Proposed・未実装の機能であり、
  [機能仕様の「LLM Ops / Hardware Capability（llmfit統合）」](02_機能仕様.md#llm-ops--hardware-capabilityllmfit統合)を
  正本とします。構成は04、設定は05、APIは06、安全境界は07、実装状況は08の該当章で確認します。新しい正本ファイルは追加しません。
- RenCrow_Harness（独立したnative Go実行プログラム）はStatus: 採用済み設計・未実装（設計v0.2.2、2026-10-07）であり、
  COREとの所有権・process境界・Context供給は
  [アーキテクチャ概要の「RenCrow_Harness委譲境界」](04_アーキテクチャ概要.md#rencrow_harness委譲境界)を正本とします。
  利用者から見た機能は[機能仕様](02_機能仕様.md#rencrow_harness作業委譲)、Shiroの対象routeは
  [キャラクター・エージェント仕様](03_キャラクター・エージェント仕様.md#shiroのnative-coding実行profile)、
  設定とstore配置は[設定リファレンス](05_設定リファレンス.md#rencrow_harness委譲設定)、
  Public APIとの境界は[Public API仕様](06_Public_API仕様.md#rencrow_harness-native-rpcとの境界)、
  由来とHuman relay・実行modeは[安全方針](07_安全・自動実行・データ方針.md#rencrow_harness委譲の安全境界)、
  工程と実装状況は[ロードマップ](08_実装状況・ロードマップ.md#rencrow_harnessロードマップ)、
  相関は[ログ仕様](10_ログ仕様.md#rencrow_harness委譲の相関)、
  ID発行の境界は[Identity Canonical仕様](architecture/identity/IDENTITY_CANONICAL.md#51-rencrow_harnessのissuer境界)の
  該当節で確認します。新しい正本ファイルは追加しません。
- 実装、production wiring、test、config は現在状態を確認する証拠です。正本と差異が見つかった場合は事実を照合し、採用する契約をこの正本へ反映してから実装を合わせます。
- 実装済み、未実装、deployment依存を区別します。
- 現行正本に必要な情報が不足している場合は、該当する `01` から `10`、Atlas仕様、またはIdentity Canonical仕様を更新します。Identity Canonical仕様の正規配置である`docs/architecture/identity/`を除き、別の正本ディレクトリ、版付き正本、補助正本を追加しません。

## 検討資料

以下は設計検討の原記録です。採用された内容の現行契約と実装段階は上記の既存正本で確認し、原記録を別の更新正本にしません。

- [タスク管理仕様案](調査/タスク管理仕様案.md)：ユーザーの状況確認・追加、エージェントの自分の残タスク確認・追加、日常タスク台帳、管理場所とファイル名。2026-11-17に設計採用、2026-11-18にローカル実装・検証を完了。本番未反映。現在の正本は02〜10とし、この資料は設計検討の原記録。

最終整理日: 2026-10-24

## RenCrow Research候補仕様

[横断検索・情報収集Tool総合仕様 v2.1](調査/RenCrow_Research_Tool_Spec_v2.1.md)は候補・履歴の原文。現行の機能契約は[02](02_機能仕様.md)、構成は[05](05_設定リファレンス.md)、実装境界は[04](04_アーキテクチャ概要.md)、受付と専門解析portは[06](06_Public_API仕様.md)、安全境界は[07](07_安全・自動実行・データ方針.md)、実装・配備・実機受入の段階は[08](08_実装状況・ロードマップ.md)、実行証拠は[10](10_ログ仕様.md)を参照する。source実装だけで実機合格としない。

**BD1（目標・未配備）**　3資料の切替条件は[Atlas仕様 第18章](RenCrow_Atlas_Backlog_Implementation_Lifecycle_仕様.md)、実装設計は[Atlas実装仕様 第32章](調査/RenCrow_Atlas_Backlog_Implementation_Lifecycle_実装仕様.md)を参照。

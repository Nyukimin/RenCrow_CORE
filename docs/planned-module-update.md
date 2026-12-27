# 計画的なモジュール単独更新

## 目的と区分

正常なバージョン更新は障害復旧とは別の状態遷移である。既存の KeepAlive が
対象を正常に再起動した場合に、それを CORE の障害と誤認して稼働中の依存先まで
全体停止してはならない。反面、単独更新を理由に無関係な障害を黙殺してはならない。

本変更は、既存 launcher の許可範囲・認証を広げず、単独更新の厳密な契約、
監視の計画更新状態、両者の永続状態を一体化するブリッジを実装する。
対象限定 broker・配備 adapter・native owner client/XPC transport のコードと隔離検証を
含む。**ただし正規の本番 Mach service 設置・署名済み owner enrollment、保護鍵、
実 owner 由来の全処理終端/継続証拠が未成立であり、現段階は候補である。**

## 正本の役割

- EcoSystem の配備定義と既存監視 plan: サービスの実際の起動 domain、正規依存関係、
  readiness、許可されたモジュールの対応。caller が自由に起動コマンドを指定しない。
- EcoSystem `docs/binary-redeployment.md`: 承認済み配備資材、source/build revision、
  digest、旧版バックアップ、ロールバックと採用記録の運用契約を再利用する。
- EcoSystem `scripts/check_runtime_builds.py --component`: 対象コンポーネントの稼働版照合。
  `scripts/register_build.py`: 採用版の記録。照合・採用記録だけでは実行ファイル入替の
  許可やプロセス制御を与えない。
- CORE `internal/application/moduleupdate`: 秘密・パス・任意引数を受け取らない、
  owner 認可済み操作 ID / module ID / release ID のみで実行する純粋な controller。
- CORE `cmd/rencrow/resilience_stack_planned_update.go`: 監視に対象限定の計画更新 intent
  を追加。`resilience_stack_module_update_journal.go`: controller と監視が同じ
  root 保護状態への atomic CAS で整合するブリッジ。既存障害監視を置換しない。

## 状態遷移

1. 正規 owner 認可、既存監視 lock と共用する排他、root 保護されたリリース定義から
   対象を確定する。旧版・新候補の digest、実行 identity、サービス PID/起動 epoch、
   依存関係と非対象状態を照合し、期限を持つ durable intent を作る。
2. 対象の旧資材をすべて検証してバックアップ。受付制御・処理終了の正規証拠を
   確認後、対象だけ依存逆順に停止、入替・依存順起動を行う。実ファイル変更のたび
   に `Pending` を先に永続化する。KeepAlive と整合する場合は既設起動先の安全な
   atomic replacement を用い、起動中 inode を直接上書きしない。
3. 明示的に互換性が証明された非対象 dependent の一時的な readiness 低下のみ、
   その PID/epoch/実行 identity が不変の間に限って許容する。その他の非対象障害、
   PID 変化、期限超過、未知の状態は `recovery-required` として記録・報告する。
4. 更新対象が正しい新 artifact/実行 identity で稼働し、依存を含む readiness が
   回復し、非対象の実行状態が保持されていることを確認し、一度の原子的な保存で
   新しい監視 baseline、操作 receipt、intent 解除を確定する。
5. 失敗時は対象だけの正規ロールバック。操作結果不明なら自動再操作せず、
   まず既存の `Pending` に対する独立証拠を要求する。復旧完了後に通常監視へ戻す。
   別の真の障害を記録した場合は旧 baseline を保持して通常の障害検知に渡す。
   同一 operation ID の再実行は既存 receipt を返し、重複操作しない。

意図的停止は保護定義に明記し、更新の際に復旧対象として勝手に起こさない。
依存先を明記しただけでは再起動の許可にならない。依存の一時的な変動許可も
root 保護済みの政策で個別の依存 edge を証明したものに限定する。

## 権限と今後の実運用条件

通常の更新のために管理者パスワードを何度も入力させない設計は、既存 OS の権限を
廃止することではない。必要なら一度だけ正規の管理者認証で、固定操作と対象だけを
扱う最小権限 broker を設置する。既存正規 owner 認証の独立したプロセス identity
検証と監査、署名されたリリース定義、保護された資材移送、共有 lock、厳密な
path/owner/mode/symlink 検証が成立して初めて実操作を可能にする。ユーザー入力の
shell/任意コマンド、一般 sudo 許可、パスワード保存、同じ UID だけを根拠にした
owner impersonation は禁止する。

現 controller は非対象の別障害や実操作結果が未知の場合に fail-closed する。
監視単体は他の真の障害を記録し、検証済み対象 rollback が終われば通常復旧に渡す。
実 launchd 対象限定操作には既存 `ValidateTarget` / `Inspect` / `Readiness` /
`Bootout` / `Bootstrap` と同じ監視共有 lock を使用する。実行ファイルは固定の保護
release catalog を照合し、openat/nofollow、ACL、owner/mode、完全バックアップ、
SHA/build stamp、atomic rename/fsync を検証する。現物 witness には公開 Darwin
`libproc` の PID 出生時刻、実行 mapping vnode inode/device と固定実ファイル digest
を対応させる。既存依存は意図的に非対象（ProtectedOnly）。共有 executable や
ユーザー所有 LaunchAgent は証明された read-only binding に限り観測し、更新権限を
付けない。root が明示承認した固定祖先 GID の group-write 例外も ProtectedOnly
観測専用であり、world-write、symlink、不明/許可ACL、対象資材の緩和は不可。モデル
物理 instance/awake が必要な依存は健康 HTTP だけを証明として扱わない。

別障害と同時に対象 rollback を安全に確定する実 owner 証拠、既存外部モデルの
独立 instance receipt、実 owner-controlled ingress drain は未成立。未確認 release を
本番採用しない。

## 隔離検証と受入

- `go test -race ./cmd/rencrow -run '^TestResilienceStack'`
- `go test -race ./internal/application/moduleupdate`
- `go vet ./internal/application/moduleupdate`
- fixture では対象切替、KeepAlive PID 差替、複数対象・異モジュール依存、明示された
  dependent の一時 readiness 低下、意図停止、無関係な障害、期限、並行更新の拒否、
  journal 保存失敗、認可拒否、別 service mapping、rollback と中断後の回復を検証する。
- 実運用導入前には、実サービスの起動前後の version/digest/epoch/readiness、非対象
  全サービスの PID/epoch とモデルロード維持、失敗時旧版復旧、独立監視障害検出を
  正規認証済み手段で確認する。過去の隔離 fixture 合格を実機導入合格と表現しない。

## 本番専用管理経路の候補と一度の導入条件

### 機能の接続

- `internal/application/moduleupdate/deployment*.go`: descriptor 固定の採用済み資材
  更新、rollback、物理終了証明のない Pending を繰返さない実行 adapter。
- `protected_catalog.go`, `protected_observed.go`: 正本の exact CID/Revision/SHA
  release catalogue、protected-only の観測専用依存。既存全体の状態を監査できること
  と全体の起動停止権限を持つことは別物である。
- `cmd/rencrow/resilience_stack_module_update_broker.go`: 既存 root monitor plan と
  共有 lock/atomic journal。root 保護 policy の hash と採用 catalog の exact hash を
  owner challenge に結び付け、root の同一 scope 内で再確認する。
- `internal/application/moduleupdate/owner_broker.go`, `ownerxpc/`: macOS 公開 XPC
  API の毎メッセージ署名要件、actual peer UID/audit session と exact enrolled CDHash、
  一回限りの nonce、epoch、元の operation/module/release/expiry/保護 policy を
  P-256 署名で検証する。クライアントは固定サービスのみ、相手 broker 自体も正規署名
  を検証し、改変 challenge を signer に渡さない。署名結果の汎用 oracle を設けない。
- `cmd/rencrow/resilience_module_owner_enrollment_darwin.go`: 公開 Security API で
  root 保護された実 signed owner artifact の厳密 code requirement/hardened runtime、
  Debug/JIT/library-validation disable 等を拒否。実鍵の登録と実署名済み client は
  一度の正式設置の前提であり、未確認の証明書から勝手に認証を完了させない。
- `cmd/rencrow/resilience_module_root_factory_darwin.go`: 既存 launchd operator、
  root fixed catalog、実 kernel loaded image、local model listener/awake/identity、
  独立 external instance/owner receipt ports を固定 wiring する。最後の正規 owner
  receipt authority 未接続の場合に install/mutation へ進む既定経路はない。

### 受付と復旧

CORE 又は他 module の正規 ingress を閉じ、accepted 処理が永続終端または再開可能な
checkpoint、外部処理が真正 terminal、unknown がないことを、その実処理の owner が
証明する。単なる `active HTTP=0`、`finish_reason`、timeout、lease expiry を物理終了
とみなさない。モデル/Gatewayを無関係に停止させない。正規 receipt を要求し、
未成立ならこの候補は本番操作を拒否する。

owner admission seal は終端 journal CAS が完了するまで保持する。CAS 成功後だけ exact
receipt で正常受付を戻す。通信切断・reply loss 後に同じ operation ID を再照合しても
既存 terminal receipt を返し、mutation を繰り返さない。Pending 不明の場合は実 owner
の証拠を得て対象のみ rollback する。未知の結果を成功にすることはない。

既設 CORE ingress fence/LLM Node には、まだ外部 physical work の全終端証明が
揃わない実装もある。`all_process_work_attested=false` を変更して合格を装わず、CORE に
由来する処理だけの真正 receipt を整えてから接続する。他 client の generation や
常駐モデルを本件のために停止させない。

### 一回の正規インストール計画（未実行）

1. 署名・保護鍵の独立 owner enrollment と実 client→broker の exact positive/negative
   接続を、現場の正規署名 identity で検証する。署名鍵の保存・一般 agent への key
   取扱い・任意署名 API を追加しない。署名/鍵登録に必要な正規認証が残る場合は明示。
2. 実監視 plan と全部の保護依存の既知 instance を照合。対象の新旧 adopted artifact、
   保護 catalogue、正常更新だけの monitor intent 対応版を用意。ユーザー writable な
   target の既設起動先を条件緩和せず、最小の対象だけ root 保護資材へ移設する計画を
   作る。read-only 依存を移設/停止しない。root monitor helper の旧ファイル/登録/
   state schema をバックアップし、監視用 helper と対象の lifecycle を分離する。
3. 独立した実 owner receipt の全契約と実外部 model continuity が成立、全準備済みの
   場合のみ、一度の正規管理者認証で root 専用 Mach service と狭い既存監視/配備契約
   を設置する。任意コマンド root broker、永続広域 sudo、権限緩和は禁止。
4. まず一時隔離の実 launchd job と認証済み実 client で、exact approve/reject、
   単独版更新→対象 rollback、通信断 receipt 再照合、状態・プロセス・一時資材の完全
   cleanup を確認する。次にユーザーが依頼した対象 module だけを正規更新し、
   非対象サービス PID/起動 epoch/model residency、対象 hash/version/実 image と
   真の外部障害検知を readback する。既存 production 受入とは常に区別する。

一般ユーザーが通常更新のたびに sudo を実行することが目的ではない。初回の信頼設置
を実際の正規認証で完了した後にだけ、正規の限定操作をパスワードなしで扱える。現状
この初回設置・実 signed client/鍵 enrollment・actual production receipt は未完了である。

### 実機での非破壊検証（任意の明示 opt-in）

`python3 scripts/verify_module_launchd_fixture.py --run-benign-fixture` は非rootの random
user-domain 一時ジョブだけを使用する。実旧 Mach-O 起動、同じ起動先 atomic replacement
の旧PID保持・inode変化、KeepAlive による新 loaded image、対象 bootout/旧版 restore/
bootstrap、旧 image、全一時プロセス/登録/資材 cleanup を確認する。本物のroot daemon
設置/本番サービス再起動ではない。実行前後に既存全サービスと物理モデルの独立
状態を照合し、本番モデルを停止させない。`RENCROW_TEST_LIVE_READONLY_MODEL=1` の
専用テストは既存2 local model の `/health` `/props`・awake・実listener PID だけを
照合し、モデル生成を行わない。通常CIはこの実機 opt-in を実行しない。

# 計画的なモジュール単独更新

## 目的と区分

正常なバージョン更新は障害復旧とは別の状態遷移である。既存の KeepAlive が
対象を正常に再起動した場合に、それを CORE の障害と誤認して稼働中の依存先まで
全体停止してはならない。反面、単独更新を理由に無関係な障害を黙殺してはならない。

本変更は、既存 launcher の許可範囲・認証を広げず、単独更新の厳密な契約、
監視の計画更新状態、両者の永続状態を一体化するブリッジを実装する。
**ここには本番用の特権 broker、署名済み owner client、実ファイル配備 adapter の
インストールや公開 API は含まれない。** 現段階は隔離試験用である。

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
ただし実 broker で「別障害が生じながら対象だけを安全に rollback」する独立証拠と
実際の launchd/各モジュール adapter は未検証。未確認の release を本番採用しない。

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

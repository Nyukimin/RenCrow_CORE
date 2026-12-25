# Viewer 資源利用状況

管理Viewerの「資源利用状況」（`/viewer?tab=resources`）に、登録したLAN内端末のCPU、RAM、GPU、VRAM、温度、物理SSD/HDD、ボリューム、実I/O、NIC送受信、LLM実測TPSをまとめる。PORTALの公開APIやFunnelには新規経路を追加しない。

## 配置と更新

観測は既存COREのViewer読取GET `/viewer/resource-monitor` のみ。資源監視タブ内のChrono専用文書は初回表示時に読み込まれ、他タブのCSS・JS・入力欄へ影響しない。同一originの既存Viewerアクセス制御を維持する。UIは1秒ごとに共有キャッシュを読取し、画面一時停止中は読取/再描画だけを停止する。バックエンドは初回読取後、COREプロセス内の単一時計で継続する。各端末の取得は最大3並列、取得済み端末から個別公開。全収集完了後20秒以上の間隔を置き、SMARTは別段階・最大2並列・最低5分間隔。Linuxのドライブ温度は低頻度かつ当該ディスクI/O観測時のみ取得する。毎秒新しいSSHやCIMを起動しない。センサー1秒実測は既存経路では保証できないため欠測・実測時刻を表示する。1秒のキャッシュ再読取と実機1秒測定は別物。

全端末の実測だけをCORE内の有界60秒履歴に保持する。キャッシュ再読込では新規点を作らず、独立LLM観測時刻を保ち、欠測・取得失敗の区間は空白（実測点が2.5秒以内の連続時のみ結ぶ）。履歴は再起動を越えて捏造/復元しない。温度の物理機器同一性と独立取得時刻を維持し、旧値は「前回値」を明示する。取得不能はオフラインの証明ではない。設定から除外した端末の履歴は消去する。

追加エージェント・公開ポート・モデル生成・負荷試験・sudo・SSH信頼設定変更は不要。CORE稼働ユーザーの既存Python3（`/usr/bin/python3`）と既存OpenSSHだけを使用する。Windows対象は既存PowerShell/CIM、Linux対象は既存Python3。配置時はCORE現行版との完全な差分と通常のViewerアクセス制御を確認する。計画停止のある配備は `docs/agent-heartbeat.md` の正式 `stack-maintenance enter/leave` を使用し、保守開始/解除と監督transactionの完了・旧systemジョブの復元権限を確認できない場合は本番切替を行わない。既存依存サービスや意図停止サービスを変更してreadinessを通してはならない。

## 所有者だけの設定

COREを実行する利用者の `~/.rencrow/resource-monitor.json`（通常ファイル、所有者本人、0600）に明示された観測元だけを使用。設定/アドレス/認証情報/実端末の観測結果をGitへ登録しない。例のIDやSSH別名は任意のローカル設定であり、ネットワークをスキャンしない。

```json
{
  "nodes": [
    {"id":"host-a", "kind":"local-mac", "llms":[{"name":"local model", "origin":"http://127.0.0.1:8080"}]},
    {"id":"host-b", "kind":"ssh-windows", "host":"trusted-host-alias"},
    {"id":"host-c", "kind":"ssh-linux", "host":"trusted-linux-alias"},
    {"id":"host-d", "kind":"host-key-unconfirmed"},
    {"id":"host-e", "kind":"unregistered"}
  ],
  "warnings": []
}
```

`host` はCOREユーザーの既存SSH別名。BatchMode、StrictHostKeyChecking=yes、UpdateHostKeys=no、エージェント転送・X11・ProxyCommand・ProxyJump・RemoteCommand・ローカル転送を無効。新しい鍵、既知ホスト登録、パスワード、sudoは要求しない。一度別のクライアントから接続成功していても、COREホストの信頼/認証が未成立なら「ホスト鍵確認待ち」で保持する。LLMはループバック/RFC1918アドレスと明示ポートを持つ既存HTTP(S) originに限定し、GET /metrics と必要時 /propsのみ、redirect/任意URL/生成リクエスト不可。

### 閾値と表示の契約

`warnings` は任意。各項目は `node_id`、`metric`（`cpu_temp`, `gpu_temp`, `disk_temp`, `cpu`, `gpu`, `ram`, `vram`）、`device_id`（個別機器に設定する場合のみ）、数値 `warn` と `critical`。同一node/metric/deviceの重複や順序が不正な設定を拒否する。機器仕様に合わせ所有者が設定した値だけを警告に用い、モックの温度閾値は導入しない。機器交換時は個別閾値の再照合が必要。異常テストのデータは独立したテストfixtureだけに置く。

Chronoの24列・7端末・真鍮SVG・埋込みChrono WOFF・5分類パネル・7段CRTは承認HTMLを正本に移植。数値フォント/ダイヤルは原本と同一、試作用wave/模擬警告データは製品コードから除去。RAMはGiB、Disk I/Oは10進MB/s、ネットワークはMb/s。代表GPU指標はGPUごとの最大（専用VRAM率のみ比較、共有RAMは別表示）、NIC代表値は同じNICの観測送受信合計が最大の1本・リンク使用率も同一NIC。個体別GPU/LLMグラフ切替と機器詳細を表示する。

## 測定値の意味

- RAM: Windows OS可用物理メモリ、Linux MemTotal - MemAvailable、macOS top PhysMem used（丸め・再利用可能キャッシュ含む）、macOS可用余裕表示は別指標。
- GPU: NVIDIA nvidia-smi、Linux AMD sysfs、Apple IOAcceleratorの公開されている実機カウンタ。Apple GPUの共有RAMはシステムRAMと二重計上しない。分離できないGPUセンサーは未取得。
- ストレージ: 物理デバイス行（未マウント含む）と論理ボリューム行を合算しない。Windows Get-Disk/PhysicalDiskの媒体種別はUnspecifiedなら未取得。OS Disk.NumberとWin32_DiskDrive.Index/PHYSICALDRIVE番号・PerfDisk先頭番号が一意一致した場合のみそのI/Oを取得する。物理デバイスとの照合は一意UniqueIdまたは一意serial（Storage / Win32）・同一容量による候補が一つ、全体も一対一の場合に限る。識別対応が未確定でも、正規のOS Diskカウンタを容量の重複しない別行で表示。serial/UniqueIdは対象端末内の照合だけに使用し、レスポンスやログに含めない。I/Oと温度の取得時刻は別記。USBのOS HealthStatusはSMART総合診断と同義ではない。温度はWindows既存StorageReliabilityCounter・Linux sysfs、別取得時刻を保持し、物理ID/モデル/容量/busの照合が一致する場合のみ前回センサー値を表示。ドライブの交換後は照合不能値を引き継がない。Macは安全な内蔵データボリュームと内蔵iostat合計のみ（read/write分離未取得）。任意のNAS/外部ファイルシステム探索はしない。
- I/O: OSカウンターの読込/書込差分または既存formattedカウンタ。MB/s（10進単位）。ネットワークは実送受信量Mbps（10進bit/s）、リンク速度とは異なる。同一NICの正規カウンタとリンク速度から受送回線使用率を算出。RTT・損失率は既存正規取得経路がない機器では未取得とし、能動通信を勝手に追加しない。
- LLM: 既存llamacpp:/metricsと/propsの読取。設定モデル名は設定名と明示し、/propsで確認した公開モデル名またはGGUF等ファイルのbasenameだけを表示（実パスは返さない）。要求別現在decode、現在性を確認できたエンジン集計、瞬時・要求別未確認のエンジンゲージ、起動後累積実測は区別。待機/休止時に現在速度を表示しない。/propsのみで生成中・ロード済みを断定しない。性能測定のための入力/生成や、estimateを実測に置き換えることはしない。
- 不明、未登録、通信不可、未取得、実測0、前回値を区別。温度の機種別上限は別資料を必要とするため、温度だけで異常判定しない。時刻表示はJST、保存・比較はISO 8601。

## 受入試験

```sh
go test ./internal/infrastructure/resourceobserve ./internal/adapter/viewer ./internal/features/viewer
python3 -m unittest discover -s internal/infrastructure/resourceobserve -p 'test_*.py'
node --test internal/adapter/viewer/viewer_resources.test.cjs internal/adapter/viewer/viewer_chrono_contract.test.cjs
```

実機収集を行わない単体試験は、正規の既知ホスト外をアクセスしないこと、非読取API拒否、遅い端末を待たず段階表示、二重取得抑止、実測0/未取得、前回値/温度独立時刻、誤った物理ディスクへ温度を適用しないことを検査する。運用環境では、既存Viewerの実ページ経由でPC/スマートフォン表示と実観測元を確認する。本番稼働版が取得できず元の動作との完全照合ができない場合は、無関係のmain差分を混ぜて本番再配置しない。

### 隔離ブラウザ検証

`TestChronoViewerBrowser` は実際の埋込みHTML/asset/Get handlerを `httptest` のloopbackで動作させ、別ブラウザから `/viewer?tab=resources` に到達する。`RENCROW_CHRONO_FIXTURE` に隔離観測fixture、`RENCROW_CHRONO_BROWSER_RUNNER` に `internal/adapter/viewer/viewer_chrono_browser_runner.cjs`、既存Playwrightのmodule所在は `RENCROW_CHRONO_PLAYWRIGHT`、既存Chromiumの実行ファイルは任意の `RENCROW_CHRONO_CHROME` を指定する。所有者観測記録はGitに入れず、必要時だけprivate環境に用意する。スクリーンショットは `RENCROW_CHRONO_SCREENSHOTS=1`。承認モック比較は隔離fixtureの `RENCROW_CHRONO_REFERENCE` のみで、本番assetにモックは含めない。

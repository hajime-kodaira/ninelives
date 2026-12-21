# ninelives

Claude、OpenAI Codex、Google Antigravity の**残り使用率**を [RunCat Neo](https://kyome.io/runcat/) のメニューバーに出す macOS 向けの小さな Go ツールです。猫の九生（nine lives）＝残機、という名前です。

```
🩺 57%      ← メニューバー（Claude）
┌───────────────────────────────────────────┐
│ Claude                                    │
│ 5h        57% left · 1h36m  ████████░░░░░ │
│ 7d        93% left · 3d18h  ████████████░ │
│ 7d Fable  89% left · 3d18h  ████████████░ │
└───────────────────────────────────────────┘

⚡ 97%      ← メニューバー（Codex）
┌──────────────────────────────────────┐
│ Codex                                │
│ 5h       97% left · 2h55m  ██████████│
│ 7d       99% left · 6d21h  ██████████│
│ Resets  1 available                  │
└──────────────────────────────────────┘
```

`-lives` を付けると `57%` の代わりに `6/9` 表示になります。

## 何をしているか

Claude Code の `/usage` が内部で叩いているエンドポイント `GET https://api.anthropic.com/api/oauth/usage` から、5時間 / 週間 / モデル別週間の消費率を取り、RunCat Neo のカスタムメトリクス形式の JSON に書き出します。RunCat 側はそのファイルをファイルシステムイベントで監視していて、書き換わった瞬間にカードを更新します（ポーリングもネットワークアクセスもなし）。

認証には Claude Code が既に保存している OAuth トークンをそのまま使います（macOS Keychain の `Claude Code-credentials`、なければ `~/.claude/.credentials.json`）。**使用量の上限はアカウント単位で共有されている**ので、この数字は Claude Desktop の Settings → Usage や claude.ai で見えるものと同じです。API キーも `.env` も要りません。

依存は Go の標準ライブラリのみで、シェルスクリプトもありません。定期実行の launchd エージェント登録まで含めて `ninelives install` の一発で完結します。

## Codex の usage（別カード）

`ninelives codex` を頭に付けると、OpenAI Codex CLI の残り使用率を**別のカード**として出せます。Claude 側の挙動は一切変わりません。

```bash
ninelives codex install     # io.local.ninelives.codex として別エージェントを登録
ninelives codex status      # codex.json とエージェントの状態を見る
ninelives codex uninstall
```

| | Claude | Codex |
| --- | --- | --- |
| データ元 | `GET api.anthropic.com/api/oauth/usage` | `GET chatgpt.com/backend-api/wham/usage` ＋ `GET …/wham/rate-limit-reset-credits` |
| トークン | Keychain `Claude Code-credentials` / `~/.claude/.credentials.json` | `~/.codex/auth.json`（`$CODEX_HOME` 可変） |
| metrics ファイル | `claude.json` | `codex.json` |
| カード | 🩺 `Claude` / `staroflife` | ⚡ `Codex` / `bolt` |
| エージェント | `io.local.ninelives` | `io.local.ninelives.codex` |

Codex 側は Claude の `/usage` と同じく非公式エンドポイントで、Codex CLI のレートリミット表示（`/status`）が内部で叩いているものと同じです。窓のラベル（`5h` / `7d`）はレスポンスの `limit_window_seconds` から動的に出すので、口座によって窓の構成が違っていても壊れません。

**Resets 行には専用エンドポイントの `available_count` を使っています。** `wham/usage` にも `rate_limit_reset_credits.available_count` が入っていますが、実測で Codex アプリの表示と食い違った（3 vs 1）ため、アプリと一致する専用エンドポイントの方を信用します。この取得に限ってはサイドカー扱いで、そちらだけ失敗しても窓の行だけのカードを書きます（エラーログには理由が残ります）。

- **401 が続くとき**は ChatGPT トークンが失効しています。更新は Codex CLI 自身がやるので、`codex` を一度起動すれば直ります。
- **レート制限は未計測です。** Codex CLI 自身が同じエンドポイントを常時ポーリングしているため既定の 120 秒間隔で問題なかったですが、429 を食らったら Claude と同じ仕組みで backoff します（`ninelives codex status` の `backoff` 行で確認できます）。

## Antigravity の usage（別カード）

[Antigravity CLI](https://antigravity.google/docs/cli/commands/usage/) の `agy usage --json` を使います。残量が不明な場合とゼロの場合を区別するため、ninelives のサポート対象は **v1.5.28 以降**です。Google アカウントでログインしておいてください。Gemini API キーでのログインには対応していません。

```bash
ninelives antigravity -stdout    # カードの内容を確認
ninelives antigravity install    # 120 秒ごとに更新
ninelives antigravity status
ninelives antigravity uninstall
```

RunCat Neo の「設定 → メトリクス → カスタムメトリクス → +」で `~/.config/runcat-neo-metrics/antigravity.json` を選びます。以下は複数の枠がある場合の表示例です。手元で実測したのは Gemini の週間枠のみで、5 時間枠と Claude/GPT 枠は未実測です。

```
✨ 82%
┌─────────────────────────────────────────────┐
│ Antigravity                                 │
│ Gemini 5h      82% left · 2h15m  ████████░░ │
│ Gemini 7d      65% left · 3d12h  ███████░░░ │
│ Claude/GPT 5h  95% left · 4h10m  ██████████ │
│ Claude/GPT 7d  90% left · 5d02h  █████████░ │
└─────────────────────────────────────────────┘
```

- **カード**には、CLI が残りの割合を返した枠だけを表示します。回数だけの枠と AI クレジットは表示しません。リセット時刻がない行は残量だけを表示します。
- **メニューバー**は Gemini の 5 時間枠が既定です。`-bar 7d` で週間枠を選べます。選んだ枠自体が応答にない場合だけ、もう一方の枠を使います。選んだ枠の残量が不明な場合や Gemini の両枠がない場合は `—` を表示します。明示的なゼロは `0%` です。`-bar min` は Claude/GPT を含め、残量が分かる行の最小値です。`-lives` も使えます。
- **自動更新**には専用のエージェント `io.local.ninelives.antigravity` を使います。`agy` は PATH、`~/.local/bin/agy`、`~/.gemini/bin/agy` の順に探し、`agy usage --json` に成功するものをそのまま使います。`~/.gemini/bin/agy` に古い版が残っていても、次に見つかる新しい版にフォールバックします。launchd の PATH はターミナルと異なるので、自動更新だけ失敗する場合は `ninelives antigravity status`（`last error` に試した `agy` のパスが出ます）と `~/Library/Logs/ninelives-antigravity.log` を確認してください。
- **取得に失敗した場合**や残量の割合が分かる行が一つもない場合は、最後のカードを残します。定期実行では同じ失敗を一度だけログに記録します。`-stdout` で先にエラーを確認しても、定期実行の初回ログは残ります。`agy usage --json` で動作を確認し、認証が切れていれば `agy` でログインし直してください。CLI のエラーから 429 を検出した場合は `.ninelives-antigravity-state.json` に待機を記録し、5 分間更新を休みます。

## 必要なもの

- macOS
- [RunCat Neo](https://kyome.io/runcat/)
- Go 1.22 以降（ビルド時のみ）
- Claude カードを出す場合のみ: Claude Code でログイン済みであること（`claude` を一度起動すればトークンが保存されます）
- Codex カードを出す場合のみ: Codex CLI でログイン済みであること（`codex` を一度起動すれば `~/.codex/auth.json` が保存されます）
- Antigravity カードを出す場合のみ: [Antigravity CLI](https://antigravity.google/docs/cli/getting-started/) v1.5.28 以降で Google アカウントにログイン済みであること

## インストール

clone は不要です。3通りあります。以下は Claude の例です。Codex だけを使う場合は `ninelives install` を `ninelives codex install` に、Antigravity だけを使う場合は `ninelives antigravity install` に読み替えてください。

### 1. `go install`（Go がある人向け）

```bash
go install github.com/hajime-kodaira/ninelives@latest
ninelives install
```

**`ninelives: command not found` になったら、`~/go/bin` が PATH に無いだけです。** エージェント自体は絶対パスで登録されるので影響を受けません。困るのは後から `ninelives status` と打てないことだけです。

```bash
# 今どうなっているか
BIN="$(go env GOBIN)"; [ -n "$BIN" ] || BIN="$(go env GOPATH)/bin"
ls -l "$BIN/ninelives"
case ":$PATH:" in *":$BIN:"*) echo "PATH: ok";; *) echo "PATH: $BIN が通っていません";; esac
```

バイナリがあって PATH だけの問題なら、どちらかで解決します。

```bash
# A. PATH を通さずフルパスで叩く（これだけでインストールは完了します）
"$BIN/ninelives" install

# B. PATH を通す
echo "export PATH=\"\$PATH:$BIN\"" >> ~/.zshrc && exec zsh
```

そもそもバイナリが無い場合は `go install` 自体が失敗しています。Private リポジトリなので `GOPRIVATE` を付け忘れていないか確認してください。`install` 実行時にも PATH の警告を出すようにしてあります。

### 2. リリースバイナリ（Go すら不要）

```bash
mkdir -p ~/bin
curl -L -o ~/bin/ninelives https://github.com/hajime-kodaira/ninelives/releases/latest/download/ninelives_darwin_arm64
chmod +x ~/bin/ninelives
~/bin/ninelives install
```

Intel Mac なら `ninelives_darwin_amd64` です。チェックサムは同じリリースの `SHA256SUMS` にあります。バイナリは macOS ランナーでビルドしてアドホック署名済みなので、Apple Silicon でもそのまま起動します。

### 3. ソースから

```bash
git clone https://github.com/hajime-kodaira/ninelives.git
cd ninelives
go run . install
```

`go run` のバイナリは一時ディレクトリに作られて消えてしまうので、`install` はそれを検知して自動的に `~/bin/ninelives` へコピーし、そのパスを launchd に登録します。ダウンロードしたバイナリを `/tmp` から実行した場合も同じです。ビルド先を自分で決めたいときは `-bin` を使ってください。

---

`6/9` 表示にしたいなら、どの方法でも `install` に `-lives` を付けます。

`install` がやることは3つです。

1. 一度更新を試みて `~/.config/runcat-neo-metrics/claude.json` を生成する（トークンが無ければここで失敗します。更新を見送った場合は理由を表示し、待機が明けたあとの実行で生成します）
2. `~/Library/LaunchAgents/io.local.ninelives.plist` を書く
3. `launchctl bootstrap` で読み込む（再実行時は先に `bootout` するので何度でも上書きできます）

更新間隔の既定は **120 秒**です。`-interval` で変更できますが、下限は 60 秒です（理由は[レート制限](#レート制限)を参照）。

登録前に中身を見たいときは `ninelives install -dry-run` で plist だけ標準出力に出ます。

ファイルができたら RunCat Neo 側で登録します。

> **設定 → メトリクス → カスタムメトリクス → +**
> `~/.config` は隠しディレクトリでファイル選択ダイアログに出てこないので、**Cmd+Shift+G** でパスを直接貼り付けてください。

動いているかは `ninelives status` で確認できます。

```
agent    loaded
plist    /Users/you/Library/LaunchAgents/io.local.ninelives.plist
log      /Users/you/Library/Logs/ninelives.log
metrics  /Users/you/.config/runcat-neo-metrics/claude.json
backoff  none
         updated 1m02s ago · bar 57%
         5h         57% left · 1h36m
         7d         93% left · 3d18h
         7d Fable   89% left · 3d18h
```

アンインストールは `ninelives uninstall`（RunCat 側のカード削除だけ手動です）。

## サブコマンド

```
ninelives [flags]              1回だけ取得して metrics ファイルを書く
ninelives codex [flags]        同左（Codex 側の codex.json に）
ninelives antigravity [flags]  同左（Antigravity 側の antigravity.json に）
ninelives install [flags]      定間隔で更新する launchd エージェントを登録する
ninelives codex install [flags]  同左（別エージェント io.local.ninelives.codex に）
ninelives antigravity install [flags]  同左（別エージェント io.local.ninelives.antigravity に）
ninelives uninstall            エージェントを解除して書いたものを消す
ninelives codex uninstall
ninelives antigravity uninstall
ninelives status               登録状況と最後に書いたカードを表示する
ninelives codex status
ninelives antigravity status
ninelives version
```

| フラグ | 既定値 | 説明 |
| --- | --- | --- |
| `-out` | `claude.json` / `codex.json` / `antigravity.json`（`~/.config/runcat-neo-metrics/` 内） | 出力先 |
| `-lives` | false | `57%` ではなく `6/9` で表示する |
| `-extra` | false | ツールが認識していない枠も行に出す（Claude のみ） |
| `-credits` | false | 追加クレジットの使用額を行に出す（Claude） |
| `-bar` | `5h` | メニューバーに出す窓。`5h` / `7d` / `min`（最も残りが少ないもの） |
| `-title` | `Claude` / `Codex` / `Antigravity` | カードのタイトル |
| `-symbol` | `staroflife` / `bolt` / `sparkles` | カードの SF Symbol 名 |
| `-timeout` | `15s` | HTTP または `agy` のタイムアウト |
| `-raw` | false | 待機状態やローカルの期限を確認せず、生レスポンスを表示します。Claude / Codex はヘッダも標準エラーに出します。Antigravity は `agy usage --json` の成功時の出力を表示します（`run` のみ） |
| `-stdout` | false | カードを標準出力へ。Claude / Antigravity が更新待ちの場合は標準エラーに理由を表示し、終了コード 0 で終了（`run` のみ） |
| `-bin` | | バイナリをここにコピーしてそれを登録する（`install` のみ） |
| `-interval` | `120` | 更新間隔（秒）。下限 60（`install` のみ） |
| `-dry-run` | false | 登録せず plist を表示して終了（`install` のみ） |
| `-keep-metrics` | false | metrics ファイルは消さない（`uninstall` のみ） |

`install` に付けた表示系フラグはそのまま plist の引数に埋め込まれます。既定値のままのフラグは書かれないので、生成される plist は読みやすいままです。

出力される JSON はこの形です。`normalizedValue` がある行にだけバーが描かれます。

```json
{
  "title": "Claude",
  "symbol": "staroflife",
  "metricsBarValue": "57%",
  "metrics": [
    { "title": "5h", "formattedValue": "57% left · 1h36m", "normalizedValue": 0.57 },
    { "title": "7d", "formattedValue": "93% left · 3d18h", "normalizedValue": 0.93 }
  ],
  "lastUpdatedDate": "2026-08-30T16:33:14Z"
}
```

## 構成

| ファイル | 役割 |
| --- | --- |
| `main.go` | サブコマンドとプロバイダ（claude/codex/antigravity）の振り分けとフラグ |
| `usage.go` | Claude の認証トークンの取得と usage エンドポイント |
| `codex.go` | Codex の認証トークンの取得と wham エンドポイント（usage / reset credits） |
| `antigravity.go` | Antigravity CLI の実行とモデルグループ別の残量取得 |
| `card.go` | RunCat Neo のカード生成と整形 |
| `state.go` | 実行をまたぐ 429 のバックオフ、Claude の認証待ち、通知済みの状態 |
| `install.go` | launchd エージェントの登録・解除・状態表示 |

## 注意点

**Claude と Codex のエンドポイントは非公式です。** 公式ドキュメントに記載がなく、ベータヘッダが `oauth-2025-04-20` と日付付きになっている＝一度は変わっている証拠なので、将来予告なく壊れる可能性があります。壊れたら `-raw` でレスポンスを見てください。レスポンスの形が変わっても動くよう、新しい `limits` 配列と古い `five_hour` / `seven_day` の両方を読めるようにしてあります。

### 知らない枠が増えたとき

このエンドポイントは `limits` 配列のほかに、`omelette_promotional` や `amber_ladder` といったコードネーム付きのフィールドを大量に返します。ほとんどは `null` ですが、期間限定の増枠のようなものが将来ここに現れる可能性があります。

- **`limits` に新しい `kind` が増えた場合は、何もしなくても行が増えます。** 知らない `kind` はその名前のままラベルになります。
- **トップレベルに知らない枠が現れた場合は、初回だけ標準エラーに通知します。** 常駐させていれば `~/Library/Logs/ninelives.log` に残ります。表示に加えるには `-extra` を付けてください。

現在この口座では `nimbus_quill` が（`null` ではなく利用率 0 で）返ってきています。

```
$ ninelives -stdout -extra -credits
  5h            46% left · 1h36m
  7d            87% left · 2d20h
  7d Fable      80% left · 2d20h
  nimbus_quill  100% left
  Credits       $7.35 used        ← 金額なのでバーは出ません
```

メニューバーの数字は常にプラン本体の枠だけを見ます。認識していない枠が 0% だからといって、バーが満タンに見えることはありません。

<a id="レート制限"></a>
2026-08-31 の実測では、5 分間の 6 リクエスト目で 429 と `Retry-After: 300` が返りました。2026-11-28 に確認したログでは、過去の 429 全 125 件で待機時間は 1 時間でした。待機時間は応答の `Retry-After` に従います。

初回の実測では、60 秒間隔で枠を使い切る計算になります。既定の 120 秒は、同じ枠を使う Claude Code の `/usage` に余裕を残すためです。60 秒未満は `-interval` が受け付けません。

**429 を受けたら次回以降の実行をスキップします。** launchd の `StartInterval` は固定で「待て」と伝えられないので、`Retry-After` を `~/.config/runcat-neo-metrics/.ninelives-state.json` に記録し、その時刻まではリクエストを投げずに即終了します（終了コード 0）。枠が空けば自動的に再開し、記録は消えます。429 の待機時間は `ninelives status` の `backoff` 行で分かります。Codex 側は同じディレクトリの `.ninelives-codex-state.json` に別々に記録するので、片方の 429 がもう片方のカードを止めることはありません。

**失敗しても JSON を上書きしません。** RunCat 側は最後に成功した値を保持したまま「◯分前」だけが古くなるので、止まっていることが見て分かります。エラーや通知は時刻付きで `~/Library/Logs/ninelives.log` に残ります。

**Claude のトークンが期限切れ、または 401 で拒否された場合**は、`claude` を一度起動して更新してください。期限を取得できる認証情報では、案内を一度だけ出し、期限が変わるまで問い合わせを休止します。記録された認証待ちは `ninelives status` の `auth` 行で確認できます。更新を検知した次の実行で再開します。429 の待機中は、サーバーが指定した時刻を過ぎてから再開します。環境変数など期限が分からないトークンは毎回確認し、同じ 401 の案内を繰り返さないようにします。

**Keychain について。** launchd エージェントから `security find-generic-password` でトークンを読むため、ログインキーチェーンがアンロックされている必要があります（通常のログインセッションなら自動的にアンロックされています）。初回にアクセス許可のダイアログが出た場合は許可してください。

## ライセンス

MIT。詳細は [LICENSE](LICENSE) を参照してください。

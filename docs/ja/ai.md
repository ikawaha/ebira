---
title: AI と使う
tags: [guide, ai]
---
## MCP

ebira は MCP のサーバーです。AI のクライアントに ebira の URL を登録すると、AI がノートを探し、読み、collab のノートブックに書けます（[ノートブックの種別と AI](kinds.md)）。private のノートブックは見えません。

サーバーの URL と Claude Code に登録するコマンドは、歯車のメニューの「AI とつなぐ（MCP）…」（デスクトップアプリはヘルプのメニュー）に、今のサーバーのアドレスで出ます。コピーのアイコンで写せます。

AI がつなげるのは、ebira のサーバーが動いている間だけです。サーバーのアドレス（設定ファイルの `addr`）を変えたら、登録し直してください。

## Claude Code に登録する

どれも同じ登録をします。ユーザーのスコープ（`--scope user`）に登録するので、どのプロジェクトからも使えます。

- **Web UI**: 歯車のメニューの「AI とつなぐ（MCP）…」の「Claude Code に登録」（デスクトップアプリはヘルプのメニュー）。
- **ターミナル**: `ebira mcp add`。登録するコマンドを見せて、確かめてから実行します（`-yes` で確かめずに、`-print` で出すだけ）。
- **自分で**: 次のコマンド（アドレスを変えていれば、そのアドレス）。

```
claude mcp add --transport http --scope user ebira http://localhost:13579/mcp
```

登録したあとに始めた Claude Code のセッションから使えます。登録されているかは `claude mcp list` か、Claude Code の中の `/mcp` で確かめられます。アドレスを変えたあとは、ボタンか `ebira mcp add` で、前のアドレスの登録を新しいアドレスに置き換えられます。

### ボタンが出ないとき

ボタンは、ebira のサーバーが Claude Code（`claude`）を見つけられるときだけ出ます。サーバーがその機械の `claude` を実行して登録するためです。

- Claude Code が入っていない: 入れてから、ダイアログを開き直してください。
- 別の機械のブラウザで開いている: ボタンはサーバーの機械の Claude Code に登録するので、出しません。使う機械のターミナルでコマンドを実行してください。

### プロジェクトごとの登録

前にローカルのスコープ（`--scope local`。そのプロジェクトだけで、`claude mcp add` の既定）で登録していると、そのプロジェクトではそちらが使われます。そのプロジェクトのディレクトリで `claude mcp remove ebira -s local` を実行すると、ユーザーのスコープの登録が使われます。

### ebira を新しくしたとき

ebira の版を上げると、MCP のツールの引数や答えが変わることがあります。動いている Claude Code のセッションは、つないだときに読んだツールの説明を持ち続けるので、古い説明のまま呼んで失敗することがあります（「unknown field」や、答えが形に合わないというエラー）。ebira を新しくしたら、動いているセッションで `/mcp` からつなぎ直してください。それでも直らなければ、セッションを始め直します。

### つながっているか確かめる

AI に ebira とつながっているかを確かめさせるときは、`list_notebooks` のように必ず答えが返るツールを使わせてください。無いノートを `get_note` で読ませる方法は、毎回エラーとして残るので、本当の失敗と見分けにくくなります。

## Claude Code からノートを切り離す

ノートブックの種別（private など）の決まりは、ebira の MCP を通るときにだけ効きます。Claude Code はファイルを読み書きする道具やシェルも持っているので、ノートのファイルを直接読めば、private のノートも見えます。ノートを Claude Code から切り離し、MCP だけで扱わせるには、次の 3 つを設定します。

1. ノートと ebira のファイルを、Claude Code に読み書きさせない（Claude Code の設定）
2. ebira を MCP のサーバーとして登録する（Claude Code の設定。上の「Claude Code に登録する」）
3. パスキーを設定する（ebira の設定。[パスキー](passkey.md)）

### 1. ファイルを読ませない

ユーザーの設定 `~/.claude/settings.json` に次のように書くと、どのプロジェクトでも効きます（`~/notes` は、自分のノートのディレクトリ（設定ファイルの `notes_dir`）に置き換えてください）。

```json
{
  "permissions": {
    "allow": ["mcp__ebira__*"],
    "deny": [
      "Read(~/notes/**)", "Edit(~/notes/**)",
      "Read(~/.cache/ebira/**)", "Edit(~/.cache/ebira/**)",
      "Read(~/.local/state/ebira/**)", "Edit(~/.local/state/ebira/**)",
      "Edit(~/.config/ebira/**)"
    ],
    "disableBypassPermissionsMode": "disable"
  },
  "sandbox": {
    "enabled": true,
    "allowUnsandboxedCommands": false,
    "failIfUnavailable": true,
    "filesystem": {
      "denyRead": ["~/notes", "~/.cache/ebira", "~/.local/state/ebira"],
      "denyWrite": ["~/notes", "~/.cache/ebira", "~/.local/state/ebira", "~/.config/ebira"]
    }
  }
}
```

- ノートのディレクトリのほかに、ebira が使う 3 つの場所も禁じます。
  - `~/.cache/ebira`: 検索の索引。ノートの題名と本文を持っています。
  - `~/.local/state/ebira`: ノートの前の版（履歴）と、パスキーとセッションの鍵。
  - `~/.config/ebira`: 設定ファイル。書き換えられると、`auth: none` に戻されてしまうので、書くことを禁じます。ノートと共有する設定の既定（`_ebira.yaml` の `defaults`）には `auth` を書けないので、ノートの側から戻されることはありません（[設定](settings.md)）。
  - `XDG_CACHE_HOME`・`XDG_STATE_HOME`・`XDG_CONFIG_HOME` を変えていれば、その場所にします。
- `permissions.deny`: ファイルを読む道具（Read・Grep・Glob と、シェルの `cat` などのよく使うコマンド）と、書く道具（Edit・Write など）に、これらの場所を使わせません。deny はほかの設定の allow より先に効きます。パスは `~/` か `//`（絶対パス）で書きます。`/` 1 つで始めると、設定ファイルの場所からのパスになります。
- `permissions.allow`: ebira の MCP のツールを、毎回確かめずに使わせます（確かめたいなら書かない）。
- `sandbox`: シェルのコマンドを OS のサンドボックスの中で動かし、これらの場所を読み書きさせません。deny の決まりは、ファイルの名前を書かないコマンド（ノートのディレクトリでの `grep -r`）や、自分でファイルを開くスクリプト（Python など）には効かないので、これで防ぎます。`allowUnsandboxedCommands: false` は、サンドボックスの外でやり直すことを、`failIfUnavailable` は、サンドボックスが使えないときに外で動かすことを止めます。
- `disableBypassPermissionsMode`: 確かめと決まりを飛ばすモード（`--dangerously-skip-permissions`）を使えなくします。

ebira のサーバーは、Claude Code の外で動く別のプロセスなので、これらの決まりに関係なくノートを扱えます（それが目的です）。

### 2. MCP を登録する

上の「Claude Code に登録する」のとおりです。Claude Code は MCP を通してだけノートを扱い、種別の決まり（private は見えない、collab にだけ書ける）が効きます。

### 3. パスキーを設定する

サンドボックスの中からも、ebira のサーバー（`http://localhost:13579`）には届きます。既定（`auth: none`）の ebira は、REST API の呼び出しをすべて人として扱うので、Claude Code がシェルから REST API を呼べば、private のノートも読み書きできてしまいます。

パスキーを設定する（`auth: passkey`）と、REST API はパスキーでログインしたセッションのある呼び出しだけを受け付けます。MCP は今までどおり AI として使えます。設定のしかたは[パスキー](passkey.md)のとおりです。

- ebira のコマンド（`ebira sync` など）も、Web UI での承認を求めるようになります。Claude Code が出した承認の URL やコードは、承認しないでください。
- パスキーの代わりに、Claude Code のサンドボックスのネットワークの設定で、ebira のサーバーへの接続を禁じる方法もあります。設定はそれだけで済みますが、Claude Code から手元のサーバー（開発中の別のサーバーなど）につなげなくなることがあります。環境が許せば、こちらのほうが簡単です。ただし、ノートにファイルを足すときに ebira が渡す URL へも送れなくなるので、ファイルは base64 の文字で送ることになります。書き方は Claude Code の説明（sandboxing のネットワーク）を見てください。

### 気をつけること

- サンドボックスは macOS・Linux・WSL2 で動きます。Windows では、シェルのコマンドはサンドボックスなしで動くので、deny の決まりだけになります。
- Claude Code のプロンプトで `!` を付けて自分で打ったコマンドは、サンドボックスの外で動きます。
- ノートのディレクトリの中で Claude Code を起動しないでください（そこが作業のディレクトリになります）。
- 設定の書き方は Claude Code の版で変わることがあります。詳しくは Claude Code の説明（permissions と sandboxing）を見てください。

## ほかのクライアント

MCP のサーバーを JSON の設定ファイルに書くクライアント（Claude Code のプロジェクトの `.mcp.json` など）では、次の形で書きます。書き方はクライアントによって少し違います。`ebira mcp add -print` も、今のサーバーのアドレスでこの形を出します。

```json
{
  "mcpServers": {
    "ebira": {
      "type": "http",
      "url": "http://localhost:13579/mcp"
    }
  }
}
```

Claude Desktop（`claude_desktop_config.json`）のように、サーバーをコマンドとして起動するクライアントでは、[mcp-remote](https://www.npmjs.com/package/mcp-remote) を間にはさみます:

```json
{
  "mcpServers": {
    "ebira": { "command": "npx", "args": ["mcp-remote", "http://localhost:13579/mcp"] }
  }
}
```

## ツール

| ツール | すること |
|---|---|
| `list_notebooks` | ノートブックを、種別とノートの数と一緒に一覧する |
| `list_notes` | ノートブックやタグのノートを、ページに分けて一覧する |
| `list_tags` | タグを、ノートの数と一緒に一覧する |
| `list_marks` | マークを、付けた名前と一緒に一覧する |
| `search_notes` | ノートを日本語でも英語でも検索する。結果には該当箇所の抜粋が付く |
| `get_note` | ノートを、本文と版（version）と一緒に取得する |
| `create_ai_note` | collab のノートブックに新しいノートを書く。drop のノートブックには置くだけ。`body_format: html` で HTML のノート（[HTML のノート](html.md)） |
| `import_ai_note` | Markdown のファイルを、front matter と参照する画像ごと、新しいノートとして同じように取り込む |
| `add_ai_file` / `start_ai_upload` | collab のノートブックのノートに画像やファイルを足す（base64 か、1 回だけのアップロードの URL で）。`replace` で同じ名前のファイルを置き換える |
| `delete_ai_file` | collab のノートブックのノートのファイルを消す |
| `update_ai_note` | collab のノートブックのノートを書き換える。マークを付ける、アーカイブへ移すこともできる。`get_note` の版が要る。長い本文は一部だけ変えられる（`append` で末尾に書き足す、`edits` で本文の一部を置き換える） |
| `delete_ai_note` | collab のノートブックのノートをゴミ箱へ移す。`get_note` の版が要る |
| `move_ai_note` | collab のノートブックのノートを並べ替える |
| `create_ai_separator` など | collab のノートブックの区切り線を作る・変える・動かす・消す（[区切り線と並び順](separators.md)） |
| `create_ai_notebook` | AI が書くための、新しい collab のノートブック（か、その中のサブノートブック）を作る |
| `rename_ai_notebook` | collab のノートブックの名前を変える。ID は変わらない |
| `archive_ai_notebook` | collab のノートブックをアーカイブへ移す・戻す |
| `make_notebook_private` | ノートブックを AI から見えなくする。戻せるのはあなただけ |

版があるので、AI の変更は安全です。AI が読んだあとでノートが変わっていれば、その変更は拒まれ、あなたが書いた内容は上書きされません。AI が置き換えたり消したりしたファイルも残り、[履歴](history.md)から戻せます。

つないだら、ふつうの言葉で頼めます:

- 「ebira のノートから、SQLite の索引について書いたものを探して要約して」
- 「旅行タグのノートを読んで、持ち物リストを作って」
- 「今日わかったことを『AI と共有』のノートブックにノートとして書いて」
- 「パスポートの更新を忘れないよう、inbox にメモを置いて」

## アシスタント

`a` で開く右の欄では、ノートを探して読み、質問に答えます。答えには、使ったノートへのリンクが付きます。使うには、Claude（Anthropic）・Gemini（Google）・OpenAI のどれかの API キーが要ります。

### API キーを渡す

キーは設定のファイルに書きません。設定の「アシスタント」の「API キー」で、提供元ごとにキーの読み方を選びます。サーバーは、アシスタントを初めて使うとき（右の欄を開いたとき）にキーを読み、メモリだけに持ちます。保存するとすぐに当たり、起動し直さなくてよいです。

- 1Password（op）: キーのシークレット参照（`op://Private/Anthropic/credential` の形。1Password のフィールドのメニューの「シークレット参照をコピー」）を書きます。[1Password の CLI](https://developer.1password.com/docs/cli/) を入れ、1Password のアプリの設定の「開発者」で「1Password CLI と連携」をオンにします。読むときに Touch ID などの確かめが出ます。
- Bitwarden Secrets Manager（bws）: 値がキーのシークレットの ID を書きます（`bws secret get <ID> --output json` を動かし、JSON の `value` をキーにします）。[Secrets Manager の CLI](https://bitwarden.com/help/secrets-manager-cli/)（`bws`）と、そのシークレットを読めるマシンアカウントのアクセストークン（`BWS_ACCESS_TOKEN`）が要ります。サーバーの環境変数に無ければ、ログインシェルの `BWS_ACCESS_TOKEN`（`~/.zprofile` などで export しているもの）を使います。
- Bitwarden（bw）: パスワードがキーの項目の名前か ID を書きます。[Bitwarden の CLI](https://bitwarden.com/help/cli/)（`bw`）は、保管庫のロックを外している間（`BW_SESSION` がある間）だけ読めます。端末で `export BW_SESSION=$(bw unlock --raw)` としてから `ebira server restart` で起動し直してください（デスクトップアプリが起動したサーバーには `BW_SESSION` がありません）。
- Bitwarden（rbw）: [rbw](https://github.com/doy/rbw)（Bitwarden の非公式の CLI）の項目の名前を書きます。rbw のエージェントがロックを外したまま持つので、どこから起動したサーバーでも読めます。ロック中は pinentry がマスターパスワードを聞きます。
- コマンド: キーだけを 1 行で出すコマンドを書きます。sh（Windows では cmd.exe）で、入力なしで動かします。たとえば:
    - macOS のキーチェーン: `security find-generic-password -w -s anthropic`
    - Bitwarden を Touch ID で開く [bwbio](https://github.com/jeanregisser/bitwarden-cli-bio)（Bitwarden のデスクトップアプリで生体認証とブラウザとの連携をオンにする）: `bwbio get password "Anthropic API key"`
    - pass: `pass show anthropic`

設定のファイル（`~/.config/ebira/config.yaml`）には、`anthropic_key_command`・`gemini_key_command`・`openai_key_command` として書かれます:

```yaml
anthropic_key_command: op read op://Private/Anthropic/credential
gemini_key_command: bws secret get be8e0ad8-d545-4017-a55a-b02f014d4158 --output json
openai_key_command: rbw get "OpenAI API key"
```

- コマンドが失敗したときは、アシスタントの欄に理由が出ます。欄を開き直すと、もう一度読みます。
- コマンドが失敗したら、ログインシェルの PATH（Homebrew で入れた `op` や `bws` など）と、サーバーに無いパスワードマネージャーの変数（`BWS_ACCESS_TOKEN`・`BW_SESSION`・`OP_SERVICE_ACCOUNT_TOKEN`）を足して、もう一度動かします。デスクトップアプリや Finder から起動したサーバーには、シェルの設定が無いためです。
- コマンドの出力は、キーだけの 1 行か、`value` を持つ JSON（`bws` の形）です。
- 提供元を選んでいなければ、キーのある最初の提供元（Anthropic・Gemini・OpenAI の順）を使います。
- これらは端末ごとの設定で、ほかの端末と共有しません（`_ebira.yaml` の `defaults` に書いても使いません）。サーバーがパスキーなし（`auth: none`）でこの機械の外から受け付けているときは、Web UI からは変えられず、設定のファイルで変えます。

環境変数 `ANTHROPIC_API_KEY`・`GEMINI_API_KEY`（か `GOOGLE_API_KEY`）・`OPENAI_API_KEY` でも渡せます。環境変数があれば、コマンドより先に使います。たとえば:

```sh
op run --env-file=.env -- ebira server restart
```

設定の `provider` に知らない名前を書いたときや、選んだ `provider` のキーが無いときは、アシスタントだけが止まり、ほかはそのまま使えます。止まった理由はこの欄に出ます。

## AI にノートを示す

プレビューの題名の後ろの鎖の印（か `Y`）で、ノートの URL か Markdown のリンクをコピーできます。URL の `#note/` の後ろがノートの ID で、AI はその ID でノートを読めます。

---
title: コマンド
tags: [guide, terminal]
---
| コマンド | 働き |
|---|---|
| `ebira [-lang en\|ja]` | TUI を開く。サーバーが無ければ裏で起動する |
| `ebira web [-no-open]` | ブラウザで Web UI を開く。サーバーが無ければ裏で起動する |
| `ebira server start` / `stop` / `restart` / `status` | 裏のサーバーを操作する。`restart` は動いていたときのフラグを引き継ぐ |
| `ebira serve` | サーバーを前面で動かす |
| `ebira import [-notebook ID] [-force] [-dry-run] パス…` | Markdown のファイルと、それが参照する画像をノートとして取り込む |
| `ebira search [-json] [-body] [-notebook ID] 検索語…` | ノートを探す（下の「ノートを探すコマンド」） |
| `ebira list [-json] [-body] [-notebook ID] [-tag 名前] [-q 検索語]` | ノートブックやタグのノートを、その並びのまま一覧にする |
| `ebira files check [-delete]` | 使われていない画像やファイルと、切れた参照を探す |
| `ebira sync [-remote URL]` | git と同期する（コミット、上流のブランチのマージ、push）。`-remote` で先にリポジトリにつなぐ（[同期](sync.md)） |
| `ebira auth passkey [-no-open]` | パスキーを、使い捨ての URL で登録する（[パスキー](passkey.md)） |
| `ebira auth reset [-yes]` | パスキーをすべて消し、すべてのセッションを終える（パスキーを無くしたときなど） |
| `ebira mcp add` | Claude Code に MCP のサーバーとして登録する（[AI と使う](ai.md)） |
| `ebira raycast` | Raycast に ebira の拡張を読み込む（macOS。下の「Raycast から使う」） |
| `ebira version` | 版を出す（作ったコミットと、`ebira server status` がサーバーについて出すビルド） |

どのコマンドも `-h` で使い方が出ます。サーバーは、ノートのディレクトリごとに 1 つだけ動き、TUI・Web UI・MCP が共有します。

## サーバーのフラグ

`ebira serve` は次のフラグを受け取ります。`ebira server start` と `ebira server restart` も同じです:

| フラグ | 既定値 | 意味 |
|---|---|---|
| `-notes` | 設定ファイルの `notes_dir`、無ければ `./notes` | ノートのディレクトリ |
| `-addr` | 設定ファイルの `addr`、無ければ `localhost:13579` | 待ち受けるアドレス |
| `-search` | ノートのディレクトリの `_ebira.yaml` の `search`、無ければ `bigram` | `like`、`bigram`、`trigram`、`en`、`ja`（[検索の書き方](search.md)） |
| `-watch` | `true` | ノートを監視して索引を更新する |
| `-lang` | 設定ファイルの `lang`、無ければブラウザの言語 | Web UI の言語: `en` か `ja`（TUI の言語は `ebira -lang` か設定ファイルの `lang`、無ければ `$LANG`） |
| `-provider`、`-model` | API キーが設定されている提供元 | アシスタントのモデル: `anthropic`・`gemini`・`openai` |
| `-git-sync` | 設定ファイルの `git_sync`、無ければ同期しない | 起動時と、この間隔（`10m` など）で git と同期する |
| `-auth` | 設定ファイルの `auth`、無ければ `none` | `none` か、パスキーでログインした Web UI だけをあなたとして扱う `passkey` |

フラグの既定値は設定ファイルで決められます（[設定](settings.md)）。

## ノートを探すコマンド

`ebira search` と `ebira list` は、端末やスクリプトからノートを読みます。サーバーは起動しないので、動いていなければエラー（終了コード 1）で終わります。

```sh
ebira search 'tag:pr-14381 head'
ebira search -json -body -notebook review 'tag:pr-14381'
ebira list -notebook review -q '-tag:done'
```

- 検索語は Web UI と同じ書き方です（[検索の書き方](search.md)）。フラグは検索語より前に書きます。マイナスで始まる検索語の前には `--` を置きます（`ebira search -- -tag:done memo`）。
- `search` は一致の良い順に `-limit`（既定 20、200 まで）件、`list` はノートブックの並び（手で決めた順など）のまま全部を出します。`-notebook` で探すと、サブのノートブックも含めます。
- ふつうは、ノートごとに ID・更新日時・ノートブック・題名・タグを 1 行に出します。`-body` を付けると本文も出します。
- `-json` を付けると、ノートの JSON の配列を出します（`id`・`notebook`・`title`・`tags`・`marks`・`updated_at` など。`-body` なら `body` も）。見つからなければ `[]` を出して終了コード 0 で終わります。
- 見える範囲は、AI が MCP で読むときと同じです。private のノートブックのノートと、drop のノートブック（ふつうは Inbox）のノートは出ません。シェルを使える AI がこのコマンドを使っても、MCP より多くは読めません。
- `-private` を付けると、あなたとして読み、private と drop のノートも出します。端末から実行したときだけ使え、スクリプトや AI のシェルからは断ります。`auth: passkey` なら、Web UI での承認を求めます。端末を装う AI までは防げないので、AI に任せる作業では付けないでください。

## Raycast から使う

macOS の [Raycast](https://www.raycast.com/) から、ノートを探したり書き留めたりできます。`ebira raycast` が、ebira の拡張を Raycast に読み込みます（Node.js 22 以上が要ります。ebira を更新したら、もう一度実行します）。デスクトップアプリのインストールのスクリプトも、Raycast があれば読み込むか聞きます（[デスクトップアプリ](desktop.md)）。

- **Search Notes**: Web UI の検索欄と同じ書き方でノートを探します。何も打たなければ、最近更新したノートを出します。選んだノートは右に出ます。Enter で Web UI で開き、⌘⇧C で Markdown として、⌘⇧L でリンクを、⌘⇧M で Markdown のリンクをコピーします。
- **Quick Note**: 題名・本文・タグを書いて、Inbox（か選んだノートブック）にノートを作ります。

拡張は、動いているサーバー（`ebira server start` か `ebira web`）の REST API を呼びます。サーバーのアドレスは `ebira raycast` が書き込み、Raycast の拡張の設定で変えられます。使えるのは `auth: none` のサーバーだけで、private のノートブックのノートも出ます（Web UI と同じく、あなたの操作として扱うため）。`auth: passkey` のサーバーでは、使えないと出ます。

## Markdown を取り込む

```sh
ebira import -notebook reading ~/Documents/notes
```

フォルダからは `.md` と `.markdown` のファイルを読みます。題名・タグ・日時は front matter から取り、ファイルが参照する画像も一緒に取り込みます。前に取り込んだファイルは、`-force` を付けなければ飛ばします。Web UI でも、Markdown のファイルをページかノートブックに落とすと取り込めます。

Quiver から移るときは、ebira のリポジトリの `scripts/quiver2ebira.py` が Quiver のライブラリを（読むだけで）Markdown に変え、`--import` を付ければ、動いているサーバーに Quiver のノートブックごとに取り込みます。ライブラリは置いた場所にあります（Finder で名前の Quiver.qvlibrary を探せます）:

```sh
scripts/quiver2ebira.py path/to/Quiver.qvlibrary /tmp/quiver-md --skip "Quiver Tutorial" --import http://localhost:13579
```

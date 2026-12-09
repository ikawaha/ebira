---
title: Commands
tags: [guide, terminal]
---
| Command | Action |
|---|---|
| `ebira [-lang en\|ja]` | Open the TUI, starting the server in the background if needed |
| `ebira web [-no-open]` | Open the web UI in the browser, starting the server in the background if needed |
| `ebira server start` / `stop` / `restart` / `status` | Run the server in the background; `restart` keeps the flags it ran with |
| `ebira serve` | Run the server in the foreground |
| `ebira import [-notebook ID] [-force] [-dry-run] path…` | Import Markdown files, and the images they refer to, as notes |
| `ebira search [-json] [-body] [-notebook ID] query…` | Search the notes (see Commands that read notes below) |
| `ebira list [-json] [-body] [-notebook ID] [-tag name] [-q query]` | List the notes of a notebook or a tag, in their order |
| `ebira files check [-delete]` | Find images and files no note uses, and broken references to them |
| `ebira sync [-remote URL]` | Sync with git: commit, merge the upstream branch and push; `-remote` connects the notes to a repository first ([Syncing](sync.md)) |
| `ebira auth passkey [-no-open]` | Register a passkey, on a one-time URL ([Passkeys](passkey.md)) |
| `ebira auth reset [-yes]` | Remove every passkey and end every session, such as when the passkeys are lost |
| `ebira mcp add` | Register ebira as an MCP server of Claude Code ([Using AI](ai.md)) |
| `ebira raycast` | Import the extension of ebira into Raycast (macOS; see Using it from Raycast below) |
| `ebira version` | Print the version: the commit it was built from, and the build, which `ebira server status` shows for the server |

Each command tells its usage with `-h`. One server runs for each notes directory, shared by the TUI, the web UI and MCP.

## Flags of the server

`ebira serve` takes these flags, and so do `ebira server start` and `ebira server restart`:

| Flag | Default | Meaning |
|---|---|---|
| `-notes` | `notes_dir` of the settings file, else `./notes` | The notes directory |
| `-addr` | `addr` of the settings file, else `localhost:13579` | Address to listen on |
| `-search` | `search` of `_ebira.yaml` in the notes directory, else `bigram` | `like`, `bigram`, `trigram`, `en` or `ja` ([How to search](search.md)) |
| `-watch` | `true` | Watch the notes and update the index |
| `-lang` | `lang` of the settings file, else the browser's | Language of the web UI: `en` or `ja` (the TUI takes `ebira -lang` or `lang` of the settings file, else `$LANG`) |
| `-provider`, `-model` | the provider whose API key is set | Model of the assistant: `anthropic`, `gemini` or `openai` |
| `-git-sync` | `git_sync` of the settings file, else off | Sync with git at the start and at this interval, such as `10m` |
| `-auth` | `auth` of the settings file, else `none` | `none`, or `passkey` to treat only the web UI signed in with a passkey as you |

The settings file gives the defaults of the flags ([Settings](settings.md)).

## Commands that read notes

`ebira search` and `ebira list` read notes from a terminal or a script. They never start the server: when it is not running, they end with an error (exit status 1).

```sh
ebira search 'tag:pr-14381 head'
ebira search -json -body -notebook review 'tag:pr-14381'
ebira list -notebook review -q '-tag:done'
```

- The query is written as in the web UI ([How to search](search.md)). The flags come before the query; put `--` before a query that starts with a minus (`ebira search -- -tag:done memo`).
- `search` prints the best matches, up to `-limit` (20 by default, 200 at most); `list` prints all the notes in the notebook's order, such as the one given by hand. With `-notebook`, search looks in its sub notebooks too.
- By default, each note gets a line: its ID, when it was updated, its notebook, its title and its tags. `-body` adds the body.
- `-json` prints a JSON array of the notes (`id`, `notebook`, `title`, `tags`, `marks`, `updated_at` and more, and `body` with `-body`). With no notes found, it prints `[]` and exits with status 0.
- They see what AI clients see through MCP: the notes of private notebooks and of drop notebooks (usually the Inbox) are left out, so an AI agent with a shell reads no more through these commands than through MCP.
- `-private` reads as you, with the private and drop notes. It works only when run from a terminal, and is refused from scripts and from the shells of AI agents; with `auth: passkey`, it asks you to approve it in the web UI. It does not stop an agent that fakes a terminal, so leave it out of work you hand to AI.

## Using it from Raycast

From [Raycast](https://www.raycast.com/) on macOS, you can search the notes and write a note down. `ebira raycast` imports the extension of ebira into Raycast (it needs Node.js 22 or later; run it again after updating ebira). The install script of the desktop app asks too, when Raycast is installed ([Desktop App](desktop.md)).

- **Search Notes**: search the notes as the search box of the web UI does. With nothing typed, it lists the notes updated last. The selected note is shown on the right. Enter opens it in the web UI; ⌘⇧C copies it as Markdown, ⌘⇧L its link and ⌘⇧M a Markdown link to it.
- **Quick Note**: write a title, a body and tags, and create a note in the Inbox (or a notebook you choose).

The extension calls the REST API of the running server (`ebira server start` or `ebira web`). `ebira raycast` sets the address of the server, which the preferences of the extension in Raycast can change. It works with a server of `auth: none` only, and finds the notes of private notebooks too (it acts as you, as the web UI does). With a server of `auth: passkey`, it tells that it cannot be used.

## Importing Markdown

```sh
ebira import -notebook reading ~/Documents/notes
```

Folders are read for `.md` and `.markdown` files. The title, the tags and the dates come from the front matter, and the images the files refer to come along. A file imported before is skipped unless you give `-force`. The web UI imports too: drop Markdown files on the page or on a notebook.

Coming from Quiver, `scripts/quiver2ebira.py` in the repository of ebira converts a Quiver library (read only) into Markdown and, with `--import`, imports it into a running server, a notebook for each of Quiver's. The library is where you keep it; Finder finds it by its name, Quiver.qvlibrary:

```sh
scripts/quiver2ebira.py path/to/Quiver.qvlibrary /tmp/quiver-md --skip "Quiver Tutorial" --import http://localhost:13579
```

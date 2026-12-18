---
title: Using AI
tags: [guide, ai]
---
## MCP

ebira is an MCP server. Register its URL with an AI client, and the AI can search and read your notes, and write in collab notebooks ([Kinds of notebooks and AI](kinds.md)). Private notebooks stay hidden.

"Connect AI (MCP)…" in the settings menu (the Help menu in the desktop app) shows the URL of the server and the command that registers it with Claude Code, with the address of the server. The copy icons copy them.

AI can connect only while the ebira server runs. If you change the address of the server (`addr` of the settings file), register it again.

## Registering with Claude Code

Each of these registers the same thing, in the user scope (`--scope user`), so that every project can use it.

- **Web UI**: "Register with Claude Code" in "Connect AI (MCP)…" of the settings menu (the Help menu in the desktop app).
- **Terminal**: `ebira mcp add`. It shows the command and runs it once you agree (`-yes` runs it without asking, `-print` only prints it).
- **By hand**: this command, with your address if you changed it.

```
claude mcp add --transport http --scope user ebira http://localhost:13579/mcp
```

Sessions of Claude Code started after that can use it. `claude mcp list`, or `/mcp` in Claude Code, shows whether it is registered. After you change the address, the button and `ebira mcp add` replace the registration of the old address.

### Without the button

The button shows only when the ebira server finds Claude Code (`claude`): the server runs `claude` of its machine to register it.

- Claude Code is not installed: install it, and open the dialog again.
- The browser is on another machine: the button would register ebira with the Claude Code of the server's machine, so it does not show. Run the command in a terminal of the machine you use.

### Registrations of a project

If you registered ebira in the local scope of a project before (`--scope local`, the default of `claude mcp add`), that project uses that one. Run `claude mcp remove ebira -s local` in the directory of the project to use the one of the user scope.

### After updating ebira

A new version of ebira may change the arguments and the answers of its MCP tools. A Claude Code session that is running keeps the descriptions of the tools it read when it connected, and may call them as they were and fail ("unknown field", or an answer that does not match its schema). After updating ebira, reconnect running sessions with `/mcp`; if that does not help, start the session again.

### Checking the connection

To have an AI check that it is connected to ebira, have it use a tool that always answers, such as `list_notebooks`. Reading a note that does not exist with `get_note` leaves an error each time, which makes real failures harder to tell apart.

## Keeping the notes away from Claude Code

The kinds of notebooks (private and the others) hold only for AI that goes through the MCP of ebira. Claude Code also has tools that read and write files, and a shell: reading the note files directly, it would see private notes too. To keep the notes away from Claude Code and have it handle them only through MCP, set up these three:

1. Deny Claude Code the notes and the files of ebira (settings of Claude Code)
2. Register ebira as an MCP server (settings of Claude Code; "Registering with Claude Code" above)
3. Set up passkeys (settings of ebira; [Passkeys](passkey.md))

### 1. Deny the files

Written in your user settings, `~/.claude/settings.json`, this holds in every project (put your notes directory, `notes_dir` of the settings file, in place of `~/notes`):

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

- Besides the notes directory, this denies the three places ebira uses:
  - `~/.cache/ebira`: the search index, which holds the titles and the bodies of the notes.
  - `~/.local/state/ebira`: the earlier versions of notes (history), and the keys of passkeys and sessions.
  - `~/.config/ebira`: the settings file. Writing it could turn `auth` back to `none`, so writing is denied. The defaults shared with the notes (`defaults` of `_ebira.yaml`) cannot have `auth`, so the notes cannot turn it back ([Settings](settings.md)).
  - If you set `XDG_CACHE_HOME`, `XDG_STATE_HOME` or `XDG_CONFIG_HOME`, use those places.
- `permissions.deny` keeps the tools that read files (Read, Grep, Glob, and common shell commands such as `cat`) and those that write them (Edit, Write and others) out of these places. Deny rules come before the allow rules of any settings. Write paths with `~/` or `//` (absolute); a single leading `/` is relative to the settings file.
- `permissions.allow` lets it use the MCP tools of ebira without asking each time (leave it out to be asked).
- `sandbox` runs shell commands in a sandbox of the OS, which keeps them out of these places. Deny rules do not hold for commands that read files without naming them (`grep -r` in the notes directory), or for scripts that open files themselves (Python and the like); the sandbox does. `allowUnsandboxedCommands: false` stops retries outside the sandbox, and `failIfUnavailable` stops running commands outside it when the sandbox cannot start.
- `disableBypassPermissionsMode` turns off the mode that skips the questions and the rules (`--dangerously-skip-permissions`).

The server of ebira is another process, outside Claude Code, so it handles the notes whatever these rules say, as it is meant to.

### 2. Register MCP

As in "Registering with Claude Code" above. Claude Code then handles the notes only through MCP, where the kinds hold: private notebooks are hidden, and only collab notebooks can be written.

### 3. Set up passkeys

The sandbox still lets commands reach the server of ebira (`http://localhost:13579`). By default (`auth: none`), ebira treats every call of its REST API as from people, so Claude Code could read and write private notes by calling the REST API from its shell.

With passkeys (`auth: passkey`), the REST API takes only calls with a session signed in with a passkey. MCP is open to AI as before. See [Passkeys](passkey.md) for how to set them up.

- The commands of ebira (`ebira sync` and others) then ask for approval in the web UI too. Do not approve a URL or a code that Claude Code shows you.
- Instead of passkeys, the network settings of the sandbox of Claude Code can deny it the server of ebira. That is all there is to set, but Claude Code may then not reach other servers on your machine either, such as one you are developing. Where that is fine, it is the simpler way. Claude Code then cannot send files to the URL ebira gives to add them to notes either, and sends them as base64 text. See the documentation of Claude Code on the network of sandboxing.

### Notes

- The sandbox runs on macOS, Linux and WSL2. On Windows, shell commands run without it, and only the deny rules hold.
- Commands you type yourself after `!` at the prompt of Claude Code run outside the sandbox.
- Do not start Claude Code in the notes directory, which would be its working directory.
- How to write the settings may change between versions of Claude Code; see its documentation on permissions and sandboxing.

## Other clients

Clients that keep MCP servers in a JSON settings file (such as `.mcp.json` of a project in Claude Code) take this form; it differs a little between clients. `ebira mcp add -print` prints it too, with the address of the server.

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

Claude Desktop (`claude_desktop_config.json`), which starts servers as commands, goes through [mcp-remote](https://www.npmjs.com/package/mcp-remote):

```json
{
  "mcpServers": {
    "ebira": { "command": "npx", "args": ["mcp-remote", "http://localhost:13579/mcp"] }
  }
}
```

## Tools

| Tool | What it does |
|---|---|
| `list_notebooks` | List the notebooks, with their kinds and note counts |
| `list_notes` | List the notes of a notebook or a tag, in pages |
| `list_tags` | List the tags, with their note counts |
| `list_marks` | List the marks, with the names you gave them |
| `search_notes` | Search the notes, in Japanese or English; the results come with snippets |
| `get_note` | Get a note, with its body and its version |
| `create_ai_note` | Write a new note in a collab notebook, or drop one in a drop notebook; with `body_format: html`, an HTML note ([HTML notes](html.md)) |
| `import_ai_note` | Import a Markdown file, with its front matter and the images it refers to, as a new note, the same way |
| `add_ai_file` / `start_ai_upload` | Add an image or another file to a note in a collab notebook, as base64 or by a URL for one upload; `replace` replaces the file of the same name |
| `delete_ai_file` | Delete a file of a note in a collab notebook |
| `update_ai_note` | Change a note in a collab notebook, or set its mark or put it in the archive; needs the version from `get_note`. A long body can be changed in part: `append` adds text at its end, and `edits` replace exact pieces of it |
| `delete_ai_note` | Move a note in a collab notebook to the trash; needs the version from `get_note` |
| `move_ai_note` | Reorder a note in a collab notebook |
| `create_ai_separator` and the like | Make, change, move and delete separators in a collab notebook ([Separators and order](separators.md)) |
| `create_ai_notebook` | Make a new collab notebook, or a sub notebook in one, for the AI to write in |
| `rename_ai_notebook` | Rename a collab notebook; its ID stays the same |
| `archive_ai_notebook` | Put a collab notebook in the archive, or take it out |
| `make_notebook_private` | Hide a notebook from AI; only you can undo it |

The version makes an AI's changes safe: when a note has changed since the AI read it, the change is refused, and nothing you wrote is overwritten. The files AI replaces or deletes are kept too, to be put back from the [history](history.md).

Once connected, ask in your own words, for example:

- "Search my ebira notes for what I wrote about SQLite indexes, and summarize it."
- "Read my notes tagged travel and make a packing list."
- "Write what we found today as a note in my *Shared with AI* notebook."
- "Drop a reminder to renew my passport in my inbox."

## The assistant

The column `a` opens answers questions, searching and reading your notes. Answers link to the notes they used. It needs an API key of Claude (Anthropic), Gemini (Google) or OpenAI.

### Giving the API key

The key is not written in the settings file. In the settings, under API keys of Assistant, choose how the server reads the key of each provider. The server reads it when the assistant is first used, as you open its column, and keeps it in memory only. It applies once saved, without a restart.

- 1Password (op): the secret reference of the key, such as `op://Private/Anthropic/credential` (Copy Secret Reference in the menu of the field in 1Password). Install the [1Password CLI](https://developer.1password.com/docs/cli/), and turn on Integrate with 1Password CLI under Developer in the settings of the 1Password app. Reading the key asks to confirm it, as with Touch ID.
- Bitwarden Secrets Manager (bws): the ID of the secret whose value is the key (the server runs `bws secret get <ID> --output json` and takes `value` of the JSON). It needs the [Secrets Manager CLI](https://bitwarden.com/help/secrets-manager-cli/) (`bws`), and the access token of a machine account that reads the secret in `BWS_ACCESS_TOKEN`. Without it in the environment of the server, `BWS_ACCESS_TOKEN` of your login shell is used, as one exported in `~/.zprofile`.
- Bitwarden (bw): the name or ID of the item whose password is the key. The [Bitwarden CLI](https://bitwarden.com/help/cli/) (`bw`) reads it only while the vault is unlocked, with `BW_SESSION` set. Run `export BW_SESSION=$(bw unlock --raw)` in a terminal, then restart the server with `ebira server restart` (a server the desktop app starts has no `BW_SESSION`).
- Bitwarden (rbw): the name of the item in [rbw](https://github.com/doy/rbw), an unofficial Bitwarden CLI. Its agent keeps the vault unlocked, so a server started from anywhere reads it. While it is locked, its pinentry asks for the master password.
- Command: a command that prints the key alone, on one line. It runs with sh (cmd.exe on Windows), without input. For example:
    - The macOS keychain: `security find-generic-password -w -s anthropic`
    - [bwbio](https://github.com/jeanregisser/bitwarden-cli-bio), which unlocks Bitwarden with Touch ID (turn on biometrics and browser integration in the Bitwarden desktop app): `bwbio get password "Anthropic API key"`
    - pass: `pass show anthropic`

The settings file (`~/.config/ebira/config.yaml`) has them as `anthropic_key_command`, `gemini_key_command` and `openai_key_command`:

```yaml
anthropic_key_command: op read op://Private/Anthropic/credential
gemini_key_command: bws secret get be8e0ad8-d545-4017-a55a-b02f014d4158 --output json
openai_key_command: rbw get "OpenAI API key"
```

- When a command fails, the column of the assistant tells why. Opening it again reads the key again.
- A command that fails is run again with the PATH of your login shell (for `op` or `bws` installed with Homebrew) and the variables of the password managers the server lacks (`BWS_ACCESS_TOKEN`, `BW_SESSION`, `OP_SERVICE_ACCOUNT_TOKEN`), as a server the desktop app or the Finder started has none of the settings of your shell.
- A command prints the key alone on one line, or JSON with `value`, as `bws` does.
- Without a provider chosen, the assistant uses the first one with a key, in the order Anthropic, Gemini, OpenAI.
- These are settings of each machine, never shared with the others (`defaults` of `_ebira.yaml` leaves them out). While the server takes requests from beyond this machine without passkeys (`auth: none`), the web UI cannot change them: change them in the settings file.

The environment variables `ANTHROPIC_API_KEY`, `GEMINI_API_KEY` (or `GOOGLE_API_KEY`) and `OPENAI_API_KEY` give the keys too, and win over the commands. For example:

```sh
op run --env-file=.env -- ebira server restart
```

When `provider` in the settings names an unknown provider, or the key of the provider chosen is missing, only the assistant is off and the rest works as usual. This column tells why.

## Pointing an AI to a note

The chain button after the title of the preview (or `Y`) copies the URL of the note, or a Markdown link to it. The part after `#note/` in the URL is the ID of the note, by which an AI can read it.

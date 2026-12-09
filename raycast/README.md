# ebira for Raycast

The notes of [ebira](https://github.com/ikawaha/ebira) in Raycast (macOS).

- **Search Notes**: search the notes as the search box of the web UI does (`"a phrase"`, `tag:name`, `-word`, `OR`, `in:archive`), or, with an empty query, list the notes updated last. The selected note is shown beside the list.
- **Quick Note**: write a note down, in the Inbox or another notebook.

| Key | Action (Search Notes) |
|---|---|
| Enter | Open the note in the web UI |
| ⌘⇧C | Copy the note as Markdown, with its title |
| ⌘⇧L | Copy the link to the note |
| ⌘⇧M | Copy a Markdown link to the note |
| ⌘N | Quick Note |
| ⌘R | Reload |

It calls the REST API of the server of ebira, at the address of its preference (`localhost:13579` by default), which must run: `ebira server start`, or `ebira web`. It works with a server of `auth: none` only, under which the REST API is the user's own, as from the web UI: the notes of private notebooks are found too.

Import it with `ebira raycast` (Node.js 22 or later), which sets the address of the server of your notes. To work on it: `npm install && npm run icon && npm run dev`.

The icon is the favicon of the web UI, after a picture by Pneuma01 (CC BY 4.0); see `internal/ui/web/static/favicon.LICENSE`.

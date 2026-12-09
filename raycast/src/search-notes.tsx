// Search Notes: the notes found as the search box of the web UI finds them,
// or the notes updated last while the query is empty, with the selected note
// beside them.
import { Action, ActionPanel, Color, Icon, List, showToast, Toast } from "@raycast/api";
import { usePromise } from "@raycast/utils";
import { useState } from "react";
import QuickNote from "./quick-note";
import {
  ago,
  call,
  hint,
  markdown,
  Note,
  Notebook,
  notebookNames,
  NoteSummary,
  noteURL,
  shown,
} from "./api";

// limit is how many notes the list shows.
const limit = 50;

type Found = { notes: NoteSummary[]; total: number; archived_total?: number };

async function find(q: string): Promise<Found> {
  const query = q.trim();
  if (!query) return call<Found>("GET", `/notes?sort=updated&limit=${limit}`);
  return call<Found>("GET", `/search?q=${encodeURIComponent(query)}&limit=${limit}`);
}

export default function SearchNotes() {
  const [q, setQ] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const found = usePromise(find, [q], {
    onError: (err) => {
      void showToast({ style: Toast.Style.Failure, title: err.message, message: hint(err) });
    },
  });
  const notebooks = usePromise(() => call<Notebook[]>("GET", "/notebooks"), [], {
    onError: () => undefined, // the list tells the error already
  });
  const note = usePromise(
    async (id: string | null) => (id ? call<Note>("GET", `/notes/${encodeURIComponent(id)}`) : undefined),
    [selected],
    { onError: () => undefined },
  );
  const names = notebookNames(notebooks.data ?? []);
  const open = note.data;
  const notes = found.data?.notes ?? [];
  const reload = () => {
    found.revalidate();
    note.revalidate();
  };

  return (
    <List
      isLoading={found.isLoading}
      isShowingDetail={notes.length > 0}
      throttle
      searchText={q}
      onSearchTextChange={setQ}
      onSelectionChange={setSelected}
      searchBarPlaceholder='Search notes: words, "a phrase", tag:name, -word'
    >
      {found.error ? (
        <List.EmptyView icon={Icon.ExclamationMark} title={found.error.message} description={hint(found.error)} />
      ) : (
        <List.EmptyView
          icon={Icon.MagnifyingGlass}
          title={q.trim() ? "No notes found" : "No notes"}
          description={
            found.data?.archived_total ? `${found.data.archived_total} in the archive: add in:archive to see them` : ""
          }
        />
      )}
      <List.Section
        title={q.trim() ? "Found" : "Updated Last"}
        subtitle={found.data ? `${found.data.total}` : undefined}
      >
        {notes.map((n) => (
          <List.Item
            key={n.id}
            id={n.id}
            icon={n.pinned ? { source: Icon.Tack, tintColor: Color.Orange } : Icon.Document}
            title={n.title || "Untitled"}
            accessories={[{ text: ago(n.updated_at), tooltip: new Date(n.updated_at).toLocaleString() }]}
            detail={
              <List.Item.Detail
                isLoading={selected === n.id && note.isLoading}
                markdown={selected === n.id && open?.id === n.id ? shown(open) : (n.snippet ?? "")}
                metadata={
                  <List.Item.Detail.Metadata>
                    <List.Item.Detail.Metadata.Label title="Notebook" text={names.get(n.notebook) ?? n.notebook} />
                    {n.tags.length > 0 && (
                      <List.Item.Detail.Metadata.TagList title="Tags">
                        {n.tags.map((t) => (
                          <List.Item.Detail.Metadata.TagList.Item key={t} text={t} />
                        ))}
                      </List.Item.Detail.Metadata.TagList>
                    )}
                    <List.Item.Detail.Metadata.Label
                      title="Updated"
                      text={new Date(n.updated_at).toLocaleString()}
                    />
                    <List.Item.Detail.Metadata.Label
                      title="Created"
                      text={new Date(n.created_at).toLocaleString()}
                    />
                  </List.Item.Detail.Metadata>
                }
              />
            }
            actions={
              <ActionPanel>
                <Action.OpenInBrowser title="Open in ebira" url={noteURL(n.id)} />
                {open?.id === n.id && (
                  <Action.CopyToClipboard
                    title="Copy as Markdown"
                    content={markdown(open)}
                    shortcut={{ modifiers: ["cmd", "shift"], key: "c" }}
                  />
                )}
                <Action.CopyToClipboard
                  title="Copy Link"
                  content={noteURL(n.id)}
                  shortcut={{ modifiers: ["cmd", "shift"], key: "l" }}
                />
                <Action.CopyToClipboard
                  title="Copy Markdown Link"
                  content={`[${n.title}](${noteURL(n.id)})`}
                  shortcut={{ modifiers: ["cmd", "shift"], key: "m" }}
                />
                <Action.Push
                  title="Quick Note"
                  icon={Icon.NewDocument}
                  target={<QuickNote />}
                  shortcut={{ modifiers: ["cmd"], key: "n" }}
                />
                <Action title="Reload" icon={Icon.ArrowClockwise} onAction={reload} shortcut={{ modifiers: ["cmd"], key: "r" }} />
              </ActionPanel>
            }
          />
        ))}
      </List.Section>
    </List>
  );
}

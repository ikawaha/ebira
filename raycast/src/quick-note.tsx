// Quick Note: write a note down, in the Inbox unless another notebook is
// chosen, as the web UI creates one.
import { Action, ActionPanel, Form, Icon, open, popToRoot, showToast, Toast } from "@raycast/api";
import { usePromise } from "@raycast/utils";
import { useState } from "react";
import { call, hint, Note, Notebook, notebookNames, noteURL } from "./api";

type Values = { title: string; body: string; tags: string; notebook: string };

// tagsOf splits the tags written with commas.
const tagsOf = (s: string) =>
  [...new Set(s.split(/[,\u3001]/).map((t) => t.trim().replace(/^#/, "")))].filter((t) => t !== "");

export default function QuickNote() {
  const [titleError, setTitleError] = useState<string>();
  const notebooks = usePromise(() => call<Notebook[]>("GET", "/notebooks"), [], {
    onError: (err) => {
      void showToast({ style: Toast.Style.Failure, title: err.message, message: hint(err) });
    },
  });
  const names = notebookNames(notebooks.data ?? []);
  // The notebooks a note can be written in: not the trash nor the archive.
  const targets = (notebooks.data ?? []).filter((n) => n.id !== "trash" && !n.archived);

  async function submit(v: Values) {
    if (!v.title.trim()) {
      setTitleError("A note needs a title");
      return false;
    }
    const toast = await showToast({ style: Toast.Style.Animated, title: "Saving the note" });
    try {
      const n = await call<Note>("POST", "/notes", {
        title: v.title.trim(),
        body: v.body,
        tags: tagsOf(v.tags),
        notebook: v.notebook || "inbox",
      });
      toast.style = Toast.Style.Success;
      toast.title = `Saved in ${names.get(n.notebook) ?? n.notebook}`;
      toast.message = n.title;
      toast.primaryAction = { title: "Open in ebira", onAction: () => open(noteURL(n.id)) };
      await popToRoot({ clearSearchBar: true });
    } catch (err) {
      toast.style = Toast.Style.Failure;
      toast.title = err instanceof Error ? err.message : String(err);
      toast.message = hint(err);
      return false;
    }
  }

  return (
    <Form
      isLoading={notebooks.isLoading}
      enableDrafts
      actions={
        <ActionPanel>
          <Action.SubmitForm title="Save Note" icon={Icon.SaveDocument} onSubmit={submit} />
        </ActionPanel>
      }
    >
      <Form.TextField
        id="title"
        title="Title"
        placeholder="Title of the note"
        error={titleError}
        onChange={() => setTitleError(undefined)}
        autoFocus
      />
      <Form.TextArea id="body" title="Body" placeholder="Markdown" enableMarkdown />
      <Form.TextField id="tags" title="Tags" placeholder="Tags, separated by commas" />
      <Form.Dropdown id="notebook" title="Notebook" defaultValue="inbox" storeValue>
        {targets.length === 0 && <Form.Dropdown.Item value="inbox" title="Inbox" />}
        {targets.map((n) => (
          <Form.Dropdown.Item key={n.id} value={n.id} title={names.get(n.id) ?? n.name} />
        ))}
      </Form.Dropdown>
    </Form>
  );
}

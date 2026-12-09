// The REST API of the server of ebira, at the address of the preferences.
// The server must use auth: none, under which a call of the REST API is the
// user's own, as from the web UI; a server that signs in with passkeys
// answers 401, and the extension tells so.
import { getPreferenceValues } from "@raycast/api";

// base is the URL of the server, without a slash at its end.
export function base(): string {
  const a = (getPreferenceValues<{ address?: string }>().address ?? "").trim() || "localhost:13579";
  return (/^https?:\/\//.test(a) ? a : `http://${a}`).replace(/\/+$/, "");
}

// noteURL is the link to a note in the web UI.
export const noteURL = (id: string) => `${base()}/#note/${id}`;

// ServerError is a request the server did not answer (down is true) or
// refused.
export class ServerError extends Error {
  constructor(
    message: string,
    readonly down = false,
  ) {
    super(message);
  }
}

// call sends a request to the REST API and reads its answer as JSON.
export async function call<T>(method: "GET" | "POST", path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch(base() + path, {
      method,
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(15000),
    });
  } catch {
    throw new ServerError(`The server of ebira does not answer at ${base()}`, true);
  }
  const text = await res.text();
  if (res.status === 401) {
    throw new ServerError("The server signs in with passkeys (auth: passkey), which the extension does not support");
  }
  if (!res.ok) throw new ServerError(messageOf(text) || `${res.status} ${res.statusText}`);
  return (text ? JSON.parse(text) : {}) as T;
}

// messageOf is the message of a Goa error, or the text.
function messageOf(text: string): string {
  try {
    const v = JSON.parse(text);
    if (typeof v?.message === "string") return v.message;
  } catch {
    // not JSON
  }
  return text.trim();
}

// hint tells what to do about an error, for a toast or an empty view.
export function hint(err: unknown): string {
  if (err instanceof ServerError && err.down) {
    return "Start it with: ebira server start (or ebira web). Its address is a preference of the extension.";
  }
  return "";
}

export type NoteSummary = {
  id: string;
  notebook: string;
  title: string;
  tags: string[];
  created_at: string;
  updated_at: string;
  snippet?: string;
  pinned?: boolean;
  archived?: boolean;
};

export type Note = NoteSummary & { body: string };

export type Notebook = {
  id: string;
  name: string;
  parent?: string;
  kind: string;
  reserved: boolean;
  archived?: boolean;
};

// notebookNames maps the ID of each notebook to its name, as the web UI
// shows it: "Parent / Sub" for a sub notebook.
export function notebookNames(notebooks: Notebook[]): Map<string, string> {
  const names = new Map(notebooks.map((n) => [n.id, n.name]));
  const out = new Map<string, string>();
  for (const n of notebooks) {
    out.set(n.id, n.parent ? `${names.get(n.parent) ?? n.parent} / ${n.name}` : n.name);
  }
  out.set("trash", out.get("trash") ?? "Trash");
  return out;
}

// markdown is the note as the web UI copies it: its title as a heading,
// then its body.
export const markdown = (n: Note) => `# ${n.title}\n\n${n.body}`;

// shown is the Markdown to show a note in Raycast: the files of the note
// (<id>.assets/<name>) and the links to other notes (/#note/<id>) point to
// the server, as Raycast reads them from there.
export function shown(n: Note): string {
  const assets = `${n.id}.assets/`;
  const body = n.body
    .replace(/(\]\(\s*<?)(?:\.\/)?([a-z0-9_-]+)\.assets\//g, (m, open: string, id: string) =>
      id === n.id ? `${open}${base()}/notes/${id}/files/` : m,
    )
    .split(`src="${assets}`)
    .join(`src="${base()}/notes/${n.id}/files/`)
    .replace(/\]\(\s*\/#note\//g, `](${base()}/#note/`);
  return `# ${n.title}\n\n${body}`;
}

// ago is how long ago at was, shortly.
export function ago(at: string): string {
  const minutes = Math.floor((Date.now() - new Date(at).getTime()) / 60000);
  if (minutes < 1) return "just now";
  if (minutes < 60) return `${minutes} min`;
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)} h`;
  if (minutes < 7 * 24 * 60) return `${Math.floor(minutes / (24 * 60))} d`;
  return new Date(at).toLocaleDateString();
}

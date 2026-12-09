// Command ebira is the ebira note app: a terminal UI and a web UI, and the
// server behind them, which also serves the REST API and MCP.
//
//	ebira [flags]                 open the TUI, starting the server in the background if needed
//	ebira web [flags]             open the web UI in the browser, starting the server in the background if needed
//	ebira serve [flags]           run the server in the foreground
//	ebira server start [flags]    start the server in the background
//	ebira server stop [flags]     stop the server
//	ebira server restart [flags]  restart the server in the background
//	ebira server status [flags]   show the server's state
//	ebira files check [flags]     list the unused files of notes and the broken references to files
//	ebira import [flags] path...  import Markdown files as notes
//	ebira auth passkey [flags]    register a passkey for the web UI
//	ebira auth reset [flags]      remove the passkeys and end every session
//	ebira version                 show the version of this ebira
//
// One server runs per notes directory; the server started in the background
// keeps running after the TUI exits or the browser closes.
//
// The settings file (see internal/config) gives the defaults of the flags,
// such as the notes directory.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/ikawaha/ebira/internal/config"
	"github.com/ikawaha/ebira/internal/store"
)

// settings is the settings file, read by run before the flags, with the
// defaults shared with the notes once the notes directory is known
// (applyDefaults).
var settings config.Config

// machineSettings is the settings file alone, without the defaults.
var machineSettings config.Config

// settingsError is the error of the settings file in the safe mode
// (config.SafeEnv), which the commands start without, taking only its
// notes_dir (config.Salvage); nil when the file reads.
var settingsError error

// notesSettingsError is the error of the settings shared with the notes,
// _ebira.yaml of the notes directory, in the safe mode, which the commands
// start without, taking only its search mode (store.SalvageSearch); nil when
// the file reads.
var notesSettingsError error

// safeHint adds to err, of a settings file that cannot be read, how to start
// without it: the safe mode.
func safeHint(err error) error {
	return fmt.Errorf("%w\n(fix the file, or set %s=1 to start without it until it is fixed)", err, config.SafeEnv)
}

// safeModeErrors is the text of the errors of the settings files that the
// safe mode leaves out, one a line, or "" for none.
func safeModeErrors() string {
	var lines []string
	for _, err := range []error{settingsError, notesSettingsError} {
		if err != nil {
			lines = append(lines, err.Error())
		}
	}
	return strings.Join(lines, "\n")
}

// notesSettingsCheck returns the error of _ebira.yaml of the notes directory
// dir, as the server reads it: its defaults (config.LoadDefaults) or the
// rest of it (store.LoadConfig); nil when it reads or is missing.
func notesSettingsCheck(dir string) error {
	if _, _, err := config.LoadDefaults(dir); err != nil {
		return err
	}
	_, err := store.LoadConfig(dir)
	return err
}

// defaultNotesDir returns the default of -notes: notes_dir of the settings
// file, else notes in the current directory.
func defaultNotesDir() string { return cmp.Or(settings.NotesDir, "notes") }

// fallbackAddr is the address to listen on without addr in the settings file.
// It is a port few other programs use; setup writes it to the settings file,
// so that a change of it leaves the URLs of MCP clients working.
const fallbackAddr = "localhost:13579"

// defaultAddr returns the default of -addr: addr of the settings file, else
// fallbackAddr.
func defaultAddr() string { return cmp.Or(settings.Addr, fallbackAddr) }

const usage = `usage:
  ebira [flags]                 open the TUI, starting the server in the background if needed
  ebira web [flags]             open the web UI in the browser, starting the server in the background if needed
  ebira serve [flags]           run the server in the foreground
  ebira server start [flags]    start the server in the background (flags of serve)
  ebira server stop [flags]     stop the server
  ebira server restart [flags]  restart the server in the background (flags of serve;
                                without them, the flags of the running server)
  ebira server status [flags]   show the server's state
  ebira files check [flags]     list the unused files of notes, images and attachments, and the
                                broken references to files (-delete deletes the unused ones)
  ebira import [flags] path...  import Markdown files, and the images they refer to, as notes
  ebira search [flags] query... search the notes, as AI clients see them through MCP (-private,
                                from a terminal, reads as a person); -json prints JSON for scripts.
                                The flags come before the query; put -- before a query that starts
                                with a minus
  ebira list [flags]            list the notes of a notebook or a tag in their order (-q narrows
                                it); the flags of search. Neither starts the server
  ebira sync [flags]            sync the notes with their git repository: commit, merge the
                                upstream branch and push
  ebira auth passkey [flags]    register a passkey for the web UI, through a one-time URL
  ebira auth reset [flags]      remove the passkeys and end every session, such as when they are lost
  ebira mcp add [flags]         register ebira as an MCP server of Claude Code (-print shows the
                                command and the settings of other clients)
  ebira raycast [flags]         import the extension of ebira into Raycast (macOS): Search Notes
                                and Quick Note, for a server of auth: none; it needs Node.js 22
  ebira version                 show the version of this ebira: the commit it was built from and
                                the build, which ebira server status shows for the server

Run a command with -h for its flags.

The settings file, ~/.config/ebira/config.yaml ($XDG_CONFIG_HOME/ebira, or the
file of $EBIRA_CONFIG), gives the defaults of the flags: notes_dir, addr,
watch, provider, model, lang, theme, git_sync and auth, tui_preview, how the
TUI shows notes (rendered or source; v switches it), and tui_search, what the
search box of the TUI does (search or filter; tab in the box switches it).
The same keys under defaults: in _ebira.yaml of the notes directory are the defaults of every
machine that syncs the notes, which the settings file wins over; notes_dir,
auth and an addr other than the loopback are each machine's own. Without -notes, notes_dir and notes/
in the current directory, the commands that open the notes in a terminal ask
where to keep them, how to search them and the language of the web UI and
the TUI, and set them up. The index is kept in ~/.cache/ebira and the server's state and
log in ~/.local/state/ebira ($XDG_CACHE_HOME, $XDG_STATE_HOME).
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "ebira:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "help" {
		fmt.Print(usage)
		return nil
	}
	// The version is told even when the settings file has an error.
	if len(args) > 0 && (args[0] == "version" || args[0] == "-version" || args[0] == "--version") {
		return runVersion(os.Stdout)
	}
	var err error
	if settings, err = config.Load(); err != nil {
		if !config.Safe() {
			return safeHint(err)
		}
		settingsError = err
		settings = config.Salvage()
		fmt.Fprintf(os.Stderr, "safe mode: the settings file is not used: %v\n", err)
	}
	machineSettings = settings
	if len(args) > 0 {
		switch args[0] {
		case "web":
			return runWeb(args[1:])
		case "serve":
			return serve(args[1:])
		case "server":
			return runServer(args[1:])
		case "files":
			return runFiles(args[1:])
		case "import":
			return runImport(args[1:])
		case "sync":
			return runSync(args[1:])
		case "auth":
			return runAuth(args[1:])
		case "mcp":
			return runMCP(args[1:])
		case "search":
			return runSearch(args[1:])
		case "list":
			return runList(args[1:])
		case "raycast":
			return runRaycast(args[1:])
		}
	}
	return runTUI(args)
}

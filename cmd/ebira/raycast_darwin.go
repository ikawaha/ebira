package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ikawaha/ebira/internal/daemon"
	"github.com/ikawaha/ebira/internal/ui/web"
	"github.com/ikawaha/ebira/raycast"
)

// raycastApps are where Raycast may be installed; tests change them.
var raycastApps = func() []string {
	home, _ := os.UserHomeDir()
	return []string{"/Applications/Raycast.app", filepath.Join(home, "Applications", "Raycast.app")}
}

func raycastInstalled() bool {
	for _, p := range raycastApps() {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// importRaycast imports the extension into Raycast, for the server at addr;
// tests change it.
var importRaycast = importRaycastExtension

// runRaycast runs ebira raycast: it imports the extension of ebira into
// Raycast, or imports it again after an update of ebira.
func runRaycast(args []string) error {
	return raycastCmd(context.Background(), args, os.Stdout)
}

func raycastCmd(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("raycast", flag.ContinueOnError)
	var (
		notesDir = fs.String("notes", defaultNotesDir(), "notes directory whose server the extension reads")
		addr     = fs.String("addr", defaultAddr(), "address of the server, when it is not running")
	)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), `usage: ebira raycast [flags]

Import the extension of ebira into Raycast (macOS), or import it again after
an update of ebira. It has two commands: Search Notes, which searches the
notes, shows them and opens them in the web UI, and Quick Note, which writes
a note down. It calls the REST API of the server of the notes directory, at
the address of the running server, else of -addr; the address is a
preference of the extension, which Raycast lets you change. It works with a
server of auth: none only. It needs Node.js 22 or later.`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if !raycastInstalled() {
		return errors.New("Raycast is not installed (/Applications/Raycast.app)")
	}
	dir, err := absDir(*notesDir)
	if err != nil {
		return err
	}
	// The address and the authentication may be defaults shared with the
	// notes.
	if isDir(dir) {
		if err := applyDefaults(fs, dir); err != nil {
			return err
		}
	}
	a := *addr
	if sd, ok, err := serverDir(dir); err == nil && ok {
		if st, err := daemon.ReadState(sd); err == nil {
			a = st.Addr
		}
	}
	if settings.Auth == "passkey" {
		fmt.Fprintln(out, "The server signs in with passkeys (auth: passkey): the extension works with auth: none only, and tells so.")
	}
	return importRaycast(ctx, raycastAddr(a), out)
}

// raycastAddr is the address the extension calls for the server listening
// on addr: localhost for all the addresses.
func raycastAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}

// raycastTimeout is how long the import may take: npm ci, which downloads
// the packages, and the build of ray develop.
const raycastTimeout = 5 * time.Minute

// importRaycastExtension imports the extension into Raycast as ray develop
// does, stopped once Raycast has it: Raycast keeps the extension built (in
// ~/.config/raycast/extensions/ebira), and the sources are removed.
func importRaycastExtension(ctx context.Context, addr string, out io.Writer) error {
	bin, err := node22(os.Getenv("PATH"), nodeCandidates())
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ebira-raycast-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := extract(raycast.Files, dir); err != nil {
		return fmt.Errorf("write the extension: %w", err)
	}
	if err := raycastIcon(ctx, dir); err != nil {
		return err
	}
	if err := setRaycastAddr(filepath.Join(dir, "package.json"), addr); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, raycastTimeout)
	defer cancel()
	env := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	fmt.Fprintf(out, "importing the extension of ebira into Raycast, with the node of %s...\n", bin)
	npm := exec.CommandContext(ctx, filepath.Join(bin, "npm"), "ci", "--no-audit", "--no-fund")
	npm.Dir, npm.Env = dir, env
	if b, err := npm.CombinedOutput(); err != nil {
		return fmt.Errorf("npm ci: %w\n%s", err, lastLines(string(b), 5))
	}
	if err := rayDevelop(ctx, dir, env); err != nil {
		return err
	}
	fmt.Fprintf(out, "imported the extension of ebira into Raycast, for the server at %s: open Search Notes or Quick Note (ebira) there\n", addr)
	return nil
}

// raycastIcon draws the icon of the extension (assets/icon.png) from the
// favicon of the web UI, which it comes with the license of.
func raycastIcon(ctx context.Context, dir string) error {
	svg, license, err := web.Favicon()
	if err != nil {
		return err
	}
	assets := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		return err
	}
	src := filepath.Join(dir, "icon.svg")
	if err := os.WriteFile(src, svg, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(assets, "favicon.LICENSE"), license, 0o644); err != nil {
		return err
	}
	b, err := exec.CommandContext(ctx, "sips", "-s", "format", "png", "-Z", "512", src, "--out", filepath.Join(assets, "icon.png")).CombinedOutput()
	if err != nil {
		return fmt.Errorf("draw the icon of the extension with sips: %w\n%s", err, lastLines(string(b), 5))
	}
	return nil
}

// setRaycastAddr makes addr the address the extension calls unless its
// preference is changed in Raycast.
func setRaycastAddr(manifest, addr string) error {
	b, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("read the manifest of the extension: %w", err)
	}
	prefs, _ := m["preferences"].([]any)
	set := false
	for _, p := range prefs {
		if p, ok := p.(map[string]any); ok && p["name"] == "address" {
			p["default"] = addr
			set = true
		}
	}
	if !set {
		return errors.New("the manifest of the extension has no preference address")
	}
	b, err = json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifest, append(b, '\n'), 0o644)
}

// rayBuilt is what ray develop writes once Raycast has the extension.
const rayBuilt = "built extension successfully"

// rayDevelop runs ray develop in dir until it has built the extension and
// Raycast has taken it, then stops it with the processes it started.
func rayDevelop(ctx context.Context, dir string, env []string) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.Command(filepath.Join(dir, "node_modules", ".bin", "ray"), "develop", "--non-interactive")
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, w, w
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return fmt.Errorf("ray develop: %w", err)
	}
	built := make(chan bool, 1)
	var mu sync.Mutex
	var lines []string
	go func() {
		s := bufio.NewScanner(r)
		ok := false
		for s.Scan() {
			mu.Lock()
			lines = append(lines, s.Text())
			mu.Unlock()
			if !ok && strings.Contains(s.Text(), rayBuilt) {
				ok = true
				built <- true
			}
		}
		if !ok {
			built <- false // it ended without building the extension
		}
	}()
	var ok bool
	select {
	case ok = <-built:
	case <-ctx.Done():
	}
	if ok {
		time.Sleep(2 * time.Second) // let Raycast take it
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}
	if ok {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	if ctx.Err() != nil {
		return fmt.Errorf("ray develop did not build the extension in %s:\n%s", raycastTimeout, lastLines(strings.Join(lines, "\n"), 5))
	}
	return fmt.Errorf("ray develop did not build the extension:\n%s", lastLines(strings.Join(lines, "\n"), 5))
}

// extract writes the files of fsys under dir.
func extract(fsys fs.FS, dir string) error {
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

// nodeCandidates are the nodes to try when the one in PATH is too old or
// missing: those of nodebrew, nvm and Homebrew.
func nodeCandidates() []string {
	home, _ := os.UserHomeDir()
	var nodes []string
	for _, pattern := range []string{
		filepath.Join(home, ".nodebrew", "node", "v*", "bin", "node"),
		filepath.Join(home, ".nvm", "versions", "node", "v*", "bin", "node"),
		"/opt/homebrew/opt/node*/bin/node",
		"/usr/local/opt/node*/bin/node",
		"/opt/homebrew/bin/node",
		"/usr/local/bin/node",
	} {
		m, _ := filepath.Glob(pattern)
		nodes = append(nodes, m...)
	}
	return nodes
}

// node22 is the directory of a node of version 22 or later, with its npm:
// the one in path when it is new enough, or else the newest of the
// candidates.
func node22(path string, candidates []string) (string, error) {
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			continue
		}
		n := filepath.Join(d, "node")
		if fi, err := os.Stat(n); err != nil || fi.IsDir() {
			continue
		}
		if nodeMajor(n) >= 22 {
			return d, nil
		}
		break // the node the shell runs is too old: look at the others
	}
	best, major := "", 0
	for _, n := range candidates {
		if v := nodeMajor(n); v >= 22 && v > major {
			best, major = filepath.Dir(n), v
		}
	}
	if best == "" {
		return "", errors.New("the extension of Raycast needs Node.js 22 or later, which is not found (in PATH, nodebrew, nvm or Homebrew); install it, and run: ebira raycast")
	}
	return best, nil
}

// nodeMajor is the major version of the node n, or 0 when it does not tell.
func nodeMajor(n string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, n, "--version").Output()
	if err != nil {
		return 0
	}
	v := strings.TrimPrefix(strings.TrimSpace(string(b)), "v")
	major, err := strconv.Atoi(strings.SplitN(v, ".", 2)[0])
	if err != nil {
		return 0
	}
	return major
}

// lastLines is the last n lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

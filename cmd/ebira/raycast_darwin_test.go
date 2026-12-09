package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikawaha/ebira/raycast"
)

func TestRaycastAddr(t *testing.T) {
	for in, want := range map[string]string{
		"localhost:13579": "localhost:13579",
		"0.0.0.0:13579":   "localhost:13579",
		":13579":          "localhost:13579",
		"[::]:13579":      "localhost:13579",
		"127.0.0.1:8080":  "127.0.0.1:8080",
		"example:1":       "example:1",
	} {
		if got := raycastAddr(in); got != want {
			t.Errorf("raycastAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetRaycastAddr(t *testing.T) {
	dir := t.TempDir()
	if err := extract(raycast.Files, dir); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "package.json")
	if err := setRaycastAddr(manifest, "localhost:14000"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Name        string `json:"name"`
		Preferences []struct {
			Name    string `json:"name"`
			Default string `json:"default"`
		} `json:"preferences"`
		Commands []struct {
			Name string `json:"name"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "ebira" || len(m.Preferences) != 1 || m.Preferences[0].Default != "localhost:14000" {
		t.Errorf("manifest = %+v", m)
	}
	for _, c := range m.Commands {
		if _, err := os.Stat(filepath.Join(dir, "src", c.Name+".tsx")); err != nil {
			t.Errorf("command %s has no source: %v", c.Name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules")); err == nil {
		t.Error("node_modules is embedded")
	}
}

func TestRaycastCmd(t *testing.T) {
	apps := t.TempDir()
	raycastApps = func() []string { return []string{filepath.Join(apps, "Raycast.app")} }
	var got string
	importRaycast = func(_ context.Context, addr string, _ io.Writer) error {
		got = addr
		return nil
	}
	t.Cleanup(func() {
		raycastApps = func() []string { return nil }
		importRaycast = importRaycastExtension
	})
	notes := t.TempDir()
	var out bytes.Buffer
	err := raycastCmd(context.Background(), []string{"-notes", notes, "-addr", "0.0.0.0:14001"}, &out)
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("without Raycast: %v", err)
	}
	if err := os.Mkdir(filepath.Join(apps, "Raycast.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := raycastCmd(context.Background(), []string{"-notes", notes, "-addr", "0.0.0.0:14001"}, &out); err != nil {
		t.Fatal(err)
	}
	if got != "localhost:14001" {
		t.Errorf("imported for %q", got)
	}
}

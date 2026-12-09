// Package raycast holds the extension of ebira for Raycast (macOS), in
// TypeScript: it searches the notes and writes a note down through the REST
// API of the server. ebira raycast imports it into Raycast from these files,
// so that it comes with the binary that go install builds.
package raycast

import "embed"

// Files are the sources of the extension, without node_modules, which npm ci
// installs, and without its icon, which ebira raycast draws from the favicon
// of the web UI.
//
//go:embed package.json package-lock.json tsconfig.json README.md src
var Files embed.FS

//go:build !darwin

package main

import "errors"

// runRaycast imports the extension of ebira into Raycast: on macOS only.
func runRaycast([]string) error {
	return errors.New("the extension of ebira for Raycast is for macOS only")
}

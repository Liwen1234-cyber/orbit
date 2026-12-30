//go:build !windows

package main

import (
	"context"
	"errors"
)

// guiNativeAvailable reports whether this build has a native window front-end.
const guiNativeAvailable = false

// runNativeGUI is unavailable off-Windows. macOS uses a separate SwiftUI app
// that drives the shared CLI engine rather than this Windows-specific Go GUI.
func runNativeGUI(_ context.Context, _ options) error {
	return errors.New("the Go native GUI is Windows-only; use the SwiftUI macOS app (docs/MACOS-STATUS.md)")
}

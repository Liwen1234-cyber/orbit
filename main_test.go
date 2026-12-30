package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the suite out of the real user profile.
//
// The account is mirrored to %APPDATA%\xehn so an upgrade into a new folder can
// find the device identity again. Without this isolation a test that runs with
// no account on purpose would inherit the developer's own account from that
// mirror, skip the failure it was written to assert, and start a real connect -
// which is exactly what happened before this was added.
//
// HOME is redirected as well: os.UserConfigDir reads %APPDATA% only on Windows,
// and on macOS it reads $HOME/Library/Application Support. Isolating just the
// Windows variables left the macOS run writing into the real profile.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "orbit-test-profile-")
	if err != nil {
		panic("cannot create an isolated profile dir: " + err.Error())
	}
	os.Setenv("APPDATA", dir)
	os.Setenv("LOCALAPPDATA", dir)
	os.Setenv("HOME", dir)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

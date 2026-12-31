package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// A WARP_CLIENT_HOME inside the signed bundle must be ignored: writing a cache
// or state file there breaks the seal, and the next launch is refused. This is
// how the packaged app ended up with a subscription cache in Contents/Helpers
// and a dmg build that failed with "a sealed resource is missing or invalid".
func TestAppDirRefusesBundlePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// TestMain sets XDG_CONFIG_HOME to a shared temp profile; on Linux
	// os.UserConfigDir prefers XDG_CONFIG_HOME over HOME.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	bundleHome := filepath.Join(home, "Applications", "Orbit.app", "Contents", "Helpers")
	t.Setenv("WARP_CLIENT_HOME", bundleHome)

	dir, err := appDir()
	if err != nil {
		t.Fatalf("appDir: %v", err)
	}
	if insideAppBundle(dir) {
		t.Fatalf("appDir returned a path inside the bundle: %s", dir)
	}
	if !strings.HasPrefix(dir, home) {
		t.Fatalf("appDir returned %s, want a path under %s", dir, home)
	}
}

func TestInsideAppBundle(t *testing.T) {
	inside := []string{
		"/Applications/Orbit.app/Contents/Helpers",
		"/private/var/folders/x/AppTranslocation/ABC/d/Orbit.app/Contents/Helpers",
	}
	for _, p := range inside {
		if !insideAppBundle(p) {
			t.Errorf("insideAppBundle(%q) = false, want true", p)
		}
	}
	outside := []string{
		"/Users/someone/Library/Application Support/Orbit",
		"/Applications/not-an-app/Contents",
		"/tmp/orbit",
	}
	for _, p := range outside {
		if insideAppBundle(p) {
			t.Errorf("insideAppBundle(%q) = true, want false", p)
		}
	}
}

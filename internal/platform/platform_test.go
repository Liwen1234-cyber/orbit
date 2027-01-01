package platform

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestCurrentInfo(t *testing.T) {
	info := CurrentInfo()
	if info.OS != runtime.GOOS {
		t.Fatalf("OS = %q, want %q", info.OS, runtime.GOOS)
	}
	if info.Arch != runtime.GOARCH {
		t.Fatalf("Arch = %q, want %q", info.Arch, runtime.GOARCH)
	}
	if info.AppDir == "" {
		t.Fatalf("AppDir should not be empty")
	}
	if want := filepath.Join(info.AppDir, "core"); info.CoreDir != want {
		t.Fatalf("CoreDir = %q, want %q", info.CoreDir, want)
	}
}

func TestDefaultAppDirOverride(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ORBIT_APP_DIR", tmp)
	got, err := DefaultAppDir()
	if err != nil {
		t.Fatalf("DefaultAppDir: %v", err)
	}
	if got != tmp {
		t.Fatalf("DefaultAppDir = %q, want %q", got, tmp)
	}
}

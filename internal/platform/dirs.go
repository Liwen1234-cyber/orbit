package platform

import (
	"os"
	"path/filepath"
	"runtime"
)

const (
	// AppFolderName is the canonical data directory name across all desktop OSes.
	AppFolderName = "Orbit"
	// LegacyAppFolderName is the pre-rename directory name kept for one-time migration.
	LegacyAppFolderName = "XEHN"
)

// DefaultAppDir returns the canonical per-user data directory for Orbit:
//   - Windows: %APPDATA%\Orbit (or os.UserConfigDir() + \Orbit)
//   - macOS:   ~/Library/Application Support/Orbit
//   - Linux:   $XDG_CONFIG_HOME/orbit or ~/.config/orbit
func DefaultAppDir() (string, error) {
	if env := os.Getenv("ORBIT_APP_DIR"); env != "" {
		return env, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	folder := AppFolderName
	if runtime.GOOS == "linux" {
		folder = "orbit"
	}
	return filepath.Join(base, folder), nil
}

// DefaultCoreDir returns where the bundled/downloaded mihomo core and geo data
// live inside the application data directory.
func DefaultCoreDir(appDir string) string {
	return filepath.Join(appDir, "core")
}

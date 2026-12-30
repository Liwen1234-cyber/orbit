//go:build !windows

package core

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func hideConsole(*exec.Cmd) {}

func spawnWatchdog(corePID int) {}

// WaitClientOrCore is only implemented on Windows: nowhere else is a
// watchdog ever spawned (spawnWatchdog is a no-op), so the answer never
// matters.
func WaitClientOrCore(clientPID, corePID int) (bool, error) {
	return false, errors.New("core: watchdog is not supported on this platform")
}

// KillByPID is used by the CLI's separate `disconnect` invocation. Unlike the
// Windows GUI, a macOS/Linux CLI session deliberately leaves mihomo running
// after `connect` exits, so the next invocation must stop the recorded child.
// Verify the executable image before signalling: a stale state file must never
// turn a recycled PID into a kill of an unrelated process.
func KillByPID(pid int, expectExe string) error {
	if pid <= 0 {
		return errors.New("core: kill: no pid")
	}
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return nil
	} else if err != nil {
		return fmt.Errorf("core: inspect pid %d: %w", pid, err)
	}
	if expectExe == "" {
		return errors.New("core: kill: refusing to signal a process without an expected executable path")
	}
	want, err := canonicalImagePath(expectExe)
	if err != nil {
		return fmt.Errorf("core: resolve expected executable: %w", err)
	}
	actual, err := processImagePath(pid, want)
	if err != nil {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("core: inspect executable for pid %d: %w", pid, err)
	}
	if got, _ := canonicalImagePath(actual); got != want {
		return fmt.Errorf("core: pid %d is %s, not the core %s - refusing to kill", pid, actual, expectExe)
	}

	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("core: terminate pid %d: %w", pid, err)
	}
	if waitForExit(pid, 5*time.Second) {
		return nil
	}

	// Re-check the image immediately before escalation so PID reuse cannot
	// turn the timeout into a SIGKILL against a different program.
	actual, err = processImagePath(pid, want)
	if err != nil {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("core: re-check executable for pid %d: %w", pid, err)
	}
	if got, _ := canonicalImagePath(actual); got != want {
		return fmt.Errorf("core: pid %d changed to %s while stopping; refusing to force-kill", pid, actual)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("core: force-kill pid %d: %w", pid, err)
	}
	if !waitForExit(pid, 5*time.Second) {
		return fmt.Errorf("core: pid %d did not exit after SIGKILL", pid)
	}
	return nil
}

func waitForExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func canonicalImagePath(path string) (string, error) {
	path = strings.TrimSuffix(path, " (deleted)")
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs), nil
}

func processImagePath(pid int, expected string) (string, error) {
	switch runtime.GOOS {
	case "linux":
		path, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
		if err != nil {
			return "", err
		}
		return path, nil
	case "darwin":
		// macOS does not expose /proc/<pid>/exe. `ps -p <pid> -o comm=` is much
		// faster than lsof and also works when inspecting root-owned processes.
		cmd := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "comm=")
		output, err := cmd.Output()
		if err != nil {
			return "", err
		}
		path := strings.TrimSpace(string(output))
		if path == "" {
			return "", errors.New("ps returned an empty executable path")
		}
		if got, err := canonicalImagePath(path); err == nil && got == expected {
			return path, nil
		}
		return "", errors.New("ps did not report the expected executable image")
	default:
		return "", fmt.Errorf("core: process image verification is not implemented for %s", runtime.GOOS)
	}
}

// KillStaleCores is Windows-only; the CLI owns its recorded core pid on other
// supported desktop systems and stops that exact process through KillByPID.
func KillStaleCores(exe string) int { return 0 }

// KillStalePortableCores is Windows-only; elsewhere no portable core outlives
// its client.
func KillStalePortableCores() int { return 0 }

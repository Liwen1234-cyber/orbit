//go:build !windows

package core

import (
	"errors"

	"github.com/xhwarp/warp-client/internal/platform"
)

// ProxySnapshot aliases the unified cross-platform snapshot on macOS, Linux,
// and other non-Windows targets so core connect/disconnect/watchdog flows
// manage system proxies identically across OSes.
type ProxySnapshot = platform.ProxySnapshot

func SetSystemProxy(port int) (*ProxySnapshot, error) {
	return platform.SetSystemProxy(port)
}

func UnsetSystemProxy(snap *ProxySnapshot) error {
	return platform.UnsetSystemProxy(snap)
}

func ReadProxySnapshot() *ProxySnapshot {
	return platform.ReadProxySnapshot()
}

func SystemProxyEnabledAt(port int) bool {
	return platform.SystemProxyEnabledAt(port)
}

func SystemProxyPointsElsewhere(port int) bool {
	return platform.SystemProxyPointsElsewhere(port)
}

func ClearSystemProxy() error {
	return platform.ClearSystemProxy()
}

func DetectProxyBlocker() string {
	return platform.DetectProxyBlocker()
}

func IsElevated() bool {
	return platform.IsElevated()
}

func SetSystemProxyElevated(port int) error {
	return errors.New("core: elevated proxy helper is only supported on Windows")
}

func RestoreSystemProxyElevated(*ProxySnapshot) error { return nil }

func RunProxyHelper([]string) int { return 2 }

func EnsureLanFirewall(int, string) error {
	return errors.New("core: firewall rules are only supported on Windows")
}

func LanFirewallReady(int) bool { return false }

func RemoveLanFirewall(int) {}

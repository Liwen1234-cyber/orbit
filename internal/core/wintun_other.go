//go:build !windows

package core

// WintunAdapter itself lives in wintun_common.go so the ownership rules can be
// tested on every platform. Off Windows the tunnel is a kernel utun/TUN
// interface that disappears with its file descriptor, so there is nothing to
// enumerate, adopt or sweep, and the type's Ours() stays correct as-is.

// WintunAdapters has nothing to enumerate off Windows.
func WintunAdapters() ([]WintunAdapter, error) { return nil, nil }

// WintunTunnelDevices has nothing to enumerate off Windows.
func WintunTunnelDevices() ([]string, error) { return nil, nil }

// RemoveWintunDevice is a no-op off Windows, for the same reason.
func RemoveWintunDevice(string) error { return nil }

// CleanStaleWintun reports zero removals off Windows.
func CleanStaleWintun() (int, error) { return 0, nil }

// TunDeviceBlocked is always false off Windows: no name can be occupied.
func TunDeviceBlocked(string) bool { return false }

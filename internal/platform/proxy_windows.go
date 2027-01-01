//go:build windows

package platform

import (
	"fmt"

	"github.com/xhwarp/warp-client/internal/core"
)

// SupportsSystemProxy reports true on Windows (WinINET).
func SupportsSystemProxy() bool { return true }

// SupportsTUN reports true on Windows (WinTUN).
func SupportsTUN() bool { return true }

// SupportsFirewall reports true on Windows (Windows Defender Firewall via netsh).
func SupportsFirewall() bool { return true }

// IsElevated reports whether the current Windows process runs with an elevated token.
func IsElevated() bool { return core.IsElevated() }

// ReadProxySnapshot reads the current WinINET proxy configuration.
func ReadProxySnapshot() *ProxySnapshot {
	s := core.ReadProxySnapshot()
	if s == nil {
		return &ProxySnapshot{Backend: "windows-wininet"}
	}
	return fromCoreSnapshot(s)
}

// QueryProxyState returns a platform-neutral summary of the Windows system proxy.
func QueryProxyState(port int) ProxyState {
	s := core.ReadProxySnapshot()
	state := ProxyState{
		Backend: "windows-wininet",
		Blocker: core.DetectProxyBlocker(),
	}
	if s != nil {
		state.Enabled = s.Enable == 1
		state.Server = s.Server
		state.Bypass = s.Override
		state.AutoConfigURL = s.AutoConfigURL
	}
	if port > 0 {
		state.PointsAtPort = core.SystemProxyEnabledAt(port)
		state.PointsElsewhere = core.SystemProxyPointsElsewhere(port)
	}
	return state
}

// SetSystemProxy points WinINET at 127.0.0.1:port.
func SetSystemProxy(port int) (*ProxySnapshot, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("platform: invalid proxy port %d", port)
	}
	s, err := core.SetSystemProxy(port)
	return fromCoreSnapshot(s), err
}

// UnsetSystemProxy restores a previously captured WinINET proxy snapshot.
func UnsetSystemProxy(snap *ProxySnapshot) error {
	if snap == nil {
		return nil
	}
	return core.UnsetSystemProxy(toCoreSnapshot(snap))
}

// ClearSystemProxy disables WinINET system proxy outright.
func ClearSystemProxy() error { return core.ClearSystemProxy() }

// SystemProxyEnabledAt reports whether WinINET is enabled and pointing at port.
func SystemProxyEnabledAt(port int) bool { return core.SystemProxyEnabledAt(port) }

// SystemProxyPointsElsewhere reports whether WinINET is enabled and pointing elsewhere.
func SystemProxyPointsElsewhere(port int) bool { return core.SystemProxyPointsElsewhere(port) }

// DetectProxyBlocker returns the friendly name of any security suite blocking WinINET edits.
func DetectProxyBlocker() string { return core.DetectProxyBlocker() }

func fromCoreSnapshot(s *core.ProxySnapshot) *ProxySnapshot {
	if s == nil {
		return nil
	}
	return &ProxySnapshot{
		Backend:       "windows-wininet",
		Server:        s.Server,
		Override:      s.Override,
		Enable:        s.Enable,
		AutoConfigURL: s.AutoConfigURL,
		AutoDetect:    s.AutoDetect,
	}
}

func toCoreSnapshot(s *ProxySnapshot) *core.ProxySnapshot {
	if s == nil {
		return nil
	}
	return &core.ProxySnapshot{
		Server:        s.Server,
		Override:      s.Override,
		Enable:        s.Enable,
		AutoConfigURL: s.AutoConfigURL,
		AutoDetect:    s.AutoDetect,
	}
}

//go:build !windows && !darwin && !linux

package platform

import (
	"errors"
	"os"
)

func SupportsSystemProxy() bool { return false }
func SupportsTUN() bool         { return false }
func SupportsFirewall() bool    { return false }
func IsElevated() bool          { return os.Geteuid() == 0 }

func ReadProxySnapshot() *ProxySnapshot { return nil }

func QueryProxyState(int) ProxyState {
	return ProxyState{Backend: "unsupported"}
}

func SetSystemProxy(int) (*ProxySnapshot, error) {
	return nil, errors.New("platform: system proxy is not supported on this operating system")
}

func UnsetSystemProxy(*ProxySnapshot) error { return nil }
func ClearSystemProxy() error               { return nil }
func SystemProxyEnabledAt(int) bool         { return false }
func SystemProxyPointsElsewhere(int) bool   { return false }
func DetectProxyBlocker() string            { return "" }

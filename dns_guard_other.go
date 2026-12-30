//go:build !windows

package main

import "errors"

// macOS uses SwiftUI-managed HTTP/SOCKS proxies rather than changing the host
// DNS configuration. TUN mode is rejected on this platform before these hooks
// could be used, but the shared CLI package still needs safe platform stubs.
func dnsGuardPath() string { return "" }

func guardHostDNS(string) {}

func verifyGuardedDNS() error {
	return errors.New("the host DNS guard is only available on Windows TUN sessions")
}

func restoreHostDNS() {}

func dnsGuardSummary() string { return "disabled (no Windows DNS guard on this platform)" }

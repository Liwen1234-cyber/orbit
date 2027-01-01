//go:build darwin

package platform

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseDarwinServiceList(t *testing.T) {
	raw := `An asterisk (*) denotes that a network service is disabled.
Wi-Fi
*Thunderbolt Bridge
USB 10/100/1000 LAN
`
	got := parseDarwinServiceList(raw)
	want := []string{"Wi-Fi", "USB 10/100/1000 LAN"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseDarwinServiceList = %v, want %v", got, want)
	}
}

func TestParseNetworksetupProxy(t *testing.T) {
	raw := `Enabled: Yes
Server: 127.0.0.1
Port: 7891
Authenticated Proxy Enabled: 0
`
	enabled, server, port, auth := parseNetworksetupProxy(raw)
	if !enabled || server != "127.0.0.1" || port != 7891 || auth {
		t.Fatalf("got (%v, %q, %d, %v), want (true, 127.0.0.1, 7891, false)", enabled, server, port, auth)
	}
}

func TestMergeBypassDomains(t *testing.T) {
	got := mergeBypassDomains([]string{"corp.internal", "localhost"}, []string{"localhost", "127.0.0.1"})
	want := []string{"corp.internal", "localhost", "127.0.0.1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeBypassDomains = %v, want %v", got, want)
	}
}

func withMockDarwinNetwork(t *testing.T, services []string, live map[string]*DarwinServiceProxy) *[][]string {
	t.Helper()
	t.Setenv("ORBIT_APP_DIR", t.TempDir())
	origList := darwinListServicesFn
	origRead := darwinReadServiceFn
	origRun := darwinRunSetupFn
	t.Cleanup(func() {
		darwinListServicesFn = origList
		darwinReadServiceFn = origRead
		darwinRunSetupFn = origRun
	})

	var calls [][]string
	darwinListServicesFn = func() ([]string, error) { return services, nil }
	darwinReadServiceFn = func(svc string) DarwinServiceProxy {
		if cur, ok := live[svc]; ok {
			return *cur
		}
		return DarwinServiceProxy{Service: svc}
	}
	darwinRunSetupFn = func(args ...string) error {
		calls = append(calls, append([]string(nil), args...))
		return nil
	}
	return &calls
}

func TestDarwinSetSystemProxyRefusesExistingCustomProxy(t *testing.T) {
	live := map[string]*DarwinServiceProxy{
		"Wi-Fi": {
			Service:     "Wi-Fi",
			HTTPEnabled: true,
			HTTPServer:  "corp.proxy.local",
			HTTPPort:    8080,
		},
	}
	calls := withMockDarwinNetwork(t, []string{"Wi-Fi"}, live)

	if _, err := SetSystemProxy(7891); err == nil {
		t.Fatal("expected SetSystemProxy to refuse existing non-local proxy")
	}
	if len(*calls) != 0 {
		t.Fatalf("expected zero networksetup writes on refusal, got %v", *calls)
	}
}

func TestDarwinUnsetRestoresOnlyOwnedEntries(t *testing.T) {
	live := map[string]*DarwinServiceProxy{
		"Wi-Fi": {
			Service:          "Wi-Fi",
			BypassDomains:    []string{"corp.local"},
			AutoProxyEnabled: true,
			DiscoveryEnabled: true,
		},
	}
	calls := withMockDarwinNetwork(t, []string{"Wi-Fi"}, live)

	snap, err := SetSystemProxy(7891)
	if err != nil {
		t.Fatalf("SetSystemProxy: %v", err)
	}
	if snap.OwnedPort != 7891 {
		t.Fatalf("OwnedPort = %d, want 7891", snap.OwnedPort)
	}

	// Simulate user manually changing HTTP proxy to a corporate proxy while
	// HTTPS and SOCKS still point at Orbit's 127.0.0.1:7891.
	live["Wi-Fi"].HTTPEnabled = true
	live["Wi-Fi"].HTTPServer = "10.0.0.5"
	live["Wi-Fi"].HTTPPort = 3128
	live["Wi-Fi"].HTTPSEnabled = true
	live["Wi-Fi"].HTTPSServer = "127.0.0.1"
	live["Wi-Fi"].HTTPSPort = 7891
	live["Wi-Fi"].SocksEnabled = true
	live["Wi-Fi"].SocksServer = "127.0.0.1"
	live["Wi-Fi"].SocksPort = 7891

	*calls = nil
	if err := UnsetSystemProxy(snap); err != nil {
		t.Fatalf("UnsetSystemProxy: %v", err)
	}

	var joined []string
	for _, c := range *calls {
		joined = append(joined, strings.Join(c, " "))
	}
	all := strings.Join(joined, "\n")

	if strings.Contains(all, "-setwebproxystate") {
		t.Fatalf("must NOT touch user-edited HTTP proxy, got calls:\n%s", all)
	}
	if !strings.Contains(all, "-setsecurewebproxystate Wi-Fi off") {
		t.Fatalf("expected owned HTTPS proxy to be turned off, got:\n%s", all)
	}
	if !strings.Contains(all, "-setsocksfirewallproxystate Wi-Fi off") {
		t.Fatalf("expected owned SOCKS proxy to be turned off, got:\n%s", all)
	}
	if !strings.Contains(all, "-setautoproxystate Wi-Fi on") || !strings.Contains(all, "-setproxyautodiscovery Wi-Fi on") {
		t.Fatalf("expected PAC and discovery to be restored, got:\n%s", all)
	}
}

// A partial failure must be reported to the caller: some services are already
// live, so the ownership record stays for recovery, but nil would lie.
func TestDarwinSetSystemProxyPartialFailureReportsError(t *testing.T) {
	live := map[string]*DarwinServiceProxy{
		"Wi-Fi":   {Service: "Wi-Fi"},
		"USB LAN": {Service: "USB LAN"},
	}
	origRun := darwinRunSetupFn
	origList := darwinListServicesFn
	origRead := darwinReadServiceFn
	t.Cleanup(func() {
		darwinRunSetupFn = origRun
		darwinListServicesFn = origList
		darwinReadServiceFn = origRead
	})
	t.Setenv("ORBIT_APP_DIR", t.TempDir())
	darwinListServicesFn = func() ([]string, error) { return []string{"Wi-Fi", "USB LAN"}, nil }
	darwinReadServiceFn = func(svc string) DarwinServiceProxy {
		if cur, ok := live[svc]; ok {
			return *cur
		}
		return DarwinServiceProxy{Service: svc}
	}
	darwinRunSetupFn = func(args ...string) error {
		// Every command for the second service fails (e.g. service renamed).
		if len(args) > 1 && args[1] == "USB LAN" {
			return errors.New("simulated networksetup failure")
		}
		return nil
	}

	snap, err := SetSystemProxy(7891)
	if err == nil {
		t.Fatal("partial failure must be reported, got nil error")
	}
	if !strings.Contains(err.Error(), "1 of 2") {
		t.Fatalf("error should name the applied count: %v", err)
	}
	if snap.OwnedPort != 7891 {
		t.Fatalf("ownership record must survive a partial failure for recovery, OwnedPort=%d", snap.OwnedPort)
	}
}

func TestDarwinClearSystemProxyDoesNothingWithoutOwner(t *testing.T) {
	live := map[string]*DarwinServiceProxy{
		"Wi-Fi": {
			Service:     "Wi-Fi",
			HTTPEnabled: true,
			HTTPServer:  "corp.proxy.local",
			HTTPPort:    8080,
		},
	}
	calls := withMockDarwinNetwork(t, []string{"Wi-Fi"}, live)

	if err := ClearSystemProxy(); err != nil {
		t.Fatalf("ClearSystemProxy: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("ClearSystemProxy without ownership record must not touch any service, got %v", *calls)
	}
}

func TestDarwinClearSystemProxyRestoresOwnedRecord(t *testing.T) {
	live := map[string]*DarwinServiceProxy{
		"Wi-Fi": {Service: "Wi-Fi"},
	}
	calls := withMockDarwinNetwork(t, []string{"Wi-Fi"}, live)

	if _, err := SetSystemProxy(7891); err != nil {
		t.Fatalf("SetSystemProxy: %v", err)
	}
	live["Wi-Fi"].HTTPEnabled = true
	live["Wi-Fi"].HTTPServer = "127.0.0.1"
	live["Wi-Fi"].HTTPPort = 7891

	*calls = nil
	if err := ClearSystemProxy(); err != nil {
		t.Fatalf("ClearSystemProxy: %v", err)
	}
	if len(*calls) == 0 {
		t.Fatal("expected ClearSystemProxy to restore owned proxy")
	}
	// Second call must be a no-op because ownership record was removed.
	*calls = nil
	if err := ClearSystemProxy(); err != nil {
		t.Fatalf("second ClearSystemProxy: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("expected second ClearSystemProxy to be no-op, got %v", *calls)
	}
}

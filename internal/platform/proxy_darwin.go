//go:build darwin

package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	networksetupBin      = "/usr/sbin/networksetup"
	darwinProxyOwnerFile = "orbit-macos-proxy-owner.json"
)

// ProxyCommandPlan describes the exact `networksetup` invocations computed by
// the unified Go proxy engine. Callers that already run elevated (CLI) execute
// them directly; unprivileged desktop apps (macOS SwiftUI) execute them inside
// their single sudo/osascript transaction alongside DNS teardown so there is
// only ONE implementation of conflict detection, bypass merging, and
// ownership-safe restoration.
type ProxyCommandPlan struct {
	HasOwner bool           `json:"has_owner"`
	Commands [][]string     `json:"commands"`
	Snapshot *ProxySnapshot `json:"snapshot,omitempty"`
}

// Injectable hooks so unit tests can verify ownership/refusal semantics
// deterministically without mutating host macOS network settings.
var (
	darwinListServicesFn = listDarwinNetworkServices
	darwinReadServiceFn  = readDarwinServiceProxy
	darwinRunSetupFn     = runNetworksetup
)

// SupportsSystemProxy reports true on macOS (via networksetup).
func SupportsSystemProxy() bool { return true }

// SupportsTUN reports true on macOS (via utun + root privileges).
func SupportsTUN() bool { return true }

// SupportsFirewall reports false on macOS (macOS PF/ALF rules are not managed here).
func SupportsFirewall() bool { return false }

// IsElevated reports whether the current process runs as root (euid == 0).
func IsElevated() bool { return os.Geteuid() == 0 }

var darwinDefaultBypass = []string{
	"localhost",
	"127.0.0.1",
	"::1",
	"*.local",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"100.64.0.0/10",
}

// ReadProxySnapshot captures the current proxy state across all enabled macOS
// network services without modifying anything.
func ReadProxySnapshot() *ProxySnapshot {
	services, err := darwinListServicesFn()
	if err != nil || len(services) == 0 {
		return &ProxySnapshot{Backend: "macos-networksetup"}
	}
	snap := &ProxySnapshot{
		Backend:        "macos-networksetup",
		DarwinServices: make([]DarwinServiceProxy, 0, len(services)),
	}
	for _, svc := range services {
		snap.DarwinServices = append(snap.DarwinServices, darwinReadServiceFn(svc))
	}
	return snap
}

// QueryProxyState returns a summary of the current macOS system proxy state
// relative to the given local port.
func QueryProxyState(port int) ProxyState {
	snap := ReadProxySnapshot()
	state := ProxyState{Backend: "macos-networksetup"}
	for _, s := range snap.DarwinServices {
		if s.HTTPEnabled || s.HTTPSEnabled || s.SocksEnabled {
			state.Enabled = true
			if state.Server == "" {
				switch {
				case s.HTTPEnabled:
					state.Server = fmt.Sprintf("%s:%d", s.HTTPServer, s.HTTPPort)
				case s.HTTPSEnabled:
					state.Server = fmt.Sprintf("%s:%d", s.HTTPSServer, s.HTTPSPort)
				case s.SocksEnabled:
					state.Server = fmt.Sprintf("%s:%d", s.SocksServer, s.SocksPort)
				}
			}
			if isLocalPort(s.HTTPServer, s.HTTPPort, port) ||
				isLocalPort(s.HTTPSServer, s.HTTPSPort, port) ||
				isLocalPort(s.SocksServer, s.SocksPort, port) {
				state.PointsAtPort = true
			} else if port > 0 {
				state.PointsElsewhere = true
			}
		}
	}
	return state
}

// darwinProxyHasConflict reports whether a pre-existing proxy entry should
// block Orbit from taking over the service. Only clean/empty settings or an
// already-enabled local loopback proxy are accepted; non-local proxies,
// authenticated proxies, or custom disabled settings are refused.
func darwinProxyHasConflict(enabled bool, server string, port int, authenticated bool) bool {
	hasCustom := false
	if enabled || authenticated {
		hasCustom = true
	} else if server == "" || server == "(null)" {
		hasCustom = port > 0
	} else {
		hasCustom = !(server == "127.0.0.1" && port > 0)
	}
	if !enabled && !hasCustom {
		return false
	}
	if authenticated {
		return true
	}
	isLocal := server == "127.0.0.1" || strings.EqualFold(server, "localhost")
	return !(isLocal && enabled && port >= 1 && port <= 65535)
}

func validateDarwinServicesClean(services []DarwinServiceProxy) error {
	for _, svc := range services {
		checks := []struct {
			label   string
			enabled bool
			server  string
			port    int
			auth    bool
		}{
			{"HTTP", svc.HTTPEnabled, svc.HTTPServer, svc.HTTPPort, svc.HTTPAuth},
			{"HTTPS", svc.HTTPSEnabled, svc.HTTPSServer, svc.HTTPSPort, svc.HTTPSAuth},
			{"SOCKS", svc.SocksEnabled, svc.SocksServer, svc.SocksPort, svc.SocksAuth},
		}
		for _, c := range checks {
			if darwinProxyHasConflict(c.enabled, c.server, c.port, c.auth) {
				return fmt.Errorf(
					"platform: macOS service %q already has custom %s proxy settings (%s:%d); refusing to overwrite user configuration",
					svc.Service, c.label, c.server, c.port,
				)
			}
		}
	}
	return nil
}

func buildDarwinEnableCommands(services []DarwinServiceProxy, port int) [][]string {
	portStr := strconv.Itoa(port)
	var cmds [][]string
	for _, svc := range services {
		// -setwebproxy / -setsecurewebproxy / -setsocksfirewallproxy enable the
		// proxy on macOS directly, cutting SCPreferences commits nearly in half.
		cmds = append(cmds,
			[]string{"-setwebproxy", svc.Service, "127.0.0.1", portStr},
			[]string{"-setsecurewebproxy", svc.Service, "127.0.0.1", portStr},
			[]string{"-setsocksfirewallproxy", svc.Service, "127.0.0.1", portStr},
		)
		bypass := mergeBypassDomains(svc.BypassDomains, darwinDefaultBypass)
		cmds = append(cmds, append([]string{"-setproxybypassdomains", svc.Service}, bypass...))
		if svc.AutoProxyEnabled {
			cmds = append(cmds, []string{"-setautoproxystate", svc.Service, "off"})
		}
		if svc.DiscoveryEnabled {
			cmds = append(cmds, []string{"-setproxyautodiscovery", svc.Service, "off"})
		}
	}
	return cmds
}

func buildDarwinRestoreCommands(snap *ProxySnapshot) ([][]string, error) {
	if snap == nil || len(snap.DarwinServices) == 0 {
		return nil, nil
	}
	if snap.OwnedPort <= 0 || snap.OwnedPort > 65535 {
		return nil, errors.New("platform: refusing to restore macOS proxy without a valid OwnedPort")
	}

	var cmds [][]string
	for _, svc := range snap.DarwinServices {
		live := darwinReadServiceFn(svc.Service)
		released := false

		restoreOne := func(setCmd, stateCmd string, liveEnabled bool, liveServer string, livePort int, prevServer string, prevPort int) {
			if !liveEnabled || !isLocalPort(liveServer, livePort, snap.OwnedPort) {
				// User edited or disabled this proxy during the session: leave it alone.
				return
			}
			released = true
			if prevServer != "" && prevPort > 0 && !isLocalPort(prevServer, prevPort, snap.OwnedPort) {
				cmds = append(cmds, []string{setCmd, svc.Service, prevServer, strconv.Itoa(prevPort)})
			}
			cmds = append(cmds, []string{stateCmd, svc.Service, "off"})
		}

		restoreOne("-setwebproxy", "-setwebproxystate", live.HTTPEnabled, live.HTTPServer, live.HTTPPort, svc.HTTPServer, svc.HTTPPort)
		restoreOne("-setsecurewebproxy", "-setsecurewebproxystate", live.HTTPSEnabled, live.HTTPSServer, live.HTTPSPort, svc.HTTPSServer, svc.HTTPSPort)
		restoreOne("-setsocksfirewallproxy", "-setsocksfirewallproxystate", live.SocksEnabled, live.SocksServer, live.SocksPort, svc.SocksServer, svc.SocksPort)

		if !released {
			continue
		}
		if len(svc.BypassDomains) > 0 {
			cmds = append(cmds, append([]string{"-setproxybypassdomains", svc.Service}, svc.BypassDomains...))
		} else {
			cmds = append(cmds, []string{"-setproxybypassdomains", svc.Service, "Empty"})
		}
		if svc.AutoProxyEnabled {
			cmds = append(cmds, []string{"-setautoproxystate", svc.Service, "on"})
		}
		if svc.DiscoveryEnabled {
			cmds = append(cmds, []string{"-setproxyautodiscovery", svc.Service, "on"})
		}
	}
	return cmds, nil
}

// PlanSetSystemProxy validates all enabled macOS network services, persists
// the ownership snapshot, and returns the exact `networksetup` commands needed
// to enable the system proxy at 127.0.0.1:port.
func PlanSetSystemProxy(port int) (*ProxyCommandPlan, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("platform: invalid proxy port %d", port)
	}
	snap := ReadProxySnapshot()
	if len(snap.DarwinServices) == 0 {
		return nil, errors.New("platform: no enabled macOS network services found")
	}
	if err := validateDarwinServicesClean(snap.DarwinServices); err != nil {
		return nil, err
	}
	snap.OwnedPort = port
	if err := saveDarwinProxyOwner(snap); err != nil {
		return nil, fmt.Errorf("platform: persist proxy ownership record: %w", err)
	}
	return &ProxyCommandPlan{
		HasOwner: true,
		Commands: buildDarwinEnableCommands(snap.DarwinServices, port),
		Snapshot: snap,
	}, nil
}

// PlanRestoreSystemProxy reads the on-disk ownership snapshot, compares it
// against the live macOS proxy state, and returns the `networksetup` commands
// needed to restore ONLY entries still owned by Orbit.
func PlanRestoreSystemProxy() (*ProxyCommandPlan, error) {
	owner, ok := loadDarwinProxyOwner()
	if !ok {
		return &ProxyCommandPlan{HasOwner: false}, nil
	}
	cmds, err := buildDarwinRestoreCommands(owner)
	if err != nil {
		return nil, err
	}
	return &ProxyCommandPlan{
		HasOwner: true,
		Commands: cmds,
		Snapshot: owner,
	}, nil
}

// HasDarwinProxyOwner reports whether an on-disk macOS proxy ownership record exists.
func HasDarwinProxyOwner() bool {
	_, ok := loadDarwinProxyOwner()
	return ok
}

// ClearDarwinProxyOwner removes the on-disk macOS proxy ownership record after
// a caller has successfully executed the commands from PlanRestoreSystemProxy.
func ClearDarwinProxyOwner() {
	removeDarwinProxyOwner()
}

// SetSystemProxy validates, persists ownership, and executes the unified
// `networksetup` commands directly.
func SetSystemProxy(port int) (*ProxySnapshot, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("platform: invalid proxy port %d", port)
	}
	if prev, ok := loadDarwinProxyOwner(); ok {
		_ = UnsetSystemProxy(prev)
	}

	plan, err := PlanSetSystemProxy(port)
	if err != nil {
		return nil, err
	}
	var firstErr error
	applied := 0
	for _, svc := range plan.Snapshot.DarwinServices {
		cmds := buildDarwinEnableCommands([]DarwinServiceProxy{svc}, port)
		svcOK := true
		for _, args := range cmds {
			if err := darwinRunSetupFn(args...); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("networksetup %s: %w", strings.Join(args, " "), err)
				}
				svcOK = false
				break
			}
		}
		if svcOK {
			applied++
		}
	}
	if applied == 0 && firstErr != nil {
		_ = UnsetSystemProxy(plan.Snapshot)
		return plan.Snapshot, firstErr
	}
	if firstErr != nil {
		return plan.Snapshot, fmt.Errorf(
			"platform: applied system proxy to %d of %d services; last error: %w",
			applied, len(plan.Snapshot.DarwinServices), firstErr,
		)
	}
	return plan.Snapshot, nil
}

// UnsetSystemProxy restores macOS network service proxy settings captured in
// snap ONLY for entries that still point to Orbit's exact localhost address and
// OwnedPort. Entries modified or disabled by the user are left untouched.
func UnsetSystemProxy(snap *ProxySnapshot) error {
	cmds, err := buildDarwinRestoreCommands(snap)
	if err != nil {
		return err
	}
	var firstErr error
	for _, args := range cmds {
		if err := darwinRunSetupFn(args...); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		removeDarwinProxyOwner()
	}
	return firstErr
}

// ClearSystemProxy safely cleans up ONLY proxy settings that Orbit recorded as
// its own in the on-disk ownership record. If no ownership record exists, it
// does nothing so user-configured proxies are never touched.
func ClearSystemProxy() error {
	owner, ok := loadDarwinProxyOwner()
	if !ok {
		return nil
	}
	return UnsetSystemProxy(owner)
}

// SystemProxyEnabledAt reports whether any enabled macOS network service
// currently routes through 127.0.0.1:port.
func SystemProxyEnabledAt(port int) bool {
	return QueryProxyState(port).PointsAtPort
}

// SystemProxyPointsElsewhere reports whether an enabled proxy points to a
// server other than 127.0.0.1:port.
func SystemProxyPointsElsewhere(port int) bool {
	return QueryProxyState(port).PointsElsewhere
}

// DetectProxyBlocker returns "" on macOS.
func DetectProxyBlocker() string { return "" }

func darwinProxyOwnerPath() string {
	dir, err := DefaultAppDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, darwinProxyOwnerFile)
}

func saveDarwinProxyOwner(snap *ProxySnapshot) error {
	p := darwinProxyOwnerPath()
	if p == "" {
		return errors.New("cannot resolve Orbit app directory")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

func loadDarwinProxyOwner() (*ProxySnapshot, bool) {
	p := darwinProxyOwnerPath()
	if p == "" {
		return nil, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var snap ProxySnapshot
	if err := json.Unmarshal(data, &snap); err != nil || snap.OwnedPort <= 0 {
		return nil, false
	}
	return &snap, true
}

func removeDarwinProxyOwner() {
	if p := darwinProxyOwnerPath(); p != "" {
		_ = os.Remove(p)
	}
}

func listDarwinNetworkServices() ([]string, error) {
	out, err := exec.Command(networksetupBin, "-listallnetworkservices").Output()
	if err != nil {
		return nil, err
	}
	return parseDarwinServiceList(string(out)), nil
}

func parseDarwinServiceList(raw string) []string {
	var services []string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "An asterisk") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		services = append(services, trimmed)
	}
	return services
}

func readDarwinServiceProxy(service string) DarwinServiceProxy {
	res := DarwinServiceProxy{Service: service}
	if out, err := exec.Command(networksetupBin, "-getwebproxy", service).Output(); err == nil {
		res.HTTPEnabled, res.HTTPServer, res.HTTPPort, res.HTTPAuth = parseNetworksetupProxy(string(out))
	}
	if out, err := exec.Command(networksetupBin, "-getsecurewebproxy", service).Output(); err == nil {
		res.HTTPSEnabled, res.HTTPSServer, res.HTTPSPort, res.HTTPSAuth = parseNetworksetupProxy(string(out))
	}
	if out, err := exec.Command(networksetupBin, "-getsocksfirewallproxy", service).Output(); err == nil {
		res.SocksEnabled, res.SocksServer, res.SocksPort, res.SocksAuth = parseNetworksetupProxy(string(out))
	}
	if out, err := exec.Command(networksetupBin, "-getproxybypassdomains", service).Output(); err == nil {
		res.BypassDomains = parseNetworksetupBypass(string(out))
	}
	if out, err := exec.Command(networksetupBin, "-getautoproxyurl", service).Output(); err == nil {
		res.AutoProxyEnabled = parseNetworksetupAutoProxy(string(out))
	}
	if out, err := exec.Command(networksetupBin, "-getproxyautodiscovery", service).Output(); err == nil {
		res.DiscoveryEnabled = parseNetworksetupAutoDiscovery(string(out))
	}
	return res
}

func parseNetworksetupProxy(raw string) (enabled bool, server string, port int, auth bool) {
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		switch key {
		case "Enabled":
			enabled = strings.EqualFold(val, "Yes")
		case "Server":
			if val != "(null)" {
				server = val
			}
		case "Port":
			if p, err := strconv.Atoi(val); err == nil {
				port = p
			}
		case "Authenticated Proxy Enabled":
			auth = val != "" && val != "0" && !strings.EqualFold(val, "No")
		}
	}
	return enabled, server, port, auth
}

func parseNetworksetupAutoProxy(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(k) == "Enabled" {
			return strings.EqualFold(strings.TrimSpace(v), "Yes")
		}
	}
	return false
}

func parseNetworksetupAutoDiscovery(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.Contains(strings.ToLower(k), "discovery") {
			return strings.EqualFold(strings.TrimSpace(v), "On")
		}
	}
	return false
}

func parseNetworksetupBypass(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "There aren't any bypass domains") {
			continue
		}
		out = append(out, t)
	}
	return out
}

func mergeBypassDomains(existing, defaults []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(defaults))
	out := make([]string, 0, len(existing)+len(defaults))
	for _, item := range append(append([]string(nil), existing...), defaults...) {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func isLocalPort(server string, gotPort, wantPort int) bool {
	if wantPort <= 0 || gotPort != wantPort {
		return false
	}
	return server == "127.0.0.1" || strings.EqualFold(server, "localhost")
}

func runNetworksetup(args ...string) error {
	out, err := exec.Command(networksetupBin, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

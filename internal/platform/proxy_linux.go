//go:build linux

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

const linuxProxyOwnerFile = "orbit-linux-proxy-owner.json"

// Injectable hooks so unit tests can verify ownership/refusal semantics
// deterministically without mutating host Linux desktop settings.
var (
	linuxDetectBackendFn = detectLinuxProxyBackend
	linuxRunOutFn        = runCmdOut
	linuxRunFn           = runCmd
)

// SupportsSystemProxy reports true on Linux when a supported desktop proxy
// backend (GNOME gsettings or KDE kwriteconfig5/6) is present.
func SupportsSystemProxy() bool {
	return linuxDetectBackendFn() != ""
}

// SupportsTUN reports true on Linux (requires CAP_NET_ADMIN / root).
func SupportsTUN() bool { return true }

// SupportsFirewall reports false on Linux.
func SupportsFirewall() bool { return false }

// IsElevated reports whether the process runs as root.
func IsElevated() bool { return os.Geteuid() == 0 }

func detectLinuxProxyBackend() string {
	desktop := strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP") + " " + os.Getenv("DESKTOP_SESSION"))
	hasGsettings := commandExists("gsettings")
	hasKDE := commandExists("kwriteconfig6") || commandExists("kwriteconfig5")

	switch {
	case strings.Contains(desktop, "kde") || strings.Contains(desktop, "plasma"):
		if hasKDE {
			return "linux-kde"
		}
		if hasGsettings {
			return "linux-gnome"
		}
	default:
		if hasGsettings {
			return "linux-gnome"
		}
		if hasKDE {
			return "linux-kde"
		}
	}
	return ""
}

func commandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func kdeWriteCmd() string {
	if commandExists("kwriteconfig6") {
		return "kwriteconfig6"
	}
	if commandExists("kwriteconfig5") {
		return "kwriteconfig5"
	}
	return ""
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || strings.EqualFold(host, "localhost")
}

// ReadProxySnapshot captures the current Linux desktop proxy configuration.
func ReadProxySnapshot() *ProxySnapshot {
	backend := linuxDetectBackendFn()
	snap := &ProxySnapshot{Backend: backend}
	if backend == "linux-gnome" {
		snap.LinuxMode = trimGsettingsString(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy", "mode"))
		snap.LinuxHTTPHost = trimGsettingsString(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy.http", "host"))
		snap.LinuxHTTPPort, _ = strconv.Atoi(strings.TrimSpace(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy.http", "port")))
		snap.LinuxHTTPSHost = trimGsettingsString(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy.https", "host"))
		snap.LinuxHTTPSPort, _ = strconv.Atoi(strings.TrimSpace(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy.https", "port")))
		snap.LinuxSocksHost = trimGsettingsString(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy.socks", "host"))
		snap.LinuxSocksPort, _ = strconv.Atoi(strings.TrimSpace(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy.socks", "port")))
		snap.LinuxIgnore = strings.TrimSpace(linuxRunOutFn("gsettings", "get", "org.gnome.system.proxy", "ignore-hosts"))
	}
	return snap
}

// QueryProxyState returns the current Linux proxy state relative to port.
func QueryProxyState(port int) ProxyState {
	snap := ReadProxySnapshot()
	state := ProxyState{Backend: snap.Backend}
	if snap.Backend == "linux-gnome" && snap.LinuxMode == "manual" {
		state.Enabled = true
		if snap.LinuxHTTPHost != "" && snap.LinuxHTTPPort > 0 {
			state.Server = fmt.Sprintf("%s:%d", snap.LinuxHTTPHost, snap.LinuxHTTPPort)
		}
		if port > 0 {
			if (isLoopbackHost(snap.LinuxHTTPHost) && snap.LinuxHTTPPort == port) ||
				(isLoopbackHost(snap.LinuxSocksHost) && snap.LinuxSocksPort == port) {
				state.PointsAtPort = true
			} else if state.Server != "" {
				state.PointsElsewhere = true
			}
		}
	}
	return state
}

// linuxGNOMEHasConflict refuses to overwrite an existing non-local manual proxy
// or automatic (PAC) proxy configuration, matching macOS proxy_darwin.go.
func linuxGNOMEHasConflict(snap *ProxySnapshot) error {
	if snap == nil || snap.Backend != "linux-gnome" {
		return nil
	}
	mode := strings.TrimSpace(snap.LinuxMode)
	if mode == "" || mode == "none" {
		return nil
	}
	if mode == "auto" {
		return errors.New("platform: GNOME already has automatic (PAC) proxy mode enabled; refusing to overwrite user configuration")
	}
	if mode == "manual" {
		hosts := []struct {
			label string
			host  string
			port  int
		}{
			{"HTTP", snap.LinuxHTTPHost, snap.LinuxHTTPPort},
			{"HTTPS", snap.LinuxHTTPSHost, snap.LinuxHTTPSPort},
			{"SOCKS", snap.LinuxSocksHost, snap.LinuxSocksPort},
		}
		for _, h := range hosts {
			if h.host != "" && !isLoopbackHost(h.host) {
				return fmt.Errorf(
					"platform: GNOME already has custom %s proxy settings (%s:%d); refusing to overwrite user configuration",
					h.label, h.host, h.port,
				)
			}
		}
		return nil
	}
	return fmt.Errorf("platform: GNOME proxy mode is %q; refusing to overwrite user configuration", mode)
}

func linuxGNOMEOwnsPort(live *ProxySnapshot, ownedPort int) bool {
	if live == nil || live.Backend != "linux-gnome" || ownedPort <= 0 {
		return false
	}
	if live.LinuxMode != "manual" {
		return false
	}
	return (isLoopbackHost(live.LinuxHTTPHost) && live.LinuxHTTPPort == ownedPort) ||
		(isLoopbackHost(live.LinuxHTTPSHost) && live.LinuxHTTPSPort == ownedPort) ||
		(isLoopbackHost(live.LinuxSocksHost) && live.LinuxSocksPort == ownedPort)
}

// SetSystemProxy configures the Linux desktop proxy (GNOME or KDE) to use
// 127.0.0.1:port. Mirrors macOS ownership semantics:
//   - Restores any leftover Orbit ownership record before inspecting baseline.
//   - Refuses to overwrite existing GNOME non-local or automatic (PAC) proxies.
//   - Persists an ownership record with OwnedPort before modifying settings.
func SetSystemProxy(port int) (*ProxySnapshot, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("platform: invalid proxy port %d", port)
	}
	if prev, ok := loadLinuxProxyOwner(); ok {
		_ = UnsetSystemProxy(prev)
	}

	snap := ReadProxySnapshot()
	switch snap.Backend {
	case "linux-gnome":
		if err := linuxGNOMEHasConflict(snap); err != nil {
			return snap, err
		}
		snap.OwnedPort = port
		if err := saveLinuxProxyOwner(snap); err != nil {
			return snap, fmt.Errorf("platform: persist proxy ownership record: %w", err)
		}
		p := strconv.Itoa(port)
		cmds := [][]string{
			{"set", "org.gnome.system.proxy", "mode", "manual"},
			{"set", "org.gnome.system.proxy.http", "host", "127.0.0.1"},
			{"set", "org.gnome.system.proxy.http", "port", p},
			{"set", "org.gnome.system.proxy.https", "host", "127.0.0.1"},
			{"set", "org.gnome.system.proxy.https", "port", p},
			{"set", "org.gnome.system.proxy.socks", "host", "127.0.0.1"},
			{"set", "org.gnome.system.proxy.socks", "port", p},
			{"set", "org.gnome.system.proxy", "ignore-hosts", "['localhost', '127.0.0.0/8', '::1', '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16']"},
		}
		for _, args := range cmds {
			if err := linuxRunFn("gsettings", args...); err != nil {
				// A mid-apply failure can leave a half-applied manual config
				// (e.g. mode=manual with only some hosts written). Unset's
				// owned-port gate may refuse to touch that state, so restore
				// the just-captured baseline directly and drop the record.
				linuxForceRestoreBaseline(snap)
				removeLinuxProxyOwner()
				return snap, fmt.Errorf("gsettings %s: %w", strings.Join(args, " "), err)
			}
		}
		return snap, nil
	case "linux-kde":
		bin := kdeWriteCmd()
		if bin == "" {
			return snap, errors.New("platform: KDE kwriteconfig not found")
		}
		snap.OwnedPort = port
		if err := saveLinuxProxyOwner(snap); err != nil {
			return snap, fmt.Errorf("platform: persist proxy ownership record: %w", err)
		}
		addr := fmt.Sprintf("http://127.0.0.1:%d", port)
		socks := fmt.Sprintf("socks://127.0.0.1:%d", port)
		cmds := [][]string{
			{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "1"},
			{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpProxy", addr},
			{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpsProxy", addr},
			{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "socksProxy", socks},
		}
		for _, args := range cmds {
			if err := linuxRunFn(bin, args...); err != nil {
				// KDE baselines are not fully captured (kioslaverc keeps the
				// previous proxy values as disabled entries), so the best we
				// can do is turn the proxy off and drop the record.
				_ = linuxRunFn(bin, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "0")
				removeLinuxProxyOwner()
				return snap, fmt.Errorf("%s %s: %w", bin, strings.Join(args, " "), err)
			}
		}
		return snap, nil
	default:
		return snap, errors.New("platform: no supported Linux desktop proxy backend (gsettings/kwriteconfig) found")
	}
}

// UnsetSystemProxy restores the pre-connect Linux desktop proxy state ONLY
// when the live configuration still points to Orbit's OwnedPort. Entries
// modified or disabled by the user during the session are left untouched.
func UnsetSystemProxy(snap *ProxySnapshot) error {
	if snap == nil {
		return nil
	}
	if snap.OwnedPort <= 0 || snap.OwnedPort > 65535 {
		return errors.New("platform: refusing to restore Linux proxy without a valid OwnedPort")
	}

	var firstErr error
	switch snap.Backend {
	case "linux-gnome":
		live := ReadProxySnapshot()
		if !linuxGNOMEOwnsPort(live, snap.OwnedPort) {
			// User modified or disabled the GNOME proxy during the session.
			removeLinuxProxyOwner()
			return nil
		}
		mode := snap.LinuxMode
		if mode == "" {
			mode = "none"
		}
		restore := func(args ...string) {
			if err := linuxRunFn("gsettings", args...); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		restore("set", "org.gnome.system.proxy", "mode", mode)
		if snap.LinuxHTTPHost != "" {
			restore("set", "org.gnome.system.proxy.http", "host", snap.LinuxHTTPHost)
		}
		if snap.LinuxHTTPPort > 0 {
			restore("set", "org.gnome.system.proxy.http", "port", strconv.Itoa(snap.LinuxHTTPPort))
		}
		if snap.LinuxHTTPSHost != "" {
			restore("set", "org.gnome.system.proxy.https", "host", snap.LinuxHTTPSHost)
		}
		if snap.LinuxHTTPSPort > 0 {
			restore("set", "org.gnome.system.proxy.https", "port", strconv.Itoa(snap.LinuxHTTPSPort))
		}
		if snap.LinuxSocksHost != "" {
			restore("set", "org.gnome.system.proxy.socks", "host", snap.LinuxSocksHost)
		}
		if snap.LinuxSocksPort > 0 {
			restore("set", "org.gnome.system.proxy.socks", "port", strconv.Itoa(snap.LinuxSocksPort))
		}
		if snap.LinuxIgnore != "" {
			restore("set", "org.gnome.system.proxy", "ignore-hosts", snap.LinuxIgnore)
		}
	case "linux-kde":
		bin := kdeWriteCmd()
		if bin != "" {
			firstErr = linuxRunFn(bin, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "0")
		}
	}

	if firstErr == nil {
		removeLinuxProxyOwner()
	}
	return firstErr
}

// ClearSystemProxy safely cleans up ONLY proxy settings that Orbit recorded as
// its own in the on-disk ownership record. If no ownership record exists, it
// does nothing so user-configured proxies are never clobbered.
func ClearSystemProxy() error {
	owner, ok := loadLinuxProxyOwner()
	if !ok {
		return nil
	}
	return UnsetSystemProxy(owner)
}

// linuxForceRestoreBaseline unconditionally writes the pre-connect snapshot
// back. It is only used on a mid-apply failure, seconds after the snapshot was
// captured, so the values cannot have been changed by anyone else in between.
func linuxForceRestoreBaseline(snap *ProxySnapshot) {
	if snap == nil {
		return
	}
	if snap.Backend != "linux-gnome" {
		return
	}
	mode := snap.LinuxMode
	if mode == "" {
		mode = "none"
	}
	run := func(args ...string) { _ = linuxRunFn("gsettings", args...) }
	run("set", "org.gnome.system.proxy", "mode", mode)
	run("set", "org.gnome.system.proxy.http", "host", snap.LinuxHTTPHost)
	run("set", "org.gnome.system.proxy.http", "port", strconv.Itoa(snap.LinuxHTTPPort))
	run("set", "org.gnome.system.proxy.https", "host", snap.LinuxHTTPSHost)
	run("set", "org.gnome.system.proxy.https", "port", strconv.Itoa(snap.LinuxHTTPSPort))
	run("set", "org.gnome.system.proxy.socks", "host", snap.LinuxSocksHost)
	run("set", "org.gnome.system.proxy.socks", "port", strconv.Itoa(snap.LinuxSocksPort))
	if snap.LinuxIgnore != "" {
		run("set", "org.gnome.system.proxy", "ignore-hosts", snap.LinuxIgnore)
	}
}

// SystemProxyEnabledAt reports whether the Linux desktop proxy points at port.
func SystemProxyEnabledAt(port int) bool {
	return QueryProxyState(port).PointsAtPort
}

// SystemProxyPointsElsewhere reports whether the Linux desktop proxy points to
// another host/port.
func SystemProxyPointsElsewhere(port int) bool {
	return QueryProxyState(port).PointsElsewhere
}

// DetectProxyBlocker returns "" on Linux.
func DetectProxyBlocker() string { return "" }

func linuxProxyOwnerPath() string {
	dir, err := DefaultAppDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, linuxProxyOwnerFile)
}

func saveLinuxProxyOwner(snap *ProxySnapshot) error {
	p := linuxProxyOwnerPath()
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

func loadLinuxProxyOwner() (*ProxySnapshot, bool) {
	p := linuxProxyOwnerPath()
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

func removeLinuxProxyOwner() {
	if p := linuxProxyOwnerPath(); p != "" {
		_ = os.Remove(p)
	}
}

func runCmd(name string, args ...string) error {
	return exec.Command(name, args...).Run()
}

func runCmdOut(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func trimGsettingsString(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "'")
	s = strings.TrimSuffix(s, "'")
	return s
}

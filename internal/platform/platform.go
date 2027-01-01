// Package platform isolates operating-system-specific primitives (system proxy,
// privilege checks, application data directories, and capability flags) behind
// a single cross-platform contract so Windows, macOS, and Linux share the same
// upper-layer engine.
package platform

import "runtime"

// Info summarizes the host OS, architecture, resolved directories, and which
// OS-level capabilities are available on this platform.
type Info struct {
	OS                  string `json:"os"`
	Arch                string `json:"arch"`
	AppDir              string `json:"app_dir"`
	CoreDir             string `json:"core_dir"`
	SupportsSystemProxy bool   `json:"supports_system_proxy"`
	SupportsTUN         bool   `json:"supports_tun"`
	SupportsFirewall    bool   `json:"supports_firewall"`
	IsElevated          bool   `json:"is_elevated"`
}

// ProxyState is the platform-neutral view of the host's system proxy state.
type ProxyState struct {
	Enabled         bool   `json:"enabled"`
	Server          string `json:"server,omitempty"`
	Bypass          string `json:"bypass,omitempty"`
	AutoConfigURL   string `json:"auto_config_url,omitempty"`
	PointsAtPort    bool   `json:"points_at_port,omitempty"`
	PointsElsewhere bool   `json:"points_elsewhere,omitempty"`
	Blocker         string `json:"blocker,omitempty"`
	Backend         string `json:"backend,omitempty"`
}

// ProxySnapshot captures the pre-connect system proxy configuration so
// UnsetSystemProxy can restore it faithfully on disconnect. Platform-specific
// backends populate the fields relevant to their OS.
type ProxySnapshot struct {
	Backend   string `json:"backend,omitempty"`
	OwnedPort int    `json:"owned_port,omitempty"`

	// Windows WinINET fields.
	Server        string `json:"server,omitempty"`
	Override      string `json:"override,omitempty"`
	Enable        uint32 `json:"enable,omitempty"`
	AutoConfigURL string `json:"auto_config_url,omitempty"`
	AutoDetect    uint32 `json:"auto_detect,omitempty"`

	// macOS networksetup per-service snapshot.
	DarwinServices []DarwinServiceProxy `json:"darwin_services,omitempty"`

	// Linux desktop environment snapshot (GNOME gsettings / KDE kioslaverc).
	LinuxMode      string `json:"linux_mode,omitempty"`
	LinuxHTTPHost  string `json:"linux_http_host,omitempty"`
	LinuxHTTPPort  int    `json:"linux_http_port,omitempty"`
	LinuxHTTPSHost string `json:"linux_https_host,omitempty"`
	LinuxHTTPSPort int    `json:"linux_https_port,omitempty"`
	LinuxSocksHost string `json:"linux_socks_host,omitempty"`
	LinuxSocksPort int    `json:"linux_socks_port,omitempty"`
	LinuxIgnore    string `json:"linux_ignore,omitempty"`
}

// DarwinServiceProxy records the pre-connect proxy state of one macOS network
// service (e.g. "Wi-Fi", "Ethernet").
type DarwinServiceProxy struct {
	Service          string   `json:"service"`
	HTTPEnabled      bool     `json:"http_enabled"`
	HTTPServer       string   `json:"http_server,omitempty"`
	HTTPPort         int      `json:"http_port,omitempty"`
	HTTPAuth         bool     `json:"http_auth,omitempty"`
	HTTPSEnabled     bool     `json:"https_enabled"`
	HTTPSServer      string   `json:"https_server,omitempty"`
	HTTPSPort        int      `json:"https_port,omitempty"`
	HTTPSAuth        bool     `json:"https_auth,omitempty"`
	SocksEnabled     bool     `json:"socks_enabled"`
	SocksServer      string   `json:"socks_server,omitempty"`
	SocksPort        int      `json:"socks_port,omitempty"`
	SocksAuth        bool     `json:"socks_auth,omitempty"`
	BypassDomains    []string `json:"bypass_domains,omitempty"`
	AutoProxyEnabled bool     `json:"auto_proxy_enabled,omitempty"`
	DiscoveryEnabled bool     `json:"discovery_enabled,omitempty"`
}

// CurrentInfo returns the host platform metadata and capabilities.
func CurrentInfo() Info {
	appDir, _ := DefaultAppDir()
	coreDir := ""
	if appDir != "" {
		coreDir = DefaultCoreDir(appDir)
	}
	return Info{
		OS:                  runtime.GOOS,
		Arch:                runtime.GOARCH,
		AppDir:              appDir,
		CoreDir:             coreDir,
		SupportsSystemProxy: SupportsSystemProxy(),
		SupportsTUN:         SupportsTUN(),
		SupportsFirewall:    SupportsFirewall(),
		IsElevated:          IsElevated(),
	}
}

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/xhwarp/warp-client/internal/platform"
)

// DoctorCheck is one structured diagnostic row returned by RunDoctor.
type DoctorCheck struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// DoctorOptions configures what RunDoctor inspects.
type DoctorOptions struct {
	AppDir    string
	CoreDir   string
	MixedPort int
	APIAddr   string
	APISecret string
}

// RunDoctor executes cross-platform health checks (host capabilities, core
// binary, geo data, system proxy state, and controller reachability).
func RunDoctor(ctx context.Context, opts DoctorOptions) []DoctorCheck {
	info := platform.CurrentInfo()
	appDir := opts.AppDir
	if appDir == "" {
		appDir = info.AppDir
	}
	coreDir := opts.CoreDir
	if coreDir == "" && appDir != "" {
		coreDir = platform.DefaultCoreDir(appDir)
	}
	port := opts.MixedPort
	if port <= 0 {
		port = 7891
	}

	var checks []DoctorCheck

	checks = append(checks, DoctorCheck{
		ID:     "platform",
		Title:  "Platform capabilities",
		OK:     true,
		Detail: fmt.Sprintf("%s/%s (proxy=%v, tun=%v, elevated=%v)", info.OS, info.Arch, info.SupportsSystemProxy, info.SupportsTUN, info.IsElevated),
	})

	// Core binary check.
	binName := "mihomo"
	if runtime.GOOS == "windows" {
		binName = "mihomo.exe"
	}
	coreBin := filepath.Join(coreDir, binName)
	if st, err := os.Stat(coreBin); err == nil && !st.IsDir() {
		checks = append(checks, DoctorCheck{
			ID:     "core-binary",
			Title:  "Mihomo core binary",
			OK:     true,
			Detail: fmt.Sprintf("Found at %s (%.1f MB)", coreBin, float64(st.Size())/(1<<20)),
		})
	} else {
		checks = append(checks, DoctorCheck{
			ID:     "core-binary",
			Title:  "Mihomo core binary",
			OK:     false,
			Detail: fmt.Sprintf("Missing at %s", coreBin),
		})
	}

	// Geo data check.
	geosite := filepath.Join(coreDir, "geosite.dat")
	geoip := filepath.Join(coreDir, "geoip.metadb")
	_, errSite := os.Stat(geosite)
	_, errIP := os.Stat(geoip)
	if errSite == nil && errIP == nil {
		checks = append(checks, DoctorCheck{
			ID:     "geo-data",
			Title:  "GeoSite / GeoIP databases",
			OK:     true,
			Detail: "geosite.dat and geoip.metadb present",
		})
	} else {
		checks = append(checks, DoctorCheck{
			ID:     "geo-data",
			Title:  "GeoSite / GeoIP databases",
			OK:     false,
			Detail: fmt.Sprintf("Missing geo files in %s", coreDir),
		})
	}

	// System proxy check.
	pstate := platform.QueryProxyState(port)
	proxyDetail := fmt.Sprintf("backend=%s enabled=%v", pstate.Backend, pstate.Enabled)
	if pstate.Server != "" {
		proxyDetail += " server=" + pstate.Server
	}
	if pstate.Blocker != "" {
		proxyDetail += " blocker=" + pstate.Blocker
	}
	checks = append(checks, DoctorCheck{
		ID:     "system-proxy",
		Title:  "System proxy state",
		OK:     pstate.Blocker == "",
		Detail: proxyDetail,
	})

	// Controller API check (only if apiAddr provided).
	if opts.APIAddr != "" {
		alive := ControllerAlive(ctx, opts.APIAddr, opts.APISecret)
		detail := fmt.Sprintf("%s unreachable", opts.APIAddr)
		if alive {
			detail = fmt.Sprintf("%s responding", opts.APIAddr)
		}
		checks = append(checks, DoctorCheck{
			ID:     "controller-api",
			Title:  "Core controller API",
			OK:     alive,
			Detail: detail,
		})
	}

	return checks
}

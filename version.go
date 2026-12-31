package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// This client's own home. Everything the About page shows — the project page,
// the releases, the issue tracker, the notices and the licence — points here,
// so no card ever sends the user hunting through a local folder.
const (
	repoOwner = "Liwen1234-cyber"
	repoName  = "orbit"
	repoURL   = "https://github.com/" + repoOwner + "/" + repoName

	repoReleasesURL = repoURL + "/releases"
	repoIssuesURL   = repoURL + "/issues"
	repoNoticesURL  = repoURL + "/blob/main/THIRD_PARTY_NOTICES.md"
	repoLicenseURL  = repoURL + "/blob/main/LICENSE"
	// coreRepoURL is where the mihomo core comes from: the client downloads
	// its releases rather than building it, so this is the "core source" the
	// About card names instead of a path on this disk.
	coreRepoURL = "https://github.com/MetaCubeX/mihomo"
)

const (
	ghLatestURL        = "https://api.github.com/repos/" + repoOwner + "/" + repoName + "/releases/latest"
	ghReleasesWebURL   = repoURL + "/releases/latest"
	ghExpandedAssetURL = repoURL + "/releases/expanded_assets/"

	// Each lookup attempt has its own budget. A single shared deadline let a
	// hung api.github.com consume the whole window and starve the github.com
	// fallback — the exact case that fallback exists for.
	updateCheckAPITimeout = 2 * time.Second
	updateCheckWebTimeout = 3 * time.Second
	updateCacheTTL        = 6 * time.Hour
	updateCacheName       = "orbit-latest-version"
)

// Set through -ldflags "-X main.version=" from the git tag; see VERSIONING.md.
var version = "dev"

// windowsGUIBuild is "1" only in the -H windowsgui build (pack.ps1 injects
// it). The UAC proxy helper may only run from that build: relaunching a
// console binary elevated would flash a terminal window on screen.
var windowsGUIBuild = "0"

// buildStamp is the packaging time ("20261029-2252"), injected by pack.ps1.
// Several builds can share one version number while a release is being
// prepared, and "which build am I running" then becomes a real question — the
// About page shows this next to the version so it can be answered at a glance.
var buildStamp = ""

func runVersionCmd(context.Context, options) error {
	fmt.Println(resolveVersion())
	return nil
}

// versionWithBuild is what the About page shows: the version, plus the build
// stamp when the binary was packaged by pack.ps1.
func versionWithBuild() string {
	v := shortVersion()
	if buildStamp == "" {
		return v
	}
	return v + " · " + buildStamp
}

func resolveVersion() string {
	if version != "dev" {
		return version
	}
	// "go install ...@latest" embeds the module version; a plain "go build" gives "(devel)".
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return version
}

func noticeUpdate(ctx context.Context) {
	cur := resolveVersion()
	latest := latestVersion(ctx)
	if !newerVersion(latest, cur) {
		return
	}
	writeUpdateBanner(os.Stderr, newConStyles(consoleRenderer(os.Stderr)), cur, latest)
}

func writeUpdateBanner(w io.Writer, st conStyles, cur, latest string) {
	line := st.warn.Bold(true).Render("Update available") +
		st.dim.Render(": "+cur+" → ") + st.accent.Bold(true).Render(latest)
	fmt.Fprintln(w, st.box.Render(line))
	fmt.Fprintln(w)
}

// An empty answer means "unknown" - the caller stays quiet rather than failing a
// scan over a version check.
func latestVersion(ctx context.Context) string {
	path := updateCachePath()
	if v, ok := readVersionCache(path, updateCacheTTL); ok {
		return v
	}
	v, _ := fetchLatestVersion(ctx)
	// Cached even when the fetch failed: on a network where GitHub is blocked
	// every run would otherwise pay the timeout.
	writeVersionCache(path, v)
	return v
}

// In the temp dir rather than os.UserCacheDir(): on OpenWrt that is /root/.cache
// on the flash overlay, and this file is disposable. The uid keeps a shared /tmp
// from letting the first user own it and every other one silently fail to write.
func updateCachePath() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", updateCacheName, os.Getuid()))
}

func readVersionCache(path string, ttl time.Duration) (string, bool) {
	if path == "" || ttl <= 0 {
		return "", false
	}
	fi, err := os.Stat(path)
	if err != nil || time.Since(fi.ModTime()) > ttl {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(data)), true
}

func writeVersionCache(path, version string) {
	if path == "" {
		return
	}
	os.WriteFile(path, []byte(version+"\n"), 0644)
}

// fetchLatestVersion returns the newest release tag and whether the answer came
// from GitHub at all. It tries the REST API first, and falls back to the
// github.com /releases/latest redirect when the API returns 403/429 (common on
// shared WARP/VPN exit IPs where the 60/hr IP quota is exhausted) or errors out.
func fetchLatestVersion(ctx context.Context) (version string, answered bool) {
	apiCtx, cancelAPI := context.WithTimeout(ctx, updateCheckAPITimeout)
	defer cancelAPI()

	req, err := http.NewRequestWithContext(apiCtx, http.MethodGet, ghLatestURL, nil)
	if err == nil {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", appName+"/"+resolveVersion())
		if resp, err := http.DefaultClient.Do(req); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				// The repository answered: it simply has no releases yet.
				return "", true
			}
			if resp.StatusCode == http.StatusOK {
				var r struct {
					Tag string `json:"tag_name"`
				}
				if json.NewDecoder(resp.Body).Decode(&r) == nil {
					return strings.TrimPrefix(strings.TrimSpace(r.Tag), "v"), true
				}
				return "", true
			}
		}
	}
	webCtx, cancelWeb := context.WithTimeout(ctx, updateCheckWebTimeout)
	defer cancelWeb()
	return fetchLatestVersionFromWeb(webCtx)
}

// fetchLatestVersionFromWeb follows the non-rate-limited HTML redirect at
// github.com/<owner>/<repo>/releases/latest to read the newest tag name.
func fetchLatestVersionFromWeb(ctx context.Context) (version string, answered bool) {
	tag, noRel, err := fetchLatestReleaseTagFromWeb(ctx)
	if err != nil {
		return "", false
	}
	if noRel {
		return "", true
	}
	return strings.TrimPrefix(tag, "v"), true
}

func newerVersion(latest, current string) bool {
	l, ok := parseSemver(latest)
	if !ok {
		return false
	}
	c, ok := parseSemver(current)
	if !ok {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// parseSemver accepts "1", "1.0" and "1.0.0" alike: this client's releases are
// numbered "XEHN 1.0" style, and requiring three parts would silently disable
// the update notice for every build named that way.
func parseSemver(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	if len(parts) == 0 || len(parts) > len(out) {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

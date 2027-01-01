// Package updater is the single cross-platform release-check, download, mirror
// fallback, and SHA-256 verification engine shared by Windows, macOS, and Linux.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	RepoOwner             = "Liwen1234-cyber"
	RepoName              = "orbit"
	RepoURL               = "https://github.com/" + RepoOwner + "/" + RepoName
	ReleasesURL           = RepoURL + "/releases"
	LatestAPIURL          = "https://api.github.com/repos/" + RepoOwner + "/" + RepoName + "/releases/latest"
	LatestWebURL          = RepoURL + "/releases/latest"
	ExpandedAssetsBaseURL = RepoURL + "/releases/expanded_assets/"

	DefaultAPITimeout      = 8 * time.Second
	DefaultWebTimeout      = 12 * time.Second
	DefaultDownloadTimeout = 10 * time.Minute
	DefaultSumsTimeout     = 20 * time.Second
)

// ErrNoReleases indicates GitHub responded cleanly but the repository has no
// published releases yet.
var ErrNoReleases = errors.New("updater: no releases published")

// DownloadMirrors lists direct GitHub first, then optional proxy mirrors tried
// only when direct access fails or stalls. A mirror is only a transport, never
// a trust anchor: SHA256SUMS.txt is always fetched from GitHub directly.
var DownloadMirrors = []string{"", "https://ghfast.top/"}

// Asset represents one downloadable file attached to a GitHub Release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// Release represents a GitHub Release returned by the API or web fallback.
type Release struct {
	Tag     string  `json:"tag_name"`
	HTMLURL string  `json:"html_url,omitempty"`
	Body    string  `json:"body,omitempty"`
	Assets  []Asset `json:"assets"`
}

// Version returns the release tag without its leading "v".
func (r *Release) Version() string {
	if r == nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(r.Tag), "v")
}

// CheckResult is the platform-neutral JSON response for an update check.
type CheckResult struct {
	Status         string   `json:"status"` // "up_to_date", "available", "no_releases", "unreachable"
	CurrentVersion string   `json:"current_version"`
	LatestVersion  string   `json:"latest_version,omitempty"`
	Release        *Release `json:"release,omitempty"`
	Asset          *Asset   `json:"asset,omitempty"`
	SHA256URL      string   `json:"sha256_url,omitempty"`
	Error          string   `json:"error,omitempty"`
}

// DownloadResult is the platform-neutral JSON response for a downloaded update.
type DownloadResult struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Verified  bool   `json:"verified"`
	ViaMirror bool   `json:"via_mirror"`
}

// CheckForUpdates checks GitHub (API first, then non-rate-limited web fallback)
// and picks the release asset matching goos/goarch.
func CheckForUpdates(ctx context.Context, currentVersion, goos, goarch, userAgent string) CheckResult {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if userAgent == "" {
		userAgent = "Orbit/" + currentVersion
	}
	rel, err := FetchLatestRelease(ctx, userAgent)
	if err != nil {
		if errors.Is(err, ErrNoReleases) {
			return CheckResult{Status: "no_releases", CurrentVersion: currentVersion}
		}
		return CheckResult{
			Status:         "unreachable",
			CurrentVersion: currentVersion,
			Error:          err.Error(),
		}
	}
	latest := rel.Version()
	if latest == "" {
		return CheckResult{Status: "no_releases", CurrentVersion: currentVersion}
	}
	if !IsNewerVersion(latest, currentVersion) {
		return CheckResult{
			Status:         "up_to_date",
			CurrentVersion: currentVersion,
			LatestVersion:  latest,
		}
	}
	res := CheckResult{
		Status:         "available",
		CurrentVersion: currentVersion,
		LatestVersion:  latest,
		Release:        rel,
	}
	if asset, ok := PickAsset(rel, goos, goarch); ok {
		a := asset
		res.Asset = &a
	}
	if sums, ok := FindSHA256Sums(rel); ok {
		res.SHA256URL = sums.URL
	}
	return res
}

// FetchLatestRelease queries the GitHub REST API first, then falls back to the
// non-rate-limited web redirect + expanded_assets HTML when the API fails or
// returns 403/429.
func FetchLatestRelease(ctx context.Context, userAgent string) (*Release, error) {
	if userAgent == "" {
		userAgent = "Orbit/dev"
	}
	apiCtx, cancelAPI := context.WithTimeout(ctx, DefaultAPITimeout)
	defer cancelAPI()

	var apiErr error
	req, err := http.NewRequestWithContext(apiCtx, http.MethodGet, LatestAPIURL, nil)
	if err == nil {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", userAgent)
		if resp, err := http.DefaultClient.Do(req); err != nil {
			apiErr = err
		} else {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				return nil, ErrNoReleases
			}
			if resp.StatusCode == http.StatusOK {
				var rel Release
				if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
					apiErr = err
				} else if rel.Tag == "" {
					apiErr = ErrNoReleases
				} else {
					return &rel, nil
				}
			} else {
				apiErr = fmt.Errorf("发布页返回 HTTP %d", resp.StatusCode)
			}
		}
	} else {
		apiErr = err
	}

	webCtx, cancelWeb := context.WithTimeout(ctx, DefaultWebTimeout)
	defer cancelWeb()
	if rel, err := FetchLatestReleaseFromWeb(webCtx, userAgent); err == nil {
		return rel, nil
	} else if errors.Is(err, ErrNoReleases) {
		return nil, ErrNoReleases
	} else if apiErr != nil {
		return nil, apiErr
	} else {
		return nil, err
	}
}

// FetchLatestReleaseTagFromWeb resolves the latest tag via the /releases/latest
// HTTP redirect without consuming GitHub REST API quota.
func FetchLatestReleaseTagFromWeb(ctx context.Context, userAgent string) (tag string, noReleases bool, err error) {
	client := &http.Client{
		Transport: http.DefaultTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, LatestWebURL, nil)
	if err != nil {
		return "", false, err
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return "", true, nil
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", false, fmt.Errorf("releases redirect returned HTTP %d", resp.StatusCode)
	}
	if tag, ok := ParseReleaseTagFromURL(loc); ok {
		return tag, false, nil
	}
	if strings.HasSuffix(strings.TrimRight(loc, "/"), "/releases") {
		return "", true, nil
	}
	return "", false, fmt.Errorf("unexpected releases redirect: %s", loc)
}

// ParseReleaseTagFromURL extracts the tag from a GitHub /releases/tag/<tag> URL.
func ParseReleaseTagFromURL(raw string) (string, bool) {
	const marker = "/releases/tag/"
	idx := strings.Index(raw, marker)
	if idx < 0 {
		return "", false
	}
	tag := raw[idx+len(marker):]
	if q := strings.IndexAny(tag, "?#/"); q >= 0 {
		tag = tag[:q]
	}
	if decoded, err := url.PathUnescape(tag); err == nil {
		tag = decoded
	}
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "", false
	}
	return tag, true
}

var expandedAssetHrefRe = regexp.MustCompile(`href="(/[^"]+/releases/download/[^"]+)"`)

// ParseExpandedAssetsHTML extracts release assets from GitHub's expanded_assets HTML fragment.
func ParseExpandedAssetsHTML(body string) []Asset {
	matches := expandedAssetHrefRe.FindAllStringSubmatch(body, -1)
	seen := make(map[string]bool, len(matches))
	assets := make([]Asset, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		href := m[1]
		if seen[href] {
			continue
		}
		seen[href] = true
		name := path.Base(href)
		if decoded, err := url.PathUnescape(name); err == nil {
			name = decoded
		}
		assets = append(assets, Asset{
			Name: name,
			URL:  "https://github.com" + href,
		})
	}
	return assets
}

// FetchLatestReleaseFromWeb fetches the latest release tag and its assets via
// github.com HTML endpoints (no API rate limit).
func FetchLatestReleaseFromWeb(ctx context.Context, userAgent string) (*Release, error) {
	tag, noRel, err := FetchLatestReleaseTagFromWeb(ctx, userAgent)
	if err != nil {
		return nil, err
	}
	if noRel || tag == "" {
		return nil, ErrNoReleases
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ExpandedAssetsBaseURL+url.PathEscape(tag), nil)
	if err != nil {
		return nil, err
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("expanded_assets returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	return &Release{
		Tag:     tag,
		HTMLURL: RepoURL + "/releases/tag/" + url.PathEscape(tag),
		Assets:  ParseExpandedAssetsHTML(string(data)),
	}, nil
}

// PickAsset selects the downloadable archive matching goos (and optionally goarch).
func PickAsset(rel *Release, goos, goarch string) (Asset, bool) {
	if rel == nil {
		return Asset{}, false
	}
	var fallback Asset
	hasFallback := false
	for _, a := range rel.Assets {
		name := strings.ToLower(a.Name)
		isArchive := strings.HasSuffix(name, ".zip") || (goos == "linux" && strings.HasSuffix(name, ".tar.gz"))
		if !isArchive {
			continue
		}
		switch goos {
		case "windows":
			if !strings.HasSuffix(name, ".zip") {
				continue
			}
			if strings.Contains(name, "windows") {
				if goarch == "" || strings.Contains(name, goarch) || !strings.Contains(name, "arm64") {
					return a, true
				}
				if !hasFallback {
					fallback = a
					hasFallback = true
				}
				continue
			}
			if !hasFallback &&
				!strings.Contains(name, "macos") &&
				!strings.Contains(name, "darwin") &&
				!strings.Contains(name, "linux") &&
				!strings.Contains(name, "android") {
				fallback = a
				hasFallback = true
			}
		case "darwin":
			if !strings.HasSuffix(name, ".zip") {
				continue
			}
			if strings.Contains(name, "macos") || strings.Contains(name, "darwin") {
				if strings.Contains(name, "universal") || (goarch != "" && strings.Contains(name, goarch)) {
					return a, true
				}
				if !hasFallback {
					fallback = a
					hasFallback = true
				}
			}
		case "linux":
			if strings.Contains(name, "linux") {
				if goarch == "" || strings.Contains(name, goarch) {
					return a, true
				}
				if !hasFallback {
					fallback = a
					hasFallback = true
				}
			}
		default:
			if strings.Contains(name, goos) {
				return a, true
			}
		}
	}
	return fallback, hasFallback
}

// FindSHA256Sums locates the SHA256SUMS.txt asset in a release.
func FindSHA256Sums(rel *Release) (Asset, bool) {
	if rel == nil {
		return Asset{}, false
	}
	for _, a := range rel.Assets {
		if strings.EqualFold(a.Name, "SHA256SUMS.txt") {
			return a, true
		}
	}
	return Asset{}, false
}

// ParseSHA256Sums extracts the expected 64-hex-char SHA-256 digest for assetName.
func ParseSHA256Sums(text, assetName string) (string, bool) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		if strings.EqualFold(name, assetName) && len(sum) == 64 {
			return sum, true
		}
	}
	return "", false
}

// MirrorURLs returns candidate download URLs with direct GitHub first and
// configured mirrors as fallbacks for https://github.com/ URLs.
func MirrorURLs(rawURL string) []string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}
	out := make([]string, 0, len(DownloadMirrors))
	for _, prefix := range DownloadMirrors {
		if prefix == "" {
			out = append(out, rawURL)
			continue
		}
		if strings.HasPrefix(rawURL, "https://github.com/") {
			out = append(out, prefix+rawURL)
		}
	}
	return out
}

// MirrorPrefixFor returns the mirror prefix of rawURL, or "" if direct.
func MirrorPrefixFor(rawURL string) string {
	for _, prefix := range DownloadMirrors {
		if prefix != "" && strings.HasPrefix(rawURL, prefix) {
			return prefix
		}
	}
	return ""
}

// RequireMirrorChecksum refuses an unverified archive downloaded via a third-party mirror.
func RequireMirrorChecksum(viaMirror, verified bool) error {
	if viaMirror && !verified {
		return fmt.Errorf("更新包来自镜像，但无法从 GitHub 直接取得 SHA256SUMS.txt 校验，已拒绝安装")
	}
	return nil
}

// FetchBytes downloads rawURL trying direct GitHub first and mirrors on failure.
func FetchBytes(ctx context.Context, rawURL, userAgent string) (data []byte, viaMirror bool, err error) {
	urls := MirrorURLs(rawURL)
	if len(urls) == 0 {
		return nil, false, fmt.Errorf("更新包地址为空")
	}
	var lastErr error
	for _, u := range urls {
		b, fetchErr := fetchOne(ctx, u, userAgent)
		if fetchErr == nil {
			return b, MirrorPrefixFor(u) != "", nil
		}
		lastErr = fetchErr
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
	}
	return nil, false, lastErr
}

func fetchOne(ctx context.Context, rawURL, userAgent string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, DefaultDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 512<<20))
}

// VerifySHA256 fetches SHA256SUMS.txt directly from GitHub (never via a mirror)
// and validates data against the expected digest for assetName.
func VerifySHA256(ctx context.Context, sumsURL, assetName string, data []byte, userAgent string, logf func(string)) (verified bool, actualHex string, err error) {
	sum := sha256.Sum256(data)
	actualHex = hex.EncodeToString(sum[:])
	if sumsURL == "" {
		return false, actualHex, nil
	}
	if logf == nil {
		logf = func(string) {}
	}
	cctx, cancel := context.WithTimeout(ctx, DefaultSumsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, sumsURL, nil)
	if err != nil {
		return false, actualHex, nil
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logf("无法从 GitHub 获取 SHA256SUMS.txt，跳过校验")
		return false, actualHex, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		logf("无法从 GitHub 获取 SHA256SUMS.txt，跳过校验")
		return false, actualHex, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || len(body) == 0 {
		logf("无法从 GitHub 获取 SHA256SUMS.txt，跳过校验")
		return false, actualHex, nil
	}
	expected, ok := ParseSHA256Sums(string(body), assetName)
	if !ok {
		return false, actualHex, nil
	}
	if actualHex != expected {
		return false, actualHex, fmt.Errorf("更新包 SHA-256 校验失败（期望 %s，实际 %s）", expected[:12], actualHex[:12])
	}
	logf("SHA-256 校验通过")
	return true, actualHex, nil
}

// DownloadAndVerify downloads an update asset, verifies SHA-256 against GitHub's
// direct SHA256SUMS.txt, enforces the mirror checksum rule, and writes the
// verified bytes to destPath.
func DownloadAndVerify(ctx context.Context, assetURL, assetName, sumsURL, destPath, userAgent string, logf func(string)) (DownloadResult, error) {
	data, viaMirror, err := FetchBytes(ctx, assetURL, userAgent)
	if err != nil {
		return DownloadResult{}, err
	}
	verified, digest, err := VerifySHA256(ctx, sumsURL, assetName, data, userAgent, logf)
	if err != nil {
		return DownloadResult{}, err
	}
	if err := RequireMirrorChecksum(viaMirror, verified); err != nil {
		return DownloadResult{}, err
	}
	if destPath == "" {
		f, err := os.CreateTemp("", "orbit-update-*"+filepath.Ext(assetName))
		if err != nil {
			return DownloadResult{}, err
		}
		destPath = f.Name()
		f.Close()
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return DownloadResult{}, err
	}
	if err := os.WriteFile(destPath, data, 0o644); err != nil {
		return DownloadResult{}, err
	}
	return DownloadResult{
		Path:      destPath,
		Size:      int64(len(data)),
		SHA256:    digest,
		Verified:  verified,
		ViaMirror: viaMirror,
	}, nil
}

// IsNewerVersion reports whether candidate is a strictly newer semantic version
// than current. Dev or unparseable current versions return false so local builds
// do not nag.
func IsNewerVersion(candidate, current string) bool {
	cNums, okC := parseSemver(candidate)
	curNums, okCur := parseSemver(current)
	if !okC || !okCur {
		return false
	}
	n := len(cNums)
	if len(curNums) > n {
		n = len(curNums)
	}
	for i := 0; i < n; i++ {
		var a, b int
		if i < len(cNums) {
			a = cNums[i]
		}
		if i < len(curNums) {
			b = curNums[i]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

func parseSemver(raw string) ([]int, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		nums = append(nums, n)
	}
	return nums, len(nums) > 0
}

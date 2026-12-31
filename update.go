package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Self-update: check, download the release ZIP, pull orbit.exe out of it, and
// swap it in. The swap is a rename dance — Windows refuses to overwrite a
// running image but happily renames one — so the new binary can be put in place
// while this process is still alive, and the restart happens after it exits.
const (
	ghReleaseURL   = "https://api.github.com/repos/" + repoOwner + "/" + repoName + "/releases/latest"
	updateTimeout  = 10 * time.Minute
	updateMinBytes = 8 << 20 // a real orbit.exe is ~20 MB; anything smaller is an error page
	// Each release lookup attempt has its own budget: a hung api.github.com
	// must not consume the time the github.com fallback needs.
	releaseAPITimeout = 8 * time.Second
	releaseWebTimeout = 12 * time.Second
)

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type releaseInfo struct {
	Tag    string         `json:"tag_name"`
	Assets []releaseAsset `json:"assets"`
}

// Version is the tag without its leading v, which is what the version
// comparison speaks.
func (r *releaseInfo) Version() string { return strings.TrimPrefix(r.Tag, "v") }

// fetchLatestRelease reads the release the updater would install. It tries the
// GitHub REST API first, and falls back to the non-rate-limited web redirect +
// expanded_assets HTML when the API returns 403/429 (common on shared VPN/WARP
// exit IPs) or fails transiently.
func fetchLatestRelease(ctx context.Context) (*releaseInfo, error) {
	apiCtx, cancelAPI := context.WithTimeout(ctx, releaseAPITimeout)
	defer cancelAPI()

	var apiErr error
	req, err := http.NewRequestWithContext(apiCtx, http.MethodGet, ghReleaseURL, nil)
	if err == nil {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", appName+"/"+resolveVersion())
		if resp, err := http.DefaultClient.Do(req); err != nil {
			apiErr = err
		} else {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var rel releaseInfo
				if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
					apiErr = err
				} else if rel.Tag == "" {
					apiErr = fmt.Errorf("发布页没有返回版本号")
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

	webCtx, cancelWeb := context.WithTimeout(ctx, releaseWebTimeout)
	defer cancelWeb()
	if rel, err := fetchLatestReleaseFromWeb(webCtx); err == nil {
		return rel, nil
	} else if apiErr != nil {
		return nil, apiErr
	} else {
		return nil, err
	}
}

func fetchLatestReleaseTagFromWeb(ctx context.Context) (tag string, noReleases bool, err error) {
	client := &http.Client{
		Transport: http.DefaultTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ghReleasesWebURL, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("User-Agent", appName+"/"+resolveVersion())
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
	if tag, ok := parseReleaseTagFromURL(loc); ok {
		return tag, false, nil
	}
	// GitHub redirects /releases/latest -> /releases when no release exists yet.
	if strings.HasSuffix(strings.TrimRight(loc, "/"), "/releases") {
		return "", true, nil
	}
	return "", false, fmt.Errorf("unexpected releases redirect: %s", loc)
}

func parseReleaseTagFromURL(raw string) (string, bool) {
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

func parseExpandedAssetsHTML(body string) []releaseAsset {
	matches := expandedAssetHrefRe.FindAllStringSubmatch(body, -1)
	seen := make(map[string]bool, len(matches))
	assets := make([]releaseAsset, 0, len(matches))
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
		assets = append(assets, releaseAsset{
			Name: name,
			URL:  "https://github.com" + href,
		})
	}
	return assets
}

func fetchLatestReleaseFromWeb(ctx context.Context) (*releaseInfo, error) {
	tag, noRel, err := fetchLatestReleaseTagFromWeb(ctx)
	if err != nil {
		return nil, err
	}
	if noRel || tag == "" {
		return nil, fmt.Errorf("发布页还没有 Release")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ghExpandedAssetURL+url.PathEscape(tag), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", appName+"/"+resolveVersion())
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
	return &releaseInfo{
		Tag:    tag,
		Assets: parseExpandedAssetsHTML(string(data)),
	}, nil
}

// updateAsset picks the portable ZIP for the current OS out of a release.
func updateAsset(rel *releaseInfo) (releaseAsset, bool) {
	return updateAssetFor(rel, runtime.GOOS)
}

// updateAssetFor picks the portable ZIP matching goos. Releases carry both
// macOS and Windows archives, so grabbing the first ".zip" would download the
// wrong platform package.
func updateAssetFor(rel *releaseInfo, goos string) (releaseAsset, bool) {
	if rel == nil {
		return releaseAsset{}, false
	}
	var fallback releaseAsset
	hasFallback := false
	for _, a := range rel.Assets {
		name := strings.ToLower(a.Name)
		if !strings.HasSuffix(name, ".zip") {
			continue
		}
		switch goos {
		case "windows":
			if strings.Contains(name, "windows") {
				return a, true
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
			if strings.Contains(name, "macos") || strings.Contains(name, "darwin") {
				return a, true
			}
		default:
			if strings.Contains(name, goos) {
				return a, true
			}
		}
	}
	return fallback, hasFallback
}

// findSHA256Sums returns the SHA256SUMS.txt asset if the release publishes one.
func findSHA256Sums(rel *releaseInfo) (releaseAsset, bool) {
	if rel == nil {
		return releaseAsset{}, false
	}
	for _, a := range rel.Assets {
		if strings.EqualFold(a.Name, "SHA256SUMS.txt") {
			return a, true
		}
	}
	return releaseAsset{}, false
}

func parseSHA256Sums(text, assetName string) (string, bool) {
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

// updateDownloadMirrors lists direct GitHub first, then optional proxy mirrors
// tried only when the direct download fails (e.g. blocked or slow network).
// A mirror is only a transport, never a trust anchor: SHA256SUMS.txt is fetched
// from GitHub directly, and a mirror-served archive is refused when it cannot
// be verified against those sums.
var updateDownloadMirrors = []string{"", "https://ghfast.top/"}

func updateMirrorURLs(rawURL string) []string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}
	out := make([]string, 0, len(updateDownloadMirrors))
	for _, prefix := range updateDownloadMirrors {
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

// mirrorPrefixFor reports the mirror prefix a URL was served through, or ""
// when it is the direct GitHub address.
func mirrorPrefixFor(rawURL string) string {
	for _, prefix := range updateDownloadMirrors {
		if prefix != "" && strings.HasPrefix(rawURL, prefix) {
			return prefix
		}
	}
	return ""
}

// requireMirrorChecksum refuses a mirror-served archive that could not be
// verified against GitHub's own SHA256SUMS.txt: the same third-party mirror
// could otherwise serve both the archive and a matching checksum file.
func requireMirrorChecksum(viaMirror, verified bool) error {
	if viaMirror && !verified {
		return fmt.Errorf("更新包来自镜像，但无法从 GitHub 直接取得 SHA256SUMS.txt 校验，已拒绝安装")
	}
	return nil
}

// verifyAssetSHA256 checks data against the release's SHA256SUMS.txt. The sums
// are fetched from GitHub directly, never through a mirror: a checksum served
// by the same mirror as the archive would only prove the mirror is
// self-consistent. It reports whether verification actually happened.
func verifyAssetSHA256(ctx context.Context, rel *releaseInfo, assetName string, data []byte, logf func(string)) (bool, error) {
	sumsAsset, ok := findSHA256Sums(rel)
	if !ok {
		return false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, sumsAsset.URL, nil)
	if err != nil {
		return false, nil
	}
	req.Header.Set("User-Agent", appName+"/"+resolveVersion())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logf("无法从 GitHub 获取 SHA256SUMS.txt，跳过校验")
		return false, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		logf("无法从 GitHub 获取 SHA256SUMS.txt，跳过校验")
		return false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || len(body) == 0 {
		logf("无法从 GitHub 获取 SHA256SUMS.txt，跳过校验")
		return false, nil
	}
	expected, ok := parseSHA256Sums(string(body), assetName)
	if !ok {
		return false, nil
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if actual != expected {
		return false, fmt.Errorf("更新包 SHA-256 校验失败（期望 %s，实际 %s）", expected[:12], actual[:12])
	}
	logf("SHA-256 校验通过")
	return true, nil
}

// downloadUpdate fetches the release archive and leaves the new program next to
// the running one as <exe>.new. Nothing is replaced yet: the caller swaps the
// files once the transfer is proven good.
func downloadUpdate(ctx context.Context, rel *releaseInfo, logf func(string)) (string, error) {
	if logf == nil {
		logf = func(string) {}
	}
	asset, ok := updateAsset(rel)
	if !ok {
		return "", fmt.Errorf("该版本没有可下载的 zip")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	staged := exe + ".new"

	// The web fallback cannot report an asset size, so omit it rather than
	// announcing a misleading "0.0 MB".
	sizeNote := ""
	if asset.Size > 0 {
		sizeNote = fmt.Sprintf("（%.1f MB）", float64(asset.Size)/(1<<20))
	}
	logf(fmt.Sprintf("下载 %s%s…", asset.Name, sizeNote))
	data, viaMirror, err := fetchUpdateZip(ctx, asset.URL)
	if err != nil {
		return "", err
	}
	logf(fmt.Sprintf("下载完成（%.1f MB），校验中…", float64(len(data))/(1<<20)))

	verified, err := verifyAssetSHA256(ctx, rel, asset.Name, data, logf)
	if err != nil {
		return "", err
	}
	if err := requireMirrorChecksum(viaMirror, verified); err != nil {
		return "", err
	}

	bin, err := extractExe(data)
	if err != nil {
		return "", err
	}
	if len(bin) < updateMinBytes {
		return "", fmt.Errorf("更新包里的程序大小异常（%d 字节）", len(bin))
	}
	// A PE image starts with "MZ"; anything else means we grabbed an error page
	// or the archive layout changed, and installing it would brick the client.
	if bin[0] != 'M' || bin[1] != 'Z' {
		return "", fmt.Errorf("更新包里的程序不是有效的 exe")
	}
	if err := os.WriteFile(staged, bin, 0o755); err != nil {
		return "", err
	}
	logf(fmt.Sprintf("已就绪：%s", filepath.Base(staged)))
	return staged, nil
}

func fetchUpdateZip(ctx context.Context, rawURL string) ([]byte, bool, error) {
	urls := updateMirrorURLs(rawURL)
	if len(urls) == 0 {
		return nil, false, fmt.Errorf("更新包地址为空")
	}
	var lastErr error
	for _, u := range urls {
		data, err := fetchOneUpdateZip(ctx, u)
		if err == nil {
			return data, mirrorPrefixFor(u) != "", nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
	}
	return nil, false, lastErr
}

func fetchOneUpdateZip(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", appName+"/"+resolveVersion())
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

// extractExe pulls orbit.exe out of the release archive, wherever the packaging
// put it (today: Orbit/orbit.exe).
func extractExe(data []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("更新包无法解析：%w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := strings.ToLower(filepath.Base(f.Name))
		if base != "orbit.exe" && base != "xehn.exe" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, 128<<20))
	}
	return nil, fmt.Errorf("更新包里没有 orbit.exe")
}

// applyUpdate swaps the staged program in. The running image is renamed first
// (allowed), then the staged file takes its place; a failure rolls the rename
// back so the install never ends up with no program at all.
func applyUpdate(exe string) error {
	backup := exe + ".old"
	_ = os.Remove(backup)
	if err := os.Rename(exe, backup); err != nil {
		return fmt.Errorf("无法替换程序（可能被其它实例占用）：%w", err)
	}
	if err := os.Rename(exe+".new", exe); err != nil {
		_ = os.Rename(backup, exe)
		return fmt.Errorf("无法写入新程序：%w", err)
	}
	return nil
}

// cleanupUpdateLeftovers runs at startup: a staged file means an earlier update
// never completed, and a backup means the swap succeeded — the new binary is
// running, so the old one can go.
func cleanupUpdateLeftovers(exe string) {
	_ = os.Remove(exe + ".new")
	_ = os.Remove(exe + ".old")
}

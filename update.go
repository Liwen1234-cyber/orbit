package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/xhwarp/warp-client/internal/updater"
)

// Self-update: release discovery, mirror fallback, and SHA-256 verification
// live in internal/updater (shared by Windows, macOS, and Linux). This file
// keeps only thin aliases for root callers and the Windows portable-EXE
// extraction / rename-swap install step.
const updateMinBytes = 8 << 20 // a real orbit.exe is ~20 MB; anything smaller is an error page

type releaseAsset = updater.Asset
type releaseInfo = updater.Release

func updaterUserAgent() string { return appName + "/" + resolveVersion() }

func fetchLatestRelease(ctx context.Context) (*releaseInfo, error) {
	return updater.FetchLatestRelease(ctx, updaterUserAgent())
}

func fetchLatestReleaseTagFromWeb(ctx context.Context) (string, bool, error) {
	return updater.FetchLatestReleaseTagFromWeb(ctx, updaterUserAgent())
}

func parseReleaseTagFromURL(raw string) (string, bool) {
	return updater.ParseReleaseTagFromURL(raw)
}

func parseExpandedAssetsHTML(body string) []releaseAsset {
	return updater.ParseExpandedAssetsHTML(body)
}

func updateAsset(rel *releaseInfo) (releaseAsset, bool) {
	return updater.PickAsset(rel, runtime.GOOS, runtime.GOARCH)
}

func updateAssetFor(rel *releaseInfo, goos string) (releaseAsset, bool) {
	return updater.PickAsset(rel, goos, "")
}

func findSHA256Sums(rel *releaseInfo) (releaseAsset, bool) {
	return updater.FindSHA256Sums(rel)
}

func parseSHA256Sums(text, assetName string) (string, bool) {
	return updater.ParseSHA256Sums(text, assetName)
}

func updateMirrorURLs(rawURL string) []string {
	return updater.MirrorURLs(rawURL)
}

func mirrorPrefixFor(rawURL string) string {
	return updater.MirrorPrefixFor(rawURL)
}

func requireMirrorChecksum(viaMirror, verified bool) error {
	return updater.RequireMirrorChecksum(viaMirror, verified)
}

// downloadUpdate fetches the release archive via internal/updater, verifies its
// SHA-256 digest, extracts orbit.exe, and stages it next to the running binary
// as <exe>.new.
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

	sizeNote := ""
	if asset.Size > 0 {
		sizeNote = fmt.Sprintf("（%.1f MB）", float64(asset.Size)/(1<<20))
	}
	logf(fmt.Sprintf("下载 %s%s…", asset.Name, sizeNote))
	data, viaMirror, err := updater.FetchBytes(ctx, asset.URL, updaterUserAgent())
	if err != nil {
		return "", err
	}
	logf(fmt.Sprintf("下载完成（%.1f MB），校验中…", float64(len(data))/(1<<20)))

	sumsURL := ""
	if sums, ok := updater.FindSHA256Sums(rel); ok {
		sumsURL = sums.URL
	}
	verified, _, err := updater.VerifySHA256(ctx, sumsURL, asset.Name, data, updaterUserAgent(), logf)
	if err != nil {
		return "", err
	}
	if err := updater.RequireMirrorChecksum(viaMirror, verified); err != nil {
		return "", err
	}

	bin, err := extractExe(data)
	if err != nil {
		return "", err
	}
	if len(bin) < updateMinBytes {
		return "", fmt.Errorf("更新包里的程序大小异常（%d 字节）", len(bin))
	}
	if bin[0] != 'M' || bin[1] != 'Z' {
		return "", fmt.Errorf("更新包里的程序不是有效的 exe")
	}
	if err := os.WriteFile(staged, bin, 0o755); err != nil {
		return "", err
	}
	logf(fmt.Sprintf("已就绪：%s", filepath.Base(staged)))
	return staged, nil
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

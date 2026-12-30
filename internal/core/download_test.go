package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.19.34", "1.19.33", 1},
		{"1.19.33", "v1.19.33", 0},
		{"1.19.9", "1.19.10", -1},
		{"v1.20", "1.19.99", 1},
		{"", "1.19.33", -1},
		{"1.19.33", "", 1},
	}
	for _, tc := range cases {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestExecutableMagicMatches(t *testing.T) {
	tests := []struct {
		goos  string
		magic []byte
		want  bool
	}{
		{"windows", []byte{'M', 'Z', 0, 0}, true},
		{"windows", []byte{0x7f, 'E', 'L', 'F'}, false},
		{"linux", []byte{0x7f, 'E', 'L', 'F'}, true},
		{"linux", []byte{0xcf, 0xfa, 0xed, 0xfe}, false},
		{"darwin", []byte{0xcf, 0xfa, 0xed, 0xfe}, true}, // arm64/amd64 thin Mach-O
		{"darwin", []byte{0xfe, 0xed, 0xfa, 0xcf}, true}, // big-endian Mach-O magic
		{"darwin", []byte{0xca, 0xfe, 0xba, 0xbe}, true}, // universal Mach-O
		{"darwin", []byte{0x7f, 'E', 'L', 'F'}, false},
		{"darwin", []byte{0xcf, 0xfa, 0xed}, false},
	}
	for _, tt := range tests {
		if got := executableMagicMatches(tt.goos, tt.magic); got != tt.want {
			t.Errorf("executableMagicMatches(%q, %x) = %v, want %v", tt.goos, tt.magic, got, tt.want)
		}
	}
}

// TestMatchingAssetPrefersPlainBuild pins the asset order: mihomo publishes
// several builds per release and the GitHub API order is not a preference
// order. The plain build must win over compatible/v2/v3/go1xx.
func TestMatchingAssetPrefersPlainBuild(t *testing.T) {
	osPart, archPart, _ := ostuple()
	prefix := "mihomo-" + osPart + "-" + archPart
	raw := fmt.Sprintf(`{
		"tag_name": "v1.19.34",
		"assets": [
			{"name": "%s-compatible-v1.19.34.zip", "browser_download_url": "compat"},
			{"name": "%s-v3-v1.19.34.zip", "browser_download_url": "v3"},
			{"name": "%s-v1-go124-v1.19.34.zip", "browser_download_url": "go124"},
			{"name": "%s-v1.19.34.zip", "browser_download_url": "plain"}
		]
	}`, prefix, prefix, prefix, prefix)
	var r release
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	tag, url, err := matchingAsset(r)
	if err != nil {
		t.Fatal(err)
	}
	if tag != "v1.19.34" || url != "plain" {
		t.Fatalf("picked %s / %s, want v1.19.34 / plain", tag, url)
	}
}

// TestMatchingAssetAcceptsGzipOnlyRelease covers darwin and linux, where mihomo
// publishes no .zip at all. Matching only .zip made every macOS install fail
// with "no darwin-arm64 asset in release v1.19.34" although the release has
// mihomo-darwin-arm64-v1.19.34.gz.
func TestMatchingAssetAcceptsGzipOnlyRelease(t *testing.T) {
	osPart, archPart, _ := ostuple()
	prefix := "mihomo-" + osPart + "-" + archPart
	raw := fmt.Sprintf(`{
		"tag_name": "v1.19.34",
		"assets": [
			{"name": "%s-go124-v1.19.34.gz", "browser_download_url": "go124"},
			{"name": "%s-v1.19.34.gz", "browser_download_url": "plain-gz"},
			{"name": "mihomo-windows-amd64-v1.19.34.zip", "browser_download_url": "wrong-os"}
		]
	}`, prefix, prefix)
	var r release
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	tag, url, err := matchingAsset(r)
	if err != nil {
		t.Fatalf("gzip-only release rejected: %v", err)
	}
	if tag != "v1.19.34" || url != "plain-gz" {
		t.Fatalf("picked %s / %s, want v1.19.34 / plain-gz", tag, url)
	}
}

// TestUnpackGzipWritesExecutableCore pins the darwin/linux unpack path: the
// gzip stream has no member name, so the payload must land as ExeName(), be
// marked executable, and never leave a .part file behind.
func TestUnpackGzipWritesExecutableCore(t *testing.T) {
	payload := bytes.Repeat([]byte("mihomo-payload"), 1<<16) // >1 MiB, like the real binary
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := unpackArchive(buf.Bytes(), dir); err != nil {
		t.Fatalf("unpackArchive: %v", err)
	}
	dst := filepath.Join(dir, ExeName())
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read %s: %v", dst, err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("payload mismatch: got %d bytes, want %d", len(data), len(payload))
	}
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("%s is not executable: %v", dst, fi.Mode())
	}
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) {
		t.Fatalf("left a .part file behind: %v", err)
	}
}

// TestDownloadReleaseProvisionCore is the real first-run path on a machine with
// no bundled core: fetch this host's asset from GitHub, unpack it, prove the
// binary runs. Skipped in -short mode because it downloads ~20 MB.
func TestDownloadReleaseProvisionCore(t *testing.T) {
	if testing.Short() || os.Getenv("XEHN_NETWORK_TESTS") == "" {
		// These reach the public internet (GitHub, jsDelivr). The repository has
		// no CI on purpose, so an offline or firewalled machine is the normal
		// case; run them deliberately with XEHN_NETWORK_TESTS=1.
		t.Skip("network test: set XEHN_NETWORK_TESTS=1 to run")
	}
	dir := t.TempDir()
	if err := downloadRelease(dir); err != nil {
		if offlineErr(err) {
			t.Skipf("release host unreachable from here: %v", err)
		}
		t.Fatalf("downloadRelease: %v", err)
	}
	bin := filepath.Join(dir, ExeName())
	if !isExecutable(bin) {
		t.Fatal("downloaded core is not a usable executable")
	}
	if _, err := BinaryVersion(bin); err != nil {
		t.Fatalf("downloaded core cannot run: %v", err)
	}
}

// offlineErr separates "no route to the release host" from "the release is
// broken". Only the first may skip: this repository has no CI by design, so the
// test has to tolerate a developer machine that cannot reach GitHub.
func offlineErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"no such host", "timeout", "timed out", "connection refused",
		"network is unreachable", "i/o timeout", "tls handshake", "proxyconnect",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

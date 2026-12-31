package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// updateAssetFor must pick the archive for the target OS when a release carries
// both macOS and Windows ZIPs.
func TestUpdateAssetPick(t *testing.T) {
	rel := &releaseInfo{Tag: "v1.2.3", Assets: []releaseAsset{
		{Name: "notes.txt", URL: "x"},
		{Name: "Orbit-1.2.3-macos-universal.zip", URL: "https://example/Orbit-1.2.3-macos-universal.zip"},
		{Name: "Orbit-1.2.3-windows-amd64.zip", URL: "https://example/Orbit-1.2.3-windows-amd64.zip"},
	}}
	if a, ok := updateAssetFor(rel, "windows"); !ok || a.Name != "Orbit-1.2.3-windows-amd64.zip" {
		t.Fatalf("windows picked %+v ok=%v", a, ok)
	}
	if a, ok := updateAssetFor(rel, "darwin"); !ok || a.Name != "Orbit-1.2.3-macos-universal.zip" {
		t.Fatalf("darwin picked %+v ok=%v", a, ok)
	}
	legacy := &releaseInfo{Tag: "v1.2.3", Assets: []releaseAsset{
		{Name: "XEHN.1.2.3.zip", URL: "https://example/XEHN.1.2.3.zip"},
	}}
	if a, ok := updateAssetFor(legacy, "windows"); !ok || a.Name != "XEHN.1.2.3.zip" {
		t.Fatalf("legacy windows picked %+v ok=%v", a, ok)
	}
	if _, ok := updateAssetFor(&releaseInfo{Tag: "v1.2.3", Assets: []releaseAsset{
		{Name: "Orbit-1.2.3-macos-universal.zip", URL: "https://example/mac.zip"},
	}}, "windows"); ok {
		t.Fatal("windows must not pick a macOS archive")
	}
	if rel.Version() != "1.2.3" {
		t.Fatalf("version = %q", rel.Version())
	}
	if _, ok := updateAsset(&releaseInfo{Tag: "v9"}); ok {
		t.Fatal("a release without a zip must not be installable")
	}
}

func TestParseSHA256Sums(t *testing.T) {
	sum := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	txt := sum + "  Orbit-1.0.0-windows-amd64.zip\n" +
		"deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef *Orbit-1.0.0-macos-universal.zip\n"
	got, ok := parseSHA256Sums(txt, "Orbit-1.0.0-windows-amd64.zip")
	if !ok || got != sum {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	got, ok = parseSHA256Sums(txt, "orbit-1.0.0-macos-universal.zip")
	if !ok || got != "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	if _, ok := parseSHA256Sums(txt, "missing.zip"); ok {
		t.Fatal("expected missing entry to return false")
	}
}

func TestParseReleaseTagFromURL(t *testing.T) {
	cases := []struct {
		url  string
		want string
		ok   bool
	}{
		{"https://github.com/Liwen1234-cyber/orbit/releases/tag/v1.0.2", "v1.0.2", true},
		{"https://github.com/Liwen1234-cyber/orbit/releases/tag/v1.2.3?foo=bar", "v1.2.3", true},
		{"https://github.com/Liwen1234-cyber/orbit/releases/tag/v1.0.0-beta.1#top", "v1.0.0-beta.1", true},
		{"https://github.com/Liwen1234-cyber/orbit/releases", "", false},
	}
	for _, tc := range cases {
		got, ok := parseReleaseTagFromURL(tc.url)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("parseReleaseTagFromURL(%q) = (%q, %v), want (%q, %v)", tc.url, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseExpandedAssetsHTML(t *testing.T) {
	html := `
<a href="/Liwen1234-cyber/orbit/releases/download/v1.0.2/Orbit-1.0.2-macos-universal.zip">mac</a>
<a href="/Liwen1234-cyber/orbit/releases/download/v1.0.2/Orbit-1.0.2-windows-amd64.zip">win</a>
<a href="/Liwen1234-cyber/orbit/releases/download/v1.0.2/Orbit-1.0.2-windows-amd64.zip">dup</a>
<a href="/Liwen1234-cyber/orbit/releases/download/v1.0.2/SHA256SUMS.txt">sums</a>
`
	assets := parseExpandedAssetsHTML(html)
	if len(assets) != 3 {
		t.Fatalf("got %d assets, want 3: %+v", len(assets), assets)
	}
	if a, ok := updateAssetFor(&releaseInfo{Tag: "v1.0.2", Assets: assets}, "windows"); !ok || a.Name != "Orbit-1.0.2-windows-amd64.zip" {
		t.Fatalf("windows pick failed: %+v ok=%v", a, ok)
	}
	if a, ok := updateAssetFor(&releaseInfo{Tag: "v1.0.2", Assets: assets}, "darwin"); !ok || a.Name != "Orbit-1.0.2-macos-universal.zip" {
		t.Fatalf("darwin pick failed: %+v ok=%v", a, ok)
	}
	if s, ok := findSHA256Sums(&releaseInfo{Tag: "v1.0.2", Assets: assets}); !ok || s.Name != "SHA256SUMS.txt" {
		t.Fatalf("sums pick failed: %+v ok=%v", s, ok)
	}
}

func TestUpdateMirrorURLs(t *testing.T) {
	raw := "https://github.com/Liwen1234-cyber/orbit/releases/download/v1.0.2/Orbit-1.0.2-windows-amd64.zip"
	got := updateMirrorURLs(raw)
	if len(got) != 2 || got[0] != raw || got[1] != "https://ghfast.top/"+raw {
		t.Fatalf("unexpected mirror urls: %+v", got)
	}
	other := "https://example.com/file.zip"
	gotOther := updateMirrorURLs(other)
	if len(gotOther) != 1 || gotOther[0] != other {
		t.Fatalf("non-github url should not use mirror: %+v", gotOther)
	}
}

// A mirror is only a transport: an archive served through it must be verified
// against GitHub's own sums, while a direct download keeps the old behaviour.
func TestMirrorChecksumRequirement(t *testing.T) {
	direct := "https://github.com/Liwen1234-cyber/orbit/releases/download/v1.0.2/Orbit-1.0.2-windows-amd64.zip"
	mirrored := "https://ghfast.top/" + direct
	if mirrorPrefixFor(direct) != "" {
		t.Fatal("direct URL must not be treated as mirrored")
	}
	if mirrorPrefixFor(mirrored) != "https://ghfast.top/" {
		t.Fatalf("mirror prefix not detected: %q", mirrorPrefixFor(mirrored))
	}
	if err := requireMirrorChecksum(false, false); err != nil {
		t.Fatalf("direct download without checksum should still be allowed: %v", err)
	}
	if err := requireMirrorChecksum(true, true); err != nil {
		t.Fatalf("verified mirror download should be allowed: %v", err)
	}
	if err := requireMirrorChecksum(true, false); err == nil {
		t.Fatal("unverified mirror download must be refused")
	}
}

func makeZip(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// extractExe has to find the program wherever the packaging put it, and must
// reject an archive that carries something else.
func TestExtractExe(t *testing.T) {
	body := append([]byte("MZ"), make([]byte, 1024)...)
	got, err := extractExe(makeZip(t, "XEHN/xehn.exe", body))
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatal("payload differs")
	}

	if _, err := extractExe(makeZip(t, "XEHN/readme.txt", []byte("hi"))); err == nil {
		t.Fatal("expected an error for an archive without xehn.exe")
	}
	if _, err := extractExe([]byte("not a zip")); err == nil {
		t.Fatal("expected an error for garbage")
	}
}

// applyUpdate is the rename dance: the running image is moved aside, the staged
// file takes its name, and the backup stays until the next start cleans it.
func TestApplyUpdate(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "orbit.exe")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+".new", []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyUpdate(exe); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Fatalf("exe content = %q", b)
	}
	if b, err := os.ReadFile(exe + ".old"); err != nil || string(b) != "old" {
		t.Fatalf("backup = %q err=%v", b, err)
	}
	cleanupUpdateLeftovers(exe)
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatal("backup should be cleared on the next start")
	}
}

// A missing staged file must leave the working program exactly where it was.
func TestApplyUpdateRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "orbit.exe")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyUpdate(exe); err == nil {
		t.Fatal("expected a failure without a staged file")
	}
	if b, err := os.ReadFile(exe); err != nil || string(b) != "old" {
		t.Fatalf("program was lost: %q err=%v", b, err)
	}
}

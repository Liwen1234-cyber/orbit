package updater

import "testing"

func TestPickAssetCrossPlatform(t *testing.T) {
	rel := &Release{
		Tag: "v1.2.3",
		Assets: []Asset{
			{Name: "SHA256SUMS.txt", URL: "https://github.com/Liwen1234-cyber/orbit/releases/download/v1.2.3/SHA256SUMS.txt"},
			{Name: "Orbit-1.2.3-macos-universal.zip", URL: "https://github.com/Liwen1234-cyber/orbit/releases/download/v1.2.3/Orbit-1.2.3-macos-universal.zip"},
			{Name: "Orbit-1.2.3-windows-amd64.zip", URL: "https://github.com/Liwen1234-cyber/orbit/releases/download/v1.2.3/Orbit-1.2.3-windows-amd64.zip"},
			{Name: "Orbit-1.2.3-linux-amd64.tar.gz", URL: "https://github.com/Liwen1234-cyber/orbit/releases/download/v1.2.3/Orbit-1.2.3-linux-amd64.tar.gz"},
			{Name: "Orbit-1.2.3-linux-arm64.tar.gz", URL: "https://github.com/Liwen1234-cyber/orbit/releases/download/v1.2.3/Orbit-1.2.3-linux-arm64.tar.gz"},
		},
	}

	if a, ok := PickAsset(rel, "windows", "amd64"); !ok || a.Name != "Orbit-1.2.3-windows-amd64.zip" {
		t.Fatalf("windows = %+v ok=%v", a, ok)
	}
	if a, ok := PickAsset(rel, "darwin", "arm64"); !ok || a.Name != "Orbit-1.2.3-macos-universal.zip" {
		t.Fatalf("darwin = %+v ok=%v", a, ok)
	}
	if a, ok := PickAsset(rel, "linux", "amd64"); !ok || a.Name != "Orbit-1.2.3-linux-amd64.tar.gz" {
		t.Fatalf("linux amd64 = %+v ok=%v", a, ok)
	}
	if a, ok := PickAsset(rel, "linux", "arm64"); !ok || a.Name != "Orbit-1.2.3-linux-arm64.tar.gz" {
		t.Fatalf("linux arm64 = %+v ok=%v", a, ok)
	}
}

func TestIsNewerVersion(t *testing.T) {
	if !IsNewerVersion("1.0.4", "1.0.3") {
		t.Fatal("1.0.4 should be newer than 1.0.3")
	}
	if IsNewerVersion("1.0.3", "1.0.3") {
		t.Fatal("equal versions must not be newer")
	}
	if IsNewerVersion("1.0.2", "1.0.3") {
		t.Fatal("older version must not be newer")
	}
	if IsNewerVersion("1.0.4", "dev") {
		t.Fatal("dev version must not trigger update")
	}
}

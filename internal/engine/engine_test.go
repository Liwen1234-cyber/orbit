package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

func TestClassifyConnection(t *testing.T) {
	var cGame core.Connection
	cGame.Metadata.Process = "steam.exe"
	cGame.Metadata.Host = "store.steampowered.com"
	if got := ClassifyConnection(cGame); got != CategoryGame {
		t.Fatalf("game got %v", got)
	}
	var cStream core.Connection
	cStream.Metadata.Host = "www.youtube.com"
	if got := ClassifyConnection(cStream); got != CategoryStream {
		t.Fatalf("stream got %v", got)
	}
	var cFile core.Connection
	cFile.Metadata.Process = "aria2c"
	cFile.Metadata.Host = "cdn.example.com"
	if got := ClassifyConnection(cFile); got != CategoryFile {
		t.Fatalf("file got %v", got)
	}
	var cWeb core.Connection
	cWeb.Metadata.Host = "github.com"
	if got := ClassifyConnection(cWeb); got != CategoryWeb {
		t.Fatalf("web got %v", got)
	}
	var cOther core.Connection
	if got := ClassifyConnection(cOther); got != CategoryOther {
		t.Fatalf("other got %v", got)
	}
}

func TestTrafficSampler(t *testing.T) {
	var s TrafficSampler
	t0 := time.Unix(1000, 0)
	first := s.Observe(t0, TrafficSnapshot{UploadTotal: 100, DownloadTotal: 500})
	if first.UpRate != 0 || first.DownRate != 0 {
		t.Fatalf("first observation should have 0 rate: %+v", first)
	}
	second := s.Observe(t0.Add(2*time.Second), TrafficSnapshot{UploadTotal: 1100, DownloadTotal: 2500})
	if second.UpRate != 500 || second.DownRate != 1000 {
		t.Fatalf("rates = (%.1f, %.1f), want (500, 1000)", second.UpRate, second.DownRate)
	}
	s.Reset()
	afterReset := s.Observe(t0.Add(4*time.Second), TrafficSnapshot{UploadTotal: 2000, DownloadTotal: 4000})
	if afterReset.UpRate != 0 || afterReset.DownRate != 0 {
		t.Fatalf("after reset should have 0 rate: %+v", afterReset)
	}
}

func TestCheckExitIPMock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"203.0.113.42","country":"JP","city":"Tokyo","org":"AS13335 Cloudflare"}`))
	}))
	defer srv.Close()

	info, err := checkExitIPFromURL(context.Background(), 0, srv.URL)
	if err != nil {
		t.Fatalf("checkExitIPFromURL: %v", err)
	}
	if info.IP != "203.0.113.42" || info.Country != "JP" || info.City != "Tokyo" {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestRunDoctor(t *testing.T) {
	checks := RunDoctor(context.Background(), DoctorOptions{
		AppDir:    t.TempDir(),
		MixedPort: 7891,
	})
	if len(checks) < 4 {
		t.Fatalf("expected at least 4 checks, got %d", len(checks))
	}
	if checks[0].ID != "platform" || !checks[0].OK {
		t.Fatalf("platform check failed: %+v", checks[0])
	}
}

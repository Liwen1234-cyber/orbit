// Package engine provides the platform-neutral runtime engine shared across
// Windows, macOS, and Linux frontends: traffic sampling & classification,
// exit-IP probing, and cross-platform diagnostics.
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

// TrafficCategory classifies a live mihomo connection into one of five
// user-facing buckets for the desktop traffic breakdown chart.
type TrafficCategory int

const (
	CategoryStream TrafficCategory = iota
	CategoryWeb
	CategoryFile
	CategoryGame
	CategoryOther
)

var (
	streamKeys = []string{
		"youtube", "netflix", "twitch", "bilibili", "douyin", "tiktok", "spotify",
		"hulu", "disney", "iqiyi", "youku", "v.qq", "video", "stream", "media",
		"plex", "emby", "jellyfin", "abema", "niconico", "wetv", "mgtv", "hbo",
		"primevideo", "soundcloud", "podcast",
	}
	gameKeys = []string{
		"steam", "epicgames", "riot", "league", "valorant", "battle.net",
		"blizzard", "origin", "ea.com", "playstation", "xbox", "nintendo",
		"genshin", "mihoyo", "hoyoverse", "pubg", "fortnite", "minecraft",
		"roblox", "game", "gaming", "wow", "dota", "csgo", "apex", "overwatch",
	}
	fileKeys = []string{
		"download", "torrent", "qbittorrent", "transmission", "aria2", "thunder",
		"xunlei", "baidunetdisk", "pan.baidu", "aliyundrive", "115", "mega",
		"dropbox", "onedrive", "drive.google", "sftp", "ftp", "rsync", "wget",
		"curl", "idm", "fdm", "windowsupdate", "delivery", "update",
	}
)

// ClassifyConnection places one live mihomo connection into a traffic category.
// Game wins over streaming wins over file transfer; anything else with a host
// is web browsing; a bare IP connection with no signal is "other".
func ClassifyConnection(c core.Connection) TrafficCategory {
	hay := strings.ToLower(c.Metadata.Process + " " + c.Metadata.ProcessPath + " " +
		c.Metadata.Host + " " + c.Rule + " " + c.RulePayload + " " + strings.Join(c.Chains, " "))
	switch {
	case containsAny(hay, gameKeys):
		return CategoryGame
	case containsAny(hay, streamKeys):
		return CategoryStream
	case containsAny(hay, fileKeys):
		return CategoryFile
	case c.Metadata.Host != "":
		return CategoryWeb
	default:
		return CategoryOther
	}
}

func containsAny(hay string, needles []string) bool {
	for _, k := range needles {
		if strings.Contains(hay, k) {
			return true
		}
	}
	return false
}

// TrafficSnapshot is the canonical JSON payload returned by QueryTraffic.
type TrafficSnapshot struct {
	UploadTotal       int64    `json:"upload_total"`
	DownloadTotal     int64    `json:"download_total"`
	UpRate            float64  `json:"up_rate,omitempty"`
	DownRate          float64  `json:"down_rate,omitempty"`
	ActiveConnections int      `json:"active_connections"`
	CategoryBytes     [5]int64 `json:"category_bytes"`
}

// QueryTraffic fetches `/connections` from the running mihomo controller and
// returns cumulative totals plus per-category byte shares.
func QueryTraffic(ctx context.Context, apiAddr, secret string) (TrafficSnapshot, error) {
	if strings.TrimSpace(apiAddr) == "" {
		return TrafficSnapshot{}, fmt.Errorf("engine: empty controller api address")
	}
	url := apiAddr
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		url = "http://" + url
	}
	url = strings.TrimRight(url, "/") + "/connections"

	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
	if err != nil {
		return TrafficSnapshot{}, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return TrafficSnapshot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return TrafficSnapshot{}, fmt.Errorf("engine: controller returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		UploadTotal   int64             `json:"uploadTotal"`
		DownloadTotal int64             `json:"downloadTotal"`
		Connections   []core.Connection `json:"connections"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return TrafficSnapshot{}, err
	}
	snap := TrafficSnapshot{
		UploadTotal:       payload.UploadTotal,
		DownloadTotal:     payload.DownloadTotal,
		ActiveConnections: len(payload.Connections),
	}
	for _, c := range payload.Connections {
		cat := ClassifyConnection(c)
		snap.CategoryBytes[cat] += c.Upload + c.Download
	}
	return snap, nil
}

// ControllerAlive reports whether the mihomo controller API answers on apiAddr.
func ControllerAlive(ctx context.Context, apiAddr, secret string) bool {
	if strings.TrimSpace(apiAddr) == "" {
		return false
	}
	url := apiAddr
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		url = "http://" + url
	}
	url = strings.TrimRight(url, "/") + "/version"
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// TrafficSampler computes instantaneous upload/download byte rates from
// successive TrafficSnapshot readings.
type TrafficSampler struct {
	mu       sync.Mutex
	lastAt   time.Time
	lastUp   int64
	lastDown int64
}

// Observe computes UpRate and DownRate (bytes/sec) from the previous sample.
func (s *TrafficSampler) Observe(now time.Time, snap TrafficSnapshot) TrafficSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.lastAt.IsZero() {
		dt := now.Sub(s.lastAt).Seconds()
		if dt < 0.2 {
			dt = 0.2
		}
		if dUp := snap.UploadTotal - s.lastUp; dUp > 0 {
			snap.UpRate = float64(dUp) / dt
		}
		if dDown := snap.DownloadTotal - s.lastDown; dDown > 0 {
			snap.DownRate = float64(dDown) / dt
		}
	}
	s.lastAt = now
	s.lastUp = snap.UploadTotal
	s.lastDown = snap.DownloadTotal
	return snap
}

// Reset clears previous sample state (call on disconnect or core restart).
func (s *TrafficSampler) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastAt = time.Time{}
	s.lastUp = 0
	s.lastDown = 0
}

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ExitIPInfo is the canonical exit-IP probe result shared across all platforms.
type ExitIPInfo struct {
	IP        string `json:"ip"`
	Country   string `json:"country,omitempty"`
	City      string `json:"city,omitempty"`
	Org       string `json:"org,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
	Source    string `json:"source"`
}

// CheckExitIP probes the live exit IP, country, and city through the local
// HTTP/mixed proxy port (no external curl binary required).
func CheckExitIP(ctx context.Context, proxyPort int) (ExitIPInfo, error) {
	return checkExitIPFromURL(ctx, proxyPort, "https://ipinfo.io/json")
}

func checkExitIPFromURL(ctx context.Context, proxyPort int, endpoint string) (ExitIPInfo, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyPort > 0 {
		proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
		if err != nil {
			return ExitIPInfo{}, err
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   12 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ExitIPInfo{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Orbit/exit-probe")

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return ExitIPInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ExitIPInfo{}, fmt.Errorf("exit-ip probe returned HTTP %d", resp.StatusCode)
	}
	var raw struct {
		IP      string `json:"ip"`
		Country string `json:"country"`
		City    string `json:"city"`
		Org     string `json:"org"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return ExitIPInfo{}, err
	}
	raw.IP = strings.TrimSpace(raw.IP)
	if raw.IP == "" {
		return ExitIPInfo{}, fmt.Errorf("exit-ip probe returned empty IP")
	}
	return ExitIPInfo{
		IP:        raw.IP,
		Country:   strings.TrimSpace(raw.Country),
		City:      strings.TrimSpace(raw.City),
		Org:       strings.TrimSpace(raw.Org),
		LatencyMS: time.Since(start).Milliseconds(),
		Source:    endpoint,
	}, nil
}

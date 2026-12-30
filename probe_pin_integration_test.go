package main

// End-to-end guard for the probe pin (see tunnelProbeRules in rules.go).
//
// It renders the SAME subscription-mode config the app uses for the blacklist
// preset, points the node at a local CONNECT proxy so the "exit" is observable,
// starts the bundled mihomo, and asks it (through the mixed port) for the
// data-plane probe URL and for a control domain. mihomo's own log names the
// rule and the outbound it chose, which is the ground truth for "did the probe
// leave through the exit?".
//
// Opt-in because it needs a real core and real internet:
//
//	ORBIT_CORE_DIR=dist/macos/Orbit.app/Contents/Helpers/core \
//	  go test -run TestProbeHostLeavesThroughTheExit -v .
//
// Measured before the pin existed: mihomo logged
// "dial DIRECT (match Match/) ... speed.cloudflare.com:443" and the proxy saw
// no CONNECT at all - the probe answered from this machine, which is how the
// home tile came to show the user's own address as the exit IP. With the pin:
// "match DomainSuffix(speed.cloudflare.com) using SUB-EXIT".

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func verifyFreePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startConnectProxy accepts HTTP CONNECT and forwards it, recording targets.
func startConnectProxy(t *testing.T, seen chan<- string) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := make([]byte, 4096)
				n, err := c.Read(br)
				if err != nil {
					return
				}
				head := string(br[:n])
				lines := strings.Split(head, "\r\n")
				if len(lines) == 0 {
					return
				}
				parts := strings.Fields(lines[0])
				if len(parts) < 2 || !strings.EqualFold(parts[0], "CONNECT") {
					return
				}
				seen <- parts[1]
				target, err := net.DialTimeout("tcp", parts[1], 5*time.Second)
				if err != nil {
					_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
					return
				}
				defer target.Close()
				_, _ = c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
				go io.Copy(target, c)
				_, _ = io.Copy(c, target)
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestProbeHostLeavesThroughTheExit(t *testing.T) {
	coreDir := os.Getenv("ORBIT_CORE_DIR")
	if coreDir == "" {
		t.Skip("set ORBIT_CORE_DIR to the bundle's Helpers/core")
	}
	seen := make(chan string, 32)
	proxyPort := startConnectProxy(t, seen)

	mixed, api := verifyFreePort(t), verifyFreePort(t)
	proxies := []ProxySpec{{
		Name: "TEST-EXIT", Type: "http",
		Fields: map[string]any{"server": "127.0.0.1", "port": proxyPort},
	}}
	cfg, err := renderSubscriptionConfig(options{
		mixedPort:     mixed,
		apiPort:       api,
		customProxies: proxies,
		activeProxy:   proxies[0].Name,
		proxyMode:     modeBlacklist,
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	dir := t.TempDir()
	for _, name := range []string{"geosite.dat", "geoip.metadb"} {
		src, rerr := os.ReadFile(filepath.Join(coreDir, name))
		if rerr != nil {
			t.Skipf("missing %s in core dir: %v", name, rerr)
		}
		if werr := os.WriteFile(filepath.Join(dir, name), src, 0o644); werr != nil {
			t.Fatal(werr)
		}
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, cfg, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("config written to %s", cfgPath)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(coreDir, "mihomo"), "-d", dir, "-f", cfgPath)
	logFile, _ := os.Create(filepath.Join(dir, "core.log"))
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatalf("start core: %v", err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()

	deadline := time.Now().Add(15 * time.Second)
	for {
		c, derr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", mixed), 300*time.Millisecond)
		if derr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("mixed port never listened; core log:\n%s", readTail(filepath.Join(dir, "core.log")))
		}
		time.Sleep(150 * time.Millisecond)
	}

	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", mixed)}),
		},
	}
	req, _ := http.NewRequest(http.MethodGet, "https://speed.cloudflare.com/meta", nil)
	req.Header.Set("Referer", metaReferer)
	if resp, err := client.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	} else {
		t.Logf("probe request error (routing still verifiable from the log): %v", err)
	}
	// A domain the blacklist preset sends DIRECT: it must NOT reach the proxy.
	if r, err := http.NewRequest(http.MethodGet, "http://example.com/", nil); err == nil {
		if resp, derr := client.Do(r); derr == nil {
			resp.Body.Close()
		}
	}
	time.Sleep(500 * time.Millisecond)

	close(seen)
	var targets []string
	for target := range seen {
		targets = append(targets, target)
	}
	t.Logf("proxy CONNECT targets: %v", targets)
	coreLog := readTail(filepath.Join(dir, "core.log"))

	pinned := false
	for _, target := range targets {
		if strings.HasPrefix(target, "speed.cloudflare.com:") {
			pinned = true
		}
		if strings.HasPrefix(target, "example.com:") {
			t.Fatalf("blacklist sent example.com through the exit: %v", targets)
		}
	}
	if !pinned {
		t.Fatalf("the probe host did NOT leave through the exit; proxy saw %v\ncore log:\n%s", targets, coreLog)
	}
	if line := matchLine(coreLog, "speed.cloudflare.com"); line != "" {
		t.Logf("core rule match: %s", line)
	}
}

func readTail(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) > 25 {
		lines = lines[len(lines)-25:]
	}
	return strings.Join(lines, "\n")
}

func matchLine(logText, host string) string {
	for _, line := range strings.Split(logText, "\n") {
		if strings.Contains(line, host) && strings.Contains(line, "match") {
			return line
		}
	}
	return ""
}

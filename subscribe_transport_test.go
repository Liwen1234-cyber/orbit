package main

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseVmessNormalizesWSTransport(t *testing.T) {
	rawJSON := `{"v":"2","ps":"jp-ws","add":"example.com","port":"443","id":"11111111-1111-1111-1111-111111111111","aid":"0","net":"ws","type":"none","host":"cdn.example.org","path":"/ws","tls":""}`
	uri := "vmess://" + base64.StdEncoding.EncodeToString([]byte(rawJSON))

	sp, err := ParseNodeURI(uri)
	if err != nil {
		t.Fatalf("ParseNodeURI failed: %v", err)
	}
	if _, ok := sp.Fields["host"]; ok {
		t.Fatalf("expected flat host field to be folded into ws-opts, got %+v", sp.Fields)
	}
	if _, ok := sp.Fields["path"]; ok {
		t.Fatalf("expected flat path field to be folded into ws-opts, got %+v", sp.Fields)
	}
	opts, ok := sp.Fields["ws-opts"].(map[string]any)
	if !ok {
		t.Fatalf("expected ws-opts map, got %#v", sp.Fields["ws-opts"])
	}
	if opts["path"] != "/ws" {
		t.Fatalf("ws-opts.path = %#v, want /ws", opts["path"])
	}
	headers, ok := opts["headers"].(map[string]any)
	if !ok || headers["Host"] != "cdn.example.org" {
		t.Fatalf("ws-opts.headers = %#v, want Host=cdn.example.org", opts["headers"])
	}
}

func TestWriteProxySpecsNormalizesStaleFlatWSFields(t *testing.T) {
	sp := ProxySpec{
		Name: "stale-ws",
		Type: "vmess",
		Fields: map[string]any{
			"server":  "example.com",
			"port":    443,
			"uuid":    "11111111-1111-1111-1111-111111111111",
			"alterId": 0,
			"network": "ws",
			"host":    "cdn.example.org",
			"path":    "/",
		},
	}
	var b strings.Builder
	writeProxySpecs(&b, []ProxySpec{sp})
	out := b.String()
	if !strings.Contains(out, "ws-opts:") || !strings.Contains(out, `"Host": "cdn.example.org"`) {
		t.Fatalf("expected ws-opts with Host header in rendered YAML:\n%s", out)
	}
	if strings.Contains(out, "\n    host:") || strings.Contains(out, "\n    path:") {
		t.Fatalf("unexpected flat host/path left in rendered YAML:\n%s", out)
	}
}

func TestParseVlessNormalizesRealityOpts(t *testing.T) {
	uri := "vless://11111111-1111-1111-1111-111111111111@example.com:443?security=reality&pbk=PUBKEY123&sid=abcd1234&sni=cloudflare.com&fp=chrome&flow=xtls-rprx-vision#test-reality"
	sp, err := ParseNodeURI(uri)
	if err != nil {
		t.Fatalf("ParseNodeURI failed: %v", err)
	}
	if _, ok := sp.Fields["public-key"]; ok {
		t.Fatalf("expected flat public-key to move into reality-opts, got %+v", sp.Fields)
	}
	if _, ok := sp.Fields["short-id"]; ok {
		t.Fatalf("expected flat short-id to move into reality-opts, got %+v", sp.Fields)
	}
	opts, ok := sp.Fields["reality-opts"].(map[string]any)
	if !ok {
		t.Fatalf("expected reality-opts map, got %#v", sp.Fields["reality-opts"])
	}
	if opts["public-key"] != "PUBKEY123" || opts["short-id"] != "abcd1234" {
		t.Fatalf("unexpected reality-opts: %#v", opts)
	}
}

func TestNormalizeRealityLeavesWireGuardUntouched(t *testing.T) {
	fields := map[string]any{"public-key": "WGKEY"}
	normalizeReality("wireguard", fields)
	if fields["public-key"] != "WGKEY" {
		t.Fatalf("wireguard public-key was modified: %+v", fields)
	}
	if _, ok := fields["reality-opts"]; ok {
		t.Fatalf("wireguard should not get reality-opts: %+v", fields)
	}
}

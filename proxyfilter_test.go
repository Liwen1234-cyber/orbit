package main

import (
	"strings"
	"testing"
)

// An airport ships its quota/expiry rows as fake proxies. They have no cipher
// and no password, so mihomo aborted the whole config with
// "proxy 0: ” has unset fields: cipher" and every real node appeared dead.
const airportSubWithInfoRows = `
proxies:
  - name: "剩余流量 104.41 GB"
    type: ss
    server: 127.0.0.1
    port: 1
  - name: "香港 01"
    type: ss
    server: 203.0.113.10
    port: 443
    cipher: aes-128-gcm
    password: secret
  - name: "日本 02"
    type: trojan
    server: 203.0.113.11
    port: 443
    password: secret
    sni: example.com
  - name: "套餐到期 长期有效"
    type: ss
    server: 127.0.0.2
    port: 1
`

func TestParseSubscriptionDropsPlaceholderNodes(t *testing.T) {
	in, err := ParseSubscription([]byte(airportSubWithInfoRows))
	if err != nil {
		t.Fatalf("ParseSubscription: %v", err)
	}
	if got := len(in.Proxies); got != 2 {
		t.Fatalf("kept %d nodes, want 2: %+v", got, in.Proxies)
	}
	if in.Dropped != 2 {
		t.Fatalf("Dropped = %d, want 2", in.Dropped)
	}
	for _, p := range in.Proxies {
		if strings.Contains(p.Name, "剩余流量") || strings.Contains(p.Name, "套餐到期") {
			t.Fatalf("placeholder survived as %q", p.Name)
		}
	}
}

func TestParseSubscriptionAllPlaceholders(t *testing.T) {
	sub := `
proxies:
  - name: "剩余流量 1 GB"
    type: ss
    server: 127.0.0.1
    port: 1
  - name: "套餐到期"
    type: ss
    server: 127.0.0.2
    port: 1
`
	if _, err := ParseSubscription([]byte(sub)); err == nil {
		t.Fatal("a subscription made only of placeholders must be reported, not accepted")
	}
}

func TestWriteProxySpecsSkipsUnusable(t *testing.T) {
	var b strings.Builder
	b.WriteString("proxies:\n")
	writeProxySpecs(&b, []ProxySpec{
		{Name: "剩余流量 1 GB", Type: "ss", Fields: map[string]any{"server": "127.0.0.1", "port": 1}},
		{Name: "香港", Type: "ss", Fields: map[string]any{"server": "203.0.113.10", "port": 443, "cipher": "aes-128-gcm", "password": "x"}},
	})
	out := b.String()
	if strings.Contains(out, "剩余流量") {
		t.Fatalf("renderer emitted a node mihomo rejects:\n%s", out)
	}
	if !strings.Contains(out, "香港") {
		t.Fatalf("renderer dropped a usable node:\n%s", out)
	}
}

func TestProxySpecUnusableReasons(t *testing.T) {
	cases := []struct {
		spec ProxySpec
		want string
	}{
		{ProxySpec{Type: "", Fields: map[string]any{}}, "missing type"},
		{ProxySpec{Type: "ss", Fields: map[string]any{"port": 1}}, "missing server"},
		{ProxySpec{Type: "ss", Fields: map[string]any{"server": "a", "port": 0}}, "missing port"},
		{ProxySpec{Type: "ss", Fields: map[string]any{"server": "a", "port": 1, "password": "x"}}, "ss without cipher"},
		{ProxySpec{Type: "vmess", Fields: map[string]any{"server": "a", "port": 1}}, "vmess without uuid"},
		{ProxySpec{Type: "wireguard", Fields: map[string]any{"server": "a", "port": 1, "private-key": "k"}}, "wireguard without public-key"},
		{ProxySpec{Type: "ss", Fields: map[string]any{"server": "a", "port": 1, "cipher": "aes-128-gcm", "password": "x"}}, ""},
	}
	for _, c := range cases {
		if got := proxySpecUnusable(c.spec); got != c.want {
			t.Fatalf("%+v => %q, want %q", c.spec, got, c.want)
		}
	}
}

func TestProbeConfigDropsPlaceholderNodes(t *testing.T) {
	specs := []ProxySpec{
		{Name: "剩余流量：104.41 GB", Type: "ss", Fields: map[string]any{}},
		{Name: "好节点", Type: "ss", Fields: map[string]any{
			"server": "y", "port": 8388, "cipher": "aes-128-gcm", "password": "p",
		}},
	}
	out := string(probeSubscriptionConfig(specs, 1234, 5678))
	if strings.Contains(out, "剩余流量") {
		t.Fatalf("probe config must not carry the placeholder entry:\n%s", out)
	}
	if !strings.Contains(out, `"好节点"`) {
		t.Fatalf("probe config dropped the usable node:\n%s", out)
	}
}

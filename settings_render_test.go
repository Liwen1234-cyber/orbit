package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRenderRoutingPresets pins the five presets' rule sets: global ignores the
// domain lists, direct turns mihomo off the proxy, blacklist falls back to
// DIRECT, and custom keeps the two lists in the documented order (proxy rules
// first, so a domain in both lists takes the tunnel).
func TestRenderRoutingPresets(t *testing.T) {
	base := options{
		mixedPort:    7890,
		apiPort:      9090,
		mtu:          1280,
		dns:          "223.5.5.5, 1.1.1.1",
		domainDirect: []string{"intra.example"},
		domainProxy:  []string{"example.com"},
	}
	ce := cachedEndpoint{Endpoint: "162.159.192.1:2408"}
	run := protoRun{kind: kindWG, name: protoWG}

	cases := []struct {
		name    string
		mode    string
		want    []string
		notWant []string
	}{
		{
			name: "global",
			mode: modeGlobal,
			// Global ignores the user's domain lists, but the LAN still stays
			// local and QUIC is dropped: a UDP flow cannot be matched by domain
			// and would slip past the system proxy entirely.
			want: []string{
				"mode: rule",
				"  - MATCH,WARP",
				"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
				"AND,(AND,(DST-PORT,443),(NETWORK,UDP)),REJECT",
			},
			notWant: []string{"GEOSITE", "DOMAIN-SUFFIX,example.com"},
		},
		{
			name:    "direct",
			mode:    modeDirect,
			want:    []string{"mode: direct", "  - MATCH,DIRECT"},
			notWant: []string{"  - MATCH,WARP", "DOMAIN-SUFFIX"},
		},
		{
			name: "blacklist",
			mode: modeBlacklist,
			want: []string{
				"DOMAIN-SUFFIX,example.com,WARP",
				// The user's DIRECT exception must beat the proxy categories:
				// blacklist has no other entrance for "this listed domain stays
				// direct", and the fallback below is still DIRECT.
				"DOMAIN-SUFFIX,intra.example,DIRECT",
				"  - MATCH,DIRECT",
			},
			notWant: []string{"  - MATCH,WARP"},
		},
		{
			name: "custom",
			mode: modeCustom,
			want: []string{
				"DOMAIN-SUFFIX,example.com,WARP",
				"DOMAIN-SUFFIX,intra.example,DIRECT",
				"  - MATCH,WARP",
			},
		},
		{
			name: "bypass",
			mode: modeBypass,
			want: []string{
				"DOMAIN-SUFFIX,example.com,WARP",
				"DOMAIN-SUFFIX,intra.example,DIRECT",
				"  - MATCH,WARP",
			},
		},
	}

	for _, tc := range cases {
		opts := base
		opts.proxyMode = tc.mode
		b, err := renderClientConfig(opts, ce, run)
		if err != nil {
			t.Fatalf("%s: renderClientConfig: %v", tc.name, err)
		}
		cfg := string(b)
		for _, w := range tc.want {
			if !strings.Contains(cfg, w) {
				t.Errorf("%s: config missing %q\n%s", tc.name, w, cfg)
			}
		}
		for _, w := range tc.notWant {
			if strings.Contains(cfg, w) {
				t.Errorf("%s: config unexpectedly contains %q\n%s", tc.name, w, cfg)
			}
		}
		if err := os.WriteFile(filepath.Join(t.TempDir(), "routing-"+tc.name+"-test.yaml"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRenderDNSLeak checks the leak-protection block: respect-rules plus a
// proxy-server resolver, the resolvers' own addresses pinned to the tunnel, and
// the TUN hijack. Each has to disappear when the switch is off or the proxy is
// bypassed, or the config would promise protection it does not provide.
func TestRenderDNSLeak(t *testing.T) {
	ce := cachedEndpoint{Endpoint: "162.159.192.1:2408"}
	run := protoRun{kind: kindWG, name: protoWG}
	base := options{
		mixedPort: 7890,
		apiPort:   9090,
		dns:       "223.5.5.5, 1.1.1.1",
		dnsLeak:   true,
		proxyMode: modeCustom,
	}

	cases := []struct {
		name    string
		mutate  func(*options)
		want    []string
		notWant []string
	}{
		{
			name:   "protected",
			mutate: func(o *options) {},
			want: []string{
				"respect-rules: true",
				"proxy-server-nameserver:",
				"IP-CIDR,223.5.5.5/32,WARP",
				"IP-CIDR,1.1.1.1/32,WARP",
			},
		},
		{
			name:    "switch off",
			mutate:  func(o *options) { o.dnsLeak = false },
			notWant: []string{"respect-rules", "proxy-server-nameserver", "IP-CIDR,223.5.5.5/32"},
		},
		{
			name:    "no dns handed out",
			mutate:  func(o *options) { o.noDNS = true },
			notWant: []string{"dns:\n", "respect-rules"},
		},
		{
			name:    "direct mode",
			mutate:  func(o *options) { o.proxyMode = modeDirect },
			notWant: []string{"respect-rules", "dns-hijack"},
		},
		{
			name:   "tun hijack",
			mutate: func(o *options) { o.tunMode = true },
			want:   []string{"dns-hijack:\n    - any:53"},
		},
		{
			name: "lan resolver stays direct",
			mutate: func(o *options) {
				o.dns = "192.168.1.1, 1.1.1.1"
			},
			want: []string{"IP-CIDR,192.168.1.1/32,DIRECT", "IP-CIDR,1.1.1.1/32,WARP"},
		},
	}

	for _, tc := range cases {
		opts := base
		tc.mutate(&opts)
		b, err := renderClientConfig(opts, ce, run)
		if err != nil {
			t.Fatalf("%s: renderClientConfig: %v", tc.name, err)
		}
		cfg := string(b)
		for _, w := range tc.want {
			if !strings.Contains(cfg, w) {
				t.Errorf("%s: config missing %q\n%s", tc.name, w, cfg)
			}
		}
		for _, w := range tc.notWant {
			if strings.Contains(cfg, w) {
				t.Errorf("%s: config unexpectedly contains %q\n%s", tc.name, w, cfg)
			}
		}
	}
}

// TestRenderCaptureAndFamily pins the config-level effect of the settings page:
// LAN access widens the listener, TUN adds its block, and the address family
// decides both the core's IPv6 switch and the outbound's addresses/routes.
func TestRenderCaptureAndFamily(t *testing.T) {
	// The build ships no device identity (every install registers its own), so
	// the test supplies a fixture and asserts against the literal. Asserting
	// against the global was the bug: once it is empty, "ipv6: "+global becomes
	// "ipv6: " and matches the header's own "ipv6: false".
	prevKey, prevV6 := warpPrivateKey, warpAddressV6
	warpPrivateKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	warpAddressV6 = "2001:db8::1"
	defer func() { warpPrivateKey, warpAddressV6 = prevKey, prevV6 }()
	const testV6 = "2001:db8::1"

	ce := cachedEndpoint{Endpoint: "162.159.192.1:2408"}
	run := protoRun{kind: kindWG, name: protoWG}
	base := options{mixedPort: 7890, apiPort: 9090, mtu: 1280, dns: "223.5.5.5"}

	cases := []struct {
		name    string
		mutate  func(*options)
		want    []string
		notWant []string
	}{
		{
			name:   "lan on",
			mutate: func(o *options) { o.allowLan = true },
			want:   []string{`allow-lan: true`, `bind-address: "*"`},
		},
		{
			name:   "lan off",
			mutate: func(o *options) { o.allowLan = false },
			want:   []string{"allow-lan: false", "bind-address: 127.0.0.1"},
		},
		{
			name:   "tun",
			mutate: func(o *options) { o.tunMode = true },
			want:   []string{"tun:\n  enable: true", "listen: 127.0.0.1:1053"},
		},
		{
			name:    "v4 only",
			mutate:  func(o *options) { o.family = famV4 },
			want:    []string{"ipv6: false", "ip: " + warpAddress, "allowed-ips: ['0.0.0.0/0']"},
			notWant: []string{"ipv6: " + testV6, "::/0"},
		},
		{
			name:   "v6 only",
			mutate: func(o *options) { o.family = famV6 },
			want: []string{
				"ipv6: true",
				"ipv6: " + testV6,
				"allowed-ips: ['::/0']",
			},
			notWant: []string{"ip: " + warpAddress, "0.0.0.0/0"},
		},
		{
			name:   "dual stack",
			mutate: func(o *options) { o.family = famBoth },
			want: []string{
				"ipv6: true",
				"ip: " + warpAddress,
				"ipv6: " + testV6,
				"allowed-ips: ['0.0.0.0/0', '::/0']",
			},
		},
	}

	for _, tc := range cases {
		opts := base
		tc.mutate(&opts)
		b, err := renderClientConfig(opts, ce, run)
		if err != nil {
			t.Fatalf("%s: renderClientConfig: %v", tc.name, err)
		}
		cfg := string(b)
		for _, w := range tc.want {
			if !strings.Contains(cfg, w) {
				t.Errorf("%s: config missing %q\n%s", tc.name, w, cfg)
			}
		}
		for _, w := range tc.notWant {
			if strings.Contains(cfg, w) {
				t.Errorf("%s: config unexpectedly contains %q\n%s", tc.name, w, cfg)
			}
		}
	}
}

// TestRenderBypassSplitsDNS pins the fix for "bypass mainland is still slow":
// the preset routed CN traffic direct but resolved every domain through the
// tunnel, so each page paid a WARP round trip before the direct connection even
// started. CN lookups must go to a domestic resolver, directly, and GEOIP must
// not trigger a resolve of its own.
func TestRenderBypassSplitsDNS(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", home)
	coreDirPath := filepath.Join(home, "core")
	if err := os.MkdirAll(coreDirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"geosite.dat", "geoip.metadb"} {
		if err := os.WriteFile(filepath.Join(coreDirPath, n), make([]byte, 600*1024), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	render := func(dns string) string {
		opts := options{
			mixedPort: 7890,
			apiPort:   9090,
			mtu:       1280,
			dns:       dns,
			dnsLeak:   true,
			proxyMode: modeBypass,
		}
		b, err := renderClientConfig(opts,
			cachedEndpoint{Endpoint: "162.159.192.1:2408"},
			protoRun{kind: kindWG, name: protoWG})
		if err != nil {
			t.Fatalf("renderClientConfig: %v", err)
		}
		return string(b)
	}

	cfg := render("223.5.5.5, 1.1.1.1")
	for _, want := range []string{
		"GEOSITE,cn,DIRECT",
		"GEOIP,CN,DIRECT,no-resolve",  // never resolve just to test GeoIP
		"IP-CIDR,223.5.5.5/32,DIRECT", // domestic resolver stays off the tunnel
		"IP-CIDR,1.1.1.1/32,WARP",     // foreign resolver still follows it
		`"geosite:cn": 223.5.5.5`,     // CN domains resolved domestically
		// Foreign domains are resolved abroad AND from abroad: the resolver is
		// pinned to the exit group, because an untagged one is dialled from this
		// machine — which is the leak a DNS test reports.
		`"geosite:geolocation-!cn": "https://1.1.1.1/dns-query#WARP"`,
		// The whitelist v2rayN ships, ported: QUIC dropped everywhere but a
		// mainland destination, Google always proxied, the CN DNS endpoints
		// reached directly. The exclusion is mainlandRuleSet(): GEOSITE,cn plus
		// GEOIP,CN, because a QUIC flow carries no domain and an unlisted
		// domestic (or new CDN) IP would otherwise have its HTTP/3 dropped.
		// On the fake database these tests use (1 MB of zeros, which does not
		// decode) the category list falls back to cn, so the exclusion is
		// exactly that pair.
		"AND,(AND,(DST-PORT,443),(NETWORK,UDP)),(NOT,((OR,(GEOSITE,cn),(GEOIP,CN,no-resolve)))),REJECT-DROP",
		"GEOSITE,google,WARP",
		"DOMAIN-SUFFIX,alidns.com,DIRECT",
		// LAN stays local — without this a router page or a NAS is routed
		// through the exit and simply does not answer.
		"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("bypass config missing %q\n%s", want, cfg)
		}
	}

	// Foreign-only resolvers: the user chose them, so they stay the default
	// resolver and no CN policy is invented — but the foreign half is still
	// pinned to the exit, because an untagged lookup is dialled from here.
	foreign := render("1.1.1.1, 8.8.8.8")
	if !strings.Contains(foreign, `"geosite:geolocation-!cn": "https://1.1.1.1/dns-query#WARP"`) {
		t.Errorf("foreign policy missing\n%s", foreign)
	}
	if strings.Contains(foreign, `"geosite:cn"`) {
		t.Errorf("CN policy emitted without a domestic resolver\n%s", foreign)
	}

	// Without the databases the preset must stay inert rather than emit rules
	// mihomo cannot load.
	if err := os.Remove(filepath.Join(coreDirPath, "geosite.dat")); err != nil {
		t.Fatal(err)
	}
	if noGeo := render("223.5.5.5, 1.1.1.1"); strings.Contains(noGeo, "GEOSITE,cn,DIRECT") {
		t.Errorf("geo rules emitted without geodata\n%s", noGeo)
	}
}

// TestRenderSubscriptionTunDNS pins the mode-B defect fix: the subscription
// renderer must emit the same resolver/TUN blocks as the WARP one. Before,
// sub+TUN produced a config with no tun device (zero capture) and sub mode had
// no dns block at all (leak protection and the bypass DNS split were inert).
func TestRenderSubscriptionTunDNS(t *testing.T) {
	base := options{
		mixedPort: 7890,
		apiPort:   9090,
		proxyMode: modeCustom,
		dnsLeak:   true,
		connMode:  "subscription",
		customProxies: []ProxySpec{
			{Name: "node-a", Type: "ss", Fields: map[string]any{
				"server": "1.2.3.4", "port": 8388, "cipher": "aes-128-gcm", "password": "pw",
			}},
		},
		activeProxy: "node-a",
	}

	cases := []struct {
		name    string
		mutate  func(*options)
		want    []string
		notWant []string
	}{
		{
			name:   "tun capture",
			mutate: func(o *options) { o.tunMode = true },
			want: []string{
				"dns:\n  enable: true",
				"respect-rules: true",
				"proxy-server-nameserver:",
				"listen: 127.0.0.1:1053",
				"tun:\n  enable: true",
				"auto-route: true",
				"dns-hijack:\n    - any:53",
			},
		},
		{
			name:    "system proxy capture",
			mutate:  func(o *options) {},
			want:    []string{"dns:\n  enable: true", "respect-rules: true", "nameserver:"},
			notWant: []string{"tun:\n", "dns-hijack", "listen: 127.0.0.1:1053"},
		},
		{
			name: "direct mode drops hardening",
			mutate: func(o *options) {
				o.tunMode = true
				o.proxyMode = modeDirect
			},
			want:    []string{"tun:\n  enable: true", "dns:\n  enable: true"},
			notWant: []string{"respect-rules", "dns-hijack"},
		},
	}

	for _, tc := range cases {
		opts := base
		tc.mutate(&opts)
		b, err := renderSubscriptionConfig(opts)
		if err != nil {
			t.Fatalf("%s: renderSubscriptionConfig: %v", tc.name, err)
		}
		cfg := string(b)
		for _, w := range tc.want {
			if !strings.Contains(cfg, w) {
				t.Errorf("%s: config missing %q\n%s", tc.name, w, cfg)
			}
		}
		for _, w := range tc.notWant {
			if strings.Contains(cfg, w) {
				t.Errorf("%s: config unexpectedly contains %q\n%s", tc.name, w, cfg)
			}
		}
	}
}

// The ad block is opt-in, needs geodata, and must sit between the user's own
// rule list and the preset categories: behind the list so a DIRECT row can
// exempt a false positive, ahead of the split so no category proxies an ad
// domain back in.
func TestRenderBlockAds(t *testing.T) {
	// The ad rule is a GEOSITE rule, so it only renders with loadable geodata.
	geoHome(t)
	base := options{
		mixedPort: 7890,
		apiPort:   9090,
		mtu:       1280,
		dns:       "223.5.5.5, 1.1.1.1",
		proxyMode: modeBypass,
		rules:     []RuleEntry{{Match: matchDomainSuffix, Value: "ads.example", Action: ruleActionDirect}},
	}
	ce := cachedEndpoint{Endpoint: "162.159.192.1:2408"}
	run := protoRun{kind: kindWG, name: protoWG}

	render := func(blockAds bool) string {
		opts := base
		opts.blockAds = blockAds
		b, err := renderClientConfig(opts, ce, run)
		if err != nil {
			t.Fatalf("renderClientConfig: %v", err)
		}
		return string(b)
	}

	on := render(true)
	if !strings.Contains(on, "  - GEOSITE,category-ads-all,REJECT") {
		t.Fatalf("block-ads on: ad rule missing:\n%s", on)
	}
	user := strings.Index(on, "DOMAIN-SUFFIX,ads.example,DIRECT")
	ads := strings.Index(on, "GEOSITE,category-ads-all,REJECT")
	if user < 0 || ads < 0 || user > ads {
		t.Fatalf("block-ads on: user rule must precede the ad block (user=%d ads=%d):\n%s", user, ads, on)
	}
	off := render(false)
	if strings.Contains(off, "category-ads-all") {
		t.Fatalf("block-ads off: ad rule leaked into the config:\n%s", off)
	}
}

func TestDirectDomainPolicyScopingAndCustomPin(t *testing.T) {
	ce := cachedEndpoint{Endpoint: "162.159.192.1:2408"}
	run := protoRun{kind: kindWG, name: protoWG}

	renderMode := func(mode string) string {
		opts := options{
			mixedPort: 7890,
			apiPort:   9090,
			mtu:       1280,
			dns:       "1.1.1.1",
			dnsLeak:   true,
			proxyMode: mode,
			rules:     []RuleEntry{{Match: matchDomainSuffix, Value: "intra.example", Action: ruleActionDirect}},
		}
		b, err := renderClientConfig(opts, ce, run)
		if err != nil {
			t.Fatalf("renderClientConfig(%s): %v", mode, err)
		}
		return string(b)
	}

	// Global and direct modes do not consult the user rule list, so direct
	// domain policy keys must not be emitted into nameserver-policy.
	for _, mode := range []string{modeGlobal, modeDirect} {
		out := renderMode(mode)
		if strings.Contains(out, `"+.intra.example":`) {
			t.Fatalf("%s mode leaked direct domain into nameserver-policy:\n%s", mode, out)
		}
	}

	// Custom mode falls back to defaultDomesticDNS[0] for user DIRECT domain
	// policies, so that resolver must be pinned DIRECT under respect-rules.
	custom := renderMode(modeCustom)
	if !strings.Contains(custom, `"+.intra.example": `+defaultDomesticDNS[0]) {
		t.Fatalf("custom mode missing direct domain nameserver-policy:\n%s", custom)
	}
	if !strings.Contains(custom, "IP-CIDR,223.6.6.6/32,DIRECT") {
		t.Fatalf("custom mode did not pin fallback domestic resolver DIRECT:\n%s", custom)
	}
}

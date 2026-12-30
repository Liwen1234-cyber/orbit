package main

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/xhwarp/warp-client/internal/core"
)

func TestParseRuleSpec(t *testing.T) {
	cases := []struct {
		spec   string
		match  string
		value  string
		action string
	}{
		{"domain-suffix,google.com,proxy", matchDomainSuffix, "google.com", ruleActionProxy},
		{"geosite,gfw,proxy", matchGeosite, "gfw", ruleActionProxy},
		{"youtube.com,direct", matchDomainSuffix, "youtube.com", ruleActionDirect},
		{"full:example.com", matchDomainExact, "example.com", ruleActionProxy},
		{"regexp:^.+\\.example\\.com$", matchDomainRegex, `^.+\.example\.com$`, ruleActionProxy},
		{"port:443", matchPort, "443", ruleActionProxy},
		{"ip:10.0.0.0/8", matchCIDR, "10.0.0.0/8", ruleActionProxy},
		{"https://www.example.com/path,direct", matchDomainSuffix, "www.example.com", ruleActionDirect},
	}
	for _, c := range cases {
		got, err := parseRuleSpec(c.spec, ruleActionProxy)
		if err != nil {
			t.Fatalf("%q: %v", c.spec, err)
		}
		if got.Match != c.match || got.Value != c.value || got.Action != c.action {
			t.Fatalf("%q => %+v, want %s/%s/%s", c.spec, got, c.match, c.value, c.action)
		}
	}
}

func TestRuleSpecRejectsGarbage(t *testing.T) {
	for _, spec := range []string{
		"", "nonsense,value,proxy", "port,abc,proxy", "domain-suffix,,proxy",
		"port,0,proxy", "port,65536,proxy", "port,9000-8000,proxy",
		"ip-cidr,10.0.0.0/99,proxy", "ip-cidr,not-an-ip,proxy",
		"domain-regex,[,proxy", "domain-regex,a{1,3},proxy",
	} {
		if _, err := parseRuleSpec(spec, ruleActionProxy); err == nil {
			t.Fatalf("%q was accepted", spec)
		}
	}
}

func TestMihomoRuleRendering(t *testing.T) {
	entry := func(match, value, action string) RuleEntry {
		return RuleEntry{Match: match, Value: value, Action: action}
	}
	cases := []struct {
		entry RuleEntry
		want  string
		emits bool
		geo   bool
		geoIP bool
	}{
		{entry(matchDomainSuffix, "google.com", ruleActionProxy), "DOMAIN-SUFFIX,google.com,PROXY", true, true, true},
		{entry(matchDomainExact, "a.com", ruleActionDirect), "DOMAIN,a.com,DIRECT", true, true, true},
		{entry(matchDomainKeyword, "youtube", ruleActionReject), "DOMAIN-KEYWORD,youtube,REJECT", true, true, true},
		{entry(matchDomainRegex, `^.+\.example\.com$`, ruleActionProxy), `DOMAIN-REGEX,^.+\.example\.com$,PROXY`, true, true, true},
		{entry(matchCIDR, "1.2.3.0/24", ruleActionProxy), "IP-CIDR,1.2.3.0/24,PROXY,no-resolve", true, true, true},
		{entry(matchCIDR, "2001:db8::/32", ruleActionProxy), "IP-CIDR6,2001:db8::/32,PROXY,no-resolve", true, true, true},
		{entry(matchPort, "443", ruleActionProxy), "DST-PORT,443,PROXY", true, true, true},
		{entry(matchGeosite, "gfw", ruleActionProxy), "GEOSITE,gfw,PROXY", true, true, true},
		{entry(matchGeosite, "gfw", ruleActionProxy), "", false, false, true},
		{entry(matchGeoIP, "cn", ruleActionDirect), "GEOIP,cn,DIRECT,no-resolve", true, true, true},
	}
	for _, c := range cases {
		line, emitted, err := c.entry.mihomoRule("PROXY", c.geo, c.geoIP)
		if err != nil {
			t.Fatalf("%+v: %v", c.entry, err)
		}
		if emitted != c.emits || line != c.want {
			t.Fatalf("%+v => %q %v, want %q %v", c.entry, line, emitted, c.want, c.emits)
		}
	}
}

func TestRuleJSONFlagLoadsCompoundRuleObject(t *testing.T) {
	want := RuleEntry{
		Match: matchPort, Value: "443", Action: ruleActionReject,
		Network: "udp", Protocol: "quic", Process: "Safari", Remark: "Block browser QUIC",
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	opts := options{ruleJSONSpecs: []string{string(data)}}
	if err := opts.buildRuleList(); err != nil {
		t.Fatal(err)
	}
	if len(opts.rules) != 1 || opts.rules[0].Network != "UDP" || opts.rules[0].Protocol != "quic" || opts.rules[0].Process != "Safari" {
		t.Fatalf("JSON rule was not retained: %+v", opts.rules)
	}
}

func TestMihomoRuleKeepsCompoundRuleObjectSemantics(t *testing.T) {
	entry := RuleEntry{
		Match: matchPort, Value: "443,8443", Action: ruleActionReject,
		Network: "udp", Protocol: "quic,tls", Remark: "UDP and encrypted transport block",
	}
	line, emitted, err := entry.mihomoRule("WARP", true, true)
	if err != nil || !emitted {
		t.Fatalf("compound matcher render: emitted=%v err=%v", emitted, err)
	}
	// PROTOCOL is not a Mihomo rule type: rendering it made the core reject the
	// entire config ("unsupported rule type: PROTOCOL"), taking the session with
	// it. The row keeps the field for round-tripping, applies Network instead.
	want := "AND,(AND,(OR,(DST-PORT,443),(DST-PORT,8443)),(NETWORK,UDP)),REJECT"
	if line != want {
		t.Fatalf("compound matcher = %q, want %q", line, want)
	}
	if strings.Contains(line, "PROTOCOL") {
		t.Fatalf("compound matcher still carries an unsupported PROTOCOL term: %q", line)
	}
}

func TestMihomoRuleSupportsV2rayNProcessMatcher(t *testing.T) {
	entry := RuleEntry{Match: matchDomainSuffix, Value: "example.com", Action: ruleActionProxy, Process: "Safari,/Applications/Safari.app"}
	line, emitted, err := entry.mihomoRule("WARP", true, true)
	if err != nil || !emitted {
		t.Fatalf("process matcher render: emitted=%v err=%v", emitted, err)
	}
	want := "AND,(AND,(DOMAIN-SUFFIX,example.com),(OR,(PROCESS-NAME,Safari),(PROCESS-PATH,/Applications/Safari.app))),WARP"
	if line != want {
		t.Fatalf("process matcher = %q, want %q", line, want)
	}
}

func TestRuleNormalizationValidatesCompoundMatchers(t *testing.T) {
	for _, entry := range []RuleEntry{
		{Match: matchPort, Value: "443", Action: ruleActionProxy, Network: "icmp"},
		{Match: matchDomainSuffix, Value: "example.com", Action: ruleActionProxy, Protocol: "made-up"},
	} {
		if _, err := normalizeRule(entry); err == nil {
			t.Fatalf("invalid compound rule accepted: %+v", entry)
		}
	}
}

func TestExpandDomainTokens(t *testing.T) {
	entries := expandDomainTokens(
		[]string{"google.com", "keyword:youtube", "geosite:gfw", "ip:10.0.0.0/8", "port:443", "https://x.com/a"},
		ruleActionProxy,
	)
	want := []string{
		"DOMAIN-SUFFIX,google.com",
		"DOMAIN-KEYWORD,youtube",
		"GEOSITE,gfw",
		"IP-CIDR,10.0.0.0/8",
		"DST-PORT,443",
		"DOMAIN-SUFFIX,x.com",
	}
	if len(entries) != len(want) {
		t.Fatalf("got %d entries: %+v", len(entries), entries)
	}
	for i, entry := range entries {
		line, emitted, err := entry.mihomoRule("PROXY", true, true)
		if err != nil || !emitted {
			t.Fatalf("%+v: %v %v", entry, emitted, err)
		}
		if !strings.HasPrefix(line, want[i]) {
			t.Fatalf("entry %d => %q, want prefix %q", i, line, want[i])
		}
	}
}

// Global means "everything through the exit", and that is what v2rayN does with
// its routing list: the preset ignores it. Applying user rows here made 全局 a
// fifth preset that leaked direct traffic around the tunnel.
func TestGlobalPresetIgnoresTheUserRuleList(t *testing.T) {
	rules := routeRules(options{
		proxyMode: modeGlobal,
		rules: []RuleEntry{
			{Match: matchDomainSuffix, Value: "internal.example", Action: ruleActionDirect},
			{Match: matchDomainSuffix, Value: "internal.example", Action: ruleActionReject},
		},
	}, "WARP")
	joined := strings.Join(rules, "\n")
	if strings.Contains(joined, "internal.example") {
		t.Fatalf("global preset applied a user rule:\n%s", joined)
	}
	// The guards that keep the machine usable still run before MATCH.
	if !strings.Contains(joined, "IP-CIDR,192.168.0.0/16,DIRECT,no-resolve") {
		t.Fatalf("global preset lost the LAN guard:\n%s", joined)
	}
}

func TestFinalOutboundOverridesPreset(t *testing.T) {
	if got := routingFallback(options{proxyMode: modeBypass}, "PROXY"); got != "PROXY" {
		t.Fatalf("bypass fallback = %s", got)
	}
	if got := routingFallback(options{proxyMode: modeBypass, finalOutbound: ruleActionDirect}, "PROXY"); got != "DIRECT" {
		t.Fatalf("explicit direct = %s", got)
	}
	if got := routingFallback(options{proxyMode: modeBlacklist, finalOutbound: ruleActionProxy}, "PROXY"); got != "PROXY" {
		t.Fatalf("blacklist with explicit proxy = %s", got)
	}
}

// A blacklist user expects the famous censored lists and the IP checkers to
// leave through the tunnel; without them the preset looks broken.
func TestBlacklistShipsUsefulRules(t *testing.T) {
	rules := routeRules(options{proxyMode: modeBlacklist, rulesBuilt: true}, "PROXY")
	joined := strings.Join(rules, "\n")
	for _, want := range []string{
		"DOMAIN-SUFFIX,ipinfo.io,PROXY",
		"DOMAIN-SUFFIX,dns.google,PROXY",
		"IP-CIDR,8.8.8.8/32,PROXY,no-resolve",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("blacklist rules missing %q:\n%s", want, joined)
		}
	}
}

// The renderer's output is only correct if the core accepts it. Two shapes
// broke that in practice and each one took the whole session down: a child
// matcher emitted at top level (IP-CIDR,x,no-resolve,PROXY puts "no-resolve"
// where the outbound belongs) and a PROTOCOL term, which is not a Mihomo rule
// type at all. Render every shape here and let the core parse the result.
func TestRenderedRulesParseInTheCore(t *testing.T) {
	bin := ""
	for _, candidate := range []string{
		os.Getenv("XEHN_PROBE_CORE"),
		"/Applications/XEHN.app/Contents/Helpers/core/mihomo",
		"/Users/wenli/Library/Application Support/XEHN/core/mihomo",
	} {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.Size() > 0 {
			bin = candidate
			break
		}
	}
	if bin == "" {
		t.Skip("no mihomo core on this machine")
	}
	entries := []RuleEntry{
		{Match: matchDomainSuffix, Value: "a.com,b.com", Action: ruleActionDirect},
		{Match: matchDomainExact, Value: "x.com", Action: ruleActionDirect},
		{Match: matchDomainKeyword, Value: "ads", Action: ruleActionReject},
		{Match: matchDomainRegex, Value: `^.+\.example\.com$`, Action: ruleActionDirect},
		{Match: matchCIDR, Value: "1.2.3.0/24", Action: ruleActionDirect},
		{Match: matchCIDR, Value: "2001:db8::/32", Action: ruleActionDirect},
		{Match: matchPort, Value: "1000-2000,8080", Action: ruleActionDirect},
		{Match: matchDomainSuffix, Value: "d.com", Action: ruleActionDirect, Network: "udp",
			Protocol: "quic", Process: "Safari,/Applications/Safari.app", Remark: "compound"},
	}
	var rules []string
	for _, entry := range entries {
		line, emitted, err := entry.mihomoRule("DIRECT", false, false)
		if err != nil || !emitted {
			t.Fatalf("render %+v: emitted=%v err=%v", entry, emitted, err)
		}
		rules = append(rules, line)
	}
	cfg := "mixed-port: 7991\nexternal-controller: 127.0.0.1:7992\nproxies: []\nrules:\n"
	for _, rule := range rules {
		cfg += "  - " + rule + "\n"
	}
	cfg += "  - MATCH,DIRECT\n"
	if err := core.ValidateConfig(context.Background(), bin, t.TempDir(), []byte(cfg)); err != nil {
		t.Fatalf("the core rejected the rendered rules: %v\n%s", err, cfg)
	}
}

// dataPlaneSources and the "what is my IP" checks decide two things the user
// trusts: whether the session is really connected, and which exit IP the home
// tile shows. In blacklist mode the preset's fallback is DIRECT, so any probe
// host that is not in GEOSITE,gfw answered from the local machine — the tile
// then showed the user's own address as the exit, and a tunnel that carried
// nothing still passed verification. Bypass mode has the same hole for any host
// missing from its geolocation-!cn split.
func TestTunnelProbeHostsAlwaysLeaveThroughTheExit(t *testing.T) {
	hosts := []string{"speed.cloudflare.com", "www.cloudflare.com", "api64.ipify.org", "checkip.amazonaws.com", "cdn.jsdelivr.net", "ipinfo.io"}
	for _, mode := range []string{modeBlacklist, modeBypass} {
		rules := routeRules(options{proxyMode: mode, rulesBuilt: true}, "PROXY")
		joined := strings.Join(rules, "\n")
		// First match wins, so the FIRST DOMAIN-SUFFIX rule that covers a host
		// decides where it goes.
		for _, host := range hosts {
			target, at := "", -1
			for i, line := range rules {
				parts := strings.Split(line, ",")
				if len(parts) < 3 || parts[0] != "DOMAIN-SUFFIX" {
					continue
				}
				if host == parts[1] || strings.HasSuffix(host, "."+parts[1]) {
					target, at = parts[2], i
					break
				}
			}
			if target != "PROXY" {
				t.Fatalf("%s: probe host %q resolves to %q (rule %d), not the exit:\n%s", mode, host, target, at, joined)
			}
			// And the pin has to run before the preset's own split.
			if mode == modeBypass {
				splitAt := -1
				for i, line := range rules {
					if line == "GEOSITE,cn,DIRECT" || line == "GEOIP,CN,DIRECT,no-resolve" || line == "MATCH,DIRECT" {
						splitAt = i
						break
					}
				}
				if splitAt >= 0 && at > splitAt {
					t.Fatalf("bypass: probe pin for %q sits after the CN split (rule %d), so it never matches:\n%s", host, splitAt, joined)
				}
			}
		}
	}
}

// A new probe source added to dataPlaneSources must not silently bypass the pin
// above: if it is not covered by a tunnelProbeDomain the verification request
// can leave directly and prove a dead tunnel alive.
func TestEveryDataPlaneSourceIsPinnedToTheExit(t *testing.T) {
	for _, raw := range dataPlaneSources {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			t.Fatalf("dataPlaneSources entry %q is not a URL: %v", raw, err)
		}
		host := u.Hostname()
		covered := false
		for _, d := range tunnelProbeDomains {
			if host == d || strings.HasSuffix(host, "."+d) {
				covered = true
				break
			}
		}
		if !covered {
			t.Fatalf("data-plane source %q is not pinned to the exit: add its suffix to tunnelProbeDomains", host)
		}
	}
}

// The nameserver-policy keys for user-declared DIRECT domains must mirror the
// rule list exactly: suffix rows map onto "+.domain" (itself plus subdomains),
// exact rows onto the bare name, and rows the rule engine would skip —
// disabled, non-direct, or matchers a policy key cannot express — stay out.
func TestDirectDomainPolicyKeys(t *testing.T) {
	rules := []RuleEntry{
		{Match: matchDomainSuffix, Value: "intra.example", Action: ruleActionDirect},
		{Match: matchDomainExact, Value: "Exact.Example.", Action: ruleActionDirect},
		{Match: matchDomainSuffix, Value: "disabled.example", Action: ruleActionDirect, Disabled: true},
		{Match: matchDomainSuffix, Value: "proxied.example", Action: ruleActionProxy},
		{Match: matchDomainKeyword, Value: "kw", Action: ruleActionDirect},
		{Match: matchDomainSuffix, Value: "a.example, b.example", Action: ruleActionDirect},
	}
	got := directDomainPolicyKeys(rules)
	want := []string{"+.intra.example", "exact.example", "+.a.example", "+.b.example"}
	if len(got) != len(want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("keys[%d] = %q, want %q (all: %v)", i, got[i], want[i], got)
		}
	}
}

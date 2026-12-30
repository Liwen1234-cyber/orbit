package main

import (
	"context"
	"encoding/binary"
	"github.com/xhwarp/warp-client/internal/core"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeGeositeFixture builds a protobuf file with exactly the category names
// asked for. It is the same wire shape mihomo reads: top-level repeated field
// 1, each a GeoSite message whose field 1 is the tag name and whose field 2s
// are the domains. The domains are never inspected by the reader.
func writeGeositeFixture(t *testing.T, dir string, names []string) {
	t.Helper()
	var out []byte
	writeOne := func(name string) {
		var msg []byte
		msg = appendProtoBytes(msg, 1, []byte(name))
		// One domain so the file looks like the real thing to any other reader.
		var dom []byte
		dom = appendProtoVarint(dom, 1, 2) // attribute: domain
		dom = appendProtoBytes(dom, 2, []byte("example.com"))
		msg = appendProtoBytes(msg, 2, dom)
		out = appendProtoBytes(out, 1, msg)
	}
	for _, name := range names {
		writeOne(name)
	}
	// The scanner's "this is not a geosite file" guard trips below a handful of
	// decoded names, which is the right protection for a real database but not
	// for a purpose-built fixture. Pad with plausible filler categories.
	for i := len(names); i < 12; i++ {
		writeOne("fixture-pad-" + string(rune('a'+i)))
	}
	// The readiness gate (core.GeoDataReady) requires both files above 512 KB.
	// Pad the geosite fixture to that floor with an unknown top-level field a
	// reader skips, and write a metadb-sized blob beside it.
	if less := 600*1024 - len(out); less > 0 {
		pad := make([]byte, less)
		// A field number no reader uses, so the scan skips each zero byte as a
		// varint field rather than misreading a length. Cheaper: pad with a
		// single unknown length-delimited field of `less` bytes.
		out = appendProtoBytes(out, 15, pad)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), out, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "geoip.metadb"), make([]byte, 600*1024), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendProtoBytes(dst []byte, field uint64, value []byte) []byte {
	dst = appendProtoVarintRaw(dst, field<<3|2)
	dst = appendProtoVarintRaw(dst, uint64(len(value)))
	return append(dst, value...)
}

func appendProtoVarint(dst []byte, field, value uint64) []byte {
	dst = appendProtoVarintRaw(dst, field<<3|0)
	return appendProtoVarintRaw(dst, value)
}

func appendProtoVarintRaw(dst []byte, v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return append(dst, buf[:n]...)
}

// categoryHome points the renderer at a core dir whose geosite.dat carries the
// named categories, so the category-gated presets see a realistic database.
func categoryHome(t *testing.T, names ...string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", home)
	writeGeositeFixture(t, filepath.Join(home, "core"), names)
	// The cache is keyed by path+size+mtime; a fresh home is a fresh key.
}

func TestGeositeReaderDecodesCategories(t *testing.T) {
	home := t.TempDir()
	writeGeositeFixture(t, filepath.Join(home, "core"), []string{"cn", "apple-cn", "gfw", "category-ai-!cn"})
	names, err := geositeCategoryNames(filepath.Join(home, "core"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cn", "apple-cn", "gfw", "category-ai-!cn"} {
		if !names[want] {
			t.Errorf("category %q missing from scan: %v", want, names)
		}
	}
}

// A database that does not decode must fall back to the historical rule set,
// never emit a category it could not confirm: mihomo fails the whole config on
// an unknown list ("list … not found in geosite.dat", verified with -t).
func TestCategoryFallbackOnUnreadableDatabase(t *testing.T) {
	geoHome(t) // 1 MB of zeros: passes the size floor, decodes to nothing
	if got := mainlandCategories(); len(got) != 1 || got[0] != "cn" {
		t.Fatalf("mainlandCategories on a garbage database = %v, want [cn]", got)
	}
	if got := availableCategories(proxyServiceCategories); len(got) != 2 || got[0] != "gfw" {
		t.Fatalf("proxy categories on a garbage database = %v, want legacy [gfw greatfire]", got)
	}
}

// The bypass preset routes the extra mainland categories DIRECT and names the
// same categories in the DNS policy and the QUIC exclusion. This is the split
// the user reads as "some domestic and Apple traffic is proxied".
func TestBypassRoutesExtraMainlandCategoriesDirect(t *testing.T) {
	categoryHome(t, "cn", "apple-cn", "geolocation-cn", "gfw", "greatfire")
	rules := strings.Join(routeRules(options{proxyMode: modeBypass, rulesBuilt: true}, "PROXY"), "\n")
	for _, want := range []string{
		"GEOSITE,cn,DIRECT",
		"GEOSITE,apple-cn,DIRECT",
		"GEOSITE,geolocation-cn,DIRECT",
		"GEOSITE,geolocation-!cn,PROXY",
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("bypass rules missing %q:\n%s", want, rules)
		}
	}
	// Order: apple-cn/geolocation-cn must be DIRECT before the catch-all proxy,
	// or a proxied-apple-cn host would never reach the direct rule. First match
	// wins, so the DIRECT lines have to come first.
	direct := strings.Index(rules, "GEOSITE,apple-cn,DIRECT")
	catchAll := strings.Index(rules, "GEOSITE,geolocation-!cn,PROXY")
	if direct < 0 || catchAll < 0 || direct > catchAll {
		t.Fatalf("mainland category sits after the proxy catch-all (direct=%d catchAll=%d):\n%s", direct, catchAll, rules)
	}

	// The QUIC exclusion has to name the same set, or a direct Apple host has
	// its HTTP/3 dropped.
	quic := ""
	for _, line := range strings.Split(rules, "\n") {
		if strings.Contains(line, "REJECT-DROP") && strings.Contains(line, "DST-PORT,443") {
			quic = line
			break
		}
	}
	for _, want := range []string{"GEOSITE,cn", "GEOSITE,apple-cn", "GEOSITE,geolocation-cn"} {
		if !strings.Contains(quic, want) {
			t.Errorf("QUIC exclusion missing %q: %s", want, quic)
		}
	}
}

func TestBypassDNSPolicyCoversEveryMainlandCategory(t *testing.T) {
	categoryHome(t, "cn", "apple-cn", "geolocation-cn", "gfw")
	opts := options{
		mixedPort: 7890, apiPort: 9090, mtu: 1280, tunMode: true,
		tunDevice: "XEHN-test", proxyMode: modeBypass, dnsLeak: true,
	}
	var b strings.Builder
	writeDNSAndTun(&b, opts, dnsEgressGroup(opts))
	out := b.String()
	for _, want := range []string{
		`"geosite:cn":`,
		`"geosite:apple-cn":`,
		`"geosite:geolocation-cn":`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("DNS policy missing %q:\n%s", want, out)
		}
	}
}

// The blacklist preset proxies the censored lists plus the ordinary foreign
// services they leave out (npmjs, pypi, gitlab, slack, the AI providers), and
// none of those curated categories may pull in a mainland domain.
func TestBlacklistProxiesCommonForeignServices(t *testing.T) {
	categoryHome(t, "cn", "gfw", "greatfire", "category-ai-!cn", "github", "openai", "anthropic", "telegram")
	rules := strings.Join(routeRules(options{proxyMode: modeBlacklist, rulesBuilt: true}, "PROXY"), "\n")
	for _, want := range []string{
		"GEOSITE,gfw,PROXY",
		"GEOSITE,greatfire,PROXY",
		"GEOSITE,category-ai-!cn,PROXY",
		"GEOSITE,github,PROXY",
		"GEOSITE,openai,PROXY",
		"GEOSITE,anthropic,PROXY",
		"GEOSITE,telegram,PROXY",
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("blacklist rules missing %q:\n%s", want, rules)
		}
	}
}

// A database that carries no curated category must leave the blacklist preset
// exactly as it was: gfw and greatfire, nothing else.
func TestBlacklistKeepsLegacyRuleSetOnSparseDatabase(t *testing.T) {
	categoryHome(t, "cn", "gfw", "greatfire")
	rules := strings.Join(routeRules(options{proxyMode: modeBlacklist, rulesBuilt: true}, "PROXY"), "\n")
	if !strings.Contains(rules, "GEOSITE,gfw,PROXY") || !strings.Contains(rules, "GEOSITE,greatfire,PROXY") {
		t.Fatalf("legacy categories lost:\n%s", rules)
	}
	for _, absent := range []string{"category-ai-!cn", "GEOSITE,github,", "GEOSITE,openai,"} {
		if strings.Contains(rules, absent) {
			t.Errorf("curated category %q emitted although the database lacks it:\n%s", absent, rules)
		}
	}
}

// The rendered category rules must parse in the real core. Run against the
// installed database when one is present; skip otherwise (CI has no geodata).
func TestCategoryRulesParseInTheCore(t *testing.T) {
	bin := firstExisting(
		os.Getenv("XEHN_PROBE_CORE"),
		"/Users/wenli/Library/Application Support/Orbit/core/mihomo",
		"/Applications/XEHN.app/Contents/Helpers/core/mihomo",
	)
	geoDir := firstExistingDir(
		"/Users/wenli/Library/Application Support/Orbit/core",
		"/Users/wenli/Library/Application Support/XEHN/core",
	)
	if bin == "" || geoDir == "" {
		t.Skip("no mihomo core or geodata on this machine")
	}
	// Never validate inside the installed core dir: ValidateConfig writes
	// config.yaml into the work dir, and pointing it at the user's live session
	// directory would overwrite the running config (and fails outright when the
	// sandbox hides that path). Stage the databases into a scratch dir instead.
	home := t.TempDir()
	scratch := filepath.Join(home, "core")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"geosite.dat", "geoip.metadb"} {
		data, rerr := os.ReadFile(filepath.Join(geoDir, name))
		if rerr != nil {
			t.Skipf("cannot read %s: %v", name, rerr)
		}
		if werr := os.WriteFile(filepath.Join(scratch, name), data, 0o644); werr != nil {
			t.Fatal(werr)
		}
	}
	t.Setenv("WARP_CLIENT_HOME", home)
	opts := options{mixedPort: 7890, apiPort: 9090, mtu: 1280, tunMode: true,
		tunDevice: "XEHN-test", proxyMode: modeBypass, dnsLeak: true}
	cfg, err := renderClientConfig(opts, cachedEndpoint{Endpoint: "1.2.3.4:2408"}, protoRun{kind: kindWG, name: protoWG})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if err := core.ValidateConfig(context.Background(), bin, scratch, cfg); err != nil {
		t.Fatalf("core rejected bypass config: %v\n%s", err, cfg)
	}
	bl := opts
	bl.proxyMode = modeBlacklist
	cfg, err = renderClientConfig(bl, cachedEndpoint{Endpoint: "1.2.3.4:2408"}, protoRun{kind: kindWG, name: protoWG})
	if err != nil {
		t.Fatalf("render blacklist: %v", err)
	}
	if err := core.ValidateConfig(context.Background(), bin, scratch, cfg); err != nil {
		t.Fatalf("core rejected blacklist config: %v\n%s", err, cfg)
	}
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if fi, err := os.Stat(p); err == nil && fi.Size() > 0 && !fi.IsDir() {
			return p
		}
	}
	return ""
}

func firstExistingDir(paths ...string) string {
	for _, p := range paths {
		if fi, err := os.Stat(filepath.Join(p, "geosite.dat")); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// Blacklist mode resolved every name through the exit: baidu.com went to
// 8.8.8.8 over the tunnel, then connected DIRECT to an edge chosen for Japan.
// Mainland names must resolve domestically here too; foreign lookups keep the
// configured default list exactly as before.
func TestBlacklistDNSResolvesMainlandDomestically(t *testing.T) {
	categoryHome(t, "cn", "apple-cn", "geolocation-cn", "gfw", "greatfire")
	opts := options{
		mixedPort: 7890, apiPort: 9090, mtu: 1280, tunMode: true,
		tunDevice: "XEHN-test", proxyMode: modeBlacklist, dnsLeak: true,
	}
	var b strings.Builder
	writeDNSAndTun(&b, opts, dnsEgressGroup(opts))
	out := b.String()
	for _, want := range []string{
		`"geosite:cn":`,
		`"geosite:apple-cn":`,
		`"geosite:geolocation-cn":`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("blacklist DNS policy missing %q:\n%s", want, out)
		}
	}
	// The foreign half is NOT split: blacklist's unmatched traffic is DIRECT and
	// its default resolver list is the user's own choice.
	if strings.Contains(out, `"geosite:geolocation-!cn"`) {
		t.Errorf("blacklist gained a foreign nameserver-policy it should not have:\n%s", out)
	}
	if !strings.Contains(out, "  nameserver:\n    - 8.8.8.8\n") {
		t.Errorf("blacklist lost its configured default resolvers:\n%s", out)
	}
}

// The mainland DNS policy asks the built-in domestic DoH for every mainland
// name. Its own address must be pinned DIRECT in both split presets, or (when
// geoip data is missing in bypass) the resolver query itself rides the tunnel.
func TestMainlandResolverPinnedDirectWithoutGeoIP(t *testing.T) {
	prev := geoIPTrusted.Load()
	geoIPTrusted.Store(false) // simulate a truncated metadb, as validateGeoOnStart would
	t.Cleanup(func() { geoIPTrusted.Store(prev) })
	for _, mode := range []string{modeBypass, modeBlacklist} {
		geoHome(t)
		rules := strings.Join(routeRules(options{proxyMode: mode, rulesBuilt: true, dnsLeak: true}, "PROXY"), "\n")
		for _, want := range []string{
			"IP-CIDR,223.6.6.6/32,DIRECT",
			"IP-CIDR,1.12.12.12/32,DIRECT",
		} {
			if !strings.Contains(rules, want) {
				t.Errorf("%s: mainland resolver not pinned direct, missing %q:\n%s", mode, want, rules)
			}
		}
		if strings.Contains(rules, "GEOIP,CN,DIRECT") {
			t.Errorf("%s: GEOIP rule rendered although geoip data is garbage:\n%s", mode, rules)
		}
	}
}

// Router admin pages, plex.direct and ts.net are asked for by name. Their
// hostnames are in geolocation-!cn (router.asus.com and ts.net literally are),
// so privateRules' CIDRs never see them and bypass sent the router's own page
// through the relay. The domain half of the LAN guard must run before the
// preset split in every preset that has one.
func TestPrivateDomainRulesKeepLanAdminPagesDirect(t *testing.T) {
	categoryHome(t, "cn", "apple-cn", "geolocation-cn", "gfw", "private")
	for _, mode := range []string{modeBypass, modeBlacklist, modeGlobal} {
		rules := routeRules(options{proxyMode: mode, rulesBuilt: true}, "PROXY")
		idx := -1
		for i, line := range rules {
			if line == "GEOSITE,private,DIRECT" {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("%s: lan admin domains are not pinned direct:\n%s", mode, strings.Join(rules, "\n"))
		}
		// Before the preset's own catch-all. Global's catch-all is appended by
		// the renderer, so only the two split presets have an in-list one.
		if mode == modeBypass {
			if cn := indexOfLine(rules, "GEOSITE,geolocation-!cn,PROXY"); cn >= 0 && idx > cn {
				t.Fatalf("bypass: private rule after the proxy catch-all:\n%s", strings.Join(rules, "\n"))
			}
		}
	}
}

// A database without the private category must not gain the rule: mihomo
// rejects the whole config over an unknown list.
func TestPrivateDomainRulesSkipMissingCategory(t *testing.T) {
	categoryHome(t, "cn", "gfw")
	rules := strings.Join(routeRules(options{proxyMode: modeBypass, rulesBuilt: true}, "PROXY"), "\n")
	if strings.Contains(rules, "GEOSITE,private") {
		t.Fatalf("private rule emitted although the database lacks the category:\n%s", rules)
	}
}

func indexOfLine(lines []string, want string) int {
	for i, line := range lines {
		if line == want {
			return i
		}
	}
	return -1
}

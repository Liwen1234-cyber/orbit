package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The mainland half of the split is more than GEOSITE,cn. Measured against the
// shipped geosite.dat (2026-12, 1571 categories):
//
//   - apple-cn adds 141 domains that are served from mainland CDNs but are NOT
//     in cn (adcdownload.apple.com, mesu.apple.com, swcdn.apple.com, the app
//     store API). They are in geolocation-!cn instead, so the bypass preset
//     sent every iOS/macOS update through the relay: slow for a 2 GB update,
//     and pointless when Apple's CDN is the faster endpoint in-country.
//   - geolocation-cn adds 210 domains beyond cn (2345.com, baifendian.com, the
//     wide ad/CDN tail that ships in the cn geolocation list). Proxied today.
//
// Routing those DIRECT is only half the fix: the QUIC exclusion and the DNS
// policy have to name the same set, otherwise a direct-routed Apple host has
// its HTTP/3 dropped by the QUIC guard and resolves through the exit DoH. That
// is why the three call sites go through mainlandCategories() instead of each
// hard-coding GEOSITE,cn.
//
// A category that the local database does not carry cannot be emitted at all:
// mihomo rejects the whole config with "list … not found in geosite.dat"
// (verified with -t), which would read as "the tunnel will not start". So the
// set is filtered by what the file actually contains, parsed below.
// geositePrivateCategory is the local-network category: router admin pages
// (routerlogin.com, router.asus.com, tplogin.cn, miwifi.com), Plex's
// plex.direct, Tailscale's ts.net, adguard's local host. When a user in
// bypass mode opens 192.168.1.1 by name, the request is a domain, not an IP:
// privateRules' CIDRs never see it. Most of these names are in
// geolocation-!cn — router.asus.com and ts.net literally are — so the preset
// sent the router's own admin page through the relay. GEOSITE,private is the
// missing piece; privateRules keeps its CIDRs and the two suffixes it had
// always had, for databases that predate the category.
const geositePrivateCategory = "private"

var mainlandCategoryCandidates = []string{"cn", "apple-cn", "geolocation-cn"}

// proxyBlacklistCategories are the categories the blacklist preset proxies and,
// correspondingly, the ones whose QUIC it drops.
var proxyBlacklistCategories = []string{"gfw", "greatfire"}

// proxyServiceCategories are added to the blacklist preset on top of gfw: the
// ordinary foreign services a mainland connection cannot reach directly but
// that the censored-domain lists do not bother to name. Measured increments on
// the shipped geosite.dat (domains added beyond gfw+greatfire): category-ai-!cn
// +193 (all the AI providers and their CDN/signing hosts), github +58,
// openai +23, anthropic +15, telegram +7. All of them were checked against the
// mainland lists first: category-ai-!cn's only overlap is its own *-cn entries
// (kimi.ai, minimax.io), which are not in geolocation-cn; the rest add nothing
// from cn.
var proxyServiceCategories = []string{
	"category-ai-!cn", "github", "openai", "anthropic", "telegram",
}

// mergeCategories concatenates lists, dropping duplicates while keeping order.
// The first list's entries (the always-present gfw set) must win when the
// database happens to carry a category twice.
func mergeCategories(lists ...[]string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range lists {
		for _, name := range list {
			name = strings.ToLower(strings.TrimSpace(name))
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// geoCategoryCache memoises the category names of one geosite.dat, keyed by
// size and mtime like core.geoCheck: a re-download invalidates it, and the
// connect path may ask several times per render.
var geoCategoryCache struct {
	mu    sync.Mutex
	key   string
	names map[string]bool
	err   error
}

// geositeCategoryNames returns the lower-cased category names inside the
// geosite.dat of dir. The file is the standard protobuf shape: repeated field 1
// carries a GeoSite message whose field 1 is the category name. Only names are
// decoded, not domains — 4.4 MB of protobuf takes a few milliseconds to scan
// and nothing else here needs the entries.
func geositeCategoryNames(dir string) (map[string]bool, error) {
	path := filepath.Join(dir, "geosite.dat")
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	key := path + ":" + fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
	geoCategoryCache.mu.Lock()
	defer geoCategoryCache.mu.Unlock()
	if geoCategoryCache.key == key {
		return geoCategoryCache.names, geoCategoryCache.err
	}
	names, perr := scanGeositeNames(path)
	geoCategoryCache.key, geoCategoryCache.names, geoCategoryCache.err = key, names, perr
	return names, perr
}

func scanGeositeNames(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, 2048)
	// Each iteration consumes one top-level field. A geosite file is a single
	// message with repeated field 1, but tolerating unknown top-level fields
	// costs nothing and keeps this working if the writer adds one.
	for i := 0; i < len(data); {
		field, wt, n := readProtoKey(data[i:])
		if n <= 0 {
			return nil, fmt.Errorf("geosite.dat: bad field tag at offset %d", i)
		}
		i += n
		if wt != 2 {
			skip, n := skipProtoValue(data[i:], wt)
			if n <= 0 {
				return nil, fmt.Errorf("geosite.dat: truncated value at offset %d", i)
			}
			i += skip
			continue
		}
		ln, n := binary.Uvarint(data[i:])
		if n <= 0 || ln > uint64(len(data)-i-n) {
			return nil, fmt.Errorf("geosite.dat: truncated message at offset %d", i)
		}
		i += n
		payload := data[i : i+int(ln)]
		i += int(ln)
		if field == 1 {
			if name := geositeMessageName(payload); name != "" {
				names[strings.ToLower(name)] = true
			}
		}
	}
	// A parse that yields a handful of names means the format is not what this
	// reader expects; report it rather than silently shrinking the split.
	if len(names) < 10 {
		return nil, fmt.Errorf("geosite.dat: only %d categories decoded", len(names))
	}
	return names, nil
}

// geositeMessageName extracts country_code (field 1, bytes) from one GeoSite
// message, stopping at the first repeated domain block.
func geositeMessageName(payload []byte) string {
	for i := 0; i < len(payload); {
		field, wt, n := readProtoKey(payload[i:])
		if n <= 0 {
			return ""
		}
		i += n
		if wt != 2 {
			skip, n := skipProtoValue(payload[i:], wt)
			if n <= 0 {
				return ""
			}
			i += skip
			continue
		}
		ln, n := binary.Uvarint(payload[i:])
		if n <= 0 || ln > uint64(len(payload)-i-n) {
			return ""
		}
		i += n
		if field == 1 {
			return string(payload[i : i+int(ln)])
		}
		i += int(ln)
	}
	return ""
}

func readProtoKey(b []byte) (field uint64, wt uint64, n int) {
	key, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, 0
	}
	return key >> 3, key & 7, n
}

// skipProtoValue advances past a non-length-delimited value of wire type wt.
func skipProtoValue(b []byte, wt uint64) (int, int) {
	switch wt {
	case 0: // varint
		_, n := binary.Uvarint(b)
		return n, n
	case 1: // fixed64
		if len(b) < 8 {
			return 0, 0
		}
		return 8, 8
	case 5: // fixed32
		if len(b) < 4 {
			return 0, 0
		}
		return 4, 4
	}
	return 0, 0
}

// localCategorySet returns the category names the installed database carries,
// and whether the file could be read at all. "known=false" is not "no
// categories": it means the file is missing or was not in the expected shape,
// and the caller must fall back to its historical list rather than silently
// dropping rules (a truncated file is caught elsewhere, before the render).
func localCategorySet() (names map[string]bool, known bool) {
	dir, err := coreDir()
	if err != nil {
		return nil, false
	}
	names, err = geositeCategoryNames(dir)
	if err != nil {
		return nil, false
	}
	return names, true
}

// mainlandCategories is the ordered list of categories routed DIRECT in the
// bypass preset, restricted to what the local geosite.dat can resolve. "cn" is
// always present: every shipped database has it, and the preset's DNS policy
// depends on it. When the file cannot be parsed only "cn" is returned — the
// legacy behaviour — so a database this reader does not understand still runs
// the split it always ran.
func mainlandCategories() []string {
	names, known := localCategorySet()
	if !known {
		return []string{"cn"}
	}
	out := make([]string, 0, len(mainlandCategoryCandidates))
	for _, name := range mainlandCategoryCandidates {
		if name == "cn" || names[name] {
			out = append(out, name)
		}
	}
	return out
}

// availableCategories filters a candidate list to what the database carries.
// An unparsable database falls back to the legacy pair, which every shipped
// database has always carried.
func availableCategories(candidates []string) []string {
	names, known := localCategorySet()
	if !known {
		return legacyProxyCategories
	}
	out := make([]string, 0, len(candidates))
	for _, name := range candidates {
		if names[name] {
			out = append(out, name)
		}
	}
	return out
}

// legacyProxyCategories is what the blacklist preset proxied before the curated
// set existed. It is the fallback when geosite.dat cannot be parsed.
var legacyProxyCategories = []string{"gfw", "greatfire"}

// geoCategoryPresent reports whether the local database carries one category.
// "Unreadable" answers no: emitting a rule for a missing list fails the whole
// config, while skipping one only costs the domains it would have added.
func geoCategoryPresent(name string) bool {
	names, known := localCategorySet()
	return known && names[strings.ToLower(name)]
}

// privateDomainRules is the domain half of the LAN guard. Router admin pages
// (routerlogin.com, router.asus.com, tplogin.cn, miwifi.com), Plex's
// plex.direct and Tailscale's ts.net are asked for by name, so privateRules'
// CIDRs never match them — and several of those names live in
// geolocation-!cn, which sent the router's own page through the relay in
// bypass mode. It goes before user rules and the preset split, exactly like
// the rest of the LAN guard, and is emitted in every preset that reads
// geodata (global included: "everything through the exit" does not cover the
// box that is the exit's own gateway).
func privateDomainRules(geoReady bool) []string {
	if !geoReady || !geoCategoryPresent(geositePrivateCategory) {
		return nil
	}
	return []string{"GEOSITE," + geositePrivateCategory + ",DIRECT"}
}

// mainlandRuleSet renders the mainland half as one matcher expression:
// "GEOSITE,cn" or "OR,(GEOSITE,cn),(GEOSITE,apple-cn),(GEOIP,CN,no-resolve)".
// It returns "" when no geo data is on disk, and the QUIC guard then has no
// safe exclusion to build — the caller drops it in favour of blocking all QUIC.
func mainlandRuleSet(geo, geoIP bool) string {
	if !geo {
		return ""
	}
	exprs := make([]string, 0, len(mainlandCategoryCandidates)+1)
	for _, name := range mainlandCategories() {
		exprs = append(exprs, "GEOSITE,"+name)
	}
	if geoIP {
		// no-resolve: without it mihomo resolves the target just to test GeoIP,
		// and that lookup travels through the tunnel — the exact per-domain
		// round trip this preset is supposed to avoid. Inside the logical rule
		// the child form carries no target (verified with -t).
		exprs = append(exprs, "GEOIP,CN,no-resolve")
	}
	switch len(exprs) {
	case 0:
		return ""
	case 1:
		return exprs[0]
	}
	parts := make([]string, 0, len(exprs))
	for _, e := range exprs {
		parts = append(parts, "("+e+")")
	}
	return "OR," + strings.Join(parts, ",")
}

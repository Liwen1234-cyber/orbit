package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// RuleEntry is one Mihomo-backed desktop rule: one typed matcher with ORed
// comma-separated values, optional ANDed network/protocol/process predicates,
// and one outbound action. It intentionally models only the v2rayN RuleObject
// fields that can be mapped onto XEHN's WARP exit and Mihomo inbounds.
type RuleEntry struct {
	Match    string `json:"match"`
	Value    string `json:"value"`
	Action   string `json:"action"`
	Network  string `json:"network,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Process  string `json:"process,omitempty"`
	Remark   string `json:"remark,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

const (
	ruleActionProxy  = "proxy"
	ruleActionDirect = "direct"
	ruleActionReject = "reject"

	matchDomainSuffix  = "domain-suffix"
	matchDomainExact   = "domain"
	matchDomainKeyword = "domain-keyword"
	matchDomainRegex   = "domain-regex"
	matchGeosite       = "geosite"
	matchGeoIP         = "geoip"
	matchCIDR          = "ip-cidr"
	matchPort          = "port"
)

// ruleMatchLabels is what the desktop picker offers, in display order.
var ruleMatchLabels = []string{
	matchDomainSuffix,
	matchDomainExact,
	matchDomainKeyword,
	matchDomainRegex,
	matchGeosite,
	matchGeoIP,
	matchCIDR,
	matchPort,
}

// normalizeRuleMatch accepts the short spellings a person types ("suffix",
// "keyword", "ip") as well as the canonical ones, so a hand-written
// settings.json is not silently ignored.
func normalizeRuleMatch(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case matchDomainSuffix, "suffix", "domain:", "domain-suffix:":
		return matchDomainSuffix, nil
	case matchDomainExact, "full", "full:", "domain-full":
		return matchDomainExact, nil
	case matchDomainKeyword, "keyword", "keyword:", "domain-keyword:":
		return matchDomainKeyword, nil
	case matchDomainRegex, "regexp", "regexp:", "regex", "regex:":
		return matchDomainRegex, nil
	case matchGeosite, "geosite:":
		return matchGeosite, nil
	case matchGeoIP, "geoip:":
		return matchGeoIP, nil
	case matchCIDR, "ip", "cidr", "ip-cidr6", "ip:":
		return matchCIDR, nil
	case matchPort, "dst-port", "port:":
		return matchPort, nil
	}
	return "", fmt.Errorf("unknown rule match %q (want one of %s)", raw, strings.Join(ruleMatchLabels, ", "))
}

func normalizeRuleAction(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ruleActionProxy, "proxied", "proxy:":
		return ruleActionProxy, nil
	case ruleActionDirect, "bypass", "direct:":
		return ruleActionDirect, nil
	case ruleActionReject, "block", "reject:":
		return ruleActionReject, nil
	}
	return "", fmt.Errorf("unknown rule action %q (want proxy, direct or reject)", raw)
}

// parseRuleSpec reads "match,value,action" as the CLI and the app send it. Two
// fields mean "value,action"; one field means a domain suffix that is proxied.
func parseRuleSpec(spec string, defaultAction string) (RuleEntry, error) {
	parts := strings.Split(spec, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if defaultAction == "" {
		defaultAction = ruleActionProxy
	}
	entry := RuleEntry{Action: defaultAction}
	switch len(parts) {
	case 3:
		entry.Match, entry.Value, entry.Action = parts[0], parts[1], parts[2]
	case 2:
		entry.Value, entry.Action = parts[0], parts[1]
	case 1:
		// A bare token may still carry a type prefix ("full:example.com"), so it
		// goes through the same splitter the legacy domain fields use.
		entry = ruleFromToken(parts[0], defaultAction)
	default:
		return RuleEntry{}, fmt.Errorf("rule %q: want match,value,action", spec)
	}
	return normalizeRule(entry)
}

func normalizeRule(e RuleEntry) (RuleEntry, error) {
	if strings.TrimSpace(e.Value) == "" {
		return RuleEntry{}, fmt.Errorf("rule has an empty value")
	}
	match := e.Match
	if strings.TrimSpace(match) == "" {
		match = matchDomainSuffix
	}
	m, err := normalizeRuleMatch(match)
	if err != nil {
		return RuleEntry{}, err
	}
	action, err := normalizeRuleAction(e.Action)
	if err != nil {
		return RuleEntry{}, err
	}
	values := splitRuleValues(e.Value)
	if m == matchDomainRegex {
		values = []string{strings.TrimSpace(e.Value)}
	} else {
		values, err = strictRuleValues(e.Value)
		if err != nil {
			return RuleEntry{}, err
		}
	}
	if len(values) == 0 || (len(values) == 1 && values[0] == "") {
		return RuleEntry{}, fmt.Errorf("rule has an empty value")
	}
	for i, value := range values {
		if strings.ContainsAny(value, "\r\n\t") {
			return RuleEntry{}, fmt.Errorf("rule values cannot contain line breaks or tabs")
		}
		if m != matchDomainRegex && strings.ContainsAny(value, " #") {
			return RuleEntry{}, fmt.Errorf("rule values cannot contain spaces or YAML comment markers")
		}
		if m == matchDomainSuffix || m == matchDomainExact || m == matchDomainKeyword {
			// Only domain values may be stripped of scheme and path; doing that to
			// a CIDR would silently widen the rule. Comma-separated alternatives
			// are normalized individually, like v2rayN's domain array.
			value = cleanDomain(value)
		}
		if value == "" {
			return RuleEntry{}, fmt.Errorf("rule has an empty value")
		}
		if m == matchPort && !validPortSpec(value) {
			return RuleEntry{}, fmt.Errorf("rule port %q: use 1-65535 or an ascending range such as 1000-2000", value)
		}
		if m == matchDomainRegex {
			if strings.Contains(value, " #") || strings.ContainsAny(value, "\r\n\t") {
				return RuleEntry{}, fmt.Errorf("regular expressions cannot contain YAML comments or control whitespace")
			}
			if strings.Contains(value, ",") {
				return RuleEntry{}, fmt.Errorf("domain regular expressions cannot contain commas in Mihomo rule syntax")
			}
			if _, err := regexp.Compile(value); err != nil {
				return RuleEntry{}, fmt.Errorf("invalid domain regular expression %q: %w", value, err)
			}
		}
		if m == matchCIDR {
			if _, _, err := net.ParseCIDR(value); err != nil {
				return RuleEntry{}, fmt.Errorf("rule IP network %q: %w", value, err)
			}
		}
		values[i] = value
	}
	network, err := normalizeRuleChoices(e.Network, map[string]string{"tcp": "TCP", "udp": "UDP"})
	if err != nil {
		return RuleEntry{}, fmt.Errorf("rule network: %w", err)
	}
	protocol, err := normalizeRuleChoices(e.Protocol, map[string]string{
		"http": "http", "tls": "tls", "quic": "quic", "stun": "stun", "dns": "dns",
		"bittorrent": "bittorrent", "dtls": "dtls", "ssh": "ssh", "rdp": "rdp", "socks5": "socks5",
	})
	if err != nil {
		return RuleEntry{}, fmt.Errorf("rule protocol: %w", err)
	}
	process, err := normalizeRuleTextChoices(e.Process)
	if err != nil {
		return RuleEntry{}, fmt.Errorf("rule process: %w", err)
	}
	return RuleEntry{
		Match: m, Value: strings.Join(values, ","), Action: action,
		Network: network, Protocol: protocol, Process: process,
		Remark: strings.TrimSpace(e.Remark), Disabled: e.Disabled,
	}, nil
}

func splitRuleValues(raw string) []string {
	var values []string
	for _, value := range strings.Split(raw, ",") {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func strictRuleValues(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			return nil, fmt.Errorf("comma-separated rule values cannot be empty")
		}
		values = append(values, value)
	}
	return values, nil
}

func normalizeRuleChoices(raw string, allowed map[string]string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	values, err := strictRuleValues(raw)
	if err != nil {
		return "", err
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		canonical, ok := allowed[strings.ToLower(value)]
		if !ok {
			return "", fmt.Errorf("unsupported value %q", value)
		}
		if !seen[canonical] {
			seen[canonical] = true
			out = append(out, canonical)
		}
	}
	return strings.Join(out, ","), nil
}

func normalizeRuleTextChoices(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	values, err := strictRuleValues(raw)
	if err != nil {
		return "", err
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if strings.ContainsAny(value, "\r\n\t") || strings.Contains(value, "#") {
			return "", fmt.Errorf("contains a line break, tab, or YAML comment marker")
		}
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return strings.Join(out, ","), nil
}

// cleanDomain turns whatever was pasted into a bare host or keyword: a full
// URL, a trailing slash or a leading dot all end up as the same rule.
func cleanDomain(raw string) string {
	v := strings.TrimSpace(raw)
	if i := strings.Index(v, "://"); i >= 0 {
		v = v[i+3:]
	}
	if i := strings.IndexAny(v, "/?#"); i >= 0 {
		v = v[:i]
	}
	v = strings.TrimPrefix(v, ".")
	return strings.TrimSpace(v)
}

func validPortSpec(v string) bool {
	parts := strings.Split(v, "-")
	if len(parts) < 1 || len(parts) > 2 {
		return false
	}
	start, err := strconv.Atoi(parts[0])
	if err != nil || start < 1 || start > 65535 {
		return false
	}
	if len(parts) == 1 {
		return true
	}
	end, err := strconv.Atoi(parts[1])
	return err == nil && end >= start && end <= 65535
}

func ruleTarget(action, egress string) string {
	switch action {
	case ruleActionDirect:
		return "DIRECT"
	case ruleActionReject:
		return "REJECT"
	default:
		return egress
	}
}

// mihomoRule renders one ordered rule. Multiple values within the selected
// matcher are alternatives; network/protocol/process filters are additional
// conjunctive conditions, matching v2rayN's RuleObject behavior.
func (e RuleEntry) mihomoRule(egress string, geoOK, geoIPOK bool) (string, bool, error) {
	entry, err := normalizeRule(e)
	if err != nil {
		return "", false, err
	}
	values := splitRuleValues(entry.Value)
	if entry.Match == matchDomainRegex {
		values = []string{entry.Value}
	}
	// A matcher is rendered twice in two different grammars: inside a logical
	// rule a child is (TYPE,value[,no-resolve]) with no target, while a
	// standalone rule is TYPE,value,target[,no-resolve]. Emitting the child form
	// at top level puts "no-resolve" where Mihomo expects the outbound and it
	// aborts the whole config with `proxy [no-resolve] not found`.
	type matcher struct {
		kind      string
		value     string
		noResolve bool
	}
	base := make([]matcher, 0, len(values))
	for _, value := range values {
		m := matcher{value: value}
		switch entry.Match {
		case matchDomainSuffix:
			m.kind = "DOMAIN-SUFFIX"
		case matchDomainExact:
			m.kind = "DOMAIN"
		case matchDomainKeyword:
			m.kind = "DOMAIN-KEYWORD"
		case matchDomainRegex:
			m.kind = "DOMAIN-REGEX"
		case matchGeosite:
			if !geoOK {
				return "", false, nil
			}
			m.kind = "GEOSITE"
		case matchGeoIP:
			if !geoIPOK {
				return "", false, nil
			}
			m.kind, m.noResolve = "GEOIP", true
		case matchCIDR:
			m.kind, m.noResolve = "IP-CIDR", true
			if strings.Contains(value, ":") {
				m.kind = "IP-CIDR6"
			}
		case matchPort:
			m.kind = "DST-PORT"
		default:
			return "", false, fmt.Errorf("unknown rule match %q", entry.Match)
		}
		base = append(base, m)
	}
	if len(base) == 0 {
		return "", false, fmt.Errorf("rule has no match values")
	}
	child := func(m matcher) string {
		s := m.kind + "," + m.value
		if m.noResolve {
			s += ",no-resolve"
		}
		return s
	}
	standalone := func(m matcher, target string) string {
		s := m.kind + "," + m.value + "," + target
		if m.noResolve {
			s += ",no-resolve"
		}
		return s
	}

	childBase := make([]string, 0, len(base))
	for _, m := range base {
		childBase = append(childBase, child(m))
	}
	conditions := []string{mihomoAnyExpression(childBase)}
	if entry.Network != "" {
		conditions = append(conditions, mihomoAnyExpression(prefixedRuleValues("NETWORK", entry.Network)))
	}
	if entry.Protocol != "" {
		// Mihomo has no application-layer protocol matcher: PROTOCOL,http is
		// rejected outright with `unsupported rule type: PROTOCOL`, which takes
		// the whole config (and therefore the whole session) down. v2rayN's
		// field is kept in the rule so the row round-trips through export and
		// the editor, but it cannot narrow a Mihomo rule; the transport half is
		// still available through Network (TCP/UDP).
		fmt.Fprintf(os.Stderr, "routing rule %q: this core cannot match application protocol %q; the row is applied without it\n",
			entry.Value, entry.Protocol)
	}
	if entry.Process != "" {
		processRules := make([]string, 0)
		for _, process := range splitRuleValues(entry.Process) {
			kind := "PROCESS-NAME"
			if strings.ContainsAny(process, `/\`) {
				kind = "PROCESS-PATH"
			}
			processRules = append(processRules, kind+","+process)
		}
		conditions = append(conditions, mihomoAnyExpression(processRules))
	}
	for i := range conditions {
		conditions[i] = "(" + conditions[i] + ")"
	}
	condition := conditions[0]
	for _, next := range conditions[1:] {
		condition = "(AND," + condition + "," + next + ")"
	}
	target := ruleTarget(entry.Action, egress)
	// Preserve the compact, broadly compatible Clash syntax when a row has
	// just one predicate; use Mihomo's logical matcher only for compound rows.
	if len(conditions) == 1 && len(base) == 1 {
		return standalone(base[0], target), true, nil
	}
	return "AND," + condition + "," + target, true, nil
}

func prefixedRuleValues(kind, raw string) []string {
	values := splitRuleValues(raw)
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, kind+","+value)
	}
	return out
}

func mihomoAnyExpression(expressions []string) string {
	if len(expressions) == 1 {
		return expressions[0]
	}
	parts := make([]string, 0, len(expressions))
	for _, expression := range expressions {
		parts = append(parts, "("+expression+")")
	}
	return "OR," + strings.Join(parts, ",")
}

// expandDomainTokens upgrades the two legacy free-text lists ("google.com,
// keyword:youtube, geosite:gfw") into entries, so the old fields gain the new
// grammar without a migration step.
func expandDomainTokens(tokens []string, action string) []RuleEntry {
	out := make([]RuleEntry, 0, len(tokens))
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if normalized, err := normalizeRule(ruleFromToken(token, action)); err == nil {
			out = append(out, normalized)
		}
	}
	return out
}

// ruleFromToken splits the v2rayN style type prefixes off a bare value.
// geosite:/geoip:/keyword:/full:/domain:/ip:/port: keep their meaning, a bare
// value is a domain suffix, and anything containing a slash is a CIDR.
func isCIDR(value string) bool {
	_, _, err := net.ParseCIDR(value)
	return err == nil
}

func ruleFromToken(token string, action string) RuleEntry {
	token = strings.TrimSpace(token)
	entry := RuleEntry{Action: action}
	// A pasted URL is a domain, not a CIDR, even though it contains slashes.
	if i := strings.Index(token, "://"); i >= 0 {
		entry.Match, entry.Value = matchDomainSuffix, cleanDomain(token)
		return entry
	}
	lower := strings.ToLower(token)
	switch {
	case strings.HasPrefix(lower, "geosite:"):
		entry.Match, entry.Value = matchGeosite, strings.TrimSpace(token[len("geosite:"):])
	case strings.HasPrefix(lower, "geoip:"):
		entry.Match, entry.Value = matchGeoIP, strings.TrimSpace(token[len("geoip:"):])
	case strings.HasPrefix(lower, "keyword:"):
		entry.Match, entry.Value = matchDomainKeyword, strings.TrimSpace(token[len("keyword:"):])
	case strings.HasPrefix(lower, "regexp:"):
		entry.Match, entry.Value = matchDomainRegex, strings.TrimSpace(token[len("regexp:"):])
	case strings.HasPrefix(lower, "full:"):
		entry.Match, entry.Value = matchDomainExact, strings.TrimSpace(token[len("full:"):])
	case strings.HasPrefix(lower, "domain:"):
		entry.Match, entry.Value = matchDomainSuffix, strings.TrimSpace(token[len("domain:"):])
	case strings.HasPrefix(lower, "ip:"):
		entry.Match, entry.Value = matchCIDR, strings.TrimSpace(token[len("ip:"):])
	case strings.HasPrefix(lower, "port:"):
		entry.Match, entry.Value = matchPort, strings.TrimSpace(token[len("port:"):])
	case isCIDR(token):
		entry.Match, entry.Value = matchCIDR, token
	default:
		entry.Match, entry.Value = matchDomainSuffix, token
	}
	return entry
}

// withRuleList returns opts with the CLI rule specs and the two legacy domain
// fields folded into the ordered list. Rendering is reached from the GUI, the
// CLI and the tests, so the merge cannot be left to one caller: the domain
// fields stopped being rendered directly when the rule list took over.
func withRuleList(opts options) options {
	_ = opts.buildRuleList()
	return opts
}

// buildRuleList parses the CLI specs and folds in the legacy domain fields once.
// Called by the connect path and by the settings page's option assembly.
func (o *options) buildRuleList() error {
	if o.rulesBuilt {
		return nil
	}
	if len(o.ruleSpecs) > 0 && len(o.ruleJSONSpecs) > 0 {
		return fmt.Errorf("use either --rule or --rule-json, not both, to keep rule order unambiguous")
	}
	for _, spec := range o.ruleSpecs {
		entry, err := parseRuleSpec(spec, ruleActionProxy)
		if err != nil {
			return err
		}
		o.rules = append(o.rules, entry)
	}
	for _, raw := range o.ruleJSONSpecs {
		var entry RuleEntry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			return fmt.Errorf("decode routing rule: %w", err)
		}
		entry, err := normalizeRule(entry)
		if err != nil {
			return err
		}
		o.rules = append(o.rules, entry)
	}
	if o.finalOutbound != "" {
		action, err := normalizeRuleAction(o.finalOutbound)
		if err != nil {
			return err
		}
		o.finalOutbound = action
	}
	o.applyLegacyDomainLists()
	o.rulesBuilt = true
	return nil
}

// applyLegacyDomainLists folds the two comma separated fields into the ordered
// rule list. Proxy entries stay first, which is the documented precedence when
// a domain appears in both lists.
func (o *options) applyLegacyDomainLists() {
	if len(o.domainProxy) > 0 {
		o.rules = append(o.rules, expandDomainTokens(o.domainProxy, ruleActionProxy)...)
	}
	// domainDirect is a user-declared DIRECT exception, and it applies in every
	// preset that consults the rule list: in bypass it beats the CN split, and
	// in blacklist it is the only way to carve a domain out of the proxy
	// categories (a censored category the user reaches direct). The preset's
	// fallback is untouched — only the listed names change behaviour.
	if len(o.domainDirect) > 0 {
		o.rules = append(o.rules, expandDomainTokens(o.domainDirect, ruleActionDirect)...)
	}
}

// directDomainPolicyKeys collects literal domain keys for mihomo's
// nameserver-policy from every enabled DIRECT rule: a suffix row becomes
// "+.domain" (itself plus subdomains), an exact row the bare name. Keyword and
// regex rows have no policy-key equivalent, and a geosite row is already
// covered by the preset's own policy keys, so neither is emitted here.
func directDomainPolicyKeys(rules []RuleEntry) []string {
	keys := make([]string, 0, len(rules))
	seen := map[string]bool{}
	for _, entry := range rules {
		if entry.Disabled || entry.Action != ruleActionDirect {
			continue
		}
		var kind string
		switch entry.Match {
		case matchDomainSuffix:
			kind = "+."
		case matchDomainExact:
			kind = ""
		default:
			continue
		}
		for _, v := range splitRuleValues(entry.Value) {
			k := kind + strings.ToLower(strings.TrimSuffix(strings.TrimSpace(v), "."))
			if k == "+." || k == "" || seen[k] {
				continue
			}
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

// overseasResolverDomains/IPs are the public resolvers a blacklist user expects
// to leave through the tunnel: resolving through the exit is the difference
// between "the site is reachable" and "it resolves to a poisoned answer".
var overseasResolverDomains = []string{
	"cloudflare-dns.com", "one.one.one.one", "dns.google", "adguard-dns.com",
	"opendns.com", "umbrella.com", "quad9.net", "yandex.net",
}

var overseasResolverIPs = []string{
	"1.1.1.1", "1.0.0.1", "8.8.8.8", "8.8.4.4", "9.9.9.9", "149.112.112.112",
	"94.140.14.14", "94.140.15.15", "208.67.222.222", "208.67.220.220", "77.88.8.8",
}

var overseasResolverCIDR6 = []string{
	"2606:4700:4700::1111/128", "2001:4860:4860::8888/128", "2620:fe::9/128",
	"2a10:50c0::ad1:ff/128", "2620:119:35::35/128",
}

// selfCheckDomains are the "what is my IP" services. A preset that does not
// proxy them reports the local address and the tunnel looks broken, which is
// exactly the report that started this list.
var selfCheckDomains = []string{
	"ip.sb", "ipinfo.io", "ipapi.co", "ip-api.com", "ipwho.is",
	"ifconfig.me", "icanhazip.com", "ipify.org", "myip.com",
}

// tunnelProbeDomains are the hosts that must leave through the exit in every
// preset that has one: the "what is my IP" services above, plus the data-plane
// sources connect and the health guard prove a session with (dataPlaneSources).
//
// Why every preset and not only blacklist: blacklist's fallback is DIRECT, so a
// probe host missing from GEOSITE,gfw answered from this machine. Measured on a
// macOS session: speed.cloudflare.com/meta answered with the user's own China
// Telecom address and the home tile printed it as the exit IP of a Japanese
// node, while the same answer proved a tunnel "alive" that the user's browser
// could not load a page through. Bypass mode has the same hole for any probe
// host that is not in its geolocation-!cn split.
var tunnelProbeDomains = append(append([]string{}, selfCheckDomains...),
	// dataPlaneSources hosts (suffixes, so www.cloudflare.com is covered).
	"speed.cloudflare.com", "cloudflare.com", "checkip.amazonaws.com",
	// The reachability backstop in dataPlaneSources: a static CDN object that
	// proves bytes cross the tunnel, so it must cross the tunnel to prove it.
	"cdn.jsdelivr.net",
)

// tunnelProbeRules pins those hosts to egress, first in the rule list so no
// preset split and no user rule can send a probe out directly.
func tunnelProbeRules(egress string) []string {
	out := make([]string, 0, len(tunnelProbeDomains))
	for _, d := range tunnelProbeDomains {
		out = append(out, "DOMAIN-SUFFIX,"+d+","+egress)
	}
	return out
}

// parseRuleBatch parses pasted Clash (`TYPE,VALUE,ACTION[,no-resolve]`),
// v2rayN (`domain:`, `full:`, `keyword:`, `regexp:`, `geosite:`, `geoip:`),
// and bare domain/CIDR lines into validated RuleEntry rows. It is the single
// canonical batch-import parser shared by Windows, macOS, and Linux frontends.
func parseRuleBatch(raw, defaultAction string) (parsed []RuleEntry, skipped int) {
	fallbackAction, err := normalizeRuleAction(defaultAction)
	if err != nil {
		fallbackAction = ruleActionDirect
	}
	parsed = []RuleEntry{}

	mapClashAction := func(tok string) string {
		switch strings.ToUpper(strings.TrimSpace(tok)) {
		case "DIRECT", "PASS":
			return ruleActionDirect
		case "REJECT", "REJECT-DROP", "BLOCK":
			return ruleActionReject
		default:
			return ruleActionProxy
		}
	}

	v2Mappings := []struct {
		prefix string
		match  string
	}{
		{"domain:", matchDomainSuffix},
		{"full:", matchDomainExact},
		{"keyword:", matchDomainKeyword},
		{"regexp:", matchDomainRegex},
		{"geosite:", matchGeosite},
		{"geoip:", matchGeoIP},
	}

	for _, rawLine := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		remark := ""
		if idx := strings.Index(line, " #"); idx >= 0 {
			remark = strings.TrimSpace(line[idx+2:])
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "- ") {
			line = strings.TrimSpace(line[2:])
		}

		// 1. Clash rule: TYPE,VALUE[,ACTION[,no-resolve]]
		parts := strings.Split(line, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) >= 2 {
			kind := strings.ToUpper(parts[0])
			val := parts[1]
			act := fallbackAction
			if len(parts) >= 3 && parts[2] != "" {
				act = mapClashAction(parts[2])
			}
			var mappedMatch string
			switch kind {
			case "DOMAIN-SUFFIX":
				mappedMatch = matchDomainSuffix
			case "DOMAIN":
				mappedMatch = matchDomainExact
			case "DOMAIN-KEYWORD":
				mappedMatch = matchDomainKeyword
			case "DOMAIN-REGEX":
				mappedMatch = matchDomainRegex
			case "GEOSITE":
				mappedMatch = matchGeosite
			case "GEOIP":
				mappedMatch = matchGeoIP
			case "IP-CIDR", "IP-CIDR6":
				mappedMatch = matchCIDR
			case "DST-PORT":
				mappedMatch = matchPort
			}
			if mappedMatch != "" && val != "" {
				if norm, err := normalizeRule(RuleEntry{
					Match:  mappedMatch,
					Value:  val,
					Action: act,
					Remark: remark,
				}); err == nil {
					parsed = append(parsed, norm)
					continue
				}
			}
		}

		// 2. v2rayN prefix syntax: domain:, full:, keyword:, regexp:, geosite:, geoip:
		lower := strings.ToLower(line)
		matchedV2 := false
		for _, m := range v2Mappings {
			if strings.HasPrefix(lower, m.prefix) {
				matchedV2 = true
				val := strings.TrimSpace(line[len(m.prefix):])
				if val != "" {
					if norm, err := normalizeRule(RuleEntry{
						Match:  m.match,
						Value:  val,
						Action: fallbackAction,
						Remark: remark,
					}); err == nil {
						parsed = append(parsed, norm)
						break
					}
				}
				skipped++
				break
			}
		}
		if matchedV2 {
			continue
		}

		// 3. Bare CIDR or bare domain fallback
		if strings.Contains(line, "/") {
			if norm, err := normalizeRule(RuleEntry{
				Match:  matchCIDR,
				Value:  line,
				Action: fallbackAction,
				Remark: remark,
			}); err == nil {
				parsed = append(parsed, norm)
				continue
			}
		}
		if !strings.Contains(line, " ") && !strings.Contains(line, ",") && strings.Contains(line, ".") {
			if norm, err := normalizeRule(RuleEntry{
				Match:  matchDomainSuffix,
				Value:  line,
				Action: fallbackAction,
				Remark: remark,
			}); err == nil {
				parsed = append(parsed, norm)
				continue
			}
		}
		skipped++
	}
	return parsed, skipped
}

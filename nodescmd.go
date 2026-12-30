package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// nodesGroup is the flags `nodes` needs: the subscription to read and whether to
// measure. Keeping them separate from connectGroup matters because -sub there
// switches the whole run into subscription mode, while here it only names the
// source to inspect.
var nodesGroup = flagGroup{"Subscription", []flagSpec{
	{"", "sub", "URL", "Clash subscription to list nodes from"},
	{"", "delay", "", "measure HTTP delay through every node (starts a throwaway core on private ports)"},
	{"", "json", "", "print JSON instead of a table, for the desktop app"},
	{"", "only", "NAME", "restrict the run to one node (name, unique fragment, or 1-based index)"},
	{"", "cached", "", "use the local subscription copy instead of fetching (one-node tests do not need a refresh)"},
}}

func setupNodesFlags(fs *flag.FlagSet, o *options) {
	fs.StringVar(&o.subURL, "sub", "", "")
	fs.BoolVar(&o.nodesDelay, "delay", false, "")
	fs.BoolVar(&o.nodesJSON, "json", false, "")
	fs.StringVar(&o.nodesOnly, "only", "", "")
	fs.BoolVar(&o.nodesCached, "cached", false, "")
}

// subNodeRow is what the macOS app renders: one row per proxy in the
// subscription. DelayMS is 0 for "not measured", which the app draws as a dash.
type subNodeRow struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	DelayMS int    `json:"delay_ms"`
	Failed  bool   `json:"failed"`
	Country string `json:"country,omitempty"`
	// Index is the 1-based position in the subscription, matching the number
	// accepted by -sub-node and --only even when rows are sorted by delay.
	Index int `json:"index,omitempty"`
	// Server/Port are what the "copy address" and "test this node" actions in
	// the desktop list need; secrets are never included.
	Server string `json:"server,omitempty"`
	Port   int    `json:"port,omitempty"`
}

func runNodesCmd(ctx context.Context, opts options) error {
	if opts.subURL == "" {
		return fmt.Errorf("nodes needs -sub URL")
	}
	// Testing one node is not a refresh: the row the user clicked came from the
	// cached list, so re-fetching the whole subscription first (8–60 s) only
	// delays the answer. --cached uses the local copy when there is one, and
	// falls back to the network when there is not.
	var raw []byte
	fromCache := false
	if opts.nodesCached {
		if e, ok := loadCachedSubscription(opts.subURL); ok {
			raw = []byte(e.Body)
			fromCache = true
		}
	}
	if raw == nil {
		fetched, err := FetchSubscription(ctx, opts.subURL, 30*time.Second)
		if err != nil {
			return fmt.Errorf("fetch subscription: %w", err)
		}
		raw = fetched
	}
	parsed, err := ParseSubscription(raw)
	if err != nil {
		return fmt.Errorf("parse subscription: %w", err)
	}
	if len(parsed.Proxies) == 0 {
		return fmt.Errorf("subscription carries no proxies")
	}
	// The node page's Load button is the app's refresh action, and it lands
	// here. Keep the connect-time cache in step so the Connect that follows
	// does not pay for this fetch a second time. A --cached run must NOT rewrite
	// the entry: re-saving the same body would move FetchedAt forward and let a
	// per-node test keep a stale list alive past its 12 h window forever.
	if !fromCache {
		_ = saveCachedSubscription(opts.subURL, raw)
	}
	onlyRowIndex := 0
	if opts.nodesOnly != "" {
		onlyIsIndex := false
		if n, aerr := strconv.Atoi(strings.TrimSpace(opts.nodesOnly)); aerr == nil {
			onlyRowIndex, onlyIsIndex = n, true
		}
		name, serr := selectSubscriptionNode(parsed.Proxies, opts.nodesOnly)
		if serr != nil {
			return serr
		}
		kept := make([]ProxySpec, 0, 1)
		for i, p := range parsed.Proxies {
			if p.Name == name && (!onlyIsIndex || i+1 == onlyRowIndex) {
				kept = append(kept, p)
				break
			}
		}
		parsed.Proxies = kept
	}

	logf := func(s string) {
		if !opts.nodesJSON {
			fmt.Fprintln(os.Stderr, s)
			return
		}
		// The app reads stdout as JSON, so progress goes to stderr either way.
		fmt.Fprintln(os.Stderr, s)
	}

	delays := map[string]int{}
	failed := map[string]bool{}
	countries := map[string]string{}
	if opts.nodesDelay {
		rep, derr := runSubscriptionDelayTest(ctx, parsed.Proxies, logf)
		if derr != nil {
			return fmt.Errorf("measure nodes: %w", derr)
		}
		delays, failed, countries = rep.MS, rep.Failed, rep.CC
	}

	rows := buildNodeRows(parsed.Proxies, delays, failed, countries)
	if onlyRowIndex > 0 && len(rows) == 1 {
		rows[0].Index = onlyRowIndex
	}

	if opts.nodesJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	fmt.Fprintf(os.Stdout, "%-32s %-12s %-9s %-6s %s\n", "NAME", "TYPE", "DELAY", "COUNTRY", "STATE")
	for _, r := range rows {
		delay := "-"
		if r.DelayMS > 0 {
			delay = fmt.Sprintf("%dms", r.DelayMS)
		}
		state := "ok"
		if r.Failed {
			state = "failed"
		} else if r.DelayMS == 0 {
			state = "untested"
		}
		fmt.Fprintf(os.Stdout, "%-32s %-12s %-9s %-6s %s\n", r.Name, r.Type, delay, r.Country, state)
	}
	return nil
}

// buildNodeRows turns parsed proxies plus any measurement into the rows the app
// draws: one entry per proxy, measured ones first in delay order, untested last.
func buildNodeRows(proxies []ProxySpec, delays map[string]int, failed map[string]bool, countries map[string]string) []subNodeRow {
	rows := make([]subNodeRow, 0, len(proxies))
	for i, p := range proxies {
		row := subNodeRow{Name: p.Name, Type: p.Type, DelayMS: delays[p.Name], Failed: failed[p.Name], Country: countries[p.Name], Index: i + 1}
		if srv, ok := p.Fields["server"].(string); ok {
			row.Server = srv
		}
		switch v := p.Fields["port"].(type) {
		case int:
			row.Port = v
		case int64:
			row.Port = int(v)
		case float64:
			row.Port = int(v)
		}
		// Without a measurement pass the list still has to show where each node
		// lands: providers encode it in the remark ("Hong Kong-9", "天诚 JP ..."),
		// which is exactly what v2rayN shows before any delay test.
		if row.Country == "" {
			row.Country = guessCountryFromName(p.Name)
		}
		if row.DelayMS == 0 && p.DelayMS > 0 {
			row.DelayMS = p.DelayMS
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		ai, aj := rows[i].DelayMS, rows[j].DelayMS
		if (ai == 0) != (aj == 0) {
			return aj == 0
		}
		return ai < aj
	})
	return rows
}

// countryNameHints maps the tokens providers put in node names onto ISO codes.
// Longer tokens come first so "新加坡" wins over "新" and "Hong Kong" over "HK".
var countryNameHints = []struct {
	token string
	code  string
}{
	{"hong kong", "HK"}, {"hongkong", "HK"}, {"香港", "HK"},
	{"united states", "US"}, {"los angeles", "US"}, {"美国", "US"}, {"洛杉矶", "US"},
	{"united kingdom", "GB"}, {"英国", "GB"},
	{"japan", "JP"}, {"tokyo", "JP"}, {"osaka", "JP"}, {"日本", "JP"}, {"东京", "JP"}, {"大阪", "JP"},
	{"singapore", "SG"}, {"新加坡", "SG"}, {"狮城", "SG"},
	{"taiwan", "TW"}, {"台湾", "TW"}, {"台北", "TW"},
	{"korea", "KR"}, {"seoul", "KR"}, {"韩国", "KR"}, {"首尔", "KR"},
	{"germany", "DE"}, {"frankfurt", "DE"}, {"德国", "DE"},
	{"netherlands", "NL"}, {"荷兰", "NL"},
	{"france", "FR"}, {"法国", "FR"},
	{"turkey", "TR"}, {"土耳其", "TR"},
	{"russia", "RU"}, {"俄罗斯", "RU"},
	{"philippines", "PH"}, {"菲律宾", "PH"},
	{"thailand", "TH"}, {"泰国", "TH"},
	{"vietnam", "VN"}, {"越南", "VN"},
	{"malaysia", "MY"}, {"马来西亚", "MY"},
	{"indonesia", "ID"}, {"印度尼西亚", "ID"},
	{"india", "IN"}, {"印度", "IN"},
	{"brazil", "BR"}, {"巴西", "BR"},
	{"australia", "AU"}, {"澳大利亚", "AU"}, {"澳洲", "AU"},
	{"canada", "CA"}, {"加拿大", "CA"},
	{"arab", "AE"}, {"迪拜", "AE"}, {"dubai", "AE"},
}

// guessCountryFromName reads a region out of a node remark. It is deliberately
// conservative: an unrecognised name stays empty rather than inventing a code,
// and the measurement pass overwrites the guess whenever it has a real answer.
func guessCountryFromName(name string) string {
	lower := strings.ToLower(name)
	for _, h := range countryNameHints {
		if strings.Contains(lower, h.token) {
			return h.code
		}
	}
	// Short ASCII codes are matched only as whole tokens ("JP 35.72..."), so a
	// random two-letter sequence inside a hostname cannot produce a country.
	for _, f := range strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(f) != 2 {
			continue
		}
		up := strings.ToUpper(f)
		if regionCodes[up] {
			return up
		}
	}
	return ""
}

// regionCodes is the set of two-letter codes the hint matcher accepts.
var regionCodes = func() map[string]bool {
	m := map[string]bool{}
	for _, c := range []string{"HK", "JP", "SG", "US", "GB", "TW", "KR", "DE", "NL", "FR", "TR", "RU", "PH", "TH", "VN", "MY", "ID", "IN", "BR", "AU", "CA", "AE", "CN", "MO", "SE", "CH", "IT", "ES", "PL", "FI", "NO", "DK", "IE", "AT", "BE", "CZ", "UA", "KZ", "ZA", "EG", "SA", "IL", "MX", "AR", "CL", "NZ", "PK", "BD", "LK", "NP", "KH", "LA", "MM", "MN"} {
		m[c] = true
	}
	return m
}()

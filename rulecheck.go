package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/xhwarp/warp-client/internal/core"
)

// A user rule the core cannot parse costs the whole configuration, and mihomo
// does not say which rule it choked on: one bad row reads as "the tunnel will
// not come up", not as "this row is wrong". The proxy path already settles that
// by asking the core (see pruneUnloadableProxies); the rule list did not, so a
// single PROTOCOL row or a misplaced no-resolve sank every session.
//
// Rows are rendered against DIRECT here, never against the session's exit: the
// probe config has no proxy groups, and `proxy [PROXY] not found` would be a
// false accusation against a perfectly good rule.
func pruneUnloadableUserRules(ctx context.Context, bin string, entries []RuleEntry, logf func(string)) []RuleEntry {
	if len(entries) == 0 {
		return entries
	}
	dir, err := os.MkdirTemp("", "orbit-rulecheck-")
	if err != nil {
		return entries
	}
	defer os.RemoveAll(dir)
	geo, geoIP := stageGeoForProbe(dir)

	render := func(kept []RuleEntry) []string {
		lines := make([]string, 0, len(kept))
		for _, entry := range kept {
			line, emitted, err := entry.mihomoRule("DIRECT", geo, geoIP)
			if err != nil || !emitted {
				// A row that cannot be rendered locally is dropped before it can
				// reach the core; the renderer already logged the reason.
				continue
			}
			lines = append(lines, line)
		}
		return lines
	}

	enabled := make([]RuleEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.Disabled {
			enabled = append(enabled, entry)
		}
	}
	if len(enabled) == 0 {
		return entries
	}
	if verr := core.ValidateConfig(ctx, bin, dir, ruleProbeConfig(render(enabled))); verr == nil {
		return entries
	} else if logf != nil {
		logf("规则校验: 整份配置被内核拒绝，逐条排查自定义规则（" + condense(verr.Error()) + "）")
	}

	bad := make(map[int]bool)
	for index, entry := range enabled {
		if verr := core.ValidateConfig(ctx, bin, dir, ruleProbeConfig(render([]RuleEntry{entry}))); verr != nil {
			bad[index] = true
			if logf != nil {
				logf(fmt.Sprintf("跳过无效规则 %q：%s", entry.Value, condense(verr.Error())))
			}
		}
	}
	if len(bad) == 0 {
		// Every row parses alone but the combination does not: most likely a
		// GEOIP/GEOSITE rule whose data is missing here although it exists in
		// the session's own working directory. Keep the list as it was.
		return entries
	}
	kept := make([]RuleEntry, 0, len(entries))
	seen := 0
	for _, entry := range entries {
		if entry.Disabled {
			kept = append(kept, entry)
			continue
		}
		if !bad[seen] {
			kept = append(kept, entry)
		}
		seen++
	}
	return kept
}

// ruleProbeConfig wraps rendered rules in the smallest config the core accepts.
// -t parses only, so these ports are never bound.
func ruleProbeConfig(lines []string) []byte {
	var b strings.Builder
	b.WriteString("mixed-port: 7915\nexternal-controller: 127.0.0.1:7916\nproxies: []\nrules:\n")
	for _, line := range lines {
		b.WriteString("  - " + line + "\n")
	}
	b.WriteString("  - MATCH,DIRECT\n")
	return []byte(b.String())
}

// stageGeoForProbe copies the geodatabases next to the probe config, because
// -t resolves GEOIP/GEOSITE against its own working directory and would try to
// download them otherwise. It reports which databases are actually usable.
func stageGeoForProbe(dir string) (geo, geoIP bool) {
	src, err := coreDir()
	if err != nil {
		return false, false
	}
	site := filepath.Join(dir, "geosite.dat")
	if copyGeoFile(filepath.Join(src, "geosite.dat"), site) {
		geo = true
	}
	if copyGeoFile(filepath.Join(src, "geoip.metadb"), filepath.Join(dir, "geoip.metadb")) {
		geoIP = true
	} else if copyGeoFile(filepath.Join(src, "geoip.dat"), filepath.Join(dir, "geoip.dat")) {
		geoIP = true
	}
	// A missing database makes the renderer skip its rules, which keeps the probe
	// honest about everything else instead of blaming a row for missing data.
	return geo, geoIP
}

func copyGeoFile(from, to string) bool {
	info, err := os.Stat(from)
	if err != nil || info.Size() < 512*1024 {
		return false
	}
	in, err := os.Open(from)
	if err != nil {
		return false
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return false
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return false
	}
	return true
}

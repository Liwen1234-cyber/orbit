package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/xhwarp/warp-client/internal/core"
)

func coreValidate(t *testing.T, bin, dir string, cfg []byte) error {
	t.Helper()
	return core.ValidateConfig(context.Background(), bin, dir, cfg)
}

func probeCorePath(t *testing.T) string {
	t.Helper()
	for _, candidate := range []string{
		os.Getenv("XEHN_PROBE_CORE"),
		"/Applications/XEHN.app/Contents/Helpers/core/mihomo",
		"/Users/wenli/Library/Application Support/XEHN/core/mihomo",
	} {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.Size() > 0 {
			return candidate
		}
	}
	t.Skip("no mihomo core on this machine")
	return ""
}

// Good rows must survive: the check exists to drop what the core refuses, not
// to quietly empty a working rule list.
func TestPruneUserRulesKeepsWhatTheCoreAccepts(t *testing.T) {
	bin := probeCorePath(t)
	entries := []RuleEntry{
		{Match: matchDomainSuffix, Value: "example.com", Action: ruleActionDirect},
		{Match: matchDomainKeyword, Value: "ads", Action: ruleActionReject},
		{Match: matchCIDR, Value: "10.9.0.0/16", Action: ruleActionDirect},
		{Match: matchPort, Value: "8000-8100", Action: ruleActionDirect},
		{Match: matchDomainSuffix, Value: "skip.me", Action: ruleActionDirect, Disabled: true},
	}
	var notes []string
	kept := pruneUnloadableUserRules(context.Background(), bin, entries, func(s string) { notes = append(notes, s) })
	if len(kept) != len(entries) {
		t.Fatalf("kept %d of %d rules, notes=%v", len(kept), len(entries), notes)
	}
	for _, note := range notes {
		if strings.Contains(note, "跳过无效规则") {
			t.Fatalf("a valid rule was dropped: %v", notes)
		}
	}
}

// Disabled rows are filters, not traffic: they must come back untouched.
func TestPruneUserRulesLeavesDisabledRowsAlone(t *testing.T) {
	bin := probeCorePath(t)
	entries := []RuleEntry{{Match: matchDomainSuffix, Value: "x.com", Action: ruleActionReject, Disabled: true}}
	kept := pruneUnloadableUserRules(context.Background(), bin, entries, nil)
	if len(kept) != 1 || !kept[0].Disabled {
		t.Fatalf("disabled row was altered: %+v", kept)
	}
}

// The probe has to be able to fail, or dropping rows would never trigger. These
// are the two shapes the old renderer emitted; both must be refused here.
func TestRuleProbeConfigRejectsBadRows(t *testing.T) {
	bin := probeCorePath(t)
	dir := t.TempDir()
	for _, row := range []string{
		"PROTOCOL,quic,DIRECT",
		"IP-CIDR,1.2.3.0/24,no-resolve,DIRECT",
	} {
		if err := coreValidate(t, bin, dir, ruleProbeConfig([]string{row})); err == nil {
			t.Fatalf("probe accepted an unloadable row: %s", row)
		}
	}
	if err := coreValidate(t, bin, dir, ruleProbeConfig([]string{"DOMAIN-SUFFIX,a.com,DIRECT"})); err != nil {
		t.Fatalf("probe rejected a valid row: %v", err)
	}
}

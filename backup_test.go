package main

import (
	"strings"
	"testing"
)

func TestConfigBackupRoundTrip(t *testing.T) {
	orig := defaultSettings()
	orig.Proto = protoMASQUE
	orig.MixedPort = 10808
	orig.ProxyMode = modeBlacklist
	orig.DomainProxy = "openai.com,github.com"
	orig.DomainDirect = "intranet.local"
	orig.OpenVPN = true
	orig.OpenVPNRegion = "JP"
	orig.CaptureMode = captureTun
	orig.AllowLan = true
	orig.Rules = []RuleEntry{
		{Match: matchDomainSuffix, Value: "enabled.example", Action: ruleActionProxy},
		{Match: matchDomainSuffix, Value: "disabled.example", Action: ruleActionProxy, Disabled: true},
	}
	orig.SubSources = []SubSource{
		{ID: "sub-1", Name: "ProviderA", URL: "https://example.com/sub?token=abc", Kind: "url"},
	}
	orig.ActiveSub = "sub-1"

	raw, err := encodeConfigBackup(orig)
	if err != nil {
		t.Fatalf("encodeConfigBackup: %v", err)
	}
	// macOS requires both keys to decode the backup: nodeFilter is a
	// non-optional String there, and a disabled rule must survive the trip as
	// enabled=false rather than resurrecting.
	if !strings.Contains(string(raw), `"nodeFilter"`) {
		t.Fatalf("export missing nodeFilter key:\n%s", raw)
	}
	if !strings.Contains(string(raw), `"enabled": false`) {
		t.Fatalf("export missing enabled=false for the disabled rule:\n%s", raw)
	}
	parsed, err := decodeConfigBackup(raw)
	if err != nil {
		t.Fatalf("decodeConfigBackup: %v", err)
	}
	restored := applyConfigBackup(defaultSettings(), parsed)

	if restored.Proto != protoMASQUE {
		t.Fatalf("proto mismatch: got %q", restored.Proto)
	}
	if restored.MixedPort != 10808 {
		t.Fatalf("mixedPort mismatch: got %d", restored.MixedPort)
	}
	if !restored.OpenVPN || restored.OpenVPNRegion != "JP" || restored.Psiphon {
		t.Fatalf("exit mode mismatch: openvpn=%v region=%q psiphon=%v", restored.OpenVPN, restored.OpenVPNRegion, restored.Psiphon)
	}
	if restored.CaptureMode != captureTun {
		t.Fatalf("captureMode mismatch: got %q", restored.CaptureMode)
	}
	if len(restored.SubSources) != 1 || restored.SubSources[0].URL != "https://example.com/sub?token=abc" {
		t.Fatalf("subscriptions mismatch: %+v", restored.SubSources)
	}
	if len(restored.Rules) != 2 || restored.Rules[0].Disabled || !restored.Rules[1].Disabled {
		t.Fatalf("rule enabled/disabled state mismatch: %+v", restored.Rules)
	}
}

// A macOS-exported backup carries enabled=false and fields the Windows struct
// does not know (nodeFilter, nodeSubFilter, rule id). The import must map
// enabled=false onto RuleEntry.Disabled and ignore the rest.
func TestConfigBackupImportsMacOSShapedRules(t *testing.T) {
	doc := `{
	  "format": "xehn-configuration",
	  "formatVersion": 1,
	  "exportedAt": "2026-12-20T08:00:00Z",
	  "subscriptions": [],
	  "activeSubscriptionID": "",
	  "mixedPort": 10809,
	  "baseProtocol": "awg",
	  "innerProtocol": "wg",
	  "outerProtocol": "awg",
	  "exitChannel": "warp",
	  "selectedNode": "",
	  "routeMode": "custom",
	  "proxiedDomains": "",
	  "directDomains": "",
	  "routingRules": [
	    {"id": "11111111-2222-3333-4444-555555555555", "remark": "off", "match": "domain-suffix",
	     "value": "disabled.example", "action": "proxy", "enabled": false,
	     "network": "", "protocol": "", "process": ""},
	    {"id": "66666666-7777-8888-9999-000000000000", "remark": "on", "match": "domain",
	     "value": "enabled.example", "action": "direct", "enabled": true,
	     "network": "", "protocol": "", "process": ""}
	  ],
	  "finalOutbound": "auto",
	  "tunnelDNS": true,
	  "dnsOverride": "",
	  "allowLAN": false,
	  "useIPv6": false,
	  "manageSystemProxy": true,
	  "tunMode": false,
	  "useVPNGate": false,
	  "vpnGateRegion": "",
	  "nodeSubFilter": "stale-sub",
	  "nodeFilter": "NRT",
	  "pinnedEndpoint": "",
	  "scanNow": false,
	  "nodeSort": "delay",
	  "overseasOnly": false,
	  "autoUpdateHours": 12
	}`
	parsed, err := decodeConfigBackup([]byte(doc))
	if err != nil {
		t.Fatalf("decodeConfigBackup: %v", err)
	}
	restored := applyConfigBackup(defaultSettings(), parsed)
	if len(restored.Rules) != 2 {
		t.Fatalf("expected 2 rules, got %+v", restored.Rules)
	}
	if !restored.Rules[0].Disabled || restored.Rules[1].Disabled {
		t.Fatalf("macOS enabled=false must map onto Disabled=true: %+v", restored.Rules)
	}
	if restored.Rules[0].Remark != "off" || restored.Rules[1].Action != ruleActionDirect {
		t.Fatalf("rule fields lost in import: %+v", restored.Rules)
	}
}

func TestConfigBackupRejectsInvalid(t *testing.T) {
	if _, err := decodeConfigBackup([]byte(`{"format":"other","formatVersion":1}`)); err == nil {
		t.Fatalf("expected invalid format to be rejected")
	}
	if _, err := decodeConfigBackup([]byte(`{"format":"xehn-configuration","formatVersion":99}`)); err == nil {
		t.Fatalf("expected unsupported version to be rejected")
	}
}

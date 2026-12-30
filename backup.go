package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// configBackupFormat and configBackupVersion match macOS OrbitConfigurationBackup
// so backups exported on Windows 11 and macOS are mutually interchangeable.
const (
	configBackupFormat  = "xehn-configuration"
	configBackupVersion = 1
	maxBackupBytes      = 2 * 1024 * 1024
)

type configBackupSubscription struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	NodeCount int    `json:"nodeCount"`
}

// configBackupRule mirrors macOS RoutingRule's JSON. macOS stores the rule as
// `enabled` (absent decodes to enabled) while the engine's RuleEntry stores the
// inverse `disabled`, so the mapping happens only here at the backup boundary:
// a macOS-disabled rule must not resurrect as active after an import on either
// platform.
type configBackupRule struct {
	Match    string `json:"match"`
	Value    string `json:"value"`
	Action   string `json:"action"`
	Network  string `json:"network,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Process  string `json:"process,omitempty"`
	Remark   string `json:"remark,omitempty"`
	Enabled  *bool  `json:"enabled,omitempty"`
}

func toBackupRules(rules []RuleEntry) []configBackupRule {
	// Never nil: macOS requires the key to decode as an array, and a JSON null
	// would fail it.
	out := make([]configBackupRule, 0, len(rules))
	for _, r := range rules {
		b := configBackupRule{
			Match:    r.Match,
			Value:    r.Value,
			Action:   r.Action,
			Network:  r.Network,
			Protocol: r.Protocol,
			Process:  r.Process,
			Remark:   r.Remark,
		}
		if r.Disabled {
			enabled := false
			b.Enabled = &enabled
		}
		out = append(out, b)
	}
	return out
}

func fromBackupRules(rules []configBackupRule) []RuleEntry {
	out := make([]RuleEntry, 0, len(rules))
	for _, r := range rules {
		out = append(out, RuleEntry{
			Match:    r.Match,
			Value:    r.Value,
			Action:   r.Action,
			Network:  r.Network,
			Protocol: r.Protocol,
			Process:  r.Process,
			Remark:   r.Remark,
			Disabled: r.Enabled != nil && !*r.Enabled,
		})
	}
	return out
}

type configBackup struct {
	Format               string                     `json:"format"`
	FormatVersion        int                        `json:"formatVersion"`
	ExportedAt           string                     `json:"exportedAt"`
	AppVersion           string                     `json:"appVersion"`
	Subscriptions        []configBackupSubscription `json:"subscriptions"`
	ActiveSubscriptionID string                     `json:"activeSubscriptionID"`
	MixedPort            int                        `json:"mixedPort"`
	BaseProtocol         string                     `json:"baseProtocol"`
	InnerProtocol        string                     `json:"innerProtocol"`
	OuterProtocol        string                     `json:"outerProtocol"`
	ExitChannel          string                     `json:"exitChannel"`
	SelectedNode         string                     `json:"selectedNode"`
	RouteMode            string                     `json:"routeMode"`
	ProxiedDomains       string                     `json:"proxiedDomains"`
	DirectDomains        string                     `json:"directDomains"`
	RoutingRules         []configBackupRule         `json:"routingRules"`
	FinalOutbound        string                     `json:"finalOutbound"`
	TunnelDNS            bool                       `json:"tunnelDNS"`
	DNSOverride          string                     `json:"dnsOverride"`
	AllowLAN             bool                       `json:"allowLAN"`
	UseIPv6              bool                       `json:"useIPv6"`
	ManageSystemProxy    bool                       `json:"manageSystemProxy"`
	TUNMode              bool                       `json:"tunMode"`
	BlockAds             bool                       `json:"blockAds,omitempty"`
	AutoReconnect        bool                       `json:"autoReconnect,omitempty"`
	UseVPNGate           bool                       `json:"useVPNGate"`
	VPNGateRegion        string                     `json:"vpnGateRegion"`
	BuiltinRegion        string                     `json:"builtinRegion,omitempty"`
	BuiltinRegionVia     string                     `json:"builtinRegionVia,omitempty"`
	PsiphonExit          bool                       `json:"psiphonExit,omitempty"`
	PinnedEndpoint       string                     `json:"pinnedEndpoint"`
	ScanNow              bool                       `json:"scanNow"`
	// NodeFilter carries no Windows-side setting: macOS requires the key to
	// decode (a non-optional String), so the export always writes an empty
	// value instead of omitting the field.
	NodeFilter      string `json:"nodeFilter"`
	NodeSort        string `json:"nodeSort"`
	OverseasOnly    bool   `json:"overseasOnly"`
	AutoUpdateHours int    `json:"autoUpdateHours"`
}

func buildConfigBackup(s clientSettings) configBackup {
	s.normalize()
	counts := map[string]int{}
	for _, p := range s.CustomProxies {
		if p.SubID != "" {
			counts[p.SubID]++
		}
	}
	subs := make([]configBackupSubscription, 0, len(s.SubSources))
	for _, src := range s.SubSources {
		if strings.TrimSpace(src.URL) == "" {
			continue
		}
		id := src.ID
		if id == "" {
			id = src.URL
		}
		name := strings.TrimSpace(src.Name)
		if name == "" {
			name = id
		}
		subs = append(subs, configBackupSubscription{
			ID:        id,
			Name:      name,
			URL:       src.URL,
			NodeCount: counts[id],
		})
	}
	activeSubID := s.ActiveSub
	if activeSubID == "" && len(subs) > 0 {
		activeSubID = subs[0].ID
	}
	exitChannel := "warp"
	if s.ConnMode == "subscription" {
		exitChannel = "subscription"
	}
	finalOut := s.FinalOutbound
	if finalOut == "" {
		finalOut = "auto"
	}
	via := "edge"
	region := ""
	if s.OpenVPN {
		via = "vpngate"
		region = s.OpenVPNRegion
	} else if s.Psiphon {
		via = "psiphon"
		region = s.PsiphonRegion
	}
	return configBackup{
		Format:               configBackupFormat,
		FormatVersion:        configBackupVersion,
		ExportedAt:           time.Now().UTC().Format(time.RFC3339),
		AppVersion:           resolveVersion(),
		Subscriptions:        subs,
		ActiveSubscriptionID: activeSubID,
		MixedPort:            s.MixedPort,
		BaseProtocol:         s.Proto,
		InnerProtocol:        s.InnerProto,
		OuterProtocol:        s.OuterProto,
		ExitChannel:          exitChannel,
		SelectedNode:         s.ActiveProxy,
		RouteMode:            s.ProxyMode,
		ProxiedDomains:       s.DomainProxy,
		DirectDomains:        s.DomainDirect,
		RoutingRules:         toBackupRules(s.Rules),
		FinalOutbound:        finalOut,
		TunnelDNS:            s.DNSLeak,
		DNSOverride:          s.DNSCustom,
		AllowLAN:             s.AllowLan,
		UseIPv6:              s.IPFamily != famV4,
		ManageSystemProxy:    s.CaptureMode == captureProxy,
		TUNMode:              s.CaptureMode == captureTun,
		BlockAds:             s.BlockAds,
		AutoReconnect:        s.AutoReconnect,
		UseVPNGate:           s.OpenVPN,
		VPNGateRegion:        s.OpenVPNRegion,
		BuiltinRegion:        region,
		BuiltinRegionVia:     via,
		PsiphonExit:          s.Psiphon,
		PinnedEndpoint:       s.Pin,
		ScanNow:              s.Rescan,
		NodeSort:             "delay",
		OverseasOnly:         false,
		AutoUpdateHours:      0,
	}
}

func (b configBackup) validate() error {
	if b.Format != configBackupFormat {
		return fmt.Errorf("不是有效的 Orbit 配置备份文件")
	}
	if b.FormatVersion != configBackupVersion {
		return fmt.Errorf("不支持的备份版本 (%d)", b.FormatVersion)
	}
	if b.MixedPort < 1 || b.MixedPort > 65535 {
		return fmt.Errorf("备份中的本地端口无效: %d", b.MixedPort)
	}
	switch b.BaseProtocol {
	case protoWG, protoAWG, protoWWarp, protoMASQUE, protoMASQUEH2, protoMASQUEMASQUE:
	default:
		return fmt.Errorf("备份中包含不支持的协议: %q", b.BaseProtocol)
	}
	if b.ExitChannel != "warp" && b.ExitChannel != "subscription" {
		return fmt.Errorf("备份中的通道类型无效: %q", b.ExitChannel)
	}
	switch b.RouteMode {
	case modeBypass, modeGlobal, modeBlacklist, modeDirect, modeCustom:
	default:
		return fmt.Errorf("备份中的分流模式无效: %q", b.RouteMode)
	}
	if len(b.Subscriptions) > 100 || len(b.RoutingRules) > 500 {
		return fmt.Errorf("备份中的订阅或规则数量超出限制")
	}
	for _, sub := range b.Subscriptions {
		u, err := url.Parse(sub.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("备份中包含无效的订阅链接: %q", sub.URL)
		}
	}
	return nil
}

func applyConfigBackup(cur clientSettings, b configBackup) clientSettings {
	next := cur
	next.MixedPort = b.MixedPort
	next.Proto = b.BaseProtocol
	if b.InnerProtocol != "" {
		next.InnerProto = b.InnerProtocol
	}
	if b.OuterProtocol != "" {
		next.OuterProto = b.OuterProtocol
	}
	if b.ExitChannel == "subscription" {
		next.ConnMode = "subscription"
	} else {
		next.ConnMode = "warp"
	}
	next.ActiveProxy = b.SelectedNode
	next.ProxyMode = b.RouteMode
	next.DomainProxy = b.ProxiedDomains
	next.DomainDirect = b.DirectDomains
	next.Rules = fromBackupRules(b.RoutingRules)
	if b.FinalOutbound == "" || b.FinalOutbound == "auto" {
		next.FinalOutbound = ""
	} else {
		next.FinalOutbound = b.FinalOutbound
	}
	next.DNSLeak = b.TunnelDNS
	next.DNSCustom = b.DNSOverride
	next.AllowLan = b.AllowLAN
	next.BlockAds = b.BlockAds
	next.AutoReconnect = b.AutoReconnect
	if b.UseIPv6 {
		next.IPFamily = famBoth
	} else {
		next.IPFamily = famV4
	}
	if b.TUNMode {
		next.CaptureMode = captureTun
	} else {
		next.CaptureMode = captureProxy
	}
	// Resolve 1-hop vs 2-hop exit mode consistently.
	switch b.BuiltinRegionVia {
	case "vpngate":
		next.OpenVPN = true
		next.Psiphon = false
		next.OpenVPNRegion = firstNonEmpty(b.BuiltinRegion, b.VPNGateRegion)
	case "psiphon":
		next.Psiphon = true
		next.OpenVPN = false
		next.PsiphonRegion = b.BuiltinRegion
	case "edge":
		next.OpenVPN = false
		next.Psiphon = false
	default:
		next.OpenVPN = b.UseVPNGate
		next.Psiphon = b.PsiphonExit && !b.UseVPNGate
		next.OpenVPNRegion = b.VPNGateRegion
	}
	next.Pin = b.PinnedEndpoint
	next.Rescan = b.ScanNow

	sources := make([]SubSource, 0, len(b.Subscriptions))
	urls := make([]string, 0, len(b.Subscriptions))
	for _, sub := range b.Subscriptions {
		sources = append(sources, SubSource{
			ID:   sub.ID,
			Name: sub.Name,
			URL:  sub.URL,
			Kind: "url",
		})
		urls = append(urls, sub.URL)
	}
	next.SubSources = sources
	next.Subscriptions = urls
	next.ActiveSub = b.ActiveSubscriptionID
	next.normalize()
	return next
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func encodeConfigBackup(s clientSettings) ([]byte, error) {
	b := buildConfigBackup(s)
	if err := b.validate(); err != nil {
		return nil, err
	}
	return json.MarshalIndent(b, "", "  ")
}

func decodeConfigBackup(data []byte) (configBackup, error) {
	if len(data) == 0 || len(data) > maxBackupBytes {
		return configBackup{}, fmt.Errorf("备份文件为空或超过 2 MB")
	}
	var b configBackup
	if err := json.Unmarshal(data, &b); err != nil {
		return configBackup{}, fmt.Errorf("无法解析 JSON 备份: %w", err)
	}
	if err := b.validate(); err != nil {
		return configBackup{}, err
	}
	return b, nil
}

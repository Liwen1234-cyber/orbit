package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestSelectSubscriptionNode(t *testing.T) {
	proxies := []ProxySpec{
		{Name: "JP-Tokyo-01", Type: "trojan"},
		{Name: "US-LA-02", Type: "vless"},
		{Name: "JP-Osaka-03", Type: "ss"},
	}
	cases := []struct {
		want    string
		name    string
		wantErr string
	}{
		{want: "", name: ""},
		{want: "2", name: "US-LA-02"},
		{want: "US-LA-02", name: "US-LA-02"},
		{want: "osaka", name: "JP-Osaka-03"},
		{want: "jp", wantErr: "匹配到 2 个节点"},
		{want: "0", wantErr: "超出范围"},
		{want: "4", wantErr: "超出范围"},
		{want: "kr", wantErr: "已不在当前订阅里"},
	}
	for _, c := range cases {
		got, err := selectSubscriptionNode(proxies, c.want)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("selectSubscriptionNode(%q) error = %v, want containing %q", c.want, err, c.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("selectSubscriptionNode(%q) unexpected error: %v", c.want, err)
		}
		if got != c.name {
			t.Fatalf("selectSubscriptionNode(%q) = %q, want %q", c.want, got, c.name)
		}
	}
}

func TestSelectSubscriptionNodeDuplicateNames(t *testing.T) {
	proxies := []ProxySpec{
		{Name: "US-01", Type: "trojan"},
		{Name: "US-02", Type: "vless"},
		{Name: "US-02", Type: "ss"},
	}
	if _, err := selectSubscriptionNode(proxies, "US-02"); err == nil || !strings.Contains(err.Error(), "同名节点") {
		t.Fatalf("expected duplicate-name error, got %v", err)
	}
	got, err := selectSubscriptionNode(proxies, "3")
	if err != nil || got != "US-02" {
		t.Fatalf("selectSubscriptionNode(\"3\") = %q, %v; want US-02", got, err)
	}
	rows := buildNodeRows(proxies, map[string]int{"US-02": 50}, nil, nil)
	if rows[0].Name != "US-02" || rows[0].Index != 2 {
		t.Fatalf("first sorted row = %+v, want US-02 with original index 2", rows[0])
	}
}

// A node chosen with -sub-node must be the one the renderer puts in the
// SUB-BASE group: the selected country is the whole point of the flag, and a
// render that quietly kept the first node would look connected but report the
// wrong country.
func TestSubNodeReachesRenderedBase(t *testing.T) {
	proxies := []ProxySpec{
		{Name: "CN-HK-01", Type: "ss", Fields: map[string]any{"server": "10.0.0.1", "port": 8388, "cipher": "aes-128-gcm", "password": "pw"}},
		{Name: "JP-Tokyo-02", Type: "ss", Fields: map[string]any{"server": "10.0.0.2", "port": 8388, "cipher": "aes-128-gcm", "password": "pw"}},
	}
	name, err := selectSubscriptionNode(proxies, "tokyo")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := renderSubscriptionConfig(options{
		confType:      confTypeMihomo,
		mixedPort:     17995,
		apiPort:       17994,
		customProxies: proxies,
		activeProxy:   name,
		connMode:      "subscription",
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	text := string(cfg)
	idx := strings.Index(text, "name: "+subBaseGroup)
	if idx < 0 {
		t.Fatalf("rendered config has no %s group:\n%s", subBaseGroup, text)
	}
	block := text[idx:]
	if end := strings.Index(block, "- name: "+subExitGroup); end > 0 {
		block = block[:end]
	}
	if !strings.Contains(block, "JP-Tokyo-02") {
		t.Fatalf("chosen node is not the base outbound:\n%s", block)
	}
	// JP-Tokyo-02 must be the FIRST (active default) proxy in SUB-BASE, while
	// CN-HK-01 remains listed after it so live sessions can hot-switch in-place.
	jpIdx := strings.Index(block, "JP-Tokyo-02")
	hkIdx := strings.Index(block, "CN-HK-01")
	if hkIdx < 0 || jpIdx > hkIdx {
		t.Fatalf("chosen node must precede other nodes in SUB-BASE (jp=%d hk=%d):\n%s", jpIdx, hkIdx, block)
	}
}

func TestHotSwitchSubscriptionNode(t *testing.T) {
	selected := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || !strings.HasPrefix(r.URL.Path, "/proxies/") {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		group := strings.TrimPrefix(r.URL.Path, "/proxies/")
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		selected[group] = body.Name
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	proxies := []ProxySpec{
		{Name: "HK-01", Type: "ss", Fields: map[string]any{"server": "10.0.0.1", "port": 8388, "cipher": "aes-128-gcm", "password": "pw"}},
		{Name: "JP-02", Type: "ss", Fields: map[string]any{"server": "10.0.0.2", "port": 8388, "cipher": "aes-128-gcm", "password": "pw"}},
	}
	if err := saveState(clientState{
		Connected:  true,
		APIPort:    port,
		SubMode:    true,
		SubNode:    "HK-01",
		Endpoint:   "HK-01",
		SubProxies: proxies,
	}); err != nil {
		t.Fatal(err)
	}

	got, err := hotSwitchSubscriptionNode("JP-02")
	if err != nil {
		t.Fatalf("hotSwitchSubscriptionNode failed: %v", err)
	}
	if got != "JP-02" {
		t.Fatalf("got %q, want JP-02", got)
	}
	if selected[subBaseGroup] != "JP-02" || selected[subExitGroup] != "JP-02" {
		t.Fatalf("controller selections = %v, want both %s and %s set to JP-02", selected, subBaseGroup, subExitGroup)
	}
	st, err := loadState()
	if err != nil {
		t.Fatal(err)
	}
	if st.SubNode != "JP-02" || st.Endpoint != "JP-02" {
		t.Fatalf("state not updated: sub_node=%q endpoint=%q", st.SubNode, st.Endpoint)
	}

	// Node from a different subscription is not in SubProxies -> unavailable.
	if _, err := hotSwitchSubscriptionNode("US-99"); err == nil {
		t.Fatal("expected error for node outside active subscription")
	}
}

// A subscription node list must survive the state round-trip: the health guard
// rebuilds a mode B session from state.json alone on macOS.
func TestSubStateRoundTrip(t *testing.T) {
	st := clientState{Proto: "订阅"}
	opts := options{activeProxy: "US-LA-02", customProxies: []ProxySpec{{Name: "US-LA-02", Type: "vless"}}}
	markSubState(&st, opts)
	if !st.SubMode || st.SubNode != "US-LA-02" || len(st.SubProxies) != 1 {
		t.Fatalf("markSubState = %+v", st)
	}
}

// The region column has to be useful before any measurement pass, which is what
// a v2rayN-style table shows; a wrong guess is worse than an empty cell, so
// only unambiguous tokens count.
func TestGuessCountryFromName(t *testing.T) {
	cases := map[string]string{
		"Hong Kong-9": "HK",
		"天诚优选1 小日本儿 JP 35.72.60.173 443": "JP",
		"新加坡 01":              "SG",
		"US-LA-02":            "US",
		"节点 35.72.60.173:443": "",
		"BestCF.pages.dev":    "",
	}
	for name, want := range cases {
		if got := guessCountryFromName(name); got != want {
			t.Fatalf("guessCountryFromName(%q) = %q, want %q", name, got, want)
		}
	}
}

// Failover order: the pinned node is tried first, then the measured ones, and
// the rotation is capped so a wholly blocked subscription still fails fast.
func TestSubscriptionFailoverOrder(t *testing.T) {
	o := options{
		activeProxy: "B",
		customProxies: []ProxySpec{
			{Name: "A", DelayMS: 300},
			{Name: "B", DelayMS: 0},
			{Name: "C", DelayMS: 90},
			{Name: "D", DelayMS: 150},
			{Name: "E", DelayMS: 20},
		},
	}
	got := subscriptionFailoverOrder(o)
	want := []string{"B", "E", "C", "D"}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

// The pins have to survive the renderer, not only routeRules: the subscription
// session's YAML is what mihomo actually reads.
func TestSubscriptionConfigPinsProbeHostsBeforeThePresetSplit(t *testing.T) {
	proxies := []ProxySpec{{
		Name: "JP-1", Type: "ss",
		Fields: map[string]any{"server": "10.9.9.9", "port": 8388, "cipher": "aes-128-gcm", "password": "pw"},
	}}
	cfg, err := renderSubscriptionConfig(options{
		mixedPort:     17899,
		apiPort:       17898,
		customProxies: proxies,
		activeProxy:   proxies[0].Name,
		proxyMode:     modeBlacklist,
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	text := string(cfg)
	pin := strings.Index(text, "DOMAIN-SUFFIX,speed.cloudflare.com,")
	match := strings.Index(text, "- MATCH,")
	if pin < 0 {
		t.Fatalf("subscription config has no probe pin:\n%s", text)
	}
	if match < 0 || pin > match {
		t.Fatalf("probe pin is missing or sits after the fallback rule:\n%s", text)
	}
	// With geodata present the preset split is the rule that would otherwise
	// answer a probe first; the pin has to precede it. The test profile has no
	// geodata, so only assert the ordering when the split exists.
	if gfw := strings.Index(text, "GEOSITE,gfw,"); gfw >= 0 && pin > gfw {
		t.Fatalf("probe pin (%d) comes after GEOSITE,gfw (%d), so the split decides first:\n%s", pin, gfw, text)
	}
}

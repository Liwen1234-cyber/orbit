package main

import (
	"testing"
	"time"
)

func TestParseConnLogDirect(t *testing.T) {
	line := `time="2026-01-02T03:04:05.209910000+08:00" level=info msg="[TCP] 127.0.0.1:58371 --> cn.example.com:443 match GeoSite(cn) using DIRECT"`
	e, ok := parseConnLog(line)
	if !ok {
		t.Fatal("direct connection line was rejected")
	}
	if e.Kind != connDirect || e.Network != "TCP" {
		t.Fatalf("kind=%v network=%q, want direct TCP", e.Kind, e.Network)
	}
	if e.Destination != "cn.example.com:443" || e.Rule != "GeoSite(cn)" || e.Outbound != "DIRECT" {
		t.Fatalf("unexpected entry: %+v", e)
	}
	if e.At.Format(time.RFC3339) != "2026-01-02T03:04:05+08:00" {
		t.Fatalf("at=%v did not come from the log timestamp", e.At)
	}
}

func TestParseConnLogProxyGroupWithSpaces(t *testing.T) {
	line := `time="2026-01-02T03:04:06.140466000+08:00" level=info msg="[TCP] 127.0.0.1:56704 --> api.example.org:443 match GeoSite(geolocation-!cn) using SUB-EXIT[Demo Node JP 01]"`
	e, ok := parseConnLog(line)
	if !ok {
		t.Fatal("proxy connection line was rejected")
	}
	if e.Kind != connProxy {
		t.Fatalf("kind=%v, want connProxy", e.Kind)
	}
	if e.Outbound != "SUB-EXIT[Demo Node JP 01]" {
		t.Fatalf("outbound=%q", e.Outbound)
	}
	if e.Destination != "api.example.org:443" || e.Rule != "GeoSite(geolocation-!cn)" {
		t.Fatalf("destination=%q rule=%q", e.Destination, e.Rule)
	}
	if got := e.targetText(); got != "TCP  api.example.org:443  →  SUB-EXIT[Demo Node JP 01]  ·  GeoSite(geolocation-!cn)" {
		t.Fatalf("targetText=%q", got)
	}
}

func TestParseConnLogRejectAndUDP(t *testing.T) {
	line := `time="2026-01-02T03:04:07.116550000+08:00" level=info msg="[TCP] 127.0.0.1:58388 --> ads.example.net:443 match GeoSite(category-ads-all) using REJECT"`
	e, ok := parseConnLog(line)
	if !ok || e.Kind != connReject || e.Destination != "ads.example.net:443" {
		t.Fatalf("reject line parsed as ok=%v %+v", ok, e)
	}
	udp := `time="2026-01-02T03:04:08.000000000+08:00" level=info msg="[UDP] 127.0.0.1:53000 --> 1.1.1.1:53 doesn't match any rule using WARP"`
	e, ok = parseConnLog(udp)
	if !ok {
		t.Fatal("UDP no-rule line was rejected")
	}
	if e.Network != "UDP" || e.Kind != connProxy || e.Rule != "" || e.Outbound != "WARP" || e.Destination != "1.1.1.1:53" {
		t.Fatalf("unexpected UDP entry: %+v", e)
	}
}

func TestParseConnLogOutboundContainsUsing(t *testing.T) {
	line := `time="2026-01-02T03:04:09.000000000+08:00" level=info msg="[TCP] 127.0.0.1:60000 --> example.com:443 match GeoSite(cn) using SUB-EXIT[HK using CN2]"`
	e, ok := parseConnLog(line)
	if !ok {
		t.Fatal("outbound containing \" using \" was rejected")
	}
	if e.Destination != "example.com:443" || e.Rule != "GeoSite(cn)" || e.Outbound != "SUB-EXIT[HK using CN2]" {
		t.Fatalf("unexpected entry: %+v", e)
	}
}

func TestParseConnLogDirectModeWithoutRule(t *testing.T) {
	// mihomo in `mode: direct` logs no `match <rule>` clause at all.
	line := `time="2026-01-02T03:04:10.984771000+08:00" level=info msg="[TCP] 127.0.0.1:62051 --> example.com:80 using DIRECT"`
	e, ok := parseConnLog(line)
	if !ok {
		t.Fatal("direct-mode connection line was rejected")
	}
	if e.Kind != connDirect || e.Destination != "example.com:80" || e.Rule != "" || e.Outbound != "DIRECT" {
		t.Fatalf("unexpected direct-mode entry: %+v", e)
	}
}

func TestParseConnLogSkipsInternalAndNonConnections(t *testing.T) {
	skip := []string{
		`time="2026-01-02T03:04:11.403665000+08:00" level=info msg="[TCP] mihomo --> 8.8.8.8:443 using SUB-EXIT[Demo Node]"`,
		`time="2026-01-02T03:04:12.976887000+08:00" level=info msg="RESTful API listening at: 127.0.0.1:9090"`,
		`time="2026-01-02T03:04:13.140466000+08:00" level=warning msg="[TCP] dial SUB-EXIT (match GeoSite/geolocation-!cn) 127.0.0.1:56704 --> api.example.org:443 error: dial tcp: i/o timeout"`,
		`time="2026-01-02T03:04:14.978069000+08:00" level=info msg="Sniffer is closed"`,
		`not a mihomo line`,
	}
	for _, line := range skip {
		if e, ok := parseConnLog(line); ok {
			t.Errorf("unexpectedly parsed %q as %+v", line, e)
		}
	}
}

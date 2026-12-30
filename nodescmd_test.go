package main

import "testing"

const nodeSample = `proxies:
  - name: "slow"
    type: ss
    server: 203.0.113.10
    port: 8388
    cipher: aes-128-gcm
    password: test
  - name: "fast"
    type: vmess
    server: 203.0.113.11
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    alterId: 0
    cipher: auto
  - name: "dead"
    type: trojan
    server: 203.0.113.12
    port: 443
    password: test
`

func TestBuildNodeRowsOrdersMeasuredFirst(t *testing.T) {
	parsed, err := ParseSubscription([]byte(nodeSample))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(parsed.Proxies) != 3 {
		t.Fatalf("want 3 proxies, got %d", len(parsed.Proxies))
	}
	rows := buildNodeRows(parsed.Proxies,
		map[string]int{"slow": 240, "fast": 90},
		map[string]bool{"dead": true},
		map[string]string{"fast": "JP"},
	)
	if len(rows) != 3 {
		t.Fatalf("want 3 rows, got %d", len(rows))
	}
	if rows[0].Name != "fast" || rows[0].DelayMS != 90 || rows[0].Country != "JP" {
		t.Fatalf("first row should be the fastest measured node: %+v", rows[0])
	}
	if rows[1].Name != "slow" || rows[1].DelayMS != 240 {
		t.Fatalf("second row should be the slower measured node: %+v", rows[1])
	}
	if rows[2].Name != "dead" || !rows[2].Failed {
		t.Fatalf("untested/failed node should sort last and keep its flag: %+v", rows[2])
	}
}

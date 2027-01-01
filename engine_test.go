package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/xhwarp/warp-client/internal/connlog"
)

func TestParseRuleBatch(t *testing.T) {
	input := `
# comment line
- DOMAIN-SUFFIX,example.com,DIRECT # home site
IP-CIDR,10.0.0.0/8,DIRECT,no-resolve
DST-PORT,443,PROXY
domain:google.com
full:api.github.com
geosite:cn
192.168.1.0/24
openai.com
not a valid rule line
`
	rules, skipped := parseRuleBatch(input, "proxy")
	if len(rules) != 8 {
		t.Fatalf("got %d rules, want 8: %+v", len(rules), rules)
	}
	if skipped != 1 {
		t.Fatalf("skipped = %d, want 1", skipped)
	}
	if rules[0].Match != matchDomainSuffix || rules[0].Value != "example.com" || rules[0].Action != ruleActionDirect || rules[0].Remark != "home site" {
		t.Fatalf("rule[0] = %+v", rules[0])
	}
	if rules[3].Match != matchDomainSuffix || rules[3].Value != "google.com" || rules[3].Action != ruleActionProxy {
		t.Fatalf("rule[3] = %+v", rules[3])
	}
	if rules[6].Match != matchCIDR || rules[6].Value != "192.168.1.0/24" {
		t.Fatalf("rule[6] = %+v", rules[6])
	}
}

func TestEngineHTTPAPI(t *testing.T) {
	const tok = "secret-token"
	h := newEngineHandler(tok)

	// 1. Unauthorized request must be rejected.
	req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// 2. Authorized /v1/health returns platform info.
	req = httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d: %s", rec.Code, rec.Body.String())
	}
	var info engineInfoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if info.Platform.OS == "" || info.Platform.Arch == "" {
		t.Fatalf("incomplete platform info: %+v", info)
	}

	// 3. /v1/rules/import parses Clash & v2rayN lines.
	body := `{"text":"DOMAIN-SUFFIX,github.com,PROXY\ngeosite:cn","default_action":"direct"}`
	req = httptest.NewRequest(http.MethodPost, "/v1/rules/import", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rules/import status = %d", rec.Code)
	}
	var imp engineRulesImportResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &imp); err != nil {
		t.Fatalf("decode rules/import: %v", err)
	}
	if len(imp.Rules) != 2 || imp.Skipped != 0 {
		t.Fatalf("unexpected import response: %+v", imp)
	}

	// 4. /v1/connlog tails and parses mihomo log lines, but only inside the
	// application data directory: an arbitrary path is an arbitrary-file-read
	// primitive and must be refused.
	home := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", home)
	logPath := filepath.Join(home, "core", "core.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	line := "time=\"2026-12-20T10:00:01Z\" level=info msg=\"[TCP] 127.0.0.1:50000 --> github.com:443 match GeoSite(gfw) using PROXY\"\n"
	if err := os.WriteFile(logPath, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/connlog?offset=0", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("connlog status = %d: %s", rec.Code, rec.Body.String())
	}
	var tail connlog.TailResult
	if err := json.Unmarshal(rec.Body.Bytes(), &tail); err != nil {
		t.Fatalf("decode connlog: %v", err)
	}
	if len(tail.Entries) != 1 || tail.Entries[0].Destination != "github.com:443" || tail.Entries[0].RouteTag != "PROXY" {
		t.Fatalf("unexpected connlog tail: %+v", tail)
	}

	// A path outside the app dir (even one that exists) must be refused.
	outside := filepath.Join(t.TempDir(), "core.log")
	if err := os.WriteFile(outside, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/connlog?file="+outside, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a path outside the app dir, got %d", rec.Code)
	}

	// 5. /v1/backup/validate rejects bad format cleanly.
	req = httptest.NewRequest(http.MethodPost, "/v1/backup/validate", bytes.NewBufferString(`{"format":"wrong","formatVersion":1}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("backup/validate status = %d", rec.Code)
	}
	var bval engineBackupValidateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &bval); err != nil {
		t.Fatalf("decode backup/validate: %v", err)
	}
	if bval.Valid {
		t.Fatal("expected invalid backup to return valid=false")
	}

	// 6. /v1/settings + /v1/backup/export + /v1/backup/import round-trip.
	req = httptest.NewRequest(http.MethodGet, "/v1/settings", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/settings status = %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/backup/export", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/backup/export status = %d: %s", rec.Code, rec.Body.String())
	}
	exported := rec.Body.Bytes()

	req = httptest.NewRequest(http.MethodPost, "/v1/backup/import", bytes.NewReader(exported))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/backup/import status = %d: %s", rec.Code, rec.Body.String())
	}

	// 7. /v1/doctor returns structured checks.
	req = httptest.NewRequest(http.MethodGet, "/v1/doctor?port=7891", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/doctor status = %d", rec.Code)
	}
	var docResp struct {
		Checks []map[string]any `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &docResp); err != nil {
		t.Fatalf("decode doctor: %v", err)
	}
	if len(docResp.Checks) < 4 {
		t.Fatalf("expected >=4 doctor checks, got %d", len(docResp.Checks))
	}
}

// canonicalCoreLogPath must pin the endpoint to the app's own core.log: an
// empty request resolves to the canonical path, and anything else is accepted
// only when it resolves to exactly the same file.
func TestCanonicalCoreLogPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", home)
	canonical := filepath.Join(home, "core", "core.log")

	got, err := canonicalCoreLogPath("")
	if err != nil || got != canonical {
		t.Fatalf("empty request = (%q, %v), want (%q, nil)", got, err, canonical)
	}
	got, err = canonicalCoreLogPath(filepath.Join(home, "core", "..", "core", "core.log"))
	if err != nil || got != canonical {
		t.Fatalf("redundant path = (%q, %v), want (%q, nil)", got, err, canonical)
	}
	if _, err := canonicalCoreLogPath("/etc/passwd"); err == nil {
		t.Fatal("a path outside the app dir must be refused")
	}
}

// serve must refuse non-loopback listeners: the API serves settings that carry
// subscription access tokens and must never widen beyond 127.0.0.1.
func TestEngineServeLoopbackOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := engineServeCmd(ctx, []string{"-listen", "0.0.0.0:0"}); err == nil {
		t.Fatal("non-loopback listen address must be refused")
	}
	if err := engineServeCmd(ctx, []string{"-listen", "192.168.1.5:0"}); err == nil {
		t.Fatal("LAN listen address must be refused")
	}
}

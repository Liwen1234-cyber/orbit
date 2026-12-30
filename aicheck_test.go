package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The verdict matrix is what the badge shows the user. Two rows are pinned to
// measured real-world shapes (2026-12-22, restricted region): the web page
// answering 200 to a blocked exit, and the API's "Permission denied" body —
// the exact two traps the first version fell into.
func TestJudgeAICheck(t *testing.T) {
	// Cloudflare attributes the exit to a restricted region, AND the live API
	// probe answered without a refusal keyword: report the real HTTP result
	// while still warning about the region attribution.
	hk := judgeAICheck("HK", "104.28.1.1", nil, http.StatusForbidden, "Permission denied on the service.", nil, 200, "", nil)
	if hk.OK || hk.Region != "HK" {
		t.Fatalf("HK exit must fail/warn with the region named: %+v", hk)
	}
	if !strings.Contains(hk.Detail, "AI 端点已连通") || !strings.Contains(hk.Detail, "HTTP 403") {
		t.Fatalf("HK verdict should report the live API response, not only the region: %q", hk.Detail)
	}

	// Cloudflare attributes the exit to MO (also unsupported) and Google
	// explicitly refuses by location: Google's refusal wins.
	mo := judgeAICheck("MO", "104.28.1.2", nil, http.StatusForbidden,
		"User location is not supported for the API use.", nil, 200, "", nil)
	if mo.OK || !strings.Contains(mo.Detail, "Google 拒绝") {
		t.Fatalf("MO exit with explicit Google refusal must fail with Google's message: %+v", mo)
	}

	// Cloudflare says HK, but the API probe itself cannot connect: report
	// the real connection failure rather than blaming the region alone.
	hkDead := judgeAICheck("HK", "104.28.1.1", nil, 0, "", errors.New("timeout"), 0, "", nil)
	if hkDead.OK || !strings.Contains(hkDead.Detail, "Gemini API 端点不可达") {
		t.Fatalf("HK exit with unreachable API should report the transport failure: %+v", hkDead)
	}

	// The measured restricted-region API shape. Whether the refusal keywords
	// match it or not, the CN/HK row above already fails this exit; a US exit
	// carrying the same message must stay a pass (message is not a verdict).
	// Measured body: 403 {"error":{"message":"Permission denied on the service."}}.
	us := judgeAICheck("US", "66.90.99.61", nil, http.StatusForbidden, "Permission denied on the service.", nil, 200, "", nil)
	if !us.OK || us.APIMsg == "" {
		t.Fatalf("structured API answer without a refusal keyword and a good region is a pass: %+v", us)
	}

	// Google naming the location as the reason: fail with Google's words.
	loc := judgeAICheck("US", "66.90.99.61", nil, http.StatusForbidden,
		"User location is not supported for the API use.", nil, 200, "", nil)
	if loc.OK || !strings.Contains(loc.Detail, "Google 拒绝") {
		t.Fatalf("an explicit location refusal must fail: %+v", loc)
	}

	// Healthy exit, structured API answer: pass, with the web-page caveat.
	healthy := judgeAICheck("JP", "1.2.3.4", nil, http.StatusForbidden,
		"API key not valid. Please pass a valid API key.", nil, 302, "https://accounts.google.com/x", nil)
	if !healthy.OK || !strings.Contains(healthy.Detail, "未发现地区限制") {
		t.Fatalf("no-refusal API answer with a known good region is a pass: %+v", healthy)
	}
	if healthy.Web != "302 → https://accounts.google.com/x" {
		t.Fatalf("web probe is carried as context: %+v", healthy)
	}

	// Both probes dead: the session is gone, say so plainly.
	dead := judgeAICheck("", "", errors.New("connect refused"), 0, "", errors.New("connect refused"), 0, "", nil)
	if dead.OK || !strings.Contains(dead.Detail, "会话可能已断开") {
		t.Fatalf("all-dead must read as a dead session: %+v", dead)
	}

	// Cloudflare blackholed but the API answered clean (a VPN Gate exit shape):
	// pass is dishonest — the verdict must say it cannot fully confirm.
	unknown := judgeAICheck("", "", errors.New("timeout"), http.StatusForbidden,
		"API key not valid.", nil, 200, "", nil)
	if unknown.OK || !strings.Contains(unknown.Detail, "无法确认") {
		t.Fatalf("unknown region with a clean API answer must stay unconfirmed: %+v", unknown)
	}

	// Known good region but the AI endpoint is unreachable: name the link,
	// not the node (the region already passed).
	unreachable := judgeAICheck("US", "66.90.99.61", nil, 0, "", errors.New("timeout"), 0, "", nil)
	if unreachable.OK || !strings.Contains(unreachable.Detail, "对 AI 服务不通") {
		t.Fatalf("API unreachable with a good region must name the link: %+v", unreachable)
	}
}

func TestParseCFTrace(t *testing.T) {
	body := "fl=123f\nh=www.cloudflare.com\nip=14.51.197.42\ncolo=ICN\nloc=kr\n"
	region, ip := parseCFTrace(body)
	if region != "KR" || ip != "14.51.197.42" {
		t.Fatalf("parseCFTrace = (%q, %q), want (KR, 14.51.197.42)", region, ip)
	}
}

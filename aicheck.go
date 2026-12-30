package main

// check-ai probes whether the running session can actually reach Gemini.
//
// Measured reality (2026-12-22, this machine, mainland egress — both probes
// are reproducible from any restricted region):
//
//   - gemini.google.com answers HTTP 200 to a restricted region. The refusal
//     is rendered client-side by the SPA, so a bare status code can NEVER
//     prove availability — treating "200" as healthy was the first version's
//     false-positive, which is why the web page is now an informational field
//     only.
//   - generativelanguage.googleapis.com (no key) answers a structured JSON
//     error. From a restricted region this machine saw 403
//     "Permission denied on the service"; a clean region's exact message for
//     an unauthenticated call is not something this host can calibrate, so
//     the message is carried verbatim instead of being pattern-guessed.
//
// The verdict therefore leans on signals in this order:
//
//  1. Cloudflare's region for the exit (from /cdn-cgi/trace) — attribution to a
//     restricted region (CN/HK/MO/RU/BY/IR/KP/CU/SY) fails the verdict, because
//     Gemini refuses those regions outright.
//  2. Google's own API response — a message naming the location/region as
//     unsupported fails the check with Google's words.
//  3. Everything else (structured answer, no refusal keywords, known
//     non-restricted region) passes as "no refusal observed", with the honest
//     caveat that the final word is the web page itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	aiCheckGeminiURL = "https://gemini.google.com/app"
	aiCheckAPIURL    = "https://generativelanguage.googleapis.com/v1beta/models"
	// Use Cloudflare's lightweight plain-text trace endpoint instead of
	// speed.cloudflare.com/meta, which returns HTTP 403 {} on some exits
	// (observed on a working KR VPN Gate session).
	aiCheckMetaURL = "https://www.cloudflare.com/cdn-cgi/trace"
	// Three concurrent requests over one tunnel, each bounded; slow relays
	// (e.g. OpenVPN) need slightly more headroom than 10s when all three run
	// together.
	aiCheckTimeout = 15 * time.Second
)

// aiGeminiUnsupported are the regions Gemini does not serve at all. Cloudflare
// attributes the exit IP; Google's own notion can differ, so this is never used
// to skip the live connection test — we always run the real probes and report
// both signals.
var aiGeminiUnsupported = map[string]bool{
	"CN": true,
	"HK": true,
	"MO": true,
	"RU": true,
	"BY": true,
	"IR": true,
	"KP": true,
	"CU": true,
	"SY": true,
}

// aiRefusalKeywords are the phrases Google uses when the location itself is
// the reason. Case-folded against the API error message; a hit is the one
// signal that comes straight from Google rather than a GeoIP guess.
var aiRefusalKeywords = []string{
	"location is not supported",
	"not supported for the api use",
	"not available in your country",
	"region is not supported",
	"unsupported region",
}

type aiCheckResult struct {
	OK     bool   `json:"ok"`
	Region string `json:"region,omitempty"`
	ExitIP string `json:"exitIp,omitempty"`
	APIMsg string `json:"apiMessage,omitempty"`
	Web    string `json:"web,omitempty"`
	Detail string `json:"detail"`
}

// aiRefusal reports whether Google's own message says the location is the
// reason. Kept as a function so the keyword set has one home next to the
// calibration note above.
func aiRefusal(message string) bool {
	lower := strings.ToLower(message)
	for _, kw := range aiRefusalKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// judgeAICheck turns raw probe observations into a verdict. Pure, so the
// matrix is testable without any network. The booleans read: meta answered,
// the API call succeeded at the transport level, the web call succeeded.
func judgeAICheck(region, exitIP string, metaErr error, apiStatus int, apiMsg string, apiErr error, webStatus int, webLocation string, webErr error) aiCheckResult {
	res := aiCheckResult{Region: region, ExitIP: exitIP, APIMsg: apiMsg}
	if webErr == nil && webStatus != 0 {
		res.Web = fmt.Sprintf("%d", webStatus)
		if webLocation != "" {
			res.Web += " → " + webLocation
		}
	}

	metaFailed := metaErr != nil
	regionKnown := !metaFailed && region != ""
	regionBlocked := regionKnown && aiGeminiUnsupported[region]
	apiAnswered := apiErr == nil && apiStatus != 0
	apiRefusal := apiAnswered && aiRefusal(apiMsg)

	// Judge primarily on the live connection result rather than short-circuiting
	// on Cloudflare's GeoIP guess alone: we always probe Gemini's API and web
	// endpoints over the active tunnel and surface what actually came back.
	if apiRefusal {
		res.Detail = fmt.Sprintf("Google 拒绝了该出口的 AI 访问（HTTP %d，%s）：换节点", apiStatus, condense(apiMsg))
		return res
	}
	if !apiAnswered {
		if metaFailed {
			res.Detail = "出口探测与 AI 端点均不可达：会话可能已断开，或隧道不通"
		} else {
			res.Detail = fmt.Sprintf("Gemini API 端点不可达（%v）：出口地区 %s，当前链路对 AI 服务不通", apiErr, region)
		}
		return res
	}
	if regionBlocked {
		// Actual API connection answered without an explicit location refusal,
		// so report the real HTTP result while warning that Cloudflare attributes
		// the exit to a restricted region (an unauthenticated API call cannot
		// rule out Google's client-side region gate).
		summary := fmt.Sprintf("HTTP %d", apiStatus)
		if apiMsg != "" {
			summary += "，" + condense(apiMsg)
		}
		res.Detail = fmt.Sprintf("AI 端点已连通（%s），但 Cloudflare 将出口 %s 归属为受限地区，未带密钥探测无法排除网页端限制：请打开 gemini.google.com 实测或换节点", summary, region)
		return res
	}

	// The API answered and did not refuse by name. With a known, non-blocked
	// region that is a pass; with an unknown region (Cloudflare unreachable —
	// some VPN Gate exits blackhole it while the tunnel works) the honest
	// verdict is "cannot fully confirm".
	if regionKnown {
		res.OK = true
		res.Detail = fmt.Sprintf("未发现地区限制：出口 %s，AI 端点实际应答（HTTP %d，最终以网页实际体验为准）", region, apiStatus)
	} else {
		res.Detail = fmt.Sprintf("出口地区无法确认（Cloudflare 不可达），AI 端点已实际应答（HTTP %d）且未见拒绝：请在浏览器里打开 gemini.google.com 做最终确认", apiStatus)
	}
	return res
}

// probeAI runs all three requests concurrently through the session's mixed port
// and returns the verdict. Each request carries the caller's context so a
// Ctrl-C or an app-side cancel stops in-flight probes instead of orphaning them.
func probeAI(ctx context.Context, mixedPort int) aiCheckResult {
	proxyURL := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", mixedPort)}
	client := &http.Client{
		Timeout: aiCheckTimeout,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var (
		region, exitIP string
		metaErr        error
		apiStatus      int
		apiMsg         string
		apiErr         error
		webStatus      int
		webLocation    string
		webErr         error
		wg             sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		region, exitIP, metaErr = aiFetchMeta(ctx, client)
	}()
	go func() {
		defer wg.Done()
		apiStatus, apiMsg, apiErr = aiFetchAPI(ctx, client)
	}()
	go func() {
		defer wg.Done()
		webStatus, webLocation, webErr = aiFetchGemini(ctx, client)
	}()
	wg.Wait()
	return judgeAICheck(region, exitIP, metaErr, apiStatus, apiMsg, apiErr, webStatus, webLocation, webErr)
}

// aiFetchMeta reads the exit's region and IP from Cloudflare's trace endpoint.
func aiFetchMeta(ctx context.Context, client *http.Client) (region, exitIP string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, aiCheckMetaURL, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", "", err
	}
	region, exitIP = parseCFTrace(string(raw))
	if region == "" && exitIP == "" {
		return "", "", errors.New("empty cloudflare trace response")
	}
	return region, exitIP, nil
}

// parseCFTrace extracts loc (region) and ip from Cloudflare's /cdn-cgi/trace
// plain-text response (`key=value` lines).
func parseCFTrace(body string) (region, exitIP string) {
	for _, line := range strings.Split(body, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "loc":
			region = strings.ToUpper(strings.TrimSpace(v))
		case "ip":
			exitIP = strings.TrimSpace(v)
		}
	}
	return region, exitIP
}

// aiFetchAPI calls Gemini's models list without a key. It always answers with
// a JSON error (permission, key, or location) and that message is the signal;
// the status rides along for the verdict's HTTP context.
func aiFetchAPI(ctx context.Context, client *http.Client) (status int, message string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, aiCheckAPIURL, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	status = resp.StatusCode
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil && strings.TrimSpace(body.Error.Message) != "" {
		message = strings.TrimSpace(body.Error.Message)
		return status, message, nil
	}
	// A non-JSON body is still an answer the verdict can use; carry a short
	// UTF-8-safe form so the tooltip shows what actually came back.
	message = strings.TrimSpace(string(raw))
	if utf8.RuneCountInString(message) > 120 {
		message = string([]rune(message)[:120]) + "…"
	}
	return status, message, nil
}

// aiFetchGemini asks the web app without following redirects. Status-only:
// the SPA renders refusals client-side, so this is carried for context, and
// the measured 200-to-restricted-region is exactly why it cannot be the
// verdict.
func aiFetchGemini(ctx context.Context, client *http.Client) (status int, location string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, aiCheckGeminiURL, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location"), nil
}

func runCheckAICmd(ctx context.Context, opts options) error {
	st, err := loadState()
	if err != nil || !st.Connected || st.MixedPort <= 0 {
		return errors.New("当前没有运行中的会话：请先连接，再检测 AI 连通性")
	}
	res := probeAI(ctx, st.MixedPort)
	if opts.aiJSON {
		raw, merr := json.Marshal(res)
		if merr != nil {
			return merr
		}
		fmt.Println(string(raw))
		return nil
	}
	if res.Region != "" || res.ExitIP != "" {
		fmt.Printf("出口：%s（%s）\n", res.Region, res.ExitIP)
	}
	if res.APIMsg != "" {
		fmt.Printf("AI 端点应答：%s\n", res.APIMsg)
	}
	if res.Web != "" {
		fmt.Printf("网页探测：%s\n", res.Web)
	}
	fmt.Println(res.Detail)
	return nil
}

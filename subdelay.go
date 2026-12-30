package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

// Subscription latency test. mihomo exposes GET /proxies/{name}/delay, which
// dials a test URL through exactly that outbound. Nothing has to route through
// the proxy for this to work, so a throwaway core on private ports can measure
// every imported node without touching the live session, the system proxy or
// the user's config.yaml.

const (
	// gstatic's generate_204 is what every Clash client tests against, so the
	// number here is comparable with the one Mihomo Party shows.
	subDelayTestURL  = "https://www.gstatic.com/generate_204"
	subDelayWorkers  = 16
	subDelayCoreWait = 20 * time.Second
	// subDelayTimeoutMS is the per-proxy ceiling the core applies. Clash
	// clients use 5000ms; keeping the same value is what makes the numbers
	// comparable with them.
	subDelayTimeoutMS = 5000
	// probeGroupName is the select group the throwaway core exposes; the group
	// delay API tests every proxy in it in one call.
	probeGroupName = "PROBE"
)

func freeTCPPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// probeSubscriptionConfig is deliberately minimal: proxies plus one select
// group, no geo rules, no tun, no DNS. mihomo only needs the outbound
// definitions to answer the delay API.
func probeSubscriptionConfig(proxies []ProxySpec, mixedPort, apiPort int) []byte {
	// The probe core is a second chance to fail on the same bad entry: it used to
	// render every spec verbatim, so one placeholder node (no cipher) made mihomo
	// refuse the file and the whole latency test reported "core never became
	// ready" while the real nodes were fine.
	proxies = usableProxySpecs(proxies)
	var b strings.Builder
	fmt.Fprintf(&b, "mixed-port: %d\n", mixedPort)
	// Loopback-only binds keep Windows Firewall from prompting for the core.
	b.WriteString("allow-lan: false\nbind-address: 127.0.0.1\n")
	fmt.Fprintf(&b, "external-controller: 127.0.0.1:%d\n", apiPort)
	b.WriteString("mode: direct\nlog-level: error\nipv6: false\n")
	// unified-delay reports the connection-setup time instead of the whole HTTP
	// round trip, which is exactly how Mihomo Party measures. Without it every
	// node here read ~300 ms higher than the same node in Party (DNS + TCP +
	// TLS handshake folded into the number), and a 92 ms node showed as 399 ms.
	b.WriteString("unified-delay: true\ntcp-concurrent: true\n")
	// A resolver block is not optional here. Without it mihomo resolves every
	// proxy-server hostname with the *system* resolver, which on this network
	// fails or crawls for a good half of the CDN front domains — those nodes then
	// time out before the handshake even starts, and the list looks far worse
	// than the same subscription in Clash Party (which always ships a resolver).
	// 1.1.1.1 first, domestic as fallback. A CDN front domain is routed by SNI:
	// the domestic resolvers answer with a Fastly edge (146.75.113.x) that accepts
	// the TCP connection but fails the TLS handshake for this hostname, so every
	// node on the subscription times out before its handshake even starts.
	// Verified against the user's subscription: 119.29.29.29 -> 146.75.113.242
	// (dead end), 1.1.1.1 -> 151.101.x.x (works, 1349ms / 1657ms measured).
	// That ordering did not survive contact with the network: by 2026-12-21 the
	// 1.1.1.1 DoH handshake itself fails here, and every domain-based
	// subscription probed 504-everything while IP-typed ones stayed healthy.
	// Domestic DoH now leads (223.5.5.5 52ms / doh.pub 262ms measured) with
	// 8.8.8.8 as the overseas fallback — the same resolvers, in the same order,
	// as a live session's proxy-server-nameserver (subconfig.go). The accepted
	// trade-off is the historical Fastly-front regression risk above; if a CDN
	// front subscription goes dark again, the per-node failure reasons now
	// surfaced on 504 runs will say "TLS handshake" instead of a bare timeout.
	b.WriteString("dns:\n  enable: true\n  ipv6: false\n  use-hosts: false\n")
	// The probe must resolve the node exactly the way the connect will,
	// otherwise a node can measure fine here and still fail to dial.
	b.WriteString("  nameserver:\n    - https://223.5.5.5/dns-query\n    - https://doh.pub/dns-query\n    - https://8.8.8.8/dns-query\n    - 223.5.5.5\n    - 8.8.8.8\n")
	// Include domestic DoH (AliDNS / DNSPod) alongside 8.8.8.8 in
	// proxy-server-nameserver: this throwaway probe core runs in direct mode
	// with no upstream proxy. Relying only on 1.1.1.1/8.8.8.8 caused every
	// domain-based subscription (魔戒, ikuu, udptool) to 504 on networks where
	// 1.1.1.1 DoH fails TLS handshake or 8.8.8.8 is throttled, while IP-based
	// subscriptions kept working.
	b.WriteString("  proxy-server-nameserver:\n    - https://223.5.5.5/dns-query\n    - https://doh.pub/dns-query\n    - https://8.8.8.8/dns-query\n    - 223.5.5.5\n    - 8.8.8.8\n")
	b.WriteString("proxies:\n")
	writeProxySpecs(&b, proxies)
	b.WriteString("proxy-groups:\n  - name: PROBE\n    type: select\n    proxies:\n")
	for _, p := range proxies {
		fmt.Fprintf(&b, "      - %q\n", p.Name)
	}
	b.WriteString("rules:\n  - MATCH,DIRECT\n")
	return []byte(b.String())
}

// subDelayDiagnoseMax is the list size up to which a fully-dead group gets
// per-node re-probes: at 16 workers a 50-node list re-probes in ~16 s, inside
// the caller's 90 s budget, while 107+ nodes only re-learn the same 0/N at a
// 40-70 s cost.
const subDelayDiagnoseMax = 50

// probeIndividually falls back to one /proxies/{name}/delay call per node.
// With verbose set, every failure's reason is also echoed to the UI, which is
// how "DNS resolver unreachable" (a blocked DoH egress) becomes distinguishable
// from "server unreachable" (a dead node) in the panel.
func probeIndividually(ctx context.Context, apiPort int, proxies []ProxySpec, logf func(string), verbose bool) (map[string]int, map[string]bool) {
	results := make(map[string]int, len(proxies))
	failed := make(map[string]bool, len(proxies))
	var mu sync.Mutex
	sem := make(chan struct{}, subDelayWorkers)
	var wg sync.WaitGroup
	done := 0
	for _, p := range proxies {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			select {
			case <-ctx.Done():
				return
			case sem <- struct{}{}:
			}
			defer func() { <-sem }()
			d, err := core.ProxyDelay(apiPort, name, subDelayTestURL)
			mu.Lock()
			if err == nil && d > 0 {
				results[name] = int(d)
			} else {
				failed[name] = true
			}
			// log.Printf goes to xehn.log (the GUI redirects stderr there), so a
			// 0/N report leaves evidence on disk instead of only in the panel.
			if err != nil {
				log.Printf("probe delay %q failed: %v", name, err)
			} else if d <= 0 {
				log.Printf("probe delay %q returned %d", name, d)
			}
			if verbose && err != nil && logf != nil {
				logf(fmt.Sprintf("  %s 失败原因: %s", name, err.Error()))
			}
			done++
			if logf != nil && done%20 == 0 {
				logf(fmt.Sprintf("延迟测试 %d/%d…", done, len(proxies)))
			}
			mu.Unlock()
		}(p.Name)
	}
	wg.Wait()
	return results, failed
}

// measureProxyDelays hits the delay API for every name in parallel. A name
// present in failed did answer the API but not the test URL (timeout, refused,
// blocked), which the list paints as a red 超时 instead of an empty dash.
func measureProxyDelays(ctx context.Context, apiPort int, proxies []ProxySpec, logf func(string)) (map[string]int, map[string]bool) {
	// One group call first: mihomo schedules the probes itself, which is the
	// same path Clash clients use. Firing 16 concurrent /proxies/{name}/delay
	// requests from outside instead made far more nodes time out than the
	// reference client reported for the identical subscription.
	if logf != nil {
		logf(fmt.Sprintf("延迟测试：%d 个节点（核心内置并发）…", len(proxies)))
	}
	handleGroup := func(ms map[string]int64) (map[string]int, map[string]bool) {
		results := make(map[string]int, len(ms))
		failed := make(map[string]bool, len(proxies))
		for _, p := range proxies {
			if v, ok := ms[p.Name]; ok {
				results[p.Name] = int(v)
			} else {
				failed[p.Name] = true
			}
		}
		if logf != nil {
			logf(fmt.Sprintf("延迟测试完成：%d/%d 个有响应", len(results), len(proxies)))
		}
		// The group call only reports the survivors, so a "0/N" run says nothing
		// about WHY. For small lists (the common case: a handful of nodes) the
		// extra probe per failure is cheap and the reason is worth showing;
		// XEHN_PROBE_VERBOSE forces it on for large lists too.
		if logf != nil && (len(proxies) <= 10 || os.Getenv("XEHN_PROBE_VERBOSE") != "") {
			for _, p := range proxies {
				if !failed[p.Name] {
					continue
				}
				d, derr := core.ProxyDelay(apiPort, p.Name, subDelayTestURL)
				if derr == nil && d > 0 {
					results[p.Name] = int(d)
					delete(failed, p.Name)
					logf(fmt.Sprintf("  %s 重测成功: %dms", p.Name, d))
					continue
				}
				msg := "无响应"
				if derr != nil {
					msg = derr.Error()
				}
				logf(fmt.Sprintf("  %s 失败原因: %s", p.Name, msg))
			}
		}
		return results, failed
	}
	ms, gerr := core.ProxyGroupDelay(apiPort, probeGroupName, subDelayTestURL, subDelayTimeoutMS)
	if gerr == nil && len(ms) > 0 {
		log.Printf("probe group ok: %d/%d answered", len(ms), len(proxies))
		return handleGroup(ms)
	}
	if gerr != nil {
		log.Printf("probe group call failed: %v", gerr)
		// HTTP 504 from mihomo's /group/{name}/delay means the core already
		// probed every proxy concurrently and 0 answered within the timeout.
		if strings.Contains(gerr.Error(), "group delay 504") {
			if ctx.Err() != nil {
				return map[string]int{}, map[string]bool{}
			}
			// A single 504 can be a transient blip (a DNS hiccup, a momentary
			// loss), so retry the group call once before declaring the whole
			// list dead.
			ms2, err2 := core.ProxyGroupDelay(apiPort, probeGroupName, subDelayTestURL, subDelayTimeoutMS)
			if err2 == nil && len(ms2) > 0 {
				log.Printf("probe group retry ok: %d/%d answered", len(ms2), len(proxies))
				if logf != nil {
					logf("全部超时后重试一次，部分节点有响应")
				}
				return handleGroup(ms2)
			}
			if err2 != nil {
				log.Printf("probe group retry failed: %v", err2)
			}
			if ctx.Err() != nil {
				return map[string]int{}, map[string]bool{}
			}
			// Two consecutive 504s: every node went silent inside one probe
			// window. That is almost never "the user's network is down" — an
			// IP-typed subscription (names like "1.2.3.4 443") measures fine
			// while a domain-typed one is fully dead, because what got blocked
			// is the probe core's own DoH egress, not the machine's uplink.
			// Small lists can afford per-node probes, and their per-node
			// failure reason is the only way to tell "resolver unreachable"
			// from "server unreachable"; for large lists the same verdict is
			// not worth 40-70 s of waiting.
			if len(proxies) <= subDelayDiagnoseMax {
				if logf != nil {
					logf("全部超时，逐个重测收集失败原因…")
				}
				results, failed := probeIndividually(ctx, apiPort, proxies, logf, true)
				if len(results) > 0 {
					if logf != nil {
						logf(fmt.Sprintf("延迟测试完成（逐个重测）：%d/%d 个有响应", len(results), len(proxies)))
					}
					return results, failed
				}
				if logf != nil {
					logf(fmt.Sprintf("延迟测试完成：0/%d 个有响应（逐个重测也全部超时：多为节点失效或域名解析被干扰；若其他订阅同时段测速正常，则本机网络没有问题）", len(proxies)))
				}
				return map[string]int{}, failed
			}
			failed := make(map[string]bool, len(proxies))
			for _, p := range proxies {
				failed[p.Name] = true
			}
			if logf != nil {
				logf(fmt.Sprintf("延迟测试完成：0/%d 个有响应（该订阅所有节点 5 秒内无响应：多为节点失效或域名解析被干扰；若其他订阅同时段测速正常，则本机网络没有问题）", len(proxies)))
			}
			return map[string]int{}, failed
		}
	} else {
		log.Printf("probe group call returned 0 entries")
	}
	return probeIndividually(ctx, apiPort, proxies, logf, false)
}

// subDelayReport is everything one latency run learns about the node list:
// the measured delay, which nodes were tested and did not answer, and the exit
// country resolved for the ones the name did not already advertise.
type subDelayReport struct {
	MS     map[string]int
	Failed map[string]bool
	CC     map[string]string
}

// withTempCore renders a throwaway core on private ports, starts it, and runs fn
// with the ports it actually bound. The temp work dir is removed on return, so a
// running session's config.yaml is never touched.
func withTempCore(ctx context.Context, tag string, build func(mixedPort, apiPort int) []byte, fn func(mixedPort, apiPort int) error) error {
	bin, err := probeCoreBinary()
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}
	mixedPort, err := freeTCPPort()
	if err != nil {
		return err
	}
	apiPort, err := freeTCPPort()
	if err != nil {
		return err
	}
	workDir, err := os.MkdirTemp("", "orbit-probe-")
	if err != nil {
		return err
	}
	// XEHN_KEEP_PROBE_DIR keeps the throwaway core's directory (config + log) for
	// diagnosis: a probe that reports 0/N without any visible reason needs its
	// generated YAML and core log inspected after the fact.
	if os.Getenv("XEHN_KEEP_PROBE_DIR") == "" {
		defer os.RemoveAll(workDir)
	} else {
		fmt.Fprintf(os.Stderr, "probe dir kept: %s\n", workDir)
	}

	c, err := core.New(core.Config{
		BinaryPath: bin,
		WorkDir:    workDir,
		MixedPort:  mixedPort,
		APIPort:    apiPort,
	})
	if err != nil {
		return err
	}
	if err := c.WriteConfig(build(mixedPort, apiPort)); err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return fmt.Errorf("%s核心启动失败: %w", tag, err)
	}
	defer c.Stop()
	readyCtx, cancel := context.WithTimeout(ctx, subDelayCoreWait)
	defer cancel()
	if err := c.WaitReady(readyCtx); err != nil {
		// "exited before it became ready" is the only thing the API poll can
		// say; the reason is in the core's own log, which lives in the throwaway
		// dir and used to die with it. Carry the tail out so the GUI log names
		// the offending proxy instead of blaming the network.
		if tail := tailText(filepath.Join(workDir, "core.log"), 6); tail != "" {
			return fmt.Errorf("%s核心未就绪: %w（内核日志: %s）", tag, err, tail)
		}
		return fmt.Errorf("%s核心未就绪: %w", tag, err)
	}
	// WaitReady only proves the REST API answers. The mixed listener binds on its
	// own schedule, and probing it too early returns "connection refused" — which
	// the caller reads as "this base endpoint cannot forward data", walks the
	// whole candidate list, and looks like an endless reconnect loop.
	// Three seconds was enough on an idle machine and not on a busy one: a
	// loaded Mac took longer to bind the mixed port, and the caller read
	// "端口未就绪" as "this node cannot forward data".
	if err := waitListening(ctx, mixedPort, 8*time.Second); err != nil {
		return fmt.Errorf("%s: 代理端口 %d 未就绪: %w", tag, mixedPort, err)
	}
	return fn(mixedPort, apiPort)
}

// waitTCPListening blocks until addr accepts a TCP connection. mihomo serves
// its resolver on TCP as well as UDP, which makes a plain connect a valid
// readiness probe for a listener UDP cannot report.
func waitTCPListening(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond); err == nil {
			_ = conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s 在 %s 内未开始监听", addr, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// waitListening blocks until something accepts TCP on the loopback port.
func waitListening(ctx context.Context, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		if c, err := net.DialTimeout("tcp", addr, 250*time.Millisecond); err == nil {
			_ = c.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("端口 %d 在 %s 内未开始监听", port, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// startProbeCore renders a throwaway core on private ports and runs fn against
// its API port.
func startProbeCore(ctx context.Context, proxies []ProxySpec, extraYAML string, fn func(apiPort int) error) error {
	return withTempCore(ctx, "延迟测试", func(mixedPort, apiPort int) []byte {
		return append(probeSubscriptionConfig(proxies, mixedPort, apiPort), []byte(extraYAML)...)
	}, func(_, apiPort int) error {
		return fn(apiPort)
	})
}

// probeCoreBinary resolves the core the throwaway probes run. The portable
// package ships core/mihomo.exe next to the exe, while the writable app dir
// only gets a copy once a connect has run; EnsureBinary covers both, and
// XEHN_PROBE_CORE overrides it for diagnosis.
func probeCoreBinary() (string, error) {
	cDir, err := coreDir()
	if err != nil {
		return "", fmt.Errorf("数据目录不可用: %w", err)
	}
	syncBundledResources(cDir)
	bundled := os.Getenv("XEHN_PROBE_CORE")
	if bundled == "" {
		if exe, eerr := os.Executable(); eerr == nil {
			p := filepath.Join(filepath.Dir(exe), coreDirName, core.ExeName())
			if fi, serr := os.Stat(p); serr == nil && fi.Size() > 0 {
				bundled = p
			}
		}
	}
	bin, err := core.EnsureBinary(cDir, bundled)
	if err != nil {
		return "", fmt.Errorf("找不到 mihomo 核心: %w", err)
	}
	return bin, nil
}

// tailText returns the last n non-empty lines of a file, flattened to one line
// so it survives a single-line log entry.
func tailText(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const maxBytes = 64 << 10
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	off := fi.Size() - maxBytes
	if off < 0 {
		off = 0
	}
	buf := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(buf)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if i := strings.Index(l, "level="); i > 0 {
			l = l[i:]
		}
		out = append(out, l)
	}
	return strings.Join(out, " | ")
}

// pruneUnloadableProxies asks the core itself which nodes it will load. One bad
// node used to cost the whole latency test (and, before the group fix, the
// whole connect), and the field rules in proxySpecUnusable can only cover what
// is known: mihomo's per-protocol requirements change between releases. Parsing
// locally with `-t` settles it in milliseconds and reports the core's exact
// complaint per node.
func pruneUnloadableProxies(ctx context.Context, bin string, proxies []ProxySpec, logf func(string)) []ProxySpec {
	usable := usableProxySpecs(proxies)
	if len(usable) == 0 {
		return nil
	}
	dir, err := os.MkdirTemp("", "orbit-validate-")
	if err != nil {
		return usable
	}
	defer os.RemoveAll(dir)
	// -t parses only: the ports in the skeleton are never bound.
	if verr := core.ValidateConfig(ctx, bin, dir, probeSubscriptionConfig(usable, 7913, 7914)); verr == nil {
		return usable
	} else if logf != nil {
		logf("节点校验：整份配置被内核拒绝，逐个排查节点（" + condense(verr.Error()) + "）")
	}
	kept := make([]ProxySpec, 0, len(usable))
	for _, p := range usable {
		one := []ProxySpec{p}
		if verr := core.ValidateConfig(ctx, bin, dir, probeSubscriptionConfig(one, 7913, 7914)); verr != nil {
			if logf != nil {
				logf(fmt.Sprintf("跳过节点 %q：%s", p.Name, condense(verr.Error())))
			}
			continue
		}
		kept = append(kept, p)
	}
	return kept
}

// condense flattens a multi-line core complaint for the GUI log.
func condense(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	for strings.Contains(s, "  ") {
		s = strings.ReplaceAll(s, "  ", " ")
	}
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// runSubscriptionDelayTest measures every proxy and, for the ones that answered
// without a country in their name, asks each node what country it exits from.
//
// One core, not two. This used to start a throwaway core for the delay pass and
// then a SECOND one for the country pass, each with its own startup (config
// write, process spawn, REST readiness poll) and each paying the full
// subDelayCoreWait ceiling when the machine was busy. Measured: two cores meant
// the whole test took twice as long as the reference client for identical work.
//
// The country pass only needs one extra inbound per node, and mihomo renders
// `listeners:` in the same config, so both passes share a single core. Ports are
// reserved up front and the listeners are emitted only for nodes that actually
// answered, which is decided after the delay pass — so the listener block is
// rendered with the ports for every node and unused ones simply stay idle.
func runSubscriptionDelayTest(ctx context.Context, proxies []ProxySpec, logf func(string)) (subDelayReport, error) {
	if len(usableProxySpecs(proxies)) == 0 {
		return subDelayReport{}, fmt.Errorf("没有可用节点：订阅条目都缺少必填字段（“剩余流量/套餐到期”这类信息行）")
	}
	// Let the core itself decide what it can load before the probe starts. This
	// is the difference between one exotic node breaking every measurement and
	// that node being named and skipped.
	if bin, berr := probeCoreBinary(); berr == nil {
		proxies = pruneUnloadableProxies(ctx, bin, proxies, logf)
		if len(proxies) == 0 {
			return subDelayReport{}, fmt.Errorf("订阅里没有内核能加载的节点（详见上方每个节点被拒绝的原因）")
		}
	} else {
		return subDelayReport{}, berr
	}
	var rep subDelayReport

	// Reserve one loopback port per proxy before the core starts, so the
	// listeners can be part of the same config. reservePorts binds them all at
	// once, so they cannot collide with each other.
	ports := make(map[string]int, len(proxies))
	if free, err := reservePorts(len(proxies)); err == nil {
		for i, p := range proxies {
			ports[p.Name] = free[i]
		}
	}

	err := startProbeCore(ctx, proxies, geoListenerYAML(ports), func(apiPort int) error {
		rep.MS, rep.Failed = measureProxyDelays(ctx, apiPort, proxies, logf)
		// Same core, same listeners: only the nodes that answered are asked for
		// their country, so a dead node costs nothing here.
		rep.CC = probeProxyCountries(ctx, portsFor(ports, proxies, rep.MS), logf)
		return nil
	})
	if err != nil {
		return rep, err
	}
	return rep, nil
}

// portsFor narrows the reserved port map to the nodes whose country actually has
// to be discovered: the delay test answered AND the name carried no country.
//
// The second condition is the expensive one to get wrong. Most subscriptions
// name their nodes after the country ("HK-vless", "SG-trojan 2"), and
// ParseSubscription already fills ProxySpec.CC from that name. Probing those
// anyway costs a full SOCKS+TLS round trip each — measured on a 20-node
// subscription whose every name was tagged: 5.4s of the 10.6s total was spent
// re-discovering countries that were already known.
func portsFor(all map[string]int, proxies []ProxySpec, ms map[string]int) map[string]int {
	out := make(map[string]int, len(proxies))
	for _, p := range proxies {
		if p.CC != "" || ms[p.Name] <= 0 {
			continue
		}
		if port, ok := all[p.Name]; ok {
			out[p.Name] = port
		}
	}
	return out
}

// geoPass resolves exit countries for nodes that answered the latency test but
// carry no country in their name. One listener per node pins each SOCKS port to
// exactly that outbound, so the probes run in parallel without fighting over a
// shared select group.
func geoPass(ctx context.Context, proxies []ProxySpec, ms map[string]int, logf func(string)) map[string]string {
	need := make([]ProxySpec, 0, len(proxies))
	for _, p := range proxies {
		if p.CC == "" && ms[p.Name] > 0 {
			need = append(need, p)
		}
	}
	if len(need) == 0 {
		return nil
	}
	ports := make(map[string]int, len(need))
	free, err := reservePorts(len(need))
	if err != nil {
		return nil
	}
	for i, p := range need {
		ports[p.Name] = free[i]
	}
	var cc map[string]string
	err = startProbeCore(ctx, proxies, geoListenerYAML(ports), func(int) error {
		cc = probeProxyCountries(ctx, ports, logf)
		return nil
	})
	if err != nil {
		return nil
	}
	return cc
}

// bestMeasuredProxy returns the name with the lowest measured delay, or ""
// when nothing has been tested yet.
func bestMeasuredProxy(proxies []ProxySpec) string {
	best, bestMS := "", 0
	for _, p := range proxies {
		if p.DelayMS <= 0 {
			continue
		}
		if best == "" || p.DelayMS < bestMS {
			best, bestMS = p.Name, p.DelayMS
		}
	}
	return best
}

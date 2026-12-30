package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

// Mode B (Clash subscription) connect pipeline.
//
// It deliberately shares nothing with the WARP lifecycle: no account, no
// endpoint scan, no Cloudflare edge. The imported node is the first hop and
// stays the first hop whether the session exits directly, through Psiphon or
// through a VPN Gate relay. Before this existed, a subscription connect still
// registered a WARP account and swept the endpoint space (the log showed
// "[AWG] 扫描 WARP 端点…" and a 1-2 minute wait) only to throw the endpoint
// away when the config rendered — work that was pure latency and, worse, made
// "订阅模式不使用 WARP" false.
//
// The data-plane half (verifyTunnel, throughput probe, system proxy, state) is
// startAndVerify's, unchanged: it renders through renderClientConfig, which
// branches into renderSubscriptionConfig for this mode.

// runConnectSubscription brings a subscription session up. Three shapes share
// the pipeline: bare node, node + Psiphon exit, node + VPN Gate exit.
// subConnectBudget bounds one subscription connect across every node it tries.
// A dead node costs the core wait plus both data-plane probes, so four of them
// used to exceed the desktop app's 120 s command timeout: the app killed the
// engine mid-session and was left with a core and a half-written state. The
// ceiling makes the engine fail first, with a reason.
const subConnectBudget = 100 * time.Second

func runConnectSubscription(ctx context.Context, opts options) error {
	if opts.mixedPort == 0 {
		opts.mixedPort = core.DefaultMixedPort
	}
	if opts.apiPort == 0 {
		opts.apiPort = core.DefaultAPIPort
	}
	if len(opts.customProxies) == 0 {
		return fmt.Errorf("订阅模式没有可用节点：请先在「节点」页导入订阅链接或配置文件")
	}
	if opts.tunMode && !core.IsElevated() {
		return fmt.Errorf("TUN 模式需要管理员权限：请以管理员身份重新运行本程序")
	}
	// The user picked a node; the endpoint speed gate exists to rotate WARP
	// edges and would only turn a slow-but-working subscription node into a
	// failed connect.
	opts.speedGate = false
	// A stale chain from an earlier mode A run must not leak into the render.
	outer = nil
	chainUserProto = ""

	// Auto-select resolves here, not only in the settings snapshot: a repair
	// rebuilds options from state.json + settings.json and must reach the same
	// node.
	if opts.activeProxy == "" {
		if best := bestMeasuredProxy(opts.customProxies); best != "" {
			opts.activeProxy = best
		}
	}
	if opts.activeProxy == "" {
		opts.activeProxy = opts.customProxies[0].Name
	}

	cDir, err := coreDir()
	if err != nil {
		return err
	}
	syncBundledResources(cDir)
	bin, err := core.EnsureBinary(cDir, opts.corePath)
	if err != nil {
		return err
	}

	// mihomo refuses an entire config over one proxy it cannot load, and the
	// field table in proxySpecUnusable cannot keep up with per-protocol rules
	// (reality-opts needs public-key, an ss cipher must exist in the build, …).
	// The latency probe already asks the core; the connect path has to ask too,
	// otherwise a single exotic node keeps sinking every session while the node
	// list looks perfectly healthy.
	opts.customProxies = pruneUnloadableProxies(ctx, bin, opts.customProxies, stageMsg)
	if len(opts.customProxies) == 0 {
		return fmt.Errorf("订阅里没有内核能加载的节点（上面每一行都写了被拒绝的原因）")
	}

	label := "订阅"
	if opts.psiphonMode {
		label = "订阅+Psiphon"
	}
	if opts.openvpnMode {
		label = "订阅+VPN Gate"
	}
	stageMsg(fmt.Sprintf("[%s] 前置节点 %s", label, opts.activeProxy))
	stageMsg(fmt.Sprintf("[%s] 开始连接（不使用 WARP）…", label))

	// A previous session's core and Psiphon sidecar hold the ports this one
	// needs; reap them before the new render picks its ports.
	reapStaleSession(cDir, opts)

	ce := cachedEndpoint{Endpoint: opts.activeProxy}
	run := protoRun{name: "订阅"}

	switch {
	case opts.psiphonMode:
		exe, err := resolvePsiphonExe(opts, cDir)
		if err != nil {
			return err
		}
		baseConfig, err := resolvePsiphonClientConfig(cDir)
		if err != nil {
			return err
		}
		psPort, err := pickFreePort()
		if err != nil {
			return err
		}
		// Psiphon's own dials go to the subscription node: the config emits a
		// dedicated SOCKS inbound (underlaySocksPort) whose traffic is routed
		// to SUB-BASE, so Psiphon never dials the relay directly.
		launch := psiphonLaunch{
			ExePath:        exe,
			DataDir:        filepath.Join(cDir, "psiphon-data"),
			BaseConfigPath: baseConfig,
			Upstream:       fmt.Sprintf("socks5://127.0.0.1:%d", underlaySocksPort(opts.mixedPort)),
			SocksPort:      psPort,
			EgressRegion:   opts.psiphonRegion,
		}
		opts.psiphonSocksPort = psPort
		// One transient underlay hiccup must not end the session: the front
		// node can refuse a dial right after a reconnect (cold WS handshake,
		// rate limit), while the same node worked seconds earlier. The OpenVPN
		// branch survives this by rotating relays; a single-node Psiphon
		// session needs explicit retries instead.
		var state clientState
		var lastErr error
		for attempt := 1; attempt <= 3; attempt++ {
			state, lastErr = connectPsiphonOn(ctx, opts, ce, run, bin, cDir, label, launch)
			if lastErr == nil {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(lastErr, errPsiphonPolicyBlocked) || localCoreError(lastErr) {
				return lastErr
			}
			if attempt == 3 {
				break
			}
			wait := time.Duration(attempt) * 3 * time.Second
			stageMsg(fmt.Sprintf("[%s] 第 %d 次尝试失败：%v；%d 秒后重试…", label, attempt, lastErr, int(wait/time.Second)))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		if lastErr != nil {
			return lastErr
		}
		markSubState(&state, opts)
		if err := saveState(state); err != nil {
			fmt.Fprintln(os.Stderr, errPal.warn("state not persisted: "+err.Error()))
		}
		stageMsg(fmt.Sprintf("[%s] 连接成功（前置 = 订阅节点，出口 = Psiphon）", label))
		if !opts.noGuard {
			ensureSessionGuard(state)
		}
		return nil
	case opts.openvpnMode:
		// Subscription mode has no WARP pipeline to pick a relay for us: the
		// caller only sets the switch, so the pool has to be consulted here.
		// Without this the connect died with "VPN Gate 出口缺少节点" no matter
		// how many relays the picker had just measured.
		relays, rerr := subscriptionRelayCandidates(opts)
		if rerr != nil {
			return rerr
		}
		stageMsg(fmt.Sprintf("[%s] 出口候选：%d 个 VPN Gate 节点（按实测速度优先）", label, len(relays)))
		var lastErr error
		for i := range relays {
			if err := ctx.Err(); err != nil {
				return err
			}
			node := relays[i]
			opts.openvpnNode = &node
			stageMsg(fmt.Sprintf("[%s] 前置 %s + 出口节点 %s（%s，%d/%d）…",
				label, opts.activeProxy, node.id(), node.CountryShort, i+1, len(relays)))
			state, serr := startAndVerify(ctx, opts, ce, run, bin, cDir, label, nil)
			if serr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if localCoreError(serr) {
					return fmt.Errorf("本地内核无法启动：%v（请关闭占用同一端口的其它代理客户端后重试）", serr)
				}
				var auth *authRejectError
				if errors.As(serr, &auth) {
					stageMsg(fmt.Sprintf("[%s] 中继 %s 拒绝认证（AUTH_FAILED），换下一个中继…", label, node.id()))
				}
				lastErr = serr
				fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("出口节点 %s: %v", node.id(), serr)))
				markVPNGateFailed(node.id())
				continue
			}
			clearVPNGateFailure(node.id())
			rememberLastGoodVPNGate(node)
			markSubState(&state, opts)
			if err := saveState(state); err != nil {
				fmt.Fprintln(os.Stderr, errPal.warn("state not persisted: "+err.Error()))
			}
			stageMsg(fmt.Sprintf("[%s] 连接成功（前置 = 订阅节点，出口 = VPN Gate %s）", label, node.CountryShort))
			if opts.openvpnNodePin != "" && node.id() != opts.openvpnNodePin {
				stageMsg(fmt.Sprintf("[%s] 注意：固定节点 %s 本次未能连接，实际出口 = %s（你的固定选择仍保留）",
					label, opts.openvpnNodePin, node.id()))
			}
			if !opts.noGuard {
				ensureSessionGuard(state)
			}
			return nil
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("没有可用的 VPN Gate 节点")
		}
		return fmt.Errorf("订阅模式的 VPN Gate 出口全部失败: %w", lastErr)
	}

	// Connect-time failover. A subscription carries a dozen nodes and the one the
	// user pinned — or the one that measured fastest a minute ago — can be dead by
	// the time it is dialled; dying on the first try is what made "connect" feel
	// like a coin flip. The pinned node still goes first, the rest follow in
	// measured order.
	// The plain-node path gets an overall ceiling (see subConnectBudget). The
	// Psiphon and VPN Gate branches above are excluded on purpose: they rotate
	// through public relays, where a working session can legitimately take
	// longer than this budget.
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, subConnectBudget)
		defer cancel()
	}
	candidates := subscriptionFailoverOrder(opts)
	var lastErr error
	deadlineErr := func() error {
		reason := "没有节点完成数据面验证"
		if lastErr != nil {
			reason = lastErr.Error()
		}
		return fmt.Errorf("订阅连接超时：%d 秒内没有节点通过数据面验证（最后错误：%s）", int(subConnectBudget/time.Second), reason)
	}
	for i, name := range candidates {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return deadlineErr()
			}
			return err
		}
		if i > 0 {
			stageMsg(fmt.Sprintf("[%s] 换下一个节点…", label))
			reapStaleSession(cDir, opts)
		}
		opts.activeProxy = name
		ce.Endpoint = name
		stageMsg(fmt.Sprintf("[%s] 节点 %s（%d/%d）", label, name, i+1, len(candidates)))
		state, serr := startAndVerify(ctx, opts, ce, run, bin, cDir, label, nil)
		if serr == nil {
			markSubState(&state, opts)
			if err := saveState(state); err != nil {
				fmt.Fprintln(os.Stderr, errPal.warn("state not persisted: "+err.Error()))
			}
			stageMsg(fmt.Sprintf("[%s] 连接成功（出口 = %s）", label, opts.activeProxy))
			if !opts.noGuard {
				ensureSessionGuard(state)
			}
			return nil
		}
		if cerr := ctx.Err(); cerr != nil {
			if errors.Is(cerr, context.DeadlineExceeded) {
				return deadlineErr()
			}
			return cerr
		}
		lastErr = serr
		fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("节点 %s 不可用: %v", name, serr)))
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("订阅里没有可用节点")
	}
	return fmt.Errorf("订阅节点全部失败（尝试 %d 个）: %w", len(candidates), lastErr)
}

// subFailoverAttempts bounds the connect-time rotation: enough to survive a few
// dead nodes, few enough that a subscription made entirely of blocked nodes
// fails in seconds instead of minutes.
const subFailoverAttempts = 4

// subscriptionFailoverOrder puts the pinned node first, then the rest by
// measured delay (untested last, original order preserved).
func subscriptionFailoverOrder(o options) []string {
	ordered := make([]ProxySpec, len(o.customProxies))
	copy(ordered, o.customProxies)
	sort.SliceStable(ordered, func(i, j int) bool {
		ai, aj := ordered[i].DelayMS, ordered[j].DelayMS
		if (ai == 0) != (aj == 0) {
			return aj == 0
		}
		return ai < aj
	})
	out := make([]string, 0, len(ordered))
	if o.activeProxy != "" {
		out = append(out, o.activeProxy)
	}
	for _, p := range ordered {
		if p.Name == o.activeProxy {
			continue
		}
		out = append(out, p.Name)
	}
	if len(out) > subFailoverAttempts {
		out = out[:subFailoverAttempts]
	}
	return out
}

// reapStaleSession kills the core / Psiphon left by an earlier session and
// restores the system proxy it had set. Both hold the ports the new session
// needs, and an un-restored proxy snapshot would be orphaned.
func reapStaleSession(cDir string, opts options) {
	st, err := loadState()
	if err != nil {
		return
	}
	// The resolver guard is not covered by the proxy snapshot: it is a TUN-only
	// adapter mutation, and a session that died while guarded leaves the
	// physical adapters pointed at a tunnel that no longer exists. Before the
	// new session rewrites them, put them back — otherwise a subscription
	// connect inherits a machine that cannot resolve anything.
	restoreHostDNS()
	// Same reasoning for the adapter a dead TUN session left installed: it
	// occupies the stable device name this connect is about to reuse, and
	// nothing else will ever remove it. The new session is not up yet, so no
	// one can be holding it open.
	reapOwnTunAdapters()
	if st.Connected && !st.TUN && len(st.ProxySnap) > 0 {
		var snap core.ProxySnapshot
		if json.Unmarshal(st.ProxySnap, &snap) == nil {
			_ = core.UnsetSystemProxy(&snap)
		}
	}
	// A host proxy naming our port is ours whatever the TUN flag says — the
	// previous session may have been a system-proxy one, and this connect is
	// about to point the same port at a brand new core.
	if st.MixedPort > 0 && core.SystemProxyEnabledAt(st.MixedPort) {
		_ = core.ClearSystemProxy()
	}
	if st.CorePID > 0 {
		if kerr := core.KillByPID(st.CorePID, core.CoreInDir(cDir)); kerr == nil {
			fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("killed stale core (pid %d)", st.CorePID)))
		}
	}
	if st.PsiphonPID > 0 {
		if exe, eerr := resolvePsiphonExe(opts, cDir); eerr == nil {
			if kerr := core.KillByPID(st.PsiphonPID, exe); kerr == nil {
				fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("killed stale psiphon (pid %d)", st.PsiphonPID)))
			}
		}
	}
}

// repairSubscriptionOnce is the health guard's mode B repair: bring the same
// subscription session back, on the same front node, without ever scanning a
// WARP endpoint.
func repairSubscriptionOnce(ctx context.Context, opts options, logf func(string)) (clientState, bool) {
	if err := runConnectSubscription(ctx, opts); err != nil {
		if errors.Is(err, context.Canceled) {
			logf("会话已断开，中止修复")
		} else {
			logf("修复失败：" + err.Error())
		}
		return clientState{}, false
	}
	st, err := loadState()
	if err != nil {
		logf("修复后无法读取状态：" + err.Error())
		return clientState{}, false
	}
	return st, true
}

// subscriptionRelayCandidates picks the VPN Gate relays a subscription-mode
// session may exit through, ordered by this client's own measurements.
func subscriptionRelayCandidates(opts options) ([]vpnGateNode, error) {
	nodes, at := loadVPNGateCache()
	if len(nodes) == 0 || time.Since(at) > vpnGateCacheTTL {
		// A stale/empty pool is still worth trying: the picker may have just
		// measured it, and failing here would strand a working session.
		if len(nodes) == 0 {
			return nil, fmt.Errorf("VPN Gate 节点列表为空：请先在出口地区里刷新节点")
		}
	}
	if opts.openvpnNodePin != "" {
		// A pinned relay is the user's choice, but it must not be the ONLY
		// candidate: a single attempt meant one unlucky handshake ended the
		// session with "出口全部失败". Put the pin first, then the fastest
		// measured fallbacks from the same pool (which is the pool the WARP-mode
		// 延迟测试 filled, so both modes share one measurement table).
		var pinned *vpnGateNode
		rest := make([]vpnGateNode, 0, len(nodes))
		for i := range nodes {
			n := nodes[i]
			if n.IP == "" || n.Port <= 0 || n.Profile == "" {
				continue
			}
			if n.id() == opts.openvpnNodePin && pinned == nil {
				pn := n
				pinned = &pn
				continue
			}
			rest = append(rest, n)
		}
		if pinned != nil {
			// Prefer the pinned relay's own country, then anything measured
			// fast; the head of this list is what the session tries first.
			sortVPNGateNodesByLatency(rest)
			out := []vpnGateNode{*pinned}
			for _, n := range rest {
				if len(out) >= 6 {
					break
				}
				if strings.EqualFold(n.CountryShort, pinned.CountryShort) {
					out = append(out, n)
				}
			}
			for _, n := range rest {
				if len(out) >= 6 {
					break
				}
				dup := false
				for _, o := range out {
					if o.id() == n.id() {
						dup = true
						break
					}
				}
				if !dup {
					out = append(out, n)
				}
			}
			return out, nil
		}
	}
	relays := vpnGateCandidates(context.Background(), nodes, opts.openvpnRegion, opts.openvpnNodePin, vpnGateConnectNodes)
	if len(relays) == 0 {
		if opts.openvpnRegion != "" {
			return nil, fmt.Errorf("VPN Gate 当前没有 %s 地区的可用节点，请换一个出口地区", opts.openvpnRegion)
		}
		return nil, fmt.Errorf("VPN Gate 节点列表为空，请稍后重试")
	}
	relays = preferLastGoodVPNGate(relays, opts.openvpnNodePin, opts.openvpnRegion)
	// Six relays is plenty: the pool's head is already speed-ordered, and a
	// subscription session costs one core start per attempt.
	if len(relays) > 6 {
		relays = relays[:6]
	}
	return relays, nil
}

// subscriptionFronts orders the nodes worth carrying a list fetch: the active
// one first, then the fastest measured ones. A single dead front must not cost
// the whole refresh — one 12-second timeout would otherwise read as "订阅模式
// 拉不到节点" even though 50 other nodes were fine.
func subscriptionFronts(s clientSettings) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(name string) {
		if name == "" || seen[name] || len(out) >= 3 {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	add(s.ActiveProxy)
	type cand struct {
		name string
		ms   int
	}
	var best []cand
	for _, p := range s.CustomProxies {
		if p.Name == "" || p.DelayErr || p.DelayMS <= 0 {
			continue
		}
		best = append(best, cand{p.Name, p.DelayMS})
	}
	for i := 0; i < len(best) && len(out) < 3; i++ {
		min := i
		for j := i + 1; j < len(best); j++ {
			if best[j].ms < best[min].ms {
				min = j
			}
		}
		best[i], best[min] = best[min], best[i]
		add(best[i].name)
	}
	if len(out) == 0 {
		for _, p := range s.CustomProxies {
			add(p.Name)
		}
	}
	return out
}

// applySubscriptionURL imports a Clash subscription into this run so the CLI can
// exercise mode B. The GUI does this through the node page, which writes the
// result into settings.json; a headless connect has no import step at all, so
// `connect -sub URL` would otherwise have nothing to render.
//
// It deliberately keeps the result in opts and never saves settings: a test run
// must not repoint a user's installed client at a test subscription.
//
// A cached body is used first (see subcache.go): connecting is not a refresh,
// and paying the provider's 8–60 s on every connect is what made this client
// feel slower than v2rayN for the same nodes. fromCache is true when the list
// did not come from the network, so the caller can retry with a real fetch when
// the requested node is missing from it.
func applySubscriptionURL(ctx context.Context, opts *options) (fromCache bool, err error) {
	if !opts.subRefresh && opts.subCacheMaxAge > 0 {
		if e, ok := loadCachedSubscription(opts.subURL); ok && time.Since(e.FetchedAt) <= opts.subCacheMaxAge {
			if proxies, _, ok := cachedSubProxies(e); ok {
				opts.connMode = "subscription"
				opts.customProxies = proxies
				stageMsg(describeCacheHit(len(proxies), e.FetchedAt))
				return true, nil
			}
		}
	}
	if err := fetchSubscriptionInto(ctx, opts); err != nil {
		// A provider that is slow, rate-limiting or blocked when the user
		// presses Connect must not cost a node list that worked five minutes
		// ago. Say plainly that the stale list is being used.
		if e, ok := loadCachedSubscription(opts.subURL); ok {
			if proxies, _, ok := cachedSubProxies(e); ok {
				fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf(
					"订阅拉取失败（%v）；沿用 %s的 %d 个缓存节点", err, cacheAgeLabel(e.FetchedAt), len(proxies))))
				opts.connMode = "subscription"
				opts.customProxies = proxies
				return true, nil
			}
		}
		return false, err
	}
	return false, nil
}

// fetchSubscriptionInto always goes to the network, then stores the body so the
// next connect (and the next `nodes` run) can start from it.
func fetchSubscriptionInto(ctx context.Context, opts *options) error {
	stageMsg("订阅模式：正在获取订阅…")
	// A connect is interactive: cap the whole fetch so a stuck provider cannot
	// hold the Connect button for the full retry loop. The node page's own
	// refresh keeps its wider budget.
	budget := opts.subFetchBudget
	if budget <= 0 {
		budget = 20 * time.Second
	}
	fetchCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	body, err := FetchSubscription(fetchCtx, opts.subURL, defaultFetchTimeout)
	if err != nil {
		return fmt.Errorf("订阅模式：%w", err)
	}
	parsed, err := ParseSubscription(body)
	if err != nil {
		return fmt.Errorf("订阅模式：解析订阅失败：%w", err)
	}
	if len(parsed.Proxies) == 0 {
		return fmt.Errorf("订阅模式：订阅里没有可用节点")
	}
	_ = saveCachedSubscription(opts.subURL, body)
	opts.connMode = "subscription"
	opts.customProxies = parsed.Proxies
	stageMsg(fmt.Sprintf("订阅模式：已导入 %d 个节点（来源 %s）", len(parsed.Proxies), parsed.Source))
	return nil
}

// markSubState records the front node and the list it came from, so a later
// repair (health guard) rebuilds the same subscription session from state.json
// alone. settings.json only carries a list when the node was imported in a GUI
// session; a URL started from the command line has nothing there.
func markSubState(state *clientState, opts options) {
	state.SubMode = true
	state.SubNode = opts.activeProxy
	state.SubProxies = opts.customProxies
}

// selectSubscriptionNode resolves -sub-node against the imported list. An exact
// name wins; a fragment is accepted only when it is unambiguous, so a typo can
// never silently pick a different country's node; otherwise a 1-based index in
// the same order `xehn nodes` prints.
func selectSubscriptionNode(proxies []ProxySpec, want string) (string, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return "", nil
	}
	if n, err := strconv.Atoi(want); err == nil {
		if n < 1 || n > len(proxies) {
			return "", fmt.Errorf("节点序号 %d 超出范围：订阅里共 %d 个节点", n, len(proxies))
		}
		return proxies[n-1].Name, nil
	}
	var exactIdx []int
	for i, p := range proxies {
		if p.Name == want {
			exactIdx = append(exactIdx, i)
		}
	}
	if len(exactIdx) > 1 {
		indices := make([]string, 0, min(5, len(exactIdx)))
		for i, idx := range exactIdx {
			if i >= 5 {
				break
			}
			indices = append(indices, fmt.Sprintf("#%d", idx+1))
		}
		return "", fmt.Errorf("%q 匹配到 %d 个同名节点，请用序号指定：%s", want, len(exactIdx), strings.Join(indices, " "))
	}
	if len(exactIdx) == 1 {
		return proxies[exactIdx[0]].Name, nil
	}
	lower := strings.ToLower(want)
	var hits []string
	for _, p := range proxies {
		if strings.Contains(strings.ToLower(p.Name), lower) {
			hits = append(hits, p.Name)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		// The provider rotated or retired the node the user had picked. Naming
		// the first few current entries lets them recognize the rotation at a
		// glance without the panel dumping all 107 candidates.
		preview := ""
		if len(proxies) > 0 {
			names := make([]string, 0, 3)
			for i, p := range proxies {
				if i == 3 {
					break
				}
				names = append(names, p.Name)
			}
			preview = "；现在的前几个节点：" + strings.Join(names, " / ")
		}
		return "", fmt.Errorf("所选节点 %q 已不在当前订阅里（提供方可能轮换或下线了它），请到节点页重新选择，或清空节点选择让引擎自动挑最快的可用节点%s", want, preview)
	default:
		shown := hits
		if len(shown) > 5 {
			shown = shown[:5]
		}
		return "", fmt.Errorf("%q 匹配到 %d 个节点，请写得更精确：%s", want, len(hits), strings.Join(shown, " / "))
	}
}

// errHotSwitchUnavailable means the live session cannot hot-switch in-place
// (not connected in direct subscription mode, or the target node is not loaded
// in the running core's proxy list) and the caller should fall back to a full
// reconnect.
var errHotSwitchUnavailable = errors.New("hot-switch unavailable")

// hotSwitchSubscriptionNode switches the active outbound of a running
// subscription session in-place via mihomo's external-controller API, without
// restarting the core or touching the system proxy / DNS settings.
func hotSwitchSubscriptionNode(want string) (string, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return "", fmt.Errorf("未指定目标节点")
	}
	st, err := loadState()
	if err != nil || !st.Connected || st.APIPort <= 0 {
		return "", fmt.Errorf("%w: 当前没有运行中的连接", errHotSwitchUnavailable)
	}
	if !st.SubMode || st.OpenVPNMode || st.PsiphonMode {
		return "", fmt.Errorf("%w: 当前会话不是直连订阅模式", errHotSwitchUnavailable)
	}
	usable := usableProxySpecs(st.SubProxies)
	if len(usable) == 0 {
		return "", fmt.Errorf("%w: 当前会话没有可热切换的节点列表", errHotSwitchUnavailable)
	}
	target, err := selectSubscriptionNode(usable, want)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errHotSwitchUnavailable, err)
	}
	if err := core.SelectProxy(st.APIPort, subBaseGroup, target); err != nil {
		return "", fmt.Errorf("%w: 切换 %s 失败: %v", errHotSwitchUnavailable, subBaseGroup, err)
	}
	if err := core.SelectProxy(st.APIPort, subExitGroup, target); err != nil {
		return "", fmt.Errorf("%w: 切换 %s 失败: %v", errHotSwitchUnavailable, subExitGroup, err)
	}
	st.SubNode = target
	st.Endpoint = target
	_ = saveState(st)
	return target, nil
}

func runSwitchNodeCmd(_ context.Context, opts options) error {
	target, err := hotSwitchSubscriptionNode(opts.subNode)
	if err != nil {
		return err
	}
	fmt.Println(target)
	return nil
}

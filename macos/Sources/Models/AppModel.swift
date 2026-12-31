import AppKit
import Combine
import Foundation
import Network
import Security
import SwiftUI
import UniformTypeIdentifiers


enum ConnectionPhase: Equatable {
    case idle
    case connecting
    case cancelling
    case connected
    case disconnecting
}

struct BuiltinRegionOption: Identifiable, Hashable {
    let code: String
    let label: String
    var id: String { code }

    static let all: [BuiltinRegionOption] = [
        BuiltinRegionOption(code: "", label: "自动（最快直连）"),
        BuiltinRegionOption(code: "JP", label: "🇯🇵 日本 (JP)"),
        BuiltinRegionOption(code: "US", label: "🇺🇸 美国 (US)"),
        BuiltinRegionOption(code: "SG", label: "🇸🇬 新加坡 (SG)"),
        BuiltinRegionOption(code: "HK", label: "🇭🇰 香港 (HK)"),
        BuiltinRegionOption(code: "KR", label: "🇰🇷 韩国 (KR)"),
        BuiltinRegionOption(code: "TW", label: "🇹🇼 台湾 (TW)"),
        BuiltinRegionOption(code: "GB", label: "🇬🇧 英国 (GB)"),
        BuiltinRegionOption(code: "DE", label: "🇩🇪 德国 (DE)"),
        BuiltinRegionOption(code: "NL", label: "🇳🇱 荷兰 (NL)"),
        BuiltinRegionOption(code: "CA", label: "🇨🇦 加拿大 (CA)")
    ]

    static func label(for code: String) -> String {
        all.first(where: { $0.code.caseInsensitiveCompare(code) == .orderedSame })?.label ?? code.uppercased()
    }
}

@MainActor
final class AppModel: ObservableObject {
    @Published var connected = false
    @Published var connectionPhase: ConnectionPhase = .idle
    @Published var isBusy = false
    @Published var busyMessage = ""
    @Published var statusMessage = "Not connected"
    @Published var errorMessage: String?
    private var connectTask: Task<Void, Never>?
    @Published var exitIP = ""
    @Published var country = ""
    // Measured through the mixed port, i.e. what a browser behind this proxy
    // actually looks like. The engine's own exit figure comes from its probe and
    // said nothing about the domestic checkers users try first.
    @Published var externalIP = ""
    @Published var externalCountry = ""
    @Published var exitCheckRunning = false
    @Published var exitCheckNote = ""
    @Published var protocolName = ""
    @Published var endpoint = ""
    @Published var mixedPort = 7890
    // What the next connection asks the engine for; the live port above comes
    // from state.json once a session exists.
    // 10808 matches the port the usual macOS proxy clients and browser profiles
    // are already configured for, so switching to Orbit does not mean re-pointing
    // every app.
    @Published var mixedPortPreference = UserDefaults.standard.object(forKey: "mixedPortPreference") == nil
        ? 10808 : UserDefaults.standard.integer(forKey: "mixedPortPreference") {
        didSet { UserDefaults.standard.set(mixedPortPreference, forKey: "mixedPortPreference") }
    }
    private var syncingExitMode = false

    @Published var useVPNGate = UserDefaults.standard.bool(forKey: "useVPNGate") {
        didSet {
            UserDefaults.standard.set(useVPNGate, forKey: "useVPNGate")
            guard !syncingExitMode else { return }
            syncingExitMode = true
            defer { syncingExitMode = false }
            if useVPNGate {
                if psiphonExit { psiphonExit = false }
                if builtinRegionVia != "vpngate" { builtinRegionVia = "vpngate" }
            } else if builtinRegionVia == "vpngate" {
                builtinRegionVia = "edge"
            }
        }
    }
    // Unified exit region & hop mode across Dashboard, Nodes & Regions, and Settings:
    // - "edge": single-hop direct (WARP edge or subscription node only)
    // - "vpngate": two-hop chain through VPN Gate OpenVPN exit
    // - "psiphon": two-hop chain through Psiphon exit
    @Published var builtinRegion = UserDefaults.standard.string(forKey: "builtinRegion")
        ?? UserDefaults.standard.string(forKey: "vpnGateRegion") ?? "" {
        didSet {
            UserDefaults.standard.set(builtinRegion, forKey: "builtinRegion")
            guard !syncingExitMode else { return }
            syncingExitMode = true
            defer { syncingExitMode = false }
            if vpnGateRegion != builtinRegion { vpnGateRegion = builtinRegion }
        }
    }
    @Published var builtinRegionVia: String = {
        if let saved = UserDefaults.standard.string(forKey: "builtinRegionVia"),
           ["edge", "vpngate", "psiphon"].contains(saved) {
            // Legacy "psiphon" selection now maps to the double-hop option.
            return saved == "psiphon" ? "vpngate" : saved
        }
        if UserDefaults.standard.bool(forKey: "useVPNGate") { return "vpngate" }
        if UserDefaults.standard.bool(forKey: "psiphonExit") { return "psiphon" }
        return "edge"
    }() {
        didSet {
            UserDefaults.standard.set(builtinRegionVia, forKey: "builtinRegionVia")
            guard !syncingExitMode else { return }
            syncingExitMode = true
            defer { syncingExitMode = false }
            switch builtinRegionVia {
            case "vpngate":
                if !useVPNGate { useVPNGate = true }
                if psiphonExit { psiphonExit = false }
            case "psiphon":
                if !psiphonExit { psiphonExit = true }
                if useVPNGate { useVPNGate = false }
            default:
                if useVPNGate { useVPNGate = false }
                if psiphonExit { psiphonExit = false }
            }
        }
    }
    @Published var vpnGateRegion = UserDefaults.standard.string(forKey: "vpnGateRegion")
        ?? UserDefaults.standard.string(forKey: "builtinRegion") ?? "" {
        didSet {
            UserDefaults.standard.set(vpnGateRegion, forKey: "vpnGateRegion")
            guard !syncingExitMode else { return }
            syncingExitMode = true
            defer { syncingExitMode = false }
            if builtinRegion != vpnGateRegion { builtinRegion = vpnGateRegion }
        }
    }

    var isChainedBaseProtocol: Bool {
        baseProtocol == "wwarp" || baseProtocol == "masque-mm"
    }

    var isDoubleHop: Bool {
        builtinRegionVia != "edge"
    }

    var hopBadgeText: String {
        if exitChannel == "subscription" {
            return "手动订阅"
        }
        return isDoubleHop ? "内置双层" : "内置单层"
    }

    var topologySummary: String {
        let region = builtinRegion.trimmingCharacters(in: .whitespaces).uppercased()
        let regionText = region.isEmpty ? "自动最快" : BuiltinRegionOption.label(for: region)
        if exitChannel == "subscription" {
            let node = selectedNode.isEmpty ? "自动最快节点" : selectedNode
            return "手动模式：订阅（\(node)）"
        }
        if isDoubleHop {
            return "内置双层（\(regionText)）：自动优选最快底层协议 + 外层中继，失败自动切换"
        }
        return "内置单层（\(regionText)）：自动优选最快协议直连，失败自动切换其他方式"
    }
    @Published var baseProtocol = UserDefaults.standard.string(forKey: "baseProtocol") ?? "awg" {
        didSet { UserDefaults.standard.set(baseProtocol, forKey: "baseProtocol") }
    }
    @Published var innerProtocol = UserDefaults.standard.string(forKey: "innerProtocol") ?? "wg" {
        didSet { UserDefaults.standard.set(innerProtocol, forKey: "innerProtocol") }
    }
    @Published var outerProtocol = UserDefaults.standard.string(forKey: "outerProtocol") ?? "wg" {
        didSet { UserDefaults.standard.set(outerProtocol, forKey: "outerProtocol") }
    }
    // The engine already ships every routing preset; until now the app pinned the
    // default and the other four were unreachable.
    @Published var routeMode = UserDefaults.standard.string(forKey: "routeMode") ?? "bypass" {
        didSet { UserDefaults.standard.set(routeMode, forKey: "routeMode") }
    }
    // Opt-in ad/tracker block: one geosite category rejected before the preset
    // split, behind the user's own rules. Defaults off — the block is
    // opinionated, and a household filter may already cover it.
    @Published var blockAds = UserDefaults.standard.bool(forKey: "blockAds") {
        didSet { UserDefaults.standard.set(blockAds, forKey: "blockAds") }
    }
    // Periodic reconnect timer toggle: normal unexpected drops always trigger
    // bounded auto-reconnect (up to 5 tries). When this toggle is ON, a
    // periodic timer (every 60s) also checks if the connection is still down
    // after reconnect failures and retries automatically until the user
    // manually disconnects.
    @Published var autoReconnect = UserDefaults.standard.bool(forKey: "autoReconnect") {
        didSet {
            UserDefaults.standard.set(autoReconnect, forKey: "autoReconnect")
            if autoReconnect {
                startPeriodicReconnectTimer()
            } else {
                stopPeriodicReconnectTimer()
            }
        }
    }
    // Gemini reachability of the live session, from `orbit check-ai`. The
    // dashboard shows it as a badge the moment a session comes up; tapping it
    // re-runs the probe. nil = not probed yet.
    @Published var aiCheck: AICheckReport?
    @Published var aiChecking = false
    @Published var switchingNode = ""
    private var aiCheckTask: Task<Void, Never>?
    private var aiCheckGeneration = 0
    private var switchNodeTask: Task<Void, Never>?
    private var switchNodeGeneration = 0
    // Bounded automatic reconnect: unless the user explicitly disconnected or
    // cancelled, retry up to `autoReconnectMax` times with stepped backoff,
    // rotating nodes / rescanning on subsequent attempts.
    private static let autoReconnectMax = 5
    private static let autoReconnectBackoffs: [UInt64] = [3, 6, 10, 15, 20]
    private var userDisconnected = true
    private var autoReconnectCount = 0
    private var autoReconnectTask: Task<Void, Never>?
    private var autoReconnectGeneration = 0
    private var periodicReconnectTimer: Timer?
    private var forceRescanNextConnect = false
    // Blacklist mode adds these domains to its built-in proxy list; unmatched
    // traffic falls back to DIRECT.
    @Published var proxiedDomains = UserDefaults.standard.string(forKey: "proxiedDomains") ?? "" {
        didSet { UserDefaults.standard.set(proxiedDomains, forKey: "proxiedDomains") }
    }
    @Published var directDomains = UserDefaults.standard.string(forKey: "directDomains") ?? "" {
        didSet { UserDefaults.standard.set(directDomains, forKey: "directDomains") }
    }
    // Ordered rule list, the same shape v2rayN's routing page edits: protected
    // guards stay first, these user entries precede the preset rules, and the
    // first match wins. Global mode also accepts explicit user exceptions.
    @Published var routingRules: [RoutingRule] = RoutingRule.loadAll() {
        didSet { RoutingRule.saveAll(routingRules) }
    }
    // "auto" keeps the preset's own catch-all; the other three override where
    // unmatched traffic goes.
    @Published var finalOutbound = UserDefaults.standard.string(forKey: "finalOutbound") ?? "auto" {
        didSet { UserDefaults.standard.set(finalOutbound, forKey: "finalOutbound") }
    }
    @Published var allowLan = UserDefaults.standard.bool(forKey: "allowLan") {
        didSet { UserDefaults.standard.set(allowLan, forKey: "allowLan") }
    }
    @Published var useIPv6 = UserDefaults.standard.bool(forKey: "useIPv6") {
        didSet { UserDefaults.standard.set(useIPv6, forKey: "useIPv6") }
    }
    @Published var dnsOverride = UserDefaults.standard.string(forKey: "dnsOverride") ?? "" {
        didSet { UserDefaults.standard.set(dnsOverride, forKey: "dnsOverride") }
    }
    @Published var subscriptionURL = UserDefaults.standard.string(forKey: "subscriptionURL") ?? "" {
        didSet {
            UserDefaults.standard.set(subscriptionURL, forKey: "subscriptionURL")
            syncActiveSubscriptionURL()
        }
    }
    // exitChannel is what the session leaves through: the WARP base ("warp") or
    // one imported subscription node ("subscription"). It is a separate choice
    // on purpose — before it existed, a saved subscription URL silently forced
    // every connect into subscription mode, so WARP could not be used at all.
    @Published var exitChannel = UserDefaults.standard.string(forKey: "exitChannel") ?? "warp" {
        didSet { UserDefaults.standard.set(exitChannel, forKey: "exitChannel") }
    }
    // The node picked inside the subscription. Empty lets the engine decide
    // (fastest measured node, else the first one). Persisted because the choice
    // is about where the user wants to appear on the internet, not about one
    // session.
    @Published var selectedNode = UserDefaults.standard.string(forKey: "selectedNodeName") ?? "" {
        didSet { UserDefaults.standard.set(selectedNode, forKey: "selectedNodeName") }
    }
    @Published var psiphonExit = UserDefaults.standard.bool(forKey: "psiphonExit") {
        didSet {
            UserDefaults.standard.set(psiphonExit, forKey: "psiphonExit")
            guard !syncingExitMode else { return }
            syncingExitMode = true
            defer { syncingExitMode = false }
            if psiphonExit {
                if useVPNGate { useVPNGate = false }
                if builtinRegionVia != "psiphon" { builtinRegionVia = "psiphon" }
            } else if builtinRegionVia == "psiphon" {
                builtinRegionVia = "edge"
            }
        }
    }
    @Published var nodeFilter = UserDefaults.standard.string(forKey: "nodeFilter") ?? "" {
        didSet { UserDefaults.standard.set(nodeFilter, forKey: "nodeFilter") }
    }
    @Published var pinnedEndpoint = UserDefaults.standard.string(forKey: "pinnedEndpoint") ?? "" {
        didSet { UserDefaults.standard.set(pinnedEndpoint, forKey: "pinnedEndpoint") }
    }
    @Published var scanNow = UserDefaults.standard.bool(forKey: "scanNow") {
        didSet { UserDefaults.standard.set(scanNow, forKey: "scanNow") }
    }
    @Published var freshAccount = UserDefaults.standard.bool(forKey: "freshAccount") {
        didSet { UserDefaults.standard.set(freshAccount, forKey: "freshAccount") }
    }
    @Published var endpointOptions: [String] = []
    // TUN hands routing to the core: routes, DNS and the utun interface are
    // rewritten by root, so the system proxy is not used at all in this mode.
    @Published var tunMode = UserDefaults.standard.bool(forKey: "tunMode") {
        didSet { UserDefaults.standard.set(tunMode, forKey: "tunMode") }
    }
    @Published var subscriptionNodes: [SubNodeRow] = SubscriptionNodeCache.load() {
        didSet {
            SubscriptionNodeCache.save(subscriptionNodes)
            recomputeVisibleNodes()
        }
    }
    @Published private(set) var cachedVisibleNodes: [SubNodeRow] = []
    // Table controls: the node list is the main surface now, so its order and
    // its filter are first-class state and survive relaunch.
    @Published var nodeSort = UserDefaults.standard.string(forKey: "nodeSort") ?? "delay" {
        didSet {
            UserDefaults.standard.set(nodeSort, forKey: "nodeSort")
            recomputeVisibleNodes()
        }
    }
    @Published var overseasOnly = UserDefaults.standard.bool(forKey: "nodeOverseasOnly") {
        didSet {
            UserDefaults.standard.set(overseasOnly, forKey: "nodeOverseasOnly")
            recomputeVisibleNodes()
        }
    }
    @Published var nodesLoading = false
    @Published var nodesNote = ""
    // tunnelDNS points the host resolvers at the core's listener. Over the system
    // proxy it is the difference between "the tunnel is up but blocked names
    // resolve to poisoned addresses" and a session that actually works.
    @Published var tunnelDNS = UserDefaults.standard.object(forKey: "tunnelDNS") == nil
        ? true : UserDefaults.standard.bool(forKey: "tunnelDNS") {
        didSet { UserDefaults.standard.set(tunnelDNS, forKey: "tunnelDNS") }
    }
    @Published var dnsManaged = false
    // The root relay that owns port 53 for this session, kept only so it can be
    // stopped again; the core itself stays unprivileged.
    var dnsRelay: Process?
    @Published var manageSystemProxy = UserDefaults.standard.object(forKey: "manageSystemProxy") == nil
        ? true : UserDefaults.standard.bool(forKey: "manageSystemProxy") {
        didSet { UserDefaults.standard.set(manageSystemProxy, forKey: "manageSystemProxy") }
    }
    @Published var proxyManaged = false
    @Published var tunSession = false
    @Published var localNetworkNote = "Not checked yet."
    @Published var localNetworkProbeRunning = false
    @Published var sudoSheetVisible = false
    @Published var sudoPassword = ""
    @Published var sudoSheetError: String?
    @Published var sudoSheetReason = ""
    @Published var administratorPasswordStored = false
    private var sudoContinuation: CheckedContinuation<Bool, Never>?
    @Published var logs: [String] = []
    // Website-routing view of the current session: one row per connection the
    // core matched, parsed from core.log (direct / proxy / reject + rule).
    @Published var connectionLogs: [ConnLogEntry] = []
    @Published var showAbout = false
    @Published var dataDirectory = ""

    // MARK: app updates
    @Published var autoCheckUpdates: Bool = UserDefaults.standard.object(forKey: "autoCheckUpdates") == nil
        ? true : UserDefaults.standard.bool(forKey: "autoCheckUpdates") {
        didSet {
            UserDefaults.standard.set(autoCheckUpdates, forKey: "autoCheckUpdates")
            if hasStarted {
                configureAutoUpdateCheck()
            }
        }
    }
    @Published var autoInstallUpdates: Bool = UserDefaults.standard.bool(forKey: "autoInstallUpdates") {
        didSet {
            UserDefaults.standard.set(autoInstallUpdates, forKey: "autoInstallUpdates")
            if !autoCheckUpdates && autoInstallUpdates {
                autoCheckUpdates = true
            }
        }
    }
    private var autoUpdateTimer: Timer?
    @Published var updateChecking = false
    @Published var updateInstalling = false
    @Published var updateProgress: Double = 0
    @Published var updateStatus = ""
    @Published var updateError: String?
    @Published var availableRelease: GitHubRelease?
    @Published var availableMacAsset: ReleaseAsset?
    @Published var updateCheckedOnce = false

    var currentAppVersion: String { AppUpdater.currentVersion }
    var updateBusy: Bool { updateChecking || updateInstalling }

    // MARK: subscriptions, traffic, self-check

    // v2rayN keeps a list of subscriptions rather than one remembered URL, so
    // several providers can coexist and every node says where it came from.
    @Published var subscriptions: [SubscriptionProfile] = SubscriptionProfile.loadAll() {
        didSet { SubscriptionProfile.saveAll(subscriptions) }
    }
    // Match the subscription refresh cadence expected from a desktop proxy
    // manager without surprising people with background requests by default.
    // Zero means manual refresh only; enabled intervals are persisted locally.
    @Published var subscriptionAutoUpdateHours = UserDefaults.standard.object(forKey: "subscriptionAutoUpdateHours") == nil
        ? 0 : UserDefaults.standard.integer(forKey: "subscriptionAutoUpdateHours") {
        didSet {
            UserDefaults.standard.set(subscriptionAutoUpdateHours, forKey: "subscriptionAutoUpdateHours")
            configureSubscriptionRefresh()
        }
    }
    @Published var lastSubscriptionRefreshAt = UserDefaults.standard.object(forKey: "lastSubscriptionRefreshAt") as? Date
    @Published var activeSubID: String = UserDefaults.standard.string(forKey: "activeSubID") ?? "" {
        didSet {
            guard oldValue != activeSubID else { return }
            UserDefaults.standard.set(activeSubID, forKey: "activeSubID")
            guard !syncingSubscriptionURL, let sub = activeSubscription else { return }
            setSubscriptionURL(sub.url)
        }
    }
    @Published var nodeSubFilter: String = UserDefaults.standard.string(forKey: "nodeSubFilter") ?? "all" {
        didSet {
            UserDefaults.standard.set(nodeSubFilter, forKey: "nodeSubFilter")
            recomputeVisibleNodes()
        }
    }
    @Published var hiddenNodeKeys: Set<String> = Set(UserDefaults.standard.stringArray(forKey: "hiddenNodeKeys") ?? []) {
        didSet {
            UserDefaults.standard.set(Array(hiddenNodeKeys), forKey: "hiddenNodeKeys")
            recomputeVisibleNodes()
        }
    }
    @Published var testingNode = ""
    @Published var upRate = 0.0
    @Published var downRate = 0.0
    @Published var upTotal = 0
    @Published var downTotal = 0
    @Published var apiPort = 0
    @Published var showDoctor = false
    @Published var doctorRunning = false
    @Published var doctorChecks: [DoctorCheck] = []
    private var sudoValidating = false
    // sudoGeneration identifies the currently presented password sheet. A
    // validation that finishes after the sheet was cancelled (and maybe a new
    // one opened) must not resume the new continuation or clear its state.
    private var sudoGeneration = 0
    private let logWriteQueue = DispatchQueue(label: "com.xehn.logwriter")
    private var connectionLogTimer: Timer?
    private var connectionLogTracked = false
    private var connectionLogOffset: UInt64 = 0
    // Raw bytes of an incomplete final line. Kept as bytes (not a String) so
    // a read boundary in the middle of a UTF-8 character cannot corrupt the
    // Chinese outbound/rule text on that line.
    private var connectionLogBuffer: [UInt8] = []
    private static let connectionLogLimit = 2000
    private static let logTimeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateStyle = .none
        f.timeStyle = .medium
        return f
    }()
    private var lastUpTotal = 0.0
    private var lastDownTotal = 0.0
    private var lastTrafficAt: Date?
    private var syncingSubscriptionURL = false

    var activeSubscription: SubscriptionProfile? {
        subscriptions.first { $0.id == activeSubID }
    }

    // Legacy installs only had one URL in defaults; adopt it as the first entry
    // so nothing has to be re-pasted after the upgrade.
    func migrateLegacySubscription() {
        guard subscriptions.isEmpty else {
            if activeSubscription == nil {
                syncingSubscriptionURL = true
                activeSubID = subscriptions.first?.id ?? ""
                syncingSubscriptionURL = false
                setSubscriptionURL(subscriptions.first?.url ?? "")
            } else if subscriptionURL.trimmingCharacters(in: .whitespaces).isEmpty,
                      let activeURL = activeSubscription?.url, !activeURL.isEmpty {
                setSubscriptionURL(activeURL)
            }
            return
        }
        let legacy = subscriptionURL.trimmingCharacters(in: .whitespaces)
        guard !legacy.isEmpty else { return }
        let profile = SubscriptionProfile(
            id: UUID().uuidString,
            name: SubscriptionProfile.suggestName(url: legacy),
            url: legacy,
            nodeCount: 0,
            updatedAt: nil
        )
        subscriptions = [profile]
        syncingSubscriptionURL = true
        activeSubID = profile.id
        syncingSubscriptionURL = false
    }

    private func setSubscriptionURL(_ url: String) {
        syncingSubscriptionURL = true
        subscriptionURL = url
        syncingSubscriptionURL = false
    }

    // Editing the URL field edits whichever subscription is selected; with none
    // saved it creates one, which keeps the old single-URL flow working.
    private func syncActiveSubscriptionURL() {
        guard !syncingSubscriptionURL else { return }
        let url = subscriptionURL.trimmingCharacters(in: .whitespaces)
        if subscriptions.isEmpty {
            guard !url.isEmpty else { return }
            let profile = SubscriptionProfile(
                id: UUID().uuidString,
                name: SubscriptionProfile.suggestName(url: url),
                url: url,
                nodeCount: 0,
                updatedAt: nil
            )
            subscriptions = [profile]
            syncingSubscriptionURL = true
            activeSubID = profile.id
            syncingSubscriptionURL = false
            return
        }
        guard let idx = subscriptions.firstIndex(where: { $0.id == activeSubID }) else { return }
        guard subscriptions[idx].url != url else { return }
        subscriptions[idx].url = url
    }

    func selectSubscription(_ id: String) {
        guard let sub = subscriptions.first(where: { $0.id == id }) else { return }
        activeSubID = id
        setSubscriptionURL(sub.url)
        exitChannel = "subscription"
        nodeSubFilter = id
        nodesNote = nodesCacheNote()
    }

    // One line describing what the table is showing, so an empty table is never
    // mistaken for a failed refresh.
    private func nodesCacheNote() -> String {
        guard let sub = activeSubscription else { return "" }
        let cached = subscriptionNodes.filter { $0.subID == sub.id }
        guard !cached.isEmpty else {
            return "No cached nodes for \(sub.name). Press Load to fetch this subscription."
        }
        let when = sub.updatedAt.map { AppModel.nodeStamp.string(from: $0) } ?? "an earlier run"
        return "Showing \(cached.count) cached nodes from \(when). Press Load to fetch the latest."
    }

    private static let nodeStamp: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "MMM d HH:mm"
        return f
    }()

    // normalizedSubscriptionURL accepts the link shapes providers actually hand
    // out. A `sub://<base64 of the https URL>` share link used to be stored
    // verbatim and then failed inside the engine with a transport-level message
    // ("only http/https allowed, got \"sub\""), and the sheet closed as if the
    // subscription had been added. Normalising here means the stored URL, the
    // name derived from its host, and the engine call all agree.
    static func normalizedSubscriptionURL(_ raw: String) -> String? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        let lower = trimmed.lowercased()
        if lower.hasPrefix("http://") || lower.hasPrefix("https://") {
            guard URL(string: trimmed)?.host != nil else { return nil }
            return trimmed
        }
        if lower.hasPrefix("sub://") {
            var payload = String(trimmed.dropFirst("sub://".count)).trimmingCharacters(in: .whitespaces)
            payload = payload.removingPercentEncoding ?? payload
            payload = payload.trimmingCharacters(in: CharacterSet(charactersIn: "/ "))
            let payloadLower = payload.lowercased()
            if payloadLower.hasPrefix("http://") || payloadLower.hasPrefix("https://") {
                return URL(string: payload)?.host != nil ? payload : nil
            }
            var base64 = payload
                .replacingOccurrences(of: "-", with: "+")
                .replacingOccurrences(of: "_", with: "/")
            while base64.count % 4 != 0 { base64 += "=" }
            if let data = Data(base64Encoded: base64),
               let text = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines),
               text.lowercased().hasPrefix("http"),
               URL(string: text)?.host != nil {
                return text
            }
            return nil
        }
        if lower.hasPrefix("clash://") {
            if let components = URLComponents(string: trimmed),
               let target = components.queryItems?.first(where: { $0.name == "url" })?.value,
               target.lowercased().hasPrefix("http"),
               URL(string: target)?.host != nil {
                return target
            }
            return nil
        }
        return nil
    }

    @discardableResult
    func addSubscription(name: String, url: String) -> Bool {
        guard let trimmed = AppModel.normalizedSubscriptionURL(url) else { return false }
        let label = name.trimmingCharacters(in: .whitespaces)
        let profile = SubscriptionProfile(
            id: UUID().uuidString,
            name: label.isEmpty ? SubscriptionProfile.suggestName(url: trimmed) : label,
            url: trimmed,
            nodeCount: 0,
            updatedAt: nil
        )
        subscriptions.append(profile)
        selectSubscription(profile.id)
        return true
    }

    func removeSubscription(_ id: String) {
        guard let gone = subscriptions.first(where: { $0.id == id }) else { return }
        subscriptions.removeAll { $0.id == id }
        subscriptionNodes.removeAll { $0.subID == id }
        hiddenNodeKeys = hiddenNodeKeys.filter { !$0.hasPrefix(id + "\u{1}") }
        appendLog("Removed subscription \(gone.name)")
        if nodeSubFilter == id { nodeSubFilter = "all" }
        if activeSubID == id {
            let next = subscriptions.first
            syncingSubscriptionURL = true
            activeSubID = next?.id ?? ""
            subscriptionURL = next?.url ?? ""
            syncingSubscriptionURL = false
        }
    }

    private func stamped(_ rows: [SubNodeRow], _ sub: SubscriptionProfile) -> [SubNodeRow] {
        rows.map { row in
            var copy = row
            copy.subID = sub.id
            copy.source = sub.name
            return copy
        }
    }

    private func noteNodeCount(_ id: String, _ count: Int) {
        guard let idx = subscriptions.firstIndex(where: { $0.id == id }) else { return }
        subscriptions[idx].nodeCount = count
        subscriptions[idx].updatedAt = Date()
    }

    // One engine call, shared by single-subscription load, "update all" and the
    // per-node delay test.
    private func fetchNodes(url: String, measure: Bool, only: String? = nil, cached: Bool = false) async throws -> [SubNodeRow] {
        var arguments = ["nodes", "--sub", url, "--json"]
        if measure { arguments.append("--delay") }
        if let only, !only.isEmpty { arguments += ["--only", only] }
        // A per-node test acts on a row that came from the cached list, so it
        // must not wait for a full subscription fetch first.
        if cached { arguments.append("--cached") }
        let result = try await CommandRunner.run(
            executable: cliURL,
            arguments: arguments,
            environment: clientEnvironment,
            // A subscription that redirects through a CDN can take tens of
            // seconds on a direct connection; anything past this is stuck, not
            // slow, and the cached list must stay on screen.
            // The engine answers in about 20 s on a working link; past a minute
            // it is not slow, it is stuck, and the fetch is abandoned rather
            // than left to hold the table hostage.
            timeout: measure ? 90 : 60,
            // stdout is the node JSON. Progress lines go to stderr and are the
            // only part a reader of the Logs pane wants.
            logStdout: false,
            output: { [weak self] text in self?.receiveOutput(text) }
        )
        if result.timedOut {
            let secs = measure ? 90 : 60
            throw AppError.commandFailed("The subscription did not answer within \(secs) seconds, so the fetch was abandoned. The provider may be slow or blocked; the cached nodes stay in place.")
        }
        guard result.exitCode == 0 else {
            throw AppError.commandFailed(result.failureText)
        }
        let text = result.stdout
        guard let start = text.firstIndex(of: "["), let end = text.lastIndex(of: "]"), start < end else {
            throw AppError.commandFailed("The engine returned no node list.")
        }
        return try JSONDecoder().decode([SubNodeRow].self, from: Data(String(text[start...end]).utf8))
    }

    func loadNodes(in sub: SubscriptionProfile, measure: Bool) {
        guard !nodesLoading, testingNode.isEmpty else { return }
        nodesLoading = true
        let useCachedForMeasure = measure && sub.nodeCount > 0
        nodesNote = measure
            ? "Measuring \(sub.name)… (gives up after 90 s)"
            : "Loading \(sub.name)… (gives up after 60 s)"
        // A click has to leave a trace even when the run is silent for a minute:
        // without this the Logs pane shows nothing until the fetch finishes and
        // a measurement looks like it was never accepted.
        appendLog(nodesNote)
        Task {
            do {
                let rows = try await fetchNodes(url: sub.url, measure: measure, cached: useCachedForMeasure)
                let stampedRows = self.stamped(rows, sub)
                let kept = self.subscriptionNodes.filter { $0.subID != sub.id }
                self.subscriptionNodes = kept + stampedRows
                let measured = stampedRows.filter { $0.delayMS > 0 }.count
                if measure && measured == 0 && !stampedRows.isEmpty {
                    self.nodesNote = "\(sub.name): none of \(stampedRows.count) nodes answered. They may be dead or blocked; cached rows are kept."
                    self.appendLog("\(sub.name): measurement finished, 0/\(stampedRows.count) answered")
                } else {
                    self.nodesNote = "\(sub.name): \(stampedRows.count) nodes\(measure ? ", \(measured) answered" : "")"
                }
                self.noteNodeCount(sub.id, stampedRows.count)
                self.appendLog("Subscription \(sub.name): \(stampedRows.count) nodes loaded")
            } catch {
                let full = error.localizedDescription
                let head = full.split(separator: "\n").first.map(String.init) ?? full
                self.nodesNote = head.count > 180 ? String(head.prefix(180)) + "…" : head
                self.appendLog("Node list failed (\(sub.name)): \(full)")
            }
            self.nodesLoading = false
        }
    }

    // "Update all": refresh every saved subscription so the source column and the
    // delays are never stale from a subscriber that only remembered one URL.
    // A failed provider must not erase its last known-good node list; a timeout
    // or a temporary 5xx is not a request to delete every node from that profile.
    func loadAllSubscriptions() {
        guard !nodesLoading, testingNode.isEmpty, !subscriptions.isEmpty else { return }
        nodesLoading = true
        let list = subscriptions
        var cachedBySubscription: [String: [SubNodeRow]] = [:]
        for node in subscriptionNodes {
            if let id = node.subID { cachedBySubscription[id, default: []].append(node) }
        }
        Task {
            var merged: [SubNodeRow] = []
            var failed = 0
            var skipped = 0
            // One slow provider must not stall the rest of the run: the whole
            // sweep gets a budget, and anything left over keeps its cached rows
            // instead of vanishing from the table.
            let deadline = Date().addingTimeInterval(180)
            for sub in list {
                if Date() >= deadline {
                    skipped += 1
                    merged += cachedBySubscription[sub.id] ?? []
                    self.appendLog("Update budget reached before \(sub.name); kept \(cachedBySubscription[sub.id]?.count ?? 0) cached nodes")
                    continue
                }
                self.nodesNote = "Updating \(sub.name)…"
                do {
                    let rows = try await self.fetchNodes(url: sub.url, measure: false)
                    let stampedRows = self.stamped(rows, sub)
                    merged += stampedRows
                    self.noteNodeCount(sub.id, stampedRows.count)
                } catch {
                    failed += 1
                    // Keep stale rows visible and selectable until this provider
                    // succeeds. Failed refreshes are not authoritative deletions.
                    merged += cachedBySubscription[sub.id] ?? []
                    self.appendLog("Update \(sub.name) failed; kept \(cachedBySubscription[sub.id]?.count ?? 0) cached nodes: \(error.localizedDescription)")
                }
            }
            self.subscriptionNodes = merged
            let ok = list.count - failed - skipped
            var note = "\(ok)/\(list.count) subscriptions updated, \(merged.count) nodes"
            if failed > 0 { note += " · cached nodes kept for \(failed) failure(s)" }
            if skipped > 0 { note += " · \(skipped) skipped after the time budget, cached nodes kept" }
            self.nodesNote = note
            let refreshedAt = Date()
            self.lastSubscriptionRefreshAt = refreshedAt
            UserDefaults.standard.set(refreshedAt, forKey: "lastSubscriptionRefreshAt")
            self.nodesLoading = false
        }
    }

    private func configureSubscriptionRefresh() {
        subscriptionRefreshTimer?.invalidate()
        subscriptionRefreshTimer = nil
        guard hasStarted, subscriptionAutoUpdateHours > 0 else { return }
        subscriptionRefreshTimer = Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refreshSubscriptionsIfDue() }
        }
        refreshSubscriptionsIfDue()
    }

    private func refreshSubscriptionsIfDue() {
        guard hasStarted, subscriptionAutoUpdateHours > 0,
              !subscriptions.isEmpty, !nodesLoading, testingNode.isEmpty else { return }
        let now = Date()
        let last = lastSubscriptionRefreshAt ?? .distantPast
        guard now.timeIntervalSince(last) >= Double(subscriptionAutoUpdateHours) * 3600 else { return }
        appendLog("Automatic subscription refresh started (every \(subscriptionAutoUpdateHours) hours)")
        loadAllSubscriptions()
    }

    func testNode(_ node: SubNodeRow) {
        guard !nodesLoading, testingNode.isEmpty else { return }
        guard let subID = node.subID,
              let sub = subscriptions.first(where: { $0.id == subID }) else {
            nodesNote = "This node has no saved subscription."
            return
        }
        testingNode = node.id
        nodesNote = "Testing \(node.name)…"
        Task {
            do {
                let rows = try await self.fetchNodes(url: sub.url, measure: true, only: node.name, cached: true)
                if let row = rows.first, let idx = self.subscriptionNodes.firstIndex(where: { $0.id == node.id }) {
                    self.subscriptionNodes[idx].delayMS = row.delayMS
                    self.subscriptionNodes[idx].failed = row.failed
                    if let c = row.country, !c.isEmpty { self.subscriptionNodes[idx].country = c }
                    self.nodesNote = "\(node.name): \(row.failed ? "failed" : "\(row.delayMS) ms")"
                } else {
                    self.nodesNote = "\(node.name): no answer"
                }
            } catch {
                self.nodesNote = "\(node.name): \(error.localizedDescription.split(separator: "\n").first ?? "")"
            }
            self.testingNode = ""
        }
    }

    func hideNode(_ node: SubNodeRow) {
        hiddenNodeKeys.insert(node.id)
        if selectedNode == node.name { selectedNode = "" }
    }

    func unhideAllNodes() {
        hiddenNodeKeys.removeAll()
    }

    // ---- live traffic ----

    func sampleTraffic() {
        guard connected, apiPort > 0 else { return }
        guard let url = URL(string: "http://127.0.0.1:\(apiPort)/connections") else { return }
        var request = URLRequest(url: url)
        request.timeoutInterval = 2
        URLSession.shared.dataTask(with: request) { data, _, _ in
            guard let data,
                  let totals = try? JSONDecoder().decode(TrafficTotals.self, from: data) else { return }
            Task { @MainActor in AppModel.active?.applyTraffic(totals) }
        }.resume()
    }

    private func applyTraffic(_ totals: TrafficTotals) {
        let now = Date()
        let up = Double(totals.uploadTotal)
        let down = Double(totals.downloadTotal)
        if let last = lastTrafficAt {
            let dt = max(now.timeIntervalSince(last), 0.2)
            upRate = max(up - lastUpTotal, 0) / dt
            downRate = max(down - lastDownTotal, 0) / dt
        }
        lastUpTotal = up
        lastDownTotal = down
        lastTrafficAt = now
        upTotal = totals.uploadTotal
        downTotal = totals.downloadTotal
    }

    private func resetTraffic() {
        if upRate != 0 { upRate = 0 }
        if downRate != 0 { downRate = 0 }
        if upTotal != 0 { upTotal = 0 }
        if downTotal != 0 { downTotal = 0 }
        lastUpTotal = 0
        lastDownTotal = 0
        lastTrafficAt = nil
    }

    // ---- self-check ----

    func runDoctor() {
        guard !doctorRunning else { return }
        doctorRunning = true
        doctorChecks = []
        showDoctor = true
        let engine = cliURL
        let support = supportURL
        let port = connected ? mixedPort : (mixedPortPreference > 0 ? mixedPortPreference : 7890)
        let connectedNow = connected
        let apiPortNow = apiPort
        let dnsTakeover = tunnelDNS
        let tunNow = connected && tunSession
        let tunWanted = tunMode
        // Read from the value the background keychain load produced: asking the
        // keychain again here would block this check (and the window) behind a
        // system prompt.
        let passwordStored = administratorPasswordStored
        let subCount = subscriptions.count
        Task {
            var checks: [DoctorCheck] = []

            // networksetup takes a second per service; run it off the main thread
            // so the panel opens immediately.
            let services = await Task.detached(priority: .utility) {
                ProxyManager.diagnosticSnapshot()
            }.value

            let engineOK = FileManager.default.isExecutableFile(atPath: engine.path)
            checks.append(DoctorCheck(
                title: "引擎",
                status: engineOK ? .ok : .fail,
                detail: engineOK ? engine.path : "缺少 \(engine.path)，需要重新构建 app"
            ))

            let corePath = support.appendingPathComponent("core/mihomo").path
            let coreOK = FileManager.default.isExecutableFile(atPath: corePath)
            var coreLine = ""
            if coreOK {
                if let v = try? await CommandRunner.run(
                    executable: URL(fileURLWithPath: corePath),
                    arguments: ["-v"],
                    environment: [:],
                    output: { _ in }
                ) {
                    // `mihomo -v` prints the version first and "Use tags: …" after
                    // it; the first non-empty line is the one worth showing.
                    coreLine = v.output
                        .split(whereSeparator: \.isNewline)
                        .map { $0.trimmingCharacters(in: .whitespaces) }
                        .first { !$0.isEmpty } ?? ""
                }
            }
            checks.append(DoctorCheck(
                title: "Clash 核心",
                status: coreOK ? .ok : .warn,
                detail: coreOK ? (coreLine.isEmpty ? corePath : coreLine) : "未下载，首次连接会自动下载；也可以从底栏「核心」按钮重试"
            ))

            for name in ["geosite.dat", "geoip.metadb"] {
                let path = support.appendingPathComponent("core/\(name)").path
                let ok = FileManager.default.fileExists(atPath: path)
                checks.append(DoctorCheck(
                    title: "规则库 \(name)",
                    status: ok ? .ok : .warn,
                    detail: ok ? "已就绪" : "缺失，分流规则会退化为全量代理"
                ))
            }

            let (listening, owner) = await Task.detached(priority: .utility) {
                (Self.portIsInUse(port), Self.portOwner(port) ?? "未知进程")
            }.value
            let portOK = connectedNow ? listening : !listening
            checks.append(DoctorCheck(
                title: "本地端口 \(port)",
                status: portOK ? .ok : (connectedNow ? .fail : .warn),
                detail: listening
                    ? (connectedNow ? "核心正在监听" : "被 \(owner) 占用，连接前必须释放")
                    : (connectedNow ? "没有进程监听，会话已失效" : "空闲，可以连接")
            ))

            if connectedNow, apiPortNow > 0 {
                let alive = await Self.apiIsAlive(port: apiPortNow)
                checks.append(DoctorCheck(
                    title: "控制接口 \(apiPortNow)",
                    status: alive ? .ok : .warn,
                    detail: alive ? "速率与流量统计可用" : "无响应，状态栏速率会显示 0"
                ))
            }

            let proxied = services.filter { $0.enabled && $0.port > 0 }
            let proxyPointed = proxied.contains { $0.server == "127.0.0.1" && $0.port == port }
            if !services.isEmpty {
                let detail = services
                    .map { "\($0.service): \($0.enabled ? "\($0.server):\($0.port)" : "off")" }
                    .joined(separator: " · ")
                checks.append(DoctorCheck(
                    title: "系统代理",
                    status: connectedNow ? (proxyPointed ? .ok : .fail) : (proxied.isEmpty ? .ok : .warn),
                    detail: connectedNow
                        ? (proxyPointed ? detail : "没有指向 127.0.0.1:\(port)，浏览器会直连")
                        : (proxied.isEmpty ? "未启用" : "\(detail)")
                ))
            }

            let dnsServers = services.flatMap { $0.dns }.map { $0.lowercased() }
            let dnsPointed = dnsServers.contains { $0.hasPrefix("127.0.0.1") || $0 == "::1" }
            if dnsTakeover {
                checks.append(DoctorCheck(
                    title: "DNS",
                    status: connectedNow ? (dnsPointed ? .ok : .warn) : .ok,
                    detail: dnsServers.isEmpty
                        ? "跟随 DHCP（连接后会改成本机中继）"
                        : (dnsPointed ? "已指向本机中继" : "仍是 \(dnsServers.joined(separator: ", "))")
                ))
            } else {
                checks.append(DoctorCheck(
                    title: "DNS",
                    status: .ok,
                    detail: "由系统解析（未接管）"
                ))
            }

            if tunWanted {
                checks.append(DoctorCheck(
                    title: "TUN",
                    status: tunNow ? .ok : (connectedNow ? .fail : .warn),
                    detail: tunNow ? "utun 已接管全局流量" : (connectedNow ? "会话不是 TUN 模式" : "已勾选，连接时需要管理员密码")
                ))
            }

            checks.append(DoctorCheck(
                title: "管理员密码",
                status: passwordStored ? .ok : .warn,
                detail: passwordStored ? "已保存在钥匙串，授权不再弹窗" : "未保存，每次改代理/DNS 都会再次询问"
            ))

            checks.append(DoctorCheck(
                title: "订阅",
                status: subCount > 0 ? .ok : .warn,
                detail: subCount > 0
                    ? "\(subCount) 个，当前显示 \(self.subscriptionNodes.count) 个节点"
                    : "只有 WARP 可用；海外 IP 需要订阅节点"
            ))

            // One-line verdict, the same shape the panel shows on top.
            let failures = checks.filter { $0.status == .fail }.count
            let warnings = checks.filter { $0.status == .warn }.count
            if failures == 0 && warnings == 0 {
                checks.insert(DoctorCheck(title: "结论", status: .ok, detail: "配置完整，连接路径可达"), at: 0)
            } else if failures == 0 {
                checks.insert(DoctorCheck(title: "结论", status: .warn, detail: "\(warnings) 项需要注意，但不影响连接"), at: 0)
            } else {
                checks.insert(DoctorCheck(title: "结论", status: .fail, detail: "\(failures) 项会直接导致连不上或显示本地 IP"), at: 0)
            }

            self.doctorChecks = checks
            self.doctorRunning = false
        }
    }

    private static func apiIsAlive(port: Int) async -> Bool {
        guard let url = URL(string: "http://127.0.0.1:\(port)/version") else { return false }
        var request = URLRequest(url: url)
        request.timeoutInterval = 2
        return await withCheckedContinuation { continuation in
            URLSession.shared.dataTask(with: request) { _, response, _ in
                continuation.resume(returning: (response as? HTTPURLResponse)?.statusCode == 200)
            }.resume()
        }
    }

    static func formatRate(_ bytesPerSecond: Double) -> String {
        if bytesPerSecond < 1024 { return String(format: "%.0f B/s", bytesPerSecond) }
        if bytesPerSecond < 1024 * 1024 { return String(format: "%.1f KB/s", bytesPerSecond / 1024) }
        return String(format: "%.2f MB/s", bytesPerSecond / (1024 * 1024))
    }

    static func formatBytes(_ bytes: Int) -> String {
        let value = Double(bytes)
        if value < 1024 { return "\(bytes) B" }
        if value < 1024 * 1024 { return String(format: "%.1f KB", value / 1024) }
        if value < 1024 * 1024 * 1024 { return String(format: "%.1f MB", value / (1024 * 1024)) }
        return String(format: "%.2f GB", value / (1024 * 1024 * 1024))
    }

    static weak var active: AppModel?

    private var hasStarted = false
    private var healthCheckInProgress = false
    private var subscriptionRefreshTimer: Timer?
    private var coreMissingSince: Date?
    private var corePID: Int?
    private var supportURL: URL {
        let dir = FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/Orbit", isDirectory: true)
        Self.migrateLegacySupportIfNeeded(to: dir)
        return dir
    }

    // A rename must not read as a fresh install: the old folder holds the saved
    // session, the proxy/DNS ownership records that make a clean disconnect
    // possible, and the local-network and account files. Copy what matters once,
    // leave the source in place, and never touch the core directory (the app
    // re-provisions it from its own bundle).
    private static func migrateLegacySupportIfNeeded(to dir: URL) {
        let fm = FileManager.default
        if let existing = try? fm.contentsOfDirectory(atPath: dir.path), !existing.isEmpty { return }
        let legacy = fm.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/XEHN", isDirectory: true)
        guard fm.fileExists(atPath: legacy.path) else { return }
        try? fm.createDirectory(at: dir, withIntermediateDirectories: true)
        let carried = [
            "state.json", "dns-owner.json", "macos-system-proxy.json", "health-owner",
            "cache.json", "subscription-nodes.json", "warpscout-account.json",
            "vpngate-nodes-v2.json", "vpngate-speeds.json", "vpngate-underlay.json",
            "vpngate-last.json", "vpngate-failed.json", "signing"
        ]
        for name in carried {
            let from = legacy.appendingPathComponent(name)
            guard fm.fileExists(atPath: from.path) else { continue }
            try? fm.copyItem(at: from, to: dir.appendingPathComponent(name))
        }
    }
    private var stateURL: URL { supportURL.appendingPathComponent("state.json") }
    private var logURL: URL { supportURL.appendingPathComponent("macos-app.log") }
    private var cliURL: URL {
        if let configured = ProcessInfo.processInfo.environment["XEHN_CLI_PATH"] {
            return URL(fileURLWithPath: configured)
        }
        return Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/orbit")
    }

    func start() {
        guard !hasStarted else { return }
        hasStarted = true
        AppModel.active = self
        do {
            try FileManager.default.createDirectory(at: supportURL, withIntermediateDirectories: true)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: supportURL.path)
        } catch {
            errorMessage = "Cannot create Orbit data folder: \(error.localizedDescription)"
        }
        dataDirectory = supportURL.path
        migrateLegacySubscription()
        configureSubscriptionRefresh()
        configureAutoUpdateCheck(checkShortly: true)
        startConnectionLogTail()
        if autoReconnect {
            startPeriodicReconnectTimer()
        }
        // Fetching is manual by design. A launch renders whatever the node cache
        // already holds; the newest list arrives only when Load or Measure is
        // pressed. A provider that is slow, blocked or timing out must neither
        // delay start-up nor cost you a working node list in the meantime.
        nodesNote = nodesCacheNote()
        recomputeVisibleNodes()
        loadRecentLogs()
        refreshState()
        isBusy = true
        busyMessage = "Checking previous session…"
        let recoveryStateURL = stateURL
        let recoverySupportURL = supportURL
        let recoveryCLIURL = cliURL
        Task {
            // Keychain reads can block on a system prompt (a copy of the app at a new
            // path asks once, a locked keychain asks every time). Doing that on the
            // main thread froze the window, and running it before session recovery
            // prevents recovery from falling back to an osascript prompt while the
            // saved password is still loading.
            let stored = await Task.detached(priority: .utility) {
                KeychainPassword.load()
            }.value
            self.administratorPasswordStored = stored != nil
            if let stored { ProxyManager.setPassword(stored) }

            do {
                let staleSession = try await Task.detached(priority: .utility) {
                    try ProxyManager.recoverIfSessionIsGone(
                        stateURL: recoveryStateURL,
                        supportURL: recoverySupportURL,
                        cliURL: recoveryCLIURL
                    )
                }.value
                if staleSession {
                    guard FileManager.default.isExecutableFile(atPath: self.cliURL.path) else {
                        throw AppError.commandFailed("A stale connection was found, but the bundled Orbit engine is missing. Rebuild the app to finish cleanup.")
                    }
                    let result = try await CommandRunner.run(
                        executable: self.cliURL,
                        arguments: ["disconnect"],
                        environment: self.clientEnvironment,
                        output: { [weak self] text in self?.receiveOutput(text) }
                    )
                    if result.exitCode != 0 {
                        throw AppError.commandFailed(result.failureText)
                    }
                    self.appendLog("Cleared a stale session after confirming its local core listener was gone")
                }
            } catch {
                self.appendLog("Session recovery: \(error.localizedDescription)")
                self.errorMessage = error.localizedDescription
            }
            self.refreshState()
            self.busyMessage = ""
            self.isBusy = false
            self.probeLocalNetwork(automatic: true)
        }
    }

    // Called on launch so the first Local Network request happens in a known
    // place, and from the UI so a denied permission can be rechecked after the
    // user flips the switch in System Settings.
    func probeLocalNetwork(automatic: Bool = false) {
        guard !localNetworkProbeRunning else { return }
        localNetworkProbeRunning = true
        localNetworkNote = automatic ? "Asking macOS for local network access…" : "Checking local network access…"
        Task {
            let found = await LocalNetworkProbe.run()
            let gateway = await Task.detached(priority: .utility) {
                LocalNetworkProbe.defaultGateway()
            }.value
            var gatewayAnswered = false
            if let gateway { gatewayAnswered = await LocalNetworkProbe.reachable(gateway) }
            self.localNetworkProbeRunning = false
            if let gateway, gatewayAnswered {
                self.localNetworkNote = "Local network works: gateway \(gateway) answered."
            } else if let gateway {
                self.localNetworkNote = "Blocked: gateway \(gateway) did not answer. Allow Orbit in System Settings → Privacy & Security → Local Network, then check again."
            } else {
                self.localNetworkNote = "No default gateway found. Join Wi-Fi or Ethernet, then check again."
            }
            self.appendLog("Local network probe: gateway=\(gateway ?? "none") reachable=\(gatewayAnswered) bonjour=\(found)")
        }
    }

    func openLocalNetworkSettings() {
        let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_LocalNetwork")
        if let url { NSWorkspace.shared.open(url) }
    }

    // One password entry per machine, not per session: a stored password that
    // sudo still accepts means the sheet never opens again.
    func requireAdministrator(reason: String) async -> Bool {
        enum AuthOutcome {
            case authorized(stored: String?, removedStale: Bool)
            case needsPrompt(removedStale: Bool)
        }
        let outcome = await Task.detached(priority: .userInitiated) { () -> AuthOutcome in
            if ProxyManager.credentialIsValid() {
                // Keep any already-validated password; do not preload an unverified
                // keychain entry while the sudo timestamp is warm (sudo -v skips
                // checking it), and let sudo -n handle privileged commands instead.
                return .authorized(stored: nil, removedStale: false)
            }
            if let stored = KeychainPassword.load() {
                if ProxyManager.validatePassword(stored) {
                    return .authorized(stored: stored, removedStale: false)
                }
                KeychainPassword.delete()
                return .needsPrompt(removedStale: true)
            }
            return .needsPrompt(removedStale: false)
        }.value

        switch outcome {
        case .authorized(let stored, _):
            if let stored {
                ProxyManager.setPassword(stored)
                administratorPasswordStored = true
            }
            return true
        case .needsPrompt(let removedStale):
            if removedStale {
                administratorPasswordStored = false
                appendLog("The saved administrator password no longer works; it was removed from the keychain")
            }
        }
        return await withCheckedContinuation { continuation in
            sudoGeneration += 1
            sudoContinuation = continuation
            sudoPassword = ""
            sudoSheetError = nil
            sudoSheetReason = reason
            sudoSheetVisible = true
        }
    }

    func submitAdministratorPassword() {
        guard !sudoValidating else { return }
        guard !sudoPassword.isEmpty else {
            sudoSheetError = "Enter the password for an administrator account."
            return
        }
        sudoValidating = true
        sudoSheetError = nil
        let candidate = sudoPassword
        let generation = sudoGeneration
        Task {
            let (valid, saved) = await Task.detached(priority: .userInitiated) { () -> (Bool, Bool) in
                guard ProxyManager.validatePassword(candidate) else { return (false, false) }
                let saved = KeychainPassword.save(candidate)
                return (true, saved)
            }.value
            // The sheet was cancelled (and possibly reopened) while this run was
            // in flight: its result belongs to a prompt that no longer exists.
            guard self.sudoGeneration == generation, self.sudoSheetVisible else {
                return
            }
            self.sudoValidating = false
            if valid {
                ProxyManager.setPassword(candidate)
                self.administratorPasswordStored = saved
                self.sudoPassword = ""
                self.sudoSheetVisible = false
                self.sudoSheetError = nil
                self.sudoContinuation?.resume(returning: true)
                self.sudoContinuation = nil
            } else {
                self.sudoSheetError = "That password was not accepted."
            }
        }
    }

    func forgetAdministratorPassword() {
        ProxyManager.setPassword(nil)
        administratorPasswordStored = false
        appendLog("Removed the saved administrator password from the keychain")
        // Enqueued on the keychain queue right now, so a password saved later
        // in the same run is applied after this deletion and survives.
        KeychainPassword.deleteAsync()
    }

    func cancelAdministratorPassword() {
        sudoPassword = ""
        sudoSheetVisible = false
        sudoSheetError = nil
        // Invalidate any validation still in flight for this sheet, so its
        // completion cannot resume a continuation created by a later prompt.
        sudoGeneration += 1
        sudoValidating = false
        sudoContinuation?.resume(returning: false)
        sudoContinuation = nil
    }

    func refreshState() {
        let hasProxyOwner = ProxyManager.hasOwnerFile(supportURL: supportURL)
        guard let data = try? Data(contentsOf: stateURL),
              let state = try? JSONDecoder().decode(SessionState.self, from: data) else {
            if connected { connected = false }
            if !exitIP.isEmpty { exitIP = "" }
            if !country.isEmpty { country = "" }
            if !endpoint.isEmpty { endpoint = "" }
            if !protocolName.isEmpty { protocolName = "" }
            if corePID != nil { corePID = nil }
            if apiPort != 0 { apiPort = 0 }
            if tunSession { tunSession = false }
            if proxyManaged != hasProxyOwner { proxyManaged = hasProxyOwner }
            if statusMessage != "Not connected" { statusMessage = "Not connected" }
            if !isBusy && connectionPhase != .idle { connectionPhase = .idle }
            resetTraffic()
            return
        }
        let nextConnected = state.connected ?? false
        let nextExitIP = state.exitIP ?? ""
        let nextCountry = state.country ?? ""
        let nextEndpoint = state.endpoint ?? ""
        let nextProtocol = state.proto ?? ""
        let nextCorePID = state.corePID
        let nextAPIPort = state.apiPort ?? 0
        let nextMixedPort = state.mixedPort ?? 7890
        let nextTun = state.tun ?? false
        let nextStatus = nextConnected ? "Connected" : "Not connected"

        if connected != nextConnected { connected = nextConnected }
        if exitIP != nextExitIP { exitIP = nextExitIP }
        if country != nextCountry { country = nextCountry }
        if endpoint != nextEndpoint { endpoint = nextEndpoint }
        if protocolName != nextProtocol { protocolName = nextProtocol }
        if corePID != nextCorePID { corePID = nextCorePID }
        if apiPort != nextAPIPort { apiPort = nextAPIPort }
        if mixedPort != nextMixedPort { mixedPort = nextMixedPort }
        if tunSession != nextTun { tunSession = nextTun }
        if proxyManaged != hasProxyOwner { proxyManaged = hasProxyOwner }
        if statusMessage != nextStatus { statusMessage = nextStatus }
        if !isBusy {
            let nextPhase: ConnectionPhase = nextConnected ? .connected : .idle
            if connectionPhase != nextPhase { connectionPhase = nextPhase }
        }
    }

    func pollSession() {
        guard !isBusy else { return }
        let wasConnected = connected
        refreshState()
        sampleTraffic()
        guard connected else {
            recoverProxyAfterExternalDisconnect()
            if wasConnected && !userDisconnected {
                scheduleAutoReconnect(reason: "检测到连接意外断开")
            }
            return
        }
        guard !healthCheckInProgress else { return }
        guard let pid = corePID, pid > 0, (1..<65536).contains(mixedPort) else {
            appendLog("Session state is missing a valid core process or local port; disconnecting stale session")
            disconnect()
            return
        }

        healthCheckInProgress = true
        let checkedPort = mixedPort
        let coreSupportURL = supportURL
        Task {
            defer { healthCheckInProgress = false }
            let listenerIsAlive = await Task.detached(priority: .utility) {
                ProxyManager.coreOwnsListener(pid: pid, port: checkedPort, supportURL: coreSupportURL)
            }.value
            guard !isBusy else { return }
            refreshState()
            guard connected, corePID == pid, mixedPort == checkedPort else { return }
            if listenerIsAlive {
                coreMissingSince = nil
                return
            }
            let missingSince = coreMissingSince ?? Date()
            coreMissingSince = missingSince
            let cliPath = cliURL
            let proxySupportURL = supportURL
            let guardIsRepairing = await Task.detached(priority: .utility) {
                ProxyManager.healthGuardIsAlive(supportURL: proxySupportURL, cliURL: cliPath)
            }.value
            if guardIsRepairing && Date().timeIntervalSince(missingSince) < 120 {
                statusMessage = "Reconnecting…"
                return
            }
            guard !autoDisconnectBlocked else { return }
            statusMessage = "Connection lost"
            appendLog("The Orbit core stopped listening; restoring macOS proxy settings")
            disconnect(coreAlreadyDead: true, triggeredByUser: false)
        }
    }

    // autoDisconnectBlocked stops the poll loop from retrying a cleanup the
    // user cancelled (or that failed for a reason retrying cannot fix).
    private var autoDisconnectBlocked = false

    private func recoverProxyAfterExternalDisconnect() {
        let hasProxy = ProxyManager.hasOwnerFile(supportURL: supportURL)
        let hasDNS = ProxyManager.dnsOwned(supportURL: supportURL)
        let relay = dnsRelay
        let relayPID: Int32? = (relay?.isRunning == true) ? relay?.processIdentifier : nil
        guard !isBusy, !autoDisconnectBlocked, hasProxy || hasDNS || relayPID != nil else { return }
        isBusy = true
        busyMessage = "Restoring network settings…"
        let proxySupportURL = supportURL
        Task {
            do {
                guard await requireAdministrator(reason: "Orbit needs an administrator password to restore the macOS network settings from the previous session.") else {
                    autoDisconnectBlocked = true
                    appendLog("Automatic network restore cancelled; click Disconnect or Connect again when ready.")
                    busyMessage = ""
                    isBusy = false
                    return
                }
                var restoreError: Error?
                do {
                    try await Task.detached(priority: .utility) {
                        try ProxyManager.restoreSessionNetwork(supportURL: proxySupportURL, dnsRelayPID: relayPID)
                    }.value
                } catch {
                    restoreError = error
                }
                if let relay, relay.isRunning, !ProxyManager.dnsOwned(supportURL: proxySupportURL) {
                    await Task.detached(priority: .utility) {
                        ProxyManager.stopDNSRelay(relay)
                    }.value
                }
                if relay?.isRunning != true { dnsRelay = nil }
                proxyManaged = ProxyManager.hasOwnerFile(supportURL: proxySupportURL)
                dnsManaged = ProxyManager.dnsOwned(supportURL: proxySupportURL)
                if let restoreError { throw restoreError }
                statusMessage = "Not connected"
                appendLog("Restored Orbit network settings after an external disconnect")
            } catch {
                autoDisconnectBlocked = true
                errorMessage = error.localizedDescription
                appendLog("Network restore failed after external disconnect: \(error.localizedDescription)")
            }
            busyMessage = ""
            isBusy = false
        }
    }

    // lsof prints the command name of the process listening on the port, which is
    // what turns "port in use" into "v2rayN's xray is on 10808".
    // For UDP, `-iUDP:53` matches BOTH local binds AND outbound client sockets
    // talking to remote port 53 (e.g. a browser querying 192.168.1.1:53), so we
    // inspect `-F cn` and only match entries whose LOCAL endpoint ends in `:port`.
    nonisolated static func portOwner(_ port: Int, udp: Bool = false) -> String? {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/sbin/lsof")
        process.arguments = udp
            ? ["-nP", "-iUDP:\(port)", "-F", "cn"]
            : ["-nP", "-iTCP:\(port)", "-sTCP:LISTEN", "-F", "c"]
        let pipe = Pipe()
        process.standardOutput = pipe
        process.standardError = FileHandle.nullDevice
        guard (try? process.run()) != nil else { return nil }
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        let lines = String(decoding: data, as: UTF8.self).split(whereSeparator: \.isNewline)
        if !udp {
            let first = lines.first(where: { $0.hasPrefix("c") }).map { String($0.dropFirst()) }
            guard let first, !first.isEmpty else { return nil }
            return "held by \(first)"
        }
        let suffix = ":\(port)"
        var currentCommand = ""
        for line in lines {
            if line.hasPrefix("c") {
                currentCommand = String(line.dropFirst())
            } else if line.hasPrefix("n"), !currentCommand.isEmpty {
                let name = String(line.dropFirst())
                let localPart = name.components(separatedBy: "->").first ?? name
                if localPart.hasSuffix(suffix) {
                    return "held by \(currentCommand)"
                }
            }
        }
        return nil
    }

    func addRoutingRule(match: String = "domain-suffix", action: String = "proxy") {
        routingRules.append(RoutingRule(remark: RoutingRule.matchLabel(match), match: match, action: action))
    }

    func removeRoutingRule(_ id: UUID) {
        routingRules.removeAll { $0.id == id }
    }

    func duplicateRoutingRule(_ id: UUID) {
        guard let index = routingRules.firstIndex(where: { $0.id == id }) else { return }
        var copy = routingRules[index]
        copy.id = UUID()
        if !copy.remark.isEmpty { copy.remark += " copy" }
        routingRules.insert(copy, at: index + 1)
    }

    @discardableResult
    func importRoutingRules(from text: String, defaultAction: String = "direct") -> (added: Int, skipped: Int) {
        let result = RoutingRule.parseBatch(text, defaultAction: defaultAction)
        var existing = Set(routingRules.map { "\($0.match)|\($0.value.trimmingCharacters(in: .whitespaces).lowercased())|\($0.action)" })
        var added = 0
        var skipped = result.skipped
        for rule in result.rules {
            let key = "\(rule.match)|\(rule.value.trimmingCharacters(in: .whitespaces).lowercased())|\(rule.action)"
            if existing.contains(key) {
                skipped += 1
                continue
            }
            existing.insert(key)
            routingRules.append(rule)
            added += 1
        }
        return (added, skipped)
    }

    func moveRoutingRule(_ id: UUID, by offset: Int) {
        guard let index = routingRules.firstIndex(where: { $0.id == id }) else { return }
        let target = index + offset
        guard routingRules.indices.contains(target) else { return }
        routingRules.swapAt(index, target)
    }

    // Domains may be typed with spaces, newlines or both separators; the engine
    // takes one comma-separated list.
    static func splitList(_ text: String) -> [String] {
        text.split(whereSeparator: { $0 == "," || $0 == "\n" || $0 == ";" || $0 == " " })
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
    }

    private struct BuiltinAttempt {
        let proto: String
        let relay: String // "edge", "vpngate", "psiphon"
        let label: String
    }

    /// Reads local `cache.json` to find the lowest cached working ping (ms) per
    /// protocol so built-in auto mode always tries the fastest known protocol first.
    private func cachedProtocolLatencies() -> [String: Int] {
        let url = supportURL.appendingPathComponent("cache.json")
        guard let data = try? Data(contentsOf: url),
              let root = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return [:]
        }
        let family = useIPv6 ? "v6" : "v4"
        var best: [String: Int] = [:]
        for proto in ["awg", "wg", "masque", "masque-h2"] {
            let key = "scan-\(proto)-\(family)"
            guard let entry = root[key] as? [String: Any],
                  let payloadB64 = entry["payload"] as? String,
                  let payloadData = Data(base64Encoded: payloadB64),
                  let payload = try? JSONSerialization.jsonObject(with: payloadData) as? [String: Any],
                  let results = payload["results"] as? [[String: Any]] else {
                continue
            }
            var minMS = Int.max
            for row in results {
                let working = row["working"] as? Bool ?? false
                let ping = (row["endpoint_ping_ms"] as? NSNumber)?.intValue ?? 0
                if working, ping > 0, ping < minMS {
                    minMS = ping
                }
            }
            if minMS < Int.max {
                best[proto] = minMS
            }
        }
        return best
    }

    /// Orders candidate attempts for built-in mode (fastest cached protocol first,
    /// with automatic fallback to alternate protocols / chains on failure).
    private func builtinConnectAttempts() -> [BuiltinAttempt] {
        let defaultOrder = ["awg", "wg", "masque", "masque-h2"]
        let latencies = cachedProtocolLatencies()
        let ranked = defaultOrder.sorted { lhs, rhs in
            let lms = latencies[lhs] ?? Int.max
            let rms = latencies[rhs] ?? Int.max
            if lms != rms { return lms < rms }
            return (defaultOrder.firstIndex(of: lhs) ?? 0) < (defaultOrder.firstIndex(of: rhs) ?? 0)
        }
        if isDoubleHop {
            var attempts: [BuiltinAttempt] = []
            for p in ranked {
                let msHint = latencies[p].map { " (\($0)ms)" } ?? ""
                attempts.append(BuiltinAttempt(proto: p, relay: "vpngate", label: "\(p.uppercased()) + VPN Gate\(msHint)"))
            }
            // Built-in 2-hop Cloudflare chain as final fallback if VPN Gate fails.
            attempts.append(BuiltinAttempt(proto: "wwarp", relay: "edge", label: "WARP-in-WARP"))
            return attempts
        } else {
            return ranked.map { p in
                let msHint = latencies[p].map { " (\($0)ms)" } ?? ""
                return BuiltinAttempt(proto: p, relay: "edge", label: "\(p.uppercased())\(msHint)")
            }
        }
    }

    private func buildConnectArguments(proto: String, relay: String, requestedPort: Int, encodedRules: [String], dnsTakeover: Bool) -> [String] {
        var arguments = ["connect", "--proto", proto, "--no-proxy", "--mixed-port", String(requestedPort)]
        if proto == "wwarp" {
            arguments += ["--inner-proto", innerProtocol, "--outer-proto", outerProtocol]
        }
        if !routeMode.isEmpty {
            arguments += ["--route", routeMode]
        }
        let proxied = Self.splitList(proxiedDomains)
        if !proxied.isEmpty {
            arguments += ["--domain-proxy", proxied.joined(separator: ",")]
        }
        let direct = Self.splitList(directDomains)
        if !direct.isEmpty {
            arguments += ["--domain-direct", direct.joined(separator: ",")]
        }
        for json in encodedRules {
            arguments += ["--rule-json", json]
        }
        if finalOutbound != "auto" {
            arguments += ["--final-outbound", finalOutbound]
        }
        if blockAds { arguments.append("--block-ads") }
        if allowLan { arguments.append("--allow-lan") }
        if useIPv6 { arguments.append("-6") }
        if dnsTakeover {
            arguments += ["--dns-listen", "127.0.0.1:1053"]
        }
        let targetRegion = builtinRegion.trimmingCharacters(in: .whitespaces).uppercased()
        if exitChannel == "subscription" {
            let url = subscriptionURL.trimmingCharacters(in: .whitespaces)
            arguments += ["--sub", url]
            let node = selectedNode.trimmingCharacters(in: .whitespaces)
            if !node.isEmpty { arguments += ["--sub-node", node] }
        } else {
            switch relay {
            case "vpngate":
                arguments.append("--openvpn")
                if !targetRegion.isEmpty {
                    arguments += ["--openvpn-region", targetRegion]
                }
            case "psiphon":
                arguments.append("--psiphon")
                if !targetRegion.isEmpty {
                    arguments += ["--psiphon-region", targetRegion]
                }
            default:
                if !targetRegion.isEmpty,
                   proto != "masque", proto != "masque-h2", proto != "masque-mm" {
                    arguments += ["--country", targetRegion]
                }
            }
        }
        if exitChannel == "warp", !pinnedEndpoint.trimmingCharacters(in: .whitespaces).isEmpty {
            arguments += ["--pick", pinnedEndpoint.trimmingCharacters(in: .whitespaces)]
        }
        if scanNow || forceRescanNextConnect { arguments.append("--scan-now") }
        if tunMode { arguments.append("--tun") }
        return arguments
    }

    func connect(isAutoRetry: Bool = false) {
        guard !isBusy, !connected else { return }
        if !isAutoRetry {
            userDisconnected = false
            autoReconnectCount = 0
            forceRescanNextConnect = false
            cancelAutoReconnect()
        }
        autoDisconnectBlocked = false
        if routeMode != "direct",
           let index = routingRules.firstIndex(where: { $0.enabled && $0.validationMessage != nil }),
           let detail = routingRules[index].validationMessage {
            errorMessage = "Routing rule \(index + 1): \(detail)"
            return
        }
        guard FileManager.default.isExecutableFile(atPath: cliURL.path) else {
            errorMessage = "The Orbit engine is missing. Rebuild the app with build/build-macos-app.sh."
            return
        }
        isBusy = true
        connectionPhase = .connecting
        errorMessage = nil
        busyMessage = "Starting Orbit…"
        statusMessage = "Connecting"
        let requestedPort = (1...65535).contains(mixedPortPreference) ? mixedPortPreference : 7890
        if Self.portIsInUse(requestedPort) {
            isBusy = false
            connectionPhase = .idle
            statusMessage = "Not connected"
            Task {
                let owner = await Task.detached(priority: .userInitiated) {
                    Self.portOwner(requestedPort).map { " (\($0))" } ?? ""
                }.value
                self.errorMessage = "Port \(requestedPort) is already in use\(owner). Another proxy client holding it would receive this session's traffic instead of Orbit, so pick a free port in Settings or quit that program."
            }
            return
        }
        let ruleEncoder = JSONEncoder()
        ruleEncoder.outputFormatting = [.sortedKeys]
        let enabledRules = routingRules.filter { $0.enabled && !$0.value.trimmingCharacters(in: .whitespaces).isEmpty }
        let encodedRules = enabledRules.compactMap { rule -> String? in
            guard let data = try? ruleEncoder.encode(rule) else { return nil }
            return String(data: data, encoding: .utf8)
        }
        guard encodedRules.count == enabledRules.count,
              encodedRules.reduce(0, { $0 + $1.utf8.count }) <= 128 * 1024 else {
            isBusy = false
            connectionPhase = .idle
            errorMessage = "The active routing rules are too large to pass safely to the Orbit engine. Shorten the rule list or split it across fewer entries."
            return
        }
        let dnsTakeover = tunnelDNS && !tunMode && manageSystemProxy
        if exitChannel == "subscription" {
            let url = subscriptionURL.trimmingCharacters(in: .whitespaces)
            guard !url.isEmpty else {
                isBusy = false
                connectionPhase = .idle
                statusMessage = "Not connected"
                errorMessage = "当前为手动模式，但还没有保存订阅链接。请先在「节点与地区」添加订阅，或切换到「内置模式」。"
                return
            }
        }
        let attempts: [BuiltinAttempt]
        if exitChannel == "subscription" {
            let picked = selectedNode.trimmingCharacters(in: .whitespaces)
            let label = picked.isEmpty ? "订阅自动最快节点" : "订阅 \(picked)"
            attempts = [BuiltinAttempt(proto: baseProtocol, relay: "edge", label: label)]
            appendLog("开始连接（手动模式 · \(label) on 127.0.0.1:\(requestedPort)）")
        } else {
            attempts = builtinConnectAttempts()
            let layerText = isDoubleHop ? "内置双层" : "内置单层"
            let regionText = builtinRegion.isEmpty ? "自动最快" : BuiltinRegionOption.label(for: builtinRegion)
            appendLog("开始连接（\(layerText) · \(regionText)，共 \(attempts.count) 种备选方式，按最快优先自动切换）")
        }
        let environment = clientEnvironment
        beginConnectionLogSession()
        connectTask = Task {
            defer {
                self.connectTask = nil
                self.isBusy = false
            }
            do {
                try Task.checkCancellation()
                if dnsTakeover {
                    let enginePath = cliURL
                    let proxySupportURL = supportURL
                    var udpOwner = await Task.detached(priority: .userInitiated) {
                        Self.portOwner(53, udp: true)
                    }.value
                    try Task.checkCancellation()
                    if let owner = udpOwner, owner.lowercased().contains("orbit") {
                        await Task.detached(priority: .userInitiated) {
                            ProxyManager.killStaleDNSRelay(cli: enginePath, supportURL: proxySupportURL)
                        }.value
                        udpOwner = await Task.detached(priority: .userInitiated) {
                            Self.portOwner(53, udp: true)
                        }.value
                    }
                    try Task.checkCancellation()
                    if let udpOwner {
                        statusMessage = "Not connected"
                        throw AppError.proxy("UDP port 53 is already taken by another program (\(udpOwner)), so the resolver cannot be pointed at Orbit. Free the port, or turn off “Resolve DNS through the tunnel”.")
                    }
                }
                if tunMode {
                    guard await requireAdministrator(reason: "TUN mode creates a utun interface and rewrites the routing table, which macOS only allows as root.") else {
                        try Task.checkCancellation()
                        throw AppError.proxy("TUN mode was cancelled: no administrator password, so no route was changed.")
                    }
                } else if dnsTakeover {
                    guard await requireAdministrator(reason: "Orbit needs the administrator password to bind the local resolver on port 53.") else {
                        try Task.checkCancellation()
                        throw AppError.proxy("The connection was cancelled: DNS takeover needs the administrator password.")
                    }
                }
                try Task.checkCancellation()
                var lastFailure = ""
                var connectedAttempt: BuiltinAttempt?
                for (idx, attempt) in attempts.enumerated() {
                    try Task.checkCancellation()
                    let step = "\(idx + 1)/\(attempts.count)"
                    if attempts.count > 1 {
                        busyMessage = "正在尝试 \(step)：\(attempt.label)…"
                        appendLog("尝试方式 \(step)：\(attempt.label)")
                    } else {
                        busyMessage = "正在连接 \(attempt.label)…"
                    }
                    let arguments = buildConnectArguments(
                        proto: attempt.proto,
                        relay: attempt.relay,
                        requestedPort: requestedPort,
                        encodedRules: encodedRules,
                        dnsTakeover: dnsTakeover
                    )
                    let result: ProcessResult
                    if tunMode {
                        result = try await runEngineAsRoot(arguments, timeout: 240)
                    } else {
                        result = try await CommandRunner.run(
                            executable: cliURL,
                            arguments: arguments,
                            environment: environment,
                            timeout: 240,
                            output: { [weak self] text in self?.receiveOutput(text) }
                        )
                    }
                    try Task.checkCancellation()
                    if result.exitCode == 0 {
                        connectedAttempt = attempt
                        break
                    }
                    lastFailure = result.failureText
                    if idx + 1 < attempts.count {
                        appendLog("方式 \(step)（\(attempt.label)）失败，自动切换下一种方式（\(attempts[idx + 1].label)）…")
                    }
                }
                guard let winner = connectedAttempt else {
                    throw AppError.commandFailed(lastFailure.isEmpty ? "所有内置连接方式均失败" : lastFailure)
                }
                if exitChannel == "warp" && baseProtocol != winner.proto {
                    baseProtocol = winner.proto
                }
                refreshState()
                try Task.checkCancellation()
                guard connected else {
                    throw AppError.commandFailed("The engine exited without saving a connected session. Check the Logs tab.")
                }
                if manageSystemProxy && !tunMode {
                    busyMessage = dnsTakeover ? "Applying macOS proxy & DNS settings…" : "Applying macOS proxy settings…"
                    guard await requireAdministrator(reason: "Orbit needs an administrator password to configure the macOS network settings for this connection.") else {
                        try Task.checkCancellation()
                        throw AppError.proxy("System proxy was left unchanged because no password was given. The tunnel is up; point apps at 127.0.0.1:\(mixedPort) or connect again with the proxy option enabled.")
                    }
                    try Task.checkCancellation()
                    let proxyPort = mixedPort
                    let proxySupportURL = supportURL
                    let enginePath = cliURL
                    if dnsTakeover {
                        let relay = try await Task.detached(priority: .userInitiated) {
                            try ProxyManager.startDNSRelay(cli: enginePath, supportURL: proxySupportURL)
                        }.value
                        dnsRelay = relay
                        try Task.checkCancellation()
                    }
                    do {
                        try await Task.detached(priority: .userInitiated) {
                            try ProxyManager.enableSessionNetwork(port: proxyPort, enableDNS: dnsTakeover, supportURL: proxySupportURL)
                        }.value
                    } catch {
                        if let relay = dnsRelay {
                            dnsRelay = nil
                            await Task.detached(priority: .userInitiated) {
                                ProxyManager.stopDNSRelay(relay)
                            }.value
                        }
                        throw error
                    }
                    proxyManaged = true
                    dnsManaged = dnsTakeover
                    try Task.checkCancellation()
                    appendLog(dnsTakeover
                        ? "macOS system proxy and DNS resolver (127.0.0.1:53) enabled"
                        : "macOS system proxy enabled for HTTP, HTTPS and SOCKS")
                } else if tunMode {
                    appendLog("TUN mode: the core owns routing, so no macOS proxy settings were touched")
                } else {
                    appendLog("System proxy was left unchanged. Local proxy: 127.0.0.1:\(mixedPort)")
                }
                statusMessage = "Connected"
                connectionPhase = .connected
                autoDisconnectBlocked = false
                busyMessage = ""
                autoReconnectCount = 0
                forceRescanNextConnect = false
                cancelAutoReconnect()
                // Probe Gemini once the session is fully up (proxy/DNS applied),
                // on a short delay so the badge never races the first real
                // traffic. Tapping the badge re-runs it.
                resetAICheck()
                scheduleAICheck(after: 2)
            } catch is CancellationError {
                // User cancelled mid-connect: stop any partially started core/relay
                // cleanly without popping up an error alert.
                busyMessage = "Cleaning up cancelled attempt…"
                let proxySupportURL = supportURL
                let relay = dnsRelay
                let relayPID: Int32? = (relay?.isRunning == true) ? relay?.processIdentifier : nil
                if ProxyManager.hasOwnerFile(supportURL: proxySupportURL) || ProxyManager.dnsOwned(supportURL: proxySupportURL) || relayPID != nil {
                    _ = try? await Task.detached(priority: .userInitiated) {
                        try ProxyManager.restoreSessionNetwork(supportURL: proxySupportURL, dnsRelayPID: relayPID)
                    }.value
                }
                if let relay, relay.isRunning, !ProxyManager.dnsOwned(supportURL: proxySupportURL) {
                    await Task.detached(priority: .userInitiated) {
                        ProxyManager.stopDNSRelay(relay)
                    }.value
                }
                if relay?.isRunning != true { dnsRelay = nil }
                proxyManaged = ProxyManager.hasOwnerFile(supportURL: proxySupportURL)
                dnsManaged = ProxyManager.dnsOwned(supportURL: proxySupportURL)
                refreshState()
                if connected {
                    let cleanupCLI = cliURL
                    let cleanupEnv = environment
                    if tunMode {
                        let cleanupHome = homePath
                        let cleanupSupport = supportURL
                        let cleanupUID = getuid()
                        let cleanupGID = getgid()
                        await Task.detached(priority: .userInitiated) {
                            guard let password = ProxyManager.currentPassword else { return }
                            let args = ["-S", "-p", "", "/usr/bin/env", "HOME=\(cleanupHome)", cleanupCLI.path, "disconnect"]
                            _ = try? await CommandRunner.run(
                                executable: URL(fileURLWithPath: "/usr/bin/sudo"),
                                arguments: args,
                                environment: cleanupEnv,
                                stdin: password + "\n",
                                timeout: 15,
                                output: { _ in }
                            )
                            _ = try? await CommandRunner.run(
                                executable: URL(fileURLWithPath: "/usr/bin/sudo"),
                                arguments: ["-S", "-p", "", "/usr/bin/chown", "-R", "\(cleanupUID):\(cleanupGID)", cleanupSupport.path],
                                environment: cleanupEnv,
                                stdin: password + "\n",
                                timeout: 10,
                                output: { _ in }
                            )
                        }.value
                    } else {
                        await Task.detached(priority: .userInitiated) {
                            _ = try? await CommandRunner.run(
                                executable: cleanupCLI,
                                arguments: ["disconnect"],
                                environment: cleanupEnv,
                                timeout: 15,
                                output: { _ in }
                            )
                        }.value
                    }
                }
                refreshState()
                statusMessage = "Not connected"
                connectionPhase = .idle
                busyMessage = ""
                appendLog("Connection cancelled")
            } catch {
                errorMessage = error.localizedDescription
                appendLog("Connect failed: \(error.localizedDescription)")
                refreshState()
                let isAuthCancel = error.localizedDescription.lowercased().contains("cancelled")
                    || error.localizedDescription.lowercased().contains("password was not accepted")
                if !userDisconnected && !isAuthCancel {
                    scheduleAutoReconnect(reason: "连接失败")
                }
                // If proxy authorization failed after the tunnel was verified, keep
                // the tunnel available for manual proxy use rather than tearing it down.
                if connected {
                    statusMessage = "Connected · proxy setup needs attention"
                    connectionPhase = .connected
                } else {
                    statusMessage = "Connection failed"
                    connectionPhase = .idle
                }
                busyMessage = ""
            }
        }
    }

    func cancelConnect() {
        guard connectionPhase == .connecting else { return }
        userDisconnected = true
        autoReconnectCount = 0
        forceRescanNextConnect = false
        cancelAutoReconnect()
        connectionPhase = .cancelling
        busyMessage = "Cancelling connection…"
        statusMessage = "Cancelling"
        appendLog("Cancelling in-flight connection…")
        connectTask?.cancel()
        if sudoSheetVisible {
            cancelAdministratorPassword()
        }
    }

    private var homePath: String {
        FileManager.default.homeDirectoryForCurrentUser.path
    }

    // TUN mode means the engine itself runs as root: mihomo creates the utun
    // device and rewrites the route table. HOME is forced back to the user's so
    // the account, cache and state files stay in the same place; the ownership
    // fix-up afterwards is what lets this user read state.json again.
    private func runEngineAsRoot(_ arguments: [String], timeout: TimeInterval = 120) async throws -> ProcessResult {
        let warmTimestamp = await Task.detached(priority: .userInitiated) {
            ProxyManager.credentialIsValid()
        }.value
        let password = ProxyManager.currentPassword
        guard warmTimestamp || password != nil else {
            throw AppError.proxy("TUN mode needs the administrator password. Connect again and enter it when asked.")
        }
        let sudoPrefix = warmTimestamp ? ["-n"] : ["-S", "-p", ""]
        let stdinPayload: String? = warmTimestamp ? nil : password.map { $0 + "\n" }
        var ping = sudoPrefix + ["/usr/bin/env", "HOME=\(homePath)", cliURL.path]
        ping += arguments
        let env = clientEnvironment
        let supportPath = supportURL.path
        let uid = getuid()
        let gid = getgid()
        let fixOwnership: () async -> Void = {
            await Task.detached(priority: .userInitiated) {
                let chownPrefix = ProxyManager.credentialIsValid() ? ["-n"] : ["-S", "-p", ""]
                let chownStdin: String? = (chownPrefix == ["-n"]) ? nil : password.map { $0 + "\n" }
                guard chownPrefix == ["-n"] || chownStdin != nil else { return }
                _ = try? await CommandRunner.run(
                    executable: URL(fileURLWithPath: "/usr/bin/sudo"),
                    arguments: chownPrefix + ["/usr/bin/chown", "-R", "\(uid):\(gid)", supportPath],
                    environment: env,
                    stdin: chownStdin,
                    timeout: 15,
                    output: { _ in }
                )
            }.value
        }
        do {
            let result = try await CommandRunner.run(
                executable: URL(fileURLWithPath: "/usr/bin/sudo"),
                arguments: ping,
                environment: env,
                stdin: stdinPayload,
                timeout: timeout,
                output: { [weak self] text in self?.receiveOutput(text) }
            )
            await fixOwnership()
            return result
        } catch {
            await fixOwnership()
            throw error
        }
    }

    // The -node/-country/-dns filters and -fresh belong to scan/register, while
    // a TUN session can only be stopped by the root that started it.
    var needsShutdownCleanup: Bool {
        connected
            || connectTask != nil
            || connectionPhase == .connecting
            || connectionPhase == .cancelling
            || ProxyManager.hasOwnerFile(supportURL: supportURL)
            || ProxyManager.dnsOwned(supportURL: supportURL)
            || (dnsRelay?.isRunning == true)
    }

    // The core binds the mixed port on 127.0.0.1; connecting into a busy port
    // fails deep inside the engine with a message that names mihomo, not the
    // port, so the check happens here first.
    nonisolated private static func portIsInUse(_ port: Int) -> Bool {
        guard (1...65535).contains(port) else { return false }
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { return false }
        defer { close(fd) }
        var address = sockaddr_in()
        address.sin_family = sa_family_t(AF_INET)
        address.sin_port = in_port_t(UInt16(port).bigEndian)
        address.sin_addr.s_addr = inet_addr("127.0.0.1")
        // Without SO_REUSEADDR a port still in TIME_WAIT reads as busy for a
        // minute after the tunnel it belonged to has gone.
        var reuse: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &reuse, socklen_t(MemoryLayout<Int32>.size))
        let bound = withUnsafePointer(to: &address) { pointer in
            pointer.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        return bound != 0 && errno == EADDRINUSE
    }

    // Quit-time cleanup. The proxy is restored first because the core can only be
    // stopped safely once nothing points at it: if the user cancels the
    // administrator prompt the owner record survives, and in that case the tunnel
    // is deliberately left running rather than leaving the Mac pointing at a dead
    // localhost port with no way back except reopening the app.
    func shutdownForTermination(completion: @escaping () -> Void) {
        let proxySupportURL = supportURL
        let executable = cliURL
        let environment = clientEnvironment
        let inFlightConnect = connectTask
        if inFlightConnect != nil {
            cancelConnect()
        }
        Task {
            if let inFlightConnect {
                await inFlightConnect.value
            }
            let wasConnected = connected
            let relay = dnsRelay
            let relayPID: Int32? = (relay?.isRunning == true) ? relay?.processIdentifier : nil
            if ProxyManager.hasOwnerFile(supportURL: proxySupportURL) || ProxyManager.dnsOwned(supportURL: proxySupportURL) || relayPID != nil {
                do {
                    try await Task.detached(priority: .userInitiated) {
                        try ProxyManager.restoreSessionNetwork(supportURL: proxySupportURL, dnsRelayPID: relayPID, cliURL: executable)
                    }.value
                    appendLog("Restored macOS network settings on quit")
                } catch {
                    appendLog("Network restore on quit failed: \(error.localizedDescription)")
                }
                if let relay, relay.isRunning, !ProxyManager.dnsOwned(supportURL: proxySupportURL) {
                    await Task.detached(priority: .userInitiated) {
                        ProxyManager.stopDNSRelay(relay)
                    }.value
                }
                if relay?.isRunning != true { dnsRelay = nil }
            }
            let proxyStillOwned = ProxyManager.hasOwnerFile(supportURL: proxySupportURL)
            if wasConnected && !proxyStillOwned {
                if tunSession {
                    _ = try? await runEngineAsRoot(["disconnect"])
                } else {
                    _ = try? await CommandRunner.run(
                        executable: executable,
                        arguments: ["disconnect"],
                        environment: environment,
                        output: { _ in }
                    )
                }
                appendLog("Stopped the tunnel on quit")
            } else if wasConnected {
                appendLog("Tunnel left running because the macOS proxy could not be restored")
            }
            completion()
        }
    }

    // coreAlreadyDead is set by the poll loop when the core stopped listening:
    // the session is over whether or not anyone clicked Disconnect, so the
    // engine's own cleanup runs first. That clears state.json without a password
    // and, crucially, stops the 5 s poll from re-entering this function while the
    // administrator sheet is still up — the loop that produced twelve
    // "Disconnect failed" lines in a row in this app's own log.
    func disconnect(coreAlreadyDead: Bool = false, triggeredByUser: Bool = true) {
        guard !isBusy else { return }
        if triggeredByUser {
            userDisconnected = true
            autoReconnectCount = 0
            forceRescanNextConnect = false
            cancelAutoReconnect()
        }
        switchNodeGeneration += 1
        switchNodeTask?.cancel()
        switchNodeTask = nil
        switchingNode = ""
        resetAICheck()
        isBusy = true
        connectionPhase = .disconnecting
        errorMessage = nil
        busyMessage = "Restoring network settings…"
        let proxySupportURL = supportURL
        Task {
            var restoredRecordedSession = false
            do {
                if coreAlreadyDead {
                    busyMessage = "Clearing the stopped session…"
                    let result = try await CommandRunner.run(
                        executable: cliURL,
                        arguments: ["disconnect"],
                        environment: clientEnvironment,
                        timeout: 25,
                        output: { [weak self] text in self?.receiveOutput(text) }
                    )
                    if result.exitCode != 0 {
                        appendLog("Clearing the stopped session reported: \(result.failureText)")
                    }
                    restoredRecordedSession = true
                    refreshState()
                }
                // Restore owned proxy, DNS, and root DNS relay in one atomic sudo
                // transaction so disconnect never prompts or invokes sudo multiple times.
                let needsProxyRestore = ProxyManager.hasOwnerFile(supportURL: proxySupportURL)
                let needsDNSRestore = ProxyManager.dnsOwned(supportURL: proxySupportURL)
                let relay = dnsRelay
                let relayPID: Int32? = (relay?.isRunning == true) ? relay?.processIdentifier : nil
                let needsRootCleanup = needsProxyRestore || needsDNSRestore || relayPID != nil || (!restoredRecordedSession && tunSession)

                if needsRootCleanup {
                    let reason = tunSession
                        ? "This connection runs in TUN mode, so stopping it needs the administrator password."
                        : "Orbit needs an administrator password to restore the macOS network settings."
                    guard await requireAdministrator(reason: reason) else {
                        throw AppError.proxy("Disconnect cancelled: network settings were not restored, so the tunnel was left running.")
                    }
                }

                if needsProxyRestore || needsDNSRestore || relayPID != nil {
                    let disconnectCLI = cliURL
                    var restoreError: Error?
                    do {
                        try await Task.detached(priority: .userInitiated) {
                            try ProxyManager.restoreSessionNetwork(supportURL: proxySupportURL, dnsRelayPID: relayPID, cliURL: disconnectCLI)
                        }.value
                    } catch {
                        restoreError = error
                    }
                    // Always attempt to stop the relay as an independent fallback so a
                    // partial networksetup failure never strands a root dnsfwd on port 53;
                    // only clear dnsRelay once the process has actually exited.
                    if let relay, relay.isRunning, !ProxyManager.dnsOwned(supportURL: proxySupportURL) {
                        await Task.detached(priority: .userInitiated) {
                            ProxyManager.stopDNSRelay(relay)
                        }.value
                    }
                    if relay?.isRunning != true { dnsRelay = nil }
                    proxyManaged = ProxyManager.hasOwnerFile(supportURL: proxySupportURL)
                    dnsManaged = ProxyManager.dnsOwned(supportURL: proxySupportURL)
                    if let restoreError { throw restoreError }
                }

                busyMessage = "Stopping the tunnel…"
                if !restoredRecordedSession {
                    if tunSession {
                        let result = try await runEngineAsRoot(["disconnect"])
                        guard result.exitCode == 0 else {
                            throw AppError.commandFailed(result.failureText)
                        }
                    } else {
                        let result = try await CommandRunner.run(
                            executable: cliURL,
                            arguments: ["disconnect"],
                            environment: clientEnvironment,
                            timeout: 25,
                            output: { [weak self] text in self?.receiveOutput(text) }
                        )
                        guard result.exitCode == 0 else {
                            throw AppError.commandFailed(result.failureText)
                        }
                    }
                }
                refreshState()
                statusMessage = "Disconnected"
                autoDisconnectBlocked = false
                appendLog("Disconnected")
            } catch {
                errorMessage = error.localizedDescription
                appendLog("Disconnect failed: \(error.localizedDescription)")
                if coreAlreadyDead {
                    // Do not let the poll loop retry this every five seconds: a
                    // cancelled password prompt is a decision, not a transient
                    // failure, and repeating it produced a wall of identical
                    // log lines instead of one actionable message.
                    autoDisconnectBlocked = true
                    appendLog("Automatic cleanup stopped. Click Disconnect when you are ready: the system proxy may still point at Orbit until it succeeds.")
                }
                refreshState()
            }
            busyMessage = ""
            isBusy = false
            connectionPhase = connected ? .connected : .idle
            if !connected && !triggeredByUser && !userDisconnected && !autoDisconnectBlocked {
                scheduleAutoReconnect(reason: "核心进程异常退出")
            }
        }
    }

    private func startPeriodicReconnectTimer() {
        periodicReconnectTimer?.invalidate()
        periodicReconnectTimer = Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in
            Task { @MainActor in
                self?.checkPeriodicReconnect()
            }
        }
    }

    private func stopPeriodicReconnectTimer() {
        periodicReconnectTimer?.invalidate()
        periodicReconnectTimer = nil
    }

    private func checkPeriodicReconnect() {
        guard autoReconnect, !userDisconnected, !connected, !isBusy, autoReconnectTask == nil else { return }
        autoReconnectCount = 0
        rotateNodeForRetry()
        appendLog("定时巡检：检测到连接仍处于断开/失败状态，自动尝试重新连接…")
        connect(isAutoRetry: true)
        // connect() has early returns (a routing rule with a validation error,
        // a missing engine, a port already held) that never start a task and
        // never report failure. Without this the guard above would see
        // autoReconnectTask == nil and isBusy == false on the very next tick and
        // log the same line every 60 seconds for as long as the toggle is on.
        // Park the timer until the user acts instead. A real failure goes
        // through scheduleAutoReconnect, which schedules a retry of its own and
        // so is never parked here.
        if !isBusy && !connected && autoReconnectTask == nil {
            appendLog("定时重连未能启动（请检查规则、引擎或端口占用），已暂停自动重试")
            periodicReconnectTimer?.invalidate()
            periodicReconnectTimer = nil
        }
    }

    private func cancelAutoReconnect() {
        autoReconnectGeneration += 1
        autoReconnectTask?.cancel()
        autoReconnectTask = nil
    }

    private func rotateNodeForRetry() {
        if exitChannel == "subscription" {
            let candidates = cachedVisibleNodes.filter { $0.name != selectedNode && !$0.failed }
            if let next = candidates.first {
                appendLog("自动重连切换至备用节点：\(next.name)")
                if let subID = next.subID, !subID.isEmpty, activeSubID != subID,
                   subscriptions.contains(where: { $0.id == subID }) {
                    activeSubID = subID
                }
                selectedNode = next.name
            } else if !selectedNode.isEmpty {
                appendLog("当前订阅节点可能已失效，自动切回“自动最快节点”重试")
                selectedNode = ""
            }
        } else {
            forceRescanNextConnect = true
        }
    }

    private func scheduleAutoReconnect(reason: String) {
        guard !userDisconnected else { return }
        if autoReconnectCount >= Self.autoReconnectMax {
            if autoReconnect {
                appendLog("本轮自动重连已达上限（\(Self.autoReconnectMax) 次），已开启定时重连，将在 60 秒后再次检查并重试")
            } else {
                appendLog("已达到自动重连上限（\(Self.autoReconnectMax) 次），停止自动重试；请手动重新连接")
            }
            statusMessage = "Not connected"
            return
        }
        autoReconnectCount += 1
        let attempt = autoReconnectCount
        let delay = Self.autoReconnectBackoffs[min(attempt - 1, Self.autoReconnectBackoffs.count - 1)]
        if attempt >= 2 {
            rotateNodeForRetry()
        }
        cancelAutoReconnect()
        let generation = autoReconnectGeneration
        statusMessage = "将在 \(delay) 秒后自动重连（\(attempt)/\(Self.autoReconnectMax)）…"
        appendLog("\(reason)，\(delay) 秒后自动重连（第 \(attempt)/\(Self.autoReconnectMax) 次）…")
        autoReconnectTask = Task { [weak self] in
            do {
                try await Task.sleep(nanoseconds: delay * 1_000_000_000)
            } catch {
                return
            }
            guard let self, self.autoReconnectGeneration == generation, !self.userDisconnected else { return }
            self.autoReconnectTask = nil
            if self.connected || self.isBusy { return }
            self.connect(isAutoRetry: true)
        }
    }

    // -node, -country and -dns belong to `scan`, not to `connect`: the cache the
    // connect step reads is what these filters shape, so they are applied here,
    // once, instead of being pushed onto the connect line.
    func scanEndpoints() {
        guard !isBusy else { return }
        isBusy = true
        busyMessage = "Scanning endpoints…"
        errorMessage = nil
        var arguments = ["scan", "-p", baseProtocol]
        if !nodeFilter.trimmingCharacters(in: .whitespaces).isEmpty {
            arguments += ["--node", nodeFilter.trimmingCharacters(in: .whitespaces).uppercased()]
        }
        if !dnsOverride.trimmingCharacters(in: .whitespaces).isEmpty {
            arguments += ["--dns", dnsOverride.trimmingCharacters(in: .whitespaces)]
        }
        let executable = cliURL
        let environment = clientEnvironment
        Task {
            do {
                let result = try await CommandRunner.run(
                    executable: executable,
                    arguments: arguments,
                    environment: environment,
                    output: { [weak self] text in self?.receiveOutput(text) }
                )
                guard result.exitCode == 0 else {
                    throw AppError.commandFailed(result.failureText)
                }
                appendLog("Scan finished for \(baseProtocol)")
                refreshEndpoints()
            } catch {
                errorMessage = error.localizedDescription
                appendLog("Scan failed: \(error.localizedDescription)")
            }
            busyMessage = ""
            isBusy = false
        }
    }

    func registerFreshAccount() {
        guard !isBusy else { return }
        isBusy = true
        busyMessage = "Registering a new WARP account…"
        errorMessage = nil
        let executable = cliURL
        let environment = clientEnvironment
        Task {
            do {
                let result = try await CommandRunner.run(
                    executable: executable,
                    arguments: ["register", "--fresh"],
                    environment: environment,
                    output: { [weak self] text in self?.receiveOutput(text) }
                )
                guard result.exitCode == 0 else {
                    throw AppError.commandFailed(result.failureText)
                }
                appendLog("Registered a fresh WARP account")
            } catch {
                errorMessage = error.localizedDescription
                appendLog("Register failed: \(error.localizedDescription)")
            }
            busyMessage = ""
            isBusy = false
        }
    }

    func refreshEndpoints() {
        let executable = cliURL
        let environment = clientEnvironment
        let proto = baseProtocol
        Task {
            let result = try? await CommandRunner.run(
                executable: executable,
                arguments: ["list", "-p", proto],
                environment: environment,
                output: { _ in }
            )
            let lines = (result?.stdout ?? "").split(whereSeparator: \.isNewline).map(String.init)
            var found: [String] = []
            for line in lines {
                guard let first = line.split(separator: " ").first.map(String.init) else { continue }
                // The table's first column is the endpoint; headers and the
                // "no cached scan" line are the only rows without a host:port.
                guard first.contains(":"), !first.lowercased().contains("endpoint") else { continue }
                if !found.contains(first) { found.append(first) }
            }
            endpointOptions = found
            appendLog(found.isEmpty ? "No cached endpoints for \(proto); connect once to scan" : "Loaded \(found.count) cached endpoints for \(proto)")
        }
    }

    private func recomputeVisibleNodes() {
        var rows = subscriptionNodes
        if nodeSubFilter != "all" {
            rows = rows.filter { $0.subID == nodeSubFilter }
        }
        if !hiddenNodeKeys.isEmpty {
            rows = rows.filter { !hiddenNodeKeys.contains($0.id) }
        }
        if overseasOnly {
            rows = rows.filter { ($0.country ?? "").uppercased() != "CN" }
        }
        if nodeSort == "name" {
            rows.sort { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
        } else {
            rows.sort { lhs, rhs in
                if lhs.failed != rhs.failed { return !lhs.failed }
                let ld = lhs.delayMS <= 0 ? Int.max : lhs.delayMS
                let rd = rhs.delayMS <= 0 ? Int.max : rhs.delayMS
                return ld < rd
            }
        }
        cachedVisibleNodes = rows
    }

    // selectNode picks a subscription node. When already connected and clicking
    // a different node, it switches seamlessly right away (in-place hot-switch
    // via mihomo's controller API, falling back to automatic reconnect only
    // when crossing subscriptions/channels or chaining a second hop).
    func selectNode(_ node: SubNodeRow) {
        let crossSub = node.subID.map { !$0.isEmpty && $0 != activeSubID } ?? false
        let sameNode = selectedNode == node.name
            && exitChannel == "subscription"
            && (node.subID == nil || node.subID == activeSubID)
        if let subID = node.subID, !subID.isEmpty, activeSubID != subID,
           subscriptions.contains(where: { $0.id == subID }) {
            // Switch the owning subscription (its didSet syncs subscriptionURL)
            // without touching nodeSubFilter, so single-clicking a node in the
            // "all subscriptions" view does not collapse the list.
            activeSubID = subID
        }
        selectedNode = node.name
        exitChannel = "subscription"
        if connected && !sameNode {
            switchToNode(node, allowHotSwitch: !crossSub)
        }
    }

    // activateNode handles double-click / context-menu activation: connects if
    // idle, or switches seamlessly if already connected.
    func activateNode(_ node: SubNodeRow) {
        let wasConnected = connected
        let sameNode = selectedNode == node.name
            && exitChannel == "subscription"
            && (node.subID == nil || node.subID == activeSubID)
        selectNode(node)
        if !wasConnected {
            connect()
        } else if sameNode {
            switchToNode(node)
        }
    }

    // switchToNode tries zero-disconnect in-place switching via `orbit switch-node`
    // (~5ms, no proxy/DNS teardown). If the live core cannot hot-switch (e.g.
    // currently on WARP, VPN Gate/Psiphon chained, or a different subscription),
    // it automatically disconnects and reconnects on the chosen node.
    func switchToNode(_ node: SubNodeRow, allowHotSwitch: Bool = true) {
        guard connected, !isBusy else { return }
        switchNodeTask?.cancel()
        switchNodeGeneration += 1
        let generation = switchNodeGeneration
        switchingNode = node.name
        let cli = cliURL
        let env = clientEnvironment
        let targetName = node.name
        switchNodeTask = Task { [weak self] in
            defer {
                Task { @MainActor in
                    guard let self, self.switchNodeGeneration == generation else { return }
                    self.switchingNode = ""
                    self.switchNodeTask = nil
                }
            }
            if allowHotSwitch {
                let result = try? await CommandRunner.run(
                    executable: cli,
                    arguments: ["switch-node", "--node", targetName],
                    environment: env,
                    timeout: 10,
                    logStdout: false,
                    output: { _ in }
                )
                if Task.isCancelled { return }
                if let result, result.exitCode == 0 {
                    await MainActor.run {
                        guard let self, self.switchNodeGeneration == generation, self.connected else { return }
                        self.endpoint = targetName
                        self.externalIP = ""
                        self.externalCountry = ""
                        self.exitCheckNote = ""
                        self.appendLog("已无感切换至节点：\(targetName)")
                        self.refreshState()
                        self.checkExitIP()
                        self.resetAICheck()
                        self.scheduleAICheck(after: 1)
                    }
                    return
                }
            }
            await MainActor.run {
                guard let self else { return }
                guard self.switchNodeGeneration == generation, self.connected, !self.isBusy else { return }
                self.appendLog("跨通道/跨订阅切换至 \(targetName)，正在自动重连…")
                self.disconnect()
                self.reconnectWhenIdle(attemptsLeft: 60)
            }
        }
    }

    private func reconnectWhenIdle(attemptsLeft: Int) {
        guard attemptsLeft > 0 else {
            appendLog("Reconnect after switching node timed out")
            return
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in
            guard let self else { return }
            if self.isBusy || self.connected {
                self.reconnectWhenIdle(attemptsLeft: attemptsLeft - 1)
            } else {
                self.connect()
            }
        }
    }

    // checkExitIP asks an overseas echo through this Mac's proxy port. Deliberate:
    // a domestic checker (ipip.net, 4.ipw.cn) is matched by GEOSITE,cn and sent
    // direct by the bypass preset, which is why it always reported the local
    // address even with a working tunnel. ipinfo answers with both the address
    // and its country, and unlike the Cloudflare trace it survives a node that
    // only proxies selectively.
    func checkExitIP() {
        guard connected, !exitCheckRunning else { return }
        exitCheckRunning = true
        externalIP = ""
        externalCountry = ""
        exitCheckNote = ""
        let port = mixedPort
        let executable = URL(fileURLWithPath: "/usr/bin/curl")
        let environment = clientEnvironment
        Task {
            do {
                let result = try await CommandRunner.run(
                    executable: executable,
                    arguments: ["-s", "-m", "12", "-x", "http://127.0.0.1:\(port)", "https://ipinfo.io/json"],
                    environment: environment,
                    output: { _ in }
                )
                guard let data = result.stdout.data(using: .utf8),
                      let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
                      let ip = object["ip"] as? String, !ip.isEmpty else {
                    throw AppError.commandFailed(result.stdout.isEmpty ? "No answer through the tunnel." : result.failureText)
                }
                externalIP = ip
                externalCountry = (object["country"] as? String) ?? ""
                if let city = object["city"] as? String, !city.isEmpty {
                    externalCountry = externalCountry.isEmpty ? city : "\(externalCountry) · \(city)"
                }
            } catch {
                exitCheckNote = error.localizedDescription
            }
            exitCheckRunning = false
        }
    }

    func openDataFolder() {
        NSWorkspace.shared.open(supportURL)
    }

    func exportConfiguration() {
        guard !isBusy else { return }
        let panel = NSSavePanel()
        panel.allowedContentTypes = [.json]
        panel.nameFieldStringValue = "Orbit-configuration.json"
        panel.canCreateDirectories = true
        panel.message = "The backup contains preferences and subscription URLs, which may include provider access tokens. It excludes your WARP account, administrator password, logs, and active session."
        guard panel.runModal() == .OK, let url = panel.url else { return }
        do {
            let encoder = JSONEncoder()
            encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
            encoder.dateEncodingStrategy = .iso8601
            let backup = OrbitConfigurationBackup(model: self)
            try backup.validate()
            let data = try encoder.encode(backup)
            try data.write(to: url, options: .atomic)
            nodesNote = "Configuration exported. Keep the file private if a subscription URL contains an access token."
            appendLog("Exported preferences and routing configuration")
        } catch {
            errorMessage = "Could not export Orbit configuration: \(error.localizedDescription)"
        }
    }

    func importConfiguration() {
        guard !connected, !isBusy, !nodesLoading, testingNode.isEmpty else {
            errorMessage = "Disconnect and wait for subscription tests or updates to finish before importing a configuration backup."
            return
        }
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.json]
        panel.allowsMultipleSelection = false
        panel.canChooseDirectories = false
        panel.message = "Import replaces Orbit preferences and subscription profiles. It never imports WARP credentials or the administrator password."
        guard panel.runModal() == .OK, let url = panel.url else { return }

        let confirmation = NSAlert()
        confirmation.messageText = "Replace Orbit configuration?"
        confirmation.informativeText = "This replaces saved subscriptions, routing rules, and connection preferences. Subscription URLs can contain access tokens. WARP account data and administrator credentials are not changed."
        confirmation.alertStyle = .warning
        confirmation.addButton(withTitle: "Replace Configuration")
        confirmation.addButton(withTitle: "Cancel")
        guard confirmation.runModal() == .alertFirstButtonReturn else { return }

        do {
            let fileSize = try url.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0
            guard fileSize > 0, fileSize <= 2 * 1024 * 1024 else {
                throw AppError.commandFailed("The configuration file is empty or larger than 2 MB.")
            }
            let data = try Data(contentsOf: url)
            let decoder = JSONDecoder()
            decoder.dateDecodingStrategy = .iso8601
            let backup = try decoder.decode(OrbitConfigurationBackup.self, from: data)
            try backup.validate()
            applyConfiguration(backup)
            errorMessage = nil
            appendLog("Imported preferences and routing configuration; WARP account and administrator credentials were not changed")
            nodesNote = nodesCacheNote()
        } catch {
            errorMessage = "Could not import Orbit configuration: \(error.localizedDescription)"
        }
    }

    private func applyConfiguration(_ backup: OrbitConfigurationBackup) {
        // Pause scheduling while replacing the profile set so no refresh can
        // start against the old URLs halfway through an import.
        subscriptionAutoUpdateHours = 0
        subscriptions = backup.subscriptions
        syncingSubscriptionURL = true
        activeSubID = backup.activeSubscriptionID
        subscriptionURL = activeSubscription?.url ?? ""
        syncingSubscriptionURL = false
        subscriptionNodes = []
        lastSubscriptionRefreshAt = nil
        UserDefaults.standard.removeObject(forKey: "lastSubscriptionRefreshAt")

        mixedPortPreference = backup.mixedPort
        baseProtocol = backup.baseProtocol
        innerProtocol = backup.innerProtocol
        outerProtocol = backup.outerProtocol
        exitChannel = backup.exitChannel
        selectedNode = backup.selectedNode
        routeMode = backup.routeMode
        proxiedDomains = backup.proxiedDomains
        directDomains = backup.directDomains
        routingRules = backup.routingRules
        finalOutbound = backup.finalOutbound
        tunnelDNS = backup.tunnelDNS
        dnsOverride = backup.dnsOverride
        allowLan = backup.allowLAN
        useIPv6 = backup.useIPv6
        manageSystemProxy = backup.manageSystemProxy
        tunMode = backup.tunMode
        useVPNGate = backup.useVPNGate
        vpnGateRegion = backup.vpnGateRegion
        if let region = backup.builtinRegion { builtinRegion = region }
        if let via = backup.builtinRegionVia { builtinRegionVia = via }
        if let psiphon = backup.psiphonExit { psiphonExit = psiphon }
        if let ads = backup.blockAds { blockAds = ads }
        if let auto = backup.autoReconnect { autoReconnect = auto }
        if let subFilter = backup.nodeSubFilter { nodeSubFilter = subFilter }
        pinnedEndpoint = backup.pinnedEndpoint
        scanNow = backup.scanNow
        nodeFilter = backup.nodeFilter
        nodeSort = backup.nodeSort
        overseasOnly = backup.overseasOnly
        subscriptionAutoUpdateHours = backup.autoUpdateHours
    }

    func clearLogs() {
        logs.removeAll()
        let targetFile = logURL
        // Go through the same serial queue as appendLogs: a queued append that
        // ran after a direct write here would bring old lines back into the
        // file that the UI has already cleared.
        logWriteQueue.async {
            try? Data().write(to: targetFile, options: .atomic)
        }
    }

    func clearConnectionLogs() {
        connectionLogs.removeAll()
    }

    // The CLI connect leaves the core running and exits, so its log keeps
    // growing in <support>/core/core.log. The app tails the new bytes on a
    // short timer, parses only client connections, and keeps the current
    // session's rows in memory (bounded, newest kept).
    private var coreLogURL: URL {
        supportURL.appendingPathComponent("core").appendingPathComponent("core.log")
    }

    private func startConnectionLogTail() {
        connectionLogTimer?.invalidate()
        connectionLogTimer = Timer.scheduledTimer(withTimeInterval: 0.5, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.drainConnectionLog() }
        }
    }

    // Called when the app itself starts a connection: clear the previous
    // session's rows and begin reading after whatever core.log already holds so
    // old connections are not replayed. A session started outside the app
    // (command line) is adopted by drainConnectionLog at its current size.
    private func beginConnectionLogSession() {
        connectionLogs.removeAll()
        connectionLogBuffer.removeAll(keepingCapacity: true)
        connectionLogOffset = Self.fileSize(coreLogURL)
        connectionLogTracked = true
    }

    private static func fileSize(_ url: URL) -> UInt64 {
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: url.path),
              let size = attrs[.size] as? NSNumber else { return 0 }
        return size.uint64Value
    }

    private func drainConnectionLog() {
        if !connectionLogTracked {
            guard connected else { return }
            // A session started outside the app (command line) or adopted
            // after a restart: start at its current end and drop rows left
            // over from the previous session, as an app-started connect does.
            connectionLogs.removeAll()
            connectionLogBuffer.removeAll(keepingCapacity: true)
            connectionLogOffset = Self.fileSize(coreLogURL)
            connectionLogTracked = true
            return
        }
        // Keep the finished session's rows visible after disconnect; resume on
        // the next connect (which calls beginConnectionLogSession).
        guard connected || isBusy else {
            connectionLogTracked = false
            connectionLogBuffer.removeAll(keepingCapacity: true)
            return
        }
        let path = coreLogURL
        guard let handle = try? FileHandle(forReadingFrom: path) else { return }
        defer { try? handle.close() }
        let size = Self.fileSize(path)
        if size < connectionLogOffset {
            // The log was replaced or truncated; read it from the start.
            connectionLogOffset = 0
            connectionLogBuffer.removeAll(keepingCapacity: true)
        }
        guard size > connectionLogOffset else { return }
        do {
            try handle.seek(toOffset: connectionLogOffset)
        } catch {
            return
        }
        // Read a bounded chunk per tick: after App Nap or a stalled UI a busy
        // session may have grown core.log by tens of MB, and draining all of
        // it synchronously on the main actor would freeze the window.
        guard let data = try? handle.read(upToCount: 1 << 20), !data.isEmpty else { return }
        connectionLogOffset += UInt64(data.count)
        connectionLogBuffer.append(contentsOf: data)
        var newEntries: [ConnLogEntry] = []
        var lineStart = 0
        // Split on newline bytes before decoding, so only complete lines are
        // decoded and a UTF-8 sequence split across reads stays intact.
        for i in 0..<connectionLogBuffer.count where connectionLogBuffer[i] == 0x0A {
            let line = String(decoding: connectionLogBuffer[lineStart..<i], as: UTF8.self)
            lineStart = i + 1
            if let entry = ConnectionLogParser.parse(line) {
                newEntries.append(entry)
            }
        }
        if lineStart > 0 {
            connectionLogBuffer.removeFirst(lineStart)
        }
        // A malformed/oversized line must not pin the tail buffer forever.
        if connectionLogBuffer.count > 1_000_000 {
            connectionLogBuffer.removeAll(keepingCapacity: true)
        }
        guard !newEntries.isEmpty else { return }
        // One @Published assignment per poll: appending row by row would fire
        // objectWillChange for every line in a burst.
        var updated = connectionLogs
        updated.append(contentsOf: newEntries)
        if updated.count > Self.connectionLogLimit {
            updated.removeFirst(updated.count - Self.connectionLogLimit)
        }
        connectionLogs = updated
    }

    private var clientEnvironment: [String: String] {
        var environment = ProcessInfo.processInfo.environment
        environment["WARP_CLIENT_HOME"] = supportURL.path
        environment["PATH"] = "/usr/bin:/bin:/usr/sbin:/sbin"
        return environment
    }

    // Gemini reachability: one `orbit check-ai` run against the live session.
    // The engine asks Cloudflare for the exit's region and Gemini itself for an
    // answer, and names the fix in the detail (region-unsupported exit vs an
    // IP Google rejected vs a blacklisted route that never left the machine).
    func resetAICheck() {
        aiCheckGeneration += 1
        aiCheckTask?.cancel()
        aiCheckTask = nil
        aiChecking = false
        aiCheck = nil
    }

    func scheduleAICheck(after seconds: Int) {
        aiCheckTask?.cancel()
        let generation = aiCheckGeneration
        aiCheckTask = Task { [weak self] in
            do {
                try await Task.sleep(nanoseconds: UInt64(seconds) * 1_000_000_000)
            } catch {
                return
            }
            guard let self, self.aiCheckGeneration == generation, self.connected else { return }
            self.runAICheck()
        }
    }

    func runAICheck() {
        guard connected, !aiChecking else { return }
        aiCheckTask?.cancel()
        aiCheckGeneration += 1
        let generation = aiCheckGeneration
        aiChecking = true
        let cli = cliURL
        let env = clientEnvironment
        aiCheckTask = Task { [weak self] in
            defer {
                Task { @MainActor in
                    guard let self, self.aiCheckGeneration == generation else { return }
                    self.aiChecking = false
                    self.aiCheckTask = nil
                }
            }
            let result = try? await CommandRunner.run(
                executable: cli,
                arguments: ["check-ai", "--json"],
                environment: env,
                timeout: 25,
                logStdout: false,
                output: { _ in }
            )
            if Task.isCancelled { return }
            guard let self else { return }
            guard let result, result.exitCode == 0,
                  let brace = result.stdout.firstIndex(of: "{"),
                  let data = result.stdout[brace...].data(using: .utf8),
                  let report = try? JSONDecoder().decode(AICheckReport.self, from: data) else {
                let reason = result?.failureText.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                let detail = reason.isEmpty ? "AI 检测未能完成（引擎无响应或超时）" : "AI 检测未能完成：\(reason)"
                await MainActor.run {
                    guard self.aiCheckGeneration == generation, self.connected else { return }
                    self.aiCheck = AICheckReport(ok: false, region: nil, exitIp: nil, apiMessage: nil, web: nil, detail: detail)
                }
                return
            }
            await MainActor.run {
                guard self.aiCheckGeneration == generation, self.connected else { return }
                self.aiCheck = report
                self.appendLog("AI 检测：\(report.detail)")
            }
        }
    }

    private func receiveOutput(_ text: String) {
        let lines = text.split(whereSeparator: \.isNewline).map(String.init).filter { !$0.isEmpty }
        if !lines.isEmpty { appendLogs(lines) }
        if text.localizedCaseInsensitiveContains("register") { busyMessage = "Preparing account…" }
        else if text.localizedCaseInsensitiveContains("scan") { busyMessage = "Scanning endpoints…" }
        else if text.localizedCaseInsensitiveContains("VPN Gate") || text.localizedCaseInsensitiveContains("OpenVPN") {
            busyMessage = "Selecting and verifying exit relay…"
        } else if !text.isEmpty && busyMessage.isEmpty { busyMessage = "Verifying tunnel…" }
    }

    private func appendLog(_ line: String) {
        guard !line.isEmpty else { return }
        appendLogs([line])
    }

    private func appendLogs(_ lines: [String]) {
        let timestamp = Self.logTimeFormatter.string(from: Date())
        let entries = lines.compactMap { line -> String? in
            line.isEmpty ? nil : "[\(timestamp)] \(line)"
        }
        guard !entries.isEmpty else { return }
        logs.append(contentsOf: entries)
        if logs.count > 500 { logs.removeFirst(logs.count - 500) }
        let targetDir = supportURL
        let targetFile = logURL
        let payload = entries.joined(separator: "\n") + "\n"
        logWriteQueue.async {
            try? FileManager.default.createDirectory(at: targetDir, withIntermediateDirectories: true)
            // A long-running preview can log for days; keep the file bounded instead
            // of letting it grow without limit.
            if let size = try? FileManager.default.attributesOfItem(atPath: targetFile.path)[.size] as? Int,
               size > 5_000_000 {
                let rotated = targetFile.appendingPathExtension("1")
                try? FileManager.default.removeItem(at: rotated)
                try? FileManager.default.moveItem(at: targetFile, to: rotated)
            }
            if let data = payload.data(using: .utf8) {
                if FileManager.default.fileExists(atPath: targetFile.path),
                   let handle = try? FileHandle(forWritingTo: targetFile) {
                    defer { try? handle.close() }
                    _ = try? handle.seekToEnd()
                    try? handle.write(contentsOf: data)
                } else {
                    try? data.write(to: targetFile, options: .atomic)
                }
            }
        }
    }

    private func loadRecentLogs() {
        guard let text = try? String(contentsOf: logURL, encoding: .utf8) else { return }
        logs = Array(text.split(whereSeparator: \.isNewline).suffix(500).map(String.init))
    }

    // MARK: self-update (GitHub Releases)

    private func configureAutoUpdateCheck(checkShortly: Bool = false) {
        autoUpdateTimer?.invalidate()
        autoUpdateTimer = nil
        guard autoCheckUpdates else { return }
        autoUpdateTimer = Timer.scheduledTimer(withTimeInterval: 24 * 60 * 60, repeats: true) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.checkForUpdates(silent: true)
            }
        }
        if checkShortly {
            Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: 5_000_000_000)
                guard let self, self.autoCheckUpdates else { return }
                self.checkForUpdates(silent: true)
            }
        }
    }

    func checkForUpdates(silent: Bool = false) {
        guard !updateBusy else { return }
        updateChecking = true
        if !silent {
            updateError = nil
            updateStatus = "Checking GitHub Releases…"
        }
        Task { [weak self] in
            let result = await AppUpdater.checkForUpdates()
            await MainActor.run {
                guard let self else { return }
                self.updateChecking = false
                self.updateCheckedOnce = true
                switch result {
                case .upToDate(let version):
                    self.availableRelease = nil
                    self.availableMacAsset = nil
                    if !silent {
                        self.updateStatus = "Already up to date (v\(version))"
                        self.appendLog("Update check: already up to date (v\(version))")
                    }
                case .noReleases:
                    self.availableRelease = nil
                    self.availableMacAsset = nil
                    if !silent {
                        self.updateStatus = "No releases published yet."
                        self.appendLog("Update check: repository has no published releases yet")
                    }
                case .available(let release, let macAsset):
                    self.availableRelease = release
                    self.availableMacAsset = macAsset
                    self.updateError = nil
                    if macAsset != nil {
                        self.updateStatus = "New version v\(release.version) is available."
                        self.appendLog("Update available: v\(release.version) (\(macAsset?.name ?? ""))")
                        if silent && self.autoInstallUpdates && !self.isBusy {
                            self.appendLog("Auto-update enabled; downloading v\(release.version)…")
                            self.installAvailableUpdate()
                        }
                    } else if !silent {
                        self.updateStatus = "v\(release.version) is available, but no macOS zip asset was found."
                        self.appendLog("Update available: v\(release.version), no macOS zip asset")
                    }
                case .unreachable(let reason):
                    if !silent {
                        self.availableRelease = nil
                        self.availableMacAsset = nil
                        self.updateStatus = "Check failed"
                        self.updateError = "Could not reach GitHub Releases: \(reason)"
                        self.appendLog("Update check failed: \(reason)")
                    }
                }
            }
        }
    }

    func installAvailableUpdate() {
        guard !updateBusy, let release = availableRelease, let asset = availableMacAsset else { return }
        updateError = nil
        switch AppUpdater.checkBundleWritable() {
        case .failure(let err):
            updateError = err.localizedDescription
            updateStatus = "Cannot auto-update from this location"
            appendLog("Update blocked: \(err.localizedDescription)")
            return
        case .success(let targetApp):
            updateInstalling = true
            updateProgress = 0
            updateStatus = "Preparing download…"
            appendLog("Starting update to v\(release.version) from \(asset.name)")
            Task { [weak self] in
                guard let model = self else { return }
                do {
                    let staged = try await AppUpdater.downloadAndStage(
                        release: release,
                        asset: asset,
                        onProgress: { fraction, received, total in
                            Task { @MainActor in
                                model.updateProgress = fraction
                                let rMB = Double(received) / (1024 * 1024)
                                if total > 0 {
                                    let tMB = Double(total) / (1024 * 1024)
                                    model.updateStatus = String(format: "Downloading v%@… %.0f%% (%.1f / %.1f MB)", release.version, fraction * 100, rMB, tMB)
                                } else {
                                    model.updateStatus = String(format: "Downloading v%@… %.1f MB", release.version, rMB)
                                }
                            }
                        },
                        onStatus: { text in
                            Task { @MainActor in
                                model.updateStatus = text
                                model.appendLog(text)
                            }
                        }
                    )
                    await MainActor.run {
                        model.updateStatus = "Installing v\(release.version) and restarting…"
                        model.appendLog("Update staged; shutting down session before installing v\(release.version)…")
                        model.shutdownForTermination {
                            Task { @MainActor in
                                do {
                                    try AppUpdater.installAndRelaunch(
                                        stagedApp: staged.stagedApp,
                                        tempRoot: staged.tempRoot,
                                        targetApp: targetApp
                                    )
                                    // Exit cleanly now that cleanup already ran; avoid
                                    // running applicationShouldTerminate cleanup twice.
                                    exit(0)
                                } catch {
                                    model.updateInstalling = false
                                    model.updateError = error.localizedDescription
                                    model.updateStatus = "Update failed"
                                    model.appendLog("Update install failed: \(error.localizedDescription)")
                                }
                            }
                        }
                    }
                } catch {
                    await MainActor.run {
                        model.updateInstalling = false
                        model.updateError = error.localizedDescription
                        model.updateStatus = "Update failed"
                        model.appendLog("Update failed: \(error.localizedDescription)")
                    }
                }
            }
        }
    }

    func openReleasesPage() {
        let target = availableRelease?.htmlURL ?? AppUpdater.releasesURL
        if let url = URL(string: target) {
            NSWorkspace.shared.open(url)
        }
    }
}

// macOS only grants Local Network access after the process has actually reached
// the LAN, so an app that just waits for traffic never shows a switch in System
// Settings and its LAN requests fail silently once a tunnel is up. One Bonjour
// browse at launch makes that first request happen at a predictable moment: the
// system shows its prompt, Orbit appears under Privacy & Security → Local
// Network, and the answer tells us whether the user already denied it.

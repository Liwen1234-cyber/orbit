import AppKit
import Combine
import Foundation
import Network
import Security
import SwiftUI
import UniformTypeIdentifiers


struct SubNodeRow: Codable, Identifiable {
    var id: String { [subID ?? "", name, type, server ?? "", String(port ?? 0)].joined(separator: "\u{1}") }
    let name: String
    let type: String
    var delayMS: Int
    var failed: Bool
    var country: String?
    var server: String?
    var port: Int?
    // Filled in by the app after decoding: which subscription this row came
    // from. Optional so the engine payload stays decodable as-is.
    var subID: String?
    var source: String?

    enum CodingKeys: String, CodingKey {
        case name, type, failed, country, server, port
        case delayMS = "delay_ms"
        case subID, source
    }
}

enum SubscriptionNodeCache {
    // Reads the same folder the model migrated into; a cache that is missing
    // simply means the node list is fetched again.
    private static var fileURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/Orbit", isDirectory: true)
            .appendingPathComponent("subscription-nodes.json")
    }

    static func load() -> [SubNodeRow] {
        guard let data = try? Data(contentsOf: fileURL),
              data.count <= 8 * 1024 * 1024,
              let rows = try? JSONDecoder().decode([SubNodeRow].self, from: data) else { return [] }
        return rows
    }

    static func save(_ rows: [SubNodeRow]) {
        guard let data = try? JSONEncoder().encode(rows), data.count <= 8 * 1024 * 1024 else { return }
        do {
            try FileManager.default.createDirectory(
                at: fileURL.deletingLastPathComponent(),
                withIntermediateDirectories: true,
                attributes: [.posixPermissions: 0o700]
            )
            try data.write(to: fileURL, options: .atomic)
        } catch {
            // Cache failure is non-fatal: the next launch can fetch the profile
            // again, and sensitive subscription URLs are not part of this file.
        }
    }
}

// One saved subscription. v2rayN keeps a whole list of them and lets you add,
// rename and refresh each; a single remembered URL could not do that.
// One row of the routing page. The shape mirrors v2rayN's RulesItem closely
// enough that a rule copied from its docs reads the same way here.
struct RoutingRule: Codable, Identifiable, Equatable {
    var id = UUID()
    var remark = ""
    var match = "domain-suffix"
    var value = ""
    var action = "proxy"
    var enabled = true
    var network = ""
    var protocols = ""
    var processes = ""

    private enum CodingKeys: String, CodingKey {
        case id, remark, match, value, action, enabled, network
        case protocols = "protocol"
        case processes = "process"
    }

    init(
        id: UUID = UUID(),
        remark: String = "",
        match: String = "domain-suffix",
        value: String = "",
        action: String = "proxy",
        enabled: Bool = true,
        network: String = "",
        protocols: String = "",
        processes: String = ""
    ) {
        self.id = id
        self.remark = remark
        self.match = match
        self.value = value
        self.action = action
        self.enabled = enabled
        self.network = network
        self.protocols = protocols
        self.processes = processes
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        id = try values.decodeIfPresent(UUID.self, forKey: .id) ?? UUID()
        remark = try values.decodeIfPresent(String.self, forKey: .remark) ?? ""
        match = try values.decodeIfPresent(String.self, forKey: .match) ?? "domain-suffix"
        value = try values.decodeIfPresent(String.self, forKey: .value) ?? ""
        action = try values.decodeIfPresent(String.self, forKey: .action) ?? "proxy"
        enabled = try values.decodeIfPresent(Bool.self, forKey: .enabled) ?? true
        network = try values.decodeIfPresent(String.self, forKey: .network) ?? ""
        protocols = try values.decodeIfPresent(String.self, forKey: .protocols) ?? ""
        processes = try values.decodeIfPresent(String.self, forKey: .processes) ?? ""
    }

    func encode(to encoder: Encoder) throws {
        var values = encoder.container(keyedBy: CodingKeys.self)
        try values.encode(id, forKey: .id)
        try values.encode(remark, forKey: .remark)
        try values.encode(match, forKey: .match)
        try values.encode(value, forKey: .value)
        try values.encode(action, forKey: .action)
        try values.encode(enabled, forKey: .enabled)
        try values.encode(network, forKey: .network)
        try values.encode(protocols, forKey: .protocols)
        try values.encode(processes, forKey: .processes)
    }

    static let storeKey = "routingRules"
    static let matches = ["domain-suffix", "domain", "domain-keyword", "domain-regex", "geosite", "geoip", "ip-cidr", "port"]
    static let actions = ["proxy", "direct", "reject"]

    static func matchLabel(_ match: String) -> String {
        switch match {
        case "domain-suffix": return "域名后缀"
        case "domain": return "精确域名"
        case "domain-keyword": return "域名包含"
        case "domain-regex": return "域名正则"
        case "geosite": return "GeoSite 分类"
        case "geoip": return "GeoIP 地区"
        case "ip-cidr": return "IP 网段"
        case "port": return "目标端口"
        default: return match
        }
    }

    static func actionLabel(_ action: String) -> String {
        switch action {
        case "proxy": return "走代理"
        case "direct": return "直连"
        case "reject": return "拦截"
        default: return action
        }
    }

    static func valuePlaceholder(_ match: String) -> String {
        switch match {
        case "domain-suffix": return "如 example.com（逗号分隔多个）"
        case "domain": return "如 www.example.com（逗号分隔）"
        case "domain-keyword": return "关键字（逗号分隔）"
        case "domain-regex": return "正则（不含逗号），如 ^.+\\.example\\.com$"
        case "geosite": return "分类名，如 gfw、cn"
        case "geoip": return "国家码，如 cn、us"
        case "ip-cidr": return "网段，如 10.0.0.0/8"
        case "port": return "端口或范围，如 443 或 8000-8999"
        default: return "匹配值"
        }
    }

    /// Parses pasted v2rayN or Clash rule lines into `RoutingRule` rows.
    /// Comments (`#`, `//`) and blank lines are ignored without counting as skipped.
    static func parseBatch(_ raw: String, defaultAction: String = "direct") -> (rules: [RoutingRule], skipped: Int) {
        let fallbackAction = actions.contains(defaultAction) ? defaultAction : "direct"
        var parsed: [RoutingRule] = []
        var skipped = 0

        func mapClashAction(_ token: String) -> String {
            let up = token.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
            switch up {
            case "DIRECT", "PASS": return "direct"
            case "REJECT", "REJECT-DROP", "BLOCK": return "reject"
            default: return "proxy"
            }
        }

        for rawLine in raw.components(separatedBy: .newlines) {
            var line = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
            if line.isEmpty || line.hasPrefix("#") || line.hasPrefix("//") { continue }
            var remark = ""
            if let hashIdx = line.range(of: " #")?.lowerBound {
                remark = String(line[line.index(hashIdx, offsetBy: 2)...]).trimmingCharacters(in: .whitespacesAndNewlines)
                line = String(line[..<hashIdx]).trimmingCharacters(in: .whitespacesAndNewlines)
            }
            if line.isEmpty { continue }

            // Strip optional YAML list prefix `- `
            if line.hasPrefix("- ") {
                line = String(line.dropFirst(2)).trimmingCharacters(in: .whitespacesAndNewlines)
            }

            // 1. Clash rule: TYPE,VALUE,ACTION[,no-resolve]
            let parts = line.split(separator: ",", omittingEmptySubsequences: false)
                .map { String($0).trimmingCharacters(in: .whitespacesAndNewlines) }
            if parts.count >= 2 {
                let kind = parts[0].uppercased()
                let val = parts[1]
                let act = parts.count >= 3 && !parts[2].isEmpty ? mapClashAction(parts[2]) : fallbackAction
                let mappedMatch: String?
                switch kind {
                case "DOMAIN-SUFFIX": mappedMatch = "domain-suffix"
                case "DOMAIN": mappedMatch = "domain"
                case "DOMAIN-KEYWORD": mappedMatch = "domain-keyword"
                case "DOMAIN-REGEX": mappedMatch = "domain-regex"
                case "GEOSITE": mappedMatch = "geosite"
                case "GEOIP": mappedMatch = "geoip"
                case "IP-CIDR", "IP-CIDR6": mappedMatch = "ip-cidr"
                case "DST-PORT": mappedMatch = "port"
                default: mappedMatch = nil
                }
                if let m = mappedMatch, !val.isEmpty {
                    let rule = RoutingRule(remark: remark, match: m, value: val, action: act)
                    if rule.validationMessage == nil {
                        parsed.append(rule)
                        continue
                    }
                }
            }

            // 2. v2rayN prefix syntax: domain:, full:, keyword:, regexp:, geosite:, geoip:
            let lower = line.lowercased()
            let v2Mappings: [(prefix: String, match: String)] = [
                ("domain:", "domain-suffix"),
                ("full:", "domain"),
                ("keyword:", "domain-keyword"),
                ("regexp:", "domain-regex"),
                ("geosite:", "geosite"),
                ("geoip:", "geoip"),
            ]
            if let hit = v2Mappings.first(where: { lower.hasPrefix($0.prefix) }) {
                let val = String(line.dropFirst(hit.prefix.count)).trimmingCharacters(in: .whitespacesAndNewlines)
                let rule = RoutingRule(remark: remark, match: hit.match, value: val, action: fallbackAction)
                if !val.isEmpty, rule.validationMessage == nil {
                    parsed.append(rule)
                    continue
                }
                skipped += 1
                continue
            }

            // 3. Bare CIDR or bare domain fallback
            if line.contains("/"), isValidCIDR(line) {
                parsed.append(RoutingRule(remark: remark, match: "ip-cidr", value: line, action: fallbackAction))
                continue
            }
            if !line.contains(" "), !line.contains(","), line.contains(".") {
                parsed.append(RoutingRule(remark: remark, match: "domain-suffix", value: line, action: fallbackAction))
                continue
            }
            skipped += 1
        }
        return (parsed, skipped)
    }

    static func isValidPortRange(_ raw: String) -> Bool {
        let values = raw.split(separator: ",", omittingEmptySubsequences: false)
        guard !values.isEmpty else { return false }
        return values.allSatisfy { token in
            let parts = String(token).trimmingCharacters(in: .whitespaces).split(separator: "-", omittingEmptySubsequences: false)
            guard (1...2).contains(parts.count),
                  let start = Int(parts[0]), (1...65535).contains(start) else { return false }
            guard parts.count == 2 else { return true }
            guard let end = Int(parts[1]), (1...65535).contains(end) else { return false }
            return start <= end
        }
    }

    static func isValidCIDR(_ raw: String) -> Bool {
        let values = raw.split(separator: ",", omittingEmptySubsequences: false)
        guard !values.isEmpty else { return false }
        return values.allSatisfy { token in
            let parts = String(token).trimmingCharacters(in: .whitespaces).split(separator: "/", omittingEmptySubsequences: false)
            guard parts.count == 2, let prefix = Int(parts[1]) else { return false }
            let address = String(parts[0])
            if IPv4Address(address) != nil { return (0...32).contains(prefix) }
            if IPv6Address(address) != nil { return (0...128).contains(prefix) }
            return false
        }
    }

    static let protocolsSupported = ["http", "tls", "quic", "stun", "dns", "bittorrent", "dtls", "ssh", "rdp", "socks5"]

    static func validChoices(_ raw: String, allowed: [String]) -> Bool {
        let values = raw.split(separator: ",", omittingEmptySubsequences: false)
        return !values.isEmpty && values.allSatisfy {
            allowed.contains(String($0).trimmingCharacters(in: .whitespaces).lowercased())
        }
    }

    static func isValidRegex(_ raw: String) -> Bool {
        !raw.isEmpty && !raw.contains(",") && (try? NSRegularExpression(pattern: raw)) != nil
    }

    static func isValidTextList(_ raw: String) -> Bool {
        let values = raw.split(separator: ",", omittingEmptySubsequences: false)
        return !values.isEmpty && values.allSatisfy { !String($0).trimmingCharacters(in: .whitespaces).isEmpty }
    }

    static func loadAll() -> [RoutingRule] {
        guard let data = UserDefaults.standard.data(forKey: storeKey),
              let list = try? JSONDecoder().decode([RoutingRule].self, from: data) else {
            return []
        }
        return list
    }

    var validationMessage: String? {
        let text = value.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return "请填写匹配值。" }
        guard Self.matches.contains(match), Self.actions.contains(action) else { return "请选择有效的匹配类型与动作。" }
        if !["port", "ip-cidr", "domain-regex"].contains(match), !Self.isValidTextList(text) {
            return "多个备选值请用逗号分隔，且不能为空。"
        }
        if match == "port", !Self.isValidPortRange(text) { return "请输入 1–65535 的端口或升序范围，多个用逗号分隔。" }
        if match == "ip-cidr", !Self.isValidCIDR(text) { return "请输入合法的 IPv4/IPv6 CIDR 网段，多个用逗号分隔。" }
        if match == "domain-regex", !Self.isValidRegex(text) { return "请输入不含逗号的合法正则表达式。" }
        if !network.isEmpty, !["tcp", "udp"].contains(network.lowercased()) { return "网络类型仅支持 TCP 或 UDP。" }
        if processes.count > 2048 || processes.contains("\n") || processes.contains("\r") ||
            (!processes.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && !Self.isValidTextList(processes)) {
            return "进程过滤请用逗号分隔进程名或路径。"
        }
        return nil
    }

    static func saveAll(_ list: [RoutingRule]) {
        guard let data = try? JSONEncoder().encode(list) else { return }
        UserDefaults.standard.set(data, forKey: storeKey)
    }
}

// Split out of the settings page: the nested closures were more than the type
// checker would infer inline. Rows are addressed by index with an explicit
// Binding so a row edit writes straight back into the model's array.
struct RoutingRulesEditor: View {
    @ObservedObject var model: AppModel
    @State private var showBatchImport = false
    @State private var batchText = ""
    @State private var batchDefaultAction = "direct"
    @State private var batchResultNote: String?

    private var rulesInactive: Bool {
        model.routeMode == "direct" || model.routeMode == "global"
    }

    private func row(_ index: Int) -> Binding<RoutingRule> {
        Binding(
            get: {
                model.routingRules.indices.contains(index) ? model.routingRules[index] : RoutingRule()
            },
            set: { value in
                if model.routingRules.indices.contains(index) {
                    model.routingRules[index] = value
                }
            }
        )
    }

    private var presetSummary: String {
        switch model.routeMode {
        case "bypass": return "当前为「绕过大陆」：大陆域名/IP 直连，其余走代理；下方规则优先于内置分流。"
        case "global": return "当前为「全局代理」：所有流量直接走出口，不读取自定义规则（与 v2rayN 一致）。"
        case "blacklist": return "当前为「黑名单」：未命中流量默认直连，内置列表与下方代理规则走出口。"
        case "direct": return "当前为「全部直连」：跳过规则引擎，自定义规则不生效。"
        default: return "当前为「自定义」：在局域网/DNS 安全保护之上仅使用下方规则。"
        }
    }

    var body: some View {
        GroupBox {
            VStack(alignment: .leading, spacing: 6) {
                Text(presetSummary)
                    .font(.caption.weight(.medium))
                    .foregroundStyle(rulesInactive ? Color.orange : Color.secondary)
                Text("自上而下匹配，命中第一条即生效。多个值用逗号分隔表示“或”，附加的网络/进程条件表示“且”。")
                    .font(.caption).foregroundStyle(.secondary)
                if !model.routingRules.isEmpty {
                    HStack(spacing: 6) {
                        Text("启用").frame(width: 28)
                        Text("备注").frame(width: 110, alignment: .leading)
                        Text("匹配类型").frame(width: 120, alignment: .leading)
                        Text("匹配条件").frame(width: 170, alignment: .leading)
                        Text("出站动作").frame(width: 86, alignment: .leading)
                        Spacer(minLength: 0)
                    }
                    .font(.caption2.weight(.semibold)).foregroundStyle(.secondary)
                }
                ForEach(Array(model.routingRules.enumerated()), id: \.element.id) { index, rule in
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 6) {
                            Toggle("", isOn: row(index).enabled).labelsHidden().frame(width: 28)
                            TextField(rule.remark.isEmpty ? RoutingRule.matchLabel(rule.match) : "规则备注", text: row(index).remark)
                                .frame(width: 110)
                            Picker("", selection: row(index).match) {
                                ForEach(RoutingRule.matches, id: \.self) { match in
                                    Text(RoutingRule.matchLabel(match)).tag(match)
                                }
                            }.labelsHidden().frame(width: 120)
                            TextField(RoutingRule.valuePlaceholder(rule.match), text: row(index).value).frame(width: 170)
                            Picker("", selection: row(index).action) {
                                ForEach(RoutingRule.actions, id: \.self) { action in
                                    Text(RoutingRule.actionLabel(action)).tag(action)
                                }
                            }.labelsHidden().frame(width: 86)
                            Button { model.moveRoutingRule(rule.id, by: -1) } label: { Image(systemName: "arrow.up") }
                                .buttonStyle(.borderless)
                                .help("上移")
                            Button { model.moveRoutingRule(rule.id, by: 1) } label: { Image(systemName: "arrow.down") }
                                .buttonStyle(.borderless)
                                .help("下移")
                            Button { model.duplicateRoutingRule(rule.id) } label: { Image(systemName: "plus.square.on.square") }
                                .buttonStyle(.borderless)
                                .help("复制规则")
                            Button { model.removeRoutingRule(rule.id) } label: { Image(systemName: "trash") }
                                .buttonStyle(.borderless)
                                .help("删除规则")
                        }
                        HStack(spacing: 6) {
                            Text("附加:").font(.caption).foregroundStyle(.secondary).frame(width: 36, alignment: .trailing)
                            Picker("网络", selection: row(index).network) {
                                Text("任意网络").tag("")
                                Text("TCP").tag("tcp")
                                Text("UDP").tag("udp")
                            }.labelsHidden().frame(width: 100)
                            TextField("进程名或路径（可选）", text: row(index).processes).frame(width: 220)
                            if !rule.protocols.isEmpty {
                                TextField("协议（只读保留）", text: row(index).protocols)
                                    .frame(width: 150)
                                    .disabled(true)
                                    .help("当前核心不支持应用层协议匹配，保留该字段以兼容 v2rayN 导入。")
                            }
                        }
                    }
                    .padding(.vertical, 2)
                }
                if !rulesInactive,
                   let invalid = model.routingRules.first(where: { $0.enabled && $0.validationMessage != nil }),
                   let index = model.routingRules.firstIndex(of: invalid) {
                    Label("规则 \(index + 1)：\(invalid.validationMessage ?? "格式无效")", systemImage: "exclamationmark.triangle.fill")
                        .font(.caption).foregroundStyle(.orange)
                }
                if let batchResultNote {
                    Text(batchResultNote)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                HStack(spacing: 8) {
                    Menu {
                        Button("域名后缀 (domain-suffix)") { model.addRoutingRule(match: "domain-suffix") }
                        Button("精确域名 (domain)") { model.addRoutingRule(match: "domain") }
                        Button("域名包含 (domain-keyword)") { model.addRoutingRule(match: "domain-keyword") }
                        Button("域名正则 (domain-regex)") { model.addRoutingRule(match: "domain-regex") }
                        Divider()
                        Button("GeoSite 分类") { model.addRoutingRule(match: "geosite") }
                        Button("GeoIP 地区") { model.addRoutingRule(match: "geoip") }
                        Button("IP 网段 (IP-CIDR)") { model.addRoutingRule(match: "ip-cidr") }
                        Button("目标端口 (DST-PORT)") { model.addRoutingRule(match: "port") }
                    } label: {
                        Label("添加规则", systemImage: "plus")
                    }
                    Button {
                        batchResultNote = nil
                        showBatchImport = true
                    } label: {
                        Label("批量导入", systemImage: "doc.on.clipboard")
                    }
                    Spacer()
                    Picker("未命中兜底", selection: $model.finalOutbound) {
                        Text("跟随预设").tag("auto")
                        Text("走代理").tag("proxy")
                        Text("直连").tag("direct")
                        Text("拦截").tag("reject")
                    }
                    .frame(width: 220)
                    .disabled(model.routeMode == "direct")
                }
                Text(model.routeMode == "direct"
                     ? "「全部直连」模式会跳过规则引擎，自定义规则和兜底出口都不生效。"
                     : model.routeMode == "global"
                     ? "「全局代理」模式不读取上方规则，未命中兜底仍决定最终默认出口。"
                     : "未命中兜底会覆盖预设默认出口：黑名单默认直连；绕过大陆与自定义默认走代理。")
                    .font(.caption).foregroundStyle(.secondary)
            }
            .padding(.vertical, 4)
            .disabled(model.connected || model.isBusy || rulesInactive)
        } label: {
            Text("自定义规则（\(model.routingRules.count) 条，与「分流规则」和「设置」实时同步）")
        }
        .sheet(isPresented: $showBatchImport) {
            VStack(alignment: .leading, spacing: 12) {
                Text("批量导入分流规则")
                    .font(.headline)
                Text("支持每行一条，自动识别 v2rayN 与 Clash 格式：\n• v2rayN：`domain:example.com`、`full:a.b.com`、`keyword:foo`、`regexp:^a`、`geosite:cn`、`geoip:cn`\n• Clash：`DOMAIN-SUFFIX,example.com,DIRECT`、`DOMAIN,a.b.com,PROXY`、`IP-CIDR,10.0.0.0/8,DIRECT`、`DST-PORT,443,PROXY`")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Picker("无动作行默认出站", selection: $batchDefaultAction) {
                    Text("直连 (DIRECT)").tag("direct")
                    Text("走代理 (PROXY)").tag("proxy")
                    Text("拦截 (REJECT)").tag("reject")
                }
                .pickerStyle(.segmented)
                TextEditor(text: $batchText)
                    .font(.system(.body, design: .monospaced))
                    .frame(minHeight: 180)
                    .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Color.secondary.opacity(0.25)))
                HStack {
                    Spacer()
                    Button("取消") { showBatchImport = false }
                    Button("导入") {
                        let summary = model.importRoutingRules(from: batchText, defaultAction: batchDefaultAction)
                        batchResultNote = "已导入 \(summary.added) 条规则" + (summary.skipped > 0 ? "（跳过 \(summary.skipped) 条无效或重复行）" : "")
                        batchText = ""
                        showBatchImport = false
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(batchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .padding(18)
            .frame(width: 540)
        }
    }
}

struct SubscriptionProfile: Codable, Identifiable, Hashable {
    var id: String
    var name: String
    var url: String
    var nodeCount: Int
    var updatedAt: Date?

    static let storeKey = "subscriptionProfiles"

    static func loadAll() -> [SubscriptionProfile] {
        guard let data = UserDefaults.standard.data(forKey: storeKey),
              let list = try? JSONDecoder().decode([SubscriptionProfile].self, from: data) else {
            return []
        }
        return list
    }

    static func saveAll(_ list: [SubscriptionProfile]) {
        guard let data = try? JSONEncoder().encode(list) else { return }
        UserDefaults.standard.set(data, forKey: storeKey)
    }

    // A readable name from the URL host, so a freshly added subscription is not
    // labelled "0" in the list.
    static func suggestName(url: String) -> String {
        guard let host = URL(string: url.trimmingCharacters(in: .whitespaces))?.host else {
            return "Subscription"
        }
        let trimmed = host.hasPrefix("www.") ? String(host.dropFirst(4)) : host
        return trimmed.isEmpty ? "Subscription" : trimmed
    }
}

// One `orbit check-ai` run: whether Gemini answered through the current
// session, and enough context (exit region, the API's own words) for the
// dashboard badge's tooltip to explain a failure without opening the log.
struct AICheckReport: Codable, Equatable {
    let ok: Bool
    let region: String?
    let exitIp: String?
    let apiMessage: String?
    let web: String?
    let detail: String
}

// Deliberately stores user preferences, not credentials or live session data.
// Subscription URLs may themselves contain access tokens, so export/import UI
// warns about treating this file as a secret.
// Reading the model to build a backup is main-actor work: every field it copies
// is @Published on AppModel. The struct itself stays nonisolated so Codable can
// decode it off the main actor.
struct OrbitConfigurationBackup: Codable {
    let format: String
    let formatVersion: Int
    let exportedAt: Date
    let subscriptions: [SubscriptionProfile]
    let activeSubscriptionID: String
    let mixedPort: Int
    let baseProtocol: String
    let innerProtocol: String
    let outerProtocol: String
    let exitChannel: String
    let selectedNode: String
    let routeMode: String
    let proxiedDomains: String
    let directDomains: String
    let routingRules: [RoutingRule]
    let finalOutbound: String
    let tunnelDNS: Bool
    let dnsOverride: String
    let allowLAN: Bool
    let useIPv6: Bool
    let manageSystemProxy: Bool
    let tunMode: Bool
    let useVPNGate: Bool
    let vpnGateRegion: String
    let builtinRegion: String?
    let builtinRegionVia: String?
    let psiphonExit: Bool?
    let blockAds: Bool?
    let autoReconnect: Bool?
    let nodeSubFilter: String?
    let pinnedEndpoint: String
    let scanNow: Bool
    let nodeFilter: String
    let nodeSort: String
    let overseasOnly: Bool
    let autoUpdateHours: Int

    static let currentFormatVersion = 1

    @MainActor
    init(model: AppModel) {
        format = "xehn-configuration"
        formatVersion = Self.currentFormatVersion
        exportedAt = Date()
        subscriptions = model.subscriptions
        activeSubscriptionID = model.activeSubID
        mixedPort = model.mixedPortPreference
        baseProtocol = model.baseProtocol
        innerProtocol = model.innerProtocol
        outerProtocol = model.outerProtocol
        exitChannel = model.exitChannel
        selectedNode = model.selectedNode
        routeMode = model.routeMode
        proxiedDomains = model.proxiedDomains
        directDomains = model.directDomains
        routingRules = model.routingRules
        finalOutbound = model.finalOutbound
        tunnelDNS = model.tunnelDNS
        dnsOverride = model.dnsOverride
        allowLAN = model.allowLan
        useIPv6 = model.useIPv6
        manageSystemProxy = model.manageSystemProxy
        tunMode = model.tunMode
        useVPNGate = model.useVPNGate
        vpnGateRegion = model.vpnGateRegion
        builtinRegion = model.builtinRegion
        builtinRegionVia = model.builtinRegionVia
        psiphonExit = model.psiphonExit
        blockAds = model.blockAds
        autoReconnect = model.autoReconnect
        nodeSubFilter = model.nodeSubFilter
        pinnedEndpoint = model.pinnedEndpoint
        scanNow = model.scanNow
        nodeFilter = model.nodeFilter
        nodeSort = model.nodeSort
        overseasOnly = model.overseasOnly
        autoUpdateHours = model.subscriptionAutoUpdateHours
    }

    func validate() throws {
        guard format == "xehn-configuration" else {
            throw AppError.commandFailed("This file is not an Orbit configuration backup.")
        }
        guard formatVersion == Self.currentFormatVersion else {
            throw AppError.commandFailed("Unsupported Orbit configuration version. Update Orbit or export a current backup.")
        }
        guard (1...65535).contains(mixedPort) else {
            throw AppError.commandFailed("The configuration contains an invalid local port.")
        }
        guard ["wg", "awg", "wwarp", "masque", "masque-h2", "masque-mm"].contains(baseProtocol),
              ["wg", "awg"].contains(innerProtocol),
              ["wg", "awg"].contains(outerProtocol) else {
            throw AppError.commandFailed("The configuration contains an unsupported WARP protocol.")
        }
        guard ["warp", "subscription"].contains(exitChannel),
              ["bypass", "global", "blacklist", "direct", "custom"].contains(routeMode),
              ["auto", "proxy", "direct", "reject"].contains(finalOutbound),
              ["delay", "name"].contains(nodeSort),
              [0, 6, 12, 24].contains(autoUpdateHours) else {
            throw AppError.commandFailed("The configuration contains an unsupported routing or refresh option.")
        }
        guard subscriptions.count <= 100,
              Set(subscriptions.map { $0.id }).count == subscriptions.count,
              subscriptions.allSatisfy({ !$0.id.isEmpty }),
              routingRules.count <= 500,
              Set(routingRules.map { $0.id }).count == routingRules.count else {
            throw AppError.commandFailed("The configuration contains too many, duplicate, or malformed profiles or routing rules.")
        }
        for profile in subscriptions {
            guard !profile.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
                  profile.name.count <= 200, profile.url.count <= 8192,
                  profile.nodeCount >= 0,
                  let components = URLComponents(string: profile.url),
                  ["http", "https"].contains(components.scheme?.lowercased() ?? ""),
                  let host = components.host, !host.isEmpty else {
                throw AppError.commandFailed("A subscription profile has an invalid URL. Only HTTP and HTTPS subscription URLs are accepted.")
            }
        }
        if !subscriptions.isEmpty && !subscriptions.contains(where: { $0.id == activeSubscriptionID }) {
            throw AppError.commandFailed("The selected subscription profile does not exist in this backup.")
        }
        for rule in routingRules where rule.enabled {
            guard RoutingRule.matches.contains(rule.match),
                  RoutingRule.actions.contains(rule.action),
                  !rule.value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
                  rule.value.count <= 4096 else {
                throw AppError.commandFailed("A routing rule has an unsupported match, action, or empty value.")
            }
            if rule.match == "port", !RoutingRule.isValidPortRange(rule.value) {
                throw AppError.commandFailed("A routing rule has an invalid destination port or range.")
            }
            if rule.match == "ip-cidr", !RoutingRule.isValidCIDR(rule.value) {
                throw AppError.commandFailed("A routing rule has an invalid IP network.")
            }
        }
    }
}

// mihomo's /connections answer: the two counters are what the status bar's
// ↑/↓ rates are derived from (difference over the poll interval).
struct TrafficTotals: Decodable {
    var uploadTotal: Int
    var downloadTotal: Int

    enum CodingKeys: String, CodingKey {
        case uploadTotal = "uploadTotal"
        case downloadTotal = "downloadTotal"
    }
}

struct DoctorCheck: Identifiable {
    enum Status { case ok, warn, fail }

    let id = UUID()
    var title: String
    var status: Status
    var detail: String
}


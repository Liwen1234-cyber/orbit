import AppKit
import SwiftUI

struct DashboardView: View {
    @EnvironmentObject var model: AppModel
    var onOpenNodes: () -> Void

    private let quickRegionCodes = ["", "JP", "US", "SG", "HK", "KR", "GB", "DE"]

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                heroCard
                metricsRow
                quickModeCard
                quickChannelCard
            }
            .padding(20)
        }
        .background(Color(nsColor: .windowBackgroundColor))
    }

    private var heroCard: some View {
        HStack(spacing: 18) {
            ZStack {
                Circle()
                    .fill(statusColor.opacity(0.15))
                    .frame(width: 56, height: 56)
                Image(systemName: statusIcon)
                    .font(.system(size: 26, weight: .semibold))
                    .foregroundStyle(statusColor)
            }

            VStack(alignment: .leading, spacing: 5) {
                HStack(spacing: 8) {
                    Text(heroTitle)
                        .font(.title3.weight(.bold))
                    Text(channelBadge)
                        .font(.caption.weight(.medium))
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(Color.accentColor.opacity(0.14), in: Capsule())
                    Text(model.hopBadgeText)
                        .font(.caption2.weight(.semibold))
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .background((model.hopBadgeText == "内置双层" ? Color.purple : Color.secondary).opacity(0.16), in: Capsule())
                        .foregroundStyle(model.hopBadgeText == "内置双层" ? Color.purple : Color.secondary)
                    if model.connected && model.tunSession {
                        Text("TUN")
                            .font(.caption2.weight(.semibold))
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2)
                            .background(Color.green.opacity(0.16), in: Capsule())
                            .foregroundStyle(.green)
                    } else if model.connected && model.proxyManaged {
                        Text("系统代理")
                            .font(.caption2.weight(.semibold))
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2)
                            .background(Color.blue.opacity(0.15), in: Capsule())
                            .foregroundStyle(.blue)
                    }
                    if model.connected {
                        aiBadge
                    }
                }
                Text(heroSubtitle)
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }

            Spacer(minLength: 12)

            VStack(alignment: .trailing, spacing: 8) {
                Button {
                    if model.connectionPhase == .connecting {
                        model.cancelConnect()
                    } else if model.connected {
                        model.disconnect()
                    } else {
                        model.connect()
                    }
                } label: {
                    HStack(spacing: 8) {
                        if model.isBusy && model.connectionPhase != .connecting {
                            ProgressView().controlSize(.small)
                        }
                        Image(systemName: primaryButtonIcon)
                        Text(primaryButtonTitle).fontWeight(.semibold)
                    }
                    .frame(minWidth: 132)
                }
                .buttonStyle(.borderedProminent)
                .tint(primaryButtonTint)
                .controlSize(.large)
                .disabled(model.isBusy && model.connectionPhase != .connecting)

                HStack(spacing: 8) {
                    Button {
                        model.checkExitIP()
                    } label: {
                        Label(model.exitCheckRunning ? "检测中…" : "检测出口 IP", systemImage: "globe.asia.australia")
                            .font(.caption)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(!model.connected || model.exitCheckRunning)

                    Button {
                        model.runDoctor()
                    } label: {
                        Label("环境自检", systemImage: "stethoscope")
                            .font(.caption)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                }
            }
        }
        .padding(18)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 14))
        .overlay(
            RoundedRectangle(cornerRadius: 14)
                .strokeBorder(statusColor.opacity(0.25), lineWidth: 1)
        )
    }

    private var metricsRow: some View {
        HStack(spacing: 12) {
            metricCard(
                title: "实时速率",
                icon: "arrow.up.arrow.down",
                value: model.connected
                    ? "↓ \(AppModel.formatRate(model.downRate))"
                    : "0 B/s",
                detail: model.connected
                    ? "↑ \(AppModel.formatRate(model.upRate))"
                    : "未连接"
            )
            metricCard(
                title: "本次流量",
                icon: "chart.bar.fill",
                value: AppModel.formatBytes(model.downTotal + model.upTotal),
                detail: "↑ \(AppModel.formatBytes(model.upTotal))  ·  ↓ \(AppModel.formatBytes(model.downTotal))"
            )
            metricCard(
                title: "出口与端口",
                icon: "network",
                value: exitDisplayValue,
                detail: model.connected
                    ? "本地 127.0.0.1:\(model.mixedPort)"
                    : "预设端口 \(model.mixedPortPreference)"
            )
        }
    }

    private func metricCard(title: String, icon: String, value: String, detail: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Image(systemName: icon)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Text(title)
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.secondary)
            }
            Text(value)
                .font(.system(size: 16, weight: .semibold, design: .rounded).monospacedDigit())
                .lineLimit(1)
                .truncationMode(.middle)
            Text(detail)
                .font(.caption2.monospacedDigit())
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .truncationMode(.middle)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(14)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 12))
    }

    private var quickModeCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("代理与分流控制")
                    .font(.headline)
                Spacer()
                Text(model.localNetworkNote)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }

            HStack(spacing: 12) {
                Text("分流模式")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .frame(width: 68, alignment: .leading)
                Picker("分流模式", selection: $model.routeMode) {
                    Text("绕过大陆").tag("bypass")
                    Text("全局代理").tag("global")
                    Text("黑名单").tag("blacklist")
                    Text("直连").tag("direct")
                    Text("自定义").tag("custom")
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .disabled(model.connected || model.isBusy)
            }

            Divider()

            HStack(spacing: 18) {
                Toggle("系统代理", isOn: $model.manageSystemProxy)
                    .disabled(model.connected || model.isBusy || model.tunMode)
                Toggle("TUN 全局接管", isOn: $model.tunMode)
                    .disabled(model.connected || model.isBusy)
                Toggle("隧道 DNS 解析", isOn: $model.tunnelDNS)
                    .disabled(model.connected || model.isBusy || model.tunMode)
                Toggle("定时检查重连", isOn: $model.autoReconnect)
                Spacer()
            }
        }
        .padding(16)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 12))
    }

    private var quickChannelCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("连接模式")
                    .font(.headline)
                Spacer()
                Picker("模式", selection: $model.exitChannel) {
                    Text("内置模式（自动）").tag("warp")
                    Text("手动模式（订阅）").tag("subscription")
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .frame(width: 260)
                .disabled(model.connected || model.isBusy)

                Button("管理节点与地区 →") { onOpenNodes() }
                    .buttonStyle(.link)
                    .font(.callout)
            }

            if model.exitChannel == "warp" {
                HStack(spacing: 12) {
                    Text("连接层数")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                        .frame(width: 68, alignment: .leading)
                    Picker("连接层数", selection: Binding(
                        get: { model.isDoubleHop ? "vpngate" : "edge" },
                        set: { model.builtinRegionVia = $0 }
                    )) {
                        Text("单层（最快直连）").tag("edge")
                        Text("双层（增强出口）").tag("vpngate")
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .frame(maxWidth: 300)
                    .disabled(model.connected || model.isBusy)
                    Spacer()
                }

                Label(model.topologySummary, systemImage: "wand.and.stars")
                    .font(.caption)
                    .foregroundStyle(.secondary)

                LazyVGrid(columns: [GridItem(.adaptive(minimum: 118), spacing: 8)], spacing: 8) {
                    ForEach(quickRegionCodes, id: \.self) { code in
                        let selected = model.builtinRegion.caseInsensitiveCompare(code) == .orderedSame
                        Button {
                            model.builtinRegion = code
                        } label: {
                            HStack(spacing: 6) {
                                Text(BuiltinRegionOption.label(for: code))
                                    .font(.caption.weight(selected ? .semibold : .regular))
                                    .lineLimit(1)
                                Spacer(minLength: 0)
                                if selected {
                                    Image(systemName: "checkmark.circle.fill")
                                        .font(.caption)
                                }
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .frame(maxWidth: .infinity)
                            .background(
                                selected ? Color.accentColor.opacity(0.16) : Color(nsColor: .windowBackgroundColor),
                                in: RoundedRectangle(cornerRadius: 8)
                            )
                            .overlay(
                                RoundedRectangle(cornerRadius: 8)
                                    .strokeBorder(selected ? Color.accentColor : Color.secondary.opacity(0.18), lineWidth: 1)
                            )
                        }
                        .buttonStyle(.plain)
                        .disabled(model.connected || model.isBusy)
                    }
                }
            } else {
                HStack(spacing: 12) {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(model.selectedNode.isEmpty ? "自动选择最快节点" : model.selectedNode)
                            .font(.subheadline.weight(.medium))
                            .lineLimit(1)
                        Text("已导入 \(model.subscriptions.count) 个订阅 · \(model.cachedVisibleNodes.count) 个可用节点（点击节点即可无感切换）")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("选择 / 切换节点") { onOpenNodes() }
                        .buttonStyle(.bordered)
                }
                .padding(12)
                .background(Color(nsColor: .windowBackgroundColor), in: RoundedRectangle(cornerRadius: 10))
            }
        }
        .padding(16)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 12))
    }

    private var statusColor: Color {
        switch model.connectionPhase {
        case .connected: return .green
        case .connecting, .cancelling: return .orange
        case .disconnecting: return .red
        case .idle: return .secondary
        }
    }

    // Gemini reachability badge: probes once a session is up, tap to re-run.
    // The tooltip carries the engine's verdict verbatim (exit region, HTTP
    // shape, the named fix), so a red badge explains itself on hover.
    private var aiBadge: some View {
        Group {
            if model.aiChecking {
                Text("Gemini 检测中…")
                    .font(.caption2.weight(.semibold))
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(Color.secondary.opacity(0.14), in: Capsule())
                    .foregroundStyle(.secondary)
            } else if let ai = model.aiCheck {
                Button {
                    model.runAICheck()
                } label: {
                    Text(ai.ok ? "Gemini ✓" : "Gemini ✗")
                        .font(.caption2.weight(.semibold))
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .background((ai.ok ? Color.green : Color.red).opacity(0.16), in: Capsule())
                        .foregroundStyle(ai.ok ? Color.green : Color.red)
                }
                .buttonStyle(.plain)
                .help(ai.detail)
            } else {
                Button {
                    model.runAICheck()
                } label: {
                    Text("检测 Gemini")
                        .font(.caption2.weight(.semibold))
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.14), in: Capsule())
                        .foregroundStyle(.secondary)
                }
                .buttonStyle(.plain)
                .help("点击测试当前会话对 Gemini 的实际连通性")
            }
        }
    }

    private var statusIcon: String {
        switch model.connectionPhase {
        case .connected: return "checkmark.shield.fill"
        case .connecting, .cancelling: return "bolt.shield.fill"
        case .disconnecting: return "shield.slash.fill"
        case .idle: return "shield.lefthalf.filled"
        }
    }

    private var heroTitle: String {
        switch model.connectionPhase {
        case .connected: return "已连接"
        case .connecting: return "正在连接…"
        case .cancelling: return "正在取消…"
        case .disconnecting: return "正在断开…"
        case .idle: return "未连接"
        }
    }

    private var heroSubtitle: String {
        if model.connectionPhase == .connecting || model.connectionPhase == .cancelling || model.connectionPhase == .disconnecting {
            return model.busyMessage.isEmpty ? model.statusMessage : model.busyMessage
        }
        if model.connected {
            var parts: [String] = []
            if !model.endpoint.isEmpty { parts.append(model.endpoint) }
            if !model.exitIP.isEmpty { parts.append("出口 \(model.exitIP)") }
            if !model.externalIP.isEmpty {
                parts.append("实测 \(model.externalIP)\(model.externalCountry.isEmpty ? "" : " · \(model.externalCountry)")")
            }
            return parts.isEmpty ? "隧道已就绪" : parts.joined(separator: "  ·  ")
        }
        return model.topologySummary
    }

    private var channelBadge: String {
        if model.exitChannel == "subscription" {
            return "订阅模式"
        }
        return model.baseProtocol.uppercased()
    }

    private var exitDisplayValue: String {
        if !model.externalCountry.isEmpty { return model.externalCountry }
        if !model.country.isEmpty { return model.country.uppercased() }
        if model.exitChannel == "warp" && !model.builtinRegion.isEmpty {
            return BuiltinRegionOption.label(for: model.builtinRegion)
        }
        return model.connected ? "已就绪" : "—"
    }

    private var primaryButtonTitle: String {
        switch model.connectionPhase {
        case .connecting: return "取消连接"
        case .cancelling: return "正在取消…"
        case .disconnecting: return "正在断开…"
        case .connected: return "断开连接"
        case .idle: return model.isBusy ? "请稍候…" : "立即连接"
        }
    }

    private var primaryButtonIcon: String {
        switch model.connectionPhase {
        case .connecting, .cancelling: return "xmark.circle.fill"
        case .connected, .disconnecting: return "power"
        case .idle: return "bolt.fill"
        }
    }

    private var primaryButtonTint: Color {
        switch model.connectionPhase {
        case .connecting, .cancelling: return .orange
        case .connected, .disconnecting: return .red
        case .idle: return .accentColor
        }
    }
}

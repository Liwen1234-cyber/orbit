import AppKit
import SwiftUI

struct NodesRegionsView: View {
    @EnvironmentObject var model: AppModel
    @Binding var showAddSubscription: Bool
    @State private var searchText = ""

    private struct ProtoOption: Identifiable {
        let id: String
        let name: String
        let summary: String
    }

    private let protocols: [ProtoOption] = [
        ProtoOption(id: "awg", name: "AmneziaWG", summary: "混淆 WireGuard，抗干扰强、延迟低"),
        ProtoOption(id: "wg", name: "WireGuard", summary: "标准 WARP 协议，轻量极速"),
        ProtoOption(id: "wwarp", name: "WARP-in-WARP", summary: "双层链式隧道，更换外层出口"),
        ProtoOption(id: "masque", name: "MASQUE H3", summary: "HTTP/3 QUIC 伪装，适合严格网络"),
        ProtoOption(id: "masque-h2", name: "MASQUE H2", summary: "TCP/HTTP2 伪装，UDP 限速时首选"),
        ProtoOption(id: "masque-mm", name: "MASQUE-in-MASQUE", summary: "双层 H3 链式出口")
    ]

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 12) {
                Text("节点与地区")
                    .font(.title3.weight(.semibold))
                Spacer()
                Picker("模式", selection: $model.exitChannel) {
                    Text("内置模式（自动）").tag("warp")
                    Text("手动模式（订阅）").tag("subscription")
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .frame(width: 280)
                .disabled(model.connected || model.isBusy)
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 12)
            Divider()

            if model.exitChannel == "warp" {
                builtinRegionsPage
            } else {
                subscriptionNodesPage
            }
        }
    }

    private var builtinRegionsPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                VStack(alignment: .leading, spacing: 10) {
                    HStack {
                        Text("1. 选择连接层数")
                            .font(.headline)
                        Spacer()
                        Button {
                            model.scanEndpoints()
                        } label: {
                            Label("刷新端点缓存", systemImage: "arrow.clockwise")
                        }
                        .controlSize(.small)
                        .disabled(model.isBusy)
                    }
                    HStack(spacing: 12) {
                        layerCard(
                            title: "单层模式",
                            subtitle: "自动按最快协议直连（AWG / WG / MASQUE），失败自动切换",
                            selected: !model.isDoubleHop
                        ) {
                            model.builtinRegionVia = "edge"
                        }
                        layerCard(
                            title: "双层模式",
                            subtitle: "自动优选底层协议 + 外层中继出口，失败自动切换备用方案",
                            selected: model.isDoubleHop
                        ) {
                            model.builtinRegionVia = "vpngate"
                        }
                    }
                }

                VStack(alignment: .leading, spacing: 10) {
                    Text("2. 选择出口地区")
                        .font(.headline)

                    Label(model.topologySummary, systemImage: "wand.and.stars")
                        .font(.caption)
                        .foregroundStyle(.secondary)

                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 10)], spacing: 10) {
                        ForEach(BuiltinRegionOption.all) { region in
                            let selected = model.builtinRegion.caseInsensitiveCompare(region.code) == .orderedSame
                            Button {
                                model.builtinRegion = region.code
                            } label: {
                                HStack(spacing: 8) {
                                    Text(region.label)
                                        .font(.subheadline.weight(selected ? .semibold : .regular))
                                        .lineLimit(1)
                                    Spacer(minLength: 0)
                                    if selected {
                                        Image(systemName: "checkmark.circle.fill")
                                            .foregroundStyle(Color.accentColor)
                                    }
                                }
                                .padding(.horizontal, 12)
                                .padding(.vertical, 10)
                                .frame(maxWidth: .infinity)
                                .background(
                                    selected ? Color.accentColor.opacity(0.15) : Color(nsColor: .controlBackgroundColor),
                                    in: RoundedRectangle(cornerRadius: 10)
                                )
                                .overlay(
                                    RoundedRectangle(cornerRadius: 10)
                                        .strokeBorder(selected ? Color.accentColor : Color.secondary.opacity(0.18), lineWidth: 1)
                                )
                            }
                            .buttonStyle(.plain)
                            .disabled(model.connected || model.isBusy)
                        }
                    }
                }

                HStack {
                    Spacer()
                    if model.connectionPhase == .connecting {
                        Button {
                            model.cancelConnect()
                        } label: {
                            Label("取消连接", systemImage: "xmark.circle.fill")
                                .frame(minWidth: 140)
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(.orange)
                        .controlSize(.large)
                    } else if model.connected {
                        Button {
                            model.disconnect()
                        } label: {
                            Label("断开当前连接", systemImage: "power")
                                .frame(minWidth: 140)
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(.red)
                        .controlSize(.large)
                        .disabled(model.isBusy)
                    } else {
                        Button {
                            model.connect()
                        } label: {
                            Label("自动优选并连接", systemImage: "bolt.fill")
                                .frame(minWidth: 180)
                        }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.large)
                        .disabled(model.isBusy)
                    }
                }
            }
            .padding(20)
        }
    }

    private func layerCard(title: String, subtitle: String, selected: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 4) {
                HStack {
                    Text(title)
                        .font(.subheadline.weight(.semibold))
                    Spacer()
                    if selected {
                        Image(systemName: "checkmark.circle.fill")
                            .foregroundStyle(Color.accentColor)
                    }
                }
                Text(subtitle)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .padding(14)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                selected ? Color.accentColor.opacity(0.14) : Color(nsColor: .controlBackgroundColor),
                in: RoundedRectangle(cornerRadius: 10)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 10)
                    .strokeBorder(selected ? Color.accentColor : Color.secondary.opacity(0.18), lineWidth: 1)
            )
        }
        .buttonStyle(.plain)
        .disabled(model.connected || model.isBusy)
    }

    private var filteredNodes: [SubNodeRow] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !q.isEmpty else { return model.cachedVisibleNodes }
        return model.cachedVisibleNodes.filter { node in
            node.name.localizedCaseInsensitiveContains(q)
                || node.type.localizedCaseInsensitiveContains(q)
                || (node.country ?? "").localizedCaseInsensitiveContains(q)
                || (node.source ?? "").localizedCaseInsensitiveContains(q)
        }
    }

    private var subscriptionNodesPage: some View {
        VStack(spacing: 0) {
            VStack(spacing: 10) {
                HStack(spacing: 8) {
                    TextField("搜索节点名称、地区或协议…", text: $searchText)
                        .textFieldStyle(.roundedBorder)
                        .frame(maxWidth: 260)

                    if model.subscriptions.count > 1 {
                        Picker("订阅分组", selection: $model.nodeSubFilter) {
                            Text("全部订阅").tag("all")
                            ForEach(model.subscriptions) { sub in
                                Text(sub.name).tag(sub.id)
                            }
                        }
                        .labelsHidden()
                        .frame(maxWidth: 150)
                    }

                    Picker("排序", selection: $model.nodeSort) {
                        Text("按延迟").tag("delay")
                        Text("按名称").tag("name")
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .frame(width: 132)

                    Toggle("仅海外", isOn: $model.overseasOnly)
                        .toggleStyle(.checkbox)

                    Spacer()

                    Button {
                        showAddSubscription = true
                    } label: {
                        Label("添加订阅", systemImage: "plus")
                    }
                    .controlSize(.small)
                    .disabled(model.isBusy || model.nodesLoading)

                    if let sub = model.activeSubscription {
                        Button("加载") { model.loadNodes(in: sub, measure: false) }
                            .controlSize(.small)
                            .disabled(model.nodesLoading || !model.testingNode.isEmpty)
                        Button("测速") { model.loadNodes(in: sub, measure: true) }
                            .controlSize(.small)
                            .disabled(model.nodesLoading || !model.testingNode.isEmpty)
                    }
                    if model.subscriptions.count > 1 {
                        Button("全部刷新") { model.loadAllSubscriptions() }
                            .controlSize(.small)
                            .disabled(model.nodesLoading || !model.testingNode.isEmpty)
                    }
                    if model.nodesLoading { ProgressView().controlSize(.small) }
                }

                if !model.subscriptions.isEmpty {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(model.subscriptions) { sub in
                                let active = sub.id == model.activeSubID
                                Button {
                                    model.selectSubscription(sub.id)
                                } label: {
                                    HStack(spacing: 5) {
                                        Text(sub.name).font(.caption.weight(active ? .semibold : .regular))
                                        Text("\(sub.nodeCount)")
                                            .font(.caption2.monospacedDigit())
                                            .foregroundStyle(.secondary)
                                    }
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 4)
                                    .background(active ? Color.accentColor.opacity(0.16) : Color(nsColor: .controlBackgroundColor), in: Capsule())
                                }
                                .buttonStyle(.plain)
                                .contextMenu {
                                    Button("加载此订阅") { model.loadNodes(in: sub, measure: false) }
                                    Button("测速此订阅") { model.loadNodes(in: sub, measure: true) }
                                    Divider()
                                    Button("移除此订阅", role: .destructive) { model.removeSubscription(sub.id) }
                                }
                            }
                            if !model.hiddenNodeKeys.isEmpty {
                                Button("恢复隐藏 (\(model.hiddenNodeKeys.count))") {
                                    model.unhideAllNodes()
                                }
                                .buttonStyle(.link)
                                .font(.caption)
                            }
                        }
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
            .background(.regularMaterial)

            Divider()

            HStack(spacing: 8) {
                Text("节点名称").frame(maxWidth: .infinity, alignment: .leading)
                Text("协议").frame(width: 64, alignment: .leading)
                Text("来源").frame(width: 82, alignment: .leading)
                Text("地区").frame(width: 54, alignment: .leading)
                Text("延迟").frame(width: 72, alignment: .trailing)
            }
            .font(.caption2.weight(.semibold))
            .foregroundStyle(.secondary)
            .padding(.horizontal, 18)
            .padding(.vertical, 6)

            Divider()

            let rows = filteredNodes
            if rows.isEmpty {
                VStack(spacing: 10) {
                    Image(systemName: "list.bullet.rectangle")
                        .font(.system(size: 30))
                        .foregroundStyle(.secondary)
                    Text(model.subscriptionNodes.isEmpty
                         ? "尚未导入订阅节点，点击右上角「添加订阅」开始。"
                         : "没有匹配当前筛选条件的节点。")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    LazyVStack(spacing: 0) {
                        ForEach(Array(rows.enumerated()), id: \.offset) { index, node in
                            nodeRow(node, zebra: index % 2 == 1)
                        }
                    }
                }
            }
        }
    }

    private func nodeRow(_ node: SubNodeRow, zebra: Bool) -> some View {
        let selected = model.selectedNode == node.name
            && (node.subID == nil || node.subID == model.activeSubID)
        return HStack(spacing: 8) {
            Image(systemName: selected ? "largecircle.fill.circle" : "circle")
                .font(.caption)
                .foregroundStyle(selected ? Color.accentColor : Color.secondary.opacity(0.45))
            Text(node.name)
                .lineLimit(1)
                .truncationMode(.middle)
                .font(.system(size: 12, weight: selected ? .semibold : .regular))
                .frame(maxWidth: .infinity, alignment: .leading)
            Text(node.type)
                .font(.caption2)
                .foregroundStyle(.secondary)
                .frame(width: 64, alignment: .leading)
            Text(node.source ?? "—")
                .font(.caption2)
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .truncationMode(.middle)
                .frame(width: 82, alignment: .leading)
            Text((node.country ?? "").isEmpty ? "—" : (node.country ?? "").uppercased())
                .font(.caption2.weight(.medium))
                .foregroundStyle((node.country ?? "").uppercased() == "CN" ? Color.orange : Color.secondary)
                .frame(width: 54, alignment: .leading)
            Text(node.failed ? "超时" : (node.delayMS > 0 ? "\(node.delayMS) ms" : "—"))
                .font(.caption.monospacedDigit())
                .foregroundStyle(delayColor(node))
                .frame(width: 72, alignment: .trailing)
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 8)
        .background(selected ? Color.accentColor.opacity(0.13) : (zebra ? Color.secondary.opacity(0.04) : Color.clear))
        .contentShape(Rectangle())
        .onTapGesture(count: 2) {
            guard !model.isBusy else { return }
            model.activateNode(node)
        }
        .onTapGesture {
            guard !model.isBusy else { return }
            model.selectNode(node)
        }
        .contextMenu {
            Button(model.connected ? "无感切换到此节点" : "选中并连接此节点") {
                guard !model.isBusy else { return }
                model.activateNode(node)
            }
            .disabled(model.isBusy)
            Button("单节点测速") {
                model.testNode(node)
            }
            .disabled(model.nodesLoading || !model.testingNode.isEmpty)
            Divider()
            Button("隐藏此节点") {
                model.hideNode(node)
            }
        }
    }

    private func delayColor(_ node: SubNodeRow) -> Color {
        if node.failed { return .red }
        if node.delayMS <= 0 { return .secondary }
        if node.delayMS < 250 { return .green }
        if node.delayMS < 600 { return .orange }
        return .red
    }
}

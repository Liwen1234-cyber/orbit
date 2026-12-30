import AppKit
import SwiftUI

struct RulesView: View {
    @EnvironmentObject var model: AppModel

    private var rulesInactive: Bool {
        model.routeMode == "direct" || model.routeMode == "global"
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text("分流规则")
                    .font(.title3.weight(.semibold))
                Spacer()
                if model.connected {
                    Text("断开连接后可修改规则")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 12)
            Divider()

            Form {
                Section("分流预设") {
                    Picker("预设模式", selection: $model.routeMode) {
                        Text("绕过大陆（国内直连、海外代理）").tag("bypass")
                        Text("全局代理").tag("global")
                        Text("黑名单（仅指定域名走代理）").tag("blacklist")
                        Text("全部直连").tag("direct")
                        Text("自定义（仅使用下方规则）").tag("custom")
                    }
                    .disabled(model.connected || model.isBusy)

                    Picker("默认兜底出口", selection: $model.finalOutbound) {
                        Text("跟随预设").tag("auto")
                        Text("走代理").tag("proxy")
                        Text("直连").tag("direct")
                        Text("拦截").tag("reject")
                    }
                    .disabled(model.connected || model.isBusy || model.routeMode == "direct")

                    Toggle("拦截广告与跟踪", isOn: $model.blockAds)
                        .disabled(model.connected || model.isBusy || rulesInactive)
                    Text("在预设分流前拒绝 GeoSite 的 category-ads-all；可通过「直连域名」或自定义规则豁免误杀。与「设置」页实时同步。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }

                Section("快捷域名名单") {
                    TextField("强制走代理的域名（逗号或换行分隔）", text: $model.proxiedDomains, axis: .vertical)
                        .lineLimit(2...4)
                        .disabled(model.connected || model.isBusy || rulesInactive)
                    TextField("强制直连的域名（逗号或换行分隔）", text: $model.directDomains, axis: .vertical)
                        .lineLimit(2...4)
                        .disabled(model.connected || model.isBusy || rulesInactive)
                    if rulesInactive {
                        Text("当前为「\(model.routeMode == "global" ? "全局代理" : "全部直连")」模式，快捷域名名单不会生效。")
                            .font(.caption)
                            .foregroundStyle(.orange)
                    }
                }

                Section("自定义精细规则") {
                    RoutingRulesEditor(model: model)
                }
            }
            .formStyle(.grouped)
            .padding(.horizontal, 8)
        }
    }
}

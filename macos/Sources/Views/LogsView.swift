import AppKit
import SwiftUI

struct LogsView: View {
    @EnvironmentObject var model: AppModel
    @State private var tab = "run"
    @State private var runSearchText = ""
    @State private var flowSearchText = ""
    @State private var levelFilter = "all"
    @State private var flowKindFilter = "all"
    @State private var autoScroll = true

    private var filteredLogs: [String] {
        model.logs.filter { line in
            if levelFilter == "error" {
                let lower = line.lowercased()
                let isErr = lower.contains("fail") || lower.contains("error") || lower.contains("warn")
                    || line.contains("失败") || line.contains("错误") || line.contains("警告") || line.contains("超时")
                if !isErr { return false }
            }
            let q = runSearchText.trimmingCharacters(in: .whitespacesAndNewlines)
            if !q.isEmpty && !line.localizedCaseInsensitiveContains(q) {
                return false
            }
            return true
        }
    }

    private var flowCounts: (all: Int, direct: Int, proxy: Int, reject: Int) {
        var direct = 0
        var proxy = 0
        var reject = 0
        for entry in model.connectionLogs {
            switch entry.kind {
            case .direct: direct += 1
            case .proxy: proxy += 1
            case .reject: reject += 1
            }
        }
        return (model.connectionLogs.count, direct, proxy, reject)
    }

    private var filteredConnections: [ConnLogEntry] {
        let q = flowSearchText.trimmingCharacters(in: .whitespacesAndNewlines)
        return model.connectionLogs.filter { entry in
            switch flowKindFilter {
            case "direct": if entry.kind != .direct { return false }
            case "proxy": if entry.kind != .proxy { return false }
            case "reject": if entry.kind != .reject { return false }
            default: break
            }
            if !q.isEmpty && !entry.displayLine.localizedCaseInsensitiveContains(q) {
                return false
            }
            return true
        }
    }

    var body: some View {
        let counts = flowCounts
        return VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 10) {
                Text(tab == "run" ? "Runtime Logs" : "Routing Logs")
                    .font(.title3.weight(.semibold))
                Picker("Log view", selection: $tab) {
                    Text("Runtime").tag("run")
                    Text("Routing").tag("flow")
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .frame(width: 170)
                Spacer()
                Toggle(isOn: $autoScroll) {
                    Text("Auto-scroll")
                }
                .toggleStyle(.checkbox)
                .controlSize(.small)
                Button("Copy") {
                    NSPasteboard.general.clearContents()
                    let text = tab == "run"
                        ? filteredLogs.joined(separator: "\n")
                        : filteredConnections.map(\.copyLine).joined(separator: "\n")
                    NSPasteboard.general.setString(text, forType: .string)
                }
                .disabled(tab == "run" ? filteredLogs.isEmpty : filteredConnections.isEmpty)
                Button("Clear") {
                    if tab == "run" {
                        model.clearLogs()
                    } else {
                        model.clearConnectionLogs()
                    }
                }
                .disabled(tab == "run" ? model.logs.isEmpty : model.connectionLogs.isEmpty)
            }
            HStack(spacing: 10) {
                if tab == "run" {
                    TextField("Search logs…", text: $runSearchText)
                        .textFieldStyle(.roundedBorder)
                        .frame(minWidth: 140, maxWidth: 260)
                    Picker("Level", selection: $levelFilter) {
                        Text("All").tag("all")
                        Text("Warnings/Errors").tag("error")
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .frame(width: 190)
                } else {
                    TextField("Search domain, outbound or rule…", text: $flowSearchText)
                        .textFieldStyle(.roundedBorder)
                        .frame(minWidth: 140, maxWidth: 230)
                    Picker("Route", selection: $flowKindFilter) {
                        Text("All (\(counts.all))").tag("all")
                        Text("DIRECT (\(counts.direct))").tag("direct")
                        Text("PROXY (\(counts.proxy))").tag("proxy")
                        Text("REJECT (\(counts.reject))").tag("reject")
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .frame(minWidth: 290, maxWidth: 380)
                }
                Spacer()
            }

            if tab == "run" {
                runLogList
            } else {
                connectionLogList
            }
        }
        .padding(20)
    }

    private var runLogList: some View {
        let rows = filteredLogs
        return ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 4) {
                    ForEach(Array(rows.enumerated()), id: \.offset) { index, line in
                        Text(line)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(logColor(for: line))
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .id(index)
                    }
                }
                .padding(12)
            }
            .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 8))
            .onAppear {
                if autoScroll, !rows.isEmpty { proxy.scrollTo(rows.count - 1, anchor: .bottom) }
            }
            .onChange(of: rows.count) { count in
                if autoScroll, count > 0 { proxy.scrollTo(count - 1, anchor: .bottom) }
            }
            .onChange(of: autoScroll) { enabled in
                if enabled, !rows.isEmpty { proxy.scrollTo(rows.count - 1, anchor: .bottom) }
            }
        }
    }

    private var connectionLogList: some View {
        let rows = filteredConnections
        return ScrollViewReader { proxy in
            ScrollView {
                if rows.isEmpty {
                    VStack(spacing: 6) {
                        Text(model.connectionLogs.isEmpty ? "No routing entries yet" : "No matching entries")
                            .foregroundStyle(.secondary)
                        if model.connectionLogs.isEmpty {
                            Text("Once connected, each connection handled by Orbit appears here as DIRECT, PROXY, or REJECT with its matched rule.")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .multilineTextAlignment(.center)
                        }
                    }
                    .frame(maxWidth: .infinity, minHeight: 180)
                    .padding(12)
                } else {
                    LazyVStack(alignment: .leading, spacing: 5) {
                        ForEach(rows) { entry in
                            HStack(alignment: .firstTextBaseline, spacing: 8) {
                                Text(entry.timeText)
                                    .font(.system(size: 10, design: .monospaced))
                                    .foregroundStyle(.secondary)
                                Text(entry.routeTag)
                                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                                    .foregroundStyle(connectionColor(entry.kind))
                                    .frame(width: 48)
                                    .padding(.horizontal, 4)
                                    .padding(.vertical, 1)
                                    .background(connectionColor(entry.kind).opacity(0.12), in: Capsule())
                                Text(entry.detailText)
                                    .font(.system(size: 11, design: .monospaced))
                                    .textSelection(.enabled)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                            }
                            .id(entry.id)
                        }
                    }
                    .padding(12)
                }
            }
            .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 8))
            .onAppear {
                if autoScroll, let last = rows.last { proxy.scrollTo(last.id, anchor: .bottom) }
            }
            .onChange(of: rows.last?.id) { _ in
                if autoScroll, let last = rows.last { proxy.scrollTo(last.id, anchor: .bottom) }
            }
            .onChange(of: autoScroll) { enabled in
                if enabled, let last = rows.last { proxy.scrollTo(last.id, anchor: .bottom) }
            }
        }
    }

    private func logColor(for line: String) -> Color {
        let lower = line.lowercased()
        if lower.contains("failed") || lower.contains("error") || line.contains("失败") || line.contains("错误") {
            return .red
        }
        if lower.contains("warn") || line.contains("警告") || line.contains("超时") {
            return .orange
        }
        return .primary
    }

    private func connectionColor(_ kind: ConnLogKind) -> Color {
        switch kind {
        case .direct: return .green
        case .proxy: return .blue
        case .reject: return .red
        }
    }
}

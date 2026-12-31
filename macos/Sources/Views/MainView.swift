import AppKit
import Combine
import Foundation
import Network
import Security
import SwiftUI
import UniformTypeIdentifiers


struct MainView: View {
    @EnvironmentObject private var model: AppModel
    @State private var selectedTab = "Dashboard"
    @State private var showAddSubscription = false
    @State private var newSubscriptionName = ""
    @State private var newSubscriptionURL = ""
    private let timer = Timer.publish(every: 2, on: .main, in: .common).autoconnect()

    private struct NavItem: Identifiable {
        let id: String
        let title: String
        let icon: String
    }

    private let navItems: [NavItem] = [
        NavItem(id: "Dashboard", title: "概览", icon: "gauge.with.dots.needle.33percent"),
        NavItem(id: "Nodes", title: "节点与地区", icon: "globe.asia.australia"),
        NavItem(id: "Rules", title: "分流规则", icon: "arrow.triangle.branch"),
        NavItem(id: "Logs", title: "日志", icon: "text.alignleft"),
        NavItem(id: "Settings", title: "设置", icon: "gearshape")
    ]

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 0) {
                sidebar
                Divider()
                Group {
                    switch selectedTab {
                    case "Nodes":
                        NodesRegionsView(showAddSubscription: $showAddSubscription)
                    case "Rules":
                        RulesView()
                    case "Logs":
                        LogsView()
                    case "Settings":
                        settingsPage
                    default:
                        DashboardView(onOpenNodes: { selectedTab = "Nodes" })
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            Divider()
            footer
        }
        .background(Color(nsColor: .windowBackgroundColor))
        .onReceive(timer) { _ in model.pollSession() }
        .sheet(isPresented: $model.showAbout) { aboutSheet }
        .sheet(isPresented: $model.sudoSheetVisible) { administratorSheet }
        .sheet(isPresented: $model.showDoctor) { doctorSheet }
        .sheet(isPresented: $showAddSubscription) { addSubscriptionSheet }
        .alert("Orbit", isPresented: Binding(
            get: { model.errorMessage != nil },
            set: { if !$0 { model.errorMessage = nil } }
        )) {
            Button("OK", role: .cancel) { model.errorMessage = nil }
        } message: {
            Text(model.errorMessage ?? "")
        }
    }

    private var sidebar: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 10) {
                Image(systemName: model.connected ? "checkmark.shield.fill" : "shield.lefthalf.filled")
                    .font(.system(size: 22, weight: .semibold))
                    .foregroundStyle(model.connected ? Color.green : Color.accentColor)
                VStack(alignment: .leading, spacing: 1) {
                    Text("Orbit")
                        .font(.system(size: 16, weight: .bold, design: .rounded))
                    Text(sidebarStatusText)
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(model.connected ? .green : .secondary)
                        .lineLimit(1)
                }
            }
            .padding(.horizontal, 8)
            .padding(.top, 6)
            .padding(.bottom, 8)

            ForEach(navItems) { item in
                Button {
                    selectedTab = item.id
                } label: {
                    Label(item.title, systemImage: item.icon)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.vertical, 8)
                        .padding(.horizontal, 10)
                        .background(selectedTab == item.id ? Color.accentColor.opacity(0.14) : .clear, in: RoundedRectangle(cornerRadius: 8))
                }
                .buttonStyle(.plain)
                .foregroundStyle(selectedTab == item.id ? Color.accentColor : Color.primary)
            }

            Spacer()

            Divider().padding(.vertical, 4)

            Button { model.runDoctor() } label: {
                Label("环境自检", systemImage: "stethoscope")
                    .font(.callout)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
            .padding(.horizontal, 10)
            .padding(.vertical, 4)

            Button { model.showAbout = true } label: {
                Label("关于 Orbit", systemImage: "info.circle")
                    .font(.callout)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
            .padding(.horizontal, 10)
            .padding(.bottom, 6)
        }
        .padding(14)
        .frame(width: 184)
        .background(Color(nsColor: .controlBackgroundColor).opacity(0.5))
    }

    private var sidebarStatusText: String {
        switch model.connectionPhase {
        case .connected:
            return "↓ \(AppModel.formatRate(model.downRate))"
        case .connecting:
            return "连接中…"
        case .cancelling:
            return "取消中…"
        case .disconnecting:
            return "断开中…"
        case .idle:
            return "未连接"
        }
    }

    private var doctorSheet: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 10) {
                Text("Self check").font(.headline)
                if model.doctorRunning { ProgressView().controlSize(.small) }
                Spacer()
                Button("Run again") { model.runDoctor() }
                    .disabled(model.doctorRunning)
                Button("Close") { model.showDoctor = false }
                    .keyboardShortcut(.defaultAction)
            }
            .padding(14)
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(model.doctorChecks) { check in
                        HStack(alignment: .top, spacing: 10) {
                            Image(systemName: doctorIcon(check.status))
                                .foregroundStyle(doctorColor(check.status))
                                .frame(width: 16)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(check.title)
                                    .font(.system(size: 12, weight: .semibold))
                                Text(check.detail)
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                                    .fixedSize(horizontal: false, vertical: true)
                                    .textSelection(.enabled)
                            }
                            Spacer(minLength: 0)
                        }
                        .padding(.vertical, 3)
                    }
                    if model.doctorChecks.isEmpty && !model.doctorRunning {
                        Text("No result yet.")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                }
                .padding(14)
            }
            Divider()
            HStack(spacing: 12) {
                Text(doctorSummary)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Spacer()
                Text("Read-only: this check never changes proxy, DNS or routes.")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
            .padding(12)
        }
        .frame(width: 560, height: 470)
    }

    private func doctorIcon(_ status: DoctorCheck.Status) -> String {
        switch status {
        case .ok: return "checkmark.circle.fill"
        case .warn: return "exclamationmark.triangle.fill"
        case .fail: return "xmark.octagon.fill"
        }
    }

    private func doctorColor(_ status: DoctorCheck.Status) -> Color {
        switch status {
        case .ok: return .green
        case .warn: return .orange
        case .fail: return .red
        }
    }

    private var doctorSummary: String {
        let fail = model.doctorChecks.filter { $0.status == .fail }.count
        let warn = model.doctorChecks.filter { $0.status == .warn }.count
        let ok = model.doctorChecks.filter { $0.status == .ok }.count
        return "\(ok) ok · \(warn) warning · \(fail) problem"
    }

    private var addSubscriptionSheet: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Add subscription").font(.headline)
            TextField("Name (optional)", text: $newSubscriptionName)
                .textFieldStyle(.roundedBorder)
            TextField("https://example.com/sub", text: $newSubscriptionURL)
                .textFieldStyle(.roundedBorder)
                .onSubmit { addNewSubscription() }
            Text("The nodes are fetched right away; the name defaults to the host.")
                .font(.caption2)
                .foregroundStyle(.secondary)
            HStack {
                Spacer()
                Button("Cancel") { showAddSubscription = false }
                    .keyboardShortcut(.cancelAction)
                Button("Add") { addNewSubscription() }
                    .keyboardShortcut(.defaultAction)
                    .disabled(newSubscriptionURL.trimmingCharacters(in: .whitespaces).isEmpty)
            }
        }
        .padding(18)
        .frame(width: 420)
    }

    private func addNewSubscription() {
        guard model.addSubscription(name: newSubscriptionName, url: newSubscriptionURL) else {
            // Silent failure left the sheet open with no explanation, which read
            // as "the button does nothing".
            model.errorMessage = "That is not a usable subscription link. Paste the http(s) address your provider gave you; sub:// and clash:// forms are converted automatically."
            return
        }
        showAddSubscription = false
        newSubscriptionName = ""
        newSubscriptionURL = ""
        if let sub = model.activeSubscription {
            model.loadNodes(in: sub, measure: false)
        }
    }

    private var settingsPage: some View {
        Form {
            Section("Network and DNS") {
                TextField("Custom DNS (comma separated)", text: $model.dnsOverride)
                    .disabled(model.connected || model.isBusy)
                Toggle("Share the proxy with LAN devices", isOn: $model.allowLan)
                    .disabled(model.connected || model.isBusy)
                Toggle("IPv6 endpoints (IPv6 tunnel)", isOn: $model.useIPv6)
                    .disabled(model.connected || model.isBusy)
                if model.dnsManaged {
                    Label("DNS is served by the tunnel; it goes back to your own resolvers on disconnect.", systemImage: "checkmark.shield")
                        .font(.caption).foregroundStyle(.secondary)
                }
                Text("Leave Custom DNS empty to use the routing preset default. LAN sharing binds the mixed port to all interfaces so other devices can point at this Mac's IP; macOS may ask whether to allow incoming connections. System proxy, TUN, tunnel DNS and periodic reconnect live on the Dashboard.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Subscriptions") {
                Picker("Refresh automatically", selection: $model.subscriptionAutoUpdateHours) {
                    Text("Off — manual only").tag(0)
                    Text("Every 6 hours").tag(6)
                    Text("Every 12 hours").tag(12)
                    Text("Every 24 hours").tag(24)
                }
                .disabled(model.subscriptions.isEmpty || model.isBusy)
                if let refreshedAt = model.lastSubscriptionRefreshAt {
                    Text("Last checked \(refreshedAt, style: .relative)")
                        .font(.caption).foregroundStyle(.secondary)
                } else {
                    Text("No full subscription refresh yet. The first enabled refresh runs when the interval is due.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                Text("Automatic refresh updates every saved provider while Orbit is open. If one provider is temporarily unavailable, its last known node list is kept.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Scanning") {
                TextField("Only these edge nodes (IATA, comma separated)", text: $model.nodeFilter)
                    .disabled(model.connected || model.isBusy)
                Toggle("Re-scan on every connect", isOn: $model.scanNow)
                    .disabled(model.connected || model.isBusy)
                HStack {
                    Button("Scan endpoints now") { model.scanEndpoints() }
                        .disabled(model.connected || model.isBusy)
                    Button("Register a fresh WARP account") { model.registerFreshAccount() }
                        .disabled(model.connected || model.isBusy)
                }
                Text("Filtered scans inspect matching edges without overwriting the full endpoint cache; region selection filters the cached endpoints directly at connect time. Registering a fresh account burns a new WARP registration.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Endpoints") {
                Picker("Pinned endpoint", selection: $model.pinnedEndpoint) {
                    Text("Auto (best of cache)").tag("")
                    ForEach(model.endpointOptions, id: \.self) { Text($0).tag($0) }
                }
                .disabled(model.connected || model.isBusy)
                HStack {
                    Button("Reload cached endpoints") { model.refreshEndpoints() }
                    if model.endpointOptions.isEmpty {
                        Text("No cached scan for this protocol yet").font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
            Section("Local port") {
                TextField("Local proxy port (HTTP + SOCKS)", value: $model.mixedPortPreference, format: .number)
                    .disabled(model.connected || model.isBusy)
                    .onChange(of: model.mixedPortPreference) { newValue in
                        if !(1...65535).contains(newValue) {
                            model.mixedPortPreference = newValue < 1 ? 1 : 65535
                        }
                    }
                Text("The core listens on 127.0.0.1:<port>; the macOS system proxy and any app you point at Orbit use the same port. Default 10808. Takes effect on the next connection, and a busy port is reported before the engine starts.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Configuration backup") {
                HStack {
                    Button("Import…") { model.importConfiguration() }
                        .disabled(model.connected || model.isBusy || model.nodesLoading || !model.testingNode.isEmpty)
                    Button("Export…") { model.exportConfiguration() }
                        .disabled(model.isBusy)
                }
                Text("Backs up subscriptions, WARP preferences, routing presets and custom rules as versioned JSON. Subscription URLs may contain access tokens; keep the file private. WARP account credentials, administrator password, logs and active sessions are never included. Import replaces preferences and requires a disconnected session.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Updates") {
                LabeledContent("Current version", value: "v\(appVersion)")
                Toggle("Automatically check for updates", isOn: $model.autoCheckUpdates)
                Toggle("Automatically download and install updates", isOn: $model.autoInstallUpdates)
                    .disabled(!model.autoCheckUpdates)
                if !model.updateStatus.isEmpty {
                    Text(model.updateStatus)
                        .font(.caption)
                        .foregroundStyle(model.updateError != nil ? .red : .secondary)
                }
                if let err = model.updateError {
                    Text(err)
                        .font(.caption)
                        .foregroundStyle(.red)
                }
                if model.updateInstalling {
                    ProgressView(value: model.updateProgress, total: 1.0)
                }
                HStack(spacing: 10) {
                    Button(model.updateChecking ? "Checking…" : "Check for updates") {
                        model.checkForUpdates()
                    }
                    .disabled(model.updateBusy)
                    if let rel = model.availableRelease, model.availableMacAsset != nil {
                        Button("Update to v\(rel.version)") {
                            model.installAvailableUpdate()
                        }
                        .buttonStyle(.borderedProminent)
                        .disabled(model.updateBusy)
                    }
                    Button("Releases page") {
                        model.openReleasesPage()
                    }
                    .buttonStyle(.link)
                }
                Text("Checks Liwen1234-cyber/orbit on GitHub Releases, verifies SHA-256 when SHA256SUMS.txt is published, replaces Orbit.app in place, and relaunches automatically.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Data and diagnostics") {
                LabeledContent("Data folder", value: model.dataDirectory)
                Button("Open data folder in Finder") { model.openDataFolder() }
                Button("Clear app log") { model.clearLogs() }
                LabeledContent("Administrator password", value: model.administratorPasswordStored ? "Saved in your login keychain" : "Not saved")
                if model.administratorPasswordStored {
                    Button("Forget saved administrator password") { model.forgetAdministratorPassword() }
                }
                Text("Asked once, then kept in the login keychain so connect and disconnect never prompt again. Only this signed app can read it; deleting the item here makes the next connection ask once more.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
        .padding(20)
        .disabled(model.isBusy)
    }

    private var footer: some View {
        HStack {
            Text("Local data stays on this Mac. VPN Gate relays are public volunteer servers.")
                .font(.caption).foregroundStyle(.secondary)
            Spacer()
            Button("Open data folder") { model.openDataFolder() }
                .buttonStyle(.link)
        }
        .padding(.horizontal, 20)
        .padding(.vertical, 10)
    }

    private var administratorSheet: some View {
        VStack(alignment: .leading, spacing: 14) {
            Label("Administrator password", systemImage: "lock.shield")
                .font(.headline)
            Text(model.sudoSheetReason)
                .font(.callout)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            SecureField("Password", text: $model.sudoPassword)
                .textFieldStyle(.roundedBorder)
                .onSubmit { model.submitAdministratorPassword() }
            if let error = model.sudoSheetError {
                Text(error).font(.caption).foregroundStyle(.red)
            }
            Text("Changing network settings needs root. This is the only time Orbit asks: the password is stored in your login keychain afterwards, so later connections and disconnects apply and restore the proxy silently. Use Forget saved administrator password in Settings to remove it.")
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            HStack {
                Spacer()
                Button("Cancel") { model.cancelAdministratorPassword() }
                    .keyboardShortcut(.cancelAction)
                Button("Allow") { model.submitAdministratorPassword() }
                    .keyboardShortcut(.defaultAction)
                    .buttonStyle(.borderedProminent)
            }
        }
        .padding(22)
        .frame(width: 440)
    }

    // The bundle version is the only version the app itself reliably knows; the
    // engine is built with the same number by build-macos-app.sh. Before this,
    // About showed no version at all, which made "which build am I running" —
    // the first question of every bug report — unanswerable from inside the app.
    private var appVersion: String {
        (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String) ?? "unknown"
    }

    private var aboutSheet: some View {
        VStack(alignment: .leading, spacing: 14) {
            Label("Orbit", systemImage: "shield.lefthalf.filled").font(.largeTitle.bold())
            Text("WARP desktop client for macOS")
            Text("This app uses the Orbit Go engine and mihomo. VPN Gate is a public volunteer relay network; do not send sensitive traffic through relays you do not trust.")
                .foregroundStyle(.secondary)
            Text("Version \(appVersion) · macOS universal app · CLI engine included")
                .font(.caption).foregroundStyle(.secondary)
            if !model.updateStatus.isEmpty {
                Text(model.updateStatus)
                    .font(.caption)
                    .foregroundStyle(model.updateError != nil ? .red : .secondary)
            }
            if model.updateInstalling {
                ProgressView(value: model.updateProgress, total: 1.0)
            }
            HStack {
                Button("Project on GitHub") {
                    NSWorkspace.shared.open(URL(string: AppUpdater.repoURL)!)
                }
                Button(model.updateChecking ? "Checking…" : "Check for updates") {
                    model.checkForUpdates()
                }
                .disabled(model.updateBusy)
                if let rel = model.availableRelease, model.availableMacAsset != nil {
                    Button("Update to v\(rel.version)") {
                        model.installAvailableUpdate()
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(model.updateBusy)
                }
                Spacer()
                Button("Close") { model.showAbout = false }.keyboardShortcut(.defaultAction)
            }
        }
        .padding(28)
        .frame(width: 480)
    }

    private func sectionTitle(_ title: String) -> some View {
        Text(title.uppercased()).font(.caption.weight(.semibold)).foregroundStyle(.secondary)
    }

    private func infoRow(_ label: String, _ value: String) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(label).font(.caption).foregroundStyle(.secondary)
            Spacer(minLength: 6)
            Text(value).font(.system(.caption, design: .monospaced)).lineLimit(1).truncationMode(.middle)
        }
    }
}

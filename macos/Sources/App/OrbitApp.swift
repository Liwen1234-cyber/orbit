import AppKit
import Combine
import Foundation
import Network
import Security
import SwiftUI
import UniformTypeIdentifiers

// Quitting used to leave everything behind: the detached core kept serving and
// the system proxy stayed pointed at it, so quit + reboot (or a later core exit)
// left the Mac without internet until Orbit was opened again. The delegate now
// undoes what this session changed before the process goes away, and defers
// termination until that cleanup has actually run.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard let model = AppModel.active, model.needsShutdownCleanup else { return .terminateNow }
        model.shutdownForTermination {
            sender.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }

    // Closing the window no longer ends the session: the app keeps running in
    // the menu bar where the state and the Connect/Disconnect toggle live.
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        MenuBarController.shared.install()
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        MenuBarController.shared.showWindow()
        return true
    }
}

// The menu bar item answers "is it on, through what, how fast" without bringing
// a window forward, which is what a proxy client is used for 99% of the time.
@MainActor
final class MenuBarController {
    static let shared = MenuBarController()

    private var item: NSStatusItem?
    private var timer: Timer?
    private var lastSignature = ""
    private let menu = NSMenu()
    private var headerItem: NSMenuItem?
    private var ratesItem: NSMenuItem?
    private var toggleItem: NSMenuItem?
    private var checkItem: NSMenuItem?
    private var regionMenuItems: [String: NSMenuItem] = [:]
    private var regionRootItem: NSMenuItem?

    func install() {
        guard item == nil else { return }
        let status = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        status.button?.image = NSImage(systemSymbolName: "shield.lefthalf.filled", accessibilityDescription: "Orbit")
        status.button?.imagePosition = .imageLeading
        status.menu = menu
        item = status
        rebuild(force: true)
        timer = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { _ in
            Task { @MainActor in MenuBarController.shared.rebuild(force: false) }
        }
    }

    func showWindow() {
        NSApp.activate(ignoringOtherApps: true)
        if let window = NSApp.windows.first(where: { $0.canBecomeMain }) {
            window.makeKeyAndOrderFront(nil)
        }
    }

    private func ensureMenuItems() {
        guard menu.items.isEmpty else { return }
        let header = NSMenuItem(title: "Not connected", action: nil, keyEquivalent: "")
        header.isEnabled = false
        menu.addItem(header)
        headerItem = header

        let rates = NSMenuItem(title: "", action: nil, keyEquivalent: "")
        rates.isEnabled = false
        rates.isHidden = true
        menu.addItem(rates)
        ratesItem = rates

        menu.addItem(.separator())

        let show = NSMenuItem(title: "Open Orbit", action: #selector(showWindowAction), keyEquivalent: "")
        show.target = self
        menu.addItem(show)

        let toggle = NSMenuItem(title: "Connect", action: #selector(toggleConnection), keyEquivalent: "")
        toggle.target = self
        menu.addItem(toggle)
        toggleItem = toggle

        let regionRoot = NSMenuItem(title: "出口地区（免订阅）", action: nil, keyEquivalent: "")
        let regionSubmenu = NSMenu()
        for region in BuiltinRegionOption.all {
            let entry = NSMenuItem(title: region.label, action: #selector(selectRegionAction(_:)), keyEquivalent: "")
            entry.target = self
            entry.representedObject = region.code
            regionSubmenu.addItem(entry)
            regionMenuItems[region.code] = entry
        }
        regionRoot.submenu = regionSubmenu
        menu.addItem(regionRoot)
        regionRootItem = regionRoot

        let check = NSMenuItem(title: "Check exit IP", action: #selector(checkExit), keyEquivalent: "")
        check.target = self
        menu.addItem(check)
        checkItem = check

        let doctor = NSMenuItem(title: "Self check…", action: #selector(runSelfCheck), keyEquivalent: "")
        doctor.target = self
        menu.addItem(doctor)

        menu.addItem(.separator())
        let quit = NSMenuItem(title: "Quit Orbit", action: #selector(quitApp), keyEquivalent: "q")
        quit.target = self
        menu.addItem(quit)
    }

    private func rebuild(force: Bool) {
        guard let model = AppModel.active else { return }
        let node = model.exitChannel == "subscription"
            ? (model.selectedNode.isEmpty ? "auto" : model.selectedNode)
            : model.baseProtocol.uppercased()
        let signature = [
            model.connected ? "1" : "0",
            model.isBusy ? "1" : "0",
            String(describing: model.connectionPhase),
            model.statusMessage,
            node,
            model.builtinRegion,
            model.connected ? AppModel.formatRate(model.upRate) : "",
            model.connected ? AppModel.formatRate(model.downRate) : "",
            model.connected ? AppModel.formatBytes(model.downTotal) : ""
        ].joined(separator: "|")
        guard force || signature != lastSignature else { return }
        lastSignature = signature

        item?.button?.image = NSImage(
            systemSymbolName: model.connected ? "shield.lefthalf.filled" : "shield.slash",
            accessibilityDescription: "Orbit"
        )
        item?.button?.title = model.connected
            ? " ↓\(AppModel.formatRate(model.downRate))"
            : ""

        ensureMenuItems()
        headerItem?.title = model.connected ? "Connected · \(node)" : (model.connectionPhase == .connecting ? "Connecting…" : "Not connected")
        ratesItem?.isHidden = !model.connected
        if model.connected {
            ratesItem?.title = "↑ \(AppModel.formatRate(model.upRate))   ↓ \(AppModel.formatRate(model.downRate))   ·   \(AppModel.formatBytes(model.downTotal)) total"
        }
        if model.connectionPhase == .connecting {
            toggleItem?.title = "Cancel connecting"
            toggleItem?.isEnabled = true
        } else {
            toggleItem?.title = model.connected ? "Disconnect" : "Connect"
            toggleItem?.isEnabled = !model.isBusy
        }
        checkItem?.isEnabled = model.connected
        regionRootItem?.isEnabled = !model.connected && !model.isBusy
        for (code, item) in regionMenuItems {
            item.state = model.builtinRegion.caseInsensitiveCompare(code) == .orderedSame ? .on : .off
            item.isEnabled = !model.connected && !model.isBusy
        }
    }

    @objc private func selectRegionAction(_ sender: NSMenuItem) {
        guard let model = AppModel.active, !model.connected, !model.isBusy,
              let code = sender.representedObject as? String else { return }
        model.exitChannel = "warp"
        model.builtinRegion = code
        rebuild(force: true)
    }

    @objc private func showWindowAction() { showWindow() }

    @objc private func toggleConnection() {
        guard let model = AppModel.active else { return }
        if model.connectionPhase == .connecting {
            model.cancelConnect()
        } else if model.connected {
            model.disconnect()
        } else {
            model.connect()
        }
    }

    @objc private func checkExit() {
        AppModel.active?.checkExitIP()
    }

    @objc private func runSelfCheck() {
        showWindow()
        AppModel.active?.runDoctor()
    }

    @objc private func quitApp() {
        NSApp.terminate(nil)
    }
}

@main
struct OrbitApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    @StateObject private var model = AppModel()

    var body: some Scene {
        WindowGroup {
            MainView()
                .environmentObject(model)
                .frame(minWidth: 820, minHeight: 610)
                .onAppear { model.start() }
        }
        .defaultSize(width: 940, height: 680)
        .commands {
            CommandGroup(replacing: .appInfo) {
                Button("About Orbit") { model.showAbout = true }
            }
        }
    }
}


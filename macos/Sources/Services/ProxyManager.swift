import AppKit
import Combine
import Foundation
import Network
import Security
import SwiftUI
import UniformTypeIdentifiers


struct ProxyOwner: Codable {
    let entries: [ProxyEntry]
    let port: Int
    // Original per-service bypass list, captured before Orbit extends it. Older
    // owner records have no such key, so it stays optional.
    let bypass: [String: [String]]?
    // Services whose PAC URL or auto-discovery Orbit switched off for the session.
    // Another VPN client (nthLink, a corporate profile) leaves these behind, and
    // a PAC URL wins over the manual proxy — refusing to connect then looks like
    // "connected but nothing goes through the tunnel", so they are taken over.
    let pacServices: [String]?
    let discoveryServices: [String]?
}

struct ProxyEntry: Codable {
    let service: String
    let kindIndex: Int
    let server: String
    let port: Int
}

struct ProxyConfig {
    let enabled: Bool
    let server: String
    let port: Int
    let authenticated: Bool

    var hasCustomSettings: Bool {
        if enabled || authenticated { return true }
        if server.isEmpty || server == "(null)" { return port > 0 }
        return !(server == "127.0.0.1" && port > 0)
    }
}

enum ProxyManager {
    private static let networksetup = "/usr/sbin/networksetup"
    private static let osascript = "/usr/bin/osascript"
    private static let sudo = "/usr/bin/sudo"
    private static let preferencesPlistPath = "/Library/Preferences/SystemConfiguration/preferences.plist"

    // Thread-safe in-memory cache of the validated sudo password so detached tasks
    // and the main actor never race on it.
    private static let passwordLock = NSLock()
    private static var _cachedPassword: String?

    private static var cachedPassword: String? {
        get {
            passwordLock.lock()
            defer { passwordLock.unlock() }
            return _cachedPassword
        }
        set {
            passwordLock.lock()
            _cachedPassword = newValue
            passwordLock.unlock()
        }
    }

    static func setPassword(_ password: String?) { cachedPassword = password }

    private static func isSudoAuthRejection(_ output: String) -> Bool {
        output.localizedCaseInsensitiveContains("incorrect password")
            || output.localizedCaseInsensitiveContains("sorry, try again")
            || output.localizedCaseInsensitiveContains("no password was provided")
            || output.localizedCaseInsensitiveContains("not in the sudoers")
            || output.localizedCaseInsensitiveContains("a password is required")
    }

    private static func handleRejectedPassword() {
        cachedPassword = nil
        KeychainPassword.delete()
        Task { @MainActor in
            AppModel.active?.administratorPasswordStored = false
        }
    }

    static var currentPassword: String? { cachedPassword }

    static func credentialIsValid() -> Bool {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: sudo)
        process.arguments = ["-n", "/usr/bin/true"]
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        guard (try? process.run()) != nil else { return false }
        process.waitUntilExit()
        return process.terminationStatus == 0
    }

    static func validatePassword(_ password: String) -> Bool {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: sudo)
        process.arguments = ["-S", "-p", "", "-v"]
        let input = Pipe()
        let output = Pipe()
        process.standardInput = input
        process.standardOutput = output
        process.standardError = output
        guard (try? process.run()) != nil else { return false }
        input.fileHandleForWriting.write(Data((password + "\n").utf8))
        try? input.fileHandleForWriting.close()
        _ = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        return process.terminationStatus == 0
    }

    private static func runWithSudoNonInteractive(_ script: String) -> (Int32, String) {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: sudo)
        process.arguments = ["-n", "/bin/sh", "-c", script]
        let output = Pipe()
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = output
        process.standardError = output
        guard (try? process.run()) != nil else { return (-1, "could not start sudo") }
        let data = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        return (process.terminationStatus, String(decoding: data, as: UTF8.self))
    }

    // Everything runs under a single sudo invocation: one prompt, and a mid-list
    // failure still leaves a shell that stops at the first error.
    private static func runWithSudo(_ script: String, password: String) -> (Int32, String) {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: sudo)
        process.arguments = ["-S", "-p", "", "/bin/sh", "-c", script]
        let input = Pipe()
        let output = Pipe()
        process.standardInput = input
        process.standardOutput = output
        process.standardError = output
        guard (try? process.run()) != nil else { return (-1, "could not start sudo") }
        input.fileHandleForWriting.write(Data((password + "\n").utf8))
        try? input.fileHandleForWriting.close()
        let data = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        return (process.terminationStatus, String(decoding: data, as: UTF8.self))
    }

    private static let ownerFile = "macos-system-proxy.json"
    private static let dnsOwnerFile = "dns-owner.json"
    private static let proxyKinds: [(getCommand: String, setCommand: String, stateCommand: String)] = [
        ("-getwebproxy", "-setwebproxy", "-setwebproxystate"),
        ("-getsecurewebproxy", "-setsecurewebproxy", "-setsecurewebproxystate"),
        ("-getsocksfirewallproxy", "-setsocksfirewallproxy", "-setsocksfirewallproxystate")
    ]

    private struct ServiceSnapshot {
        let name: String
        let interfaceType: String
        let interfaceSubType: String
        let proxies: [ProxyConfig] // [web, secureWeb, socks]
        let autoProxyEnabled: Bool
        let autodiscoveryEnabled: Bool
        let bypass: [String]
        let dnsServers: [String]

        // Distinguish real VPN interfaces from PPPoE broadband dial-up, which
        // uses Interface.Type == "PPP" with SubType == "PPPoE" on macOS.
        var isVirtualVPN: Bool {
            let t = interfaceType.uppercased()
            let sub = interfaceSubType.uppercased()
            if t == "VPN" || t == "IPSEC" { return true }
            if t == "PPP" {
                return sub == "L2TP" || sub == "PPTP" || sub == "IPSEC" || sub == "VPN"
            }
            return false
        }
    }

    // Reads all enabled macOS network services and their proxy/DNS configuration
    // in a single <1 ms in-process plist read instead of spawning dozens of
    // sequential `networksetup` subprocesses.
    private static func loadSystemConfigurationSnapshot() -> [ServiceSnapshot]? {
        guard let data = try? Data(contentsOf: URL(fileURLWithPath: preferencesPlistPath)),
              let root = try? PropertyListSerialization.propertyList(from: data, options: [], format: nil) as? [String: Any],
              let networkServices = root["NetworkServices"] as? [String: [String: Any]] else {
            return nil
        }

        var orderedIDs: [String] = []
        var activeSetServices: [String: [String: Any]] = [:]
        if let currentSetPath = root["CurrentSet"] as? String,
           let currentSetID = currentSetPath.split(separator: "/").last.map(String.init),
           let sets = root["Sets"] as? [String: [String: Any]],
           let currentSet = sets[currentSetID],
           let network = currentSet["Network"] as? [String: Any] {
            if let global = network["Global"] as? [String: Any],
               let ipv4 = global["IPv4"] as? [String: Any],
               let order = ipv4["ServiceOrder"] as? [String] {
                orderedIDs = order
            }
            if let setServices = network["Service"] as? [String: [String: Any]] {
                activeSetServices = setServices
            }
        }
        if orderedIDs.isEmpty {
            orderedIDs = Array(networkServices.keys)
        }

        func boolFlag(_ dict: [String: Any], _ key: String) -> Bool {
            if let n = dict[key] as? NSNumber { return n.intValue != 0 }
            if let b = dict[key] as? Bool { return b }
            return false
        }
        func intValue(_ dict: [String: Any], _ key: String) -> Int {
            if let n = dict[key] as? NSNumber { return n.intValue }
            if let s = dict[key] as? String { return Int(s) ?? 0 }
            return 0
        }
        func parseProxy(_ dict: [String: Any], enableKey: String, hostKey: String, portKey: String, userKey: String) -> ProxyConfig {
            let enabled = boolFlag(dict, enableKey)
            let server = (dict[hostKey] as? String) ?? ""
            let port = intValue(dict, portKey)
            let user = (dict[userKey] as? String) ?? ""
            return ProxyConfig(enabled: enabled, server: server, port: port, authenticated: !user.isEmpty)
        }

        var snapshots: [ServiceSnapshot] = []
        var seenNames = Set<String>()
        for serviceID in orderedIDs {
            guard let svc = networkServices[serviceID] else { continue }
            if svc["__INACTIVE__"] != nil { continue }
            if let setEntry = activeSetServices[serviceID], setEntry["__INACTIVE__"] != nil { continue }
            guard let name = svc["UserDefinedName"] as? String, !name.isEmpty else { continue }
            // Skip duplicate service names in the same set to avoid ambiguous networksetup calls.
            guard seenNames.insert(name).inserted else { continue }

            let iface = svc["Interface"] as? [String: Any] ?? [:]
            let ifaceType = (iface["Type"] as? String) ?? ""
            let ifaceSubType = (iface["SubType"] as? String) ?? ""
            let proxiesDict = svc["Proxies"] as? [String: Any] ?? [:]
            let dnsDict = svc["DNS"] as? [String: Any] ?? [:]
            // macOS marks disabled/inactive VPN services by placing __INACTIVE__
            // inside their Proxies and DNS sub-dictionaries rather than at the top level.
            if proxiesDict["__INACTIVE__"] != nil || dnsDict["__INACTIVE__"] != nil { continue }
            let web = parseProxy(proxiesDict, enableKey: "HTTPEnable", hostKey: "HTTPProxy", portKey: "HTTPPort", userKey: "HTTPUser")
            let secureWeb = parseProxy(proxiesDict, enableKey: "HTTPSEnable", hostKey: "HTTPSProxy", portKey: "HTTPSPort", userKey: "HTTPSUser")
            let socks = parseProxy(proxiesDict, enableKey: "SOCKSEnable", hostKey: "SOCKSProxy", portKey: "SOCKSPort", userKey: "SOCKSUser")
            let pac = boolFlag(proxiesDict, "ProxyAutoConfigEnable")
            let discovery = boolFlag(proxiesDict, "ProxyAutoDiscoveryEnable")
            let bypass = (proxiesDict["ExceptionsList"] as? [String]) ?? []
            let dns = (dnsDict["ServerAddresses"] as? [String]) ?? []

            snapshots.append(ServiceSnapshot(
                name: name,
                interfaceType: ifaceType,
                interfaceSubType: ifaceSubType,
                proxies: [web, secureWeb, socks],
                autoProxyEnabled: pac,
                autodiscoveryEnabled: discovery,
                bypass: bypass,
                dnsServers: dns
            ))
        }
        return snapshots
    }

    // Prefer physical/regular network services (Wi-Fi, Ethernet, Thunderbolt) over
    // virtual VPN services (e.g. Tailscale, nthLink) so leftover settings on another
    // VPN interface never slow down or block Orbit's system proxy setup.
    private static func targetSnapshots() throws -> [ServiceSnapshot] {
        if let all = loadSystemConfigurationSnapshot(), !all.isEmpty {
            let nonVPN = all.filter { !$0.isVirtualVPN }
            return nonVPN.isEmpty ? all : nonVPN
        }
        // Fallback if preferences.plist is unreadable.
        let services = try allEnabledServices()
        return try services.map { service in
            let configs = try proxyKinds.map { try proxyConfig(service: service, get: $0.getCommand) }
            let pac = (try? autoProxyIsEnabled(service: service)) ?? false
            let disc = (try? proxyAutodiscoveryIsEnabled(service: service)) ?? false
            let bypass = (try? proxyBypass(service: service)) ?? []
            let dns = (try? dnsServers(service: service)) ?? []
            return ServiceSnapshot(
                name: service,
                interfaceType: "",
                interfaceSubType: "",
                proxies: configs,
                autoProxyEnabled: pac,
                autodiscoveryEnabled: disc,
                bypass: bypass,
                dnsServers: dns
            )
        }
    }

    static func hasOwnerFile(supportURL: URL) -> Bool {
        FileManager.default.fileExists(atPath: supportURL.appendingPathComponent(ownerFile).path)
    }

    static func dnsOwned(supportURL: URL) -> Bool {
        FileManager.default.fileExists(atPath: supportURL.appendingPathComponent(dnsOwnerFile).path)
    }

    // Atomic connect-time network configuration: applies system proxy and (optionally)
    // host DNS takeover in ONE sudo transaction instead of dozens of sequential
    // networksetup reads and two separate sudo invocations.
    static func enableSessionNetwork(port: Int, enableDNS: Bool, supportURL: URL) throws {
        guard port > 0 && port < 65536 else { throw AppError.proxy("Invalid local proxy port.") }
        if hasOwnerFile(supportURL: supportURL) || dnsOwned(supportURL: supportURL) {
            try restoreSessionNetwork(supportURL: supportURL, dnsRelayPID: nil)
        }
        let services = try targetSnapshots()
        guard !services.isEmpty else { throw AppError.proxy("No enabled macOS network services were found.") }

        var previousEntries: [ProxyEntry] = []
        var previousBypass: [String: [String]] = [:]
        var pacServices: [String] = []
        var discoveryServices: [String] = []
        var previousDNS: [String: [String]] = [:]

        for svc in services {
            for (index, config) in svc.proxies.enumerated() {
                if config.enabled || config.hasCustomSettings {
                    let isLocal = config.server == "127.0.0.1" || config.server.lowercased() == "localhost"
                    guard isLocal, config.enabled, (1...65535).contains(config.port) else {
                        throw AppError.proxy("The \(svc.name) service already has proxy settings (\(config.server):\(config.port)). Orbit left them untouched. Turn them off or disable “Use macOS system proxy” and connect with your own proxy configuration.")
                    }
                }
                previousEntries.append(ProxyEntry(
                    service: svc.name,
                    kindIndex: index,
                    server: (config.server.isEmpty || config.server == "(null)") ? "" : config.server,
                    port: config.port
                ))
            }
            if svc.autoProxyEnabled { pacServices.append(svc.name) }
            if svc.autodiscoveryEnabled { discoveryServices.append(svc.name) }
            previousBypass[svc.name] = svc.bypass
            if enableDNS {
                previousDNS[svc.name] = svc.dnsServers
            }
        }

        let owner = ProxyOwner(
            entries: previousEntries,
            port: port,
            bypass: previousBypass,
            pacServices: pacServices,
            discoveryServices: discoveryServices
        )
        let ownerURL = supportURL.appendingPathComponent(ownerFile)
        try JSONEncoder().encode(owner).write(to: ownerURL, options: .atomic)
        try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: ownerURL.path)

        if enableDNS {
            let dnsOwner = DNSOwner(servers: previousDNS)
            let dnsURL = supportURL.appendingPathComponent(dnsOwnerFile)
            try JSONEncoder().encode(dnsOwner).write(to: dnsURL, options: .atomic)
            try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: dnsURL.path)
        }

        var lines: [String] = []
        for svc in services {
            // -setwebproxy / -setsecurewebproxy / -setsocksfirewallproxy already
            // enable the proxy on macOS; omitting redundant -set*proxystate on
            // cuts SCPreferences commits nearly in half.
            for kind in proxyKinds {
                lines.append(networksetupLine([kind.setCommand, svc.name, "127.0.0.1", String(port)]))
            }
            let merged = mergedBypass(previousBypass[svc.name] ?? [])
            lines.append(networksetupLine(["-setproxybypassdomains", svc.name] + merged))
            if pacServices.contains(svc.name) {
                lines.append(networksetupLine(["-setautoproxystate", svc.name, "off"]))
            }
            if discoveryServices.contains(svc.name) {
                lines.append(networksetupLine(["-setproxyautodiscovery", svc.name, "off"]))
            }
            if enableDNS {
                lines.append(networksetupLine(["-setdnsservers", svc.name, "127.0.0.1"]))
            }
        }
        if enableDNS {
            lines += flushLines()
        }

        do {
            try runPrivilegedRaw(lines, prompt: "Orbit needs permission to configure the macOS network settings for this connection.")
        } catch {
            try? restoreSessionNetwork(supportURL: supportURL, dnsRelayPID: nil)
            throw error
        }
    }

    // Atomic disconnect-time network cleanup: restores owned proxies, restores owned
    // DNS servers, flushes the DNS cache, and stops the root DNS relay in ONE sudo
    // invocation and with ONE <1 ms plist read instead of dozens of subprocesses.
    static func restoreSessionNetwork(supportURL: URL, dnsRelayPID: Int32?, cliURL: URL? = nil) throws {
        let proxyOwnerURL = supportURL.appendingPathComponent(ownerFile)
        let dnsOwnerURL = supportURL.appendingPathComponent(dnsOwnerFile)
        let hasProxy = FileManager.default.fileExists(atPath: proxyOwnerURL.path)
        let hasDNS = FileManager.default.fileExists(atPath: dnsOwnerURL.path)
        let relayToKill = (dnsRelayPID ?? 0) > 1 ? dnsRelayPID : nil

        guard hasProxy || hasDNS || relayToKill != nil else { return }

        var lines: [String] = []

        if hasProxy {
            let data = try Data(contentsOf: proxyOwnerURL)
            let owner = try JSONDecoder().decode(ProxyOwner.self, from: data)
            guard !owner.entries.isEmpty, (1..<65536).contains(owner.port),
                  owner.entries.allSatisfy({ proxyKinds.indices.contains($0.kindIndex) && (0...65535).contains($0.port) }) else {
                throw AppError.proxy("The saved Orbit proxy-ownership record is invalid; refusing to stop the tunnel until network settings can be reviewed.")
            }

            let snapshotByName: [String: ServiceSnapshot]? = loadSystemConfigurationSnapshot().map { list in
                Dictionary(uniqueKeysWithValues: list.map { ($0.name, $0) })
            }

            var releasedServices: [String] = []
            for entry in owner.entries {
                let kind = proxyKinds[entry.kindIndex]
                func owns(_ cfg: ProxyConfig) -> Bool {
                    cfg.enabled && cfg.server == "127.0.0.1" && cfg.port == owner.port
                }
                var stillOwned = false
                if let snap = snapshotByName?[entry.service],
                   snap.proxies.indices.contains(entry.kindIndex),
                   owns(snap.proxies[entry.kindIndex]) {
                    stillOwned = true
                } else if let live = try? proxyConfig(service: entry.service, get: kind.getCommand),
                          owns(live) {
                    // Fallback to live networksetup query in case preferences.plist
                    // has not flushed to disk yet right after enableSessionNetwork.
                    stillOwned = true
                }
                guard stillOwned else { continue }
                if !entry.server.isEmpty, entry.port > 0 {
                    lines.append(networksetupLine([kind.setCommand, entry.service, entry.server, String(entry.port)]))
                }
                lines.append(networksetupLine([kind.stateCommand, entry.service, "off"]))
                if !releasedServices.contains(entry.service) { releasedServices.append(entry.service) }
            }
            for service in releasedServices {
                if let original = owner.bypass?[service] {
                    lines.append(networksetupLine(["-setproxybypassdomains", service] + (original.isEmpty ? [""] : original)))
                }
                if owner.pacServices?.contains(service) == true {
                    lines.append(networksetupLine(["-setautoproxystate", service, "on"]))
                }
                if owner.discoveryServices?.contains(service) == true {
                    lines.append(networksetupLine(["-setproxyautodiscovery", service, "on"]))
                }
            }
        }

        if hasDNS {
            guard let owner = try? JSONDecoder().decode(DNSOwner.self, from: Data(contentsOf: dnsOwnerURL)) else {
                throw AppError.proxy("The saved Orbit DNS record is unreadable; network settings may need to be reviewed by hand.")
            }
            for (service, servers) in owner.servers {
                let args = ["-setdnsservers", service] + (servers.isEmpty ? ["Empty"] : servers)
                lines.append(networksetupLine(args))
            }
            lines += flushLines()
        }

        if let pid = relayToKill {
            lines.append("(/bin/kill \(pid) 2>/dev/null || true)")
        }
        // Killing the sudo wrapper PID does not always terminate its child
        // `orbit dnsfwd` process; also sweep by exact CLI path whenever DNS
        // or the relay is being torn down.
        if (hasDNS || relayToKill != nil), let cliURL {
            let pattern = shellQuote(cliURL.path + " dnsfwd")
            lines.append("(/usr/bin/pkill -f \(pattern) 2>/dev/null || true)")
        }

        if !lines.isEmpty {
            try runPrivilegedRaw(lines, prompt: "Orbit needs permission to restore the macOS network settings it changed.")
        }
        if hasProxy { try? FileManager.default.removeItem(at: proxyOwnerURL) }
        if hasDNS { try? FileManager.default.removeItem(at: dnsOwnerURL) }
    }

    // Returns true when state.json claimed the tunnel was active but its exact
    // core PID no longer owns the expected localhost listener. The caller then
    // asks the Go CLI to clear its stale session record as well.
    static func recoverIfSessionIsGone(stateURL: URL, supportURL: URL, cliURL: URL) throws -> Bool {
        if let data = try? Data(contentsOf: stateURL),
           let state = try? JSONDecoder().decode(SessionState.self, from: data),
           state.connected == true {
            let listenerIsAlive: Bool
            if let pid = state.corePID, pid > 0,
               let port = state.mixedPort, (1..<65536).contains(port) {
                listenerIsAlive = coreOwnsListener(pid: pid, port: port, supportURL: supportURL)
            } else {
                listenerIsAlive = false
            }
            if listenerIsAlive || healthGuardIsAlive(supportURL: supportURL, cliURL: cliURL) {
                return false
            }
            // The recorded session is dead: repair DNS and proxy settings in one batch.
            killStaleDNSRelay(cli: cliURL, supportURL: supportURL)
            try restoreSessionNetwork(supportURL: supportURL, dnsRelayPID: nil)
            return true
        }
        // Always reap any stray root dnsfwd even if dns-owner.json was never written
        // (e.g. a crash between startDNSRelay and enableSessionNetwork).
        killStaleDNSRelay(cli: cliURL, supportURL: supportURL)
        try restoreSessionNetwork(supportURL: supportURL, dnsRelayPID: nil)
        return false
    }

    static func healthGuardIsAlive(supportURL: URL, cliURL: URL) -> Bool {
        let ownerURL = supportURL.appendingPathComponent("health-owner")
        guard let rawPID = try? String(contentsOf: ownerURL, encoding: .utf8),
              let pid = Int(rawPID.trimmingCharacters(in: .whitespacesAndNewlines)), pid > 0 else {
            return false
        }
        let expectedCLI = cliURL.resolvingSymlinksInPath().standardizedFileURL.path
        return processHasImage(pid: pid, expectedPath: expectedCLI)
    }

    static func coreOwnsListener(pid: Int, port: Int, supportURL: URL) -> Bool {
        let expectedCore = supportURL
            .appendingPathComponent("core", isDirectory: true)
            .appendingPathComponent("mihomo", isDirectory: false)
            .resolvingSymlinksInPath()
            .standardizedFileURL.path
        guard processHasImage(pid: pid, expectedPath: expectedCore) else { return false }
        return isLoopbackTCPListening(port: port)
    }

    private static func isLoopbackTCPListening(port: Int) -> Bool {
        guard (1...65535).contains(port) else { return false }
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { return false }
        defer { close(fd) }

        var noSigPipe: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))

        let flags = fcntl(fd, F_GETFL, 0)
        if flags >= 0 {
            _ = fcntl(fd, F_SETFL, flags | O_NONBLOCK)
        }

        var address = sockaddr_in()
        address.sin_family = sa_family_t(AF_INET)
        address.sin_port = in_port_t(UInt16(port).bigEndian)
        address.sin_addr.s_addr = inet_addr("127.0.0.1")

        let result = withUnsafePointer(to: &address) { pointer in
            pointer.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                connect(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        if result == 0 { return true }
        guard errno == EINPROGRESS else { return false }

        var pfd = pollfd(fd: fd, events: Int16(POLLOUT), revents: 0)
        let ready = Darwin.poll(&pfd, 1, 200)
        guard ready > 0 else { return false }
        var soError: Int32 = 0
        var len = socklen_t(MemoryLayout<Int32>.size)
        getsockopt(fd, SOL_SOCKET, SO_ERROR, &soError, &len)
        return soError == 0
    }

    private static func processHasImage(pid: Int, expectedPath: String) -> Bool {
        guard pid > 0 else { return false }
        // EPERM means the process exists and is owned by root (e.g. TUN mode),
        // whereas ESRCH means the PID is gone.
        if kill(pid_t(pid), 0) != 0 && errno != EPERM {
            return false
        }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/bin/ps")
        process.arguments = ["-p", String(pid), "-o", "comm="]
        let output = Pipe()
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        do {
            try process.run()
            let data = output.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()
            guard process.terminationStatus == 0 else { return false }
            let comm = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            guard !comm.isEmpty else { return false }
            let actual = URL(fileURLWithPath: comm).resolvingSymlinksInPath().standardizedFileURL.path
            let expected = URL(fileURLWithPath: expectedPath).resolvingSymlinksInPath().standardizedFileURL.path
            return actual == expected
        } catch {
            return false
        }
    }

    private static func allEnabledServices() throws -> [String] {
        let output = try runNetworksetup(["-listallnetworkservices"])
        return output.split(whereSeparator: \.isNewline).dropFirst().compactMap { raw in
            let line = String(raw).trimmingCharacters(in: .whitespacesAndNewlines)
            guard !line.isEmpty, !line.hasPrefix("*") else { return nil }
            return line
        }
    }

    // Read-only view for the self-check panel: what each network service is
    // pointing at right now, without touching anything.
    struct ProxyDiag {
        var service: String
        var enabled: Bool
        var server: String
        var port: Int
        var dns: [String]
    }

    static func diagnosticSnapshot() -> [ProxyDiag] {
        if let snapshots = loadSystemConfigurationSnapshot(), !snapshots.isEmpty {
            let nonVPN = snapshots.filter { !$0.isVirtualVPN }
            let chosen = nonVPN.isEmpty ? snapshots : nonVPN
            return chosen.map { snap in
                let web = snap.proxies.first
                return ProxyDiag(
                    service: snap.name,
                    enabled: web?.enabled ?? false,
                    server: web?.server ?? "",
                    port: web?.port ?? 0,
                    dns: snap.dnsServers
                )
            }
        }
        guard let services = try? allEnabledServices() else { return [] }
        return services.map { service in
            let config = try? proxyConfig(service: service, get: "-getwebproxy")
            return ProxyDiag(
                service: service,
                enabled: config?.enabled ?? false,
                server: config?.server ?? "",
                port: config?.port ?? 0,
                dns: (try? dnsServers(service: service)) ?? []
            )
        }
    }

    private static func proxyConfig(service: String, get: String) throws -> ProxyConfig {
        let output = try runNetworksetup([get, service])
        var values: [String: String] = [:]
        for line in output.split(whereSeparator: \.isNewline) {
            guard let colon = line.firstIndex(of: ":") else { continue }
            let key = line[..<colon].trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            let value = line[line.index(after: colon)...].trimmingCharacters(in: .whitespacesAndNewlines)
            values[key] = value
        }
        return ProxyConfig(
            enabled: values["enabled"]?.lowercased() == "yes",
            server: values["server"] ?? "",
            port: Int(values["port"] ?? "0") ?? 0,
            authenticated: values["authenticated proxy enabled"] == "1"
        )
    }

    private static func autoProxyIsEnabled(service: String) throws -> Bool {
        let output = try runNetworksetup(["-getautoproxyurl", service])
        return output.split(whereSeparator: \.isNewline).contains {
            $0.lowercased().contains("enabled: yes")
        }
    }

    private static func proxyAutodiscoveryIsEnabled(service: String) throws -> Bool {
        let output = try runNetworksetup(["-getproxyautodiscovery", service])
        return output.split(whereSeparator: \.isNewline).contains {
            $0.lowercased().contains("enabled: yes")
        }
    }

    private static func proxyBypass(service: String) throws -> [String] {
        let output = try runNetworksetup(["-getproxybypassdomains", service])
        var domains: [String] = []
        for raw in output.split(whereSeparator: \.isNewline) {
            let line = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !line.isEmpty else { continue }
            let lower = line.lowercased()
            if lower.contains("aren't any") || lower.contains("are not any") { continue }
            if lower.contains("bypass domains set on") { continue }
            domains.append(line)
        }
        return domains
    }

    private static let defaultBypass = [
        "localhost", "127.0.0.1", "::1", "*.local",
        "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10"
    ]

    private static func mergedBypass(_ original: [String]) -> [String] {
        var seen = Set(original.map { $0.lowercased() })
        var merged = original
        for domain in defaultBypass where !seen.contains(domain.lowercased()) {
            merged.append(domain)
            seen.insert(domain.lowercased())
        }
        return merged
    }

    private static func networksetupLine(_ arguments: [String]) -> String {
        ([networksetup] + arguments).map(shellQuote).joined(separator: " ")
    }

    private static func runNetworksetup(_ arguments: [String]) throws -> String {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: networksetup)
        process.arguments = arguments
        let pipe = Pipe()
        process.standardOutput = pipe
        process.standardError = pipe
        try process.run()
        let output = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        let text = String(decoding: output, as: UTF8.self)
        guard process.terminationStatus == 0 else {
            throw AppError.proxy(text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? "networksetup failed." : text)
        }
        return text
    }

    // MARK: - Host DNS

    private struct DNSOwner: Codable {
        let servers: [String: [String]]
    }

    // Root runs only this relay: the core keeps running as the user, so state,
    // cache and logs stay writable by the app. Output is redirected to a bounded
    // log file (never an unread Pipe, which would fill its 64 KB buffer and block
    // the relay indefinitely).
    static func startDNSRelay(cli: URL, supportURL: URL) throws -> Process {
        let warmTimestamp = credentialIsValid()
        let password = cachedPassword
        guard warmTimestamp || password != nil else {
            throw AppError.proxy("The administrator password is needed to bind the resolver on port 53.")
        }
        let logURL = supportURL.appendingPathComponent("dnsfwd.log")
        FileManager.default.createFile(atPath: logURL.path, contents: nil, attributes: [.posixPermissions: 0o600])
        let logHandle = try? FileHandle(forWritingTo: logURL)
        defer { try? logHandle?.close() }

        let process = Process()
        process.executableURL = URL(fileURLWithPath: sudo)
        let relayArgs = [cli.path, "dnsfwd", "-listen", "127.0.0.1:53", "-upstream", "127.0.0.1:1053"]
        let usedPassword: Bool
        if warmTimestamp {
            usedPassword = false
            process.arguments = ["-n"] + relayArgs
            process.standardInput = FileHandle.nullDevice
            process.standardOutput = logHandle ?? FileHandle.nullDevice
            process.standardError = logHandle ?? FileHandle.nullDevice
            try process.run()
        } else if let password {
            usedPassword = true
            process.arguments = ["-S", "-p", ""] + relayArgs
            let stdinPipe = Pipe()
            process.standardInput = stdinPipe
            process.standardOutput = logHandle ?? FileHandle.nullDevice
            process.standardError = logHandle ?? FileHandle.nullDevice
            try process.run()
            stdinPipe.fileHandleForWriting.write(Data((password + "\n").utf8))
            try? stdinPipe.fileHandleForWriting.close()
        } else {
            throw AppError.proxy("The administrator password is needed to bind the resolver on port 53.")
        }

        // Poll briefly for port 53 to come up or for sudo/dnsfwd to fail early,
        // instead of unconditionally sleeping a full second on every connect.
        for _ in 0..<20 {
            if !process.isRunning { break }
            if isLoopbackTCPListening(port: 53) { break }
            Thread.sleep(forTimeInterval: 0.025)
        }
        guard process.isRunning else {
            let text = ((try? String(contentsOf: logURL, encoding: .utf8)) ?? "")
                .trimmingCharacters(in: .whitespacesAndNewlines)
            if usedPassword && isSudoAuthRejection(text) {
                handleRejectedPassword()
                throw AppError.proxy("The administrator password was not accepted. Connect again and re-enter it.")
            }
            throw AppError.proxy(text.isEmpty ? "The DNS relay did not start." : text)
        }
        return process
    }

    static func stopDNSRelay(_ process: Process?) {
        guard let process, process.isRunning else { return }
        if process.processIdentifier > 1 {
            let pidArg = String(process.processIdentifier)
            if credentialIsValid() {
                let killer = Process()
                killer.executableURL = URL(fileURLWithPath: sudo)
                killer.arguments = ["-n", "/bin/kill", pidArg]
                killer.standardInput = FileHandle.nullDevice
                killer.standardOutput = FileHandle.nullDevice
                killer.standardError = FileHandle.nullDevice
                if (try? killer.run()) != nil {
                    killer.waitUntilExit()
                }
            } else if let password = cachedPassword {
                let killer = Process()
                killer.executableURL = URL(fileURLWithPath: sudo)
                killer.arguments = ["-S", "-p", "", "/bin/kill", pidArg]
                let inPipe = Pipe()
                let errPipe = Pipe()
                killer.standardInput = inPipe
                killer.standardOutput = FileHandle.nullDevice
                killer.standardError = errPipe
                if (try? killer.run()) != nil {
                    inPipe.fileHandleForWriting.write(Data((password + "\n").utf8))
                    try? inPipe.fileHandleForWriting.close()
                    let errData = errPipe.fileHandleForReading.readDataToEndOfFile()
                    killer.waitUntilExit()
                    if killer.terminationStatus != 0 {
                        let text = String(decoding: errData, as: UTF8.self)
                        if isSudoAuthRejection(text) { handleRejectedPassword() }
                    }
                }
            }
        }
        if process.isRunning {
            process.terminate()
            for _ in 0..<10 {
                if !process.isRunning { break }
                Thread.sleep(forTimeInterval: 0.02)
            }
        }
    }

    static func killStaleDNSRelay(cli: URL, supportURL: URL) {
        let pattern = cli.path + " dnsfwd"
        if credentialIsValid() {
            let killer = Process()
            killer.executableURL = URL(fileURLWithPath: sudo)
            killer.arguments = ["-n", "/usr/bin/pkill", "-f", pattern]
            killer.standardInput = FileHandle.nullDevice
            killer.standardOutput = FileHandle.nullDevice
            killer.standardError = FileHandle.nullDevice
            if (try? killer.run()) != nil {
                killer.waitUntilExit()
            }
            return
        }
        if let password = cachedPassword {
            let killer = Process()
            killer.executableURL = URL(fileURLWithPath: sudo)
            killer.arguments = ["-S", "-p", "", "/usr/bin/pkill", "-f", pattern]
            let inPipe = Pipe()
            let errPipe = Pipe()
            killer.standardInput = inPipe
            killer.standardOutput = FileHandle.nullDevice
            killer.standardError = errPipe
            guard (try? killer.run()) != nil else { return }
            inPipe.fileHandleForWriting.write(Data((password + "\n").utf8))
            try? inPipe.fileHandleForWriting.close()
            let errData = errPipe.fileHandleForReading.readDataToEndOfFile()
            killer.waitUntilExit()
            if killer.terminationStatus != 0 {
                let text = String(decoding: errData, as: UTF8.self)
                if isSudoAuthRejection(text) { handleRejectedPassword() }
            }
        }
    }

    private static func flushLines() -> [String] {
        ["dscacheutil -flushcache", "killall -HUP mDNSResponder"]
    }

    private static func dnsServers(service: String) throws -> [String] {
        let output = try runNetworksetup(["-getdnsservers", service])
        return output
            .split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { line in
                guard let first = line.first else { return false }
                return first.isHexDigit
            }
    }

    private static func runPrivilegedRaw(_ lines: [String], prompt: String) throws {
        let script = lines.joined(separator: " && ")

        if credentialIsValid() {
            let (status, output) = runWithSudoNonInteractive(script)
            if status == 0 { return }
            let text = output.trimmingCharacters(in: .whitespacesAndNewlines)
            if !isSudoAuthRejection(text) {
                throw AppError.proxy(text.isEmpty ? "networksetup failed." : text)
            }
        }

        if let password = cachedPassword {
            let (status, output) = runWithSudo(script, password: password)
            if status == 0 { return }
            let text = output.trimmingCharacters(in: .whitespacesAndNewlines)
            if isSudoAuthRejection(text) {
                handleRejectedPassword()
                throw AppError.proxy("The administrator password was not accepted. Connect again and re-enter it.")
            }
            throw AppError.proxy(text.isEmpty ? "networksetup failed." : text)
        }

        let escapedShell = script
            .replacingOccurrences(of: "\\", with: "\\\\")
            .replacingOccurrences(of: "\"", with: "\\\"")
        let escapedPrompt = prompt
            .replacingOccurrences(of: "\\", with: "\\\\")
            .replacingOccurrences(of: "\"", with: "\\\"")
        let appleScript = "do shell script \"\(escapedShell)\" with administrator privileges with prompt \"\(escapedPrompt)\""
        let process = Process()
        process.executableURL = URL(fileURLWithPath: osascript)
        process.arguments = ["-e", appleScript]
        let pipe = Pipe()
        process.standardOutput = pipe
        process.standardError = pipe
        try process.run()
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        let text = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
        guard process.terminationStatus == 0 else {
            throw AppError.proxy(text.isEmpty ? "macOS authorization was cancelled or networksetup failed." : text)
        }
    }

    private static func shellQuote(_ value: String) -> String {
        "'" + value.replacingOccurrences(of: "'", with: "'\\''") + "'"
    }
}


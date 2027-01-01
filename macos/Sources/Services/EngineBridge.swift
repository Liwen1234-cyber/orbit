import Foundation

// EngineBridge is the single typed bridge from the macOS SwiftUI frontend to
// Orbit's unified Go engine (`orbit engine <action>`). Business logic that is
// identical across Windows, macOS, and Linux (release discovery, mirror
// fallback, SHA-256 verification, mihomo connection-log parsing, Clash/v2rayN
// rule batch import, and configuration backup validation) lives once in Go and
// is called here over JSON.
enum EngineBridgeError: LocalizedError {
    case engineMissing(String)
    case processFailed(String)
    case decodeFailed(String)

    var errorDescription: String? {
        switch self {
        case .engineMissing(let path):
            return "Orbit engine binary not found at \(path)"
        case .processFailed(let msg):
            return msg
        case .decodeFailed(let msg):
            return "Failed to decode engine response: \(msg)"
        }
    }
}

enum EngineBridge {
    static var engineURL: URL {
        if let configured = ProcessInfo.processInfo.environment["XEHN_CLI_PATH"], !configured.isEmpty {
            return URL(fileURLWithPath: configured)
        }
        return Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/orbit")
    }

    private struct EngineErrorEnvelope: Decodable {
        let error: String?
    }

    static func runSync(arguments: [String], stdinData: Data? = nil, appDir: URL? = nil) throws -> Data {
        let bin = engineURL
        guard FileManager.default.isExecutableFile(atPath: bin.path) else {
            throw EngineBridgeError.engineMissing(bin.path)
        }
        let process = Process()
        process.executableURL = bin
        process.arguments = ["engine"] + arguments
        if let appDir {
            var env = ProcessInfo.processInfo.environment
            env["ORBIT_APP_DIR"] = appDir.path
            process.environment = env
        }
        let outPipe = Pipe()
        let errPipe = Pipe()
        process.standardOutput = outPipe
        process.standardError = errPipe
        if let stdinData {
            let inPipe = Pipe()
            process.standardInput = inPipe
            try process.run()
            inPipe.fileHandleForWriting.write(stdinData)
            try? inPipe.fileHandleForWriting.close()
        } else {
            process.standardInput = FileHandle.nullDevice
            try process.run()
        }
        let stdout = outPipe.fileHandleForReading.readDataToEndOfFile()
        let stderr = errPipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else {
            if let env = try? JSONDecoder().decode(EngineErrorEnvelope.self, from: stderr),
               let msg = env.error, !msg.isEmpty {
                throw EngineBridgeError.processFailed(msg)
            }
            let rawErr = String(decoding: stderr, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            throw EngineBridgeError.processFailed(rawErr.isEmpty ? "engine exited with code \(process.terminationStatus)" : rawErr)
        }
        return stdout
    }

    static func runAsync(arguments: [String], stdinData: Data? = nil) async throws -> Data {
        try await Task.detached(priority: .userInitiated) {
            try runSync(arguments: arguments, stdinData: stdinData)
        }.value
    }

    // MARK: - Unified Update Engine (`internal/updater`)

    struct UpdateCheckResponse: Decodable {
        let status: String
        let currentVersion: String
        let latestVersion: String?
        let release: GitHubRelease?
        let asset: ReleaseAsset?
        let sha256URL: String?
        let error: String?

        enum CodingKeys: String, CodingKey {
            case status
            case currentVersion = "current_version"
            case latestVersion = "latest_version"
            case release
            case asset
            case sha256URL = "sha256_url"
            case error
        }
    }

    struct UpdateDownloadResponse: Decodable {
        let path: String
        let size: Int64
        let sha256: String
        let verified: Bool
        let viaMirror: Bool

        enum CodingKeys: String, CodingKey {
            case path, size, sha256, verified
            case viaMirror = "via_mirror"
        }
    }

    static func checkForUpdates(currentVersion: String) async throws -> UpdateCheckResponse {
        let data = try await runAsync(arguments: [
            "update-check",
            "-current", currentVersion,
            "-os", "darwin"
        ])
        do {
            return try JSONDecoder().decode(UpdateCheckResponse.self, from: data)
        } catch {
            throw EngineBridgeError.decodeFailed(error.localizedDescription)
        }
    }

    static func downloadUpdate(
        assetURL: String,
        assetName: String,
        sha256URL: String?,
        destinationPath: String,
        currentVersion: String
    ) async throws -> UpdateDownloadResponse {
        var args = [
            "update-download",
            "-url", assetURL,
            "-asset", assetName,
            "-out", destinationPath,
            "-current", currentVersion
        ]
        if let sha256URL, !sha256URL.isEmpty {
            args.append(contentsOf: ["-sha256-url", sha256URL])
        }
        let data = try await runAsync(arguments: args)
        do {
            return try JSONDecoder().decode(UpdateDownloadResponse.self, from: data)
        } catch {
            throw EngineBridgeError.decodeFailed(error.localizedDescription)
        }
    }

    // MARK: - Unified Connection Log Engine (`internal/connlog`)

    struct WireConnLogEntry: Decodable {
        let at: String
        let network: String
        let destination: String
        let rule: String
        let outbound: String
        let kind: Int
    }

    struct ConnLogTailResponse: Decodable {
        let entries: [WireConnLogEntry]
        let nextOffset: UInt64
        let truncated: Bool?

        enum CodingKeys: String, CodingKey {
            case entries
            case nextOffset = "next_offset"
            case truncated
        }
    }

    private static let isoFractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()

    private static let isoPlain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    static func tailConnectionLog(file: String, offset: UInt64, max: Int = 500) -> (entries: [ConnLogEntry], nextOffset: UInt64, truncated: Bool)? {
        guard let data = try? runSync(arguments: [
            "connlog-tail",
            "-file", file,
            "-offset", String(offset),
            "-max", String(max)
        ]),
              let resp = try? JSONDecoder().decode(ConnLogTailResponse.self, from: data) else {
            return nil
        }
        let now = Date()
        let entries = resp.entries.compactMap { w -> ConnLogEntry? in
            guard let kind = ConnLogKind(rawValue: w.kind) else { return nil }
            let at = isoFractional.date(from: w.at) ?? isoPlain.date(from: w.at) ?? now
            return ConnLogEntry(
                at: at,
                network: w.network,
                destination: w.destination,
                rule: w.rule,
                outbound: w.outbound,
                kind: kind
            )
        }
        return (entries, resp.nextOffset, resp.truncated ?? false)
    }

    // MARK: - Unified Routing Rules Engine (`rules.go`)

    private struct WireRuleEntry: Decodable {
        let match: String
        let value: String
        let action: String
        let network: String?
        let protocolName: String?
        let process: String?
        let remark: String?
        let disabled: Bool?

        enum CodingKeys: String, CodingKey {
            case match, value, action, network, process, remark, disabled
            case protocolName = "protocol"
        }
    }

    private struct RulesImportResponse: Decodable {
        let rules: [WireRuleEntry]
        let skipped: Int
    }

    static func importRules(text: String, defaultAction: String) -> (rules: [RoutingRule], skipped: Int)? {
        guard let data = try? runSync(
            arguments: ["rules-import", "-default-action", defaultAction],
            stdinData: Data(text.utf8)
        ),
              let resp = try? JSONDecoder().decode(RulesImportResponse.self, from: data) else {
            return nil
        }
        let mapped = resp.rules.map { w in
            RoutingRule(
                remark: w.remark ?? "",
                match: w.match,
                value: w.value,
                action: w.action,
                enabled: !(w.disabled ?? false),
                network: w.network ?? "",
                protocols: w.protocolName ?? "",
                processes: w.process ?? ""
            )
        }
        return (mapped, resp.skipped)
    }

    // MARK: - Unified Backup Validator (`backup.go`)

    private struct BackupValidateResponse: Decodable {
        let valid: Bool
        let error: String?
    }

    static func validateBackup(data: Data) throws {
        let out = try runSync(arguments: ["backup-validate"], stdinData: data)
        guard let resp = try? JSONDecoder().decode(BackupValidateResponse.self, from: out) else {
            throw EngineBridgeError.decodeFailed("invalid backup-validate response")
        }
        if !resp.valid {
            throw EngineBridgeError.processFailed(resp.error ?? "Invalid Orbit configuration backup.")
        }
    }

    // MARK: - Unified Traffic & Exit-IP Engine (`internal/engine`)

    private struct WireTrafficSnapshot: Decodable {
        let uploadTotal: Int
        let downloadTotal: Int

        enum CodingKeys: String, CodingKey {
            case uploadTotal = "upload_total"
            case downloadTotal = "download_total"
        }
    }

    static func queryTraffic(apiPort: Int) async -> TrafficTotals? {
        guard apiPort > 0,
              let data = try? await runAsync(arguments: ["traffic", "-api", "127.0.0.1:\(apiPort)"]),
              let snap = try? JSONDecoder().decode(WireTrafficSnapshot.self, from: data) else {
            return nil
        }
        return TrafficTotals(uploadTotal: snap.uploadTotal, downloadTotal: snap.downloadTotal)
    }

    struct ExitIPResponse: Decodable {
        let ip: String
        let country: String?
        let city: String?
        let org: String?
        let latencyMS: Int64?

        enum CodingKeys: String, CodingKey {
            case ip, country, city, org
            case latencyMS = "latency_ms"
        }
    }

    static func checkExitIP(port: Int) async throws -> ExitIPResponse {
        let data = try await runAsync(arguments: ["exit-ip", "-port", String(port)])
        do {
            return try JSONDecoder().decode(ExitIPResponse.self, from: data)
        } catch {
            throw EngineBridgeError.decodeFailed(error.localizedDescription)
        }
    }

    // MARK: - Unified macOS System Proxy Planner (`internal/platform/proxy_darwin.go`)

    struct ProxyCommandPlan: Decodable {
        let hasOwner: Bool
        let commands: [[String]]

        enum CodingKeys: String, CodingKey {
            case hasOwner = "has_owner"
            case commands
        }
    }

    private struct ProxyOwnerExistsResponse: Decodable {
        let exists: Bool
    }

    static func planProxySet(port: Int, supportURL: URL? = nil) throws -> ProxyCommandPlan {
        let data = try runSync(arguments: ["proxy-plan-set", "-port", String(port)], appDir: supportURL)
        do {
            return try JSONDecoder().decode(ProxyCommandPlan.self, from: data)
        } catch {
            throw EngineBridgeError.decodeFailed(error.localizedDescription)
        }
    }

    static func planProxyRestore(supportURL: URL? = nil) throws -> ProxyCommandPlan {
        let data = try runSync(arguments: ["proxy-plan-restore"], appDir: supportURL)
        do {
            return try JSONDecoder().decode(ProxyCommandPlan.self, from: data)
        } catch {
            throw EngineBridgeError.decodeFailed(error.localizedDescription)
        }
    }

    static func hasProxyOwner(supportURL: URL? = nil) -> Bool {
        guard let data = try? runSync(arguments: ["proxy-owner-exists"], appDir: supportURL),
              let resp = try? JSONDecoder().decode(ProxyOwnerExistsResponse.self, from: data) else {
            return false
        }
        return resp.exists
    }

    static func clearProxyOwner(supportURL: URL? = nil) {
        _ = try? runSync(arguments: ["proxy-owner-clear"], appDir: supportURL)
    }
}

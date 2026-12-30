import AppKit
import Combine
import Foundation
import Network
import Security
import SwiftUI
import UniformTypeIdentifiers


enum LocalNetworkProbe {
    // NWBrowser answers on the queue it was started on, but the compiler cannot
    // prove that, so the shared result lives in one small box instead of two
    // captured vars.
    private final class Result: @unchecked Sendable {
        var found = 0
        var finished = false
    }

    static func run(timeout: TimeInterval = 5) async -> Int {
        await withCheckedContinuation { continuation in
            let queue = DispatchQueue(label: "com.xehn.localnetwork")
            let parameters = NWParameters()
            parameters.includePeerToPeer = false
            // Any mDNS browse is what makes macOS show the Local Network prompt
            // and register the app in System Settings; the result count is only a
            // bonus, since a quiet network answers with nothing.
            let browser = NWBrowser(
                for: .bonjour(type: "_http._tcp", domain: "local."),
                using: parameters
            )
            let result = Result()
            let finish = {
                guard !result.finished else { return }
                result.finished = true
                browser.cancel()
                continuation.resume(returning: result.found)
            }
            browser.stateUpdateHandler = { state in
                if case .failed = state { finish() }
            }
            browser.browseResultsChangedHandler = { results, _ in
                result.found = results.count
            }
            browser.start(queue: queue)
            queue.asyncAfter(deadline: .now() + timeout) { finish() }
        }
    }

    // Bonjour traffic proves the prompt was answered but finds nothing on a quiet
    // network. A TCP attempt to the default gateway is the check that matches
    // what the user actually notices: "192.168.1.1 stopped loading".
    static func defaultGateway() -> String? {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/sbin/route")
        process.arguments = ["-n", "get", "default"]
        let pipe = Pipe()
        process.standardOutput = pipe
        process.standardError = FileHandle.nullDevice
        guard (try? process.run()) != nil else { return nil }
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        for line in String(decoding: data, as: UTF8.self).split(whereSeparator: \.isNewline) {
            let parts = line.split(separator: ":", maxSplits: 1).map {
                $0.trimmingCharacters(in: .whitespaces)
            }
            if parts.count == 2, parts[0] == "gateway", parts[1] != "0.0.0.0" { return parts[1] }
        }
        return nil
    }

    // Ready or refused both mean the packet left the machine and came back, which
    // is all this needs to distinguish "LAN works" from "permission blocked it".
    // ICMP is used because a router answers it even when every TCP port is closed,
    // and a silent drop here is exactly the symptom a denied permission produces.
    static func reachable(_ host: String, timeout: TimeInterval = 3) async -> Bool {
        await withCheckedContinuation { continuation in
            let process = Process()
            process.executableURL = URL(fileURLWithPath: "/sbin/ping")
            process.arguments = ["-c", "1", "-t", String(Int(timeout)), host]
            process.standardOutput = FileHandle.nullDevice
            process.standardError = FileHandle.nullDevice
            process.terminationHandler = { finished in
                continuation.resume(returning: finished.terminationStatus == 0)
            }
            do {
                try process.run()
            } catch {
                continuation.resume(returning: false)
            }
        }
    }
}

// The password is asked for exactly once and then lives in the login keychain.
// sudo itself has no "remember this app" switch, and an installed root helper
// cannot be blessed without a Developer ID, so the keychain is what turns "every
// connect asks" into "asked on first use". Access is bound to this app's code
// signature, which is why the stable signing identity matters here too.
enum KeychainPassword {
    private static let service = "com.xehn.desktop.sudo"
    private static var account: String { NSUserName() }
    // Every mutation goes through one serial queue, so an asynchronous delete
    // enqueued by forgetAdministratorPassword() is ordered before a save()
    // that is submitted afterwards — it cannot wipe the newly saved password.
    private static let queue = DispatchQueue(label: "com.xehn.desktop.keychain")

    private static func query() -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
    }

    static func load() -> String? {
        queue.sync {
            var request = query()
            request[kSecReturnData as String] = true
            request[kSecMatchLimit as String] = kSecMatchLimitOne
            var item: CFTypeRef?
            guard SecItemCopyMatching(request as CFDictionary, &item) == errSecSuccess,
                  let data = item as? Data else { return nil }
            return String(data: data, encoding: .utf8)
        }
    }

    @discardableResult
    static func save(_ password: String) -> Bool {
        queue.sync { saveLocked(password) }
    }

    private static func saveLocked(_ password: String) -> Bool {
        SecItemDelete(query() as CFDictionary)
        var request = query()
        request[kSecValueData as String] = Data(password.utf8)
        request[kSecAttrLabel as String] = "Orbit administrator password"
        return SecItemAdd(request as CFDictionary, nil) == errSecSuccess
    }

    static func delete() {
        queue.sync { _ = SecItemDelete(query() as CFDictionary) }
    }

    // deleteAsync enqueues the deletion synchronously (the queue.async call
    // itself returns at once), so it is ordered before any save() called later,
    // while the keychain call still stays off the caller's thread.
    static func deleteAsync() {
        queue.async { _ = SecItemDelete(query() as CFDictionary) }
    }
}

struct SessionState: Decodable {
    var proto: String?
    var endpoint: String?
    var exitIP: String?
    var country: String?
    var connected: Bool?
    var mixedPort: Int?
    var corePID: Int?
    var tun: Bool?
    var apiPort: Int?

    enum CodingKeys: String, CodingKey {
        case proto, endpoint, country, connected, tun
        case exitIP = "exit_ip"
        case mixedPort = "mixed_port"
        case corePID = "core_pid"
        case apiPort = "api_port"
    }
}

enum AppError: LocalizedError {
    case commandFailed(String)
    case proxy(String)

    var errorDescription: String? {
        switch self {
        case .commandFailed(let detail):
            return detail.isEmpty ? "Orbit command failed. See Logs for details." : detail
        case .proxy(let detail): return detail
        }
    }
}

struct ProcessResult {
    let exitCode: Int32
    // stdout and stderr are kept apart. The engine prints machine-readable JSON
    // on stdout for `nodes --json` and every diagnostic on stderr, so merging
    // them used to put 96 nodes' worth of JSON into the user-visible Logs pane
    // and made the JSON parse depend on stderr never containing a bracket.
    let stdout: String
    let stderr: String
    // Set when CommandRunner stopped the child itself. A timeout and a genuine
    // non-zero exit look identical otherwise, and the empty-output case used to
    // surface as "Orbit command failed. See Logs for details." with nothing in
    // the log to see.
    var timedOut: Bool = false

    var output: String { stdout + stderr }

    // failureText is what an error dialog or log line shows for a failed child:
    // the engine's own last word first, then anything it printed, then a
    // statement about why there is nothing to show. "Orbit command failed. See
    // Logs for details." when the Logs pane was empty was the single least
    // useful message this app produced.
    var failureText: String {
        if timedOut { return "The Orbit engine did not finish in time and was stopped." }
        let err = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
        if !err.isEmpty { return err }
        let out = stdout.trimmingCharacters(in: .whitespacesAndNewlines)
        if !out.isEmpty { return out }
        return "The Orbit engine exited with status \(exitCode) and printed nothing."
    }
}

// The watchdog and waitUntilExit run on different queues, so the handoff needs
// its own lock; Swift cannot share a captured var across queues safely.
final class CommandTimeoutState: @unchecked Sendable {
    private let lock = NSLock()
    private var fired = false
    func markFired() -> Bool {
        lock.lock(); defer { lock.unlock() }
        if fired { return false }
        fired = true
        return true
    }
    var didFire: Bool {
        lock.lock(); defer { lock.unlock() }
        return fired
    }
}

// Thread-safe bridge between Swift Task cancellation and Foundation.Process so
// cancelling an in-flight `orbit connect` sends SIGTERM immediately (and
// escalates to SIGKILL if the child ignores it).
final class CommandCancelHandle: @unchecked Sendable {
    private let lock = NSLock()
    private var process: Process?
    private var cancelled = false

    func attach(_ process: Process) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        if cancelled { return false }
        self.process = process
        return true
    }

    var isCancelled: Bool {
        lock.lock()
        defer { lock.unlock() }
        return cancelled
    }

    func cancel() {
        lock.lock()
        if cancelled {
            lock.unlock()
            return
        }
        cancelled = true
        let proc = process
        lock.unlock()

        guard let proc, proc.isRunning else { return }
        proc.terminate()
        let pid = proc.processIdentifier
        DispatchQueue.global(qos: .userInitiated).asyncAfter(deadline: .now() + 1.5) {
            if proc.isRunning && pid > 1 {
                kill(pid, SIGKILL)
            }
        }
    }
}

enum CommandRunner {
    static func run(
        executable: URL,
        arguments: [String],
        environment: [String: String],
        stdin: String? = nil,
        timeout: TimeInterval = 120,
        // logStdout is false for commands whose stdout is machine-readable JSON
        // (`nodes --json`): that payload is decoded, not read by a human, and
        // logging it buried every real message under a node dump.
        logStdout: Bool = true,
        output onOutput: @escaping (String) -> Void
    ) async throws -> ProcessResult {
        let cancelHandle = CommandCancelHandle()
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                DispatchQueue.global(qos: .userInitiated).async {
                    if cancelHandle.isCancelled {
                        continuation.resume(throwing: CancellationError())
                        return
                    }
                    let process = Process()
                    process.executableURL = executable
                    process.arguments = arguments
                    process.environment = environment
                    let stdout = Pipe()
                    let stderr = Pipe()
                    process.standardOutput = stdout
                    process.standardError = stderr
                    if let stdin {
                        // The process retains the pipe, so it stays alive after this
                        // scope; the write end is closed immediately so sudo sees EOF.
                        let pipe = Pipe()
                        process.standardInput = pipe
                        pipe.fileHandleForWriting.write(Data(stdin.utf8))
                        try? pipe.fileHandleForWriting.close()
                    }

                    let lock = NSLock()
                    var outBuffer = ""
                    var errBuffer = ""
                    func watch(_ handle: FileHandle, isStdout: Bool) {
                        handle.readabilityHandler = { file in
                            let data = file.availableData
                            guard !data.isEmpty else { return }
                            let chunk = String(decoding: data, as: UTF8.self)
                            lock.lock()
                            if isStdout { outBuffer += chunk } else { errBuffer += chunk }
                            lock.unlock()
                            if isStdout && !logStdout { return }
                            DispatchQueue.main.async { onOutput(chunk) }
                        }
                    }
                    watch(stdout.fileHandleForReading, isStdout: true)
                    watch(stderr.fileHandleForReading, isStdout: false)

                    do {
                        guard cancelHandle.attach(process) else {
                            stdout.fileHandleForReading.readabilityHandler = nil
                            stderr.fileHandleForReading.readabilityHandler = nil
                            continuation.resume(throwing: CancellationError())
                            return
                        }
                        try process.run()
                        // waitUntilExit has no deadline of its own, which is how a
                        // stuck subscription fetch used to leave the UI busy
                        // forever. Give every child a deadline, then escalate from
                        // SIGTERM to SIGKILL for a read that ignores the signal.
                        let timeoutState = CommandTimeoutState()
                        if timeout > 0 {
                            let queue = DispatchQueue(label: "orbit.command.timeout")
                            queue.asyncAfter(deadline: .now() + timeout) {
                                guard process.isRunning, timeoutState.markFired() else { return }
                                process.terminate()
                                queue.asyncAfter(deadline: .now() + 3) {
                                    if process.isRunning {
                                        kill(process.processIdentifier, SIGKILL)
                                    }
                                }
                            }
                        }
                        process.waitUntilExit()
                        stdout.fileHandleForReading.readabilityHandler = nil
                        stderr.fileHandleForReading.readabilityHandler = nil
                        let trailingOut = stdout.fileHandleForReading.readDataToEndOfFile()
                        let trailingErr = stderr.fileHandleForReading.readDataToEndOfFile()
                        let trailingOutText = String(decoding: trailingOut, as: UTF8.self)
                        let trailingErrText = String(decoding: trailingErr, as: UTF8.self)
                        lock.lock()
                        outBuffer += trailingOutText
                        errBuffer += trailingErrText
                        let finalOut = outBuffer
                        let finalErr = errBuffer
                        lock.unlock()
                        let trailing = trailingErrText + (logStdout ? trailingOutText : "")
                        if !trailing.isEmpty {
                            DispatchQueue.main.async { onOutput(trailing) }
                        }
                        if cancelHandle.isCancelled {
                            continuation.resume(throwing: CancellationError())
                            return
                        }
                        continuation.resume(returning: ProcessResult(
                            exitCode: process.terminationStatus,
                            stdout: finalOut,
                            stderr: finalErr,
                            timedOut: timeoutState.didFire))
                    } catch {
                        stdout.fileHandleForReading.readabilityHandler = nil
                        stderr.fileHandleForReading.readabilityHandler = nil
                        if cancelHandle.isCancelled {
                            continuation.resume(throwing: CancellationError())
                        } else {
                            continuation.resume(throwing: error)
                        }
                    }
                }
            }
        } onCancel: {
            cancelHandle.cancel()
        }
    }
}


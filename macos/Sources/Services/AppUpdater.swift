import CryptoKit
import Foundation

struct ReleaseAsset: Decodable {
    let name: String
    let browserDownloadURL: String
    let size: Int64

    enum CodingKeys: String, CodingKey {
        case name
        case browserDownloadURL = "browser_download_url"
        case size
    }
}

struct GitHubRelease: Decodable {
    let tagName: String
    let htmlURL: String?
    let body: String?
    let assets: [ReleaseAsset]

    var version: String {
        tagName.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: #"^v"#, with: "", options: .regularExpression)
    }

    enum CodingKeys: String, CodingKey {
        case tagName = "tag_name"
        case htmlURL = "html_url"
        case body
        case assets
    }
}

enum UpdateCheckResult {
    case upToDate(version: String)
    case noReleases
    case available(release: GitHubRelease, macAsset: ReleaseAsset?)
    case unreachable(reason: String)
}

enum AppUpdaterError: LocalizedError {
    case invalidURL
    case badHTTPStatus(Int)
    case checksumMismatch(expected: String, actual: String)
    case unverifiedMirrorDownload
    case extractionFailed(String)
    case invalidBundle
    case notWritable(String)
    case launchFailed(String)

    var errorDescription: String? {
        switch self {
        case .invalidURL:
            return "Invalid update URL."
        case .badHTTPStatus(let code):
            return "Download failed with HTTP \(code)."
        case .checksumMismatch(let expected, let actual):
            return "SHA-256 verification failed (expected \(expected.prefix(12)), got \(actual.prefix(12)))."
        case .unverifiedMirrorDownload:
            return "The update came from a mirror but could not be verified against GitHub's SHA256SUMS.txt."
        case .extractionFailed(let detail):
            return "Failed to unpack update archive: \(detail)"
        case .invalidBundle:
            return "Downloaded archive does not contain a valid Orbit.app bundle."
        case .notWritable(let path):
            return "Cannot replace the app at \(path). Move Orbit.app to Applications (or a writable folder) first."
        case .launchFailed(let detail):
            return "Failed to launch updater script: \(detail)"
        }
    }
}

enum AppUpdater {
    static let repoURL = "https://github.com/Liwen1234-cyber/orbit"
    static let releasesURL = repoURL + "/releases"
    static let latestAPIURL = "https://api.github.com/repos/Liwen1234-cyber/orbit/releases/latest"
    static let latestWebURL = repoURL + "/releases/latest"
    static let expandedAssetsBaseURL = repoURL + "/releases/expanded_assets/"
    /// Direct GitHub is tried first; proxy mirrors are fallbacks when direct
    /// access fails or stalls. A mirror is only a transport, never a trust
    /// anchor: SHA256SUMS.txt is always fetched from GitHub directly, and a
    /// mirror-served archive is refused when it cannot be verified.
    static let downloadMirrors = ["", "https://ghfast.top/"]

    static func mirrorURLs(for rawURL: String) -> [String] {
        let trimmed = rawURL.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return [] }
        return downloadMirrors.compactMap { prefix in
            if prefix.isEmpty { return trimmed }
            return trimmed.hasPrefix("https://github.com/") ? prefix + trimmed : nil
        }
    }

    static var currentVersion: String {
        (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String)?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? "0.0.0"
    }

    static func checkForUpdates(currentVersion: String = AppUpdater.currentVersion) async -> UpdateCheckResult {
        var apiReason = "Invalid release API URL"
        if let url = URL(string: latestAPIURL) {
            var request = URLRequest(url: url, timeoutInterval: 15)
            request.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
            request.setValue("Orbit/\(currentVersion)", forHTTPHeaderField: "User-Agent")

            do {
                let (data, response) = try await URLSession.shared.data(for: request)
                if let http = response as? HTTPURLResponse {
                    if http.statusCode == 404 {
                        return .noReleases
                    }
                    if http.statusCode == 200 {
                        let release = try JSONDecoder().decode(GitHubRelease.self, from: data)
                        if release.version.isEmpty {
                            return .noReleases
                        }
                        if isNewerVersion(release.version, than: currentVersion) {
                            return .available(release: release, macAsset: pickMacAsset(from: release))
                        }
                        return .upToDate(version: currentVersion)
                    }
                    apiReason = "GitHub API returned HTTP \(http.statusCode)"
                } else {
                    apiReason = "No HTTP response"
                }
            } catch {
                apiReason = error.localizedDescription
            }
        }

        // Fall back to the non-rate-limited github.com redirect + expanded_assets
        // HTML. Shared WARP / VPN exit IPs frequently hit api.github.com's
        // 60 req/hr unauthenticated limit and return HTTP 403.
        if let webResult = await checkViaWeb(currentVersion: currentVersion) {
            return webResult
        }
        return .unreachable(reason: apiReason)
    }

    private final class NoRedirectDelegate: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
        func urlSession(
            _ session: URLSession,
            task: URLSessionTask,
            willPerformHTTPRedirection response: HTTPURLResponse,
            newRequest request: URLRequest,
            completionHandler: @escaping (URLRequest?) -> Void
        ) {
            completionHandler(nil)
        }
    }

    private static func checkViaWeb(currentVersion: String) async -> UpdateCheckResult? {
        guard let url = URL(string: latestWebURL) else { return nil }
        var request = URLRequest(url: url, timeoutInterval: 15)
        request.setValue("Orbit/\(currentVersion)", forHTTPHeaderField: "User-Agent")

        let noRedirect = NoRedirectDelegate()
        let response: URLResponse
        do {
            (_, response) = try await URLSession.shared.data(for: request, delegate: noRedirect)
        } catch {
            return nil
        }
        guard let http = response as? HTTPURLResponse else { return nil }
        if http.statusCode == 404 {
            return .noReleases
        }
        guard let location = http.value(forHTTPHeaderField: "Location") else {
            return nil
        }
        guard let tag = parseReleaseTag(from: location) else {
            if location.trimmingCharacters(in: CharacterSet(charactersIn: "/")).hasSuffix("/releases") {
                return .noReleases
            }
            return nil
        }
        let version = tag.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: #"^v"#, with: "", options: .regularExpression)
        if version.isEmpty {
            return .noReleases
        }
        if !isNewerVersion(version, than: currentVersion) {
            return .upToDate(version: currentVersion)
        }

        let assets = await fetchAssetsViaWeb(tag: tag, currentVersion: currentVersion)
        let release = GitHubRelease(
            tagName: tag,
            htmlURL: "\(repoURL)/releases/tag/\(tag)",
            body: nil,
            assets: assets
        )
        return .available(release: release, macAsset: pickMacAsset(from: release))
    }

    static func parseReleaseTag(from location: String) -> String? {
        let marker = "/releases/tag/"
        guard let range = location.range(of: marker) else { return nil }
        var tail = String(location[range.upperBound...])
        if let cut = tail.firstIndex(where: { $0 == "?" || $0 == "#" || $0 == "/" }) {
            tail = String(tail[..<cut])
        }
        let decoded = tail.removingPercentEncoding ?? tail
        let trimmed = decoded.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }

    static func parseExpandedAssetsHTML(_ html: String) -> [ReleaseAsset] {
        guard let regex = try? NSRegularExpression(pattern: #"href="(/[^"]+/releases/download/[^"]+)""#) else {
            return []
        }
        let nsRange = NSRange(html.startIndex..., in: html)
        var seen = Set<String>()
        var result: [ReleaseAsset] = []
        for match in regex.matches(in: html, range: nsRange) {
            guard match.numberOfRanges >= 2,
                  let hrefRange = Range(match.range(at: 1), in: html) else { continue }
            let href = String(html[hrefRange])
            if seen.contains(href) { continue }
            seen.insert(href)
            let rawName = (href as NSString).lastPathComponent
            let name = rawName.removingPercentEncoding ?? rawName
            result.append(ReleaseAsset(
                name: name,
                browserDownloadURL: "https://github.com\(href)",
                size: 0
            ))
        }
        return result
    }

    private static func fetchAssetsViaWeb(tag: String, currentVersion: String) async -> [ReleaseAsset] {
        let encoded = tag.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? tag
        guard let url = URL(string: expandedAssetsBaseURL + encoded) else { return [] }
        var request = URLRequest(url: url, timeoutInterval: 15)
        request.setValue("Orbit/\(currentVersion)", forHTTPHeaderField: "User-Agent")
        guard let (data, response) = try? await URLSession.shared.data(for: request),
              let http = response as? HTTPURLResponse,
              http.statusCode == 200,
              let html = String(data: data, encoding: .utf8) else {
            return []
        }
        return parseExpandedAssetsHTML(html)
    }

    static func pickMacAsset(from release: GitHubRelease) -> ReleaseAsset? {
        release.assets.first { asset in
            let lower = asset.name.lowercased()
            return lower.hasSuffix(".zip") && (lower.contains("macos") || lower.contains("darwin"))
        }
    }

    static func findSHA256Asset(from release: GitHubRelease) -> ReleaseAsset? {
        release.assets.first { $0.name.caseInsensitiveCompare("SHA256SUMS.txt") == .orderedSame }
    }

    static func parseVersion(_ raw: String) -> [Int]? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: #"^v"#, with: "", options: .regularExpression)
        // Strip optional prerelease/build metadata for numeric comparison
        let core = trimmed.split(separator: "-", maxSplits: 1).first.map(String.init) ?? trimmed
        let parts = core.split(separator: ".")
        guard !parts.isEmpty, parts.count <= 3 else { return nil }
        var nums = [0, 0, 0]
        for (i, part) in parts.enumerated() {
            guard let n = Int(part), n >= 0 else { return nil }
            nums[i] = n
        }
        return nums
    }

    static func isNewerVersion(_ latest: String, than current: String) -> Bool {
        guard let l = parseVersion(latest), let c = parseVersion(current) else {
            return false
        }
        for i in 0..<3 where l[i] != c[i] {
            return l[i] > c[i]
        }
        return false
    }

    static func checkBundleWritable() -> Result<URL, AppUpdaterError> {
        let appURL = Bundle.main.bundleURL.standardizedFileURL
        guard appURL.pathExtension == "app" else {
            return .failure(.notWritable(appURL.path))
        }
        let parent = appURL.deletingLastPathComponent()
        if FileManager.default.isWritableFile(atPath: parent.path) {
            return .success(appURL)
        }
        return .failure(.notWritable(appURL.path))
    }

    static func downloadAndStage(
        release: GitHubRelease,
        asset: ReleaseAsset,
        onProgress: @escaping @Sendable (Double, Int64, Int64) -> Void,
        onStatus: @escaping @Sendable (String) -> Void
    ) async throws -> (stagedApp: URL, tempRoot: URL) {
        guard URL(string: asset.browserDownloadURL) != nil else {
            throw AppUpdaterError.invalidURL
        }

        let fm = FileManager.default
        let tempRoot = fm.temporaryDirectory.appendingPathComponent("orbit-update-\(UUID().uuidString)", isDirectory: true)
        try fm.createDirectory(at: tempRoot, withIntermediateDirectories: true)

        do {
            onStatus("Downloading \(asset.name)…")
            let zipURL = tempRoot.appendingPathComponent(asset.name)
            let usedMirror = try await downloadFileWithMirrors(rawURL: asset.browserDownloadURL, to: zipURL, expectedSize: asset.size, onProgress: onProgress, onStatus: onStatus)

            var checksumVerified = false
            if let sumsAsset = findSHA256Asset(from: release) {
                onStatus("Verifying SHA-256 checksum…")
                checksumVerified = try await verifySHA256IfAvailable(sumsAsset: sumsAsset, targetName: asset.name, fileURL: zipURL)
            }
            if usedMirror && !checksumVerified {
                // The mirror served the archive; only GitHub's own sums can
                // prove those bytes are the ones Orbit published.
                throw AppUpdaterError.unverifiedMirrorDownload
            }

            onStatus("Unpacking Orbit.app…")
            let unpackDir = tempRoot.appendingPathComponent("unpacked", isDirectory: true)
            try fm.createDirectory(at: unpackDir, withIntermediateDirectories: true)
            try extractZip(zipURL: zipURL, to: unpackDir)

            guard let foundApp = findAppBundle(in: unpackDir) else {
                throw AppUpdaterError.invalidBundle
            }
            let mainExec = foundApp.appendingPathComponent("Contents/MacOS/Orbit")
            let engineExec = foundApp.appendingPathComponent("Contents/Helpers/orbit")
            guard fm.isExecutableFile(atPath: mainExec.path), fm.fileExists(atPath: engineExec.path) else {
                throw AppUpdaterError.invalidBundle
            }

            // Strip quarantine attribute so Gatekeeper doesn't block the relaunched bundle.
            runBestEffort("/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", foundApp.path])

            return (foundApp, tempRoot)
        } catch {
            try? fm.removeItem(at: tempRoot)
            throw error
        }
    }

    static func installAndRelaunch(stagedApp: URL, tempRoot: URL, targetApp: URL) throws {
        let parentDir = targetApp.deletingLastPathComponent()
        let backupApp = parentDir.appendingPathComponent(".Orbit.app.old.\(getpid())")
        let pid = getpid()

        let script = """
        #!/bin/sh
        PID="$1"
        STAGED="$2"
        TARGET="$3"
        BACKUP="$4"
        TMPROOT="$5"

        i=0
        while [ "$i" -lt 60 ]; do
          if ! kill -0 "$PID" 2>/dev/null; then
            break
          fi
          sleep 0.25
          i=$((i + 1))
        done

        rm -rf "$BACKUP"
        if [ -e "$TARGET" ]; then
          if ! mv "$TARGET" "$BACKUP"; then
            rm -rf "$TMPROOT"
            exit 1
          fi
        fi

        if ! mv "$STAGED" "$TARGET"; then
          if [ -e "$BACKUP" ]; then
            mv "$BACKUP" "$TARGET"
          fi
          rm -rf "$TMPROOT"
          exit 1
        fi

        rm -rf "$BACKUP" "$TMPROOT"
        rm -f "$0"
        /usr/bin/open -n "$TARGET"
        """

        let scriptURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("orbit-install-\(UUID().uuidString).sh")
        try script.write(to: scriptURL, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: scriptURL.path)

        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/bin/sh")
        proc.arguments = [scriptURL.path, String(pid), stagedApp.path, targetApp.path, backupApp.path, tempRoot.path]
        proc.standardInput = FileHandle.nullDevice
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        do {
            try proc.run()
        } catch {
            try? FileManager.default.removeItem(at: scriptURL)
            throw AppUpdaterError.launchFailed(error.localizedDescription)
        }
    }

    private static func downloadFileWithMirrors(
        rawURL: String,
        to destination: URL,
        expectedSize: Int64,
        onProgress: @escaping @Sendable (Double, Int64, Int64) -> Void,
        onStatus: @escaping @Sendable (String) -> Void
    ) async throws -> Bool {
        let candidates = mirrorURLs(for: rawURL)
        guard !candidates.isEmpty else {
            throw AppUpdaterError.invalidURL
        }
        var lastError: Error = AppUpdaterError.invalidURL
        for (index, candidate) in candidates.enumerated() {
            guard let candidateURL = URL(string: candidate) else { continue }
            if index > 0 {
                onStatus("Direct download failed; retrying via mirror…")
            }
            do {
                try await downloadFile(from: candidateURL, to: destination, expectedSize: expectedSize, onProgress: onProgress)
                return index > 0
            } catch {
                lastError = error
                if Task.isCancelled { throw error }
            }
        }
        throw lastError
    }

    private static func downloadFile(
        from url: URL,
        to destination: URL,
        expectedSize: Int64,
        onProgress: @escaping @Sendable (Double, Int64, Int64) -> Void
    ) async throws {
        var request = URLRequest(url: url, timeoutInterval: 600)
        request.setValue("Orbit/\(currentVersion)", forHTTPHeaderField: "User-Agent")

        let delegate = DownloadProgressDelegate(expectedSize: expectedSize, onProgress: onProgress)
        let (tmpURL, response) = try await URLSession.shared.download(for: request, delegate: delegate)
        guard let http = response as? HTTPURLResponse else {
            throw AppUpdaterError.badHTTPStatus(0)
        }
        guard http.statusCode == 200 else {
            throw AppUpdaterError.badHTTPStatus(http.statusCode)
        }
        let fm = FileManager.default
        if fm.fileExists(atPath: destination.path) {
            try fm.removeItem(at: destination)
        }
        try fm.moveItem(at: tmpURL, to: destination)
        let finalSize = (try? fm.attributesOfItem(atPath: destination.path)[.size] as? Int64) ?? expectedSize
        onProgress(1.0, finalSize, finalSize > 0 ? finalSize : expectedSize)
    }

    private final class DownloadProgressDelegate: NSObject, URLSessionTaskDelegate, URLSessionDownloadDelegate, @unchecked Sendable {
        let expectedSize: Int64
        let onProgress: @Sendable (Double, Int64, Int64) -> Void

        init(expectedSize: Int64, onProgress: @escaping @Sendable (Double, Int64, Int64) -> Void) {
            self.expectedSize = expectedSize
            self.onProgress = onProgress
        }

        func urlSession(
            _ session: URLSession,
            downloadTask: URLSessionDownloadTask,
            didWriteData bytesWritten: Int64,
            totalBytesWritten: Int64,
            totalBytesExpectedToWrite: Int64
        ) {
            let total = totalBytesExpectedToWrite > 0 ? totalBytesExpectedToWrite : expectedSize
            let fraction = total > 0 ? min(1.0, Double(totalBytesWritten) / Double(total)) : 0
            onProgress(fraction, totalBytesWritten, total)
        }

        func urlSession(_ session: URLSession, downloadTask: URLSessionDownloadTask, didFinishDownloadingTo location: URL) {
            // async download(for:) handles the moved temporary file directly.
        }
    }

    /// Verifies the downloaded archive against the release's SHA256SUMS.txt.
    /// The sums are fetched from GitHub directly, never through a mirror: a
    /// checksum served by the same mirror as the archive would only prove the
    /// mirror is self-consistent. Returns whether verification actually ran.
    private static func verifySHA256IfAvailable(sumsAsset: ReleaseAsset, targetName: String, fileURL: URL) async throws -> Bool {
        guard let url = URL(string: sumsAsset.browserDownloadURL) else { return false }
        var request = URLRequest(url: url, timeoutInterval: 15)
        request.setValue("Orbit/\(currentVersion)", forHTTPHeaderField: "User-Agent")
        guard let (data, response) = try? await URLSession.shared.data(for: request),
              let http = response as? HTTPURLResponse,
              http.statusCode == 200,
              let text = String(data: data, encoding: .utf8),
              !text.isEmpty else {
            return false
        }
        var expected: String?
        for line in text.split(whereSeparator: \.isNewline) {
            let fields = line.split(whereSeparator: { $0 == " " || $0 == "\t" })
            guard fields.count >= 2 else { continue }
            let sum = fields[0].lowercased()
            let name = String(fields[fields.count - 1]).trimmingCharacters(in: CharacterSet(charactersIn: "*"))
            if name.caseInsensitiveCompare(targetName) == .orderedSame, sum.count == 64 {
                expected = sum
                break
            }
        }
        guard let expectedSum = expected else { return false }
        let fileData = try Data(contentsOf: fileURL)
        let digest = SHA256.hash(data: fileData)
        let actualSum = digest.map { String(format: "%02x", $0) }.joined()
        if actualSum != expectedSum {
            throw AppUpdaterError.checksumMismatch(expected: expectedSum, actual: actualSum)
        }
        return true
    }

    private static func extractZip(zipURL: URL, to destination: URL) throws {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/usr/bin/ditto")
        proc.arguments = ["-xk", zipURL.path, destination.path]
        let errPipe = Pipe()
        proc.standardError = errPipe
        proc.standardOutput = FileHandle.nullDevice
        try proc.run()
        proc.waitUntilExit()
        if proc.terminationStatus != 0 {
            let data = errPipe.fileHandleForReading.readDataToEndOfFile()
            let msg = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "exit \(proc.terminationStatus)"
            throw AppUpdaterError.extractionFailed(msg)
        }
    }

    private static func findAppBundle(in directory: URL) -> URL? {
        let fm = FileManager.default
        if let top = try? fm.contentsOfDirectory(at: directory, includingPropertiesForKeys: nil, options: [.skipsHiddenFiles]) {
            if let direct = top.first(where: { $0.pathExtension == "app" }) {
                return direct
            }
        }
        if let en = fm.enumerator(at: directory, includingPropertiesForKeys: nil, options: [.skipsHiddenFiles]) {
            for case let url as URL in en where url.pathExtension == "app" {
                return url
            }
        }
        return nil
    }

    private static func runBestEffort(_ path: String, args: [String]) {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: path)
        proc.arguments = args
        proc.standardInput = FileHandle.nullDevice
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        try? proc.run()
        proc.waitUntilExit()
    }
}

import Foundation

// Thin macOS-specific updater shell. Release discovery (GitHub API + web
// fallback), mirror fallback, and SHA-256 verification live once in Go's
// `internal/updater` package and are invoked via EngineBridge. This file only
// handles macOS `.app` bundle extraction, quarantine cleanup, and relaunch.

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
    case extractionFailed(String)
    case invalidBundle
    case notWritable(String)
    case launchFailed(String)

    var errorDescription: String? {
        switch self {
        case .invalidURL:
            return "Invalid update URL."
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

    static var currentVersion: String {
        (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String)?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? "0.0.0"
    }

    static func checkForUpdates(currentVersion: String = AppUpdater.currentVersion) async -> UpdateCheckResult {
        do {
            let res = try await EngineBridge.checkForUpdates(currentVersion: currentVersion)
            switch res.status {
            case "up_to_date":
                return .upToDate(version: currentVersion)
            case "no_releases":
                return .noReleases
            case "available":
                guard let release = res.release else {
                    return .noReleases
                }
                return .available(release: release, macAsset: res.asset)
            default:
                return .unreachable(reason: res.error ?? "Unknown error")
            }
        } catch {
            return .unreachable(reason: error.localizedDescription)
        }
    }

    static func checkBundleWritable() -> Result<URL, AppUpdaterError> {
        let bundleURL = Bundle.main.bundleURL.standardizedFileURL
        guard bundleURL.pathExtension == "app" else {
            return .failure(.notWritable(bundleURL.path))
        }
        let path = bundleURL.path
        if path.hasPrefix("/Volumes/") || path.contains("/AppTranslocation/") {
            return .failure(.notWritable(path))
        }
        let parent = bundleURL.deletingLastPathComponent()
        let fm = FileManager.default
        guard fm.isWritableFile(atPath: parent.path), fm.isWritableFile(atPath: path) else {
            return .failure(.notWritable(path))
        }
        return .success(bundleURL)
    }

    static func downloadAndStage(
        release: GitHubRelease,
        asset: ReleaseAsset,
        onProgress: @escaping @Sendable (Double, Int64, Int64) -> Void,
        onStatus: @escaping @Sendable (String) -> Void
    ) async throws -> (stagedApp: URL, tempRoot: URL) {
        let fm = FileManager.default
        let tempRoot = fm.temporaryDirectory.appendingPathComponent("orbit-update-\(UUID().uuidString)", isDirectory: true)
        try fm.createDirectory(at: tempRoot, withIntermediateDirectories: true)
        let zipURL = tempRoot.appendingPathComponent(asset.name)
        let extractDir = tempRoot.appendingPathComponent("extracted", isDirectory: true)
        try fm.createDirectory(at: extractDir, withIntermediateDirectories: true)

        let sumsURL = release.assets.first(where: { $0.name.caseInsensitiveCompare("SHA256SUMS.txt") == .orderedSame })?.browserDownloadURL

        onStatus("Downloading \(asset.name) via unified updater…")
        onProgress(0.15, 0, asset.size)
        let dl = try await EngineBridge.downloadUpdate(
            assetURL: asset.browserDownloadURL,
            assetName: asset.name,
            sha256URL: sumsURL,
            destinationPath: zipURL.path,
            currentVersion: currentVersion
        )
        onProgress(1.0, dl.size, dl.size)
        if dl.verified {
            onStatus("SHA-256 verified\(dl.viaMirror ? " (via mirror)" : "").")
        }

        onStatus("Unpacking update archive…")
        try extractZip(zipURL: zipURL, to: extractDir)

        guard let stagedApp = findAppBundle(in: extractDir) else {
            throw AppUpdaterError.invalidBundle
        }
        let infoPlist = stagedApp.appendingPathComponent("Contents/Info.plist")
        guard fm.fileExists(atPath: infoPlist.path) else {
            throw AppUpdaterError.invalidBundle
        }

        runBestEffort("/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", stagedApp.path])
        return (stagedApp, tempRoot)
    }

    static func installAndRelaunch(stagedApp: URL, tempRoot: URL, targetApp: URL) throws {
        let pid = ProcessInfo.processInfo.processIdentifier
        let scriptURL = tempRoot.appendingPathComponent("apply-update.sh")
        let script = """
        #!/bin/sh
        set -eu
        PID="$1"
        STAGED="$2"
        TARGET="$3"
        TEMP_ROOT="$4"
        BACKUP="${TARGET}.orbit-old"

        i=0
        while kill -0 "$PID" 2>/dev/null && [ "$i" -lt 120 ]; do
          sleep 0.25
          i=$((i + 1))
        done

        rm -rf "$BACKUP"
        if [ -e "$TARGET" ]; then
          mv "$TARGET" "$BACKUP"
        fi
        if mv "$STAGED" "$TARGET"; then
          rm -rf "$BACKUP"
          /usr/bin/xattr -dr com.apple.quarantine "$TARGET" 2>/dev/null || true
          /usr/bin/open -n "$TARGET"
        else
          if [ -e "$BACKUP" ] && [ ! -e "$TARGET" ]; then
            mv "$BACKUP" "$TARGET" || true
          fi
          exit 1
        fi
        rm -rf "$TEMP_ROOT"
        """
        try script.write(to: scriptURL, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: scriptURL.path)

        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/bin/sh")
        proc.arguments = [scriptURL.path, String(pid), stagedApp.path, targetApp.path, tempRoot.path]
        proc.standardInput = FileHandle.nullDevice
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        do {
            try proc.run()
        } catch {
            throw AppUpdaterError.launchFailed(error.localizedDescription)
        }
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

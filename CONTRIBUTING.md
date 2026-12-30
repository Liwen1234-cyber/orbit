# Contributing to Orbit

Thanks for helping improve Orbit!

## Repository Layout

- Root (`*.go`) — shared Go engine, CLI (`orbit`), and native Windows GUI (`*_windows.go`).
- `internal/` — cache, mihomo core lifecycle, and OS integration helpers.
- `macos/Sources/` — modular SwiftUI macOS desktop app.
- `build/` — packaging scripts for macOS (`.app`, `.dmg`, CLI) and Windows (`.exe`, portable `.zip`).
- `docs/` — architecture, status, and engineering notes.

## Development & Verification

Before opening a pull request, run the checks that match your changes:

```bash
# Go engine & tests
gofmt -l .
go vet ./...
go test -count=1 ./...

# Windows cross-compile (requires rsrc_windows_amd64.syso)
go install github.com/akavel/rsrc@latest
rsrc -arch amd64 -manifest app.manifest -ico logo.ico -o rsrc_windows_amd64.syso
GOOS=windows GOARCH=amd64 go build ./...

# macOS SwiftUI type-check (on macOS with Xcode Command Line Tools)
swiftc -O -target arm64-apple-macosx13.0 -typecheck $(find macos/Sources -name '*.swift' | sort)
```

## Pull Request Guidelines

- Keep PRs focused and small.
- Never commit local credentials, subscription URLs/tokens, `warpscout-account.json`, `state.json`, `settings.json`, logs, or compiled binaries (`dist/`, `core/`).
- Include tests for behavior changes in the Go engine or rule/config renderers.
- Follow existing code style and run `gofmt` on modified `.go` files.

## Releases

Pushing a version tag matching `v*` (for example `v1.0.0`) triggers [`.github/workflows/release.yml`](.github/workflows/release.yml), which builds macOS universal (`.dmg`, `.zip`, CLI) and Windows x64 (`.exe`, portable `.zip`) artifacts, generates `SHA256SUMS.txt`, and publishes a GitHub Release.

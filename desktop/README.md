# Axon Desktop

One desktop app, same code on Windows, macOS, and Linux — a window onto your Axon agents.

## Shell Choice

- **Wails v2 (chosen):** Reuses Axon's Go packages (`acp/`, `daemon/client`, `daemon/hub`, `daemon/trust`, `daemon/relay`, `internal/fresh`) directly in-process with no sidecar or local HTTP port. Embedded UI assets are served inside the native WebView (WebView2 / WKWebView / WebKitGTK).
- **Tauri:** Requires Rust (`cargo`) and a bridge/sidecar for Go mTLS and ACP packages.
- **Electron:** Bundles Chromium (~150 MB+) and requires Node + IPC to a Go sidecar.

Desktop lives in its own Go module (`desktop/go.mod`) so the main `axon` binary never grows or pulls in GUI dependencies.

## Run

Make sure `axon` is built and on `PATH` (or set `AXON_BIN`), and a daemon (`axon env`) is running.

```bash
cd desktop
go run .
```

## Build

**Windows** (pure Go, WebView2 runtime built into Windows 10/11):
```powershell
cd desktop
go build -tags production -o axon-desktop.exe .
```

**macOS** (Xcode Command Line Tools):
```bash
cd desktop
go build -tags production -o axon-desktop .
```

**Linux** (Ubuntu 24.04 / WebKitGTK 4.1):
```bash
sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev
cd desktop
go build -tags production,webkit2_41 -o axon-desktop .
```

## Test

```bash
cd desktop
go test -race ./...
```

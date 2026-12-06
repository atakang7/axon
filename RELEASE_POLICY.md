# Axon Release & Auto-Update Policy

1. **Always release latest:** Every meaningful fix or feature merged to `main` must be tagged with a bumped semver tag (`v2.X.Y`) and pushed to `origin` (`git tag v2.X.Y && git push origin v2.X.Y`).
2. **Automated builds:** Pushing a `v*.*.*` tag triggers `.github/workflows/release.yml`, which runs `go test ./...`, cross-compiles `windows/amd64`, `darwin/arm64`, `darwin/amd64`, and `linux/amd64`, generates SHA256 `checksums.txt`, and publishes the GitHub Release.
3. **Zero-touch auto-update:** Every non-`dev` `axon` binary checks `releases/latest` in the background (every 6h), verifies SHA256, runs a `-version` + 1-turn default-model smoke test, and atomically swaps itself (or rolls back cleanly on failure). Use `axon update` to trigger immediately.

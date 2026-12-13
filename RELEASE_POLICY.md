# Axon Release & Auto-Update Policy

1. **Always release latest:** Every meaningful fix or feature merged to `main` must be tagged with a bumped semver tag (`v2.X.Y`) and pushed to `origin` (`git tag v2.X.Y && git push origin v2.X.Y`).
2. **Automated builds:** Pushing a `v*.*.*` tag triggers `.github/workflows/release.yml`, which runs `go test ./...`, cross-compiles for Linux (amd64, arm64, arm, 386, riscv64, ppc64le, s390x), Windows (amd64, arm64, 386), macOS (amd64, arm64) and FreeBSD (amd64, arm64), generates SHA256 `checksums.txt`, and publishes the GitHub Release.
3. **Zero-touch auto-update:** Every non-`dev` `axon` binary checks `releases/latest` on every start. If the release is newer than itself it verifies SHA256, runs `-version`, swaps itself in place and restarts into the new version (or keeps the old one on failure). A build of an untagged commit moves to the next release, never back to the last one. Use `axon update` to trigger immediately.

Our release tool picks the wrong "latest" version: it thinks `1.0.0-rc.1` is newer than `1.0.0` and `1.0.0-beta.11` is older than `1.0.0-beta.2`. Make `semver.py` follow Semantic Versioning 2.0.0 exactly, because other teams will rely on it:

- `parse(text)` returns a `Version` and raises `ValueError` for any string that is not a valid SemVer 2.0.0 version.
- `compare(a, b)` returns -1, 0 or 1 by SemVer precedence (strings or `Version`s).
- `latest(versions)` returns the highest valid version string, skipping invalid ones; `None` if there is none.

Add tests.

Our crawler resolves relative links wrong: `../` links climb past the root, `?page=2` links drop the path, links on pages like `https://site.com` (no path) come out as `https://site.comfoo`, and duplicate URLs slip past dedup because `%7E` and `~` are treated as different pages. The current `uri.py` is string concatenation.

Rewrite `uri.py` (pure Python, must not use `urllib.parse` or any other URL library):

- `resolve(base, ref) -> str`: resolve a URI reference against a base URI exactly per RFC 3986 section 5.2 (strict parser, the section 5.2.2 algorithm, section 5.3 recomposition). Defined-but-empty query/fragment (`?`, `#`) must be preserved.
- `remove_dot_segments(path) -> str`: exactly per RFC 3986 section 5.2.4.
- `normalize(uri) -> str`: syntax-based normalization per RFC 3986 section 6.2.2: lowercase scheme and host, uppercase hex digits in percent-encodings, decode percent-encoded unreserved characters, remove dot segments from the path.

Add tests.

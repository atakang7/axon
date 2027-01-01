Our DNS tool mangles international domain names: some `xn--` labels it produces are rejected by resolvers, and some it decodes come out as garbage. The hand-written `punycode.py` is the culprit.

Fix `punycode.py` so that:

- `encode(text) -> str` and `decode(text) -> str` implement Punycode exactly per RFC 3492 (basic code points copied first, `-` delimiter only when there are basic code points, case of basic code points preserved by `encode`, digits accepted in either case by `decode`). `decode` raises `ValueError` on any invalid input: non-ASCII characters, invalid digits, truncated input, overflow, or a result outside the Unicode range.
- `to_ascii(domain)` converts each dot-separated label: a label containing non-ASCII characters becomes `"xn--" + encode(label.lower())`, an ASCII label is returned lowercased.
- `to_unicode(domain)` is the inverse: labels starting with `xn--` (case-insensitive) are lowercased and decoded, other labels are lowercased.

Do not use Python's built-in `punycode` / `idna` codecs or the `encodings` package. Add tests.

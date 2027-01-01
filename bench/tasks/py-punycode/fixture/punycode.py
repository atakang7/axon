"""Punycode (RFC 3492) and xn-- domain conversion."""

BASE, TMIN, TMAX, SKEW, DAMP = 36, 1, 26, 38, 700
INITIAL_BIAS, INITIAL_N = 72, 128


def _adapt(delta, numpoints, first):
    delta //= 2
    delta += delta // numpoints
    k = 0
    while delta > ((BASE - TMIN) * TMAX) // 2:
        delta //= BASE - TMIN
        k += BASE
    return k + (BASE - TMIN + 1) * delta // (delta + SKEW)


def _threshold(k, bias):
    return TMIN if k <= bias else TMAX if k >= bias + TMAX else k - bias


def _digit(d):
    return chr(d + 22 + 75 * (d < 26))


def encode(text):
    basic = [c for c in text if ord(c) < 128]
    out = "".join(basic)
    if basic:
        out += "-"
    n, delta, bias, h = INITIAL_N, 0, INITIAL_BIAS, len(basic)
    while h < len(text):
        m = min(ord(c) for c in text if ord(c) >= n)
        delta += (m - n) * (h + 1)
        n = m
        for c in text:
            if ord(c) < n:
                delta += 1
            if ord(c) == n:
                q, k = delta, BASE
                while True:
                    t = _threshold(k, bias)
                    if q < t:
                        break
                    out += _digit(t + (q - t) % (BASE - t))
                    q = (q - t) // (BASE - t)
                    k += BASE
                out += _digit(q)
                bias = _adapt(delta, h + 1, h == len(basic))
                delta = 0
                h += 1
        delta += 1
        n += 1
    return out


def decode(text):
    if "-" in text:
        pos = text.rindex("-")
        out, rest = list(text[:pos]), text[pos + 1:]
    else:
        out, rest = [], text
    n, i, bias, j = INITIAL_N, 0, INITIAL_BIAS, 0
    while j < len(rest):
        oldi, w, k = i, 1, BASE
        while True:
            c = rest[j]
            j += 1
            d = ord(c) - 22 if c.isdigit() else ord(c) - 97
            i += d * w
            t = _threshold(k, bias)
            if d < t:
                break
            w *= BASE - t
            k += BASE
        bias = _adapt(i - oldi, len(out) + 1, oldi == 0)
        n += i // (len(out) + 1)
        i %= len(out) + 1
        out.insert(i, chr(n))
        i += 1
    return "".join(out)


def to_ascii(domain):
    return ".".join("xn--" + encode(l) if any(ord(c) > 127 for c in l) else l
                    for l in domain.split("."))


def to_unicode(domain):
    return ".".join(decode(l[4:]) if l.startswith("xn--") else l for l in domain.split("."))

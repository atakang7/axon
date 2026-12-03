"""Punycode (RFC 3492) and xn-- domain conversion, pure Python."""

BASE, TMIN, TMAX, SKEW, DAMP = 36, 1, 26, 38, 700
INITIAL_BIAS, INITIAL_N, DELIM = 72, 128, "-"
MAXINT = 2 ** 32 - 1


def _adapt(delta, numpoints, first):
    delta = delta // DAMP if first else delta // 2
    delta += delta // numpoints
    k = 0
    while delta > ((BASE - TMIN) * TMAX) // 2:
        delta //= BASE - TMIN
        k += BASE
    return k + (BASE - TMIN + 1) * delta // (delta + SKEW)


def _threshold(k, bias):
    if k <= bias:
        return TMIN
    if k >= bias + TMAX:
        return TMAX
    return k - bias


def _enc_digit(d):
    return chr(d + 22 + 75 * (d < 26))  # 0-25 -> a-z, 26-35 -> 0-9


def _dec_digit(c):
    o = ord(c)
    if 48 <= o <= 57:
        return o - 22
    if 65 <= o <= 90:
        return o - 65
    if 97 <= o <= 122:
        return o - 97
    raise ValueError("invalid digit %r" % c)


def encode(text):
    cps = [ord(c) for c in text]
    out = [chr(c) for c in cps if c < 0x80]
    b = h = len(out)
    if b:
        out.append(DELIM)
    n, delta, bias = INITIAL_N, 0, INITIAL_BIAS
    while h < len(cps):
        m = min(c for c in cps if c >= n)
        delta += (m - n) * (h + 1)
        n = m
        for c in cps:
            if c < n:
                delta += 1
            elif c == n:
                q, k = delta, BASE
                while True:
                    t = _threshold(k, bias)
                    if q < t:
                        break
                    out.append(_enc_digit(t + (q - t) % (BASE - t)))
                    q = (q - t) // (BASE - t)
                    k += BASE
                out.append(_enc_digit(q))
                bias = _adapt(delta, h + 1, h == b)
                delta = 0
                h += 1
        delta += 1
        n += 1
    return "".join(out)


def decode(text):
    if any(ord(c) >= 0x80 for c in text):
        raise ValueError("non-basic code point in input")
    pos = text.rfind(DELIM)
    if pos >= 0:
        out, rest = [ord(c) for c in text[:pos]], text[pos + 1:]
    else:
        out, rest = [], text
    n, i, bias, j = INITIAL_N, 0, INITIAL_BIAS, 0
    while j < len(rest):
        oldi, w, k = i, 1, BASE
        while True:
            if j >= len(rest):
                raise ValueError("truncated input")
            d = _dec_digit(rest[j])
            j += 1
            i += d * w
            if i > MAXINT:
                raise ValueError("overflow")
            t = _threshold(k, bias)
            if d < t:
                break
            w *= BASE - t
            if w > MAXINT:
                raise ValueError("overflow")
            k += BASE
        size = len(out) + 1
        bias = _adapt(i - oldi, size, oldi == 0)
        n += i // size
        if n > 0x10FFFF:
            raise ValueError("code point out of range")
        i %= size
        out.insert(i, n)
        i += 1
    return "".join(chr(c) for c in out)


def to_ascii(domain):
    labels = []
    for label in domain.split("."):
        if any(ord(c) > 0x7F for c in label):
            labels.append("xn--" + encode(label.lower()))
        else:
            labels.append(label.lower())
    return ".".join(labels)


def to_unicode(domain):
    labels = []
    for label in domain.split("."):
        low = label.lower()
        labels.append(decode(low[4:]) if low.startswith("xn--") else low)
    return ".".join(labels)

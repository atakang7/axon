"""RFC 3986 URI reference resolution and normalization (no urllib)."""
import re

_URI_RE = re.compile(r"^(([^:/?#]+):)?(//([^/?#]*))?([^?#]*)(\?([^#]*))?(#(.*))?$", re.S)
_UNRESERVED = set("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")


def _split(uri):
    m = _URI_RE.match(uri)
    return m.group(2), m.group(4), m.group(5), m.group(7), m.group(9)


def _recompose(scheme, authority, path, query, fragment):
    out = ""
    if scheme is not None:
        out += scheme + ":"
    if authority is not None:
        out += "//" + authority
    out += path
    if query is not None:
        out += "?" + query
    if fragment is not None:
        out += "#" + fragment
    return out


def remove_dot_segments(path):
    inp, out = path, []
    while inp:
        if inp.startswith("../"):
            inp = inp[3:]
        elif inp.startswith("./"):
            inp = inp[2:]
        elif inp.startswith("/./"):
            inp = inp[2:]
        elif inp == "/.":
            inp = "/"
        elif inp.startswith("/../"):
            inp = inp[3:]
            if out:
                out.pop()
        elif inp == "/..":
            inp = "/"
            if out:
                out.pop()
        elif inp in (".", ".."):
            inp = ""
        else:
            i = inp.find("/", 1)
            if i == -1:
                i = len(inp)
            out.append(inp[:i])
            inp = inp[i:]
    return "".join(out)


def _merge(base_authority, base_path, ref_path):
    if base_authority is not None and base_path == "":
        return "/" + ref_path
    return base_path[: base_path.rfind("/") + 1] + ref_path


def resolve(base, ref):
    bs, ba, bp, bq, _ = _split(base)
    rs, ra, rp, rq, rf = _split(ref)
    if rs is not None:
        ts, ta, tp, tq = rs, ra, remove_dot_segments(rp), rq
    else:
        if ra is not None:
            ta, tp, tq = ra, remove_dot_segments(rp), rq
        else:
            if rp == "":
                tp = bp
                tq = rq if rq is not None else bq
            else:
                if rp.startswith("/"):
                    tp = remove_dot_segments(rp)
                else:
                    tp = remove_dot_segments(_merge(ba, bp, rp))
                tq = rq
            ta = ba
        ts = bs
    return _recompose(ts, ta, tp, tq, rf)


def _pct(s):
    def fix(m):
        ch = chr(int(m.group(1), 16))
        return ch if ch in _UNRESERVED else "%" + m.group(1).upper()
    return re.sub(r"%([0-9A-Fa-f]{2})", fix, s)


def normalize(uri):
    s, a, p, q, f = _split(uri)
    if s is not None:
        s = s.lower()
    if a is not None:
        userinfo, at, hostport = a.rpartition("@")
        m = re.match(r"^(\[[^\]]*\]|[^:]*)(.*)$", hostport, re.S)
        host, port = m.group(1), m.group(2)
        host = re.sub(r"%[0-9A-F]{2}|[^%]+", lambda m: m.group(0) if m.group(0)[0] == "%" else m.group(0).lower(), _pct(host))
        a = _pct(userinfo) + at + host + port
    p = _pct(p)
    if s is not None or a is not None:
        p = remove_dot_segments(p)
    q = _pct(q) if q is not None else None
    f = _pct(f) if f is not None else None
    return _recompose(s, a, p, q, f)

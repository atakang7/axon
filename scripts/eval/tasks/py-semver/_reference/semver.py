import re

_RE = re.compile(r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)"
                 r"(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?"
                 r"(?:\+([0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*))?$")


class Version:
    def __init__(self, text):
        m = _RE.fullmatch(text) if isinstance(text, str) else None
        if not m:
            raise ValueError("invalid version: %r" % (text,))
        self.text = text
        self.major, self.minor, self.patch = int(m[1]), int(m[2]), int(m[3])
        self.pre = m[4].split(".") if m[4] else []

    def key(self):
        pre = [(0, int(p), "") if p.isdigit() else (1, 0, p) for p in self.pre]
        return (self.major, self.minor, self.patch, 1 if not self.pre else 0, pre)


def parse(text):
    return Version(text)


def compare(a, b):
    a = a if isinstance(a, Version) else parse(a)
    b = b if isinstance(b, Version) else parse(b)
    return (a.key() > b.key()) - (a.key() < b.key())


def latest(versions):
    best = None
    for v in versions:
        try:
            parse(v)
        except ValueError:
            continue
        if best is None or compare(v, best) > 0:
            best = v
    return best

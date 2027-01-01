"""Version helpers for the release tool."""


class Version:
    def __init__(self, text):
        self.text = text
        core, _, pre = text.partition("-")
        self.major, self.minor, self.patch = (int(x) for x in core.split("."))
        self.pre = pre

    def key(self):
        return (self.major, self.minor, self.patch, self.pre)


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
        except Exception:
            continue
        if best is None or compare(v, best) > 0:
            best = v
    return best

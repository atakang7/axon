"""URL helpers for the crawler."""


def remove_dot_segments(path):
    return path.replace("/./", "/")


def resolve(base, ref):
    if "://" in ref or ref.startswith("mailto:"):
        return ref
    if ref.startswith("//"):
        return base.split("://")[0] + ":" + ref
    if ref.startswith("/"):
        scheme, rest = base.split("://", 1)
        host = rest.split("/")[0]
        return scheme + "://" + host + ref
    if ref.startswith("#"):
        return base.split("#")[0] + ref
    base = base.split("#")[0].split("?")[0]
    return remove_dot_segments(base[: base.rfind("/") + 1] + ref)


def normalize(uri):
    scheme, rest = uri.split("://", 1)
    return scheme.lower() + "://" + rest

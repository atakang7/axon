"""Next fire time for cron schedules."""
from datetime import datetime, timedelta


def _field(text, lo, hi):
    if text in ("*", "?"):
        return set(range(lo, hi + 1))
    out = set()
    for part in text.split(","):
        if "/" in part:
            base, step = part.split("/")
            start = lo if base == "*" else int(base)
            out.update(range(start, hi + 1, int(step)))
        elif "-" in part:
            a, b = part.split("-")
            out.update(range(int(a), int(b) + 1))
        else:
            out.add(int(part))
    return out


def next_fire(expr, after):
    f = expr.split()
    sec, minute, hour = _field(f[0], 0, 59), _field(f[1], 0, 59), _field(f[2], 0, 23)
    dom, month, dow = _field(f[3], 1, 31), _field(f[4], 1, 12), _field(f[5], 0, 6)
    t = after.replace(microsecond=0) + timedelta(seconds=1)
    for _ in range(366 * 24 * 3600):
        if (t.second in sec and t.minute in minute and t.hour in hour and t.day in dom
                and t.month in month and t.weekday() in dow):
            return t
        t += timedelta(seconds=1)
    return None

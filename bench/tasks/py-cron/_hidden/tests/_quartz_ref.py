"""Reference: Quartz CronExpression next fire time (brute force by day)."""
import calendar
import re
from datetime import date, datetime, timedelta

_MON = {n: i + 1 for i, n in enumerate("JAN FEB MAR APR MAY JUN JUL AUG SEP OCT NOV DEC".split())}
_DOW = {n: i + 1 for i, n in enumerate("SUN MON TUE WED THU FRI SAT".split())}


def _num(tok, lo, hi, names):
    t = tok.upper()
    if names and t in names:
        v = names[t]
    elif t.isdigit():
        v = int(t)
    else:
        raise ValueError(tok)
    if not lo <= v <= hi:
        raise ValueError(tok)
    return v


def _set(field, lo, hi, names=None):
    out = set()
    for part in field.split(","):
        if not part:
            raise ValueError(field)
        step = None
        base = part
        if "/" in part:
            base, s = part.split("/", 1)
            if not s.isdigit() or int(s) == 0:
                raise ValueError(field)
            step = int(s)
        if base == "*":
            a, b = lo, hi
        elif "-" in base:
            x, y = base.split("-", 1)
            a, b = _num(x, lo, hi, names), _num(y, lo, hi, names)
            if a > b:
                raise ValueError(field)
        else:
            a = _num(base, lo, hi, names)
            b = hi if step else a
        out.update(range(a, b + 1, step or 1))
    return out


def _parse(expr):
    f = expr.split()
    if len(f) not in (6, 7):
        raise ValueError(expr)
    dom_t, dow_t = f[3].upper(), f[5].upper()
    if (dom_t == "?") == (dow_t == "?"):
        raise ValueError(expr)
    spec = {
        "s": _set(f[0], 0, 59), "m": _set(f[1], 0, 59), "h": _set(f[2], 0, 23),
        "mon": _set(f[4], 1, 12, _MON),
        "y": _set(f[6], 1970, 2099) if len(f) == 7 else set(range(1970, 2100)),
    }
    if dom_t == "?":
        spec["dom"] = None
    elif dom_t in ("L", "LW"):
        spec["dom"] = (dom_t,)
    elif re.fullmatch(r"L-\d+", dom_t):
        n = int(dom_t[2:])
        if not 1 <= n <= 30:
            raise ValueError(expr)
        spec["dom"] = ("L-", n)
    elif re.fullmatch(r"\d+W", dom_t):
        spec["dom"] = ("W", _num(dom_t[:-1], 1, 31, None))
    else:
        spec["dom"] = ("set", _set(dom_t, 1, 31))
    if dow_t == "?":
        spec["dow"] = None
    elif dow_t == "L":
        spec["dow"] = ("set", {7})
    elif re.fullmatch(r"[A-Z0-9]+L", dow_t):
        spec["dow"] = ("L", _num(dow_t[:-1], 1, 7, _DOW))
    elif "#" in dow_t:
        d, k = dow_t.split("#", 1)
        if not k.isdigit() or not 1 <= int(k) <= 5:
            raise ValueError(expr)
        spec["dow"] = ("#", _num(d, 1, 7, _DOW), int(k))
    else:
        spec["dow"] = ("set", _set(dow_t, 1, 7, _DOW))
    return spec


def _day_ok(spec, d):
    last = calendar.monthrange(d.year, d.month)[1]
    dom, dow = spec["dom"], spec["dow"]
    if dom is not None:
        k = dom[0]
        if k == "set":
            return d.day in dom[1]
        if k == "L":
            return d.day == last
        if k == "L-":
            return d.day == last - dom[1]
        if k == "LW":
            wd = date(d.year, d.month, last).weekday()
            return d.day == last - (1 if wd == 5 else 2 if wd == 6 else 0)
        n = dom[1]
        if n > last:
            return False
        wd = date(d.year, d.month, n).weekday()
        if wd == 5:
            t = n + 2 if n == 1 else n - 1
        elif wd == 6:
            t = n - 2 if n == last else n + 1
        else:
            t = n
        return d.day == t
    q = (d.weekday() + 1) % 7 + 1  # 1=SUN..7=SAT
    k = dow[0]
    if k == "set":
        return q in dow[1]
    if k == "L":
        return q == dow[1] and d.day + 7 > last
    return q == dow[1] and (d.day - 1) // 7 + 1 == dow[2]


def next_fire(expr, after):
    spec = _parse(expr)
    hs, ms, ss = sorted(spec["h"]), sorted(spec["m"]), sorted(spec["s"])
    times = [(h, m, s) for h in hs for m in ms for s in ss]
    d = after.date()
    end = date(2099, 12, 31)
    cur = (after.hour, after.minute, after.second)
    while d <= end:
        if d.year not in spec["y"] or d.month not in spec["mon"]:
            d = date(d.year + (d.month == 12), d.month % 12 + 1, 1)
            continue
        if _day_ok(spec, d):
            for t in times:
                if d != after.date() or t > cur:
                    return datetime(d.year, d.month, d.day, *t)
        d += timedelta(days=1)
    return None
